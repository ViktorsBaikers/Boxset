package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// ProfilesSyncService is the quality-profile reconcile capability. A
// service without it answers 503 recovering on these routes instead of
// a fabricated success (TagsSyncService precedent).

func profilesProblem(err error) error {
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

func (h *handlers) profilesSvc() (ProfilesSyncService, error) {
	svc, ok := h.svc.(ProfilesSyncService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropProfilesInput struct {
	Body interop.ProfilesPreviewInput
}

type previewInteropProfilesOutput struct {
	Body interop.ProfilesPreview
}

type executeInteropProfilesInput struct {
	Body interop.ProfilesExecuteInput
}

type executeInteropProfilesOutput struct {
	Body interop.ProfilesOperation
}

func (h *handlers) previewInteropProfiles(ctx context.Context, in *previewInteropProfilesInput) (*previewInteropProfilesOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.profilesSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewProfilesSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, profilesProblem(err)
	}
	return &previewInteropProfilesOutput{Body: preview}, nil
}

func (h *handlers) executeInteropProfiles(ctx context.Context, in *executeInteropProfilesInput) (*executeInteropProfilesOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.profilesSvc()
	if err != nil {
		return nil, err
	}
	op, err := svc.InteropExecuteProfilesSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, profilesProblem(err)
	}
	return &executeInteropProfilesOutput{Body: op}, nil
}

func interopSyncProfilesOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "previewInteropProfiles", Method: http.MethodPost, Path: Prefix + "/interop/sync/profiles/preview", Summary: "Preview quality profile sync", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropProfiles) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "executeInteropProfiles", Method: http.MethodPost, Path: Prefix + "/interop/sync/profiles", Summary: "Execute quality profile sync", Tags: []string{"interop"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.executeInteropProfiles) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
