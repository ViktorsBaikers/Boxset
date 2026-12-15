package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestEverydayB001 independently consumes the same generated calendar
// aggregate over one civil day (the agenda window): the instant and
// date-only events roster on that day with their own precision, and
// the unknown-precision episode is counted separately, unplaced.
func TestEverydayB001(t *testing.T) {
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
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (951, 900, 1, 1, 1, ?, 'instant', NULL, 'UTC')`, time.Date(2024, 2, 29, 2, 30, 0, 0, time.UTC).Unix())
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (952, 900, 2, 1, 2, NULL, 'date', '2024-02-29', 'UTC')`)
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (953, 900, 3, 1, 3, NULL, 'unknown', NULL, NULL)`)
	})
	defer ts.Close()

	get := func(t *testing.T) (int, map[string]any) {
		t.Helper()
		resp, err := ts.Client().Get(ts.URL + "/api/v1/calendar?from=2024-02-29&to=2024-02-29&zone=UTC")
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

	byEpisode := func(page map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		events, _ := page["events"].([]any)
		for _, raw := range events {
			ev, _ := raw.(map[string]any)
			out[fmt.Sprint(ev["episodeId"])] = ev
		}
		return out
	}

	t.Run("calendar_roster", func(t *testing.T) {
		status, page := get(t)
		if status != http.StatusOK {
			t.Fatalf("status %d page %v", status, page)
		}
		if page["total"] != float64(2) || page["unknownTotal"] != float64(1) {
			t.Fatalf("totals = %v/%v, want 2/1: %v", page["total"], page["unknownTotal"], page)
		}
		counts, _ := page["dayCounts"].(map[string]any)
		if counts["2024-02-29"] != float64(2) {
			t.Fatalf("dayCounts = %v, want 2024-02-29:2", counts)
		}
		events := byEpisode(page)
		if len(events) != 3 {
			t.Fatalf("events = %v, want episodes 951, 952 and unplaced 953", events)
		}
		if events["951"] == nil || events["952"] == nil || events["953"] == nil {
			t.Fatalf("roster by episode = %v", events)
		}
	})

	t.Run("precision_transitions", func(t *testing.T) {
		status, page := get(t)
		if status != http.StatusOK {
			t.Fatalf("status %d page %v", status, page)
		}
		events := byEpisode(page)
		inst, date := events["951"], events["952"]
		if inst == nil || date == nil {
			t.Fatalf("events = %v", events)
		}
		if inst["precision"] != "instant" || fmt.Sprint(inst["civilDate"]) != "2024-02-29" {
			t.Fatalf("instant event = %v", inst)
		}
		if date["precision"] != "date" || fmt.Sprint(date["civilDate"]) != "2024-02-29" {
			t.Fatalf("date event = %v", date)
		}
		unknown := events["953"]
		if unknown["precision"] != "unknown" {
			t.Fatalf("unknown event = %v, want precision unknown", unknown)
		}
		if civil := fmt.Sprint(unknown["civilDate"]); civil != "" && civil != "<nil>" {
			t.Fatalf("unknown event civilDate = %v, want empty", unknown["civilDate"])
		}
	})
}
