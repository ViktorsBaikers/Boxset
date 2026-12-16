// SPDX-License-Identifier: GPL-3.0

package server

import (
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestSeriesSurfaceComposition(t *testing.T) {
	w := newSeriesWorld(t)
	w.add(t)
	ctx := seriesDelegateCtx(t.Context())
	d, err := w.s.SeriesDetail(ctx, library.SeriesDetailQuery{TitleID: w.titleID, SlotID: w.slotID})
	if err != nil {
		t.Fatalf("SeriesDetail: %v", err)
	}
	if d.TitleID != w.titleID || d.SlotID != w.slotID || d.Name != "Night Court" {
		t.Fatalf("detail identity = %+v", d)
	}
	if len(d.Seasons) != 1 || d.Seasons[0].Season != 1 || d.Seasons[0].Total != 2 {
		t.Fatalf("seasons = %+v", d.Seasons)
	}
	if d.SlotStats.TotalEpisodes != 2 {
		t.Fatalf("stats total = %d, want 2", d.SlotStats.TotalEpisodes)
	}
	const at = int64(1800000000)
	page, err := w.s.SeriesEpisodes(ctx, library.SeriesDetailQuery{TitleID: w.titleID, SlotID: w.slotID, Limit: 1, EvaluatedAt: at, EvaluationZone: "UTC"})
	if err != nil {
		t.Fatalf("SeriesEpisodes: %v", err)
	}
	if page.Total != 2 || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("page1 = %+v", page)
	}
	page2, err := w.s.SeriesEpisodes(ctx, library.SeriesDetailQuery{
		TitleID: w.titleID, SlotID: w.slotID, Limit: 1, Cursor: page.NextCursor,
		EvaluatedAt: at, EvaluationZone: "UTC",
	})
	if err != nil {
		t.Fatalf("SeriesEpisodes page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != "" {
		t.Fatalf("page2 = %+v", page2)
	}
	if d.Provider != "tmdb" {
		t.Fatalf("provider = %q, want tmdb (selected source)", d.Provider)
	}
	// Calendar composition opens the same authorized snapshot.
	cal, err := w.s.SeriesCalendar(ctx, library.CalendarQuery{
		View: "agenda", StartDate: "2026-11-07", Days: 8, Zone: "UTC", TitleID: w.titleID, EvaluatedAt: at,
	})
	if err != nil {
		t.Fatalf("SeriesCalendar: %v", err)
	}
	if cal.Total != 2 || len(cal.Items) != 2 || cal.Interval.StartDate != "2026-11-07" || cal.Interval.EndDateExclusive != "2026-11-15" {
		t.Fatalf("calendar = %+v total=%d", cal.Items, cal.Total)
	}
	for _, it := range cal.Items {
		if it.Group != "date_only" || it.DisplayTime != "" || it.SlotID != w.slotID {
			t.Fatalf("calendar item = %+v, want date_only on seeded slot", it)
		}
	}
	// 32-day agenda is rejected by the lower read, never truncated.
	if _, err := w.s.SeriesCalendar(ctx, library.CalendarQuery{
		View: "agenda", StartDate: "2026-11-01", Days: 32, Zone: "UTC", TitleID: w.titleID, EvaluatedAt: at,
	}); err == nil {
		t.Fatal("32-day calendar accepted, want rejection")
	}
}
