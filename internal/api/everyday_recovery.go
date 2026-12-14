package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayCorrectionService is the supported path/root correction
// capability. A composition that does not attach it refuses with
// recovering, never an invented success.
type EverydayCorrectionService interface {
	CorrectEveryday(ctx context.Context, actor auth.Actor, req library.EverydayCorrectionRequest) (library.EverydayCorrectionResult, error)
	EverydayCorrection(ctx context.Context, actor auth.Actor, namespace string, operationID, correctionID int64) (library.EverydayCorrectionInspection, error)
}

type CorrectEverydayInput struct {
	Body library.EverydayCorrectionRequest
}

type CorrectEverydayOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayCorrectionResult
}

type EverydayCorrectionInput struct {
	ID                 int64  `path:"id" minimum:"1"`
	OperationNamespace string `query:"operationNamespace" minLength:"1" maxLength:"128"`
	CorrectionID       int64  `query:"correctionId,omitempty" minimum:"0" default:"0"`
}

type EverydayCorrectionOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayCorrectionInspection
}

func everydayCorrectionProblem(err error) error {
	switch {
	case errors.Is(err, library.ErrEverydayUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "unsupported_action")
	case errors.Is(err, library.ErrEverydayCorrectionNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, library.ErrEverydayConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	default:
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
}

func (h *handlers) correctEverydayWork(ctx context.Context, in *CorrectEverydayInput) (*CorrectEverydayOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayCorrectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.CorrectEveryday(ctx, actor, in.Body)
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &CorrectEverydayOutput{CacheControl: "no-store", Body: out}, nil
}

func (h *handlers) getEverydayCorrection(ctx context.Context, in *EverydayCorrectionInput) (*EverydayCorrectionOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayCorrectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydayCorrection(ctx, actor, in.OperationNamespace, in.ID, in.CorrectionID)
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &EverydayCorrectionOutput{CacheControl: "no-store", Body: out}, nil
}

// everydayRecoveryOperations registers the two correction routes:
// POST charges one bounded affected-only attempt; GET inspects the
// last committed attempt(s) for the exact operation before any command.
func everydayRecoveryOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "correctEverydayWork", Method: http.MethodPost, Path: Prefix + "/activity/corrections", Summary: "Charge one supported affected-only root recheck", Tags: []string{"activity"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.correctEverydayWork) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
		{
			op:       huma.Operation{OperationID: "getCorrection", Method: http.MethodGet, Path: Prefix + "/activity/corrections/{id}", Summary: "Inspect committed recovery attempts for one operation", Tags: []string{"activity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getEverydayCorrection) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: errs,
		},
	}
}
