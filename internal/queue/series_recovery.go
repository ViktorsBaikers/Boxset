// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Series unresolved recovery: retained members that are neither imported
// with every assigned target attested nor explicitly skipped stay visible
// with a truthful blocker class and next action. The report is derived
// from the durable selection status; a caller may supply a current
// client/root/member observation per unresolved member, which is the only
// way root-lost, root-changed, unreadable and zero-evidence classes are
// named. Reserving recovery charges the shared bounded affected-wait
// ledger under a key bound to the exact member and the observed evidence
// and environment revisions: the unchanged key dedupes, so unchanged
// ambiguity never becomes an endless probe, and a repaired environment
// (a changed revision) earns a fresh budget. Nothing here advances an
// outcome, fabricates a skip, completes the work, disposes a payload or
// writes a blocklist row; a locally blocked member is the installation's
// problem, never a strike against the release.
var ErrSeriesRecoveryInvalid = errors.New("queue: series recovery invalid")

const (
	SeriesBlockerUnknown     = "unknown"
	SeriesBlockerPartial     = "partial"
	SeriesBlockerZero        = "zero"
	SeriesBlockerUnmatched   = "unmatched"
	SeriesBlockerUnready     = "unready"
	SeriesBlockerNonMedia    = RecoveryNonMedia
	SeriesBlockerRejected    = "rejected"
	SeriesBlockerUnreadable  = "unreadable"
	SeriesBlockerRootChanged = "root_changed"
	SeriesBlockerRootLost    = "root_lost"
	SeriesBlockerProvenance  = "provenance"
)

// SeriesBlockerObservation is one caller-supplied current observation for
// one retained member: the blocker class it observed and the evidence and
// environment revisions that corroborate it. Both revisions must be
// positive; they are the identity that bounds retry.
type SeriesBlockerObservation struct {
	SlotID              int64  `json:"slotId"`
	Kind                string `json:"blockerKind"`
	Reason              string `json:"reason,omitempty"`
	EvidenceRevision    int64  `json:"evidenceRevision"`
	EnvironmentRevision int64  `json:"environmentRevision"`
}

// SeriesUnresolvedMember is one retained member that is not resolved,
// with its blocker classification and visible next action.
type SeriesUnresolvedMember struct {
	SlotID              int64            `json:"slotId"`
	Ordinal             int64            `json:"ordinal"`
	BlockerKind         string           `json:"blockerKind"`
	RecoveryKind        string           `json:"recoveryKind"`
	BlockerClass        string           `json:"blockerClass"`
	NextAction          string           `json:"nextAction"`
	Reason              string           `json:"reason,omitempty"`
	OutcomeState        string           `json:"outcomeState,omitempty"`
	Targets             int64            `json:"targets"`
	Attested            int64            `json:"attested"`
	EvidenceRevision    int64            `json:"evidenceRevision,omitempty"`
	EnvironmentRevision int64            `json:"environmentRevision,omitempty"`
	Key                 *RecoveryKey     `json:"key,omitempty"`
	Attempt             *RecoveryAttempt `json:"attempt,omitempty"`
	Charged             bool             `json:"charged"`
}

// SeriesRecoveryReport is the actionable view of one series selected
// work: resolved slots progress untouched, unresolved slots name their
// blocker and next action, and completeness is never claimed while any
// unresolved member remains.
type SeriesRecoveryReport struct {
	WorkID     int64                    `json:"selectedWorkId"`
	TitleID    int64                    `json:"titleId"`
	WorkState  string                   `json:"state"`
	Complete   bool                     `json:"complete"`
	Resolved   []int64                  `json:"resolved"`
	Unresolved []SeriesUnresolvedMember `json:"unresolved"`
}

