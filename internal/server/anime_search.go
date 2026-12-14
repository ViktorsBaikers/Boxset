package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Pack-first anime search (SLICE-005). The season-scope pack search runs on
// the common finite ledger first; its retained evaluations are judged by
// the library planner against owned/in-flight scope. A satisfying pack
// returns with zero singles calls — the episode-scope campaign is never
// accepted. Otherwise one episode-scope campaign covers only the missing
// eligible targets the planner leaves. Accepted packs and grabs keep their
// common receipts; this composition never re-grabs satisfied scope.

type AnimePackFirstResult struct {
	Plan       library.AnimeSearchPlan
	Pack       api.SeriesSearchCheckpoint
	Singles    *api.SeriesSearchCheckpoint
	HasSingles bool
}

// animePacksFromEvaluations converts common accepted/rejected evaluations
// into planner coverage. Only accepted evaluations cover episodes.
func animePacksFromEvaluations(evaluations []indexer.SeriesReleaseEvaluation) []library.AnimePackCoverage {
	packs := make([]library.AnimePackCoverage, 0, len(evaluations))
	for _, ev := range evaluations {
		packs = append(packs, library.AnimePackCoverage{
			Key: ev.Key, Accepted: ev.Outcome == "accepted",
			Reason: ev.Reason, Covers: ev.EpisodeIDs,
		})
	}
	return packs
}

func planAnimePackFirst(facts library.AnimeFacts, titleName string, season int,
	targets []indexer.SeriesTarget, ordByEpisode map[int64]int,
	owned, inFlight []int64, evaluations []indexer.SeriesReleaseEvaluation) (library.AnimeSearchPlan, error) {
	aliases := make([]string, 0, len(facts.Aliases))
	for _, a := range facts.Aliases {
		aliases = append(aliases, a.Text)
	}
	animeTargets := make([]library.AnimeSearchTarget, 0, len(targets))
	for _, t := range targets {
		animeTargets = append(animeTargets, library.AnimeSearchTarget{
			EpisodeID: t.EpisodeID, Season: t.Season, Number: t.Number,
			Absolute: ordByEpisode[t.EpisodeID],
		})
	}
	return library.PlanAnimeSearch(library.AnimeSearchInput{
		TitleName: titleName, Aliases: aliases,
		PreferredOrder: facts.Property.PreferredOrder, Season: season,
		Targets: animeTargets, Owned: owned, InFlight: inFlight,
		Packs: animePacksFromEvaluations(evaluations),
	})
}

// SearchAnimePackFirst runs the pack search, then episode fallback only
// for missing eligible scope. Request IDs are the common campaigns' replay
// keys: a retry with the same IDs resumes the same finite work and spends
// no new authority; changed scope stops at the common scope gates.
func (s *Server) SearchAnimePackFirst(ctx context.Context, actor auth.Actor, titleID, slotID int64,
	season int, packRequestID, singlesRequestID string, owned, inFlight []int64) (AnimePackFirstResult, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Indexer == nil || b.Library == nil {
		return AnimePackFirstResult{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if titleID <= 0 || season < 0 || season > 9999 || len(packRequestID) != 32 || len(singlesRequestID) != 32 {
		return AnimePackFirstResult{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	if slotID <= 0 {
		var err error
		slotID, err = s.seriesPrimarySlot(ctx, b, titleID)
		if err != nil {
			return AnimePackFirstResult{}, err
		}
	}
	facts, err := b.Library.AnimeFactsOf(ctx, library.TitleID(titleID), library.SlotID(slotID))
	if err != nil {
		return AnimePackFirstResult{}, err
	}
	if !facts.HasProperty {
		return AnimePackFirstResult{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	packReq := api.SeriesSearchRequest{
		SlotID: slotID, Mode: "automatic",
		Scope:     indexer.SeriesScope{Kind: indexer.SeriesScopeSeason, Season: season},
		RequestID: packRequestID,
	}
	pack, err := s.SearchSeriesReleases(ctx, actor, titleID, packReq)
	if err != nil {
		return AnimePackFirstResult{}, err
	}
	stored, err := s.probeSeriesSearch(ctx, b, actor, packRequestID, seriesSearchPayload(titleID, slotID, packReq))
	if err != nil {
		return AnimePackFirstResult{}, err
	}
	if stored == nil {
		return AnimePackFirstResult{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var titleName string
	ordByEpisode := map[int64]int64{}
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		name, err := indexer.SeriesTitleName(ctx, tx, titleID)
		if err != nil {
			return err
		}
		titleName = name
		rows, err := tx.QueryContext(ctx, `SELECT episode_id, ord FROM slot_episode WHERE slot_id = ?`, slotID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, ord int64
			if err := rows.Scan(&id, &ord); err != nil {
				return err
			}
			ordByEpisode[id] = ord
		}
		return rows.Err()
	}); err != nil {
		if errors.Is(err, indexer.ErrSeriesScopeNotFound) {
			return AnimePackFirstResult{}, api.NewProblem(http.StatusNotFound, "series_not_found")
		}
		return AnimePackFirstResult{}, err
	}
	ordInts := make(map[int64]int, len(ordByEpisode))
	for id, ord := range ordByEpisode {
		ordInts[id] = int(ord)
	}
	plan, err := planAnimePackFirst(facts, titleName, season, stored.Targets, ordInts, owned, inFlight, stored.Evaluations)
	if err != nil {
		return AnimePackFirstResult{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	result := AnimePackFirstResult{Plan: plan, Pack: pack}
	if len(plan.SingleQueries) == 0 {
		return result, nil
	}
	episodeIDs := make([]int64, 0, len(plan.Remaining))
	for _, t := range plan.Remaining {
		episodeIDs = append(episodeIDs, t.EpisodeID)
	}
	singles, err := s.SearchSeriesReleases(ctx, actor, titleID, api.SeriesSearchRequest{
		SlotID: slotID, Mode: "automatic",
		Scope:     indexer.SeriesScope{Kind: indexer.SeriesScopeEpisode, EpisodeIDs: episodeIDs},
		RequestID: singlesRequestID,
	})
	if err != nil {
		return AnimePackFirstResult{}, err
	}
	result.Singles = &singles
	result.HasSingles = true
	return result, nil
}
