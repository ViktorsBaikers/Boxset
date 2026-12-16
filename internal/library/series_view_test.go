package library

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
)

func seriesDetailWorld(t *testing.T) *wantedWorld {
	t.Helper()
	w := newWantedWorld(t)
	w.episode(t, 1, 1, 1, AirInstant, "", "", wantedEvalAt-10000, true, true, "missing", "missing")
	w.episode(t, 2, 1, 2, AirInstant, "", "", wantedEvalAt+10000, true, false, "missing", "missing")
	w.episode(t, 3, 2, 1, AirDate, "2023-01-01", "", 0, true, true, "missing", "missing")
	w.episode(t, 4, 2, 2, AirUnknown, "", "", 0, false, false, "missing", "missing")
	// Current provider link naming the selected source identity.
	w.exec(t, `INSERT INTO series_provider_link
		(id, revision, title_id, provider, provider_id, payload, origin, eligibility, eligibility_revision, acquired_at)
		VALUES (501, 1, 1, 'tmdb', '101', '{}', 'source', 'current', 1, ?)`, wantedEvalAt-10000)
	// Episode provider links + active observations carrying names.
	for _, ep := range []int64{1, 2, 3, 4} {
		w.exec(t, `INSERT INTO episode_provider_link
			(id, revision, title_id, episode_id, provider, provider_id, payload, origin, eligibility, eligibility_revision, acquired_at)
			VALUES (?, 1, 1, ?, 'tmdb', ?, '{}', 'source', 'current', 1, ?)`,
			600+ep, ep, string(rune('0'+ep)), wantedEvalAt-10000)
	}
	obs := CatalogueObservation{
		Series:         ProviderRef{Provider: "tmdb", ID: "101"},
		RequestedOrder: "tmdb_default",
		Episodes: []EpisodeObservation{
			{ProviderID: "1", Season: 1, Number: 1, Name: new("Pilot"), Overview: new("First.")},
			{ProviderID: "3", Season: 2, Number: 1, Name: new("Return"), Overview: new("Back.")},
		},
	}
	payload, err := json.Marshal(obs)
	if err != nil {
		t.Fatal(err)
	}
	w.execTx(t, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO series_metadata_observation
			(revision, title_id, payload, origin, admission_ref, admission_revision, eligibility, eligibility_revision, acquired_at)
			VALUES (1, 1, ?, 'source', 'test', 1, 'current', 1, ?)`, string(payload), wantedEvalAt-10000)
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO series_metadata_active (title_id, observation_id, observation_revision) VALUES (1, ?, 1)`, id)
		return err
	})
	w.sync(t, 10)
	w.sync(t, 11)
	return w
}

func readDetail(t *testing.T, w *wantedWorld, q SeriesDetailQuery) SeriesDetail {
	t.Helper()
	if q.EvaluatedAt == 0 {
		q.EvaluatedAt = wantedEvalAt
	}
	var out SeriesDetail
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		out, err = w.lib.SeriesDetail(t.Context(), tx, q)
		return err
	})
	if err != nil {
		t.Fatalf("SeriesDetail: %v", err)
	}
	return out
}

func TestSeriesDetailSelectedSlotAndSeasons(t *testing.T) {
	w := seriesDetailWorld(t)
	d := readDetail(t, w, SeriesDetailQuery{TitleID: 1, SlotID: 10})
	if d.Name != "Wanted Show" || d.MetadataID != "tmdb:101" {
		t.Fatalf("identity = %q/%q", d.Name, d.MetadataID)
	}
	if d.SlotID != 10 || d.Provider != "tmdb" || d.ProviderID != "101" || d.SourceState != "current" || d.HeaderDenied {
		t.Fatalf("slot/source = %+v", d)
	}
	if len(d.Seasons) != 2 || d.Seasons[0].Season != 1 || d.Seasons[0].Total != 2 || d.Seasons[1].Season != 2 {
		t.Fatalf("seasons = %+v", d.Seasons)
	}
	if d.Seasons[1].UnknownAir != 1 {
		t.Fatalf("season2 unknown air = %+v, want 1", d.Seasons[1])
	}
	if d.SlotStats.TotalEpisodes != 4 || d.SlotStats.MonitoredEpisodes != 3 {
		t.Fatalf("stats = %+v", d.SlotStats)
	}
	if d.CastKnown || len(d.Cast) != 0 {
		t.Fatalf("cast must be labelled unknown, got %+v known=%v", d.Cast, d.CastKnown)
	}
	// Slot 11 sees its own monitored counts (ep2/ep4 unmonitored there).
	d11 := readDetail(t, w, SeriesDetailQuery{TitleID: 1, SlotID: 11})
	if d11.SlotStats.MonitoredEpisodes != 2 {
		t.Fatalf("slot11 monitored = %d, want 2", d11.SlotStats.MonitoredEpisodes)
	}
}

