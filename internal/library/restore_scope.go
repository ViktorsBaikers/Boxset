package library

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Scope-choice refusals. A stale, changed or unchecked choice grants
// no new effect: the caller refuses before any durable write.
var (
	ErrRestoreScopeInvalid   = errors.New("library: scope_invalid")
	ErrRestoreScopeStale     = errors.New("library: scope_stale")
	ErrRestoreScopeChanged   = errors.New("library: scope_changed")
	ErrRestoreScopeUnchecked = errors.New("library: scope_unchecked")
)

// MaxRestoreScopeAge bounds how long a dated horizon may be acted on. An
// observation older than this is no longer fresh evidence: refresh
// the horizon instead of replaying the choice against it.
const MaxRestoreScopeAge = 15 * time.Minute

// RestoreScopeRef is the immutable identity of one dated partition: a
// digest over the restore epoch and the sorted ids of each bucket.
// The same partition under the same epoch always yields the same
// ref; any membership change in any bucket changes it.
func RestoreScopeRef(epoch int64, checked, excluded, unknown []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%d", epoch)
	for _, bucket := range [][]string{checked, excluded, unknown} {
		ids := slices.Clone(bucket)
		slices.Sort(ids)
		for _, id := range ids {
			b.WriteByte('|')
			b.WriteString(id)
		}
		b.WriteByte(';')
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// CheckHistoricalAcquisitionScope rechecks one operator choice
// against the dated horizon report it was read from. The choice
// must name exactly the checked set: an excluded or unknown id is
// unchecked evidence that grants nothing, a missing or extra id
// means the scope changed under the reader, and a report checked
// too long ago (or dated by the choice differently) is stale. Only
// an exact, fresh, checked-only choice passes.
func CheckHistoricalAcquisitionScope(report HorizonReport, checkedIDs []string, checkedAt, now time.Time) error {
	if checkedAt.IsZero() || now.IsZero() || now.Before(checkedAt) {
		return fmt.Errorf("%w: check instants invalid", ErrRestoreScopeInvalid)
	}
	if !checkedAt.Equal(report.CheckedAt) {
		return fmt.Errorf("%w: choice was read from a different horizon", ErrRestoreScopeChanged)
	}
	if now.Sub(report.CheckedAt) > MaxRestoreScopeAge {
		return fmt.Errorf("%w: horizon older than %s", ErrRestoreScopeStale, MaxRestoreScopeAge)
	}
	inBucket := func(items []ClassifiedHorizonItem, id string) bool {
		for _, item := range items {
			if item.ID == id {
				return true
			}
		}
		return false
	}
	chosen := make(map[string]bool, len(checkedIDs))
	for _, id := range checkedIDs {
		if id == "" || chosen[id] {
			return fmt.Errorf("%w: duplicate or empty checked id", ErrRestoreScopeInvalid)
		}
		chosen[id] = true
		switch {
		case inBucket(report.Checked, id):
		case inBucket(report.Excluded, id), inBucket(report.Unknown, id):
			return fmt.Errorf("%w: %s is not checked evidence", ErrRestoreScopeUnchecked, id)
		default:
			return fmt.Errorf("%w: %s is not in the horizon", ErrRestoreScopeChanged, id)
		}
	}
	if len(chosen) != len(report.Checked) {
		return fmt.Errorf("%w: checked set differs from the horizon", ErrRestoreScopeChanged)
	}
	return nil
}
