package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// fakeCleanupDriver is the real Driver seam with scripted truth: Remove
// applies unless removeErr is set, Locate reports presence until applied.
type fakeCleanupDriver struct {
	present   bool
	removeErr error
	removes   int
}

func (d *fakeCleanupDriver) Test(context.Context) error { return nil }

func (d *fakeCleanupDriver) Add(context.Context, client.Submission, client.Artifact) (client.ItemRef, error) {
	return client.ItemRef{}, errors.New("unused")
}

func (d *fakeCleanupDriver) Locate(_ context.Context, ref client.ItemRef) (client.SelectedMember, error) {
	if !d.present {
		return client.SelectedMember{}, client.ErrItemNotFound
	}
	return client.SelectedMember{ItemRef: ref}, nil
}

func (d *fakeCleanupDriver) Sync(context.Context) ([]client.SelectedMember, error) {
	return nil, nil
}

func (d *fakeCleanupDriver) Remove(context.Context, client.ItemRef) error {
	d.removes++
	if d.removeErr != nil {
		return d.removeErr
	}
	d.present = false
	return nil
}

type cleanupSource struct{ driver client.Driver }

func (s cleanupSource) Driver(context.Context, string) (client.Driver, error) { return s.driver, nil }

func cleanupAttempt(intentID int64, attempts int) *jobs.Attempt {
	return &jobs.Attempt{
		Kind:     CleanupJobKind,
		Attempts: attempts,
		Params:   map[string]string{"cleanupIntentId": fmt.Sprint(intentID)},
	}
}

func cleanupHandlerFor(f queueFixture, driver client.Driver) jobs.Handler {
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(4000, 0) }
	return CleanupHandler(machine, func() CleanupDriverSource { return cleanupSource{driver: driver} })
}

