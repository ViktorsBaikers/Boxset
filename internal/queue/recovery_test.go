package queue

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func recoveryKey(blocker string, evidence, environment int64) RecoveryKey {
	return RecoveryKey{
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		BlockerKind: blocker, EvidenceRevision: evidence, EnvironmentRevision: environment,
	}
}

func TestRecovery(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	key := recoveryKey(RecoveryRoot, 7, 10)

	reserve := func(k RecoveryKey, now int64) (RecoveryAttempt, bool, error) {
		var a RecoveryAttempt
		var created bool
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			a, created, err = ReserveRecovery(ctx, tx, k, now)
			return err
		})
		return a, created, err
	}
	transition := func(fn func(ctx context.Context, tx *sql.Tx) (RecoveryAttempt, error)) (RecoveryAttempt, error) {
		var a RecoveryAttempt
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			a, err = fn(ctx, tx)
			return err
		})
		return a, err
	}

	// Invalid keys refuse before any charge.
	bad := key
	bad.BlockerKind = "bogus"
	if _, _, err := reserve(bad, 1000); !errors.Is(err, ErrRecoveryInvalid) {
		t.Fatalf("bad blocker err = %v, want invalid", err)
	}
	bad = key
	bad.EvidenceRevision = 0
	if _, _, err := reserve(bad, 1000); !errors.Is(err, ErrRecoveryInvalid) {
		t.Fatalf("zero evidence err = %v, want invalid", err)
	}

	blocklistBefore := countRows(t, f, `SELECT COUNT(*) FROM blocklist`)

	// First relevant repair charges ordinal 1, due after the 1s backoff.
	a, created, err := reserve(key, 1000)
	if err != nil || !created || a.Ordinal != 1 || a.State != RecoveryReserved ||
		a.DueAt != 1001 || a.NextAction != "retry_affected" || a.BlockerClass != "local" {
		t.Fatalf("reserve1 = %+v created=%v err=%v", a, created, err)
	}
	// Unchanged ambiguity: the same key again charges nothing.
	again, created, err := reserve(key, 1000)
	if err != nil || created || again.Ordinal != 1 || again.Revision != a.Revision {
		t.Fatalf("unchanged reserve = %+v created=%v err=%v", again, created, err)
	}
	// Backoff cannot be skipped by early redelivery.
	if _, err := transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return BeginRecovery(c, tx, key, 1, 1000)
	}); !errors.Is(err, ErrRecoveryNotDue) {
		t.Fatalf("early begin err = %v, want not due", err)
	}
	a, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return BeginRecovery(c, tx, key, 1, 1001)
	})
	if err != nil || a.State != RecoveryRunning || a.NextAction != "reconciling" {
		t.Fatalf("begin = %+v err=%v", a, err)
	}
	// While running, reserve still dedupes on the latched row.
	again, created, err = reserve(key, 1002)
	if err != nil || created || again.State != RecoveryRunning {
		t.Fatalf("reserve while running = %+v created=%v err=%v", again, created, err)
	}

	// Unknown outcome: successor stays blocked until reconciliation.
	a, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return MarkRecoveryUnknown(c, tx, key, 1, 1003, "dispatch lost ack")
	})
	if err != nil || a.State != RecoveryUnknown || a.Reason != "dispatch lost ack" {
		t.Fatalf("unknown = %+v err=%v", a, err)
	}
	again, created, err = reserve(key, 1004)
	if err != nil || created || again.State != RecoveryUnknown || again.Ordinal != 1 {
		t.Fatalf("reserve under unknown latch = %+v created=%v err=%v", again, created, err)
	}
	if _, err := transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return BeginRecovery(c, tx, key, 2, 1010)
	}); !errors.Is(err, ErrRecoveryConflict) {
		t.Fatalf("begin uncharged ordinal2 err = %v, want conflict", err)
	}
	a, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return ReconcileRecovery(c, tx, key, 1, 1010, "no dispatch happened")
	})
	if err != nil || a.State != RecoveryReconciled {
		t.Fatalf("reconcile = %+v err=%v", a, err)
	}

	// Ordinal 2 charges only now, due after the 5s backoff; fail it.
	a, created, err = reserve(key, 1010)
	if err != nil || !created || a.Ordinal != 2 || a.DueAt != 1015 {
		t.Fatalf("reserve2 = %+v created=%v err=%v", a, created, err)
	}
	if _, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return BeginRecovery(c, tx, key, 2, 1015)
	}); err != nil {
		t.Fatal(err)
	}
	a, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return FinishRecovery(c, tx, key, 2, 1016, false)
	})
	if err != nil || a.State != RecoveryFailed || a.FinishedAt == nil || *a.FinishedAt != 1016 {
		t.Fatalf("finish2 = %+v err=%v", a, err)
	}

	// Ordinal 3 is the last charge, due after 30s; failing it parks in review.
	a, created, err = reserve(key, 1020)
	if err != nil || !created || a.Ordinal != 3 || a.DueAt != 1050 {
		t.Fatalf("reserve3 = %+v created=%v err=%v", a, created, err)
	}
	if _, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return BeginRecovery(c, tx, key, 3, 1050)
	}); err != nil {
		t.Fatal(err)
	}
	a, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return FinishRecovery(c, tx, key, 3, 1051, false)
	})
	if err != nil || a.State != RecoveryReview || a.NextAction != "review" {
		t.Fatalf("finish3 = %+v err=%v", a, err)
	}
	latest, created, err := reserve(key, 1060)
	if !errors.Is(err, ErrRecoveryExhausted) || created || latest.Ordinal != 3 {
		t.Fatalf("exhausted reserve = %+v created=%v err=%v", latest, created, err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM client_recovery_attempt
		WHERE operation_namespace = 'fileplace.file_operation' AND operation_id = 42
		  AND blocker_kind = 'root' AND evidence_revision = 7 AND environment_revision = 10`); got != 3 {
		t.Fatalf("charged rows = %d, want exactly 3", got)
	}

	// Relevant change = new evidence revision: a new key, fresh budget.
	freshKey := recoveryKey(RecoveryRoot, 8, 10)
	a, created, err = reserve(freshKey, 1100)
	if err != nil || !created || a.Ordinal != 1 || a.EvidenceRevision != 8 {
		t.Fatalf("relevant change reserve = %+v created=%v err=%v", a, created, err)
	}
	// Succeeding it makes later reserves on that key free no-ops.
	if _, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return BeginRecovery(c, tx, freshKey, 1, 1101)
	}); err != nil {
		t.Fatal(err)
	}
	a, err = transition(func(c context.Context, tx *sql.Tx) (RecoveryAttempt, error) {
		return FinishRecovery(c, tx, freshKey, 1, 1102, true)
	})
	if err != nil || a.State != RecoverySucceeded || a.NextAction != "none" {
		t.Fatalf("finish fresh = %+v err=%v", a, err)
	}
	again, created, err = reserve(freshKey, 1200)
	if err != nil || created || again.State != RecoverySucceeded {
		t.Fatalf("reserve after success = %+v created=%v err=%v", again, created, err)
	}

	// Content blockers classify apart from local ones.
	if RecoveryBlockerClass(RecoveryCorrupt) != "content" || RecoveryBlockerClass(RecoveryNonMedia) != "content" ||
		RecoveryBlockerClass(RecoverySpace) != "local" || RecoveryBlockerClass(RecoveryProbe) != "local" {
		t.Fatal("blocker class vocabulary drifted")
	}
	// No local failure above became a release blocklist row.
	if got := countRows(t, f, `SELECT COUNT(*) FROM blocklist`); got != blocklistBefore {
		t.Fatalf("blocklist rows changed %d -> %d on local recovery", blocklistBefore, got)
	}

	// Restart-safe: the spent ledger survives reopen on the same path.
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, f.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var reopened RecoveryAttempt
	var reopenedCreated bool
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		reopened, reopenedCreated, err = ReserveRecovery(ctx, tx, key, 2000)
		return err
	}); !errors.Is(err, ErrRecoveryExhausted) || reopenedCreated || reopened.Ordinal != 3 {
		t.Fatalf("reopen reserve = %+v created=%v err=%v", reopened, reopenedCreated, err)
	}
	page, err := NewMachine(db).Recoveries(ctx, 50)
	if err != nil || len(page.Items) != 4 {
		t.Fatalf("recovered page = %+v err=%v, want 4 charged rows", page, err)
	}
}

// TestRecoveryD06 pins the recovery vocabulary the lifecycle D06 fixture
// selects: blocker kinds, the 1/5/30s backoff and the exhausted-review end
// state of one full charge cycle.
func TestRecoveryD06(t *testing.T) {
	if RecoveryRoot != "root" || RecoverySpace != "space" || RecoveryNonMedia != "non_media" ||
		RecoveryReview != "review" || RecoveryUnknown != "unknown" {
		t.Fatal("recovery vocabulary drifted")
	}
	if RecoveryBackoffSeconds(1) != 1 || RecoveryBackoffSeconds(2) != 5 || RecoveryBackoffSeconds(3) != 30 ||
		RecoveryBackoffSeconds(0) != 0 || RecoveryBackoffSeconds(4) != 0 {
		t.Fatal("recovery backoff drifted from 1/5/30s")
	}
	f := newQueueFixture(t)
	ctx := t.Context()
	key := recoveryKey(RecoveryPermission, 3, 4)
	var a RecoveryAttempt
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		a, _, err = ReserveRecovery(ctx, tx, key, 5000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if a.BlockerClass != "local" || a.DueAt != 5001 {
		t.Fatalf("D06 reserve = %+v, want local due 5001", a)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM blocklist`); got != 0 {
		t.Fatalf("D06 local reserve wrote %d blocklist rows, want 0", got)
	}
}
