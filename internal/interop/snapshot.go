package interop

import (
	"fmt"
	"sort"
	"strings"
)

// Membership snapshot: the typed, bounded roster one sync round reconciles.
// Only a complete enumeration may become a snapshot; a partial or failed
// read is an error and preserves the last-good active snapshot untouched.

const maxMembershipRows = 500000

// MemberRow is one typed membership/monitoring fact for one source entity.
type MemberRow struct {
	SourceID  string `json:"sourceId"`
	Present   bool   `json:"present"`
	Monitored bool   `json:"monitored"`
}

// MembershipSnapshot is a sorted, digested complete roster for one instance.
type MembershipSnapshot struct {
	InstanceID string
	Rows       []MemberRow
	Digest     string
	Complete   bool
}

func memberRowDigest(r MemberRow) string {
	return digestOf([]byte(fmt.Sprintf("%s|%t|%t", r.SourceID, r.Present, r.Monitored)))
}

// BuildMembershipSnapshot validates and digests a complete roster. A
// non-complete roster, a duplicate source id or an over-bound roster is
// refused: partial input never activates as an empty catalogue.
func BuildMembershipSnapshot(instanceID string, rows []MemberRow, complete bool) (MembershipSnapshot, error) {
	if instanceID == "" || len(instanceID) > 128 {
		return MembershipSnapshot{}, ErrInvalid
	}
	if !complete {
		return MembershipSnapshot{}, ErrInvalid
	}
	if len(rows) > maxMembershipRows {
		return MembershipSnapshot{}, ErrInvalid
	}
	sorted := make([]MemberRow, len(rows))
	copy(sorted, rows)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].SourceID < sorted[j].SourceID })
	var b strings.Builder
	seen := make(map[string]bool, len(sorted))
	for _, r := range sorted {
		if r.SourceID == "" || len(r.SourceID) > 128 || seen[r.SourceID] {
			return MembershipSnapshot{}, ErrInvalid
		}
		seen[r.SourceID] = true
		b.WriteString(memberRowDigest(r))
		b.WriteByte('\n')
	}
	return MembershipSnapshot{
		InstanceID: instanceID, Rows: sorted,
		Digest: digestOf([]byte(b.String())), Complete: true,
	}, nil
}
