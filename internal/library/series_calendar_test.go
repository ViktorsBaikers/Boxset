package library

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

// calendarWorld: title 1 (slots 10 hd monitored, 11 uhd) plus sibling
// title 2 (slot 20). Air facts straddle the 2024-03-10 America/New_York
// spring-forward day (23h): instants before/after the 02:00 gap, a
// date-only row on the same civil day, an unknown row, and a row exactly
// at the next civil midnight.
func calendarWorld(t *testing.T) *wantedWorld {
	t.Helper()
	w := newWantedWorld(t)
	at := func(s string) int64 {
		v, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return v.Unix()
	}
	// ep1 01:30 EST (before gap), ep2 03:30 EDT (after gap),
	// ep3 date-only 2024-03-10, ep4 unknown, ep5 at Mar 11 00:00 EDT.
	w.episode(t, 1, 1, 1, AirInstant, "", "", at("2024-03-10T06:30:00Z"), true, true, "missing", "missing")
	w.episode(t, 2, 1, 2, AirInstant, "", "", at("2024-03-10T07:30:00Z"), true, false, "missing", "missing")
	w.episode(t, 3, 1, 3, AirDate, "2024-03-10", "America/New_York", 0, true, true, "missing", "missing")
	w.episode(t, 4, 1, 4, AirUnknown, "", "", 0, false, false, "missing", "missing")
	w.episode(t, 5, 1, 5, AirInstant, "", "", at("2024-03-11T04:00:00Z"), true, true, "missing", "missing")
	// Sibling title 2, same slot key, one instant inside the window.
	w.exec(t, `INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tmdb:202', 'series', 'Sibling Show')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (20, 2, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	w.exec(t, `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision)
		VALUES (101, 2, 101, 1, 1, ?, 'instant')`, at("2024-03-10T12:00:00Z"))
	w.exec(t, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
		VALUES (20, 101, 2, 101, 1, 'missing', 0, ?)`, at("2024-03-10T12:00:00Z"))
	// Library 99 holds only title 1.
	w.exec(t, `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile) VALUES (99, 'CalLib', 1, 'en', 'en', 'p')`)
	w.exec(t, `INSERT INTO library_title (library_id, title_id) VALUES (99, 1)`)
	w.sync(t, 10)
	w.sync(t, 11)
	w.execTx(t, func(tx *sql.Tx) error {
		return SyncSeriesWantedProjection(t.Context(), tx, 2, 20, wantedEvalAt, "UTC")
	})
	return w
}

func readCalendar(t *testing.T, w *wantedWorld, q CalendarQuery) CalendarPage {
	t.Helper()
	if q.EvaluatedAt == 0 {
		q.EvaluatedAt = wantedEvalAt
	}
	var out CalendarPage
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		out, err = w.lib.SeriesCalendar(t.Context(), tx, q)
		return err
	})
	if err != nil {
		t.Fatalf("SeriesCalendar(%+v): %v", q, err)
	}
	return out
}

func calIDs(p CalendarPage) []int64 {
	ids := []int64{}
	for _, it := range p.Items {
		ids = append(ids, it.EpisodeID)
	}
	return ids
}

