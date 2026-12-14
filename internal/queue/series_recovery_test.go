// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"database/sql"
	"errors"
	"testing"
)

// TestSeriesSelectionRecovery proves the actionable unresolved contract:
// the imported sibling is resolved and untouched, the pending sibling
// stays pending with a named blocker and next action, root observations
// charge the bounded ledger exactly once per unchanged key, exhaustion
// parks in review, and nothing completes, skips, disposes or strikes.
func TestSeriesSelectionRecovery(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	seedSeriesWorld(t, f, false)
	importSeriesMember(t, f, 1, 101, 1011, 1)

	read := func(fn func(tx *sql.Tx) error) {
		t.Helper()
		if err := f.db.Read(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	var report SeriesRecoveryReport
	read(func(tx *sql.Tx) error {
		var err error
		report, err = GetSeriesRecoveryReport(ctx, tx, 1, nil)
		return err
	})
	if report.Complete || len(report.Resolved) != 1 || report.Resolved[0] != 1 ||
		len(report.Unresolved) != 1 || report.Unresolved[0].SlotID != 2 ||
		report.Unresolved[0].BlockerKind != SeriesBlockerUnready ||
		report.Unresolved[0].BlockerClass != "local" ||
		report.Unresolved[0].NextAction != "retry_affected" {
		t.Fatalf("derived report = %+v, want slot 1 resolved, slot 2 unready/retry_affected", report)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM client_recovery_attempt`); got != 0 {
		t.Fatalf("read-only report charged %d attempts, want 0", got)
	}

	rootLost := []SeriesBlockerObservation{{SlotID: 2, Kind: SeriesBlockerRootLost, Reason: "root missing", EvidenceRevision: 5, EnvironmentRevision: 7}}
	reserve := func(obs []SeriesBlockerObservation, now int64) SeriesRecoveryReport {
		t.Helper()
		var rep SeriesRecoveryReport
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			rep, err = ReserveSeriesRecovery(ctx, tx, 1, obs, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return rep
	}
	rep := reserve(rootLost, 2000)
	if len(rep.Unresolved) != 1 {
		t.Fatalf("reserve report = %+v, want one unresolved", rep)
	}
	u := rep.Unresolved[0]
	if !u.Charged || u.Attempt == nil || u.Attempt.Ordinal != 1 || u.Attempt.DueAt != 2001 ||
		u.BlockerKind != SeriesBlockerRootLost || u.RecoveryKind != RecoveryRoot ||
		u.BlockerClass != "local" || u.NextAction != "restore_root" {
		t.Fatalf("root_lost reserve = %+v attempt %+v, want charged ordinal 1 due 2001 restore_root", u, u.Attempt)
	}
	key := *u.Key

	// Unchanged ambiguity dedupes: no endless probe, no second charge.
	rep = reserve(rootLost, 2001)
	if rep.Unresolved[0].Charged || countRows(t, f, `SELECT COUNT(*) FROM client_recovery_attempt`) != 1 {
		t.Fatalf("unchanged key re-charged: %+v", rep.Unresolved[0])
	}
	// A repaired environment is a changed key and earns a fresh budget;
	// spend it on slot 2 only, healthy slot 1 stays resolved throughout.
	rep = reserve([]SeriesBlockerObservation{{SlotID: 2, Kind: SeriesBlockerRootLost, EvidenceRevision: 5, EnvironmentRevision: 8}}, 2001)
	if !rep.Unresolved[0].Charged || rep.Unresolved[0].Attempt.Ordinal != 1 {
		t.Fatalf("changed environment did not charge fresh: %+v", rep.Unresolved[0])
	}

	for _, step := range []struct {
		reserveAt, beginAt, finishAt int64
		ordinal                      int64
	}{{2001, 2001, 2001, 1}, {2002, 2007, 2007, 2}, {2007, 2037, 2037, 3}} {
		rep = reserve(rootLost, step.reserveAt)
		got := rep.Unresolved[0]
		if got.Attempt == nil || got.Attempt.Ordinal != step.ordinal {
			t.Fatalf("cycle reserve = %+v, want ordinal %d", got.Attempt, step.ordinal)
		}
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := BeginRecovery(ctx, tx, key, step.ordinal, step.beginAt); err != nil {
				return err
			}
			_, err := FinishRecovery(ctx, tx, key, step.ordinal, step.finishAt, false)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	var spent int64
	read(func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM client_recovery_attempt
			WHERE operation_namespace = ? AND operation_id = 2 AND blocker_kind = 'root'
			  AND evidence_revision = 5 AND environment_revision = 7`, key.OperationNamespace).Scan(&spent)
	})
	if spent != RecoveryMaxAttempts {
		t.Fatalf("exhausted key spent %d, want %d", spent, RecoveryMaxAttempts)
	}
	rep = reserve(rootLost, 2100)
	if rep.Unresolved[0].Charged || rep.Unresolved[0].Attempt == nil ||
		rep.Unresolved[0].Attempt.State != RecoveryReview || rep.Unresolved[0].NextAction != "review" {
		t.Fatalf("exhausted reserve = %+v, want uncharged review", rep.Unresolved[0])
	}

	// Nothing fabricated: no completion, no skip, no disposal, no strike,
	// and the unresolved outcome is still pending.
	if _, err := commitSeries(t, f, "stale", 2200); err == nil {
		t.Fatal("completion committed with an unresolved member")
	}
	for name, query := range map[string]string{
		"blocklist":      `SELECT COUNT(*) FROM blocklist`,
		"skip receipts":  `SELECT COUNT(*) FROM series_skip_member`,
		"bin entries":    `SELECT COUNT(*) FROM fileplace_bin_entry`,
		"attempts total": `SELECT COUNT(*) FROM client_recovery_attempt`,
	} {
		want := int64(4) // 3 exhausted on env 7, 1 fresh on env 8
		if name != "attempts total" {
			want = 0
		}
		if got := countRows(t, f, query); got != want {
			t.Fatalf("%s = %d, want %d", name, got, want)
		}
	}
	read(func(tx *sql.Tx) error {
		outcome, err := GetOutcome(ctx, tx, 1, 2)
		if err != nil {
			return err
		}
		if outcome.State != OutcomePending {
			t.Fatalf("unresolved outcome = %q, want pending", outcome.State)
		}
		status, err := GetSeriesSelectionStatus(ctx, tx, 1)
		if err != nil {
			return err
		}
		if status.WorkState == "completed" {
			t.Fatal("work completed with an unresolved member")
		}
		return nil
	})

	// Stale or fabricated observations refuse before any charge.
	invalid := [][]SeriesBlockerObservation{
		{{SlotID: 1, Kind: SeriesBlockerRootLost, EvidenceRevision: 1, EnvironmentRevision: 1}},  // resolved slot
		{{SlotID: 99, Kind: SeriesBlockerRootLost, EvidenceRevision: 1, EnvironmentRevision: 1}}, // unretained
		{{SlotID: 2, Kind: SeriesBlockerRootLost, EvidenceRevision: 1, EnvironmentRevision: 1},
			{SlotID: 2, Kind: SeriesBlockerUnreadable, EvidenceRevision: 1, EnvironmentRevision: 1}}, // duplicate
		{{SlotID: 2, Kind: "bogus", EvidenceRevision: 1, EnvironmentRevision: 1}},
		{{SlotID: 2, Kind: SeriesBlockerRootLost, EvidenceRevision: 0, EnvironmentRevision: 1}},
	}
	for i, obs := range invalid {
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := ReserveSeriesRecovery(ctx, tx, 1, obs, 3000)
			return err
		})
		if !errors.Is(err, ErrSeriesRecoveryInvalid) {
			t.Fatalf("invalid observation %d err = %v, want series recovery invalid", i, err)
		}
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM client_recovery_attempt`); got != 4 {
		t.Fatalf("invalid observations charged attempts: total %d, want 4", got)
	}
}

// TestSeriesSelectionRecoveryClasses pins every named unresolved class to
// its derived or observed blocker kind.
func TestSeriesSelectionRecoveryClasses(t *testing.T) {
	cases := []struct {
		name string
		m    SeriesMemberStatus
		want string
	}{
		{"unknown", SeriesMemberStatus{State: "assigned", OutcomeState: OutcomeImporting, Targets: 1}, SeriesBlockerUnknown},
		{"partial", SeriesMemberStatus{State: "assigned", OutcomeState: OutcomePending, Targets: 2, Attested: 1}, SeriesBlockerPartial},
		{"zero", SeriesMemberStatus{State: "pending", OutcomeState: OutcomePending}, SeriesBlockerZero},
		{"unmatched", SeriesMemberStatus{State: "ambiguous", Reason: "season_unlabelled", OutcomeState: OutcomePending}, SeriesBlockerUnmatched},
		{"unready held", SeriesMemberStatus{State: "held", Reason: "waiting_for_title", OutcomeState: OutcomePending, Targets: 1}, SeriesBlockerUnready},
		{"unready assigned", SeriesMemberStatus{State: "assigned", OutcomeState: OutcomePending, Targets: 1}, SeriesBlockerUnready},
		{"nonmedia", SeriesMemberStatus{State: "ambiguous", OutcomeState: OutcomeBlocked, OutcomeReason: RecoveryNonMedia}, SeriesBlockerNonMedia},
		{"rejected", SeriesMemberStatus{State: "ambiguous", OutcomeState: OutcomeFailed, OutcomeReason: "quality_rejected"}, SeriesBlockerRejected},
		{"provenance", SeriesMemberStatus{State: "published", OutcomeState: OutcomeImported, Targets: 1}, SeriesBlockerProvenance},
	}
	for _, c := range cases {
		if got := classifySeriesUnresolved(c.m); got != c.want {
			t.Errorf("%s: classified %q, want %q", c.name, got, c.want)
		}
		if seriesMemberResolved(c.m) {
			t.Errorf("%s: unresolved case reads resolved", c.name)
		}
	}
	// Every observed class maps to a ledger-valid recovery kind.
	for _, kind := range []string{
		SeriesBlockerUnknown, SeriesBlockerPartial, SeriesBlockerZero, SeriesBlockerUnmatched,
		SeriesBlockerUnready, SeriesBlockerNonMedia, SeriesBlockerRejected, SeriesBlockerUnreadable,
		SeriesBlockerRootChanged, SeriesBlockerRootLost, SeriesBlockerProvenance,
	} {
		recoveryKind, ok := seriesRecoveryKind(kind)
		if !ok {
			t.Errorf("observed kind %q has no recovery mapping", kind)
			continue
		}
		key := RecoveryKey{OperationNamespace: "series_selection_recovery/1", OperationID: 2,
			BlockerKind: recoveryKind, EvidenceRevision: 1, EnvironmentRevision: 1}
		if err := key.Validate(); err != nil {
			t.Errorf("kind %q -> recovery %q invalid: %v", kind, recoveryKind, err)
		}
	}
	// Resolved is exactly: authored skip, or imported with every target attested.
	if !seriesMemberResolved(SeriesMemberStatus{OutcomeState: OutcomeIgnored, Skipped: true}) ||
		!seriesMemberResolved(SeriesMemberStatus{OutcomeState: OutcomeImported, Targets: 1, Attested: 1}) ||
		seriesMemberResolved(SeriesMemberStatus{OutcomeState: OutcomeImported, Targets: 1, Attested: 0}) {
		t.Fatal("resolved definition drifted")
	}
	// Root classes are local; content classes never read as environmental.
	if RecoveryBlockerClass(mustSeriesRecoveryKind(SeriesBlockerRootLost)) != "local" ||
		RecoveryBlockerClass(mustSeriesRecoveryKind(SeriesBlockerNonMedia)) != "content" {
		t.Fatal("blocker class mapping drifted")
	}
}
