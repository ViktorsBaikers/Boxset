package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestEverydayB002 independently consumes the same generated aggregate
// roster as Month: a leap-year February civil window (29 days, within the
// 93-day cap), order/counts/badges against the fixture oracle, unknowns
// never placed, and foreign range/cursor refusal.
func TestEverydayB002(t *testing.T) {
	raw, err := os.ReadFile("../library/testdata/everyday_month.json")
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Zone         string           `json:"zone"`
		From         string           `json:"from"`
		To           string           `json:"to"`
		Total        int64            `json:"total"`
		UnknownTotal int64            `json:"unknownTotal"`
		DayCounts    map[string]int64 `json:"dayCounts"`
		Events       []struct {
			Key          string `json:"key"`
			CivilDate    string `json:"civilDate"`
			Precision    string `json:"precision"`
			PremiereFact string `json:"premiereFact"`
		} `json:"events"`
	}
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}

	ts := libraryServer(t, func(db *store.DB, l *library.Library) {
		lib, err := l.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		year := 1999
		detail, err := l.AddMovie(t.Context(), library.AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: metadata.MovieFacts{TMDBID: 603, Title: "The Matrix", Year: &year, Overview: "A hacker learns the truth.", PosterPath: "/matrix.jpg"}})
		if err != nil {
			t.Fatal(err)
		}
		knownBool := func(v bool) *metadata.Fact[bool] {
			return &metadata.Fact[bool]{State: metadata.FactKnown, Value: v, Source: "tmdb"}
		}
		instant := time.Date(2024, 2, 29, 2, 30, 0, 0, time.UTC).Unix()
		obs := metadata.MovieObservation{
			TitleID: int64(detail.ID), ProviderID: "603", ConfigurationRevision: 1, RequestedLanguage: "en",
			Representation: "tmdb.movie.v1", AccessPartitionDigest: strings.Repeat("a", 64),
			EndpointRef: "movie", AdmissionRef: "admission-1", InputSHA256: strings.Repeat("b", 64),
			ObservedAt: 100, AcceptedAt: 101, EvidenceOwner: "metadata", Source: "tmdb",
			ReleaseClassifications: []metadata.MovieReleaseObservation{
				{Type: metadata.ReleaseCinema, Moment: metadata.ReleaseFact{Type: metadata.ReleaseCinema, Known: true, Date: "2024-02-29", Premiere: instant}, Presence: knownBool(true), Premiere: knownBool(true)},
				{Type: metadata.ReleasePhysical, Moment: metadata.ReleaseFact{Type: metadata.ReleasePhysical}, Presence: &metadata.Fact[bool]{State: metadata.FactUnknown}},
			},
		}
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			return metadata.ApplyMovieObservation(t.Context(), tx, obs)
		}); err != nil {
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
		epInstant := time.Date(2024, 2, 8, 15, 0, 0, 0, time.UTC).Unix()
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (901, 900, 1, 1, 1, ?, 'instant', NULL, 'America/New_York')`, epInstant)
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (902, 900, 2, 1, 2, NULL, 'date', '2024-02-10', 'America/New_York')`)
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (903, 900, 3, 1, 3, NULL, 'unknown', NULL, NULL)`)
		exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			VALUES (904, 900, 4, 1, 4, NULL, 'date', '2024-02-29', 'America/New_York')`)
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
		status, page := get(t, fmt.Sprintf("from=%s&to=%s&zone=%s", want.From, want.To, want.Zone))
		if status != http.StatusOK {
			t.Fatalf("status %d page %v", status, page)
		}
		if page["total"] != float64(want.Total) || page["unknownTotal"] != float64(want.UnknownTotal) {
			t.Fatalf("totals = %v/%v, want %d/%d", page["total"], page["unknownTotal"], want.Total, want.UnknownTotal)
		}
		counts, _ := page["dayCounts"].(map[string]any)
		for day, n := range want.DayCounts {
			if counts[day] != float64(n) {
				t.Fatalf("dayCounts[%s] = %v, want %d (all %v)", day, counts[day], n, counts)
			}
		}
		events, _ := page["events"].([]any)
		if len(events) != len(want.Events) {
			t.Fatalf("events = %d, want %d: %v", len(events), len(want.Events), events)
		}
		for i, w := range want.Events {
			ev, _ := events[i].(map[string]any)
			key := fmt.Sprintf("%s/%v", ev["kind"], ev["episodeId"])
			if ev["kind"] == "movie" {
				key = "movie/" + fmt.Sprint(ev["releaseType"])
			}
			if key != w.Key {
				t.Errorf("event %d key = %s, want %s (%v)", i, key, w.Key, ev)
			}
			if fmt.Sprint(ev["civilDate"]) != w.CivilDate && (w.CivilDate != "" || ev["civilDate"] != nil) {
				t.Errorf("event %d civilDate = %v, want %q", i, ev["civilDate"], w.CivilDate)
			}
			if ev["precision"] != w.Precision {
				t.Errorf("event %d precision = %v, want %s", i, ev["precision"], w.Precision)
			}
			if w.PremiereFact != "" && ev["premiereFact"] != w.PremiereFact {
				t.Errorf("event %d premiereFact = %v, want %s", i, ev["premiereFact"], w.PremiereFact)
			}
		}
	})

	t.Run("precision_transitions", func(t *testing.T) {
		status, page := get(t, fmt.Sprintf("from=%s&to=%s&zone=%s", want.From, want.To, want.Zone))
		if status != http.StatusOK {
			t.Fatalf("status %d page %v", status, page)
		}
		if page["unknownTotal"] != float64(want.UnknownTotal) {
			t.Fatalf("unknownTotal = %v, want %d", page["unknownTotal"], want.UnknownTotal)
		}
		events, _ := page["events"].([]any)
		if len(events) != len(want.Events) {
			t.Fatalf("events = %d, want %d: %v", len(events), len(want.Events), events)
		}
		for i, w := range want.Events {
			ev, _ := events[i].(map[string]any)
			if ev["precision"] != w.Precision {
				t.Errorf("event %d precision = %v, want %s (%v)", i, ev["precision"], w.Precision, ev)
			}
			if w.Precision == "unknown" && fmt.Sprint(ev["civilDate"]) != "" && ev["civilDate"] != nil {
				t.Errorf("event %d unknown-precision carries civilDate %v: %v", i, ev["civilDate"], ev)
			}
		}
	})

	t.Run("month_window_refused", func(t *testing.T) {
		status, _ := get(t, "from=2024-01-01&to=2024-04-15&zone=UTC")
		if status == http.StatusOK {
			t.Fatalf("oversized window accepted: %d", status)
		}
	})
}
