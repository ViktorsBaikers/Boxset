// Package capture holds the source-bound conformance surface for the
// compatibility wire: the scrubbed capture schema and provenance
// rules, the finite wire-matrix expectations, and an offline replay
// harness. A synthetic or provisional set can never satisfy a captured
// consumer set; a blocked set says so plainly instead of borrowing
// the claim.
package capture

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

// Schema is the one manifest/matrix document version this package reads.
const Schema = 1

// Provenance sources. Only SourceCaptured may claim a captured set.
const (
	SourceCaptured       = "captured-traffic"
	SourceFiniteManifest = "finite-manifest"
)

// Set statuses in the shipped captures manifest.
const (
	StatusBlocked  = "blocked"
	StatusCaptured = "captured"
)

// RequiredSets is the finite set of source-bound consumer sets, in
// canonical order. The shipped manifest lists every one, blocked
// until actual captured traffic with provenance exists.
var RequiredSets = []string{
	"series-manager",
	"request-manager",
	"subtitle-manager",
	"config-manager",
	"dashboard-a",
	"dashboard-b",
	"mobile-client",
}

var (
	actualVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+(\.[0-9]+){0,2}$`)
	sha256RE        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	exchangeFileRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*\.json$`)
)

// Provenance is where one captured set came from. Every field is a
// fact about the recording; a set that cannot state them is blocked.
type Provenance struct {
	Source        string   `json:"source"`
	ActualVersion string   `json:"actualVersion,omitempty"`
	CapturedAt    string   `json:"capturedAt,omitempty"`
	Consent       string   `json:"consent,omitempty"`
	SHA256        string   `json:"sha256,omitempty"`
	ExchangeFiles []string `json:"exchangeFiles,omitempty"`
}

func (p Provenance) empty() bool {
	return p.Source == "" && p.ActualVersion == "" && p.CapturedAt == "" &&
		p.Consent == "" && p.SHA256 == "" && len(p.ExchangeFiles) == 0
}

// Set is one consumer set in the manifest.
type Set struct {
	ID            string     `json:"id"`
	Status        string     `json:"status"`
	BlockedReason string     `json:"blockedReason,omitempty"`
	Provenance    Provenance `json:"provenance"`
}

// Manifest is the shipped captures index: one entry per required set.
type Manifest struct {
	Schema  int    `json:"schema"`
	Horizon string `json:"horizon"`
	Sets    []Set  `json:"sets"`
}

// LoadManifest strictly reads one manifest document and validates it.
func LoadManifest(data []byte) (Manifest, error) {
	var m Manifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return Manifest{}, fmt.Errorf("capture manifest: %w", err)
	}
	if dec.More() {
		return Manifest{}, fmt.Errorf("capture manifest: trailing data")
	}
	if err := m.Validate(); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

// LoadManifestFile reads and validates the manifest at path. A missing
// or invalid manifest is an error, never a skipped proof.
func LoadManifestFile(path string) (Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Manifest{}, fmt.Errorf("capture manifest: %w", err)
	}
	return LoadManifest(data)
}

// Validate enforces the finite rules: exactly the required sets, a
// blocked set claiming nothing, and a captured set stating complete
// actual-traffic provenance with a numeric actual version. Synthetic
// and provisional sources or versions fail closed.
func (m Manifest) Validate() error {
	if m.Schema != Schema {
		return fmt.Errorf("capture manifest: schema %d, want %d", m.Schema, Schema)
	}
	if m.Horizon == "" {
		return fmt.Errorf("capture manifest: no horizon named")
	}
	if len(m.Sets) != len(RequiredSets) {
		return fmt.Errorf("capture manifest: %d sets, want %d", len(m.Sets), len(RequiredSets))
	}
	seen := map[string]bool{}
	for _, s := range m.Sets {
		if seen[s.ID] {
			return fmt.Errorf("capture manifest: duplicate set %q", s.ID)
		}
		seen[s.ID] = true
		if !requiredSet(s.ID) {
			return fmt.Errorf("capture manifest: unknown set %q", s.ID)
		}
		switch s.Status {
		case StatusBlocked:
			if s.BlockedReason == "" {
				return fmt.Errorf("capture manifest: blocked set %q names no reason", s.ID)
			}
			if !s.Provenance.empty() {
				return fmt.Errorf("capture manifest: blocked set %q claims capture provenance", s.ID)
			}
		case StatusCaptured:
			if err := validateCaptured(s); err != nil {
				return err
			}
		default:
			return fmt.Errorf("capture manifest: set %q has unknown status %q", s.ID, s.Status)
		}
	}
	for _, id := range RequiredSets {
		if !seen[id] {
			return fmt.Errorf("capture manifest: missing set %q", id)
		}
	}
	return nil
}