// TestCleanupConsumesWaitingIntent proves the completed branch end to end:
// an actual 014 waiting intent under a saved record-only policy is admitted
// by the 018 owner, one real driver removal is sent, absence is verified,
// and the intent completes record_absent with the import untouched.
func TestCleanupConsumesWaitingIntent(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)
	driver := &fakeCleanupDriver{present: true}

	out := cleanupHandlerFor(f, driver).Run(t.Context(), cleanupAttempt(intentID, 3))
	if out.Result != jobs.Succeeded || out.Reason != "cleanup_removed" {
		t.Fatalf("outcome = %+v, want succeeded/cleanup_removed", out)
	}
	if driver.removes != 1 {
		t.Fatalf("removes = %d, want 1", driver.removes)
	}
	state, reason, removal, effect := intentRow(t, f, intentID)
	if state != RemovalStateComplete || reason != "record_absent" || !removal.Valid ||
		!effect.Valid || effect.String != RemovalRecordOnly {
		t.Fatalf("intent state=%q reason=%q removal=%+v effect=%+v", state, reason, removal, effect)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 1 {
		t.Fatalf("policy executions = %d, want the one admission", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`); got != 1 {
		t.Fatalf("import state changed by cleanup")
	}
	// Replay on the completed intent sends nothing more.
	again := cleanupHandlerFor(f, driver).Run(t.Context(), cleanupAttempt(intentID, 1))
	if again.Result != jobs.Succeeded || driver.removes != 1 {
		t.Fatalf("replay = %+v removes=%d, want succeeded with no resend", again, driver.removes)
	}
}

// TestCleanupFailedBranch proves the 016 failed-branch waiting intent is
// consumed through the same admission and send seam.
func TestCleanupFailedBranch(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	var installation string
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_config_saved_policy
			(client_id, branch, revision, config_revision, subject_kind, subject_id, installation_id, restore_epoch,
			 scope_revision, scope_digest, source_contract_sha256, capability_digest, effect, provenance_digest)
			VALUES ('cinema', 'failed', 1, 1, 'user', 1, ?, 1, 1, ?, ?, ?, ?, ?)`,
			installation, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), RemovalRecordOnly, strings.Repeat("d", 64))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(3000, 0) }
	machine.Failure = FailurePolicy{ReSearch: true}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: failedObservation("stalledDL")})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Failures) != 1 || report.Failures[0].CleanupIntentID < 1 {
		t.Fatalf("report = %+v, want one failed cleanup intent", report)
	}
	intentID := report.Failures[0].CleanupIntentID

	driver := &fakeCleanupDriver{present: true}
	out := cleanupHandlerFor(f, driver).Run(ctx, cleanupAttempt(intentID, 1))
	if out.Result != jobs.Succeeded || out.Reason != "cleanup_removed" || driver.removes != 1 {
		t.Fatalf("outcome = %+v removes=%d, want succeeded with one send", out, driver.removes)
	}
	if state, reason, _, _ := intentRow(t, f, intentID); state != RemovalStateComplete || reason != "record_absent" {
		t.Fatalf("intent state=%q reason=%q, want complete/record_absent", state, reason)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM client_cleanup_intent WHERE branch = 'failed'`); got != 1 {
		t.Fatalf("failed intents = %d, want the producer row", got)
	}
}

// TestCleanupUnknownReconcilesWithoutResend proves a failed send records
// unknown on the same operation, and reconciliation only observes: absent
// completes without a second send, present retries without sending.
func TestCleanupUnknownReconcilesWithoutResend(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)
	driver := &fakeCleanupDriver{present: true, removeErr: errors.New("connection reset")}

	handler := cleanupHandlerFor(f, driver)
	out := handler.Run(t.Context(), cleanupAttempt(intentID, 1))
	if out.Result != jobs.Unknown || out.Reason != "cleanup_unknown" {
		t.Fatalf("outcome = %+v, want unknown/cleanup_unknown", out)
	}
	if state, reason, removal, _ := intentRow(t, f, intentID); state != RemovalStateUnknown || reason != "removal_unknown" || !removal.Valid {
		t.Fatalf("intent state=%q reason=%q removal=%+v, want unknown on admitted op", state, reason, removal)
	}
	// Still present: reconciliation retries later, sends nothing.
	rec := handler.Reconcile(t.Context(), cleanupAttempt(intentID, 1))
	if rec.Result != jobs.Retry || rec.Reason != "cleanup_still_present" || driver.removes != 1 {
		t.Fatalf("reconcile = %+v removes=%d, want retry with no resend", rec, driver.removes)
	}
	// The send had in fact applied: absence completes, still one send.
	driver.present = false
	rec = handler.Reconcile(t.Context(), cleanupAttempt(intentID, 1))
	if rec.Result != jobs.Succeeded || rec.Reason != "cleanup_removed" || driver.removes != 1 {
		t.Fatalf("reconcile absent = %+v removes=%d, want succeeded with no resend", rec, driver.removes)
	}
	if state, _, _, _ := intentRow(t, f, intentID); state != RemovalStateComplete {
		t.Fatalf("intent state=%q, want complete", state)
	}
}

// TestCleanupDisabledAndExhausted proves no send happens for a disabled
// client (no admission either) and that the lifetime cap refuses a fourth
// charged attempt into separate review.
func TestCleanupDisabledAndExhausted(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE client_config SET enabled = 0 WHERE id = 'cinema'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	driver := &fakeCleanupDriver{present: true}
	out := cleanupHandlerFor(f, driver).Run(t.Context(), cleanupAttempt(intentID, 1))
	if out.Result != jobs.Retry || out.Reason != "cleanup_client_disabled" || driver.removes != 0 {
		t.Fatalf("disabled outcome = %+v removes=%d, want paced retry, no send", out, driver.removes)
	}
	if state, _, removal, _ := intentRow(t, f, intentID); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("disabled intent state=%q removal=%+v, want untouched waiting", state, removal)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 0 {
		t.Fatalf("disabled client admitted %d executions, want 0", got)
	}

	// Exhaustion: an already-admitted pending intent at attempt 4 sends
	// nothing and moves to review, leaving the import terminal.
	f2 := newQueueFixture(t)
	intentID2 := seedDisposalWaiting(t, f2, RemovalRecordOnly)
	if _, err := acceptRemoval(t, f2, intentID2, RemovalRecordOnly, 300); err != nil {
		t.Fatal(err)
	}
	driver2 := &fakeCleanupDriver{present: true}
	out = cleanupHandlerFor(f2, driver2).Run(t.Context(), cleanupAttempt(intentID2, cleanupMaxSends+1))
	if out.Result != jobs.Failed || out.Reason != "cleanup_exhausted" || driver2.removes != 0 {
		t.Fatalf("exhausted outcome = %+v removes=%d, want failed/exhausted, no send", out, driver2.removes)
	}
	if state, reason, _, _ := intentRow(t, f2, intentID2); state != "review" || reason != "cleanup_exhausted" {
		t.Fatalf("exhausted intent state=%q reason=%q, want review", state, reason)
	}
}

// TestCleanupNotEligibleAndPayloadHeld proves the evidenced blockers send
// nothing: no saved policy refuses eligibility, and a payload effect holds
// at admission because no verified mapping owner exists yet.
func TestCleanupNotEligibleAndPayloadHeld(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	insertItem(t, f)
	finishOutcomes(t, f)
	var intentID int64
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		result, err := CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 200})
		if err != nil {
			return err
		}
		intentID = *result.Cleanup.CleanupIntentID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	driver := &fakeCleanupDriver{present: true}
	out := cleanupHandlerFor(f, driver).Run(ctx, cleanupAttempt(intentID, 1))
	if out.Result != jobs.Failed || out.Reason != "cleanup_not_eligible" || driver.removes != 0 {
		t.Fatalf("no-policy outcome = %+v removes=%d, want failed/not_eligible, no send", out, driver.removes)
	}
	if state, _, removal, _ := intentRow(t, f, intentID); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("refused intent state=%q removal=%+v, want untouched", state, removal)
	}

	f2 := newQueueFixture(t)
	intentID2 := seedDisposalWaiting(t, f2, RemovalRecordAndPayload)
	driver2 := &fakeCleanupDriver{present: true}
	out = cleanupHandlerFor(f2, driver2).Run(t.Context(), cleanupAttempt(intentID2, 1))
	if out.Result != jobs.Failed || out.Reason != "cleanup_held" || driver2.removes != 0 {
		t.Fatalf("payload outcome = %+v removes=%d, want failed/held, no send", out, driver2.removes)
	}
	if state, _, removal, _ := intentRow(t, f2, intentID2); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("held intent state=%q removal=%+v, want untouched", state, removal)
	}
}

// TestCleanupD06 is the lifecycle D06 fixture for cleanup consumption:
// malformed params and a missing intent refuse without any send or write.
func TestCleanupD06(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)
	driver := &fakeCleanupDriver{present: true}
	handler := cleanupHandlerFor(f, driver)

	bad := handler.Run(t.Context(), &jobs.Attempt{Kind: CleanupJobKind, Attempts: 1, Params: map[string]string{}})
	if bad.Result != jobs.Failed || bad.Reason != "cleanup_invalid" {
		t.Fatalf("malformed outcome = %+v, want failed/cleanup_invalid", bad)
	}
	missing := handler.Run(t.Context(), cleanupAttempt(9999, 1))
	if missing.Result != jobs.Failed || missing.Reason != "cleanup_not_eligible" {
		t.Fatalf("missing outcome = %+v, want failed/cleanup_not_eligible", missing)
	}
	if driver.removes != 0 {
		t.Fatalf("D06 negatives sent %d removals, want 0", driver.removes)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 0 {
		t.Fatalf("D06 negatives admitted %d executions, want 0", got)
	}
	if state, _, removal, _ := intentRow(t, f, intentID); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("intent state=%q removal=%+v, want untouched waiting", state, removal)
	}
}

// TestCleanupRuntimeClaimsProducerJob proves the registered handler kind
// reaches a producer-enqueued client.cleanup job through the real jobs
// runtime, so the job can no longer die as handler_missing.
func TestCleanupRuntimeClaimsProducerJob(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)
	driver := &fakeCleanupDriver{present: true}

	runtime, err := jobs.New(f.db, jobs.Config{
		Boot: "cleanup-runtime-test", BackgroundSlots: 1,
		Log:     func(string, ...any) {},
		Publish: func(jobs.Event) {},
	}, []jobs.Handler{cleanupHandlerFor(f, driver)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = runtime.Stop(stopCtx)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for {
		state, _, _, _ := intentRow(t, f, intentID)
		if state == RemovalStateComplete {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("intent state = %q after runtime claim window, removes=%d", state, driver.removes)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if driver.removes != 1 {
		t.Fatalf("removes = %d, want 1 through the runtime", driver.removes)
	}
}
