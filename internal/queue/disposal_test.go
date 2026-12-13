package queue

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)

// seedDisposalWaiting builds a real client-backed waiting intent through
// CommitSelectedCompletion, with a saved policy of the given effect seeded
// first so the intent freezes the configured policy tuple.
func seedDisposalWaiting(t *testing.T, f queueFixture, effect string) int64 {
	t.Helper()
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
			VALUES ('cinema', 'completed', 1, 1, 'user', 1, ?, 1, 1, ?, ?, ?, ?, ?)`,
			installation, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), effect, strings.Repeat("d", 64))
		return err
	}); err != nil {
		t.Fatal(err)
	}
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
	return intentID
}

func acceptRemoval(t *testing.T, f queueFixture, intentID int64, effect string, now int64) (RemovalResult, error) {
	t.Helper()
	var result RemovalResult
	err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = AcceptRemoval(t.Context(), tx, RemovalRequest{CleanupIntentID: intentID, Effect: effect, Now: now})
		return err
	})
	return result, err
}

func intentRow(t *testing.T, f queueFixture, intentID int64) (state, reason string, removal sql.NullInt64, effect sql.NullString) {
	t.Helper()
	if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state, reason, removal_operation_id, effect
			FROM client_cleanup_intent WHERE id = ?`, intentID).Scan(&state, &reason, &removal, &effect)
	}); err != nil {
		t.Fatal(err)
	}
	return state, reason, removal, effect
}

