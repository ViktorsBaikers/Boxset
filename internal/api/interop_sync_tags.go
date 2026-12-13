package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// TagsSyncService is the tag reconcile capability. A service without it
// answers 503 recovering on these routes instead of a fabricated success
// (MembershipSyncService precedent).

func tagsProblem(err error) error {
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

func (h *handlers) tagsSvc() (TagsSyncService, error) {
	svc, ok := h.svc.(TagsSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropTagsInput struct {
	Body interop.TagsPreviewInput
}

type previewInteropTagsOutput struct {
	Body interop.TagsPreview
}

type executeInteropTagsInput struct {
	Body interop.TagsExecuteInput
}

type executeInteropTagsOutput struct {
	Body interop.TagsOperation
}

func (h *handlers) previewInteropTags(ctx context.Context, in *previewInteropTagsInput) (*previewInteropTagsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.tagsSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewTagsSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, tagsProblem(err)
	}
	return &previewInteropTagsOutput{Body: preview}, nil
}

func (h *handlers) executeInteropTags(ctx context.Context, in *executeInteropTagsInput) (*executeInteropTagsOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.tagsSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteTagsSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, tagsProblem(err)
	}
	return &executeInteropTagsOutput{Body: op}, nil
}

func interopSyncTagsOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "previewInteropTags", Method: http.MethodPost, Path: Prefix + "/interop/sync/tags/preview", Summary: "Preview tag sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropTags) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropTags", Method: http.MethodPost, Path: Prefix + "/interop/sync/tags", Summary: "Execute tag sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropTags) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
