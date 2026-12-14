package discover

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"
)

type fixtureCatalogue struct{ items []Item }

func (f fixtureCatalogue) Items(context.Context) ([]Item, error) { return f.items, nil }

type spyCatalogue struct {
	items []Item
	calls int
}

func (s *spyCatalogue) Items(context.Context) ([]Item, error) {
	s.calls++
	return s.items, nil
}

type mapFacts map[string]Facts

func (m mapFacts) FactsFor(_ context.Context, actorKey string) (Facts, error) {
	return m[actorKey], nil
}

func fixedNow() time.Time { return time.Date(2027, 1, 15, 12, 0, 0, 0, time.UTC) }

func loadFixture(t *testing.T) []Item {
	t.Helper()
	raw, err := os.ReadFile("testdata/discover.json")
	if err != nil {
		t.Fatal(err)
	}
	var items []Item
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatal(err)
	}
	return items
}

func keysOf(page Page) []string {
	out := make([]string, 0, len(page.Items))
	for _, r := range page.Items {
		out = append(out, r.Key)
	}
	return out
}

func TestDiscoverModes(t *testing.T) {
	svc := New(fixtureCatalogue{loadFixture(t)}, mapFacts{}, fixedNow)
	ctx := context.Background()

	trending, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(trending); !slices.Equal(got, []string{"past-popular", "trend-top", "trend-second", "seed"}) {
		t.Fatalf("trending order = %v", got)
	}

	upcoming, err := svc.Browse(ctx, "member-a", Query{Mode: ModeUpcoming})
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(upcoming); !slices.Equal(got, []string{"upcoming-one"}) {
		t.Fatalf("upcoming = %v", got)
	}

	popular, err := svc.Browse(ctx, "member-a", Query{Mode: ModePopular, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if popular.Total != 9 || len(popular.Items) != 1 || popular.Items[0].Key != "past-popular" {
		t.Fatalf("popular page = %+v", popular)
	}
	if popular.NextCursor == "" {
		t.Fatal("popular page 1 must mint a cursor")
	}

	network, err := svc.Browse(ctx, "member-a", Query{Mode: ModeNetworkStudio, Scope: "hbo", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(network); !slices.Equal(got, []string{"hbo-drama", "rec-mate", "trend-top", "seed"}) {
		t.Fatalf("network-studio = %v", got)
	}

	anime, err := svc.Browse(ctx, "member-a", Query{Mode: ModeSeasonalAnime, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if got := keysOf(anime); !slices.Equal(got, []string{"anime-now"}) {
		t.Fatalf("seasonal-anime = %v (winter-2027 at fixed now)", got)
	}

	rec, err := svc.Browse(ctx, "member-a", Query{Mode: ModeRecommendation, SeedKey: "seed", Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Items) == 0 || rec.Items[0].Key != "rec-mate" {
		t.Fatalf("recommendation first = %v", keysOf(rec))
	}
	if slices.Contains(keysOf(rec), "seed") {
		t.Fatal("recommendation must exclude its seed")
	}

	if _, err := svc.Browse(ctx, "member-a", Query{Mode: ModeRecommendation, SeedKey: "absent"}); err == nil {
		t.Fatal("absent seed must refuse")
	}
	if _, err := svc.Browse(ctx, "member-a", Query{Mode: ModeNetworkStudio}); err == nil {
		t.Fatal("network-studio without scope must refuse")
	}
}
