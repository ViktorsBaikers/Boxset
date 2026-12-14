// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// seedRestartWorld builds work 1 (slot 1 imported+attested, slot 2 skipped,
// slot 3 pending) and work 2, a changed selection over slots 1, 2 and the
// genuinely new slot 4. Slot 3 is the removed-held member.
func seedRestartWorld(t *testing.T, f queueFixture) {
	t.Helper()
	seedSeriesWorld(t, f, false)
	importSeriesMember(t, f, 1, 101, 1011, 1)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := SkipSeriesOutcome(ctx, tx, 1, 2, "unreachable_member", strings.Repeat("b", 64), 1201); err != nil {
			return err
		}
		stmts := []string{
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (3, 1, 'third', 'Dune third', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (4, 1, 'fourth', 'Dune fourth', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (3, 103, 1, 3, 1, 'missing', 0, NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (4, 104, 1, 4, 1, 'missing', 0, NULL)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 3, 3, 'admitted')`,
			`INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
			 VALUES (1, 3, 1, 3, 'pending', '', 1, 1300, 1300)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (2, 1, 1, 1, 'rel-2', 1, 'torrent', 'Dune series pack 2', 1, '{}', 1)`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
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
		for _, s := range []string{
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 1, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 2, 2, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 4, 3, 'admitted')`,
		} {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		if err := EnsureOutcomes(ctx, tx, 1, 1301); err != nil {
			return err
		}
		_, err := AcceptSeriesSelection(ctx, tx, 2, 1, 1302)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func physicalCounts(t *testing.T, f queueFixture) map[string]int64 {
	t.Helper()
	return map[string]int64{
		"operations":  countRows(t, f, `SELECT COUNT(*) FROM fileplace_file_operation`),
		"receipts":    countRows(t, f, `SELECT COUNT(*) FROM fileplace_publication_receipt`),
		"grabs":       countRows(t, f, `SELECT COUNT(*) FROM grab_intent`),
		"submissions": countRows(t, f, `SELECT COUNT(*) FROM grab_submission`),
		"work2grabs":  countRows(t, f, `SELECT COUNT(*) FROM grab_intent WHERE selected_work_id = 2`),
	}
}

func converge(t *testing.T, f queueFixture, evidence string, now int64) (SeriesConvergence, error) {
	t.Helper()
	var conv SeriesConvergence
	err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		conv, err = ConvergeSeriesSelection(t.Context(), tx, 1, 2, evidence, now)
		return err
	})
	return conv, err
}

func commitWork2(t *testing.T, f queueFixture, now int64) (SeriesCompletionResult, error) {
	t.Helper()
	var result SeriesCompletionResult
	err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		result, err = CommitSeriesSelectedCompletion(t.Context(), tx,
			CompletionRequest{WorkID: 2, ExecutionID: 1, Now: now})
		return err
	})
	return result, err
}