func seriesRecoveryKind(kind string) (string, bool) {
	switch kind {
	case SeriesBlockerUnknown:
		return RecoverySelection, true
	case SeriesBlockerPartial, SeriesBlockerZero:
		return RecoveryIncomplete, true
	case SeriesBlockerUnmatched, SeriesBlockerProvenance:
		return RecoveryIdentity, true
	case SeriesBlockerUnready:
		return RecoveryProbe, true
	case SeriesBlockerNonMedia:
		return RecoveryNonMedia, true
	case SeriesBlockerRejected:
		return RecoveryUnsupported, true
	case SeriesBlockerUnreadable:
		return RecoveryPermission, true
	case SeriesBlockerRootChanged, SeriesBlockerRootLost:
		return RecoveryRoot, true
	}
	return "", false
}

func seriesMemberResolved(m SeriesMemberStatus) bool {
	if m.Skipped {
		return true
	}
	return m.OutcomeState == OutcomeImported && m.Targets > 0 && m.Attested >= m.Targets
}

// classifySeriesUnresolved derives the blocker class from durable rows
// alone. Classes that durable rows cannot prove (root state, readability,
// zero bytes) arrive only through an explicit observation.
func classifySeriesUnresolved(m SeriesMemberStatus) string {
	switch {
	case m.OutcomeState == OutcomeImporting:
		return SeriesBlockerUnknown
	case m.OutcomeState == OutcomeBlocked || m.OutcomeState == OutcomeFailed:
		if m.OutcomeReason == RecoveryNonMedia || m.Reason == RecoveryNonMedia {
			return SeriesBlockerNonMedia
		}
		return SeriesBlockerRejected
	case m.Attested > 0 && m.Attested < m.Targets:
		return SeriesBlockerPartial
	case m.OutcomeState == OutcomeImported:
		return SeriesBlockerProvenance
	case m.State == "held":
		return SeriesBlockerUnready
	case m.State == "ambiguous":
		return SeriesBlockerUnmatched
	case m.Targets == 0 && m.State == "pending":
		return SeriesBlockerZero
	default:
		return SeriesBlockerUnready
	}
}

func seriesNextAction(kind string, attempt *RecoveryAttempt) string {
	if attempt != nil {
		switch attempt.State {
		case RecoveryRunning, RecoveryUnknown:
			return "reconciling"
		case RecoveryReview:
			return "review"
		}
	}
	switch kind {
	case SeriesBlockerUnknown:
		return "reconciling"
	case SeriesBlockerRootChanged, SeriesBlockerRootLost:
		return "restore_root"
	case SeriesBlockerUnreadable:
		return "restore_access"
	case SeriesBlockerPartial, SeriesBlockerZero, SeriesBlockerUnready:
		return "retry_affected"
	default:
		return "review"
	}
}

