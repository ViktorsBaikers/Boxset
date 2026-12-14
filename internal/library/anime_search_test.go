package library

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
)

type animeSearchOracle struct {
	Name              string   `json:"name"`
	PackTexts         []string `json:"packTexts"`
	SingleTexts       []string `json:"singleTexts"`
	RemainingIDs      []int64  `json:"remainingIds"`
	CoveredByPack     []int64  `json:"coveredByPack"`
	SatisfyingPackKey string   `json:"satisfyingPackKey"`
	StoppingReason    string   `json:"stoppingReason"`
}

func loadAnimeSearchOracle(t *testing.T) map[string]animeSearchOracle {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/anime/search.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]animeSearchOracle{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row animeSearchOracle
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("oracle row: %v", err)
		}
		out[row.Name] = row
	}
	return out
}

func animeSearchTargets() []AnimeSearchTarget {
	return []AnimeSearchTarget{
		{EpisodeID: 11, Season: 1, Number: 1, Absolute: 1},
		{EpisodeID: 12, Season: 1, Number: 2, Absolute: 2},
		{EpisodeID: 13, Season: 1, Number: 3, Absolute: 3},
	}
}

func queryTexts(queries []AnimeSearchQuery) []string {
	out := []string{}
	for _, q := range queries {
		out = append(out, q.Text)
	}
	return out
}

func remainingIDs(targets []AnimeSearchTarget) []int64 {
	out := []int64{}
	for _, t := range targets {
		out = append(out, t.EpisodeID)
	}
	return out
}

func assertOracle(t *testing.T, plan AnimeSearchPlan, want animeSearchOracle) {
	t.Helper()
	if !slices.Equal(queryTexts(plan.PackQueries), want.PackTexts) {
		t.Fatalf("pack texts = %v, want %v", queryTexts(plan.PackQueries), want.PackTexts)
	}
	if !slices.Equal(queryTexts(plan.SingleQueries), want.SingleTexts) {
		t.Fatalf("single texts = %v, want %v", queryTexts(plan.SingleQueries), want.SingleTexts)
	}
	if !slices.Equal(remainingIDs(plan.Remaining), want.RemainingIDs) {
		t.Fatalf("remaining = %v, want %v", remainingIDs(plan.Remaining), want.RemainingIDs)
	}
	if !slices.Equal(plan.CoveredByPack, want.CoveredByPack) {
		t.Fatalf("covered = %v, want %v", plan.CoveredByPack, want.CoveredByPack)
	}
	if plan.SatisfyingPackKey != want.SatisfyingPackKey || plan.StoppingReason != want.StoppingReason {
		t.Fatalf("satisfying/reason = %q/%q, want %q/%q", plan.SatisfyingPackKey, plan.StoppingReason, want.SatisfyingPackKey, want.StoppingReason)
	}
}

