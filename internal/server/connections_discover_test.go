package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/discover"
)

type discoverCatalogueStub struct{ items []discover.Item }

func (s discoverCatalogueStub) Items(context.Context) ([]discover.Item, error) { return s.items, nil }

// TestDiscoverModesJourney drives the mounted Discover route over the
// real guard: a signed-in member browses a mode, an identity-shaped
// technical filter refuses before any row is served, and without a
// catalogue producer the route refuses instead of an empty page.
func TestDiscoverModesJourney(t *testing.T) {
	in, cookie := signedIn(t, "")
	backend := *in.s.backend.Load()
	backend.DiscoverCatalogue = discoverCatalogueStub{items: []discover.Item{
		{Key: "trend-top", SlotID: 1, Title: "Trending Top", Kind: "movie", TrendScore: 90, Popularity: 10},
		{Key: "quiet", SlotID: 0, Title: "Quiet", Kind: "movie", TrendScore: 1, Popularity: 1},
	}}
	in.s.backend.Store(&backend)
	header := cookie.Name + "=" + cookie.Value

	w := request(in.h, "GET", "/api/v1/discover?mode=trending", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("discover = %d %s", w.Code, w.Body.String())
	}
	var page api.DiscoverPage
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Items) != 2 || page.Items[0].Key != "trend-top" {
		t.Fatalf("page = %+v", page)
	}
	for _, it := range page.Items {
		if it.Requested || it.Owned {
			t.Fatalf("fresh member sees a badge that is not theirs: %+v", it)
		}
	}

	w = request(in.h, "GET", "/api/v1/discover?mode=trending&filter=actor_id%3D2", "", "Cookie", header)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "forbidden_filter") {
		t.Fatalf("forbidden filter = %d %s", w.Code, w.Body.String())
	}

	backend.DiscoverCatalogue = nil
	in.s.backend.Store(&backend)
	w = request(in.h, "GET", "/api/v1/discover?mode=trending", "", "Cookie", header)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("unattached catalogue = %d %s, want 503", w.Code, w.Body.String())
	}
}
