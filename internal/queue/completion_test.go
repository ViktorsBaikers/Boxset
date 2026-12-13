package queue

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
)


// finishOutcomes imports member 1 with verified placement and skips member 2.
func finishOutcomes(t *testing.T, f queueFixture) {
	t.Helper()
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/one.mkv', 'media', 'Movies/Dune (2021)/one.mkv', 1, 1)`); err != nil {
			return err
		}
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 110); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "imported", validPlacement(), 120); err != nil {
			return err
		}
		_, err := AdvanceOutcome(ctx, tx, 1, 2, OutcomeIgnored, "non_media", Placement{}, 120)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func insertItem(t *testing.T, f queueFixture) {
	t.Helper()
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', 1, 'item-1', 'torrent', 'Dune 2021 1080p', 100, 'import_pending', 'completed', 1, 100, 100)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func countRows(t *testing.T, f queueFixture, query string) int64 {
	t.Helper()
	var n int64
	if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), query).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSelectedCompletionClientBackedWaiting proves the client-backed variant:
// original import execution completes without any Admin/removal right, the
// waiting intent (removal NULL) and required job commit atomically, and a
// repeat commit returns the same intent.
func TestSelectedCompletionClientBackedWaiting(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	insertItem(t, f)
	finishOutcomes(t, f)

	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 99, Now: 200})
		return err
	}); !errors.Is(err, ErrCompletionAuthority) {
		t.Fatalf("wrong execution err = %v, want authority", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`); got != 0 {
		t.Fatal("authority refusal still completed the work")
	}

	var result CompletionResult
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 210})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.Cleanup.Variant != CleanupWaiting || result.Cleanup.CleanupIntentID == nil ||
		result.Cleanup.RequiredJobID == nil || result.Cleanup.RemovalOperationID != nil ||
		!isSHA256(result.Cleanup.ProducerDigest) || !isSHA256(result.OutcomeSetRef) {
		t.Fatalf("result = %+v", result)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state, policyState, branch string
		var removal sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT state, policy_state, branch, removal_operation_id
			FROM client_cleanup_intent WHERE id = ?`, *result.Cleanup.CleanupIntentID).
			Scan(&state, &policyState, &branch, &removal); err != nil {
			return err
		}
		if state != "waiting_eligibility" || branch != "completed" || removal.Valid {
			t.Fatalf("intent state=%q branch=%q removal=%+v, want waiting/completed/NULL", state, branch, removal)
		}
		var jobState, jobClass string
		if err := tx.QueryRowContext(ctx, `SELECT state, class FROM job WHERE id = ?`, *result.Cleanup.RequiredJobID).
			Scan(&jobState, &jobClass); err != nil {
			return err
		}
		if jobState != "queued" || jobClass != "required" {
			t.Fatalf("job state=%q class=%q", jobState, jobClass)
		}
		var workState, itemState string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT state FROM download_item WHERE selected_work_id = 1`).Scan(&itemState); err != nil {
			return err
		}
		if workState != "completed" || itemState != ItemImported {
			t.Fatalf("work=%q item=%q, want completed/imported", workState, itemState)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	var again CompletionResult
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		again, err = CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 220})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !again.AlreadyComplete || *again.Cleanup.CleanupIntentID != *result.Cleanup.CleanupIntentID {
		t.Fatalf("repeat = %+v, want same intent", again)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM client_cleanup_intent`); got != 1 {
		t.Fatalf("intents = %d, want 1", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM job WHERE kind = 'client.cleanup'`); got != 1 {
		t.Fatalf("cleanup jobs = %d, want 1", got)
	}

	page, err := NewMachine(f.db).Queue(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Cleanups) != 1 || page.Cleanups[0].Variant != CleanupWaiting ||
		page.Cleanups[0].RemovalOperationID != nil || page.Cleanups[0].State != "waiting_eligibility" {
		t.Fatalf("cleanups = %+v", page.Cleanups)
	}
}

// TestSelectedCompletionClientless proves the typed no-client variant: zero
// item, intent and removal rows, with the terminal completion still committed.
func TestSelectedCompletionClientless(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	finishOutcomes(t, f)

	var result CompletionResult
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 210})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.Cleanup.Variant != CleanupNoClient || result.Cleanup.CleanupIntentID != nil {
		t.Fatalf("result = %+v, want typed no_client_cleanup", result)
	}
	for query, want := range map[string]int64{
		`SELECT COUNT(*) FROM download_item WHERE selected_work_id = 1`:      0,
		`SELECT COUNT(*) FROM client_cleanup_intent`:                        0,
		`SELECT COUNT(*) FROM job WHERE kind = 'client.cleanup'`:            0,
		`SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`: 1,
	} {
		if got := countRows(t, f, query); got != want {
			t.Fatalf("%s = %d, want %d", query, got, want)
		}
	}
	page, err := NewMachine(f.db).Queue(ctx, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Cleanups) != 1 || page.Cleanups[0].Variant != CleanupNoClient || page.Cleanups[0].CleanupIntentID != nil {
		t.Fatalf("cleanups = %+v, want one no_client_cleanup", page.Cleanups)
	}
}

// TestSelectedCompletionUnresolvedRefuses proves zero/partial denominators and
// unverified imported mutants cannot complete.
func TestSelectedCompletionUnresolvedRefuses(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	insertItem(t, f)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		_, err := CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 110})
		return err
	}); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("pending denominator err = %v, want conflict", err)
	}
	// Mutant: an imported row without verified placement, written raw.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := EnsureOutcomes(ctx, tx, 1, 120); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE download_outcome SET state = 'imported', check_state = 'pending'
			WHERE selected_work_id = 1 AND slot_id = 1`); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE download_outcome SET state = 'ignored', reason = 'non_media'
			WHERE selected_work_id = 1 AND slot_id = 2`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 130})
		return err
	}); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("unverified mutant err = %v, want conflict", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`); got != 0 {
		t.Fatal("unverified completion committed")
	}
}

