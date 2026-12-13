package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// DelaySyncService is the delay/release profile reconcile capability.
// A service without it answers 503 recovering on these routes instead
// of a fabricated success (ProfilesSyncService precedent).

func delayProblem(err error) error {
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

func (h *handlers) delaySvc() (DelaySyncService, error) {
	svc, ok := h.svc.(DelaySyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropDelayInput struct {
	Body interop.DelayReleasePreviewInput
}

type previewInteropDelayOutput struct {
	Body interop.DelayReleasePreview
}

type executeInteropDelayInput struct {
	Body interop.DelayReleaseExecuteInput
}

type executeInteropDelayOutput struct {
	Body interop.DelayReleaseOperation
}

func (h *handlers) previewInteropDelay(ctx context.Context, in *previewInteropDelayInput) (*previewInteropDelayOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.delaySvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewDelayReleaseSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, delayProblem(err)
	}
	return &previewInteropDelayOutput{Body: preview}, nil
}

func (h *handlers) executeInteropDelay(ctx context.Context, in *executeInteropDelayInput) (*executeInteropDelayOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.delaySvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteDelayReleaseSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, delayProblem(err)
	}
	return &executeInteropDelayOutput{Body: op}, nil
}

func interopSyncDelayOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "previewInteropDelay", Method: http.MethodPost, Path: Prefix + "/interop/sync/delay/preview", Summary: "Preview delay/release profile sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropDelay) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropDelay", Method: http.MethodPost, Path: Prefix + "/interop/sync/delay", Summary: "Execute delay/release profile sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropDelay) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
