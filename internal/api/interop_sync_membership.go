package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// MembershipSyncService is the membership/monitoring reconcile capability.
// A service without it answers 503 recovering on these routes instead of
// a fabricated success (ManagerService precedent).

func membershipProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, interop.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, interop.ErrConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, interop.ErrInvalid):
		return NewProblem(http.StatusBadRequest, "body_invalid")
	case errors.Is(err, interop.ErrUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "source_unsupported")
	}
	return interopProblem(err)
}

func (h *handlers) membershipSvc() (MembershipSyncService, error) {
	svc, ok := h.svc.(MembershipSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropMembershipInput struct {
	Body interop.MembershipPreviewInput
}

type previewInteropMembershipOutput struct {
	Body interop.MembershipPreview
}

type executeInteropMembershipInput struct {
	Body interop.MembershipExecuteInput
}

type executeInteropMembershipOutput struct {
	Body interop.MembershipOperation
}

func (h *handlers) previewInteropMembership(ctx context.Context, in *previewInteropMembershipInput) (*previewInteropMembershipOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.membershipSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewMembershipSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, membershipProblem(err)
	}
	return &previewInteropMembershipOutput{Body: preview}, nil
}

func (h *handlers) executeInteropMembership(ctx context.Context, in *executeInteropMembershipInput) (*executeInteropMembershipOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.membershipSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteMembershipSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, membershipProblem(err)
	}
	return &executeInteropMembershipOutput{Body: op}, nil
}

func interopSyncMembershipOperations(h *handlers) []operation {
	base := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "query_invalid"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden"},
		http.StatusNotFound:              {"resource_not_found"},
		http.StatusConflict:              {"revision_conflict", "preview_stale"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"validation_failed", "source_unsupported"},
		http.StatusServiceUnavailable:    {"recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "previewInteropMembership", Method: http.MethodPost, Path: Prefix + "/interop/sync/membership/preview", Summary: "Preview membership and monitoring sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropMembership) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropMembership", Method: http.MethodPost, Path: Prefix + "/interop/sync/membership", Summary: "Execute membership and monitoring sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropMembership) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
