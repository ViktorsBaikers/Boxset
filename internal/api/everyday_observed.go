package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// EverydayObservedService is the observed-state read capability. A
// composition without it refuses with recovering, never invented rows.
type EverydayObservedService interface {
	EverydayObserved(ctx context.Context, actor auth.Actor, q library.EverydayObservedQuery) (library.EverydayObservedPage, error)
}

// ProjectObservedPage copies one queue page into the observed arms,
// classifying each row from its producer fields only. Untracked rows
// keep no selected work: observation grants no authority.
func ProjectObservedPage(page queue.QueuePage) library.EverydayObservedPage {
	out := library.EverydayObservedPage{
		Total: page.Total, More: page.More,
		ReviewTotal: page.ReviewTotal, ReviewMore: page.ReviewMore, ReviewNext: page.ReviewNext,
	}
	for _, item := range page.Items {
		row := library.EverydayWorkRow{Kind: "acquisition", State: item.State}
		out.Items = append(out.Items, library.EverydayObservedRow{
			Kind: "acquisition", ID: item.ID, ClientID: item.ClientID,
			SelectedWorkID: item.SelectedWorkID, ItemID: item.ItemID, Name: item.Name,
			State: item.State, ObservedState: library.ClassifyEverydayObserved(row),
			Reason: item.Reason,
		})
	}
	for _, review := range page.Review {
		row := library.EverydayWorkRow{
			Kind: "client_observation", State: review.State, Code: review.Code,
			Review: review.Review, Reconcile: review.Reconcile,
		}
		out.Review = append(out.Review, library.EverydayObservedRow{
			Kind: "client_observation", ClientID: review.ClientID, ItemID: review.ItemID,
			State: review.State, ObservedState: library.ClassifyEverydayObserved(row),
			Code: review.Code, Reason: review.Reason,
			Review: review.Review, Reconcile: review.Reconcile,
		})
	}
	return out
}

type EverydayObservedInput struct {
	After       int64 `query:"after" minimum:"0" default:"0"`
	Limit       int   `query:"limit" minimum:"1" maximum:"500" default:"50"`
	ReviewAfter int64 `query:"reviewAfter" minimum:"0" default:"0"`
	ReviewLimit int   `query:"reviewLimit" minimum:"0" maximum:"500" default:"50"`
}

type EverydayObservedOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayObservedPage
}

func (h *handlers) listEverydayObserved(ctx context.Context, in *EverydayObservedInput) (*EverydayObservedOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayObservedService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydayObserved(ctx, actor, library.EverydayObservedQuery{
		After: in.After, Limit: in.Limit, ReviewAfter: in.ReviewAfter, ReviewLimit: in.ReviewLimit,
	})
	if err != nil {
		if problem := everydayCorrectionProblem(err); problem != nil {
			return nil, problem
		}
		return nil, err
	}
	return &EverydayObservedOutput{CacheControl: "no-store", Body: out}, nil
}

// everydayObservedOperations registers the observed-state read under
// the activity resource. It only projects original queue owners.
func everydayObservedOperations(h *handlers) []operation {
	errs := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url", "body_invalid", "query_invalid"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listEverydayObserved", Method: http.MethodGet, Path: Prefix + "/activity/observed", Summary: "List newly observed and tracked work with its observed state", Tags: []string{"activity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listEverydayObserved) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
	}
}
