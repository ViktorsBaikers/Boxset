package discover

import (
	"context"
	"errors"
	"testing"
)

// Member A requested slot 1 (trend-top) and owns slot 2
// (trend-second). Member B has no facts. B must never see A's badges,
// counts or cursors change because of A's private facts.
func TestDiscoverSiblingIsolation(t *testing.T) {
	ctx := context.Background()
	svc := New(fixtureCatalogue{loadFixture(t)}, mapFacts{
		"member-a": {RequestedSlotIDs: []int64{1}, OwnedSlotIDs: []int64{2}},
		"member-b": {},
	}, fixedNow)

	baseB, err := svc.Browse(ctx, "member-b", Query{Mode: ModeTrending, Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range baseB.Items {
		if r.Requested || r.Owned {
			t.Fatalf("member-b sees a foreign badge on %s", r.Key)
		}
	}

	hideB, err := svc.Browse(ctx, "member-b", Query{Mode: ModeTrending, Limit: 500, HideRequested: true, HideOwned: true})
	if err != nil {
		t.Fatal(err)
	}
	if hideB.Total != baseB.Total {
		t.Fatalf("member-b hide filters changed total %d -> %d from another member's facts", baseB.Total, hideB.Total)
	}
	if len(hideB.Items) != len(baseB.Items) {
		t.Fatalf("member-b hide filters hid rows: %v vs %v", keysOf(hideB), keysOf(baseB))
	}

	hideA, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 500, HideRequested: true, HideOwned: true})
	if err != nil {
		t.Fatal(err)
	}
	if hideA.Total != baseB.Total-2 {
		t.Fatalf("member-a hide total = %d, want %d", hideA.Total, baseB.Total-2)
	}

	// A's cursor refuses for B: cursors bind actor, mode and filters.
	firstA, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if firstA.NextCursor == "" {
		t.Fatal("member-a first page must mint a cursor")
	}
	if _, err := svc.Browse(ctx, "member-b", Query{Mode: ModeTrending, Limit: 2, Cursor: firstA.NextCursor}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("foreign cursor err = %v, want invalid cursor", err)
	}
	secondA, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 2, Cursor: firstA.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if secondA.Total != firstA.Total || len(secondA.Items) != 2 {
		t.Fatalf("member-a second page = total %d items %v", secondA.Total, keysOf(secondA))
	}
	if keysOf(firstA)[0] == keysOf(secondA)[0] {
		t.Fatalf("cursor page repeated row: %v / %v", keysOf(firstA), keysOf(secondA))
	}
	// Same cursor under a different filter combination also refuses.
	if _, err := svc.Browse(ctx, "member-a", Query{Mode: ModeTrending, Limit: 2, HideRequested: true, Cursor: firstA.NextCursor}); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("rebound cursor err = %v, want invalid cursor", err)
	}
}
