package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// The declared-manager operations: sealed preview, bounded reassignment and
// sync-config patch. Handlers decide only transport shape and route right;
// the domain service rechecks authority inside its write transactions and
// expects the optional ManagerService capability (ProfileService precedent).

func managerProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, interop.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, interop.ErrConflict):
		return NewProblem(http.StatusConflict, "manager_conflict")
	case errors.Is(err, interop.ErrInvalid):
		return NewProblem(http.StatusBadRequest, "body_invalid")
	}
	return interopProblem(err)
}

func (h *handlers) managerSvc() (ManagerService, error) {
	svc, ok := h.svc.(ManagerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

type previewInteropSyncInput struct {
	Body interop.SyncInput
}

type previewInteropSyncOutput struct {
	Body interop.SyncPreview
}

type reassignInteropManagerInput struct {
	ID   string `path:"id"`
	Body interop.ManagerReassignment
}

type reassignInteropManagerOutput struct {
	Body interop.ManagerScope
}

type patchInteropSyncConfigInput struct {
	ID   string `path:"id"`
	Body interop.SyncConfigPatch
}

type patchInteropSyncConfigOutput struct {
	Body interop.ManagerScope
}

func (h *handlers) previewInteropSync(ctx context.Context, in *previewInteropSyncInput) (*previewInteropSyncOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.managerSvc()
	if err != nil {
		return nil, err
	}
	preview, err := svc.InteropPreviewSync(ctx, actorFrom(ctx), in.Body)
	if err != nil {
		return nil, managerProblem(err)
	}
	return &previewInteropSyncOutput{Body: preview}, nil
}

func (h *handlers) reassignInteropManager(ctx context.Context, in *reassignInteropManagerInput) (*reassignInteropManagerOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.managerSvc()
	if err != nil {
		return nil, err
	}
	body := in.Body
	if body.ScopeID == nil && in.ID != "" && in.ID != "new" {
		id := in.ID
		body.ScopeID = &id
	} else if body.ScopeID != nil && in.ID != "" && in.ID != "new" && *body.ScopeID != in.ID {
		return nil, NewProblem(http.StatusBadRequest, "body_invalid")
	}
	scope, err := svc.InteropReassignManager(ctx, actorFrom(ctx), body)
	if err != nil {
		return nil, managerProblem(err)
	}
	return &reassignInteropManagerOutput{Body: scope}, nil
}

func (h *handlers) patchInteropSyncConfig(ctx context.Context, in *patchInteropSyncConfigInput) (*patchInteropSyncConfigOutput, error) {
	if _, err := interopActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.managerSvc()
	if err != nil {
		return nil, err
	}
	scope, err := svc.InteropSyncConfig(ctx, actorFrom(ctx), in.ID, in.Body)
	if err != nil {
		return nil, managerProblem(err)
	}
	return &patchInteropSyncConfigOutput{Body: scope}, nil
}

func actorFrom(ctx context.Context) auth.Actor {
	actor, _ := auth.ActorFrom(ctx)
	return actor
}

func interopManagerOperations(h *handlers) []operation {
	base := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "query_invalid"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden"},
		http.StatusNotFound:              {"resource_not_found"},
		http.StatusConflict:              {"manager_conflict", "revision_conflict", "preview_stale"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"validation_failed"},
		http.StatusServiceUnavailable:    {"recovering", "draining"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "previewInteropSync", Method: http.MethodPost, Path: Prefix + "/interop/sync/preview", Summary: "Preview manager assignment", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropSync) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "reassignInteropManager", Method: http.MethodPost, Path: Prefix + "/interop/managers/{id}/reassign", Summary: "Assign or reassign a declared manager scope", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.reassignInteropManager) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "patchInteropSyncConfig", Method: http.MethodPatch, Path: Prefix + "/interop/sync/{id}", Summary: "Patch sync mode and managed fields", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchInteropSyncConfig) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: base,
		},
	}
}
