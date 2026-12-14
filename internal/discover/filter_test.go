package discover

import (
	"context"
	"errors"
	"testing"
)

func TestDiscoverRequestFilterCurrentActor(t *testing.T) {
	ctx := context.Background()
	spy := &spyCatalogue{items: loadFixture(t)}
	facts := mapFacts{
		"member-a": {RequestedSlotIDs: []int64{1}, OwnedSlotIDs: []int64{2}},
	}
	svc := New(spy, facts, fixedNow)

	// Forbidden technical filters refuse before the catalogue read.
	for _, tok := range []string{
		"actor_id=member-b", "user_id=2", "requested_by=member-b",
		"owned_by=member-b", "created_by=member-a", "slot_id=1",
		"select=*", "where=slot_id=1", "token=abc",
	} {
		spy.calls = 0
		_, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Filters: []string{tok}})
		if !errors.Is(err, ErrForbiddenFilter) {
			t.Fatalf("filter %q: err = %v, want forbidden", tok, err)
		}
		if spy.calls != 0 {
			t.Fatalf("filter %q reached catalogue %d times", tok, spy.calls)
		}
	}

	// An invalid mode also refuses before the read.
	spy.calls = 0
	if _, err := svc.Browse(ctx, "member-a", Query{Mode: "nonsense"}); !errors.Is(err, ErrInvalidMode) {
		t.Fatalf("invalid mode err = %v", err)
	}
	if spy.calls != 0 {
		t.Fatalf("invalid mode reached catalogue %d times", spy.calls)
	}

	// Hide-requested uses only the current actor's facts.
	page, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 500, HideRequested: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range page.Items {
		if r.Key == "trend-top" {
			t.Fatal("member-a requested slot 1 must be hidden for member-a")
		}
		if r.Requested {
			t.Fatalf("visible row %s carries a requested badge under hide-requested", r.Key)
		}
	}

	// Badges come from the same actor facts, visible when not hidden.
	badged, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]Result{}
	for _, r := range badged.Items {
		seen[r.Key] = r
	}
	if !seen["trend-top"].Requested {
		t.Fatal("member-a must see its own requested badge")
	}
	if !seen["trend-second"].Owned || seen["trend-second"].Requested {
		t.Fatalf("member-a owned badge wrong: %+v", seen["trend-second"])
	}
	if seen["past-popular"].Owned || seen["past-popular"].Requested {
		t.Fatalf("unrelated row must carry no badges the actor did not earn: %+v", seen["past-popular"])
	}
}
