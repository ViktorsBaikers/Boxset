package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

// SymptomService is the private-symptom capability. As with
// fulfillment, the handler asserts it optionally so doubles that
// predate symptoms keep satisfying the smaller surface.
type SymptomService interface {
	ReportSymptom(context.Context, auth.Actor, requests.ReportSymptomInput) (requests.Symptom, error)
	GetSymptom(context.Context, auth.Actor, int64) (requests.Symptom, error)
	ListSymptoms(context.Context, auth.Actor, int64) ([]requests.Symptom, error)
	SymptomHistory(context.Context, auth.Actor, int64) ([]requests.SymptomHistoryEntry, error)
	IdentifySymptom(context.Context, auth.Actor, requests.SymptomTransitionInput) (requests.Symptom, error)
	ResolveSymptom(context.Context, auth.Actor, requests.SymptomTransitionInput) (requests.Symptom, error)
	ReopenSymptom(context.Context, auth.Actor, requests.SymptomTransitionInput) (requests.Symptom, error)
}

func symptomOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "reportSymptom", Method: http.MethodPost, Path: Prefix + "/request-symptoms", Summary: "Report a private wrong-copy symptom", Tags: []string{"requests"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.reportSymptom) }, class: ClassPrincipal, right: auth.RightRequestsWriteOwn,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"symptom_not_found"}, 409: {"symptom_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "listSymptoms", Method: http.MethodGet, Path: Prefix + "/request-symptoms", Summary: "List own symptoms", Tags: []string{"requests"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listSymptoms) }, class: ClassPrincipal, right: auth.RightRequestsReadOwn,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "getSymptom", Method: http.MethodGet, Path: Prefix + "/request-symptoms/{id}", Summary: "Read one own symptom", Tags: []string{"requests"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSymptom) }, class: ClassPrincipal, right: auth.RightRequestsReadOwn,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"symptom_not_found"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "symptomHistory", Method: http.MethodGet, Path: Prefix + "/request-symptoms/{id}/history", Summary: "Read one symptom's history", Tags: []string{"requests"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.symptomHistory) }, class: ClassPrincipal, right: auth.RightRequestsReadOwn,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"symptom_not_found"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "identifySymptom", Method: http.MethodPost, Path: Prefix + "/request-symptoms/{id}/identify", Summary: "Identify the affected copy", Tags: []string{"requests"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.identifySymptom) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"symptom_not_found"}, 409: {"symptom_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "resolveSymptom", Method: http.MethodPost, Path: Prefix + "/request-symptoms/{id}/resolve", Summary: "Resolve a symptom explicitly", Tags: []string{"requests"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.resolveSymptom) }, class: ClassPrincipal, right: auth.RightRequestsWriteOwn,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"symptom_not_found"}, 409: {"symptom_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "reopenSymptom", Method: http.MethodPost, Path: Prefix + "/request-symptoms/{id}/reopen", Summary: "Reopen a resolved symptom", Tags: []string{"requests"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.reopenSymptom) }, class: ClassPrincipal, right: auth.RightRequestsWriteOwn,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"symptom_not_found"}, 409: {"symptom_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
	}
}

// SymptomBody is one private report. UnknownVersion is true until
// an admin identifies the actual copy; identifiedFileId then names
// that copy as a fact only — never a replacement or loss grant.
type SymptomBody struct {
	ClientRequestID string `json:"clientRequestId" minLength:"1" maxLength:"128"`
	TitleID         int64  `json:"titleId" minimum:"1"`
	RequestID       int64  `json:"requestId,omitempty" minimum:"0"`
	Note            string `json:"note" minLength:"1" maxLength:"500"`
}

type SymptomTransitionBody struct {
	ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
	ClientRequestID  string `json:"clientRequestId" minLength:"1" maxLength:"128"`
	FileID           int64  `json:"fileId,omitempty" minimum:"0"`
}

