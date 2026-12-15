package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func everydaySearchServer(t *testing.T) *httptest.Server {
	t.Helper()
	return libraryServer(t, func(db *store.DB, l *library.Library) {
		id, err := l.AddLibrary(t.Context(), library.LibrarySpec{
			Name:     "Movies",
			Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "HD-1080p"},
			Template: []library.TemplateSlot{{Key: "movie", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.AddMembership(t.Context(), library.MembershipRequest{
			LibraryID: id, MetadataID: "tmdb:401", Kind: "movie", Name: "Up Front",
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestEverydaySearchRefusals(t *testing.T) {
	s := &Server{}
	if _, err := s.EverydaySearch(t.Context(), auth.Actor{}, library.EverydaySearchQuery{Q: "up"}); err == nil {
		t.Fatal("unattached search accepted, want recovering refusal")
	} else {
		var problem *api.Problem
		if !errors.As(err, &problem) || problem.Code != "recovering" {
			t.Fatalf("unattached search err = %v, want 503 recovering", err)
		}
	}
}

// TestEverydayA008 drives the four-kind search over the real HTTP
// surface: every delivered kind reports a state, titles come from the
// library producer, and a short normalized query still matches.
func TestEverydayA008(t *testing.T) {
	ts := everydaySearchServer(t)
	defer ts.Close()
	t.Run("four_kind_search", func(t *testing.T) {
		resp, err := ts.Client().Get(ts.URL + "/api/v1/search?q=up&language=en")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("search status = %d body=%s", resp.StatusCode, body)
		}
		var page struct {
			Items []struct {
				Kind  string `json:"kind"`
				Label string `json:"label"`
			} `json:"items"`
			Kinds []struct {
				Kind  string `json:"kind"`
				State string `json:"state"`
			} `json:"kinds"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		states := map[string]string{}
		for _, k := range page.Kinds {
			states[k.Kind] = k.State
		}
		for _, kind := range []string{"title", "person", "setting", "action"} {
			state, ok := states[kind]
			if !ok || state == "" {
				t.Fatalf("kind %s missing state %q in %v: %s", kind, state, states, body)
			}
		}
		found := false
		for _, it := range page.Items {
			if it.Kind == "title" && it.Label == "Up Front" {
				found = true
			}
		}
		if !found {
			t.Fatalf("seeded title missing from results: %s", body)
		}
	})
}
