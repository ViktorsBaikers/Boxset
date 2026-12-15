package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// Recovery-scope refusals. Stale, changed or unchecked evidence
// grants no new effect; each refusal names why so the operator can
// refresh the horizon instead of replaying the choice.
var (
	ErrRecoveryScopeChanged   = errors.New("recovery scope changed")
	ErrRecoveryScopeStale     = errors.New("recovery horizon stale")
	ErrRecoveryScopeUnchecked = errors.New("recovery scope unchecked")
	ErrRecoveryScopeInvalid   = errors.New("recovery scope invalid")
	ErrRecoveryScopeBusy      = errors.New("recovery scope busy")
	ErrRecoveryScopeNoService = errors.New("recovery scope unavailable")
	ErrRecoveryScopeForbidden = errors.New("recovery scope forbidden")
)

// RecoveryScopeChoice is the operator's dated choice: exactly the
// checked ids read from the horizon at CheckedAt, fenced by the
// restore epoch presented then. Authority never travels in the
// body; the actor comes from the current credential.
type RecoveryScopeChoice struct {
	RequestID    string  `json:"requestId" pattern:"^[0-9a-f]{32}$" doc:"Client-chosen idempotency key for this activation."`
	RestoreEpoch string  `json:"restoreEpoch" pattern:"^[1-9][0-9]{0,18}$" doc:"Restore epoch the horizon was read under, as a decimal string."`
	CheckedAt    int64   `json:"checkedAt" minimum:"1" doc:"Unix instant the horizon was checked."`
	CheckedIDs   []int64 `json:"checkedIds" maxItems:"500" doc:"Exactly the checked item ids from that horizon."`
}

// RecoveryScopeService is the checked-scope activation capability.
// A composition without it answers recovering, never a fabricated
// acceptance.
type RecoveryScopeService interface {
	ChooseRecoveryScope(ctx context.Context, choice RecoveryScopeChoice) (jobs.Job, error)
}

type recoveryScopeInput struct {
	Body RecoveryScopeChoice
}

type recoveryScopeOutput struct {
	Body Job
}

func recoveryScopeProblem(err error) error {
	switch {
	case errors.Is(err, ErrRecoveryScopeForbidden), errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrRecoveryScopeStale):
		return NewProblem(http.StatusConflict, "horizon_stale")
	case errors.Is(err, ErrRecoveryScopeChanged):
		return NewProblem(http.StatusConflict, "scope_changed")
	case errors.Is(err, ErrRecoveryScopeUnchecked):
		return NewProblem(http.StatusUnprocessableEntity, "scope_unchecked")
	case errors.Is(err, ErrRecoveryScopeInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, ErrRecoveryScopeBusy):
		return NewProblem(http.StatusTooManyRequests, "recovery_scope_busy")
	case errors.Is(err, ErrRecoveryScopeNoService), errors.Is(err, jobs.ErrKindNotRunnable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

func (h *handlers) chooseRecoveryScope(ctx context.Context, in *recoveryScopeInput) (*recoveryScopeOutput, error) {
	svc, ok := h.svc.(RecoveryScopeService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if len(in.Body.CheckedIDs) == 0 {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	job, err := svc.ChooseRecoveryScope(ctx, in.Body)
	if err != nil {
		return nil, recoveryScopeProblem(err)
	}
	return &recoveryScopeOutput{Body: jobOf(job)}, nil
}

func recoveryScopeOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "chooseRecoveryScope", Method: http.MethodPost, Path: Prefix + "/system/recovery/scope", Summary: "Activate exactly the dated checked recovery scope; stale, unknown or excluded evidence grants nothing", Tags: []string{"system"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.chooseRecoveryScope) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: map[int][]string{
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"cross_origin_denied", "forbidden"},
				http.StatusConflict:            {"horizon_stale", "scope_changed"},
				http.StatusUnprocessableEntity: {"scope_unchecked", "validation_failed"},
				http.StatusTooManyRequests:     {"recovery_scope_busy"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
	}
}
