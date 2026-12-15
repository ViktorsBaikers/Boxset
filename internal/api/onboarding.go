package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/onboarding"
)

// OnboardingService is the durable setup-progress capability. A composition
// without it refuses with 503 owner_unavailable semantics (recovering)
// instead of inventing progress. The current-subject projection is supplied
// by the settings representation slice; until it lands, snapshots carry no
// subject and consumers must not paint protected state from them alone.
type OnboardingService interface {
	OnboardingProgress(ctx context.Context, actor auth.Actor) (onboarding.Snapshot, error)
	OnboardingTransition(ctx context.Context, actor auth.Actor, step onboarding.Step, tr onboarding.Transition) (onboarding.Snapshot, error)
}

// OnboardingRouteService is the optional actual-route read. A composition
// without it refuses with 503 owner_unavailable instead of inventing
// capability facts. The projection carries no filesystem path.
type OnboardingRouteService interface {
	ReadOnboardingRoute(ctx context.Context, actor auth.Actor, rootID string) (onboarding.RouteCapability, error)
}

// HealthQuery is one bounded step-7 health read: the same filters
// and cursor the original observation reader pages by.
type HealthQuery struct {
	Limit      int
	Cursor     string
	Producer   string
	ResourceID string
	CheckID    string
}

// HealthPage is one bounded page of current observations under the
// subject minted for this exact delivery. Items carry refs, never
// completion booleans; a page is a snapshot carrier, not a restored
// observation.
type HealthPage struct {
	Subject    SettingsSubject                     `json:"subject"`
	Items      []library.EverydayHealthObservation `json:"items" maxItems:"500" nullable:"false"`
	NextCursor string                              `json:"nextCursor,omitempty" maxLength:"8192"`
}

// OnboardingHealthService is the optional step-7 health read. A
// composition without it refuses with owner_unavailable instead of
// inventing checks; the read runs no provider call or correction.
type OnboardingHealthService interface {
	OnboardingHealth(ctx context.Context, actor auth.Actor, q HealthQuery) (HealthPage, error)
}

type OnboardingHealthInput struct {
	Limit      int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor     string `query:"cursor,omitempty" maxLength:"8192"`
	Producer   string `query:"producer,omitempty" maxLength:"128"`
	ResourceID string `query:"resourceId,omitempty" maxLength:"128"`
	CheckID    string `query:"checkId,omitempty" maxLength:"128"`
}

type OnboardingHealthOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         HealthPage
}

func (h *handlers) getOnboardingHealth(ctx context.Context, in *OnboardingHealthInput) (*OnboardingHealthOutput, error) {
	actor, err := onboardingActor(ctx, auth.RightLibraryManage)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(OnboardingHealthService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "owner_unavailable")
	}
	page, err := svc.OnboardingHealth(ctx, actor, HealthQuery{
		Limit: in.Limit, Cursor: in.Cursor, Producer: in.Producer,
		ResourceID: in.ResourceID, CheckID: in.CheckID,
	})
	if err != nil {
		return nil, onboardingHealthProblem(err)
	}
	if page.Items == nil {
		page.Items = []library.EverydayHealthObservation{}
	}
	return &OnboardingHealthOutput{CacheControl: "no-store", Body: page}, nil
}

func onboardingHealthProblem(err error) error {
	switch {
	case errors.Is(err, onboarding.ErrUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "owner_unavailable")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	default:
		return onboardingProblem(err)
	}
}

// OnboardingRouteDTO is the wire form of one actual folder route's
// capability facts. The raw root path never leaves the server.
type OnboardingRouteDTO struct {
	RootID           string                `json:"rootId"`
	Revision         string                `json:"revision"`
	ObservedRevision string                `json:"observedRevision"`
	ObservedAt       *string               `json:"observedAt,omitempty"`
	State            string                `json:"state"`
	Capability       string                `json:"capability"`
	Writable         bool                  `json:"writable"`
	Hardlink         string                `json:"hardlink"`
	BinRename        string                `json:"binRename"`
	Case             string                `json:"case"`
	Normalize        string                `json:"normalize"`
	InodeStable      bool                  `json:"inodeStable"`
	Reasons          []OnboardingReasonDTO `json:"reasons,omitempty"`
}

