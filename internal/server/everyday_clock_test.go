package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestEverydayB004 proves the server half of clock-only refresh: the
// same instants remap to each selected zone's civil day across a
// rollover (fallback-repeat pair stays distinct and in instant order,
// date-only stays untimed-day, never invented midnight-UTC), and the
// reads create no preference row and no domain write.
func TestEverydayB004(t *testing.T) {
	raw, err := os.ReadFile("../library/testdata/everyday_clock.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		UnknownTotal int64 `json:"unknownTotal"`
		Cases        []struct {
			Name      string           `json:"name"`
			Zone      string           `json:"zone"`
			From      string           `json:"from"`
			To        string           `json:"to"`
			Total     int64            `json:"total"`
			DayCounts map[string]int64 `json:"dayCounts"`
			Events    []struct {
				Key        string `json:"key"`
				CivilDate  string `json:"civilDate"`
				Precision  string `json:"precision"`
				UTCSeconds int64  `json:"utcSeconds"`
			} `json:"events"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}

	var dbHandle *store.DB
	ts := libraryServer(t, func(db *store.DB, l *library.Library) {
		dbHandle = db
		lib, err := l.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Shows",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "hd", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		exec := func(q string, args ...any) {
			t.Helper()
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), q, args...)
				return err
			}); err != nil {
				t.Fatalf("exec %q: %v", q, err)
			}
		}
		exec(`INSERT INTO title (id, metadata_id, kind, name) VALUES (900, 'tmdb:900', 'series', 'Calendar Show')`)
		exec(`INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			VALUES (900, 1, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`)
		exec(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (910, 900, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
		exec(`INSERT INTO library_title (library_id, title_id) VALUES (?, 900)`, int64(lib))
		ep := func(id, ord int64, utc time.Time, precision, sourceDate, zone string) {
			var utcArg any
			if precision == "instant" {
				utcArg = utc.Unix()
			}
			var dateArg, zoneArg any
			if sourceDate != "" {
				dateArg = sourceDate
			}
			if zone != "" {
				zoneArg = zone
			}
			exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
				VALUES (?, 900, ?, 1, ?, ?, ?, ?, ?)`, id, ord, ord, utcArg, precision, dateArg, zoneArg)
		}
		// Fallback repeat: 01:30 EDT (05:30Z) and 01:30 EST (06:30Z).
		ep(941, 1, time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC), "instant", "", "America/New_York")
		ep(942, 2, time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC), "instant", "", "America/New_York")
		ep(943, 3, time.Time{}, "date", "2024-11-04", "America/New_York")
		ep(944, 4, time.Time{}, "unknown", "", "")
	})

	get := func(t *testing.T, query string) (int, map[string]any) {
		t.Helper()
		resp, err := ts.Client().Get(ts.URL + "/api/v1/calendar?" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var page map[string]any
		if resp.StatusCode == http.StatusOK {
			if err := json.Unmarshal(body, &page); err != nil {
				t.Fatalf("decode %v: %s", err, body)
			}
		}
		return resp.StatusCode, page
	}

	t.Run("precision_transitions", func(t *testing.T) {
		for _, c := range want.Cases {
			status, page := get(t, fmt.Sprintf("from=%s&to=%s&zone=%s", c.From, c.To, c.Zone))
			if status != http.StatusOK {
				t.Fatalf("%s: status %d page %v", c.Name, status, page)
			}
			if page["total"] != float64(c.Total) || page["unknownTotal"] != float64(want.UnknownTotal) {
				t.Fatalf("%s: totals = %v/%v, want %d/%d", c.Name, page["total"], page["unknownTotal"], c.Total, want.UnknownTotal)
			}
			counts, _ := page["dayCounts"].(map[string]any)
			for day, n := range c.DayCounts {
				if counts[day] != float64(n) {
					t.Fatalf("%s: dayCounts[%s] = %v, want %d (all %v)", c.Name, day, counts[day], n, counts)
				}
			}
			events, _ := page["events"].([]any)
			if len(events) != len(c.Events) {
				t.Fatalf("%s: events = %d, want %d: %v", c.Name, len(events), len(c.Events), events)
			}
			for i, w := range c.Events {
				ev, _ := events[i].(map[string]any)
				key := fmt.Sprintf("%s/%v", ev["kind"], ev["episodeId"])
				if key != w.Key {
					t.Errorf("%s event %d key = %s, want %s (%v)", c.Name, i, key, w.Key, ev)
				}
				if fmt.Sprint(ev["civilDate"]) != w.CivilDate && (w.CivilDate != "" || ev["civilDate"] != nil) {
					t.Errorf("%s event %d civilDate = %v, want %q", c.Name, i, ev["civilDate"], w.CivilDate)
				}
				if ev["precision"] != w.Precision {
					t.Errorf("%s event %d precision = %v, want %s", c.Name, i, ev["precision"], w.Precision)
				}
			}
		}
	})

	t.Run("zero_domain_writes", func(t *testing.T) {
		var prefs, episodes int64
		if err := dbHandle.Read(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRow(`SELECT COUNT(*) FROM everyday_preference`).Scan(&prefs); err != nil {
				return err
			}
			return tx.QueryRow(`SELECT COUNT(*) FROM episode WHERE title_id = 900`).Scan(&episodes)
		}); err != nil {
			t.Fatal(err)
		}
		if prefs != 0 {
			t.Fatalf("clock reads created %d preference rows, want 0", prefs)
		}
		if episodes != 4 {
			t.Fatalf("episodes after clock reads = %d, want 4 seeded", episodes)
		}
	})
}
