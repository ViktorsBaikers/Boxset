package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// RestorePreview is the read-only classification of one candidate copy for
// the stopped restore. It names the copy's own identity only once the copy
// itself was inspected, and it carries no key material and no path: the
// restore itself is the stopped local command, never an HTTP replacement.
type RestorePreview struct {
	State         string `json:"state" enum:"valid,invalid,missing,key_required,platform_unsupported,recovery_required"`
	ID            string `json:"id,omitempty" pattern:"^(?:[0-9a-f]{32}|scheduled-[0-9a-f]{32}|pre-migration-[0-9]+-[0-9]{8}T[0-9]{6}\\.[0-9]{9}Z)$" doc:"The candidate copy's file token; never a path."`
	Class         string `json:"class,omitempty" enum:"manual,scheduled,pre_migration"`
	SHA256        string `json:"sha256,omitempty" pattern:"^[0-9a-f]{64}$"`
	SchemaVersion string `json:"schemaVersion,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	SizeBytes     string `json:"sizeBytes,omitempty" pattern:"^[1-9][0-9]{0,18}$" doc:"Exact byte count as a decimal string."`
	Validation    string `json:"validation,omitempty" enum:"valid,invalid"`
	ReasonCode    string `json:"reasonCode,omitempty" pattern:"^[a-z_]{1,64}$"`
}

// RestorePreviewService is the stopped-restore preview capability. A
// composition without it answers recovering, never a fabricated verdict.
type RestorePreviewService interface {
	RestorePreview(ctx context.Context, token string) (RestorePreview, error)
}

type restorePreviewInput struct {
	Backup string `query:"backup" maxLength:"128" doc:"The candidate copy's token; omitted previews no selection."`
}

type restorePreviewOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         RestorePreview
}

func (h *handlers) getRestorePreview(ctx context.Context, in *restorePreviewInput) (*restorePreviewOutput, error) {
	svc, ok := h.svc.(RestorePreviewService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	preview, err := svc.RestorePreview(ctx, in.Backup)
	if err != nil {
		return nil, backupProblem(err)
	}
	return &restorePreviewOutput{CacheControl: "private, no-cache", Body: preview}, nil
}

func restorePreviewOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getRestorePreview", Method: http.MethodGet, Path: Prefix + "/system/restore-preview", Summary: "Preview one backup copy for the stopped restore; writes nothing", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getRestorePreview) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
	}
}