func apiRoute(r onboarding.RouteCapability) OnboardingRouteDTO {
	out := OnboardingRouteDTO{
		RootID: r.RootID, Revision: strconv.FormatInt(r.Revision, 10),
		ObservedRevision: strconv.FormatInt(r.ObservedRevision, 10),
		ObservedAt:       rfc3339(r.ObservedAt), State: r.State, Capability: string(r.Capability),
		Writable: r.Writable, Hardlink: r.Hardlink, BinRename: r.BinRename,
		Case: r.Case, Normalize: r.Normalize, InodeStable: r.InodeStable,
	}
	for _, rs := range r.Reasons {
		out.Reasons = append(out.Reasons, OnboardingReasonDTO{Code: rs.Code, Params: rs.Params})
	}
	return out
}

type OnboardingRouteOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         OnboardingRouteDTO
}

type OnboardingRouteInput struct {
	RootID string `path:"rootId"`
}

// ProgressSnapshotDTO is the wire form of onboarding.Snapshot.
type ProgressSnapshotDTO struct {
	Contract   string            `json:"contract"`
	Revision   string            `json:"revision"`
	Steps      []StepProgressDTO `json:"steps"`
	ResumeStep string            `json:"resumeStep"`
	Configured bool              `json:"configured"`
	Completed  bool              `json:"completed"`
}

// StepProgressDTO is one step with its mark kept separate from its
// observed capability.
type StepProgressDTO struct {
	Step        string                `json:"step"`
	Mark        string                `json:"mark"`
	Revision    string                `json:"revision"`
	CommittedAt *string               `json:"committedAt,omitempty"`
	SkippedAt   *string               `json:"skippedAt,omitempty"`
	Operation   *OperationRefDTO      `json:"operation,omitempty"`
	Bindings    []ResourceBindingDTO  `json:"bindings,omitempty"`
	Capability  string                `json:"capability"`
	Reasons     []OnboardingReasonDTO `json:"reasons,omitempty"`
	Actions     []OnboardingActionDTO `json:"actions,omitempty"`
}

type OperationRefDTO struct {
	Owner    string `json:"owner"`
	ID       string `json:"id"`
	Revision string `json:"revision"`
	State    string `json:"state"`
}

type ResourceBindingDTO struct {
	Kind     string `json:"kind"`
	ID       string `json:"id"`
	Revision string `json:"revision"`
}

type OnboardingReasonDTO struct {
	Code   string   `json:"code"`
	Params []string `json:"params,omitempty"`
}

type OnboardingActionDTO struct {
	Kind       string  `json:"kind"`
	Step       *string `json:"step,omitempty"`
	Group      string  `json:"group,omitempty"`
	ResourceID string  `json:"resourceId,omitempty"`
}

func rfc3339(t *time.Time) *string {
	if t == nil {
		return nil
	}
	s := t.UTC().Format(time.RFC3339)
	return &s
}

