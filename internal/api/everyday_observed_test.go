package api

import (
	"context"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

func TestProjectObservedPageClassifiesProducerRows(t *testing.T) {
	workID := int64(42)
	page := ProjectObservedPage(queue.QueuePage{
		Items: []queue.QueueItem{
			{ID: 1, ClientID: "cinema", SelectedWorkID: &workID, ItemID: "a", State: "import_pending"},
			{ID: 2, ClientID: "cinema", SelectedWorkID: &workID, ItemID: "b", State: "imported"},
		},
		Review: []queue.QueueReview{
			{ClientID: "cinema", ItemID: "c", State: "completed", Code: "unknown_after_restore", Reason: "no_tracked_work", Review: true, Reconcile: true},
			{ClientID: "cinema", ItemID: "d", State: "failed", Code: "unknown_after_restore", Review: true},
		},
		Total: 2, ReviewTotal: 2,
	})
	if len(page.Items) != 2 || page.Items[0].ObservedState != library.EverydayObservedMatching ||
		page.Items[1].ObservedState != library.EverydayObservedComplete {
		t.Fatalf("tracked observed states = %+v", page.Items)
	}
	if len(page.Review) != 2 || page.Review[0].ObservedState != library.EverydayObservedHistoricalUnknown ||
		page.Review[0].SelectedWorkID != nil {
		t.Fatalf("untracked completed observed = %+v", page.Review)
	}
	// Restored-unknown code wins over client failure: the producer's
	// code is the historical-unknown marker, not a new failure grant.
	if page.Review[1].ObservedState != library.EverydayObservedHistoricalUnknown {
		t.Fatalf("restored failed observed = %+v", page.Review[1])
	}
	if page.Total != 2 || page.ReviewTotal != 2 {
		t.Fatalf("totals = %+v", page)
	}
}

type observedServiceDouble struct {
	fakeService
}

func (observedServiceDouble) EverydayObserved(context.Context, auth.Actor, library.EverydayObservedQuery) (library.EverydayObservedPage, error) {
	return library.EverydayObservedPage{Items: []library.EverydayObservedRow{{
		Kind: "client_observation", ClientID: "cinema", ItemID: "x",
		State: "downloading", ObservedState: library.EverydayObservedNewlyObserved,
	}}}, nil
}

func TestListEverydayObservedThroughService(t *testing.T) {
	h := &handlers{svc: observedServiceDouble{}}
	ctx := auth.WithActor(auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}}), auth.Actor{})
	out, err := h.listEverydayObserved(ctx, &EverydayObservedInput{Limit: 50, ReviewLimit: 50})
	if err != nil {
		t.Fatalf("list observed: %v", err)
	}
	if len(out.Body.Items) != 1 || out.Body.Items[0].ObservedState != library.EverydayObservedNewlyObserved ||
		out.Body.Items[0].SelectedWorkID != nil {
		t.Fatalf("observed body = %+v", out.Body)
	}
}

func TestListEverydayObservedWithoutServiceRefuses(t *testing.T) {
	h := &handlers{svc: fakeService{}}
	ctx := auth.WithActor(auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}}), auth.Actor{})
	_, err := h.listEverydayObserved(ctx, &EverydayObservedInput{Limit: 50})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached observed err = %v, want 503 recovering", err)
	}
}
