package library

import (
	"errors"
	"testing"
)

func TestAnimeDisplay(t *testing.T) {
	lib, ctx := animeTestLibrary(t)
	anime := addAnimeLibrary(t, lib, ctx, "Anime")
	plain := addAnimeLibrary(t, lib, ctx, "Plain")

	if _, err := lib.SetAnimeDefaults(ctx, anime, AnimeDefaults{
		Enabled: true, PreferredOrder: "seasonal",
		MetadataSources: []string{"fribb_anime_lists"},
	}, 0); err != nil {
		t.Fatal(err)
	}
	first, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: anime, MetadataID: "tmdb:10", Kind: "series", Name: "First"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: anime, MetadataID: "tmdb:11", Kind: "series", Name: "Other"})
	if err != nil {
		t.Fatal(err)
	}
	lone, err := lib.AddMembership(ctx, MembershipRequest{LibraryID: plain, MetadataID: "tmdb:12", Kind: "series", Name: "Lone"})
	if err != nil {
		t.Fatal(err)
	}

	got, err := lib.SetAnimeDisplay(ctx, first.TitleID, "absolute", 1)
	if err != nil || got.PreferredOrder != "absolute" || got.Revision != 2 || got.TitleID != first.TitleID {
		t.Fatalf("SetAnimeDisplay = %+v err=%v, want absolute rev2", got, err)
	}
	prop, ok, err := lib.AnimePropertyOf(ctx, first.TitleID)
	if err != nil || !ok || prop.PreferredOrder != "absolute" || prop.Revision != 2 {
		t.Fatalf("persisted property = %+v ok=%v err=%v, want absolute rev2", prop, ok, err)
	}
	prop, ok, err = lib.AnimePropertyOf(ctx, other.TitleID)
	if err != nil || !ok || prop.PreferredOrder != "seasonal" || prop.Revision != 1 {
		t.Fatalf("other property = %+v ok=%v err=%v, want unchanged seasonal rev1", prop, ok, err)
	}
	if _, err := lib.SetAnimeDisplay(ctx, first.TitleID, "seasonal", 1); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("stale display err = %v, want ErrIdentityConflict", err)
	}
	prop, _, _ = lib.AnimePropertyOf(ctx, first.TitleID)
	if prop.PreferredOrder != "absolute" || prop.Revision != 2 {
		t.Fatalf("property after stale write = %+v, want absolute rev2", prop)
	}
	if _, err := lib.SetAnimeDisplay(ctx, first.TitleID, "cour", 2); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid order err = %v, want ErrInvalidInput", err)
	}
	if _, err := lib.SetAnimeDisplay(ctx, lone.TitleID, "absolute", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unseeded title err = %v, want ErrNotFound", err)
	}
	if _, err := lib.SetAnimeDisplay(ctx, TitleID(999999), "absolute", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing title err = %v, want ErrNotFound", err)
	}
}
