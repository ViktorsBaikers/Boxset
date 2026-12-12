// Original acquisition evidence: the immutable facts a release carried when
// it was acquired, retained independently of any later filename or probe. A
// rename changes a file's path, never this record; a conflicting rewrite of
// the same acquisition identity is refused, never merged over.
package decision

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

// ErrOriginalConflict: an acquisition identity already retained different
// evidence. The first accepted original stands; the caller must not proceed
// as if the new claim replaced it.
var ErrOriginalConflict = errors.New("decision: conflicting original evidence")

// ErrOriginalInvalid: original evidence is malformed or out of bounds.
var ErrOriginalInvalid = errors.New("decision: invalid original evidence")

// OriginalIdentityPrefix namespaces original rows inside the append-only
// download history, whose unique imported identity is the canonical key.
const OriginalIdentityPrefix = "quality-original:"

// OriginalFacts is one retained acquisition. Languages is canonical: sorted
// and deduplicated at construction, so two captures of the same release
// digest identically. Empty parsed fields mean the acquiring owner observed
// none; they are never backfilled from a later name or probe.
type OriginalFacts struct {
	AcquisitionID   string   `json:"acquisitionId"`
	TitleID         int64    `json:"titleId"`
	SlotID          int64    `json:"slotId"`
	ReleaseRef      string   `json:"releaseRef"`
	Protocol        string   `json:"protocol"`
	OriginalTitle   string   `json:"originalTitle"`
	SizeBytes       int64    `json:"sizeBytes"`
	QualityCode     string   `json:"qualityCode"`
	Source          string   `json:"source"`
	Resolution      int      `json:"resolution"`
	Modifier        string   `json:"modifier"`
	ReleaseRevision string   `json:"releaseRevision"`
	Languages       []string `json:"languages"`
	Edition         string   `json:"edition"`
	ReleaseGroup    string   `json:"releaseGroup"`
	Year            int      `json:"year"`
	PolicyRevision  int64    `json:"policyRevision"`
	AcceptedAt      int64    `json:"acceptedAt"`
	EvidenceDigest  string   `json:"evidenceDigest"`
}

// OriginalInput carries the observed acquisition facts into NewOriginalFacts.
// Parsed may be nil when the acquiring owner did not parse the title (the
// grab path); the remaining fields then stay unknown, never invented.
type OriginalInput struct {
	TitleID        int64
	SlotID         int64
	ReleaseRef     string
	Protocol       string
	OriginalTitle  string
	SizeBytes      int64
	PolicyRevision int64
	AcceptedAt     int64
	Parsed         *parse.MovieInfo
}

// AcquisitionIDFor derives the canonical acquisition identity from the slot
// and the canonical release reference. The release reference is the retained
// release's own key (the same value the decision input carries as Ref), never
// a substring of a filename or path, so a rename cannot mint a new identity.
func AcquisitionIDFor(slotID int64, releaseRef string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("boxset.original.v1\x00%d\x00%s", slotID, releaseRef)))
	return hex.EncodeToString(sum[:])
}

// NewOriginalFacts seals one acquisition record. The digest covers every
// field except the digest itself, so any later edit is detectable.
func NewOriginalFacts(in OriginalInput) (OriginalFacts, error) {
	if in.TitleID < 1 || in.SlotID < 1 || strings.TrimSpace(in.ReleaseRef) == "" || in.AcceptedAt < 1 {
		return OriginalFacts{}, fmt.Errorf("%w: title, slot, release ref and accepted time are required", ErrOriginalInvalid)
	}
	facts := OriginalFacts{
		AcquisitionID:  AcquisitionIDFor(in.SlotID, in.ReleaseRef),
		TitleID:        in.TitleID,
		SlotID:         in.SlotID,
		ReleaseRef:     in.ReleaseRef,
		Protocol:       in.Protocol,
		OriginalTitle:  in.OriginalTitle,
		SizeBytes:      in.SizeBytes,
		PolicyRevision: in.PolicyRevision,
		AcceptedAt:     in.AcceptedAt,
		Languages:      []string{},
	}
	if in.Parsed != nil {
		q := in.Parsed.Quality
		facts.QualityCode = q.Code
		facts.Source = q.Source
		facts.Resolution = q.Resolution
		facts.Modifier = q.Modifier
		facts.ReleaseRevision = fmt.Sprintf("%d:%d:%t", q.Revision.Real, q.Revision.Version, q.Revision.IsRepack)
		facts.Edition = in.Parsed.Edition
		facts.ReleaseGroup = in.Parsed.ReleaseGroup
		facts.Year = in.Parsed.Year
		facts.Languages = canonicalLanguages(in.Parsed.Languages)
	}
	if err := facts.Validate(); err != nil {
		return OriginalFacts{}, err
	}
	facts.EvidenceDigest = facts.digest()
	return facts, nil
}