func validateCaptured(s Set) error {
	if s.BlockedReason != "" {
		return fmt.Errorf("capture manifest: captured set %q also claims a blocked reason", s.ID)
	}
	p := s.Provenance
	if p.Source != SourceCaptured {
		return fmt.Errorf("capture manifest: set %q source %q is not captured traffic", s.ID, p.Source)
	}
	if !actualVersionRE.MatchString(p.ActualVersion) {
		return fmt.Errorf("capture manifest: set %q actual version %q is not a settled numeric version", s.ID, p.ActualVersion)
	}
	if _, err := time.Parse(time.RFC3339, p.CapturedAt); err != nil {
		return fmt.Errorf("capture manifest: set %q capturedAt %q: %w", s.ID, p.CapturedAt, err)
	}
	if p.Consent == "" {
		return fmt.Errorf("capture manifest: set %q names no consent reference", s.ID)
	}
	if !sha256RE.MatchString(p.SHA256) {
		return fmt.Errorf("capture manifest: set %q sha256 is not 64 lowercase hex", s.ID)
	}
	if len(p.ExchangeFiles) == 0 {
		return fmt.Errorf("capture manifest: captured set %q holds no exchange files", s.ID)
	}
	files := map[string]bool{}
	for _, f := range p.ExchangeFiles {
		if !exchangeFileRE.MatchString(f) || strings.Contains(f, "..") {
			return fmt.Errorf("capture manifest: set %q exchange file %q is not a plain file name", s.ID, f)
		}
		if files[f] {
			return fmt.Errorf("capture manifest: set %q repeats exchange file %q", s.ID, f)
		}
		files[f] = true
	}
	return nil
}

func requiredSet(id string) bool {
	for _, r := range RequiredSets {
		if r == id {
			return true
		}
	}
	return false
}

// Blocked returns the sets that hold no captured traffic yet.
func (m Manifest) Blocked() []Set {
	var out []Set
	for _, s := range m.Sets {
		if s.Status == StatusBlocked {
			out = append(out, s)
		}
	}
	return out
}

// Ready reports captured-traffic readiness. While any required set is
// blocked it fails, naming every missing set: captured conformance is
// an all-seven claim or no claim at all.
func (m Manifest) Ready() error {
	blocked := m.Blocked()
	if len(blocked) == 0 {
		return nil
	}
	ids := make([]string, len(blocked))
	for i, s := range blocked {
		ids[i] = s.ID
	}
	return fmt.Errorf("capture: sets not captured (%s): %s", m.Horizon, strings.Join(ids, ", "))
}

// MatrixProvenance is the wire-matrix document's own statement of
// what it is: expectations derived from the finite manifest, never
// captured consumer traffic.
type MatrixProvenance struct {
	Schema               int    `json:"schema"`
	Source               string `json:"source"`
	Basis                string `json:"basis"`
	Horizon              string `json:"horizon"`
	CapturedConsumerSets int    `json:"capturedConsumerSets"`
}

// Validate refuses a matrix that claims captured consumer sets or
// names any source other than the finite manifest.
func (p MatrixProvenance) Validate() error {
	if p.Schema != Schema {
		return fmt.Errorf("wire matrix provenance: schema %d, want %d", p.Schema, Schema)
	}
	if p.Source != SourceFiniteManifest {
		return fmt.Errorf("wire matrix provenance: source %q is not the finite manifest", p.Source)
	}
	if p.Basis == "" || p.Horizon == "" {
		return fmt.Errorf("wire matrix provenance: basis and horizon are required")
	}
	if p.CapturedConsumerSets != 0 {
		return fmt.Errorf("wire matrix provenance: claims %d captured consumer sets, want 0", p.CapturedConsumerSets)
	}
	return nil
}
