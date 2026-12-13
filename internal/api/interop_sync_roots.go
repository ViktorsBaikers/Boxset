package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// RootsSyncService is the root-configuration reconcile capability.
// A service without it answers 503 recovering on these routes instead
// of a fabricated success (DelaySyncService precedent).

func rootsProblem(err error) error {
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

func (h *handlers) rootsSvc() (RootsSyncService, error) {
	svc, ok := h.svc.(RootsSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropRootsInput struct {
	Body interop.RootPreviewInput
}

type previewInteropRootsOutput struct {
	Body interop.RootPreview
}

type executeInteropRootsInput struct {
	Body interop.RootExecuteInput
}

type executeInteropRootsOutput struct {
	Body interop.RootOperation
}

func (h *handlers) previewInteropRoots(ctx context.Context, in *previewInteropRootsInput) (*previewInteropRootsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.rootsSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewRootSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, rootsProblem(err)
	}
	return &previewInteropRootsOutput{Body: preview}, nil
}

func (h *handlers) executeInteropRoots(ctx context.Context, in *executeInteropRootsInput) (*executeInteropRootsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.rootsSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteRootSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, rootsProblem(err)
	}
	return &executeInteropRootsOutput{Body: op}, nil
}

func interopSyncRootsOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "previewInteropRoots", Method: http.MethodPost, Path: Prefix + "/interop/sync/roots/preview", Summary: "Preview root configuration sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropRoots) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropRoots", Method: http.MethodPost, Path: Prefix + "/interop/sync/roots", Summary: "Execute root configuration sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropRoots) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
