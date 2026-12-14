// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestSeriesCorrespondenceCorpus proves the pure reviewed-correspondence
// decision over the frozen corpus: descriptive-only and known-whole entries
// covering exactly the claimed episodes allow, an unknown-equivalence entry
// refuses even when season/number coincide, and a whole-file entry spanning
// beyond the claim refuses as partial.
func TestSeriesCorrespondenceCorpus(t *testing.T) {
	data, err := os.ReadFile("../../testdata/import/series-correspondence.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var cases int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c struct {
			Entries []seriesCorrespondenceEntry `json:"entries"`
			Claims  []SeriesEpisodeClaim        `json:"claims"`
			Reason  string                      `json:"reason"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		cases++
		if got := seriesCorrespondenceRefusal(c.Entries, c.Claims); got != c.Reason {
			t.Fatalf("case %d reason = %q, want %q (entries %+v claims %+v)", cases, got, c.Reason, c.Entries, c.Claims)
		}
	}
	if cases != 10 {
		t.Fatalf("corpus cases = %d, want 10", cases)
	}
}

// TestSeriesCorrespondenceAssignment proves the fence on the native
// assignment/link path: the descriptive-only episode assigns under the
// current mapping revision and links, the same-number unknown recut stays
// ambiguous with no target, and a link recorded under a superseded mapping
// revision refuses stale leaving every prior association intact.
func TestSeriesCorrespondenceAssignment(t *testing.T) {
	db, _, _ := newImportFixture(t)
	seedSeriesImportWork(t, db)
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			 VALUES (7, 1, 'active', 'tmdb', 'tmdb_default', 3, '{}')`,
			`INSERT INTO mapping_generation (id, revision, title_id, base_authority_revision, base_mapping_revision, source_digest, active, prepare_operation_id)
			 VALUES (9001, 1, 7, 1, 3, '` + strings.Repeat("d", 64) + `', 1, NULL)`,
			`INSERT INTO mapping_entry (generation_id, generation_revision, id, ordinal, disposition, evidence) VALUES
			 (9001, 1, 1, 0, 'matched', '{"provider":"tmdb","providerId":"702","season":1,"number":2,"episodeIds":[702],"equivalence":"descriptive_only"}')`,
			`INSERT INTO mapping_entry (generation_id, generation_revision, id, ordinal, disposition, evidence) VALUES
			 (9001, 1, 2, 1, 'ambiguous', '{"provider":"tmdb","providerId":"701","season":1,"number":1,"episodeIds":[701],"equivalence":"unknown"}')`,
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
			 VALUES (703, 7, 7031, 71, 999, 'pre-existing', '7/71', 3, 1)`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		got, err := AssignSeriesMember(ctx, tx, 7, 71, "tvshow s01 02.mkv", 2001)
		if err != nil {
			return err
		}
		if got.State != "assigned" || len(got.Targets) != 1 || got.Targets[0].EpisodeID != 702 {
			t.Fatalf("descriptive-only member = %+v, want assigned E02", got)
		}
		var storedRev int64
		if err := tx.QueryRowContext(ctx, `SELECT mapping_revision FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 71`).Scan(&storedRev); err != nil {
			return err
		}
		if storedRev != 3 {
			t.Fatalf("stored target mapping revision = %d, want current authority 3", storedRev)
		}
		if err := RecordSeriesEpisodeLink(ctx, tx, 7, 71, 702, 7021, 555, 3, 1, 2002, 777); err != nil {
			t.Fatalf("link under current revision: %v", err)
		}
		bad, err := AssignSeriesMember(ctx, tx, 7, 72, "tvshow s01 01.mkv", 2003)
		if err != nil {
			return err
		}
		if bad.State != "ambiguous" || bad.Reason != CodeSeriesCorrespondenceUnknown || len(bad.Targets) != 0 {
			t.Fatalf("unknown-recut member = %+v, want ambiguous %q", bad, CodeSeriesCorrespondenceUnknown)
		}
		again, err := AssignSeriesMember(ctx, tx, 7, 72, "tvshow s01 02.mkv", 2004)
		if err != nil {
			return err
		}
		if again.State != "assigned" || len(again.Targets) != 1 {
			t.Fatalf("slot 72 descriptive member = %+v, want assigned", again)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A new reviewed generation supersedes revision 3; the already-assigned
	// slot-72 member must not link under the stale fence.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE series_authority SET mapping_revision = 4 WHERE title_id = 7`); err != nil {
			return err
		}
		err := RecordSeriesEpisodeLink(ctx, tx, 7, 72, 702, 7021, 556, 3, 1, 2005, 778)
		if err == nil || !strings.Contains(err.Error(), CodeSeriesCorrespondenceStale) {
			t.Fatalf("stale link err = %v, want refusal naming %q", err, CodeSeriesCorrespondenceStale)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT episode_id, slot_id, file_id, mapping_revision FROM episode_file_part ORDER BY slot_id, episode_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var links [][4]int64
		for rows.Next() {
			var l [4]int64
			if err := rows.Scan(&l[0], &l[1], &l[2], &l[3]); err != nil {
				return err
			}
			links = append(links, l)
		}
		want := [][4]int64{{702, 71, 555, 3}, {703, 71, 999, 3}}
		if len(links) != len(want) {
			t.Fatalf("links = %v, want complete %v", links, want)
		}
		for i := range want {
			if links[i] != want[i] {
				t.Fatalf("links = %v, want complete %v", links, want)
			}
		}
		var state72, reason72 string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 7 AND slot_id = 72`).Scan(&state72, &reason72); err != nil {
			return err
		}
		if state72 != "assigned" || reason72 != "" {
			t.Fatalf("slot 72 member = %s/%q, want assigned untouched by stale link", state72, reason72)
		}
		var targets int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = 72 AND episode_id = 701`).Scan(&targets); err != nil {
			return err
		}
		if targets != 0 {
			t.Fatalf("unknown-recut targets = %d, want 0", targets)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
}
