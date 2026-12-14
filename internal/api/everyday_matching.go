package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayMatchingService is the evidence-corrected matching/probe
// retry capability. A composition that does not attach it refuses
// with recovering, never an invented success.
type EverydayMatchingService interface {
	CorrectEverydayMatching(ctx context.Context, actor auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error)
}

type CorrectEverydayMatchingInput struct {
	Body library.EverydayCorrectionRequest
}

type CorrectEverydayMatchingOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayCorrectionResult
}

func (h *handlers) correctEverydayMatching(ctx context.Context, in *CorrectEverydayMatchingInput) (*CorrectEverydayMatchingOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayMatchingService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.CorrectEverydayMatching(ctx, actor, in.Body)
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &CorrectEverydayMatchingOutput{CacheControl: "no-store", Body: out}, nil
}

// everydayMatchingOperations registers the matching/probe retry
// charge under the corrections resource: POST charges one bounded
// affected-only attempt; inspection stays on the shared GET above.
func everydayMatchingOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "correctEverydayMatching", Method: http.MethodPost, Path: Prefix + "/activity/corrections/matching", Summary: "Charge one evidence-corrected matching or probe retry", Tags: []string{"activity"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.correctEverydayMatching) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
	}
}