func statusOf(t *testing.T, f queueFixture, workID int64) SeriesSelectionStatus {
	t.Helper()
	var st SeriesSelectionStatus
	if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		st, err = GetSeriesSelectionStatus(t.Context(), tx, workID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return st
}

// TestSeriesRestartConvergence proves I10 at the queue seam: a changed
// selection carries only final source members by exact identity, adds only
// new work, retains removed-held work in the source, and the same outcomes
// are read back after a real store close/reopen with no new physical,
// probe or grab effect, no cleanup handoff for the clientless dest work,
// and no second carry/attestation on replay (lost ack).
func TestSeriesRestartConvergence(t *testing.T) {
	f := newQueueFixture(t)
	seedRestartWorld(t, f)
	evidence := strings.Repeat("c", 64)
	before := physicalCounts(t, f)

	conv, err := converge(t, f, evidence, 1400)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conv.Carried, []int64{1, 2}) || !slices.Equal(conv.Added, []int64{4}) ||
		!slices.Equal(conv.RemovedHeld, []int64{3}) || len(conv.Unresolved) != 0 {
		t.Fatalf("convergence = %+v, want carried[1 2] added[4] removedHeld[3]", conv)
	}
	st2 := statusOf(t, f, 2)
	if len(st2.Members) != 3 ||
		st2.Members[0].SlotID != 1 || st2.Members[0].OutcomeState != OutcomeImported || st2.Members[0].Attested != 1 || st2.Members[0].Targets != 1 ||
		st2.Members[1].SlotID != 2 || st2.Members[1].OutcomeState != OutcomeIgnored || !st2.Members[1].Skipped ||
		st2.Members[2].SlotID != 4 || st2.Members[2].OutcomeState != OutcomePending {
		t.Fatalf("dest status = %+v", st2)
	}
	st1 := statusOf(t, f, 1)
	if len(st1.Members) != 3 || st1.Members[2].SlotID != 3 || st1.Members[2].OutcomeState != OutcomePending {
		t.Fatalf("source status = %+v, removed-held slot 3 must stay pending in source", st1)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM selected_member WHERE selected_work_id = 2 AND slot_id = 3`); got != 0 {
		t.Fatal("removed-held slot materialized in dest work")
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_selection_carry WHERE to_work_id = 2 AND to_slot_id = 1 AND episode_id = 101 AND required_part_id = 1011 AND evidence_sha256 = '`+evidence+`'`); got != 1 {
		t.Fatalf("carry rows = %d, want exact identity carry", got)
	}

	// Added work is genuinely open: dest cannot complete until it resolves.
	if _, err := commitWork2(t, f, 1401); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("commit with added pending = %v, want conflict", err)
	}
	if err := f.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := SkipSeriesOutcome(t.Context(), tx, 2, 4, "not_wanted", strings.Repeat("d", 64), 1402)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := commitWork2(t, f, 1403)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.TotalMembers != 3 || result.ImportedMembers != 1 || result.SkippedMembers != 2 ||
		result.Cleanup.Variant != CleanupNoClient {
		t.Fatalf("dest completion = %+v", result)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM job WHERE kind = 'client.cleanup'`); got != 0 {
		t.Fatalf("clientless dest completion queued cleanup jobs = %d, want seeding/cleanup untouched", got)
	}
	if after := physicalCounts(t, f); !reflect.DeepEqual(before, after) {
		t.Fatalf("physical counts before=%v after=%v, want unchanged", before, after)
	}
	st2Before := statusOf(t, f, 2)

	// Restart: close and reopen the real store file. Same outcomes, same
	// convergence on replay, no duplicate carry/attestation/grab/physical.
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), f.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	f.db = reopened

	conv2, err := converge(t, f, evidence, 1500)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(conv, conv2) {
		t.Fatalf("replay convergence = %+v, want %+v", conv2, conv)
	}
	if st2After := statusOf(t, f, 2); !reflect.DeepEqual(st2Before, st2After) {
		t.Fatalf("status after restart = %+v, want %+v", st2After, st2Before)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_member_outcome_attestation WHERE selected_work_id = 2`); got != 1 {
		t.Fatalf("dest attestations after replay = %d, want 1", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_selection_carry WHERE to_work_id = 2`); got != 1 {
		t.Fatalf("carry rows after replay = %d, want 1", got)
	}
	again, err := commitWork2(t, f, 1501)
	if err != nil {
		t.Fatal(err)
	}
	if !again.AlreadyComplete || again.ImportedMembers != 1 || again.SkippedMembers != 2 {
		t.Fatalf("recommit after restart = %+v", again)
	}
	if after := physicalCounts(t, f); !reflect.DeepEqual(before, after) {
		t.Fatalf("physical counts after restart before=%v after=%v", before, after)
	}
}

// TestSeriesRestartRefusals proves wrong evidence and changed target
// identity refuse the whole convergence, and an unresolved intersection
// member opens as new pending work instead of carrying a fabricated outcome.
func TestSeriesRestartRefusals(t *testing.T) {
	ctx := t.Context()
	evidence := strings.Repeat("c", 64)

	f := newQueueFixture(t)
	seedRestartWorld(t, f)
	if _, err := converge(t, f, strings.Repeat("d", 64), 1400); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("wrong-evidence converge = %v, want conflict", err)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM series_selection_carry WHERE to_work_id = 2`); got != 0 {
		t.Fatal("wrong-evidence convergence left a carry row")
	}
	if st := statusOf(t, f, 2); st.Members[0].OutcomeState == OutcomeImported {
		t.Fatalf("wrong-evidence convergence closed dest member: %+v", st.Members[0])
	}

	f2 := newQueueFixture(t)
	seedRestartWorld(t, f2)
	if err := f2.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, fmt.Sprintf(`
			INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
			VALUES (2, 1, 1, 102, 1021, 1, 2, 1, 1, '%s', 1400)`, evidence))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := converge(t, f2, evidence, 1401); !errors.Is(err, ErrCompletionConflict) {
		t.Fatalf("changed-identity converge = %v, want conflict", err)
	}
	if got := countRows(t, f2, `SELECT COUNT(*) FROM series_selection_carry WHERE to_work_id = 2`); got != 0 {
		t.Fatal("changed-identity convergence left a carry row")
	}

	// Unresolved source member (slot 2 pending in source): dest opens it
	// pending, does not fabricate imported/skipped coverage.
	f3 := newQueueFixture(t)
	seedSeriesWorld(t, f3, false)
	importSeriesMember(t, f3, 1, 101, 1011, 1)
	if err := f3.db.Write(ctx, func(tx *sql.Tx) error {
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
			return err
		}
		stmts := []string{
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (2, 1, 1, 1, 'rel-2', 1, 'torrent', 'Dune series pack 2', 1, '{}', 1)`,
			fmt.Sprintf(`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (2, 'cinema', 2, 1, '%s', 'user', '%s', 'torrent', 'rel-2', 'submitted', 1, 1, 1)`, installation, strings.Repeat("a", 64)),
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 1, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 2, 2, 'admitted')`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		_, err := AcceptSeriesSelection(ctx, tx, 2, 1, 1300)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	conv, err := converge(t, f3, evidence, 1400)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(conv.Carried, []int64{1}) || !slices.Equal(conv.Unresolved, []int64{2}) {
		t.Fatalf("unresolved convergence = %+v, want carried[1] unresolved[2]", conv)
	}
	if st := statusOf(t, f3, 2); st.Members[1].OutcomeState != OutcomePending || st.Members[1].Skipped || st.Members[1].Attested != 0 {
		t.Fatalf("unresolved dest member = %+v, want pending with no fabricated coverage", st.Members[1])
	}
}
