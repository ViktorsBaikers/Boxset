package connections

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Outcome history over committed records. Pure projection: no persistence
// of its own (the next migration ordinal is blocked), so producers hand
// Records in and readers get views whose counts never double-count a
// replayed identity and whose correlation reads unknown — never invented —
// when the original problem/report/artifact references are absent.

const (
	OutcomePartial     = "partial"
	OutcomeFollowUp    = "follow-up"
	OutcomeSettlement  = "settlement"
	OutcomeDigest      = "digest"
	OutcomeEvent       = "event"
	OutcomeReplacement = "replacement"
	OutcomeTest        = "test"
)

const (
	OutcomeDelivered = "delivered"
	OutcomeUnknown   = "unknown"
	OutcomeFailed    = "failed"
)

// Symptom states. Only SymptomFixed, an explicit verified fix, closes a
// symptom; publishing a replacement never does (PROH-002).
const (
	SymptomOpen     = "open"
	SymptomPersists = "persists"
	SymptomFixed    = "fixed"
)

var (
	ErrDeepLinkDenied  = errors.New("outcome_deep_link_denied")
	ErrDeepLinkInvalid = errors.New("outcome_deep_link_invalid")
)

const outcomeReadRight = "connections:read"

// Record is one committed outcome as history retains it. References are
// opaque ids ("problem:41"); a destination URL or credential is never a
// field here, so a view cannot leak one.
type Record struct {
	Identity         string    `json:"identity"`
	Kind             string    `json:"kind"`
	State            string    `json:"state"`
	DestinationID    int64     `json:"destinationId"`
	DestinationName  string    `json:"destinationName,omitempty"`
	Reason           string    `json:"reason,omitempty"`
	Selected         int       `json:"selected"`
	Completed        int       `json:"completed"`
	Skipped          int       `json:"skipped"`
	Remaining        int       `json:"remaining"`
	ProblemRef       string    `json:"problemRef,omitempty"`
	ReportRef        string    `json:"reportRef,omitempty"`
	ArtifactRef      string    `json:"artifactRef,omitempty"`
	Symptom          string    `json:"symptom,omitempty"`
	ReplacementAdded bool      `json:"replacementAdded,omitempty"`
	At               time.Time `json:"at"`
}

// Counts is one record's truthful selected/completed/skipped/remaining
// tally, or the summed tally over distinct accepted identities.
type Counts struct {
	Selected  int `json:"selected"`
	Completed int `json:"completed"`
	Skipped   int `json:"skipped"`
	Remaining int `json:"remaining"`
}

// View is one inspectable outcome: the record, its deduped counts (zero
// for a labelled duplicate), sanitized correlation and symptom truth.
type View struct {
	Record
	Counts           Counts `json:"counts"`
	Duplicate        bool   `json:"duplicate,omitempty"`
	CorrelationKnown bool   `json:"correlationKnown"`
	SymptomClosed    bool   `json:"symptomClosed"`
}

// Correlate projects records to views in order. The first record of an
// identity carries its counts; a replay (a digest repeating a partial's
// identity) is labelled Duplicate with zero counts so totals never
// double-count. References outside the id token shape drop to unknown.
func Correlate(records []Record) []View {
	seen := make(map[string]bool, len(records))
	views := make([]View, 0, len(records))
	for _, r := range records {
		v := View{Record: r}
		v.ProblemRef = safeRef(r.ProblemRef)
		v.ReportRef = safeRef(r.ReportRef)
		v.ArtifactRef = safeRef(r.ArtifactRef)
		v.CorrelationKnown = v.ProblemRef != "" || v.ReportRef != "" || v.ArtifactRef != ""
		v.SymptomClosed = r.Symptom == SymptomFixed
		if r.Identity != "" && seen[r.Identity] {
			v.Duplicate = true
		} else {
			seen[r.Identity] = true
			v.Counts = Counts{Selected: r.Selected, Completed: r.Completed, Skipped: r.Skipped, Remaining: r.Remaining}
		}
		views = append(views, v)
	}
	return views
}

// Totals sums counts over distinct accepted identities only.
func Totals(records []Record) Counts {
	var out Counts
	seen := make(map[string]bool, len(records))
	for _, r := range records {
		if r.Identity != "" {
			if seen[r.Identity] {
				continue
			}
			seen[r.Identity] = true
		}
		out.Selected += r.Selected
		out.Completed += r.Completed
		out.Skipped += r.Skipped
		out.Remaining += r.Remaining
	}
	return out
}

