package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayTransferService is the transfer/cleanup reconciliation
// capability. A composition that does not attach it refuses with
// recovering, never an invented success.
type EverydayTransferService interface {
	CorrectEverydayTransfer(ctx context.Context, actor auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error)
}

type CorrectEverydayTransferInput struct {
	Body library.EverydayCorrectionRequest
}

type CorrectEverydayTransferOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayCorrectionResult
}

func (h *handlers) correctEverydayTransfer(ctx context.Context, in *CorrectEverydayTransferInput) (*CorrectEverydayTransferOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayTransferService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.CorrectEverydayTransfer(ctx, actor, in.Body)
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &CorrectEverydayTransferOutput{CacheControl: "no-store", Body: out}, nil
}

// everydayTransferOperations registers the transfer/cleanup
// reconciliation charge under the corrections resource: POST charges
// one bounded observation-only attempt; it never sends a removal.
func everydayTransferOperations(h *handlers) []operation {
	errs := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url", "body_invalid", "query_invalid"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"resource_not_found"},
		http.StatusConflict:            {"revision_conflict"},
		http.StatusUnprocessableEntity: {"unsupported_action", "validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "correctEverydayTransfer", Method: http.MethodPost, Path: Prefix + "/activity/corrections/transfer", Summary: "Charge one observation-only transfer or cleanup reconciliation", Tags: []string{"activity"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.correctEverydayTransfer) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
	}
}
