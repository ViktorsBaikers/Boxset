package requests

import (
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func seriesSelection() library.RequestSelection {
	return library.RequestSelection{MetadataID: "tmdb:1399", Kind: "series", Name: "Example Series", SlotKey: "default"}
}

func exactScope() Scope {
	return Scope{Season: new(2), Episode: new(5), Edition: "directors-cut", AudioLanguage: "en", SubtitleLanguage: "de"}
}

func TestHouseholdExactScope(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := CreateInput{RequestID: "alice-exact-1", Selection: seriesSelection(), Scope: exactScope()}
	created, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	got := created.Scope
	if got.Season == nil || *got.Season != 2 || got.Episode == nil || *got.Episode != 5 ||
		got.Edition != "directors-cut" || got.AudioLanguage != "en" || got.SubtitleLanguage != "de" {
		t.Fatalf("created scope = %+v, want exact season/episode/edition/languages", got)
	}
	replay, err := f.svc.Create(ctx, f.alice, in)
	if err != nil || replay.ID != created.ID || replay.NeedID != created.NeedID {
		t.Fatalf("replay = %+v, %v; want %+v", replay, err, created)
	}
	changed := in
	changed.Scope = exactScope()
	changed.Scope.Edition = "theatrical"
	if _, err := f.svc.Create(ctx, f.alice, changed); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("changed payload = %v, want ErrRequestConflict", err)
	}
	if _, err := f.svc.Get(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob pre-join get = %v, want ErrRequestNotFound", err)
	}
	other := exactScope()
	other.Episode = new(6)
	if _, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-exact-bad", Selection: seriesSelection(), Scope: other}); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("bob mismatched join = %v, want ErrScopeConflict", err)
	}
	joined, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-exact-1", Selection: seriesSelection(), Scope: exactScope()})
	if err != nil {
		t.Fatal(err)
	}
	if joined.ID != created.ID || joined.NeedID == created.NeedID || joined.Scope.Episode == nil || *joined.Scope.Episode != 5 {
		t.Fatalf("join = %+v (created %+v)", joined, created)
	}
	if reopened, err := f.svc.Get(ctx, f.alice, created.ID); err != nil || reopened.ScopeText != created.ScopeText || reopened.Scope.Edition != "directors-cut" {
		t.Fatalf("alice reopen = %+v, %v", reopened, err)
	}
	if _, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-movie-season", Selection: selection(),
		Scope: Scope{Season: new(1)},
	}); !errors.Is(err, ErrScopeInvalid) {
		t.Fatalf("movie season = %v, want ErrScopeInvalid", err)
	}
	if _, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-episode-only", Selection: seriesSelection(),
		Scope: Scope{Episode: new(3)},
	}); !errors.Is(err, ErrScopeInvalid) {
		t.Fatalf("episode without season = %v, want ErrScopeInvalid", err)
	}
	if _, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-bad-lang", Selection: seriesSelection(),
		Scope: Scope{AudioLanguage: "not a lang!"},
	}); !errors.Is(err, ErrScopeInvalid) {
		t.Fatalf("bad language = %v, want ErrScopeInvalid", err)
	}
	if _, err := f.svc.Create(ctx, f.viewer, CreateInput{RequestID: "viewer-1", Selection: selection(), ScopeText: "movie"}); err == nil {
		t.Fatal("viewer create succeeded, want refusal")
	} else if errors.Is(err, ErrScopeInvalid) {
		t.Fatalf("viewer create = %v, want rights refusal, not scope refusal", err)
	}
	if _, err := f.svc.Get(ctx, f.viewer, created.ID); err == nil {
		t.Fatal("viewer get succeeded, want refusal")
	}
}