// TestDisposalRecordOnlyAdmission proves the reachable branch: exact item
// and current saved policy admit a record-only ledger acceptance with no
// title/root/mapping, replay returns the same operation, and no removal
// row or driver-facing effect exists.
func TestDisposalRecordOnlyAdmission(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)

	result, err := acceptRemoval(t, f, intentID, RemovalRecordOnly, 300)
	if err != nil {
		t.Fatal(err)
	}
	if result.Replayed || result.RemovalOperationID < 1 || result.Effect != RemovalRecordOnly || result.State != RemovalStatePending {
		t.Fatalf("result = %+v", result)
	}
	if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
		var origin, opKind, resourceKind, branch, rights string
		var opID, resourceID, polRev, polCfgRev int64
		if err := tx.QueryRowContext(t.Context(), `SELECT origin, operation_kind, operation_id, resource_kind,
			resource_id, accepted_rights, client_policy_revision, client_policy_config_revision, client_policy_branch
			FROM auth_execution WHERE id = ?`, result.RemovalOperationID).
			Scan(&origin, &opKind, &opID, &resourceKind, &resourceID, &rights, &polRev, &polCfgRev, &branch); err != nil {
			return err
		}
		if origin != "client_policy" || opKind != "client_remove" || opID != intentID ||
			resourceKind != "client_item" || rights != "[]" || polRev != 1 || polCfgRev != 1 || branch != "completed" {
			t.Fatalf("execution = %s %s %d %s %d %s rev %d cfg %d branch %s", origin, opKind, opID, resourceKind, resourceID, rights, polRev, polCfgRev, branch)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	state, _, removal, effect := intentRow(t, f, intentID)
	if state != RemovalStatePending || !removal.Valid || removal.Int64 != result.RemovalOperationID ||
		!effect.Valid || effect.String != RemovalRecordOnly {
		t.Fatalf("intent state=%q removal=%+v effect=%+v", state, removal, effect)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM download_removal`); got != 0 {
		t.Fatalf("admission sent %d removal rows, want 0 (no driver effect)", got)
	}

	again, err := acceptRemoval(t, f, intentID, RemovalRecordOnly, 310)
	if err != nil {
		t.Fatal(err)
	}
	if !again.Replayed || again.RemovalOperationID != result.RemovalOperationID {
		t.Fatalf("replay = %+v, want same operation", again)
	}
	if _, err := acceptRemoval(t, f, intentID, RemovalRecordAndPayload, 320); !errors.Is(err, ErrRemovalConflict) {
		t.Fatalf("effect switch err = %v, want conflict", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 1 {
		t.Fatalf("policy executions = %d, want 1", got)
	}
}

// TestDisposalPayloadHeld proves the blocked branch with evidence: even
// under a payload saved policy, admission holds because the verified
// mapping (SLICE-013) is absent, admitting nothing.
func TestDisposalPayloadHeld(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordAndPayload)

	if _, err := acceptRemoval(t, f, intentID, RemovalRecordAndPayload, 300); !errors.Is(err, ErrRemovalHeld) {
		t.Fatalf("payload err = %v, want held", err)
	}
	state, _, removal, _ := intentRow(t, f, intentID)
	if state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("held intent state=%q removal=%+v, want waiting/NULL", state, removal)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 0 {
		t.Fatalf("held payload admitted %d executions, want 0", got)
	}

}

// TestDisposalAuthorityNegatives proves current-policy gating: no saved
// policy, a changed saved policy, and requested escalation beyond a
// record-only policy are all refused with the intent untouched.
func TestDisposalAuthorityNegatives(t *testing.T) {
	// No saved policy: completion freezes policy_state unconfigured.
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
	if _, err := acceptRemoval(t, f, intentID, RemovalRecordOnly, 300); !errors.Is(err, ErrRemovalAuthority) {
		t.Fatalf("unconfigured err = %v, want authority", err)
	}
	if state, _, removal, _ := intentRow(t, f, intentID); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("refused intent state=%q removal=%+v", state, removal)
	}

	// Changed saved policy after the intent froze its tuple (withdrawal).
	f2 := newQueueFixture(t)
	intentID2 := seedDisposalWaiting(t, f2, RemovalRecordOnly)
	if err := f2.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE client_config_saved_policy SET revision = 2 WHERE client_id = 'cinema' AND branch = 'completed'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := acceptRemoval(t, f2, intentID2, RemovalRecordOnly, 300); !errors.Is(err, ErrRemovalAuthority) {
		t.Fatalf("changed policy err = %v, want authority", err)
	}

	// Escalation: record-only policy can never admit payload.
	f3 := newQueueFixture(t)
	intentID3 := seedDisposalWaiting(t, f3, RemovalRecordOnly)
	if _, err := acceptRemoval(t, f3, intentID3, RemovalRecordAndPayload, 300); !errors.Is(err, ErrRemovalConflict) {
		t.Fatalf("escalation err = %v, want conflict", err)
	}
	if state, _, removal, _ := intentRow(t, f3, intentID3); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("escalated intent state=%q removal=%+v", state, removal)
	}
}

// TestClientRemovalRecordTruth proves recording keeps record-only truth
// separate: payload disposal on a record-only admission conflicts, a lost
// ack stays unknown on the same operation, and record absence completes
// as record_absent exactly once.
func TestClientRemovalRecordTruth(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)
	admitted, err := acceptRemoval(t, f, intentID, RemovalRecordOnly, 300)
	if err != nil {
		t.Fatal(err)
	}
	record := func(obs RemovalObservation) (RemovalResult, error) {
		var result RemovalResult
		err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			result, err = RecordRemoval(t.Context(), tx, obs)
			return err
		})
		return result, err
	}
	if _, err := record(RemovalObservation{CleanupIntentID: intentID, PayloadDisposed: true, Now: 310}); !errors.Is(err, ErrRemovalConflict) {
		t.Fatalf("payload-on-record err = %v, want conflict", err)
	}
	if state, _, _, _ := intentRow(t, f, intentID); state != RemovalStatePending {
		t.Fatalf("state = %q, want pending after refused recording", state)
	}
	unknown, err := record(RemovalObservation{CleanupIntentID: intentID, Unknown: true, Now: 320})
	if err != nil {
		t.Fatal(err)
	}
	if unknown.State != RemovalStateUnknown || unknown.RemovalOperationID != admitted.RemovalOperationID || unknown.Reason != "removal_unknown" {
		t.Fatalf("unknown = %+v", unknown)
	}
	done, err := record(RemovalObservation{CleanupIntentID: intentID, RecordAbsent: true, Now: 330})
	if err != nil {
		t.Fatal(err)
	}
	if done.State != RemovalStateComplete || done.Reason != "record_absent" || done.RemovalOperationID != admitted.RemovalOperationID {
		t.Fatalf("done = %+v", done)
	}
	if _, err := record(RemovalObservation{CleanupIntentID: intentID, RecordAbsent: true, Now: 340}); !errors.Is(err, ErrRemovalConflict) {
		t.Fatalf("second recording err = %v, want conflict", err)
	}
}

// TestRemovalD06 is the lifecycle D06 fixture for disposal: malformed
// requests, a missing intent and a missing tracked item each refuse or
// hold without admitting anything.
func TestRemovalD06(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedDisposalWaiting(t, f, RemovalRecordOnly)

	if _, err := acceptRemoval(t, f, intentID, "delete_everything", 300); !errors.Is(err, ErrRemovalInvalid) {
		t.Fatalf("bad effect err = %v, want invalid", err)
	}
	if _, err := acceptRemoval(t, f, 9999, RemovalRecordOnly, 300); !errors.Is(err, ErrRemovalInvalid) {
		t.Fatalf("missing intent err = %v, want invalid", err)
	}
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM download_item WHERE selected_work_id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := acceptRemoval(t, f, intentID, RemovalRecordOnly, 300); !errors.Is(err, ErrRemovalHeld) {
		t.Fatalf("missing item err = %v, want held", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 0 {
		t.Fatalf("D06 negatives admitted %d executions, want 0", got)
	}
	if state, _, removal, _ := intentRow(t, f, intentID); state != RemovalStateWaiting || removal.Valid {
		t.Fatalf("intent state=%q removal=%+v, want untouched waiting", state, removal)
	}
}
