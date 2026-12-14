package api

import (
	"context"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type everydaySearchDouble struct {
	fakeService
	got library.EverydaySearchQuery
}

func (d *everydaySearchDouble) EverydaySearch(_ context.Context, _ auth.Actor, q library.EverydaySearchQuery) (library.EverydaySearchPage, error) {
	d.got = q
	return library.EverydaySearchPage{
		Query: "up",
		Items: []library.EverydaySearchResult{
			{Kind: "title", ID: "title:9", Label: "Up", Href: "/movies/9", TitleID: new(int64(9))},
			{Kind: "person", ID: "person:9", Label: "Uma Person", PersonID: new(int64(9))},
		},
		Kinds: []library.EverydaySearchKindState{
			{Kind: "title", State: "ready", Total: new(int64(1))},
			{Kind: "person", State: "ready", Total: new(int64(1))},
			{Kind: "setting", State: "ready", Total: new(int64(0))},
			{Kind: "action", State: "ready", Total: new(int64(0))},
		},
	}, nil
}

func TestGetEverydaySearchThroughService(t *testing.T) {
	d := &everydaySearchDouble{}
	h := &handlers{svc: d}
	out, err := h.getEverydaySearch(everydayAttentionContext(), &EverydaySearchInput{Q: "up", Language: "en", Limit: 1})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if out.CacheControl != "no-store" || len(out.Body.Items) != 2 {
		t.Fatalf("search = %+v cache=%s", out.Body, out.CacheControl)
	}
	if d.got.Q != "up" || d.got.Limit != 1 || d.got.Language != "en" {
		t.Fatalf("service query = %+v", d.got)
	}
	// Equal numeric ids stay kind-scoped in the wire DTO.
	if out.Body.Items[0].ID == out.Body.Items[1].ID {
		t.Fatalf("title/person ids collided: %+v", out.Body.Items)
	}
}

func TestGetEverydaySearchWithoutServiceRefuses(t *testing.T) {
	h := &handlers{svc: fakeService{}}
	_, err := h.getEverydaySearch(everydayAttentionContext(), &EverydaySearchInput{Q: "up"})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached search err = %v, want 503 recovering", err)
	}
}