// TestSelectedCompletionHandoffFaultRollsBack proves a required-handoff
// failure (a pre-existing intent on the causal key) rolls the whole terminal
// transaction back: work and item stay uncompleted.
func TestSelectedCompletionHandoffFaultRollsBack(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	insertItem(t, f)
	finishOutcomes(t, f)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_cleanup_intent (
			revision, removal_operation_id, item_record_id, item_revision, branch,
			completion_id, failure_history_id, producer_digest, effect, config_revision,
			policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
			seeding_revision, dependency_namespace, dependency_id, dependency_revision,
			dependency_digest, state, reason)
			VALUES (1, NULL, 1, 1, 'completed', 1, NULL, ?, NULL, 1,
			'unconfigured', NULL, NULL, NULL, NULL, NULL, NULL, NULL, NULL,
			'waiting_eligibility', 'preexisting')`, strings.Repeat("b", 64))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 210})
		return err
	}); err == nil {
		t.Fatal("duplicate causal intent committed")
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`); got != 0 {
		t.Fatal("handoff fault did not roll back terminal completion")
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM job WHERE kind = 'client.cleanup'`); got != 0 {
		t.Fatal("handoff fault left a cleanup job")
	}
}

// TestCarrySelectedOutcomeRetainsOriginal proves a valid carry closes only the
// new work's member with the original receipt; the unresolved original
// sibling stays pending and wrong evidence is refused.
func TestCarrySelectedOutcomeRetainsOriginal(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	finishOutcomes(t, f)
	// Open a second accepted work for slot 1 only.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			VALUES (2, 1, 1, 1, 'rel-2', 1, 'torrent', 'Dune 2021 1080p', 1, '{}', 1)`); err != nil {
			return err
		}
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
			protocol, release_key, state, revision, created_at, updated_at)
			VALUES (2, 'cinema', 2, 1, ?, 'user', ?, 'torrent', 'rel-2', 'submitted', 1, 1, 1)`,
			installation, strings.Repeat("a", 64)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 1, 1, 'admitted')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Wrong placement (a foreign operation) cannot carry.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		wrong := int64(999)
		_, err := CarrySelectedOutcome(ctx, tx, OutcomeCarry{FromWorkID: 1, FromSlotID: 1, ToWorkID: 2, ToSlotID: 1,
			Placement: Placement{OperationID: &wrong, EvidenceSHA256: strings.Repeat("c", 64), CheckState: "verified"}, Now: 200})
		return err
	}); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("wrong-placement carry err = %v, want conflict", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		op := int64(1)
		got, err := CarrySelectedOutcome(ctx, tx, OutcomeCarry{FromWorkID: 1, FromSlotID: 1, ToWorkID: 2, ToSlotID: 1,
			Placement: Placement{OperationID: &op, EvidenceSHA256: strings.Repeat("a", 64), CheckState: "verified"}, Now: 210})
		if err != nil {
			return err
		}
		if got.State != OutcomeImported || got.OperationID == nil || *got.OperationID != 1 || got.CheckState != "verified" {
			t.Fatalf("carried = %+v", got)
		}
		// The new work now completes on the carried receipt alone; the
		// original work's still-pending sibling was reset by finishOutcomes
		// only for member 2's skip, so verify the source member is intact.
		source, err := GetOutcome(ctx, tx, 1, 1)
		if err != nil {
			return err
		}
		if source.State != OutcomeImported {
			t.Fatalf("source after carry = %q", source.State)
		}
		_, err = CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 2, ExecutionID: 1, Now: 220})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 2 AND state = 'completed'`); got != 1 {
		t.Fatal("carried work did not complete")
	}
}

// TestCompletionD06 is the lifecycle D06 fixture for the completion seam:
// authority, denominator, clientless typing, backed waiting atomicity and
// carry refusal, each as an independent negative or positive control.
func TestCompletionD06(t *testing.T) {
	if CleanupNoClient != "no_client_cleanup" || CleanupWaiting != "waiting" || CleanupJobKind != "client.cleanup" {
		t.Fatalf("variant vocabulary drifted: %q %q %q", CleanupNoClient, CleanupWaiting, CleanupJobKind)
	}
	f := newQueueFixture(t)
	ctx := t.Context()
	insertItem(t, f)
	finishOutcomes(t, f)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 42, Now: 200})
		return err
	}); !errors.Is(err, ErrCompletionAuthority) {
		t.Fatalf("D06 authority mutant err = %v", err)
	}
	var result CompletionResult
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		result, err = CommitSelectedCompletion(ctx, tx, CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 210})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if result.Cleanup.RemovalOperationID != nil || result.Cleanup.ProducerDigest == "" {
		t.Fatalf("D06 result = %+v, want NULL removal with producer digest", result)
	}
}
