package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/danielgtaylor/huma/v2"
)

// RequestService is the private-request capability. The composition
// supplies it when the request owner is attached; doubles satisfy the
// smaller Service surface without it.
type RequestService interface {
	CreateRequest(context.Context, auth.Actor, requests.CreateInput) (requests.Detail, error)
	JoinRequest(context.Context, auth.Actor, requests.CreateInput) (requests.Detail, error)
	GetRequest(context.Context, auth.Actor, int64) (requests.Detail, error)
	ListRequests(context.Context, auth.Actor, int64) ([]requests.Detail, error)
	DecideRequest(context.Context, auth.Actor, requests.DecideInput) (requests.Detail, error)
	CancelRequest(context.Context, auth.Actor, int64) (requests.Detail, error)
}

func requestOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "createRequest", Method: http.MethodPost, Path: Prefix + "/requests", Summary: "Create a private request", Tags: []string{"requests"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createRequest) }, class: ClassPrincipal, right: auth.RightRequestsWriteOwn,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"request_conflict", "request_already_exists"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "joinRequest", Method: http.MethodPost, Path: Prefix + "/requests/join", Summary: "Join an open private request", Tags: []string{"requests"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.joinRequest) }, class: ClassPrincipal, right: auth.RightRequestsWriteOwn,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"request_no_candidate"}, 409: {"request_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "listRequests", Method: http.MethodGet, Path: Prefix + "/requests", Summary: "List own requests", Tags: []string{"requests"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listRequests) }, class: ClassPrincipal, right: auth.RightRequestsReadOwn,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "getRequest", Method: http.MethodGet, Path: Prefix + "/requests/{id}", Summary: "Read one own request", Tags: []string{"requests"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getRequest) }, class: ClassPrincipal, right: auth.RightRequestsReadOwn,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"request_not_found"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "cancelRequest", Method: http.MethodPost, Path: Prefix + "/requests/{id}/cancel", Summary: "Cancel own request", Tags: []string{"requests"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.cancelRequest) }, class: ClassPrincipal, right: auth.RightRequestsWriteOwn,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"request_not_found"}, 409: {"request_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
	}
}

// RequestBody is the public selection a member submits: no canonical
// title, slot, target set or need is ever named by the client.
type RequestBody struct {
	RequestID        string `json:"requestId" minLength:"1" maxLength:"128"`
	MetadataID       string `json:"metadataId" minLength:"3" maxLength:"128"`
	Kind             string `json:"kind" enum:"movie,series"`
	Name             string `json:"name" minLength:"1" maxLength:"512"`
	SlotKey          string `json:"slotKey" minLength:"1" maxLength:"32"`
	ScopeText        string `json:"scopeText,omitempty" maxLength:"256"`
	Season           *int   `json:"season,omitempty" minimum:"0" maximum:"10000"`
	Episode          *int   `json:"episode,omitempty" minimum:"1" maximum:"100000"`
	Edition          string `json:"edition,omitempty" maxLength:"64"`
	AudioLanguage    string `json:"audioLanguage,omitempty" maxLength:"64"`
	SubtitleLanguage string `json:"subtitleLanguage,omitempty" maxLength:"64"`
}

type RequestCreateInput struct{ Body RequestBody }
type RequestCreateOutput struct {
	Status int
	Body   Request
}

type RequestJoinInput struct{ Body RequestBody }

type RequestListInput struct {
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
}
type RequestListOutput struct{ Body RequestPage }

type RequestGetInput struct {
	ID int64 `path:"id" minimum:"1"`
}
type RequestGetOutput struct{ Body Request }

type RequestCancelInput struct {
	ID int64 `path:"id" minimum:"1"`
}
type RequestCancelOutput struct{ Body Request }

type Request struct {
	ID               int64  `json:"id"`
	Revision         int64  `json:"revision"`
	TitleID          int64  `json:"titleId"`
	SlotID           int64  `json:"slotId"`
	Status           string `json:"status" enum:"requested,awaiting_approval,approved,denied,cancelled"`
	Reason           string `json:"reason"`
	ScopeText        string `json:"scopeText"`
	Season           *int   `json:"season,omitempty"`
	Episode          *int   `json:"episode,omitempty"`
	Edition          string `json:"edition,omitempty"`
	AudioLanguage    string `json:"audioLanguage,omitempty"`
	SubtitleLanguage string `json:"subtitleLanguage,omitempty"`
	NeedID           int64  `json:"needId,omitempty"`
	Linked           string `json:"linked,omitempty" enum:"created,joined"`
	Decision         string `json:"decision,omitempty" enum:"approved,denied"`
	Available        bool   `json:"available"`
	Fulfillment      string `json:"fulfillment,omitempty" enum:"requested,awaiting_approval,approved,denied,cancelled,available"`
	DecisionNote     string `json:"decisionNote,omitempty"`
	Notification     string `json:"notification,omitempty" enum:"pending,uncertain,exhausted,withheld,delivered"`
	CreatedAt        int64  `json:"createdAt"`
}

type RequestPage struct {
	Items []Request `json:"items" maxItems:"500" nullable:"false"`
}

