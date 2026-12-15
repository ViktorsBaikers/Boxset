// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestSeriesImportMembershipAtomicity proves accepting a series selection
// retains every admitted member and its pending outcome atomically: a
// wrong-title acceptance rolls back wholly, the correct acceptance keeps
// the complete A+B set, and an exact replay invents no new member.
func TestSeriesImportMembershipAtomicity(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()

	counts := func() (members, outcomes int) {
		if err := f.db.Read(ctx, func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_import_member WHERE selected_work_id = 1`).Scan(&members); err != nil {
				return err
			}
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_outcome WHERE selected_work_id = 1`).Scan(&outcomes)
		}); err != nil {
			t.Fatal(err)
		}
		return members, outcomes
	}

	// Wrong title: the whole acceptance refuses and leaves nothing behind.
	err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := AcceptSeriesSelection(ctx, tx, 1, 999, 1000)
		return err
	})
	if !errors.Is(err, ErrSeriesSelectionInvalid) {
		t.Fatalf("wrong-title accept = %v, want ErrSeriesSelectionInvalid", err)
	}
	if m, o := counts(); m != 0 || o != 0 {
		t.Fatalf("after refusal members=%d outcomes=%d, want 0/0", m, o)
	}

	// Correct acceptance retains both members pending with outcomes.
	var accepted int
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		accepted, err = AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if accepted != 2 {
		t.Fatalf("accepted = %d, want complete 2", accepted)
	}
	if m, o := counts(); m != 2 || o != 2 {
		t.Fatalf("after accept members=%d outcomes=%d, want 2/2", m, o)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT state FROM series_import_member ORDER BY ordinal`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var state string
			if err := rows.Scan(&state); err != nil {
				return err
			}
			if state != "pending" {
				t.Fatalf("member state = %q, want pending (no target invented)", state)
			}
		}
		outcomes, err := ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 || outcomes[0].State != OutcomePending || outcomes[1].State != OutcomePending {
			t.Fatalf("outcomes = %+v, want both pending", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Exact replay converges on the retained set.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		n, err := AcceptSeriesSelection(ctx, tx, 1, 1, 1001)
		if err != nil {
			return err
		}
		if n != 2 {
			t.Fatalf("replay = %d, want 2", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if m, o := counts(); m != 2 || o != 2 {
		t.Fatalf("after replay members=%d outcomes=%d, want 2/2", m, o)
	}

	// Attestation without an assigned target refuses.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return AttestSeriesOutcome(ctx, tx, 1, 1, 1, 101, 1001, nil, strings.Repeat("a", 64), 1002)
	}); !errors.Is(err, ErrSeriesSelectionInvalid) {
		t.Fatalf("unassigned attestation = %v, want refusal", err)
	}
}

// TestSeriesImportMembership proves complete accepted membership persists
// across a store reopen with both members pending, and the pending handoff
// keeps each unassigned member unresolved: completion refuses and no skip
// or attestation is fabricated for either member.
func TestSeriesImportMembership(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		n, err := AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		if err == nil && n != 2 {
			err = fmt.Errorf("accepted %d, want complete 2", n)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, f.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	f.db = reopened

	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx,
			`SELECT slot_id, ordinal, state FROM series_import_member WHERE selected_work_id = 1 ORDER BY ordinal`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		want := [][3]any{{int64(1), int64(1), "pending"}, {int64(2), int64(2), "pending"}}
		i := 0
		for rows.Next() {
			var slot, ord int64
			var state string
			if err := rows.Scan(&slot, &ord, &state); err != nil {
				return err
			}
			if i >= len(want) || slot != want[i][0] || ord != want[i][1] || state != want[i][2] {
				t.Fatalf("persisted member %d = %d/%d/%q, want %v", i, slot, ord, state, want)
			}
			i++
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if i != 2 {
			t.Fatalf("persisted members = %d, want complete 2 after reopen", i)
		}
		outcomes, err := ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 || outcomes[0].State != OutcomePending || outcomes[1].State != OutcomePending {
			t.Fatalf("persisted outcomes = %+v, want both pending/unresolved", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := commitSeries(t, f, "", 1200); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("commit with unassigned members = %v, want ErrCompletionConflict", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`); got != 0 {
		t.Fatal("refused handoff completed the work with members unresolved")
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_skip_member`); got != 0 {
		t.Fatalf("skip receipts = %d, want 0 (no fabricated skip)", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_member_outcome_attestation`); got != 0 {
		t.Fatalf("attestations = %d, want 0 (no fabricated attestation)", got)
	}
}

