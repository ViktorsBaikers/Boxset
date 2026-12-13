package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

// HouseholdRecoveryService is the household-recovery capability. As with
// symptoms, the handler asserts it optionally so doubles that
// predate recovery keep satisfying the smaller surface.
type HouseholdRecoveryService interface {
	GetHouseholdRecovery(context.Context, auth.Actor, int64) (requests.RecoveryScope, error)
	ChooseHouseholdRecovery(context.Context, auth.Actor, requests.RecoveryChoice) (requests.RecoveryScope, error)
}

func recoveryOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "getHouseholdRecovery", Method: http.MethodGet, Path: Prefix + "/system/household-recovery", Summary: "Read the dated household recovery scope", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getHouseholdRecovery) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "chooseHouseholdRecovery", Method: http.MethodPost, Path: Prefix + "/system/household-recovery/choice", Summary: "Choose the dated household recovery scope", Tags: []string{"system"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.chooseHouseholdRecovery) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"recovery_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
	}
}

// RecoveryItem is one dated request in a recovery bucket. Bucket is
// server-derived: checked, excluded or unknown.
type RecoveryItem struct {
	ID        int64  `json:"id"`
	TitleID   int64  `json:"titleId"`
	Status    string `json:"status"`
	Reason    string `json:"reasonCode"`
	Bucket    string `json:"bucket" enum:"checked,excluded,unknown"`
	CreatedAt int64  `json:"createdAt"`
	UpdatedAt int64  `json:"updatedAt"`
}

// RecoveryScope is the dated partition fenced by the restore epoch
// the caller read. Mode is current for an ordinary restart and
// historical after a restore advanced the epoch.
type RecoveryScope struct {
	RestoreEpoch int64          `json:"restoreEpoch" minimum:"1"`
	Mode         string         `json:"mode" enum:"current,historical"`
	Checked      []RecoveryItem `json:"checked" maxItems:"500" nullable:"false"`
	Excluded     []RecoveryItem `json:"excluded" maxItems:"500" nullable:"false"`
	Unknown      []RecoveryItem `json:"unknown" maxItems:"500" nullable:"false"`
}

type RecoveryChoiceBody struct {
	RestoreEpoch int64   `json:"restoreEpoch" minimum:"1"`
	CheckedIDs   []int64 `json:"checkedIds" maxItems:"500"`
	ExcludedIDs  []int64 `json:"excludedIds" maxItems:"500"`
	UnknownIDs   []int64 `json:"unknownIds" maxItems:"500"`
}

type RecoveryGetInput struct {
	Limit int64 `query:"limit" default:"50" minimum:"1" maximum:"500"`
}
type RecoveryGetOutput struct{ Body RecoveryScope }

type RecoveryChoiceInput struct{ Body RecoveryChoiceBody }
type RecoveryChoiceOutput struct{ Body RecoveryScope }

func recoveryItemOf(i requests.RecoveryItem) RecoveryItem {
	return RecoveryItem{
		ID: i.ID, TitleID: i.TitleID, Status: i.Status, Reason: i.Reason,
		Bucket: i.Bucket, CreatedAt: i.CreatedAt.Unix(), UpdatedAt: i.UpdatedAt.Unix(),
	}
}

func recoveryScopeOf(s requests.RecoveryScope) RecoveryScope {
	out := RecoveryScope{
		RestoreEpoch: s.RestoreEpoch, Mode: s.Mode,
		Checked: []RecoveryItem{}, Excluded: []RecoveryItem{}, Unknown: []RecoveryItem{},
	}
	for _, i := range s.Checked {
		out.Checked = append(out.Checked, recoveryItemOf(i))
	}
	for _, i := range s.Excluded {
		out.Excluded = append(out.Excluded, recoveryItemOf(i))
	}
	for _, i := range s.Unknown {
		out.Unknown = append(out.Unknown, recoveryItemOf(i))
	}
	return out
}

func (h *handlers) recoverySvc() (HouseholdRecoveryService, error) {
	svc, ok := h.svc.(HouseholdRecoveryService)
	if !ok {
		return nil, NewProblem(503, "recovering")
	}
	return svc, nil
}

func recoveryProblem(err error) error {
	switch {
	case errors.Is(err, requests.ErrRecoveryConflict):
		return NewProblem(409, "recovery_conflict")
	case errors.Is(err, requests.ErrRecoveryInvalid):
		return NewProblem(422, "validation_failed")
	}
	return requestProblem(err)
}

func (h *handlers) recoveryActor(ctx context.Context) (auth.Actor, HouseholdRecoveryService, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Actor{}, nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightSystemRecover) {
		return auth.Actor{}, nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.recoverySvc()
	if err != nil {
		return auth.Actor{}, nil, err
	}
	return actor, svc, nil
}

func (h *handlers) getHouseholdRecovery(ctx context.Context, in *RecoveryGetInput) (*RecoveryGetOutput, error) {
	actor, svc, err := h.recoveryActor(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := svc.GetHouseholdRecovery(ctx, actor, in.Limit)
	if err != nil {
		return nil, recoveryProblem(err)
	}
	return &RecoveryGetOutput{Body: recoveryScopeOf(scope)}, nil
}

func (h *handlers) chooseHouseholdRecovery(ctx context.Context, in *RecoveryChoiceInput) (*RecoveryChoiceOutput, error) {
	actor, svc, err := h.recoveryActor(ctx)
	if err != nil {
		return nil, err
	}
	scope, err := svc.ChooseHouseholdRecovery(ctx, actor, requests.RecoveryChoice{
		RestoreEpoch: in.Body.RestoreEpoch,
		CheckedIDs:   in.Body.CheckedIDs,
		ExcludedIDs:  in.Body.ExcludedIDs,
		UnknownIDs:   in.Body.UnknownIDs,
	})
	if err != nil {
		return nil, recoveryProblem(err)
	}
	return &RecoveryChoiceOutput{Body: recoveryScopeOf(scope)}, nil
}
