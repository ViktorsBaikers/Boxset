package requests

import (
	"testing"
)

func TestCanSeeRequestIdentity(t *testing.T) {
	cases := []struct {
		linked, admin, want bool
	}{
		{false, false, false},
		{true, false, true},
		{false, true, true},
		{true, true, true},
	}
	for _, c := range cases {
		if got := CanSeeRequestIdentity(c.linked, c.admin); got != c.want {
			t.Fatalf("CanSeeRequestIdentity(%v, %v) = %v, want %v", c.linked, c.admin, got, c.want)
		}
	}
}

func TestOverlayForSlotsPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-proj-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	slots := []int64{created.SlotID}

	own, err := f.svc.OverlayForSlots(ctx, f.alice, slots)
	if err != nil {
		t.Fatal(err)
	}
	d, ok := own[created.SlotID]
	if !ok || d.ID != created.ID || d.Status != created.Status || d.Linked != LinkedCreated {
		t.Fatalf("alice overlay = %+v (present=%v), want own %d", own, ok, created.ID)
	}

	bobView, err := f.svc.OverlayForSlots(ctx, f.bob, slots)
	if err != nil {
		t.Fatal(err)
	}
	if len(bobView) != 0 {
		t.Fatalf("bob pre-join overlay = %+v, want empty", bobView)
	}
	viewerView, err := f.svc.OverlayForSlots(ctx, f.viewer, slots)
	if err != nil {
		t.Fatal(err)
	}
	if len(viewerView) != 0 {
		t.Fatalf("viewer overlay = %+v, want empty", viewerView)
	}

	// Admin sees the request without a personal link.
	adminView, err := f.svc.OverlayForSlots(ctx, f.admin, slots)
	if err != nil {
		t.Fatal(err)
	}
	ad, ok := adminView[created.SlotID]
	if !ok || ad.ID != created.ID || ad.Linked != "" || ad.NeedID != 0 {
		t.Fatalf("admin overlay = %+v (present=%v)", adminView, ok)
	}

	// After joining, bob sees his own linked overlay.
	if _, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-proj-1", Selection: selection(), ScopeText: "movie"}); err != nil {
		t.Fatal(err)
	}
	bobOwn, err := f.svc.OverlayForSlots(ctx, f.bob, slots)
	if err != nil {
		t.Fatal(err)
	}
	bd, ok := bobOwn[created.SlotID]
	if !ok || bd.Linked != LinkedJoined || bd.NeedID == 0 || bd.NeedID == d.NeedID {
		t.Fatalf("bob joined overlay = %+v (present=%v)", bobOwn, ok)
	}

	// Unknown slot and empty input stay empty, never error.
	none, err := f.svc.OverlayForSlots(ctx, f.alice, []int64{created.SlotID + 99999})
	if err != nil || len(none) != 0 {
		t.Fatalf("unknown slot overlay = %+v err=%v", none, err)
	}
	empty, err := f.svc.OverlayForSlots(ctx, f.alice, nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty overlay = %+v err=%v", empty, err)
	}
}
