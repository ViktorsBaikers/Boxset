package requests

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ViktorsBaikers/Boxset/internal/modules"
)

// ModuleState is the household module's publicly readable state:
// only the lifecycle word and its revision, never request data.
type ModuleState struct {
	State    string `json:"state" enum:"enabled,stopping,disabled"`
	Revision int64  `json:"revision" minimum:"1"`
}

// ErrHouseholdDisabled refuses a new ordinary household admission
// while household scheduling is stopped.
var ErrHouseholdDisabled = errors.New("household_disabled")

// Lifecycle is the household module participant. It wraps the one
// modules participant for the household key and owns no request
// rows: stopping changes admission only, never needs, requests,
// delivery intents or owners.
type Lifecycle struct {
	inner *modules.Lifecycle
}

// NewLifecycle returns an enabled household participant.
func NewLifecycle() *Lifecycle {
	return &Lifecycle{inner: modules.NewLifecycle()}
}

// State reads the current household module state.
func (l *Lifecycle) State() ModuleState {
	state, revision := l.inner.StateRevision()
	return ModuleState{State: string(state), Revision: revision}
}

// StopHousehold moves the household module to stopping, then
// disabled, in one call. Accepted work is not touched.
func (l *Lifecycle) StopHousehold() ModuleState {
	l.inner.Stop()
	state, revision := l.inner.Disable()
	return ModuleState{State: string(state), Revision: revision}
}

// EnableHousehold returns the household module to enabled. It
// revives no demand: every later acceptance still rechecks current
// requester authority and saved need state at use time.
func (l *Lifecycle) EnableHousehold() ModuleState {
	state, revision := l.inner.Enable()
	return ModuleState{State: string(state), Revision: revision}
}

// CheckAdmission is the caller-transaction admission gate for new
// ordinary household work. Inside the caller's transaction it
// refuses with ErrHouseholdDisabled unless the module is enabled;
// an acceptance whose transaction already checked admission keeps
// its committed outcome, and a stop after it changes nothing.
func (l *Lifecycle) CheckAdmission(ctx context.Context, tx *sql.Tx) error {
	if err := l.inner.CheckAdmission(ctx, tx); err != nil {
		return ErrHouseholdDisabled
	}
	return nil
}

// Admitted reports whether a new ordinary admission would pass now.
func (l *Lifecycle) Admitted() bool {
	return l.State().State == string(modules.StateEnabled)
}

// ReconcileSaved is the saved-state reconciliation read used at
// restart/recovery: it reports current module state against the
// saved request rows without granting, renewing or resuming
// anything. Recovery scope itself stays owned by GetHouseholdRecovery.
func (l *Lifecycle) ReconcileSaved(ctx context.Context, tx *sql.Tx) (ModuleState, error) {
	var latest int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM household_request`).Scan(&latest); err != nil {
		return ModuleState{}, err
	}
	return l.State(), nil
}
