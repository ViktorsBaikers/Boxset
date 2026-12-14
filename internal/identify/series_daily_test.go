// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestSeriesDailyKey proves the independently labelled source-date corpus:
// a civil date in the member's own name yields the exact DailyDateKey,
// an impossible or contradicted date yields no key with its reason, and a
// numbered name carries no daily evidence at all.
func TestSeriesDailyKey(t *testing.T) {
	data, err := os.ReadFile("../../testdata/import/series-daily.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var cases int
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var c struct {
			Filename string `json:"filename"`
			Date     string `json:"date"`
			Part     int    `json:"part"`
			Reason   string `json:"reason"`
		}
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			t.Fatal(err)
		}
		cases++
		key, reason := SeriesDailyKey(c.Filename)
		if reason != c.Reason {
			t.Fatalf("%q reason = %q, want %q (key %+v)", c.Filename, reason, c.Reason, key)
		}
		if key.SourceDate != c.Date || key.Part != c.Part {
			t.Fatalf("%q key = %+v, want date %q part %d", c.Filename, key, c.Date, c.Part)
		}
	}
	if cases != 14 {
		t.Fatalf("corpus cases = %d, want 14", cases)
	}
}

// TestSeriesDailySourceDate proves the source civil date derivation: a
// date-precision episode keeps its retained date, an instant derives its
// date in its own source zone only, and unknown or zoneless evidence
// derives nothing (never an invented midnight).
func TestSeriesDailySourceDate(t *testing.T) {
	ns := func(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }
	ni := func(i int64) sql.NullInt64 { return sql.NullInt64{Int64: i, Valid: i != 0} }
	cases := []struct {
		name      string
		precision string
		date      sql.NullString
		utc       sql.NullInt64
		zone      sql.NullString
		want      string
		wantOK    bool
	}{
		{"date precision", "date", ns("2024-03-09"), ni(0), ns(""), "2024-03-09", true},
		{"date precision invalid stored", "date", ns("2024-02-30"), ni(0), ns(""), "", false},
		{"date precision missing", "date", ns(""), ni(0), ns(""), "", false},
		{"unknown precision", "unknown", ns(""), ni(0), ns(""), "", false},
		{"instant in source zone before midnight", "instant", ns(""), ni(1710045000), ns("America/New_York"), "2024-03-09", true},
		{"instant after spring forward", "instant", ns(""), ni(1710055800), ns("America/New_York"), "2024-03-10", true},
		{"instant zoneless", "instant", ns(""), ni(1710045000), ns(""), "", false},
		{"instant bad zone", "instant", ns(""), ni(1710045000), ns("Nowhere/Special"), "", false},
		{"instant zero utc", "instant", ns(""), ni(0), ns("America/New_York"), "", false},
	}
	for _, c := range cases {
		got, ok := dailySourceDate(c.precision, c.date, c.utc, c.zone)
		if got != c.want || ok != c.wantOK {
			t.Fatalf("%s: source date = %q/%v, want %q/%v", c.name, got, ok, c.want, c.wantOK)
		}
	}
}

