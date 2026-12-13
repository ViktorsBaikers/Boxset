package library

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// TestEverydayCalendar proves the aggregate agenda over real provider rows:
// movie release classifications through ApplyMovieObservation and episode
// airings through the canonical episode scalars, with instant/date/unknown
// kept distinct, civil dates resolved in the selected zone, unknown events
// counted separately and never placed, keyset paging, and kind/library
// filters refusing out-of-scope rows.
func TestEverydayCalendar(t *testing.T) {
	l, db := testLibrary(t)
	lib := seedLibrary(t, l)
	detail, err := l.AddMovie(t.Context(), AddMovieRequest{LibraryID: lib, Profile: "HD-1080p", Facts: facts()})
	if err != nil {
		t.Fatal(err)
	}
	knownBool := func(v bool) *metadata.Fact[bool] {
		return &metadata.Fact[bool]{State: metadata.FactKnown, Value: v, Source: "tmdb"}
	}
	// Cinema instant: 2026-03-08T02:30Z is 2026-03-07 in America/New_York
	// (before the spring-forward gap); digital is date-only; physical unknown.
	instant := time.Date(2026, 3, 8, 2, 30, 0, 0, time.UTC).Unix()
	obs := metadata.MovieObservation{
		TitleID: int64(detail.ID), ProviderID: "603", ConfigurationRevision: 1, RequestedLanguage: "en",
		Representation: "tmdb.movie.v1", AccessPartitionDigest: strings.Repeat("a", 64),
		EndpointRef: "movie", AdmissionRef: "admission-1", InputSHA256: strings.Repeat("b", 64),
		ObservedAt: 100, AcceptedAt: 101, EvidenceOwner: "metadata", Source: "tmdb",
		ReleaseClassifications: []metadata.MovieReleaseObservation{
			{Type: metadata.ReleaseCinema, Moment: metadata.ReleaseFact{Type: metadata.ReleaseCinema, Known: true, Date: "2026-03-08", Premiere: instant}, Presence: knownBool(true), Premiere: knownBool(true)},
			{Type: metadata.ReleaseDigital, Moment: metadata.ReleaseFact{Type: metadata.ReleaseDigital, Known: true, Date: "2026-03-09"}, Presence: knownBool(true)},
			{Type: metadata.ReleasePhysical, Moment: metadata.ReleaseFact{Type: metadata.ReleasePhysical}, Presence: &metadata.Fact[bool]{State: metadata.FactUnknown}},
		},
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return metadata.ApplyMovieObservation(t.Context(), tx, obs)
	}); err != nil {
		t.Fatal(err)
	}
	// Series title, slot and two episodes: one instant, one date, (unknown
	// coverage via the movie physical channel).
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
	epInstant := time.Date(2026, 3, 8, 15, 0, 0, 0, time.UTC).Unix() // 2026-03-08 in New York
	exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
		VALUES (901, 900, 1, 1, 1, ?, 'instant', NULL, 'America/New_York')`, epInstant)
	exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
		VALUES (902, 900, 2, 1, 2, NULL, 'date', '2026-03-10', 'America/New_York')`)
	exec(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
		VALUES (903, 900, 3, 1, 3, NULL, 'unknown', NULL, NULL)`)

	read := func(q EverydayCalendarQuery) EverydayCalendarPage {
		t.Helper()
		var page EverydayCalendarPage
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			var err error
			page, err = l.EverydayCalendar(t.Context(), tx, q)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return page
	}
	q := EverydayCalendarQuery{From: "2026-03-01", To: "2026-03-31", Zone: "America/New_York"}
	page := read(q)
	if page.Total != 4 || page.UnknownTotal != 2 {
		t.Fatalf("totals = dated %d unknown %d, want 4/2; events %+v", page.Total, page.UnknownTotal, page.Events)
	}
	if page.DayCounts["2026-03-07"] != 1 || page.DayCounts["2026-03-08"] != 1 ||
		page.DayCounts["2026-03-09"] != 1 || page.DayCounts["2026-03-10"] != 1 {
		t.Fatalf("dayCounts = %v", page.DayCounts)
	}
	byKey := map[string]EverydayEvent{}
	for _, ev := range page.Events {
		byKey[ev.Kind+"/"+eventSubKey(ev)] = ev
	}
	cinema := byKey["movie/cinema"]
	if cinema.Precision != "instant" || cinema.CivilDate != "2026-03-07" || cinema.PremiereFact != "known_true" {
		t.Fatalf("cinema = %+v", cinema)
	}
	digital := byKey["movie/digital"]
	if digital.Precision != "date" || digital.SourceDate != "2026-03-09" || digital.CivilDate != "2026-03-09" || digital.UTCSeconds != nil {
		t.Fatalf("digital = %+v", digital)
	}
	physical := byKey["movie/physical"]
	if physical.Precision != "unknown" || physical.CivilDate != "" {
		t.Fatalf("physical unknown must stay unplaced: %+v", physical)
	}
	ep1 := byKey["series/901"]
	if ep1.Precision != "instant" || ep1.CivilDate != "2026-03-08" || ep1.Season != 1 || ep1.Number != 1 {
		t.Fatalf("episode 901 = %+v", ep1)
	}
	ep2 := byKey["series/902"]
	if ep2.Precision != "date" || ep2.SourceDate != "2026-03-10" {
		t.Fatalf("episode 902 = %+v", ep2)
	}
	// Kind filter: series only.
	only := read(EverydayCalendarQuery{From: q.From, To: q.To, Zone: q.Zone, Kind: "series"})
	if only.Total != 2 || only.UnknownTotal != 1 {
		t.Fatalf("series-only totals = %d/%d, want 2/1", only.Total, only.UnknownTotal)
	}
	// Library filter: an unconfigured library id matches nothing.
	none := read(EverydayCalendarQuery{From: q.From, To: q.To, Zone: q.Zone, LibraryID: new(int64(4242))})
	if none.Total != 0 || none.UnknownTotal != 0 {
		t.Fatalf("foreign library totals = %d/%d, want 0/0", none.Total, none.UnknownTotal)
	}
	// Slot filter resolves the series slot exactly.
	bySlot := read(EverydayCalendarQuery{From: q.From, To: q.To, Zone: q.Zone, Kind: "series", SlotID: new(int64(910))})
	if bySlot.Total != 0 {
		t.Fatalf("slot-filtered dated = %d (slot_episode rows absent), events %+v", bySlot.Total, bySlot.Events)
	}
	// Keyset walk: pages of 2 cover every event exactly once, unknowns last.
	seen := map[string]int{}
	cursor := ""
	for i := range 10 {
		p := read(EverydayCalendarQuery{From: q.From, To: q.To, Zone: q.Zone, Limit: 2, Cursor: cursor})
		for _, ev := range p.Events {
			seen[ev.Kind+"/"+eventSubKey(ev)]++
		}
		if p.NextCursor == "" {
			break
		}
		cursor = p.NextCursor
		if i == 9 {
			t.Fatal("paging did not terminate")
		}
	}
	if len(seen) != 6 {
		t.Fatalf("paged union = %v, want 6 distinct events", seen)
	}
	for k, n := range seen {
		if n != 1 {
			t.Fatalf("event %s seen %d times", k, n)
		}
	}
	// Refusals: oversized window, bad zone, foreign cursor.
	for name, bad := range map[string]EverydayCalendarQuery{
		"window":  {From: "2026-01-01", To: "2026-06-01", Zone: "UTC"},
		"zone":    {From: q.From, To: q.To, Zone: "Local"},
		"cursor":  {From: q.From, To: q.To, Zone: q.Zone, Cursor: "bogus"},
		"badkind": {From: q.From, To: q.To, Zone: q.Zone, Kind: "everything"},
	} {
		var err error
		_ = db.Read(t.Context(), func(tx *sql.Tx) error {
			_, err = l.EverydayCalendar(t.Context(), tx, bad)
			return nil
		})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", name, err)
		}
	}
	// Day window: exactly the selected-zone civil day.
	day := read(EverydayCalendarQuery{From: "2026-03-07", To: "2026-03-07", Zone: "America/New_York"})
	if day.Total != 1 || len(day.Events) == 0 || day.Events[0].CivilDate != "2026-03-07" {
		t.Fatalf("day page = %+v", day)
	}
}
