package server

import (
	"slices"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func animeSearchTestFacts() library.AnimeFacts {
	return library.AnimeFacts{
		Property:    library.AnimeProperty{PreferredOrder: "seasonal"},
		HasProperty: true,
		Aliases:     []library.AnimeAlias{{Text: "Tatehashi"}},
	}
}

func animeSearchTestTargets() []indexer.SeriesTarget {
	return []indexer.SeriesTarget{
		{EpisodeID: 11, Season: 1, Number: 1},
		{EpisodeID: 12, Season: 1, Number: 2},
		{EpisodeID: 13, Season: 1, Number: 3},
	}
}

func planRemainingIDs(plan library.AnimeSearchPlan) []int64 {
	out := []int64{}
	for _, t := range plan.Remaining {
		out = append(out, t.EpisodeID)
	}
	return out
}

// TestAnimePackFirstServerDecision proves the server composition over real
// common evaluations: a satisfying accepted pack yields zero singles, a
// rejected pack falls back only to missing eligible episodes, and owned /
// in-flight scope is never re-queried.
func TestAnimePackFirstServerDecision(t *testing.T) {
	ords := map[int64]int{11: 1, 12: 2, 13: 3}

	satisfying := []indexer.SeriesReleaseEvaluation{
		{Key: "pack-1", Outcome: "accepted", Reason: "season_pack_in_scope", EpisodeIDs: []int64{12, 13}},
	}
	plan, err := planAnimePackFirst(animeSearchTestFacts(), "Hashidate", 1,
		animeSearchTestTargets(), ords, []int64{11}, nil, satisfying)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SatisfyingPackKey != "pack-1" || len(plan.SingleQueries) != 0 || len(plan.Remaining) != 0 {
		t.Fatalf("satisfying pack plan = %+v singles %v", plan, plan.SingleQueries)
	}

	rejected := []indexer.SeriesReleaseEvaluation{
		{Key: "pack-1", Outcome: "rejected", Reason: "episode_out_of_scope", EpisodeIDs: []int64{12}},
	}
	plan, err = planAnimePackFirst(animeSearchTestFacts(), "Hashidate", 1,
		animeSearchTestTargets(), ords, []int64{11}, []int64{13}, rejected)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(planRemainingIDs(plan), []int64{12}) {
		t.Fatalf("rejected pack remaining = %v, want [12]", planRemainingIDs(plan))
	}
	for _, q := range plan.SingleQueries {
		if q.EpisodeID == 11 || q.EpisodeID == 13 {
			t.Fatalf("fallback re-queried owned/in-flight episode %d", q.EpisodeID)
		}
	}

	partial := []indexer.SeriesReleaseEvaluation{
		{Key: "single-1", Outcome: "accepted", Reason: "in_scope", EpisodeIDs: []int64{11}},
	}
	plan, err = planAnimePackFirst(animeSearchTestFacts(), "Hashidate", 1,
		animeSearchTestTargets(), ords, nil, nil, partial)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.CoveredByPack, []int64{11}) || !slices.Equal(planRemainingIDs(plan), []int64{12, 13}) {
		t.Fatalf("partial coverage = covered %v remaining %v", plan.CoveredByPack, planRemainingIDs(plan))
	}
}
