package indexer

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// seedSeriesSearchRows writes one series title, one slot and four episodes:
// S01E01/S01E02 desired (missing, monitored), S01E03 available, S02E01
// unmonitored. Only E01/E02 are ever desired targets.
func seedSeriesSearchRows(t *testing.T, db *store.DB) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:77', 'series', 'Night Court')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (9, 1, '1080p', '1080p', '1080p', 1, 'local', 1, 'en', 'en')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (101, 1, 1, 1, 1, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (102, 1, 2, 1, 2, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (103, 1, 3, 1, 3, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (201, 1, 4, 2, 1, 'unknown')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 101, 1, 1, 1, 'missing')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 102, 1, 2, 1, 'missing')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 103, 1, 3, 1, 'on_disk')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 201, 1, 4, 0, 'missing')`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(t.Context(), stmt); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSeriesSearchAcceptedScope(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	seedSeriesSearchRows(t, db)

	resolve := func(scope SeriesScope) ([]SeriesTarget, error) {
		var out []SeriesTarget
		err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			out, err = ResolveSeriesScope(ctx, tx, 1, 9, scope)
			return err
		})
		return out, err
	}

	episode, err := resolve(SeriesScope{Kind: SeriesScopeEpisode, EpisodeIDs: []int64{102}})
	if err != nil || len(episode) != 1 || episode[0] != (SeriesTarget{EpisodeID: 102, Season: 1, Number: 2}) {
		t.Fatalf("episode scope = %+v err %v", episode, err)
	}
	season, err := resolve(SeriesScope{Kind: SeriesScopeSeason, Season: 1})
	if err != nil || len(season) != 2 || season[0].EpisodeID != 101 || season[1].EpisodeID != 102 {
		t.Fatalf("season scope = %+v err %v, want only desired S01E01/E02", season, err)
	}
	series, err := resolve(SeriesScope{Kind: SeriesScopeSeries})
	if err != nil || len(series) != 2 {
		t.Fatalf("series scope = %+v err %v, want the full desired set only", series, err)
	}
	// An available or unmonitored episode is outside the desired set and
	// refuses the whole acceptance.
	if _, err := resolve(SeriesScope{Kind: SeriesScopeEpisode, EpisodeIDs: []int64{101, 103}}); !errors.Is(err, ErrSeriesScopeNotFound) {
		t.Fatalf("mixed episode scope err = %v, want ErrSeriesScopeNotFound", err)
	}
	if _, err := resolve(SeriesScope{Kind: SeriesScopeSeason, Season: 2}); !errors.Is(err, ErrSeriesScopeNotFound) {
		t.Fatalf("empty season scope err = %v, want ErrSeriesScopeNotFound", err)
	}
	if _, err := resolve(SeriesScope{Kind: SeriesScopeEpisode, EpisodeIDs: []int64{101, 101}}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicate episode scope err = %v, want ErrInvalidInput", err)
	}

	texts, err := SeriesQueryTexts("Night Court", SeriesScope{Kind: SeriesScopeEpisode}, []SeriesTarget{{EpisodeID: 102, Season: 1, Number: 2}})
	if err != nil || len(texts) != 1 || texts[0] != "Night Court S01E02" {
		t.Fatalf("episode texts = %v err %v", texts, err)
	}
	texts, err = SeriesQueryTexts("Night Court", SeriesScope{Kind: SeriesScopeSeason}, season)
	if err != nil || len(texts) != 1 || texts[0] != "Night Court S01" {
		t.Fatalf("season texts = %v err %v", texts, err)
	}
	texts, err = SeriesQueryTexts("Night Court", SeriesScope{Kind: SeriesScopeSeries}, series)
	if err != nil || len(texts) != 1 || texts[0] != "Night Court" {
		t.Fatalf("series texts = %v err %v", texts, err)
	}

	releases := []Release{
		{Ref: ReleaseRef{ID: 1, SourceID: 5, SearchID: 7, QueryID: 8, Key: "k1"}, Title: "Night.Court.S01E02.1080p.WEB-DL.x264-GRP"},
		{Ref: ReleaseRef{ID: 2, SourceID: 5, SearchID: 7, QueryID: 8, Key: "k2"}, Title: "Night.Court.S01E09.1080p.WEB-DL.x264-GRP"},
		{Ref: ReleaseRef{ID: 3, SourceID: 5, SearchID: 7, QueryID: 8, Key: "k3"}, Title: "Night.Court.S01.COMPLETE.1080p.WEB-DL.x264-GRP"},
		{Ref: ReleaseRef{ID: 4, SourceID: 5, SearchID: 7, QueryID: 8, Key: "k4"}, Title: "totally unparseable release name"},
	}
	evals, err := EvaluateSeriesReleases(ctx, releases, season)
	if err != nil {
		t.Fatal(err)
	}
	if len(evals) != 4 {
		t.Fatalf("evaluations = %+v, want one per retained release", evals)
	}
	if evals[0].Outcome != "accepted" || len(evals[0].EpisodeIDs) != 1 || evals[0].EpisodeIDs[0] != 102 {
		t.Fatalf("in-scope evaluation = %+v, want accepted E02", evals[0])
	}
	if evals[1].Outcome != "rejected" || evals[1].Reason != "episode_out_of_scope" {
		t.Fatalf("out-of-scope evaluation = %+v, want rejected with reason", evals[1])
	}
	if evals[2].Outcome != "accepted" || len(evals[2].EpisodeIDs) != 2 {
		t.Fatalf("season-pack evaluation = %+v, want accepted over both desired episodes", evals[2])
	}
	if evals[3].Outcome != "review" || evals[3].Reason != "release_unparsed" {
		t.Fatalf("unparsed evaluation = %+v, want review, never dropped or accepted", evals[3])
	}
	_ = context.Background()
}
