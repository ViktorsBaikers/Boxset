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

// TestEverydayB003 independently consumes the same generated aggregate
// roster as Week. The fixture oracle is hand-computed UTC/civil mapping:
// the 2024-11-03 fallback repeat (01:30 EDT and 01:30 EST, one hour
// apart, both kept in instant order), the 2024-03-10 spring gap (01:30
// EST then 03:30 EDT, no invented 02:30 event), and the 2011-12-30
// Pacific/Apia skipped day (no event carries that civil date).
func TestEverydayB003(t *testing.T) {
	raw, err := os.ReadFile("../library/testdata/everyday_week.json")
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

	ts := libraryServer(t, func(db *store.DB, l *library.Library) {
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
		ep(911, 1, time.Date(2024, 11, 3, 5, 30, 0, 0, time.UTC), "instant", "", "America/New_York")
		ep(912, 2, time.Date(2024, 11, 3, 6, 30, 0, 0, time.UTC), "instant", "", "America/New_York")
		ep(913, 3, time.Time{}, "date", "2024-11-04", "America/New_York")
		// Spring gap: 01:30 EST (06:30Z) then 03:30 EDT (07:30Z).
		ep(921, 4, time.Date(2024, 3, 10, 6, 30, 0, 0, time.UTC), "instant", "", "America/New_York")
		ep(922, 5, time.Date(2024, 3, 10, 7, 30, 0, 0, time.UTC), "instant", "", "America/New_York")
		ep(923, 6, time.Time{}, "date", "2024-03-11", "America/New_York")
		// Date line: civil 2011-12-29 before the jump, 2011-12-31 after;
		// 2011-12-30 never exists in Pacific/Apia.
		ep(931, 7, time.Date(2011, 12, 30, 5, 0, 0, 0, time.UTC), "instant", "", "Pacific/Apia")
		ep(932, 8, time.Date(2011, 12, 30, 10, 30, 0, 0, time.UTC), "instant", "", "Pacific/Apia")
		ep(933, 9, time.Time{}, "date", "2011-12-31", "Pacific/Apia")
		ep(903, 10, time.Time{}, "unknown", "", "")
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

	t.Run("calendar_roster", func(t *testing.T) {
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
			if _, skipped := counts["2011-12-30"]; skipped && c.Name == "date_line_skipped_day" {
				t.Fatalf("%s: invented event on skipped civil day 2011-12-30: %v", c.Name, counts)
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
				if w.UTCSeconds != 0 && ev["utcSeconds"] != float64(w.UTCSeconds) {
					t.Errorf("%s event %d utcSeconds = %v, want %d", c.Name, i, ev["utcSeconds"], w.UTCSeconds)
				}
			}
		}
	})

	t.Run("precision_transitions", func(t *testing.T) {
		for _, c := range want.Cases {
			status, page := get(t, fmt.Sprintf("from=%s&to=%s&zone=%s", c.From, c.To, c.Zone))
			if status != http.StatusOK {
				t.Fatalf("%s: status %d page %v", c.Name, status, page)
			}
			if page["unknownTotal"] != float64(want.UnknownTotal) {
				t.Fatalf("%s: unknownTotal = %v, want %d", c.Name, page["unknownTotal"], want.UnknownTotal)
			}
			events, _ := page["events"].([]any)
			if len(events) != len(c.Events) {
				t.Fatalf("%s: events = %d, want %d: %v", c.Name, len(events), len(c.Events), events)
			}
			for i, w := range c.Events {
				ev, _ := events[i].(map[string]any)
				if ev["precision"] != w.Precision {
					t.Errorf("%s event %d precision = %v, want %s (%v)", c.Name, i, ev["precision"], w.Precision, ev)
				}
				if w.Precision == "unknown" && fmt.Sprint(ev["civilDate"]) != "" && ev["civilDate"] != nil {
					t.Errorf("%s event %d unknown-precision carries civilDate %v: %v", c.Name, i, ev["civilDate"], ev)
				}
				if w.Precision == "instant" && w.UTCSeconds != 0 && ev["utcSeconds"] != float64(w.UTCSeconds) {
					t.Errorf("%s event %d utcSeconds = %v, want %d", c.Name, i, ev["utcSeconds"], w.UTCSeconds)
				}
			}
		}
	})
}
