package library

import (
	"errors"
	"testing"
)

func TestAnimeGenerationSeal(t *testing.T) {
	ref := animeRefFixture()
	other := ref
	other.Token = "2"
	a := animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 42, PartID: 501}})
	b := animeCorr(other, "verified", []AnimeTarget{{EpisodeID: 43}})

	seal, err := SealAnimeCorrespondence([]Correspondence{a, b})
	if err != nil || seal.Rows != 2 || len(seal.SHA256) != 64 {
		t.Fatalf("seal = %+v, %v", seal, err)
	}
	again, err := SealAnimeCorrespondence([]Correspondence{b, a})
	if err != nil || again != seal {
		t.Fatalf("permuted seal = %+v, %v; want %+v", again, err, seal)
	}
	// A different cour is a different complete set, never the same seal.
	cour := ref
	cour.Scope.Cour = animeScopeValue("known", "part1")
	c := animeCorr(cour, "verified", []AnimeTarget{{EpisodeID: 42, PartID: 501}})
	if s2, err := SealAnimeCorrespondence([]Correspondence{c, b}); err != nil || s2.SHA256 == seal.SHA256 {
		t.Fatalf("cross-cour seal = %+v, %v; want different digest", s2, err)
	}
	// Late malformed row refuses the whole seal.
	bad := animeCorr(other, "verified", nil)
	if _, err := SealAnimeCorrespondence([]Correspondence{a, bad}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("late invalid seal err = %v, want ErrInvalidInput", err)
	}
	if _, err := SealAnimeCorrespondence(nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty seal err = %v, want ErrInvalidInput", err)
	}
}

func TestAnimeEffectFence(t *testing.T) {
	exp := []AnimeKeyedRevision{{TitleID: 7, AuthorityRevision: 3, CorrespondenceRevision: 5}}
	cases := []struct {
		name    string
		current []AnimeKeyedRevision
		want    bool
	}{
		{"current", exp, true},
		{"extra current title", append(append([]AnimeKeyedRevision{}, exp...), AnimeKeyedRevision{TitleID: 9, AuthorityRevision: 1}), true},
		{"stale correction", []AnimeKeyedRevision{{TitleID: 7, AuthorityRevision: 3, CorrespondenceRevision: 6}}, false},
		{"missing title", nil, false},
	}
	for _, tc := range cases {
		got, err := CheckAnimeFence(exp, tc.current)
		if err != nil || got != tc.want {
			t.Fatalf("%s: fence = %v, %v; want %v", tc.name, got, err, tc.want)
		}
	}
	dup := []AnimeKeyedRevision{{TitleID: 7}, {TitleID: 7}}
	if _, err := CheckAnimeFence(dup, exp); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("duplicate fence err = %v, want ErrInvalidInput", err)
	}
}

func TestAnimeRenumberReview(t *testing.T) {
	ref := animeRefFixture()
	moved := ref
	moved.Token = "2"
	before := []Correspondence{
		animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 42, PartID: 501}}),
		animeCorr(moved, "verified", []AnimeTarget{{EpisodeID: 43}}),
	}
	after := []Correspondence{
		animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 42, PartID: 501}}),
		animeCorr(moved, "verified", []AnimeTarget{{EpisodeID: 44}}),
		animeCorr(moved, "verified", []AnimeTarget{{EpisodeID: 44}}),
	}
	got, err := DiffAnimeCorrespondences(before, after)
	if err != nil {
		t.Fatal(err)
	}
	byToken := map[string]string{}
	for _, ch := range got {
		byToken[ch.Reference.Token] = ch.Change
	}
	if byToken["1"] != "confirmed" || byToken["2"] != "ambiguous" {
		t.Fatalf("diff = %+v, want token1 confirmed, token2 ambiguous", got)
	}
	// Removed-only and changed-only classifications.
	changed, err := DiffAnimeCorrespondences(before, before[:1])
	if err != nil {
		t.Fatal(err)
	}
	if len(changed) != 2 || changed[0].Change != "confirmed" || changed[1].Change != "removed" {
		t.Fatalf("removed diff = %+v", changed)
	}
	renumbered := []Correspondence{
		animeCorr(ref, "verified", []AnimeTarget{{EpisodeID: 99, PartID: 501}}),
		animeCorr(moved, "verified", []AnimeTarget{{EpisodeID: 43}}),
	}
	ch2, err := DiffAnimeCorrespondences(before, renumbered)
	if err != nil || ch2[0].Change != "changed" || len(ch2[0].Before) != 1 || ch2[0].After[0].EpisodeID != 99 {
		t.Fatalf("changed diff = %+v, %v", ch2, err)
	}
}
func TestAnimeGenerationRefresh(t *testing.T) {
	ctx := t.Context()
	w := newSearchWorld(t)
	id := w.addTitle("Plain Title")

	g1 := w.stage("anime-alias")
	w.aliases(id, &g1, "Firstalias")
	w.want("Firstalias") // staging invisible
	if err := w.lib.ActivateGeneration(ctx, g1); err != nil {
		t.Fatal(err)
	}
	w.want("Firstalias", id)

	g2 := w.stage("anime-alias")
	w.aliases(id, &g2, "Secondalias")
	w.want("Firstalias", id) // last-known-good until activation
	if err := w.lib.ActivateGeneration(ctx, g2); err != nil {
		t.Fatal(err)
	}
	w.want("Secondalias", id)
	w.want("Firstalias")

	if _, err := w.lib.PurgeGeneration(ctx, g2, 10); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("purge active err = %v, want ErrInvalidInput", err)
	}
	left, err := w.lib.PurgeGeneration(ctx, g1, 10)
	if err != nil || left != 0 {
		t.Fatalf("purge retired = %d, %v; want 0, nil", left, err)
	}
	w.want("Secondalias", id)
}