func TestSeriesCalendarMembershipOracle(t *testing.T) {
	w := calendarWorld(t)
	loc, _ := time.LoadLocation("America/New_York")
	// Independent oracle: civil interval [Mar 10, Mar 11) in zone via
	// stdlib civil arithmetic only; membership from fixture facts.
	start := time.Date(2024, 3, 10, 0, 0, 0, 0, loc)
	end := start.AddDate(0, 0, 1)
	type fx struct {
		id      int64
		inst    *time.Time
		date    string
		unknown bool
		desired bool
		remain  bool
	}
	t1 := func(s string) *time.Time { v, _ := time.Parse(time.RFC3339, s); return &v }
	facts := []fx{
		{id: 1, inst: t1("2024-03-10T06:30:00Z"), desired: true, remain: true},
		{id: 2, inst: t1("2024-03-10T07:30:00Z"), desired: true, remain: true},
		{id: 3, date: "2024-03-10", desired: true, remain: true},
		{id: 4, unknown: true},
		{id: 5, inst: t1("2024-03-11T04:00:00Z"), desired: true, remain: true},
		{id: 101, inst: t1("2024-03-10T12:00:00Z"), desired: true, remain: true},
	}
	var wantSched []int64
	wantUnknown := int64(0)
	for _, f := range facts {
		// slot scope hd (10 for title1, 20 for title2): all desired rows.
		if f.unknown {
			wantUnknown++
			continue
		}
		var in bool
		if f.inst != nil {
			in = !f.inst.Before(start) && f.inst.Before(end)
		} else {
			in = f.date >= "2024-03-10" && f.date < "2024-03-11"
		}
		if in {
			wantSched = append(wantSched, f.id)
		}
	}
	// wantSched order: displayDay, timed before date_only, then UTC.
	order := map[int64]int{1: 0, 2: 1, 101: 2, 3: 3}
	for i := range len(wantSched) {
		for j := i + 1; j < len(wantSched); j++ {
			if order[wantSched[j]] < order[wantSched[i]] {
				wantSched[i], wantSched[j] = wantSched[j], wantSched[i]
			}
		}
	}
	page := readCalendar(t, w, CalendarQuery{View: "agenda", StartDate: "2024-03-10", Days: 1, Zone: "America/New_York", SlotKey: "hd"})
	if page.Total != int64(len(wantSched)) || page.UnknownTotal != wantUnknown {
		t.Fatalf("totals = %d/%d, want %d/%d", page.Total, page.UnknownTotal, len(wantSched), wantUnknown)
	}
	got := calIDs(page)
	if len(got) != len(wantSched) {
		t.Fatalf("ids = %v, want %v", got, wantSched)
	}
	for i := range got {
		if got[i] != wantSched[i] {
			t.Fatalf("ids = %v, want %v", got, wantSched)
		}
	}
	if page.Interval.StartUTC != start.Unix() || page.Interval.EndUTCExcl != end.Unix() {
		t.Fatalf("interval = %+v, want [%d,%d)", page.Interval, start.Unix(), end.Unix())
	}
	if end.Sub(start) != 23*time.Hour {
		t.Fatalf("oracle sanity: spring day = %v, want 23h", end.Sub(start))
	}
	// Display facts: ep1 timed 01:30 on Mar 10; ep3 date-only Mar 10 no time.
	byID := map[int64]CalendarItem{}
	for _, it := range page.Items {
		byID[it.EpisodeID] = it
	}
	if byID[1].Group != "timed" || byID[1].DisplayDay != "2024-03-10" || byID[1].DisplayTime != "01:30" {
		t.Fatalf("ep1 display = %+v", byID[1])
	}
	if byID[2].DisplayTime != "03:30" {
		t.Fatalf("ep2 display = %+v, want max gap jump to 03:30 EDT", byID[2])
	}
	if byID[3].Group != "date_only" || byID[3].DisplayDay != "2024-03-10" || byID[3].DisplayTime != "" || byID[3].DisplayZone != "America/New_York" {
		t.Fatalf("ep3 display = %+v", byID[3])
	}
	if !byID[1].Desired || !byID[1].Remaining || byID[1].Available {
		t.Fatalf("ep1 state = %+v, want desired+remaining, not available", byID[1])
	}
}

func TestSeriesCalendarStateTitleLibraryAndPaging(t *testing.T) {
	w := calendarWorld(t)
	base := CalendarQuery{View: "week", StartDate: "2024-03-09", Days: 7, Zone: "America/New_York"}
	// remaining == desired here (nothing available): same scheduled set.
	rem := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, State: "remaining", SlotKey: "hd"})
	if rem.Total != 5 { // ep1,2,3,5 title1 + ep101 title2
		t.Fatalf("remaining total = %d, ids %v", rem.Total, calIDs(rem))
	}
	// Title-only scope.
	title := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, TitleID: 2})
	if title.Total != 1 || len(title.Items) != 1 || title.Items[0].EpisodeID != 101 {
		t.Fatalf("title-only = %+v", title)
	}
	// Library scope excludes sibling title 2.
	lib := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, LibraryID: 99, SlotKey: "hd"})
	if lib.Total != 4 {
		t.Fatalf("library total = %d ids %v, want 4 (title1 only)", lib.Total, calIDs(lib))
	}
	// Desired on slot 11 (uhd): ep2/ep4 unmonitored there, so ep2 out.
	uhd := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, State: "desired", SlotKey: "uhd"})
	for _, id := range calIDs(uhd) {
		if id == 2 || id == 101 {
			t.Fatalf("uhd ids %v must exclude ep2 (unmonitored) and sibling", calIDs(uhd))
		}
	}
	// Title-only second page through cursor.
	p1 := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, TitleID: 1, SlotKey: "hd", Limit: 2})
	if p1.Total != 4 || len(p1.Items) != 2 || p1.NextCursor == "" {
		t.Fatalf("page1 total=%d items=%v cursor=%q", p1.Total, calIDs(p1), p1.NextCursor)
	}
	p2 := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, TitleID: 1, SlotKey: "hd", Limit: 2, Cursor: p1.NextCursor})
	if p2.Total != 4 || len(p2.Items) != 2 || p2.NextCursor != "" {
		t.Fatalf("page2 total=%d items=%v cursor=%q", p2.Total, calIDs(p2), p2.NextCursor)
	}
	seen := map[int64]bool{}
	for _, id := range append(calIDs(p1), calIDs(p2)...) {
		if seen[id] {
			t.Fatalf("duplicate across pages: %v", append(calIDs(p1), calIDs(p2)...))
		}
		seen[id] = true
	}
	// Changed state/title/slot reject the cursor.
	for name, q := range map[string]CalendarQuery{
		"state": {View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, TitleID: 1, SlotKey: "hd", Limit: 2, State: "remaining"},
		"title": {View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, TitleID: 2, SlotKey: "hd", Limit: 2},
		"slot":  {View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, TitleID: 1, SlotKey: "uhd", Limit: 2},
	} {
		q.Cursor = p1.NextCursor
		var err error
		_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
			_, err = w.lib.SeriesCalendar(t.Context(), tx, q)
			return err
		})
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s-changed cursor err = %v, want ErrInvalidInput", name, err)
		}
	}
	// Unknown precision: separate scope, never a timed slot. Ep4 is
	// unknown on both slots, so the unscoped total counts both rows.
	unk := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, Precision: "unknown"})
	if unk.UnknownTotal != 2 || unk.Total != 2 || len(unk.Items) != 2 {
		t.Fatalf("unknown page = %+v", unk)
	}
	for _, it := range unk.Items {
		if it.EpisodeID != 4 || it.Group != "unknown" || it.DisplayDay != "" || it.DisplayTime != "" {
			t.Fatalf("unknown item = %+v", it)
		}
	}
	unkHD := readCalendar(t, w, CalendarQuery{View: base.View, StartDate: base.StartDate, Days: base.Days, Zone: base.Zone, Precision: "unknown", SlotKey: "hd"})
	if unkHD.UnknownTotal != 1 || len(unkHD.Items) != 1 || unkHD.Items[0].EpisodeID != 4 {
		t.Fatalf("unknown hd page = %+v", unkHD)
	}
}