// seedSeriesDailyWork inserts one daily work (title 7, slots 71/72) over
// the shared import fixture, with canonical episodes carrying actual
// parent Air evidence of every precision and accepted it.
func seedSeriesDailyWork(t *testing.T, db *store.DB) {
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
			 VALUES (7, 1, 1, 1, 'rel-7', 1, 'torrent', 'Neutral Show daily', 1, '{"title":"Neutral Show"}', 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (7, 'cinema', 7, 1, (SELECT install_id FROM installation WHERE id = 1), 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-7', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (7, 71, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (7, 72, 2, 'admitted')`,
		}
		type ep struct {
			id                    int64
			number                int64
			precision, date, zone string
			utc                   int64
			parts                 []int64
			slots                 []int64
		}
		eps := []ep{
			{801, 1, "date", "2024-03-09", "", 0, []int64{8011}, []int64{71}},
			{802, 2, "instant", "", "America/New_York", 1710055800, []int64{8021}, []int64{72}},
			{803, 3, "unknown", "", "", 0, []int64{8031}, []int64{71}},
			{804, 4, "instant", "", "America/New_York", 1730615400, []int64{8041}, []int64{72}},
			{806, 6, "instant", "", "America/New_York", 1710045000, []int64{8061}, []int64{72}},
			{807, 7, "date", "2024-03-10", "", 0, []int64{8071}, []int64{71}},
			{808, 8, "instant", "", "America/New_York", 1710072000, []int64{8081}, []int64{71}},
			{810, 10, "date", "2024-12-25", "", 0, []int64{8101, 8102}, []int64{71}},
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		for _, e := range eps {
			var utcArg, dateArg, zoneArg any
			if e.precision == "instant" {
				utcArg = e.utc
			}
			if e.precision == "date" {
				dateArg = e.date
			}
			if e.zone != "" {
				zoneArg = e.zone
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
				VALUES (?, 7, ?, 0, ?, ?, ?, ?, ?)`, e.id, e.number, e.number, utcArg, e.precision, dateArg, zoneArg); err != nil {
				return err
			}
			for _, p := range e.parts {
				label := "main"
				if p == 8102 {
					label = "second"
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (?, 7, ?, 1, ?, '{}')`, p, e.id, label); err != nil {
					return err
				}
			}
			for _, slot := range e.slots {
				if _, err := tx.ExecContext(ctx, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (?, ?, 7, ?, 1, 'missing', 0, NULL)`, slot, e.id, e.number); err != nil {
					return err
				}
			}
		}
		_, err := queue.AcceptSeriesSelection(ctx, tx, 7, 7, 1000)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesDailyCanonicalAssignment proves the native daily assignment
// path: source civil date (never a viewer zone or an invented instant)
// picks the exact canonical episode, every ambiguous or invalid shape
// stays reviewable with no target row, and stored Air evidence is
// unchanged by assignment.
func TestSeriesDailyCanonicalAssignment(t *testing.T) {
	cases := []struct {
		name      string
		slot      int64
		filename  string
		state     string
		reason    string
		episodeID int64
		partID    int64
	}{
		{"date precision assigns", 71, "Neutral.Show.2024.03.09.1080p.mkv", "assigned", "", 801, 8011},
		{"part one assigns", 71, "Neutral.Show.2024.03.09.Part.1.1080p.mkv", "assigned", "", 801, 8011},
		{"part beyond the single part", 71, "Neutral.Show.2024.03.09.Part.2.1080p.mkv", "ambiguous", CodeSeriesRequiredPart, 0, 0},
		{"multi part episode", 71, "Neutral.Show.2024.12.25.Part.1.1080p.mkv", "ambiguous", CodeSeriesRequiredPart, 0, 0},
		{"no episode for the date", 71, "Neutral.Show.2024.12.26.1080p.mkv", "ambiguous", CodeSeriesOutsideScope, 0, 0},
		{"two episodes share the date", 71, "Neutral.Show.2024.03.10.1080p.mkv", "ambiguous", CodeSeriesDailyAmbiguous, 0, 0},
		{"invalid calendar date", 71, "Neutral.Show.2024.02.30.1080p.mkv", "ambiguous", CodeSeriesDailyInvalidDate, 0, 0},
		{"daily and numbered labels conflict", 71, "Neutral.Show.2024.03.09.S01E01.1080p.mkv", "ambiguous", CodeSeriesConflictingLabels, 0, 0},
		{"daily and conflicting numbered labels", 71, "Neutral.Show.2024.03.09.S01E01.S02E01.1080p.mkv", "ambiguous", CodeSeriesConflictingLabels, 0, 0},
		{"instant before source midnight", 72, "Neutral.Show.2024.03.09.1080p.mkv", "assigned", "", 806, 8061},
		{"instant after spring forward", 72, "Neutral.Show.2024.03.10.1080p.mkv", "assigned", "", 802, 8021},
		{"instant after fall back", 72, "Neutral.Show.2024.11.03.1080p.mkv", "assigned", "", 804, 8041},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db, _, _ := newImportFixture(t)
			seedSeriesDailyWork(t, db)
			ctx := t.Context()
			if err := db.Write(ctx, func(tx *sql.Tx) error {
				got, err := AssignSeriesMember(ctx, tx, 7, c.slot, c.filename, 1001)
				if err != nil {
					return err
				}
				if got.State != c.state || got.Reason != c.reason {
					t.Fatalf("assignment = %+v, want %s/%q", got, c.state, c.reason)
				}
				if c.state == "assigned" {
					if len(got.Targets) != 1 || got.Targets[0].EpisodeID != c.episodeID || got.Targets[0].RequiredPartID != c.partID {
						t.Fatalf("targets = %+v, want episode %d part %d", got.Targets, c.episodeID, c.partID)
					}
				} else if len(got.Targets) != 0 {
					t.Fatalf("targets = %+v, want none under ambiguity", got.Targets)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := db.Read(ctx, func(tx *sql.Tx) error {
				var targets int
				if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 7 AND slot_id = ?`, c.slot).Scan(&targets); err != nil {
					return err
				}
				wantTargets := 0
				if c.state == "assigned" {
					wantTargets = 1
				}
				if targets != wantTargets {
					t.Fatalf("stored targets = %d, want %d", targets, wantTargets)
				}
				// Stored Air evidence is byte-identical after assignment:
				// no precision, date, zone or instant is rewritten.
				rows, err := tx.QueryContext(ctx, `SELECT id, air_precision, IFNULL(air_source_date, ''), IFNULL(air_source_zone, ''), IFNULL(air_utc, 0) FROM episode WHERE title_id = 7 ORDER BY id`)
				if err != nil {
					return err
				}
				defer func() { _ = rows.Close() }()
				want := map[int64][4]any{
					801: {"date", "2024-03-09", "", int64(0)},
					802: {"instant", "", "America/New_York", int64(1710055800)},
					803: {"unknown", "", "", int64(0)},
					804: {"instant", "", "America/New_York", int64(1730615400)},
					806: {"instant", "", "America/New_York", int64(1710045000)},
					807: {"date", "2024-03-10", "", int64(0)},
					808: {"instant", "", "America/New_York", int64(1710072000)},
					810: {"date", "2024-12-25", "", int64(0)},
				}
				var seen int
				for rows.Next() {
					var id int64
					var got [4]any
					if err := rows.Scan(&id, &got[0], &got[1], &got[2], &got[3]); err != nil {
						return err
					}
					seen++
					if got != want[id] {
						t.Fatalf("episode %d air = %v, want unchanged %v", id, got, want[id])
					}
				}
				if seen != len(want) {
					t.Fatalf("episodes read = %d, want %d", seen, len(want))
				}
				return rows.Err()
			}); err != nil {
				t.Fatal(err)
			}
		})
	}

	// Viewer-zone invariance: the same source-zone instant keeps the same
	// civil date whatever zone the viewer (process local time) sits in.
	for _, zone := range []string{"Pacific/Kiritimati", "America/New_York", "Australia/Sydney"} {
		t.Run("viewer zone "+zone, func(t *testing.T) {
			loc, err := time.LoadLocation(zone)
			if err != nil {
				t.Fatal(err)
			}
			old := time.Local
			time.Local = loc
			t.Cleanup(func() { time.Local = old })
			db, _, _ := newImportFixture(t)
			seedSeriesDailyWork(t, db)
			ctx := t.Context()
			if err := db.Write(ctx, func(tx *sql.Tx) error {
				got, err := AssignSeriesMember(ctx, tx, 7, 72, "Neutral.Show.2024.03.09.1080p.mkv", 1001)
				if err != nil {
					return err
				}
				if got.State != "assigned" || len(got.Targets) != 1 || got.Targets[0].EpisodeID != 806 {
					t.Fatalf("assignment under viewer zone %s = %+v, want episode 806", zone, got)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