func canonicalLanguages(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, lang := range in {
		if lang == "" || seen[lang] {
			continue
		}
		seen[lang] = true
		out = append(out, lang)
	}
	sort.Strings(out)
	return out
}

// digest hashes the canonical JSON of the record with its digest cleared.
func (f OriginalFacts) digest() string {
	copy := f
	copy.EvidenceDigest = ""
	if copy.Languages == nil {
		copy.Languages = []string{}
	}
	data, err := json.Marshal(copy)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Validate refuses malformed or unbounded evidence, and any record whose
// stored digest does not match its bytes.
func (f OriginalFacts) Validate() error {
	switch {
	case f.AcquisitionID == "" || len(f.AcquisitionID) != 64:
		return fmt.Errorf("%w: acquisition id", ErrOriginalInvalid)
	case f.TitleID < 1 || f.SlotID < 1:
		return fmt.Errorf("%w: title and slot", ErrOriginalInvalid)
	case strings.TrimSpace(f.ReleaseRef) == "" || len(f.ReleaseRef) > 512:
		return fmt.Errorf("%w: release ref", ErrOriginalInvalid)
	case f.AcceptedAt < 1:
		return fmt.Errorf("%w: accepted time", ErrOriginalInvalid)
	case f.SizeBytes < 0 || f.PolicyRevision < 0 || f.Resolution < 0:
		return fmt.Errorf("%w: negative numeric field", ErrOriginalInvalid)
	case len(f.OriginalTitle) > 4096 || !utf8.ValidString(f.OriginalTitle):
		return fmt.Errorf("%w: original title", ErrOriginalInvalid)
	case len(f.Languages) > 64:
		return fmt.Errorf("%w: too many languages", ErrOriginalInvalid)
	}
	for i, lang := range f.Languages {
		if lang == "" || len(lang) > 64 || !utf8.ValidString(lang) {
			return fmt.Errorf("%w: language %q", ErrOriginalInvalid, lang)
		}
		if i > 0 && lang <= f.Languages[i-1] {
			return fmt.Errorf("%w: languages not canonical", ErrOriginalInvalid)
		}
	}
	if f.AcquisitionID != AcquisitionIDFor(f.SlotID, f.ReleaseRef) {
		return fmt.Errorf("%w: acquisition id does not bind slot and release", ErrOriginalInvalid)
	}
	if f.EvidenceDigest != "" && f.EvidenceDigest != f.digest() {
		return fmt.Errorf("%w: evidence digest mismatch", ErrOriginalInvalid)
	}
	return nil
}

// SameRelease reports whether two records name the same acquisition. It is
// false for empty identities, so a missing identity never matches.
func (f OriginalFacts) SameRelease(other OriginalFacts) bool {
	return f.AcquisitionID != "" && f.AcquisitionID == other.AcquisitionID
}

// MarshalOriginal is the canonical stored body of one record.
func MarshalOriginal(facts OriginalFacts) ([]byte, error) {
	if err := facts.Validate(); err != nil {
		return nil, err
	}
	sealed := facts
	sealed.EvidenceDigest = facts.digest()
	if sealed.Languages == nil {
		sealed.Languages = []string{}
	}
	return json.Marshal(sealed)
}

// UnmarshalOriginal reads one stored record and re-verifies its digest, so a
// tampered or truncated body is refused instead of trusted.
func UnmarshalOriginal(data []byte) (OriginalFacts, error) {
	var facts OriginalFacts
	if err := json.Unmarshal(data, &facts); err != nil {
		return OriginalFacts{}, fmt.Errorf("%w: %v", ErrOriginalInvalid, err)
	}
	if facts.Languages == nil {
		facts.Languages = []string{}
	}
	if facts.EvidenceDigest == "" {
		return OriginalFacts{}, fmt.Errorf("%w: missing evidence digest", ErrOriginalInvalid)
	}
	if err := facts.Validate(); err != nil {
		return OriginalFacts{}, err
	}
	return facts, nil
}