func TestAnimePackFirst(t *testing.T) {
	oracle := loadAnimeSearchOracle(t)

	// Satisfying pack over the missing subset (12,13; 11 owned): pack
	// queries only, zero singles, equivalent alias spellings coalesce.
	plan, err := PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", Aliases: []string{"  hashidate "},
		PreferredOrder: "seasonal", Season: 1, Targets: animeSearchTargets(),
		Owned: []int64{11},
		Packs: []AnimePackCoverage{{Key: "pack-1", Accepted: true, Reason: "season_pack_in_scope", Covers: []int64{12, 13}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertOracle(t, plan, oracle["satisfying_pack"])
	if len(plan.SingleQueries) != 0 {
		t.Fatalf("satisfying pack made %d singles calls, want zero", len(plan.SingleQueries))
	}

	// Rejected pack: singles only for the missing eligible episode (12);
	// owned 11 and in-flight 13 are never re-queried or re-grabbed.
	plan, err = PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", Aliases: []string{"Tatehashi"},
		PreferredOrder: "seasonal", Season: 1, Targets: animeSearchTargets(),
		Owned: []int64{11}, InFlight: []int64{13},
		Packs: []AnimePackCoverage{{Key: "pack-1", Accepted: false, Reason: "rejected", Covers: []int64{12}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertOracle(t, plan, oracle["fallback_rejected_pack"])

	// Absolute numbering: queries use absolute tokens, not SxxEyy.
	plan, err = PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "absolute", Season: 1,
		Targets: []AnimeSearchTarget{
			{EpisodeID: 21, Season: 1, Number: 1, Absolute: 5},
			{EpisodeID: 22, Season: 1, Number: 2, Absolute: 6},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertOracle(t, plan, oracle["fallback_absolute"])

	// Partial accepted pack covers its episodes; singles take the rest only.
	plan, err = PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "seasonal", Season: 1,
		Targets: animeSearchTargets(),
		Packs:   []AnimePackCoverage{{Key: "pack-part", Accepted: true, Covers: []int64{11}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.CoveredByPack, []int64{11}) || !slices.Equal(remainingIDs(plan.Remaining), []int64{12, 13}) {
		t.Fatalf("partial pack plan = covered %v remaining %v", plan.CoveredByPack, remainingIDs(plan.Remaining))
	}

	// Stale scope and malformed numbering refuse before any send.
	if _, err := PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "seasonal", Season: 1,
		Targets: animeSearchTargets(), Owned: []int64{99},
	}); err == nil {
		t.Fatal("owned episode outside frozen targets accepted")
	}
	if _, err := PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "absolute", Season: 1,
		Targets: []AnimeSearchTarget{{EpisodeID: 21, Season: 1, Number: 1}},
	}); err == nil {
		t.Fatal("absolute plan without absolute numbers accepted")
	}
	if _, err := PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "seasonal", Season: 1,
		Targets: append(animeSearchTargets(), animeSearchTargets()[0]),
	}); err == nil {
		t.Fatal("duplicate target accepted")
	}
}

func TestAnimeFallbackResume(t *testing.T) {
	plan, err := PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "seasonal", Season: 1,
		Targets: animeSearchTargets(), Owned: []int64{11}, InFlight: []int64{13},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Unchanged policy: completed single 12 is dropped, never re-emitted,
	// and a second resume cannot refill it.
	resumed := ResumeAnimeSearchPlan(plan, plan.Fingerprint, []int64{12}, nil)
	if len(resumed.SingleQueries) != 0 || len(resumed.Remaining) != 0 || resumed.StoppingReason != "nothing_missing" {
		t.Fatalf("resumed = %+v singles %v", resumed, queryTexts(resumed.SingleQueries))
	}
	again := ResumeAnimeSearchPlan(resumed, plan.Fingerprint, []int64{12}, nil)
	if len(again.SingleQueries) != 0 {
		t.Fatalf("second resume refilled singles: %v", queryTexts(again.SingleQueries))
	}
	// Changed policy (new fingerprint): obsolete queued scope stops whole.
	changed := AnimeSearchFingerprint("absolute", 1, animeSearchTargets())
	stopped := ResumeAnimeSearchPlan(plan, changed, nil, nil)
	if stopped.StoppingReason != "policy_changed" || len(stopped.SingleQueries) != 0 || len(stopped.Remaining) != 0 {
		t.Fatalf("policy-changed resume = %+v", stopped)
	}
	// Satisfying-pack resume drops the completed pack query.
	packPlan, err := PlanAnimeSearch(AnimeSearchInput{
		TitleName: "Hashidate", PreferredOrder: "seasonal", Season: 1,
		Targets: animeSearchTargets(),
		Packs:   []AnimePackCoverage{{Key: "pack-1", Accepted: true, Covers: []int64{11, 12, 13}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	done := ResumeAnimeSearchPlan(packPlan, packPlan.Fingerprint, nil, []string{"pack-1"})
	if len(done.PackQueries) != 0 || len(done.SingleQueries) != 0 {
		t.Fatalf("pack resume = packs %v singles %v", queryTexts(done.PackQueries), queryTexts(done.SingleQueries))
	}
}
