package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayAttentionService is the attributable Health capability.
// A composition without it refuses with recovering, never rows.
type EverydayAttentionService interface {
	EverydayHealthObservations(ctx context.Context, actor auth.Actor, q library.EverydayHealthObservationQuery) (library.EverydayHealthObservationPage, error)
	EverydayCauses(ctx context.Context, actor auth.Actor, q library.EverydayCauseQuery) (library.EverydayCausePage, error)
	EverydayCauseWork(ctx context.Context, actor auth.Actor, q library.EverydayCauseWorkQuery) (library.EverydayCauseWorkPage, error)
}

type EverydayHealthObservationsInput struct {
	Limit      int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor     string `query:"cursor,omitempty" maxLength:"8192"`
	Producer   string `query:"producer,omitempty" maxLength:"128"`
	ResourceID string `query:"resourceId,omitempty" maxLength:"128"`
	CheckID    string `query:"checkId,omitempty" maxLength:"128"`
}

type EverydayHealthObservationsOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayHealthObservationPage
}

type EverydayCausesInput struct {
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor string `query:"cursor,omitempty" maxLength:"8192"`
}

type EverydayCausesOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayCausePage
}

type EverydayCauseWorkInput struct {
	ID     string `path:"id" minLength:"1" maxLength:"256"`
	Limit  int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor string `query:"cursor,omitempty" maxLength:"8192"`
}

type EverydayCauseWorkOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayCauseWorkPage
}

func (h *handlers) listEverydayHealthObservations(ctx context.Context, in *EverydayHealthObservationsInput) (*EverydayHealthObservationsOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayAttentionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydayHealthObservations(ctx, actor, library.EverydayHealthObservationQuery{
		Limit: in.Limit, Cursor: in.Cursor, Producer: in.Producer,
		ResourceID: in.ResourceID, CheckID: in.CheckID,
	})
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &EverydayHealthObservationsOutput{CacheControl: "no-store", Body: out}, nil
}

func (h *handlers) listEverydayCauses(ctx context.Context, in *EverydayCausesInput) (*EverydayCausesOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayAttentionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydayCauses(ctx, actor, library.EverydayCauseQuery{Limit: in.Limit, Cursor: in.Cursor})
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &EverydayCausesOutput{CacheControl: "no-store", Body: out}, nil
}

func (h *handlers) listEverydayCauseWork(ctx context.Context, in *EverydayCauseWorkInput) (*EverydayCauseWorkOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayAttentionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydayCauseWork(ctx, actor, library.EverydayCauseWorkQuery{
		CauseID: in.ID, Limit: in.Limit, Cursor: in.Cursor,
	})
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &EverydayCauseWorkOutput{CacheControl: "no-store", Body: out}, nil
}

// everydayAttentionOperations registers the three management-only
// Health reads. Supported fixes stay on the A001–A003 correction
// routes; these reads charge nothing.
func everydayAttentionOperations(h *handlers) []operation {
	errs := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url", "body_invalid", "query_invalid"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"resource_not_found"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listHealthObservations", Method: http.MethodGet, Path: Prefix + "/health/observations", Summary: "List attributable health observations for managers", Tags: []string{"health"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listEverydayHealthObservations) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
		{
			op:       huma.Operation{OperationID: "listHealthCauses", Method: http.MethodGet, Path: Prefix + "/health/causes", Summary: "List verified health causes for managers", Tags: []string{"health"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listEverydayCauses) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
		{
			op:       huma.Operation{OperationID: "listHealthCauseWork", Method: http.MethodGet, Path: Prefix + "/health/causes/{id}/work", Summary: "List affected work for one verified health cause", Tags: []string{"health"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listEverydayCauseWork) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
	}
}