func apiProgress(s onboarding.Snapshot) ProgressSnapshotDTO {
	out := ProgressSnapshotDTO{
		Contract: "onboarding.1", Revision: s.Revision,
		ResumeStep: string(s.ResumeStep), Configured: s.Configured, Completed: s.Completed,
	}
	for _, sp := range s.Steps {
		dto := StepProgressDTO{
			Step: string(sp.Step), Mark: string(sp.Mark), Revision: sp.Revision,
			CommittedAt: rfc3339(sp.CommittedAt), SkippedAt: rfc3339(sp.SkippedAt),
			Capability: string(sp.Capability),
		}
		if sp.Operation != nil {
			dto.Operation = &OperationRefDTO{Owner: sp.Operation.Owner, ID: sp.Operation.ID, Revision: sp.Operation.Revision, State: sp.Operation.State}
		}
		for _, b := range sp.Bindings {
			dto.Bindings = append(dto.Bindings, ResourceBindingDTO{Kind: b.Kind, ID: b.ID, Revision: b.Revision})
		}
		for _, r := range sp.Reasons {
			dto.Reasons = append(dto.Reasons, OnboardingReasonDTO{Code: r.Code, Params: r.Params})
		}
		for _, a := range sp.Actions {
			ad := OnboardingActionDTO{Kind: a.Kind, Group: a.Group, ResourceID: a.ResourceID}
			if a.Step != nil {
				v := string(*a.Step)
				ad.Step = &v
			}
			dto.Actions = append(dto.Actions, ad)
		}
		out.Steps = append(out.Steps, dto)
	}
	return out
}

type OnboardingOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         ProgressSnapshotDTO
}

// OnboardingTransitionBody is the exact transition request. Acknowledge
// names the original operation; its state is loaded by the server from the
// owner, never asserted by the client.
type OnboardingTransitionBody struct {
	RequestID         string  `json:"requestId" minLength:"1" maxLength:"128"`
	ExpectedRevision  string  `json:"expectedRevision" minLength:"1" maxLength:"32"`
	Action            string  `json:"action" enum:"skip,acknowledge"`
	OperationOwner    *string `json:"operationOwner,omitempty" maxLength:"128"`
	OperationID       *string `json:"operationId,omitempty" maxLength:"32"`
	OperationRevision *string `json:"operationRevision,omitempty" maxLength:"32"`
}

type OnboardingTransitionInput struct {
	Step string `path:"step"`
	Body OnboardingTransitionBody
}

