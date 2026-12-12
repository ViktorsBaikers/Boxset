package interop

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// Bounded consumptive diagnostics for the seams this capability implements.
// The full twenty-one row emit map is declared by later slices; the subset
// below is the exact implemented inventory for source inspection, and any
// other boundary is refused rather than silently relabelled.
const (
	BoundaryRetentionPrepare = "m12.retention.prepare"
	BoundarySourceRead       = "m12.source.read"
	BoundarySourceDecode     = "m12.source.decode"
	BoundaryRetentionTerminal = "m12.retention.terminal"
	BoundaryCleanup          = "m12.cleanup"
)

// ImplementedBoundaries is the closed emit inventory of this slice, in
// declared order. Collision mutants aliasing two of these IDs are refused
// by ValidateEmitMap because their offline decisions differ.
var ImplementedBoundaries = []string{
	BoundaryRetentionPrepare,
	BoundarySourceRead,
	BoundarySourceDecode,
	BoundaryRetentionTerminal,
	BoundaryCleanup,
}

var boundaryDecisions = map[string]string{
	BoundaryRetentionPrepare:  "repair_retention",
	BoundarySourceRead:        "repair_contract",
	BoundarySourceDecode:      "repair_contract",
	BoundaryRetentionTerminal: "repair_retention",
	BoundaryCleanup:           "repair_storage",
}

var tokenRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,64}$`)
var digestRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Record is one bounded diagnostic record. It never carries a raw body,
// URL, path, user, credential or error text.
type Record struct {
	SchemaVersion  int    `json:"schemaVersion"`
	BoundaryID     string `json:"boundaryId"`
	Outcome        string `json:"outcome"`
	ReasonFamily   string `json:"reasonFamily"`
	EffectState    string `json:"effectState"`
	Decision       string `json:"decision"`
	OperationDigest string `json:"operationDigest"`
	ScopeDigest    string `json:"scopeDigest"`
	Sequence       uint64 `json:"sequence"`
	ObservedAt     string `json:"observedAt"`
}

// SanitizeReason returns raw when it is one safe bounded token, else the
// single fixed redacted code. Hostile or secret-bearing input never survives.
func SanitizeReason(raw string) string {
	if tokenRE.MatchString(raw) {
		return raw
	}
	return "redacted"
}

// ValidateRecord checks one record against the closed implemented map.
func ValidateRecord(r Record) error {
	decision, ok := boundaryDecisions[r.BoundaryID]
	if !ok {
		return fmt.Errorf("interop: unknown boundary %q", r.BoundaryID)
	}
	if r.SchemaVersion != 1 {
		return fmt.Errorf("interop: schemaVersion %d", r.SchemaVersion)
	}
	if r.Decision != decision {
		return fmt.Errorf("interop: boundary %s decision %q, want %q", r.BoundaryID, r.Decision, decision)
	}
	switch r.Outcome {
	case "success", "rejected", "failed", "unknown", "timeout", "cleanup_failed":
	default:
		return fmt.Errorf("interop: outcome %q", r.Outcome)
	}
	switch r.EffectState {
	case "not_started", "applied", "unknown", "reconciled":
	default:
		return fmt.Errorf("interop: effectState %q", r.EffectState)
	}
	if !tokenRE.MatchString(r.ReasonFamily) {
		return fmt.Errorf("interop: reasonFamily not a safe token")
	}
	if r.OperationDigest != "" && !digestRE.MatchString(r.OperationDigest) {
		return fmt.Errorf("interop: operationDigest not a digest")
	}
	if r.ScopeDigest != "" && !digestRE.MatchString(r.ScopeDigest) {
		return fmt.Errorf("interop: scopeDigest not a digest")
	}
	return nil
}

// ValidateEmitMap refuses duplicate or aliased boundary identities.
func ValidateEmitMap(ids []string) error {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			return fmt.Errorf("interop: duplicate boundary %q", id)
		}
		if _, ok := boundaryDecisions[id]; !ok {
			return fmt.Errorf("interop: undeclared boundary %q", id)
		}
		seen[id] = true
	}
	return nil
}

const (
	maxProofRecords = 4096
	maxProofBytes   = 8 << 20
)

// RetentionWriter appends bounded records to one rooted 0600 file inside a
// 0700 directory. Cap exhaustion refuses new records; it never drops the
// original failure.
type RetentionWriter struct {
	mu    sync.Mutex
	file  *os.File
	path  string
	count int
	bytes int64
}

// prepareRetention creates the retained artifact before any effect. The
// directory and leaf are refusingly private.
func prepareRetention(dir string) (*RetentionWriter, error) {
	if dir == "" {
		return nil, errors.New("interop: retention directory empty")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("interop: retention directory not private")
	}
	path := filepath.Join(dir, "interop-proof.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &RetentionWriter{file: f, path: path}, nil
}

func (w *RetentionWriter) Emit(r Record) error {
	if err := ValidateRecord(r); err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.count >= maxProofRecords || w.bytes >= maxProofBytes {
		return errors.New("interop: retention cap exhausted")
	}
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if _, err := w.file.Write(line); err != nil {
		return err
	}
	w.count++
	w.bytes += int64(len(line))
	return nil
}

// finishRetention appends the terminal record and syncs before cleanup may
// run. A failed sync is a retention failure, never a silent success.
func finishRetention(w *RetentionWriter, r Record) error {
	r.BoundaryID = BoundaryRetentionTerminal
	r.Decision = boundaryDecisions[BoundaryRetentionTerminal]
	if err := w.Emit(r); err != nil {
		return err
	}
	return w.file.Sync()
}

// cleanupProof removes only the disposable scratch path. It refuses the
// retained artifact itself and any path outside the scratch tree.
func cleanupProof(retentionPath, scratchDir string) error {
	target := filepath.Clean(scratchDir)
	if target == "." || target == "/" {
		return errors.New("interop: cleanup target refused")
	}
	absRetention, _ := filepath.Abs(retentionPath)
	absTarget, _ := filepath.Abs(target)
	if absTarget == absRetention || strings.HasPrefix(absRetention, absTarget+string(filepath.Separator)) {
		return errors.New("interop: cleanup would delete retained evidence")
	}
	return os.RemoveAll(target)
}

func (w *RetentionWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

var _ = bufio.NewWriter
