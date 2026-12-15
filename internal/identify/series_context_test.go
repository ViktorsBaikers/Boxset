// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// seedSeriesImportWork inserts one complete series work (title 7, slots
// 71/72, episodes S01E01/S01E02/S02E01 each with one required part) over
// the shared import fixture's client/execution chain, and accepts it.
func seedSeriesImportWork(t *testing.T, db *store.DB) {
	t.Helper()
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (7, 'tmdb:7', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (71, 7, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (72, 7, 'alt', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (7, 1, 1, 1, 'rel-7', 1, 'torrent', 'Neutral Show pack', 1, '{"title":"Neutral Show pack"}', 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (7, 'cinema', 7, 1, (SELECT install_id FROM installation WHERE id = 1), 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-7', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (7, 71, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (7, 72, 2, 'admitted')`,
		}
		eps := []struct{ id, season, number int64 }{{701, 1, 1}, {702, 1, 2}, {703, 2, 1}}
		for i, e := range eps {
			stmts = append(stmts,
				fmt.Sprintf(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (%d, 7, %d, %d, %d, NULL, 'unknown')`, e.id, i+1, e.season, e.number),
				fmt.Sprintf(`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (%d, 7, %d, 1, 'main', '{}')`, e.id*10+1, e.id))
			for _, slot := range []int64{71, 72} {
				stmts = append(stmts, fmt.Sprintf(
					`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (%d, %d, 7, %d, 1, 'missing', 0, NULL)`,
					slot, e.id, e.season*100+e.number))
			}
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		_, err := queue.AcceptSeriesSelection(ctx, tx, 7, 7, 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesContextClaims proves the frozen labelled corpus: labelled
// season/episode forms resolve, multi-episode labels keep every number,
// and conflicting, duplicate, bare-ordinal and unlabelled names carry no
// claim at all.
func TestSeriesContextClaims(t *testing.T) {
	data, err := os.ReadFile("../../testdata/import/series-context.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var cases int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c struct {
			Filename string `json:"filename"`
			Season   int    `json:"season"`
			Numbers  []int  `json:"numbers"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		cases++
		claims, reason := SeriesContextClaims(c.Filename)
		if reason != c.Reason {
			t.Fatalf("%q reason = %q, want %q (claims %+v)", c.Filename, reason, c.Reason, claims)
		}
		if c.Reason != "" {
			if len(claims) != 0 {
				t.Fatalf("%q claims = %+v, want none on refusal", c.Filename, claims)
			}
			continue
		}
		if len(claims) != len(c.Numbers) {
			t.Fatalf("%q claims = %+v, want numbers %v", c.Filename, claims, c.Numbers)
		}
		for i, cl := range claims {
			if cl.Season != c.Season || cl.Number != c.Numbers[i] {
				t.Fatalf("%q claim %d = %+v, want S%02dE%02d", c.Filename, i, cl, c.Season, c.Numbers[i])
			}
		}
	}
	if cases != 9 {
		t.Fatalf("corpus cases = %d, want 9", cases)
	}
}

// TestSeriesContextCanonicalAssignment proves the native assignment path:
// members are judged in reverse file order (never by position), the
// labelled member publishes its exact canonical target, and the ambiguous
// sibling keeps its pending outcome with no target row invented.
func TestSeriesContextCanonicalAssignment(t *testing.T) {
	db, _, _ := newImportFixture(t)
	seedSeriesImportWork(t, db)
	ctx := t.Context()

	// B first, A second: order never decides identity.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		got, err := AssignSeriesMember(ctx, tx, 7, 72, "Neutral.Show.02.1080p.mkv", 1001)
		if err != nil {
			return err
		}
		if got.State != "ambiguous" || got.Reason != CodeSeriesSeasonUnlabelled || len(got.Targets) != 0 {
			t.Fatalf("member B = %+v, want ambiguous season_unlabelled", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		got, err := AssignSeriesMember(ctx, tx, 7, 71, "tvshow s01 02.mkv", 1002)
		if err != nil {
			return err
		}
		if got.State != "assigned" || len(got.Targets) != 1 {
			t.Fatalf("member A = %+v, want assigned", got)
		}
		tg := got.Targets[0]
		if tg.EpisodeID != 702 || tg.RequiredPartID != 7021 || tg.Season != 1 || tg.Number != 2 {
			t.Fatalf("member A target = %+v, want canonical E02/part 7021", tg)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A conflicting name on the still-ambiguous member re-judges to its own
	// reason, still with no target; an assigned member refuses a rewrite.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		got, err := AssignSeriesMember(ctx, tx, 7, 72, "Neutral.Show.S01E02.S02E01.mkv", 1003)
		if err != nil {
			return err
		}
		if got.State != "ambiguous" || got.Reason != CodeSeriesConflictingLabels {
			t.Fatalf("member B retry = %+v, want conflicting_labels", got)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := AssignSeriesMember(ctx, tx, 7, 71, "tvshow s01 01.mkv", 1004)
		if err == nil {
			t.Fatal("assigned member rewrite accepted, want refusal")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var stateA, reasonA, stateB, reasonB string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 7 AND slot_id = 71`).Scan(&stateA, &reasonA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 7 AND slot_id = 72`).Scan(&stateB, &reasonB); err != nil {
			return err
		}
		if stateA != "assigned" || reasonA != "" || stateB != "ambiguous" || reasonB != CodeSeriesConflictingLabels {
			t.Fatalf("members A=%s/%q B=%s/%q", stateA, reasonA, stateB, reasonB)
		}
		var targetsA, targetsB int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 71`).Scan(&targetsA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 72`).Scan(&targetsB); err != nil {
			return err
		}
		if targetsA != 1 || targetsB != 0 {
			t.Fatalf("target rows A=%d B=%d, want 1/0", targetsA, targetsB)
		}
		var epID, partID int64
		if err := tx.QueryRowContext(ctx, `SELECT episode_id, required_part_id FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 71`).Scan(&epID, &partID); err != nil {
			return err
		}
		if epID != 702 || partID != 7021 {
			t.Fatalf("stored target = %d/%d, want 702/7021", epID, partID)
		}
		outcomes, err := queue.ListOutcomes(ctx, tx, 7)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 {
			t.Fatalf("outcomes = %d, want the complete accepted 2", len(outcomes))
		}
		for _, o := range outcomes {
			if o.State != queue.OutcomePending {
				t.Fatalf("outcome slot %d = %q, want still pending before publication", o.SlotID, o.State)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesContextMultiClaimAtomicity proves a multi-episode label whose
// second number is outside the slot's monitored set leaves the member
// ambiguous with zero target rows: no partial assignment survives.
func TestSeriesContextMultiClaimAtomicity(t *testing.T) {
	db, _, _ := newImportFixture(t)
	seedSeriesImportWork(t, db)
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		got, err := AssignSeriesMember(ctx, tx, 7, 72, "Neutral.Show.S01E02E99.mkv", 1001)
		if err != nil {
			return err
		}
		if got.State != "ambiguous" || got.Reason != CodeSeriesOutsideScope || len(got.Targets) != 0 {
			t.Fatalf("member = %+v, want ambiguous outside_scope with no targets", got)
		}
		var targets int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 72`).Scan(&targets); err != nil {
			return err
		}
		if targets != 0 {
			t.Fatalf("partial target rows = %d, want 0", targets)
		}
		var state, reason string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 7 AND slot_id = 72`).Scan(&state, &reason); err != nil {
			return err
		}
		if state != "ambiguous" || reason != CodeSeriesOutsideScope {
			t.Fatalf("member row = %s/%q, want ambiguous/outside_scope", state, reason)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportContextOrderIndependent proves the labelled S01E02 member
// maps its exact canonical target in both judging orders, the bare-ordinal
// sibling stays ambiguous with no target in either order, and a later
// multi-episode label on that sibling maps its complete coverage without
// disturbing the first member.
func TestSeriesImportContextOrderIndependent(t *testing.T) {
	for _, forward := range []bool{false, true} {
		db, _, _ := newImportFixture(t)
		seedSeriesImportWork(t, db)
		ctx := t.Context()
		assign := func(slot int64, name string, at int64) SeriesAssignment {
			t.Helper()
			var got SeriesAssignment
			if err := db.Write(ctx, func(tx *sql.Tx) error {
				var err error
				got, err = AssignSeriesMember(ctx, tx, 7, slot, name, at)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return got
		}
		labelled := func() SeriesAssignment {
			got := assign(71, "tvshow s01 02.mkv", 1001)
			if got.State != "assigned" || len(got.Targets) != 1 ||
				got.Targets[0].EpisodeID != 702 || got.Targets[0].RequiredPartID != 7021 ||
				got.Targets[0].Season != 1 || got.Targets[0].Number != 2 {
				t.Fatalf("forward=%v labelled member = %+v, want assigned S01E02/part 7021", forward, got)
			}
			return got
		}
		bare := func() SeriesAssignment {
			got := assign(72, "Neutral.Show.02.1080p.mkv", 1002)
			if got.State != "ambiguous" || got.Reason != CodeSeriesSeasonUnlabelled || len(got.Targets) != 0 {
				t.Fatalf("forward=%v bare member = %+v, want ambiguous season_unlabelled", forward, got)
			}
			return got
		}
		if forward {
			labelled()
			bare()
		} else {
			bare()
			labelled()
		}
		// The sibling's own multi-episode label maps both numbers; the
		// first member's single target is untouched.
		multi := assign(72, "Neutral.Show.S01E01E02.mkv", 1003)
		if multi.State != "assigned" || len(multi.Targets) != 2 ||
			multi.Targets[0].EpisodeID != 701 || multi.Targets[0].RequiredPartID != 7011 ||
			multi.Targets[1].EpisodeID != 702 || multi.Targets[1].RequiredPartID != 7021 {
			t.Fatalf("forward=%v multi-episode member = %+v, want assigned E01+E02", forward, multi)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var targets71, targets72 int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 71`).Scan(&targets71); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 72`).Scan(&targets72); err != nil {
				return err
			}
			if targets71 != 1 || targets72 != 2 {
				t.Fatalf("forward=%v target rows 71=%d 72=%d, want 1/2", forward, targets71, targets72)
			}
			outcomes, err := queue.ListOutcomes(ctx, tx, 7)
			if err != nil {
				return err
			}
			if len(outcomes) != 2 {
				t.Fatalf("forward=%v outcomes = %d, want complete accepted 2 retained", forward, len(outcomes))
			}
			for _, o := range outcomes {
				if o.State != queue.OutcomePending {
					t.Fatalf("forward=%v outcome slot %d = %q, want pending until publication", forward, o.SlotID, o.State)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
