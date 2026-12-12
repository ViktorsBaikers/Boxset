package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// VersionSelectionService is the bounded bulk version-patch capability. A
// batch is validated whole before any slot changes, so the browse and bulk
// paths refuse scope reduction exactly like the direct writer.
type VersionSelectionService interface {
	PatchVersions(ctx context.Context, items []library.VersionPatchItem) ([]library.VersionSummary, error)
}

// VersionPatchBatchInput carries the bounded bulk patch items.
type VersionPatchBatchInput struct {
	Body struct {
		Items []library.VersionPatchItem `json:"items" minItems:"1" maxItems:"500"`
	}
}

// VersionPatchBatchOutput is the patched summaries in request order.
type VersionPatchBatchOutput struct {
	Body struct {
		Items []library.VersionSummary `json:"items" nullable:"false"`
	}
}

func (h *handlers) patchVersionsBatch(ctx context.Context, in *VersionPatchBatchInput) (*VersionPatchBatchOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(VersionSelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	items, err := svc.PatchVersions(ctx, in.Body.Items)
	if err != nil {
		return nil, versionsProblem(err)
	}
	if items == nil {
		items = []library.VersionSummary{}
	}
	out := &VersionPatchBatchOutput{}
	out.Body.Items = items
	return out, nil
}

func librarySelectionOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "patchVersionsBatch", Method: http.MethodPost, Path: Prefix + "/versions/patch-batch", Summary: "Patch several version policies as one validated batch", Tags: []string{"versions"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchVersionsBatch) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{
				http.StatusBadRequest:          {"body_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden", "cross_origin_denied"},
				http.StatusNotFound:            {"resource_not_found"},
				http.StatusConflict:            {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"},
				http.StatusUnprocessableEntity: {"validation_failed", "patch_empty"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
	}
}