func onboardingProblem(err error) error {
	switch {
	case errors.Is(err, onboarding.ErrRequestConflict):
		return NewProblem(http.StatusConflict, "request_conflict")
	case errors.Is(err, onboarding.ErrProgressConflict):
		return NewProblem(http.StatusConflict, "progress_conflict")
	case errors.Is(err, onboarding.ErrOperationPending):
		return NewProblem(http.StatusConflict, "operation_pending")
	case errors.Is(err, onboarding.ErrReceiptInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "step_receipt_invalid")
	case errors.Is(err, onboarding.ErrRouteNotFound):
		return NewProblem(http.StatusNotFound, "root_not_found")

	case errors.Is(err, onboarding.ErrInvalidTransition), errors.Is(err, onboarding.ErrUnavailable):
		if errors.Is(err, onboarding.ErrUnavailable) {
			return NewProblem(http.StatusServiceUnavailable, "owner_unavailable")
		}
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	default:
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
}

// onboardingActor extracts the actor after the route guard's right check;
// the handler re-checks the operation's own right so a direct call cannot
// skip it.
func onboardingActor(ctx context.Context, right string) (auth.Actor, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(right) {
		return auth.Actor{}, NewProblem(http.StatusForbidden, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	return actor, nil
}

func (h *handlers) getOnboardingProgress(ctx context.Context, _ *struct{}) (*OnboardingOutput, error) {
	actor, err := onboardingActor(ctx, auth.RightStatusRead)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(OnboardingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "owner_unavailable")
	}
	snap, err := svc.OnboardingProgress(ctx, actor)
	if err != nil {
		return nil, onboardingProblem(err)
	}
	return &OnboardingOutput{CacheControl: "no-store", Body: apiProgress(snap)}, nil
}

// getOnboardingRoute reads one exact root's actual capability facts. It is
// effect-free: the server projects its cached producer observation and
// never probes, so an unobserved root reads unknown, not empty success.
func (h *handlers) getOnboardingRoute(ctx context.Context, in *OnboardingRouteInput) (*OnboardingRouteOutput, error) {
	actor, err := onboardingActor(ctx, auth.RightStatusRead)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(OnboardingRouteService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "owner_unavailable")
	}
	route, err := svc.ReadOnboardingRoute(ctx, actor, in.RootID)
	if err != nil {
		return nil, onboardingProblem(err)
	}
	return &OnboardingRouteOutput{CacheControl: "no-store", Body: apiRoute(route)}, nil
}

func (h *handlers) transitionOnboardingStep(ctx context.Context, in *OnboardingTransitionInput) (*OnboardingOutput, error) {
	actor, err := onboardingActor(ctx, auth.RightSystemRecover)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(OnboardingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "owner_unavailable")
	}
	step := onboarding.Step(in.Step)
	if !step.Valid() {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	expected, perr := strconv.ParseInt(in.Body.ExpectedRevision, 10, 64)
	if perr != nil || expected < 0 || strconv.FormatInt(expected, 10) != in.Body.ExpectedRevision {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	tr := onboarding.Transition{
		RequestID: in.Body.RequestID, ExpectedRevision: expected, Action: in.Body.Action,
	}
	if in.Body.Action == "acknowledge" {
		if in.Body.OperationOwner == nil || in.Body.OperationID == nil || in.Body.OperationRevision == nil {
			return nil, NewProblem(http.StatusUnprocessableEntity, "step_receipt_invalid")
		}
		// State stays empty here: the server loads the original receipt
		// and supplies the state; an unverified state is refused by the
		// domain, never treated as success.
		tr.Operation = &onboarding.OperationRef{
			Owner: *in.Body.OperationOwner, ID: *in.Body.OperationID, Revision: *in.Body.OperationRevision,
		}
	}
	snap, err := svc.OnboardingTransition(ctx, actor, step, tr)
	if err != nil {
		return nil, onboardingProblem(err)
	}
	return &OnboardingOutput{CacheControl: "no-store", Body: apiProgress(snap)}, nil
}

// onboardingOperations registers the progress read and transition. The read
// is effect-free; the transition needs system:recover, which only the
// current Admin policy carries.
func onboardingOperations(h *handlers) []operation {
	readErr := map[int][]string{
		http.StatusBadRequest:         {"secret_in_url"},
		http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:          {"forbidden"},
		http.StatusServiceUnavailable: {"draining", "recovering", "owner_unavailable"},
	}
	writeErr := operationErrors(readErr, map[int][]string{
		http.StatusConflict:            {"progress_conflict", "request_conflict", "operation_pending"},
		http.StatusUnprocessableEntity: {"validation_failed", "step_receipt_invalid"},
	})
	routeErr := operationErrors(readErr, map[int][]string{
		http.StatusNotFound: {"root_not_found"},
	})
	healthErr := operationErrors(readErr, map[int][]string{
		http.StatusUnprocessableEntity: {"validation_failed"},
	})
	return []operation{
		{
			op:       huma.Operation{OperationID: "getOnboardingProgress", Method: http.MethodGet, Path: Prefix + "/onboarding", Summary: "Read the seven-step setup progress", Tags: []string{"onboarding"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getOnboardingProgress) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "getOnboardingHealth", Method: http.MethodGet, Path: Prefix + "/onboarding/health", Summary: "Read current attributable health observations for setup step seven", Tags: []string{"onboarding"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getOnboardingHealth) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: healthErr,
		},
		{
			op:       huma.Operation{OperationID: "getOnboardingRoute", Method: http.MethodGet, Path: Prefix + "/onboarding/routes/{rootId}", Summary: "Read one folder route's actual capability facts", Tags: []string{"onboarding"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getOnboardingRoute) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: routeErr,
		},
		{
			op:       huma.Operation{OperationID: "transitionOnboardingStep", Method: http.MethodPost, Path: Prefix + "/onboarding/steps/{step}/transition", Summary: "Skip a setup step or acknowledge its original receipt", Tags: []string{"onboarding"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.transitionOnboardingStep) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: writeErr,
		},
	}
}
