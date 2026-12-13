package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// FormatsSyncService is the custom-format reconcile capability.
// A service without it answers 503 recovering on these routes instead
// of a fabricated success (DelaySyncService precedent).

func formatsProblem(err error) error {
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

func (h *handlers) formatsSvc() (FormatsSyncService, error) {
	svc, ok := h.svc.(FormatsSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropFormatsInput struct {
	Body interop.FormatsPreviewInput
}

type previewInteropFormatsOutput struct {
	Body interop.FormatsPreview
}

type executeInteropFormatsInput struct {
	Body interop.FormatsExecuteInput
}

type executeInteropFormatsOutput struct {
	Body interop.FormatsOperation
}

func (h *handlers) previewInteropFormats(ctx context.Context, in *previewInteropFormatsInput) (*previewInteropFormatsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.formatsSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewFormatsSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, formatsProblem(err)
	}
	return &previewInteropFormatsOutput{Body: preview}, nil
}

func (h *handlers) executeInteropFormats(ctx context.Context, in *executeInteropFormatsInput) (*executeInteropFormatsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.formatsSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteFormatsSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, formatsProblem(err)
	}
	return &executeInteropFormatsOutput{Body: op}, nil
}

func interopSyncFormatsOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "previewInteropFormats", Method: http.MethodPost, Path: Prefix + "/interop/sync/formats/preview", Summary: "Preview custom format sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropFormats) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropFormats", Method: http.MethodPost, Path: Prefix + "/interop/sync/formats", Summary: "Execute custom format sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropFormats) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