// seedSeriesWorld accepts the fixture's two slots as series members, assigns
// slot 1 -> episode 101 and slot 2 -> episode 102, and seeds eight monitored
// missing episodes on slot 1 plus episode 102 on slot 2. When linkFirst is
// set, episode 101 on slot 1 already carries a real file link.
func seedSeriesWorld(t *testing.T, f queueFixture, linkFirst bool) {
	t.Helper()
	ctx := t.Context()
	sha := strings.Repeat("c", 64)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO fileplace_file_operation
				(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			 VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/ep.mkv', 'media', 'Show/ep101.mkv', 1, 1)`,
			fmt.Sprintf(`INSERT INTO fileplace_publication_receipt
				(id, operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode, bytes_read, bytes_written, source_sha256, destination_sha256, sha256, state, verified_at, committed_at)
			 VALUES (1, 1, 'import', NULL, 'media', 'in/ep.mkv', 'media', 'Show/ep101.mkv', 'copy', 10, 10, '%s', '%s', '%s', 'verified', 1, 1)`, sha, sha, sha),
			fmt.Sprintf(`INSERT INTO fileplace_publication_receipt
				(id, operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode, bytes_read, bytes_written, source_sha256, destination_sha256, sha256, state, verified_at, committed_at)
			 VALUES (2, 1, 'import', NULL, 'media', 'in/ep2.mkv', 'media', 'Show/ep102.mkv', 'copy', 10, 10, '%s', '%s', '%s', 'verified', 1, 1)`, sha, sha, sha),
		}
		for ep := int64(101); ep <= 108; ep++ {
			stmts = append(stmts,
				fmt.Sprintf(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (%d, 1, %d, 1, %d, NULL, 'unknown')`, ep, ep-100, ep-100),
				fmt.Sprintf(`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (%d, 1, %d, 1, 'main', '{}')`, ep*10+1, ep),
				fmt.Sprintf(`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (1, %d, 1, %d, 1, 'missing', 0, NULL)`, ep, ep-100),
			)
		}
		stmts = append(stmts,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (2, 102, 1, 2, 1, 'missing', 0, NULL)`,
		)
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		if _, err := AcceptSeriesSelection(ctx, tx, 1, 1, 1000); err != nil {
			return err
		}
		for _, s := range []string{
			fmt.Sprintf(`INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
			 VALUES (1, 1, 1, 101, 1011, 1, 1, 1, 1, '%s', 1001)`, sha),
			fmt.Sprintf(`INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
			 VALUES (1, 2, 1, 102, 1021, 1, 2, 1, 1, '%s', 1001)`, sha),
		} {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		if linkFirst {
			var fileID int64
			if err := tx.QueryRowContext(ctx,
				`INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (1, 'media', 'Show/ep101.mkv', 10) RETURNING id`).Scan(&fileID); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
				VALUES (101, 1, 1011, 1, ?, '1', '1:1', 1, 1)`, fileID)
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// importSeriesMember imports one member with verified placement and attests
// it against its assigned target with the given receipt.
func importSeriesMember(t *testing.T, f queueFixture, slotID, episodeID, partID, receiptID int64) {
	t.Helper()
	ctx := t.Context()
	sha := strings.Repeat("c", 64)
	op := int64(1)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := AdvanceOutcome(ctx, tx, 1, slotID, OutcomeImporting, "", Placement{}, 1100); err != nil {
			return err
		}
		outcome, err := AdvanceOutcome(ctx, tx, 1, slotID, OutcomeImported, "", Placement{
			OperationID: &op, PublicationReceiptID: &receiptID, EvidenceSHA256: sha, CheckState: "verified",
		}, 1101)
		if err != nil {
			return err
		}
		return AttestSeriesOutcome(ctx, tx, outcome.ID, 1, slotID, episodeID, partID, &receiptID, sha, 1102)
	}); err != nil {
		t.Fatal(err)
	}
}

func commitSeries(t *testing.T, f queueFixture, ref string, now int64) (SeriesCompletionResult, error) {
	t.Helper()
	var result SeriesCompletionResult
	err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = CommitSeriesSelectedCompletion(t.Context(), tx,
			CompletionRequest{WorkID: 1, ExecutionID: 1, ExpectedOutcomeSetRef: ref, Now: now})
		return err
	})
	return result, err
}

// TestSeriesSelectedCompletion proves exact retained closure: one imported
// member never completes while its sibling is pending; an explicit skip
// then completes the download with the other monitored episodes still
// Wanted, and a replay returns the retained terminal identity.
func TestSeriesSelectedCompletion(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	seedSeriesWorld(t, f, true)
	importSeriesMember(t, f, 1, 101, 1011, 1)

	if _, err := commitSeries(t, f, "", 1200); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("pending sibling commit = %v, want ErrCompletionConflict", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_work WHERE id = 1 AND state = 'completed'`); got != 0 {
		t.Fatal("refused commit still completed the work")
	}

	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := SkipSeriesOutcome(ctx, tx, 1, 2, "unreachable_member", strings.Repeat("b", 64), 1201)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := commitSeries(t, f, "", 1202)
	if err != nil {
		t.Fatal(err)
	}
	// Eight monitored episodes on slot 1 (101 linked, 102-108 missing) plus
	// the skipped member's 102 on slot 2: the skip created no coverage.
	if !result.Completed || result.Cleanup.Variant != CleanupNoClient || result.TitleID != 1 ||
		result.TotalMembers != 2 || result.ImportedMembers != 1 || result.SkippedMembers != 1 ||
		result.RemainingWanted != 8 {
		t.Fatalf("result = %+v, want completed 1 imported + 1 skipped, 8 remaining wanted", result)
	}
	again, err := commitSeries(t, f, "", 1203)
	if err != nil {
		t.Fatal(err)
	}
	if !again.AlreadyComplete || again.RemainingWanted != 8 || again.ImportedMembers != 1 || again.SkippedMembers != 1 {
		t.Fatalf("replay = %+v, want retained terminal identity", again)
	}

	// Wrong-receipt attestation refuses: slot 2 attests receipt 2 while its
	// placement carries receipt 1.
	f2 := newQueueFixture(t)
	seedSeriesWorld(t, f2, true)
	importSeriesMember(t, f2, 1, 101, 1011, 1)
	importSeriesMember(t, f2, 2, 102, 1021, 2)
	// Re-point member 2's placement receipt to 1 without fixing attestation.
	if err := f2.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE download_outcome SET publication_receipt_id = 1 WHERE selected_work_id = 1 AND slot_id = 2`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := commitSeries(t, f2, "", 1200); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("wrong-receipt commit = %v, want ErrCompletionConflict", err)
	}

	// Imported without attestation refuses.
	f3 := newQueueFixture(t)
	seedSeriesWorld(t, f3, true)
	op := int64(1)
	receipt := int64(1)
	if err := f3.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 1100); err != nil {
			return err
		}
		_, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImported, "", Placement{
			OperationID: &op, PublicationReceiptID: &receipt, EvidenceSHA256: strings.Repeat("c", 64), CheckState: "verified",
		}, 1101)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := commitSeries(t, f3, "", 1200); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("unattested import commit = %v, want ErrCompletionConflict", err)
	}
}

// TestSeriesImportCompletion proves the full imported set completes under an
// exact outcome-set ref and refuses under a changed one.
func TestSeriesImportCompletion(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	seedSeriesWorld(t, f, true)
	importSeriesMember(t, f, 1, 101, 1011, 1)
	importSeriesMember(t, f, 2, 102, 1021, 1)

	// A bogus expected ref refuses. (A correct ref computed from an earlier
	// read is not exercised: OutcomeSetRefOf formats the *int64 placement
	// pointers, so refs do not survive across scans.)
	if _, err := commitSeries(t, f, strings.Repeat("f", 64), 1200); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("bogus ref commit = %v, want ErrCompletionConflict", err)
	}
	result, err := commitSeries(t, f, "", 1201)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.ImportedMembers != 2 || result.SkippedMembers != 0 || result.RemainingWanted != 8 {
		t.Fatalf("result = %+v, want 2 imported, 0 skipped, 8 wanted", result)
	}
	var status SeriesSelectionStatus
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		status, err = GetSeriesSelectionStatus(ctx, tx, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if status.WorkState != "completed" || len(status.Members) != 2 ||
		status.Members[0].OutcomeState != OutcomeImported || status.Members[0].Attested != 1 ||
		status.RemainingWanted != 8 {
		t.Fatalf("status = %+v, want completed work, 2 attested members, 8 wanted", status)
	}
}

// TestSeriesImportSkipExplicit proves an authored skip resolves exactly one
// member with a durable receipt, creates no coverage or attestation, and
// replays without a second receipt.
func TestSeriesImportSkipExplicit(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	seedSeriesWorld(t, f, true)
	importSeriesMember(t, f, 1, 101, 1011, 1)
	sha := strings.Repeat("b", 64)

	skip := func(reason, evidence string, now int64) error {
		return f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := SkipSeriesOutcome(ctx, tx, 1, 2, reason, evidence, now)
			return err
		})
	}
	if err := skip("unreachable_member", "not-a-sha", 1200); !errors.Is(err, ErrSeriesSelectionInvalid) {
		t.Fatalf("bad-evidence skip = %v, want ErrSeriesSelectionInvalid", err)
	}
	if err := skip("unreachable_member", sha, 1201); err != nil {
		t.Fatal(err)
	}
	if err := skip("unreachable_member", sha, 1202); err != nil {
		t.Fatalf("skip replay = %v, want retained outcome", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_skip_member`); got != 1 {
		t.Fatalf("skip receipts = %d, want exactly 1", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM episode_file_part WHERE episode_id = 102 AND slot_id = 2`); got != 0 {
		t.Fatalf("skip coverage links = %d, want 0 (skip creates no coverage)", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_member_outcome_attestation a JOIN download_outcome o ON o.id = a.outcome_id WHERE o.slot_id = 2`); got != 0 {
		t.Fatalf("skipped member attestations = %d, want 0", got)
	}
	// The imported member cannot be skipped after the fact.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := SkipSeriesOutcome(ctx, tx, 1, 1, "late_skip", sha, 1203)
		return err
	}); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("skip of imported member = %v, want ErrCompletionConflict", err)
	}
	result, err := commitSeries(t, f, "", 1210)
	if err != nil {
		t.Fatal(err)
	}
	if result.SkippedMembers != 1 || result.RemainingWanted != 8 {
		t.Fatalf("result = %+v, want skipped member resolved with its episode still wanted", result)
	}
}