// FromAttempt maps one recorded connection test attempt to its history
// record. Correlation stays unknown: attempt rows carry no problem refs.
func FromAttempt(conn Connection, a Attempt) Record {
	state := OutcomeFailed
	switch a.Status {
	case AttemptDelivered:
		state = OutcomeDelivered
	case AttemptUnknown:
		state = OutcomeUnknown
	}
	return Record{
		Identity:        "connection-attempt:" + strconv.FormatInt(a.ID, 10),
		Kind:            OutcomeTest,
		State:           state,
		DestinationID:   conn.ID,
		DestinationName: conn.Name,
		Reason:          a.Reason,
		Selected:        1,
		Completed:       boolInt01(a.Status == AttemptDelivered),
		At:              a.At,
	}
}

// DeepLink is a resolved navigational link. Method and Action are fixed:
// opening it performs no action (no reopening, no repair, no replay).
type DeepLink struct {
	Path       string
	Method     string
	Action     string
	ReopenPath string
}

// ResolveDeepLink resolves one outcome under the configured base for an
// actor holding the read right. The base must carry no credential, query
// or fragment; only the outcome identity and sanitized correlation ids
// travel in the link.
func ResolveDeepLink(base string, v View, rights []string) (DeepLink, error) {
	if !hasRight(rights, outcomeReadRight) {
		return DeepLink{}, ErrDeepLinkDenied
	}
	prefix, err := deepLinkPrefix(base)
	if err != nil {
		return DeepLink{}, err
	}
	q := url.Values{}
	q.Set("outcome", v.Identity)
	if v.ProblemRef != "" {
		q.Set("problem", v.ProblemRef)
	}
	if v.ReportRef != "" {
		q.Set("report", v.ReportRef)
	}
	if v.ArtifactRef != "" {
		q.Set("artifact", v.ArtifactRef)
	}
	return DeepLink{
		Path:   prefix + "/notifications?" + q.Encode(),
		Method: "GET",
		Action: "none",
	}, nil
}

// ExplicitReopen is the separate, deliberate step: navigation to the
// owning problem flow with the original context. It creates no work; the
// owning flow authorizes and decides. A GET deep link never carries it.
func ExplicitReopen(v View, rights []string) (string, error) {
	if !hasRight(rights, outcomeReadRight) {
		return "", ErrDeepLinkDenied
	}
	if v.ProblemRef == "" {
		return "", fmt.Errorf("%w: correlation_unknown", ErrDeepLinkInvalid)
	}
	q := url.Values{"problem": {v.ProblemRef}}
	if v.ReportRef != "" {
		q.Set("report", v.ReportRef)
	}
	if v.ArtifactRef != "" {
		q.Set("artifact", v.ArtifactRef)
	}
	return "/requests?" + q.Encode(), nil
}

func hasRight(rights []string, right string) bool {
	for _, r := range rights {
		if r == right {
			return true
		}
	}
	return false
}

// safeRef keeps only opaque id tokens. Anything URL-shaped, credentialed
// or free-form reads as unknown rather than being echoed into a link.
func safeRef(ref string) string {
	if ref == "" || len(ref) > 128 {
		return ""
	}
	for _, c := range ref {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			c == ':', c == '-', c == '_', c == '.':
		default:
			return ""
		}
	}
	return ref
}

func deepLinkPrefix(base string) (string, error) {
	base = strings.TrimSpace(base)
	if base == "" || base == "/" {
		return "", nil
	}
	if strings.ContainsAny(base, "?#") {
		return "", fmt.Errorf("%w: base_query", ErrDeepLinkInvalid)
	}
	if strings.HasPrefix(base, "/") {
		if strings.Contains(base, "//") || strings.Contains(base, "..") {
			return "", fmt.Errorf("%w: base_path", ErrDeepLinkInvalid)
		}
		return strings.TrimSuffix(base, "/"), nil
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%w: base_origin", ErrDeepLinkInvalid)
	}
	return base + strings.TrimSuffix(u.Path, "/"), nil
}

func boolInt01(b bool) int {
	if b {
		return 1
	}
	return 0
}