type Symptom struct {
	ID               int64  `json:"id"`
	Revision         int64  `json:"revision"`
	TitleID          int64  `json:"titleId"`
	SlotID           int64  `json:"slotId,omitempty"`
	RequestID        int64  `json:"requestId,omitempty"`
	ReporterID       int64  `json:"reporterId"`
	Status           string `json:"status" enum:"unresolved,resolved"`
	IdentifiedFileID int64  `json:"identifiedFileId,omitempty"`
	UnknownVersion   bool   `json:"unknownVersion"`
	Note             string `json:"note"`
	CreatedAt        int64  `json:"createdAt"`
	UpdatedAt        int64  `json:"updatedAt"`
}

type SymptomPage struct {
	Items []Symptom `json:"items" maxItems:"500" nullable:"false"`
}

type SymptomHistoryEntryBody struct {
	ID               int64  `json:"id"`
	SymptomID        int64  `json:"symptomId"`
	Revision         int64  `json:"revision"`
	ActorID          int64  `json:"actorId"`
	Action           string `json:"action" enum:"reported,identified,resolved,reopened"`
	FromStatus       string `json:"fromStatus,omitempty" enum:"unresolved,resolved"`
	ToStatus         string `json:"toStatus" enum:"unresolved,resolved"`
	IdentifiedFileID int64  `json:"identifiedFileId,omitempty"`
	CreatedAt        int64  `json:"createdAt"`
}

type SymptomHistoryPage struct {
	Items []SymptomHistoryEntryBody `json:"items" maxItems:"500" nullable:"false"`
}

type ReportSymptomInput struct{ Body SymptomBody }
type ReportSymptomOutput struct {
	Status int
	Body   Symptom
}

type SymptomListInput struct {
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
}
type SymptomListOutput struct{ Body SymptomPage }

type SymptomGetInput struct {
	ID int64 `path:"id" minimum:"1"`
}
type SymptomGetOutput struct{ Body Symptom }

type SymptomHistoryInput struct {
	ID int64 `path:"id" minimum:"1"`
}
type SymptomHistoryOutput struct{ Body SymptomHistoryPage }

type SymptomTransitionInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body SymptomTransitionBody
}
type SymptomTransitionOutput struct{ Body Symptom }

func symptomOf(s requests.Symptom) Symptom {
	return Symptom{
		ID: s.ID, Revision: s.Revision, TitleID: s.TitleID, SlotID: s.SlotID,
		RequestID: s.RequestID, ReporterID: s.ReporterID, Status: s.Status,
		IdentifiedFileID: s.IdentifiedFileID, UnknownVersion: s.UnknownVersion(),
		Note: s.Note, CreatedAt: s.CreatedAt.Unix(), UpdatedAt: s.UpdatedAt.Unix(),
	}
}

func (h *handlers) symptomSvc() (SymptomService, error) {
	svc, ok := h.svc.(SymptomService)
	if !ok {
		return nil, NewProblem(503, "recovering")
	}
	return svc, nil
}

func symptomProblem(err error) error {
	switch {
	case errors.Is(err, requests.ErrSymptomNotFound):
		return NewProblem(404, "symptom_not_found")
	case errors.Is(err, requests.ErrSymptomConflict):
		return NewProblem(409, "symptom_conflict")
	case errors.Is(err, requests.ErrSymptomInvalid):
		return NewProblem(422, "validation_failed")
	}
	return requestProblem(err)
}

func (h *handlers) symptomActor(ctx context.Context, right string) (auth.Actor, SymptomService, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Actor{}, nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(right) {
		return auth.Actor{}, nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.symptomSvc()
	if err != nil {
		return auth.Actor{}, nil, err
	}
	return actor, svc, nil
}

func (h *handlers) reportSymptom(ctx context.Context, in *ReportSymptomInput) (*ReportSymptomOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightRequestsWriteOwn)
	if err != nil {
		return nil, err
	}
	s, err := svc.ReportSymptom(ctx, actor, requests.ReportSymptomInput{
		ClientRequestID: in.Body.ClientRequestID, TitleID: in.Body.TitleID,
		RequestID: in.Body.RequestID, Note: in.Body.Note,
	})
	if err != nil {
		return nil, symptomProblem(err)
	}
	return &ReportSymptomOutput{Status: 201, Body: symptomOf(s)}, nil
}