func TestSeriesCalendarValidationAndZones(t *testing.T) {
	w := calendarWorld(t)
	readErr := func(q CalendarQuery) error {
		if q.EvaluatedAt == 0 {
			q.EvaluatedAt = wantedEvalAt
		}
		var err error
		_ = w.db.Read(t.Context(), func(tx *sql.Tx) error {
			_, err = w.lib.SeriesCalendar(t.Context(), tx, q)
			return err
		})
		return err
	}
	if err := readErr(CalendarQuery{View: "agenda", StartDate: "2024-03-10", Days: 32, Zone: "UTC"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("32 days err = %v, want invalid (31day+1 rejected)", err)
	}
	if err := readErr(CalendarQuery{View: "week", StartDate: "2024-03-10", Days: 8, Zone: "UTC"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("week 8 days err = %v, want invalid", err)
	}
	if err := readErr(CalendarQuery{View: "agenda", StartDate: "2024-03-10", Days: 1, Zone: "Nope/Zone"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad zone err = %v, want invalid", err)
	}
	if err := readErr(CalendarQuery{View: "agenda", StartDate: "2024-13-40", Days: 1, Zone: "UTC"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad date err = %v, want invalid", err)
	}
	if err := readErr(CalendarQuery{View: "agenda", StartDate: "2024-03-10", Days: 1, Zone: "UTC", State: "bogus"}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad state err = %v, want invalid", err)
	}
	// Repeated hour (fallback): 2024-11-03 in New York is 25h; the
	// second 01:30 (EST) still belongs to Nov 3, membership is by UTC.
	page := readCalendar(t, w, CalendarQuery{View: "agenda", StartDate: "2011-12-29", Days: 3, Zone: "Pacific/Apia"})
	// Apia skipped 2011-12-30: interval covers Dec 29 + Dec 31 civil days.
	if page.Interval.EndDateExclusive != "2012-01-01" {
		t.Fatalf("apia interval = %+v", page.Interval)
	}
	nov := readCalendar(t, w, CalendarQuery{View: "agenda", StartDate: "2024-11-03", Days: 1, Zone: "America/New_York"})
	start := time.Date(2024, 11, 3, 0, 0, 0, 0, mustLoc(t, "America/New_York"))
	end := start.AddDate(0, 0, 1)
	if nov.Interval.StartUTC != start.Unix() || nov.Interval.EndUTCExcl != end.Unix() || end.Sub(start) != 25*time.Hour {
		t.Fatalf("fallback interval = %+v want 25h [%d,%d)", nov.Interval, start.Unix(), end.Unix())
	}
	_ = context.Background
}

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	l, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestSeriesCalendarNoWrites(t *testing.T) {
	w := calendarWorld(t)
	var before, after int64
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT total_changes()`).Scan(&before); err != nil {
			return err
		}
		if _, err := w.lib.SeriesCalendar(t.Context(), tx, CalendarQuery{
			View: "week", StartDate: "2024-03-09", Days: 7, Zone: "America/New_York", EvaluatedAt: wantedEvalAt,
		}); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT total_changes()`).Scan(&after)
	})
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("calendar read wrote: total_changes %d -> %d", before, after)
	}
}