// GetSeriesRecoveryReport derives the actionable unresolved view of one
// series selected work without writing anything. An observation naming a
// slot that is not retained, is already resolved, is duplicated, or
// carries an invalid kind or revision refuses the whole report.
func GetSeriesRecoveryReport(ctx context.Context, tx *sql.Tx, workID int64, observations []SeriesBlockerObservation) (SeriesRecoveryReport, error) {
	status, err := GetSeriesSelectionStatus(ctx, tx, workID)
	if err != nil {
		return SeriesRecoveryReport{}, err
	}
	bySlot := make(map[int64]SeriesBlockerObservation, len(observations))
	for _, o := range observations {
		if o.SlotID <= 0 {
			return SeriesRecoveryReport{}, fmt.Errorf("%w: observation slot", ErrSeriesRecoveryInvalid)
		}
		if _, ok := seriesRecoveryKind(o.Kind); !ok {
			return SeriesRecoveryReport{}, fmt.Errorf("%w: blocker kind %q", ErrSeriesRecoveryInvalid, o.Kind)
		}
		if o.EvidenceRevision <= 0 || o.EnvironmentRevision <= 0 {
			return SeriesRecoveryReport{}, fmt.Errorf("%w: observation revisions for slot %d", ErrSeriesRecoveryInvalid, o.SlotID)
		}
		if _, dup := bySlot[o.SlotID]; dup {
			return SeriesRecoveryReport{}, fmt.Errorf("%w: duplicate observation for slot %d", ErrSeriesRecoveryInvalid, o.SlotID)
		}
		bySlot[o.SlotID] = o
	}
	report := SeriesRecoveryReport{
		WorkID: workID, TitleID: status.TitleID, WorkState: status.WorkState,
		Resolved: []int64{}, Unresolved: []SeriesUnresolvedMember{},
	}
	for _, m := range status.Members {
		obs, observed := bySlot[m.SlotID]
		if seriesMemberResolved(m) {
			if observed {
				return SeriesRecoveryReport{}, fmt.Errorf("%w: slot %d is resolved", ErrSeriesRecoveryInvalid, m.SlotID)
			}
			report.Resolved = append(report.Resolved, m.SlotID)
			continue
		}
		kind := classifySeriesUnresolved(m)
		reason := m.Reason
		if reason == "" {
			reason = m.OutcomeReason
		}
		u := SeriesUnresolvedMember{
			SlotID: m.SlotID, Ordinal: m.Ordinal, BlockerKind: kind,
			OutcomeState: m.OutcomeState, Targets: m.Targets, Attested: m.Attested,
			Reason: reason,
		}
		if observed {
			kind = obs.Kind
			u.BlockerKind = kind
			u.EvidenceRevision = obs.EvidenceRevision
			u.EnvironmentRevision = obs.EnvironmentRevision
			if obs.Reason != "" {
				u.Reason = obs.Reason
			}
			key := RecoveryKey{
				OperationNamespace:  fmt.Sprintf("series_selection_recovery/%d", workID),
				OperationID:         m.SlotID,
				BlockerKind:         mustSeriesRecoveryKind(kind),
				EvidenceRevision:    obs.EvidenceRevision,
				EnvironmentRevision: obs.EnvironmentRevision,
			}
			u.Key = &key
		}
		u.RecoveryKind = mustSeriesRecoveryKind(kind)
		u.BlockerClass = RecoveryBlockerClass(u.RecoveryKind)
		u.NextAction = seriesNextAction(kind, nil)
		report.Unresolved = append(report.Unresolved, u)
	}
	for slot := range bySlot {
		found := false
		for _, m := range status.Members {
			if m.SlotID == slot {
				found = true
				break
			}
		}
		if !found {
			return SeriesRecoveryReport{}, fmt.Errorf("%w: observation for unretained slot %d", ErrSeriesRecoveryInvalid, slot)
		}
	}
	report.Complete = len(report.Unresolved) == 0
	return report, nil
}

func mustSeriesRecoveryKind(kind string) string {
	recoveryKind, _ := seriesRecoveryKind(kind)
	return recoveryKind
}

// ReserveSeriesRecovery charges one bounded recovery attempt for each
// observed unresolved member and returns the report with the attempts
// attached. An unchanged observation key returns the row already charged
// and charges nothing; an exhausted key parks its member in review
// instead of failing the batch. Resolved and unobserved members are
// never charged, and no outcome, skip, completion or blocklist row is
// written.
func ReserveSeriesRecovery(ctx context.Context, tx *sql.Tx, workID int64, observations []SeriesBlockerObservation, now int64) (SeriesRecoveryReport, error) {
	if now < 0 {
		return SeriesRecoveryReport{}, fmt.Errorf("%w: time", ErrSeriesRecoveryInvalid)
	}
	report, err := GetSeriesRecoveryReport(ctx, tx, workID, observations)
	if err != nil {
		return SeriesRecoveryReport{}, err
	}
	for i := range report.Unresolved {
		u := &report.Unresolved[i]
		if u.Key == nil {
			continue
		}
		attempt, charged, rerr := ReserveRecovery(ctx, tx, *u.Key, now)
		if rerr != nil {
			if errors.Is(rerr, ErrRecoveryExhausted) {
				a := attempt
				u.Attempt = &a
				u.Charged = false
				u.NextAction = seriesNextAction(u.BlockerKind, &a)
				continue
			}
			return SeriesRecoveryReport{}, rerr
		}
		a := attempt
		u.Attempt = &a
		u.Charged = charged
		u.NextAction = seriesNextAction(u.BlockerKind, &a)
	}
	return report, nil
}