func requestOf(d requests.Detail) Request {
	return Request{
		ID: d.ID, Revision: d.Revision, TitleID: d.TitleID, SlotID: d.SlotID,
		Status: d.Status, Reason: d.Reason, ScopeText: d.ScopeText,
		Season: d.Scope.Season, Episode: d.Scope.Episode, Edition: d.Scope.Edition,
		AudioLanguage: d.Scope.AudioLanguage, SubtitleLanguage: d.Scope.SubtitleLanguage,
		NeedID: d.NeedID, Linked: d.Linked, CreatedAt: d.CreatedAt.Unix(),
		Decision: d.Decision, DecisionNote: d.DecisionNote,
	}
}

func (h *handlers) requestSvc() (RequestService, error) {
	svc, ok := h.svc.(RequestService)
	if !ok {
		return nil, NewProblem(503, "recovering")
	}
	return svc, nil
}

func (b RequestBody) input() requests.CreateInput {
	return requests.CreateInput{
		RequestID: b.RequestID,
		Selection: library.RequestSelection{MetadataID: b.MetadataID, Kind: b.Kind, Name: b.Name, SlotKey: b.SlotKey},
		ScopeText: b.ScopeText,
		Scope: requests.Scope{
			Season: b.Season, Episode: b.Episode, Edition: b.Edition,
			AudioLanguage: b.AudioLanguage, SubtitleLanguage: b.SubtitleLanguage,
		},
	}
}

func requestProblem(err error) error {
	switch {
	case errors.Is(err, requests.ErrNoCandidate):
		return NewProblem(404, "request_no_candidate")
	case errors.Is(err, requests.ErrRequestNotFound):
		return NewProblem(404, "request_not_found")
	case errors.Is(err, requests.ErrRequestConflict), errors.Is(err, requests.ErrScopeConflict):
		return NewProblem(409, "request_conflict")
	case errors.Is(err, requests.ErrScopeInvalid):
		return NewProblem(422, "validation_failed")
	case errors.Is(err, requests.ErrAlreadyExists):
		return NewProblem(409, "request_already_exists")
	case errors.Is(err, requests.ErrDecisionInvalid):
		return NewProblem(422, "validation_failed")
	case errors.Is(err, requests.ErrDecisionConflict):
		return NewProblem(409, "request_decision_conflict")
	case errors.Is(err, requests.ErrLimitPolicyMissing):
		return NewProblem(409, "request_limit_policy_missing")
	case errors.Is(err, requests.ErrLimitExceeded):
		return NewProblem(409, "request_limit_exceeded")
	case errors.Is(err, library.ErrIdentityConflict):
		return NewProblem(409, "identity_conflict")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(403, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(401, "credential_invalid")
	}
	return NewProblem(500, "internal_error")
}

func (h *handlers) createRequest(ctx context.Context, in *RequestCreateInput) (*RequestCreateOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsWriteOwn) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestSvc()
	if err != nil {
		return nil, err
	}
	d, err := svc.CreateRequest(ctx, actor, in.Body.input())
	if err != nil {
		return nil, requestProblem(err)
	}
	return &RequestCreateOutput{Status: 201, Body: requestOf(d)}, nil
}

func (h *handlers) joinRequest(ctx context.Context, in *RequestJoinInput) (*RequestCreateOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsWriteOwn) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestSvc()
	if err != nil {
		return nil, err
	}
	d, err := svc.JoinRequest(ctx, actor, in.Body.input())
	if err != nil {
		return nil, requestProblem(err)
	}
	return &RequestCreateOutput{Status: 201, Body: requestOf(d)}, nil
}

func (h *handlers) listRequests(ctx context.Context, in *RequestListInput) (*RequestListOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsReadOwn) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestSvc()
	if err != nil {
		return nil, err
	}
	rows, err := svc.ListRequests(ctx, actor, in.Limit)
	if err != nil {
		return nil, requestProblem(err)
	}
	page := RequestPage{Items: []Request{}}
	for _, d := range rows {
		page.Items = append(page.Items, requestOf(d))
	}
	return &RequestListOutput{Body: page}, nil
}

func (h *handlers) getRequest(ctx context.Context, in *RequestGetInput) (*RequestGetOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsReadOwn) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestSvc()
	if err != nil {
		return nil, err
	}
	d, err := svc.GetRequest(ctx, actor, in.ID)
	if err != nil {
		return nil, requestProblem(err)
	}
	body := requestOf(d)
	if viewer, ok := svc.(interface {
		FulfillmentFor(context.Context, auth.Actor, int64) (requests.FulfillmentView, error)
	}); ok {
		view, err := viewer.FulfillmentFor(ctx, actor, in.ID)
		if err != nil {
			return nil, requestProblem(err)
		}
		body.Available = view.State == "available"
		body.Fulfillment = view.State
	}
	if viewer, ok := svc.(interface {
		NotificationOutcome(context.Context, auth.Actor, int64) (string, error)
	}); ok {
		outcome, err := viewer.NotificationOutcome(ctx, actor, in.ID)
		if err != nil {
			return nil, requestProblem(err)
		}
		body.Notification = outcome
	}
	return &RequestGetOutput{Body: body}, nil
}

func (h *handlers) cancelRequest(ctx context.Context, in *RequestCancelInput) (*RequestCancelOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsWriteOwn) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestSvc()
	if err != nil {
		return nil, err
	}
	d, err := svc.CancelRequest(ctx, actor, in.ID)
	if err != nil {
		return nil, requestProblem(err)
	}
	return &RequestCancelOutput{Body: requestOf(d)}, nil
}