func (h *handlers) listSymptoms(ctx context.Context, in *SymptomListInput) (*SymptomListOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightRequestsReadOwn)
	if err != nil {
		return nil, err
	}
	rows, err := svc.ListSymptoms(ctx, actor, in.Limit)
	if err != nil {
		return nil, symptomProblem(err)
	}
	page := SymptomPage{Items: []Symptom{}}
	for _, s := range rows {
		page.Items = append(page.Items, symptomOf(s))
	}
	return &SymptomListOutput{Body: page}, nil
}

func (h *handlers) getSymptom(ctx context.Context, in *SymptomGetInput) (*SymptomGetOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightRequestsReadOwn)
	if err != nil {
		return nil, err
	}
	s, err := svc.GetSymptom(ctx, actor, in.ID)
	if err != nil {
		return nil, symptomProblem(err)
	}
	return &SymptomGetOutput{Body: symptomOf(s)}, nil
}

func (h *handlers) symptomHistory(ctx context.Context, in *SymptomHistoryInput) (*SymptomHistoryOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightRequestsReadOwn)
	if err != nil {
		return nil, err
	}
	rows, err := svc.SymptomHistory(ctx, actor, in.ID)
	if err != nil {
		return nil, symptomProblem(err)
	}
	page := SymptomHistoryPage{Items: []SymptomHistoryEntryBody{}}
	for _, e := range rows {
		page.Items = append(page.Items, SymptomHistoryEntryBody{
			ID: e.ID, SymptomID: e.SymptomID, Revision: e.Revision, ActorID: e.ActorID,
			Action: e.Action, FromStatus: e.FromStatus, ToStatus: e.ToStatus,
			IdentifiedFileID: e.IdentifiedFileID, CreatedAt: e.CreatedAt.Unix(),
		})
	}
	return &SymptomHistoryOutput{Body: page}, nil
}

func (in *SymptomTransitionInput) serviceInput() requests.SymptomTransitionInput {
	return requests.SymptomTransitionInput{
		ID: in.ID, ExpectedRevision: in.Body.ExpectedRevision,
		FileID: in.Body.FileID, ClientRequestID: in.Body.ClientRequestID,
	}
}

func (h *handlers) identifySymptom(ctx context.Context, in *SymptomTransitionInput) (*SymptomTransitionOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightLibraryManage)
	if err != nil {
		return nil, err
	}
	s, err := svc.IdentifySymptom(ctx, actor, in.serviceInput())
	if err != nil {
		return nil, symptomProblem(err)
	}
	return &SymptomTransitionOutput{Body: symptomOf(s)}, nil
}

func (h *handlers) resolveSymptom(ctx context.Context, in *SymptomTransitionInput) (*SymptomTransitionOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightRequestsWriteOwn)
	if err != nil {
		return nil, err
	}
	s, err := svc.ResolveSymptom(ctx, actor, in.serviceInput())
	if err != nil {
		return nil, symptomProblem(err)
	}
	return &SymptomTransitionOutput{Body: symptomOf(s)}, nil
}

func (h *handlers) reopenSymptom(ctx context.Context, in *SymptomTransitionInput) (*SymptomTransitionOutput, error) {
	actor, svc, err := h.symptomActor(ctx, auth.RightRequestsWriteOwn)
	if err != nil {
		return nil, err
	}
	s, err := svc.ReopenSymptom(ctx, actor, in.serviceInput())
	if err != nil {
		return nil, symptomProblem(err)
	}
	return &SymptomTransitionOutput{Body: symptomOf(s)}, nil
}