func TestSeriesDetailEpisodesPageAndCursor(t *testing.T) {
	w := seriesDetailWorld(t)
	var page EpisodePage
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		page, err = w.lib.SeriesEpisodes(t.Context(), tx, SeriesDetailQuery{
			TitleID: 1, SlotID: 10, Season: new(1), Limit: 1, EvaluatedAt: wantedEvalAt,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("page1 = %+v", page)
	}
	if page.Items[0].Name == nil || *page.Items[0].Name != "Pilot" {
		t.Fatalf("ep1 name = %v, want Pilot", page.Items[0].Name)
	}
	var page2 EpisodePage
	err = w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		page2, err = w.lib.SeriesEpisodes(t.Context(), tx, SeriesDetailQuery{
			TitleID: 1, SlotID: 10, Season: new(1), Limit: 1, Cursor: page.NextCursor, EvaluatedAt: wantedEvalAt,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page2.Items) != 1 || page2.Items[0].Number != 2 || page2.NextCursor != "" {
		t.Fatalf("page2 = %+v", page2)
	}
	if page2.Items[0].Name != nil {
		t.Fatalf("ep2 name must be unknown (nil), got %q", *page2.Items[0].Name)
	}
	// A cursor minted for season 1 refuses under season 2.
	err = w.db.Read(t.Context(), func(tx *sql.Tx) error {
		_, err := w.lib.SeriesEpisodes(t.Context(), tx, SeriesDetailQuery{
			TitleID: 1, SlotID: 10, Season: new(2), Limit: 1, Cursor: page.NextCursor, EvaluatedAt: wantedEvalAt,
		})
		return err
	})
	if err == nil {
		t.Fatal("cross-season cursor must refuse")
	}
}

func TestSeriesDetailHeaderDeniedWithholdsSource(t *testing.T) {
	w := seriesDetailWorld(t)
	w.exec(t, `UPDATE series_provider_link SET eligibility = 'expired' WHERE title_id = 1`)
	d := readDetail(t, w, SeriesDetailQuery{TitleID: 1, SlotID: 10})
	if !d.HeaderDenied || d.ProviderID != "" || d.SourceState != "denied" || !d.Partial {
		t.Fatalf("denied detail = %+v", d)
	}
	var page EpisodePage
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		page, err = w.lib.SeriesEpisodes(t.Context(), tx, SeriesDetailQuery{
			TitleID: 1, SlotID: 10, EvaluatedAt: wantedEvalAt,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range page.Items {
		if it.Name != nil {
			t.Fatalf("denied episode %d must carry no source name, got %q", it.EpisodeID, *it.Name)
		}
	}
}

func TestSeriesDetailNotFoundAndBadSlot(t *testing.T) {
	w := seriesDetailWorld(t)
	err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		_, err := w.lib.SeriesDetail(t.Context(), tx, SeriesDetailQuery{TitleID: 999, SlotID: 10, EvaluatedAt: wantedEvalAt})
		return err
	})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing title err = %v, want ErrNotFound", err)
	}
	err = w.db.Read(t.Context(), func(tx *sql.Tx) error {
		_, err := w.lib.SeriesDetail(t.Context(), tx, SeriesDetailQuery{TitleID: 1, SlotID: 999, EvaluatedAt: wantedEvalAt})
		return err
	})
	if err == nil {
		t.Fatal("foreign slot must refuse")
	}
	_ = context.Background
}
