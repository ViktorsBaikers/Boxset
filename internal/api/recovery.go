package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// ScopedRecovery is the truthful scoped-recovery projection. ReadReady
// says safe reads are served; OverallReady additionally says no affected
// work is unresolved, so a restart with genuine divergence never claims
// recovery complete. Groups and counts are private detail: only an
// administrator's read carries them, a member's safe view omits the field
// entirely and leaks no count, namespace or operation identity.
type ScopedRecovery struct {
	State          string          `json:"state" enum:"starting,recovering,ready,draining"`
	ReadReady      bool            `json:"readReady"`
	OverallReady   bool            `json:"overallReady"`
	ReviewRequired bool            `json:"reviewRequired"`
	Groups         []RecoveryGroup `json:"groups,omitempty"`
}

// RecoveryGroup is one grouped genuine divergence: every unresolved
// attempt of one blocker kind in one state, with its owner's next action.
type RecoveryGroup struct {
	BlockerKind string `json:"blockerKind" enum:"identity,selection,probe,root,permission,space,corrupt,incomplete,encrypted,unsupported,non_media"`
	State       string `json:"state" enum:"reserved,running,unknown,failed,review"`
	NextAction  string `json:"nextAction" enum:"retry_affected,reconciling,review"`
	Count       int64  `json:"count" minimum:"1"`
}

// Horizon is the dated checked/excluded/unknown partition of the
// household recovery scope, checked at CheckedAt against current-world
// evidence by the actual reader. Unknown work is retained for review:
// it is never presented as checked and never grants a new effect.
type Horizon struct {
	RestoreEpoch int64          `json:"restoreEpoch" minimum:"1"`
	Mode         string         `json:"mode" enum:"current,historical"`
	CheckedAt    int64          `json:"checkedAt"`
	Checked      []RecoveryItem `json:"checked" maxItems:"500" nullable:"false"`
	Excluded     []RecoveryItem `json:"excluded" maxItems:"500" nullable:"false"`
	Unknown      []RecoveryItem `json:"unknown" maxItems:"500" nullable:"false"`
}

// ScopedRecoveryService is the scoped-recovery capability. A composition
// without it answers recovering, never a fabricated ready state.
type ScopedRecoveryService interface {
	ScopedRecovery(ctx context.Context) (ScopedRecovery, error)
}

// HistoricalHorizonService is the dated horizon capability. A
// composition without it answers recovering, never a fabricated
// partition.
type HistoricalHorizonService interface {
	HistoricalHorizon(ctx context.Context, limit int64) (Horizon, error)
}

type horizonInput struct {
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
}

type horizonOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         Horizon
}

func (h *handlers) getHistoricalHorizon(ctx context.Context, in *horizonInput) (*horizonOutput, error) {
	svc, ok := h.svc.(HistoricalHorizonService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	horizon, err := svc.HistoricalHorizon(ctx, in.Limit)
	if err != nil {
		return nil, backupProblem(err)
	}
	return &horizonOutput{CacheControl: "private, no-cache", Body: horizon}, nil
}

type scopedRecoveryOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         ScopedRecovery
}

func (h *handlers) getScopedRecovery(ctx context.Context, _ *struct{}) (*scopedRecoveryOutput, error) {
	svc, ok := h.svc.(ScopedRecoveryService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	recovery, err := svc.ScopedRecovery(ctx)
	if err != nil {
		return nil, backupProblem(err)
	}
	return &scopedRecoveryOutput{CacheControl: "private, no-cache", Body: recovery}, nil
}

func scopedRecoveryOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getScopedRecovery", Method: http.MethodGet, Path: Prefix + "/system/recovery", Summary: "Read scoped recovery readiness; private groups only for administrators", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getScopedRecovery) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
		{
			op:       huma.Operation{OperationID: "getHistoricalHorizon", Method: http.MethodGet, Path: Prefix + "/system/recovery/horizon", Summary: "Read the dated recovery horizon; administrators only", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getHistoricalHorizon) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: readErrors,
		},
	}
}
