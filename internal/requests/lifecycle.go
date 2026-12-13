package requests

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/modules"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// householdModuleKey is the one durable module-state row key.
const householdModuleKey = "household"

// ModuleState is the household module's publicly readable state:
// only the lifecycle word and its revision, never request data.
type ModuleState struct {
	State    string `json:"state" enum:"enabled,stopping,disabled"`
	Revision int64  `json:"revision" minimum:"1"`
}

// ErrHouseholdDisabled refuses a new ordinary household admission
// while household scheduling is stopped.
var ErrHouseholdDisabled = errors.New("household_disabled")

// ErrHouseholdStateConflict reports a lost revision compare-and-swap:
// the durable row moved under this participant, which reloads the
// row state before returning the error.
var ErrHouseholdStateConflict = errors.New("household_module_state_conflict")

// Lifecycle is the household module participant. It wraps the one
// modules participant for the household key and owns no request
// rows: stopping changes admission only, never needs, requests,
// delivery intents or owners.
//
// A durable Lifecycle (NewDurableLifecycle) mirrors one
// household_module_state row: Install loads it, each transition
// compare-and-swaps it on revision inside a transaction, and the
// in-memory state is the fast path CheckAdmission reads. A plain
// Lifecycle stays purely in-memory, as before persistence existed.
type Lifecycle struct {
	inner *modules.Lifecycle
	db    *store.DB
	now   func() time.Time
}

// NewLifecycle returns an enabled household participant held only
// in memory. It exists for callers built without a store; it does
// not survive a restart.
func NewLifecycle() *Lifecycle {
	return &Lifecycle{inner: modules.NewLifecycle(), now: time.Now}
}

// NewDurableLifecycle returns a participant backed by the durable
// household_module_state row in db. The constructor does no I/O:
// call Install once before trusting State, so a restart-shaped new
// Lifecycle loads the saved state instead of resetting to enabled.
func NewDurableLifecycle(db *store.DB) *Lifecycle {
	return &Lifecycle{inner: modules.NewLifecycle(), db: db, now: time.Now}
}

// Install loads the durable household module row into memory. A
// missing row is seeded enabled at revision 1 (the migration seeds
// it too, so this only covers a store that predates the seed). A
// purely in-memory Lifecycle has nothing to load.
func (l *Lifecycle) Install(ctx context.Context) error {
	if l.db == nil {
		return nil
	}
	var row storedb.HouseholdModuleState
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		row, err = storedb.New(tx).GetHouseholdModuleState(ctx, householdModuleKey)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		seedErr := l.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := storedb.New(tx).InsertHouseholdModuleState(ctx, storedb.InsertHouseholdModuleStateParams{
				ModuleKey: householdModuleKey,
				State:     string(modules.StateEnabled),
				Revision:  1,
				UpdatedAt: l.now().Unix(),
			})
			return err
		})
		if seedErr != nil && !errors.Is(seedErr, sql.ErrNoRows) {
			// A racing install may have seeded first; reload below
			// decides. Any other failure still surfaces there.
			_ = seedErr
		}
		err = l.db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			row, err = storedb.New(tx).GetHouseholdModuleState(ctx, householdModuleKey)
			return err
		})
	}
	if err != nil {
		return err
	}
	_, err = l.adopt(row)
	return err
}

// adopt validates a durable row and mirrors it into memory.
func (l *Lifecycle) adopt(row storedb.HouseholdModuleState) (ModuleState, error) {
	switch modules.State(row.State) {
	case modules.StateEnabled, modules.StateStopping, modules.StateDisabled:
	default:
		return ModuleState{}, fmt.Errorf("household module state %q: %w", row.State, ErrHouseholdStateConflict)
	}
	if row.Revision < 1 {
		return ModuleState{}, fmt.Errorf("household module revision %d: %w", row.Revision, ErrHouseholdStateConflict)
	}
	l.inner.Restore(modules.State(row.State), row.Revision)
	return ModuleState{State: row.State, Revision: row.Revision}, nil
}

// loadTx reads the durable row inside tx and mirrors it.
func (l *Lifecycle) loadTx(ctx context.Context, tx *sql.Tx) (ModuleState, error) {
	row, err := storedb.New(tx).GetHouseholdModuleState(ctx, householdModuleKey)
	if err != nil {
		return ModuleState{}, err
	}
	return l.adopt(row)
}

// State reads the current household module state.
func (l *Lifecycle) State() ModuleState {
	state, revision := l.inner.StateRevision()
	return ModuleState{State: string(state), Revision: revision}
}

// StopHousehold moves the household module to stopping, then
// disabled, in one call. Accepted work is not touched. On a durable
// Lifecycle the transition persists in its own transaction first;
// a failed persist leaves the prior state readable here.
func (l *Lifecycle) StopHousehold() ModuleState {
	if l.db == nil {
		l.inner.Stop()
		state, revision := l.inner.Disable()
		return ModuleState{State: string(state), Revision: revision}
	}
	_, _ = l.StopHouseholdTx(context.Background(), nil, 0)
	return l.State()
}

// EnableHousehold returns the household module to enabled. It
// revives no demand: every later acceptance still rechecks current
// requester authority and saved need state at use time.
func (l *Lifecycle) EnableHousehold() ModuleState {
	if l.db == nil {
		state, revision := l.inner.Enable()
		return ModuleState{State: string(state), Revision: revision}
	}
	_, _ = l.EnableHouseholdTx(context.Background(), nil, 0)
	return l.State()
}

// StopHouseholdTx persists the stop inside the caller's transaction
// (actorID 0 records a system transition), compare-and-swapped on
// the in-memory revision. A nil tx on a durable Lifecycle runs in
// its own store transaction, which is how the transaction-less
// StopHousehold reaches it.
func (l *Lifecycle) StopHouseholdTx(ctx context.Context, tx *sql.Tx, actorID int64) (ModuleState, error) {
	if l.db == nil {
		l.inner.Stop()
		state, revision := l.inner.Disable()
		return ModuleState{State: string(state), Revision: revision}, nil
	}
	return l.applyTx(ctx, tx, modules.StateDisabled, actorID)
}

// EnableHouseholdTx persists the enable inside the caller's
// transaction; see StopHouseholdTx.
func (l *Lifecycle) EnableHouseholdTx(ctx context.Context, tx *sql.Tx, actorID int64) (ModuleState, error) {
	if l.db == nil {
		state, revision := l.inner.Enable()
		return ModuleState{State: string(state), Revision: revision}, nil
	}
	return l.applyTx(ctx, tx, modules.StateEnabled, actorID)
}

// applyTx compare-and-swaps the durable row to next. Stopping is a
// passed-through revision: enabled -> disabled lands two revisions
// later, stopping -> disabled one. On a lost CAS the durable row is
// reloaded and mirrored before ErrHouseholdStateConflict returns.
func (l *Lifecycle) applyTx(ctx context.Context, tx *sql.Tx, next modules.State, actorID int64) (ModuleState, error) {
	current := l.State()
	var updatedBy sql.NullInt64
	if actorID > 0 {
		updatedBy = sql.NullInt64{Int64: actorID, Valid: true}
	}
	update := func(tx *sql.Tx) (ModuleState, error) {
		row0, err := storedb.New(tx).GetHouseholdModuleState(ctx, householdModuleKey)
		if err != nil {
			return current, err
		}
		loaded, err := l.adopt(row0)
		if err != nil {
			return current, err
		}
		if loaded.Revision != current.Revision {
			return loaded, ErrHouseholdStateConflict
		}
		if loaded.State == string(next) {
			return loaded, nil
		}
		newRevision := loaded.Revision + 1
		if next == modules.StateDisabled && loaded.State == string(modules.StateEnabled) {
			newRevision++
		}
		row, err := storedb.New(tx).UpdateHouseholdModuleState(ctx, storedb.UpdateHouseholdModuleStateParams{
			State:            string(next),
			Revision:         newRevision,
			UpdatedAt:        l.now().Unix(),
			UpdatedBy:        updatedBy,
			ModuleKey:        householdModuleKey,
			ExpectedRevision: loaded.Revision,
		})
		if errors.Is(err, sql.ErrNoRows) {
			loaded, loadErr := l.loadTx(ctx, tx)
			if loadErr != nil {
				return current, loadErr
			}
			return loaded, ErrHouseholdStateConflict
		}
		if err != nil {
			return current, err
		}
		l.inner.Restore(next, row.Revision)
		return ModuleState{State: row.State, Revision: row.Revision}, nil
	}
	if tx != nil {
		return update(tx)
	}
	var out ModuleState
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = update(tx)
		return err
	})
	if err != nil {
		if errors.Is(err, ErrHouseholdStateConflict) {
			return l.State(), err
		}
		return current, err
	}
	return out, nil
}

// CheckAdmission is the caller-transaction admission gate for new
// ordinary household work. Inside the caller's transaction it
// refuses with ErrHouseholdDisabled unless the module is enabled;
// an acceptance whose transaction already checked admission keeps
// its committed outcome, and a stop after it changes nothing. On a
// durable Lifecycle the in-memory mirror is the fast path: it is
// refreshed on Install, on every persisted transition, and on a
// lost CAS.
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
// On a durable Lifecycle it reloads the durable row inside tx, so a
// restarted participant reports the saved state, not a reset.
func (l *Lifecycle) ReconcileSaved(ctx context.Context, tx *sql.Tx) (ModuleState, error) {
	if l.db != nil {
		return l.loadTx(ctx, tx)
	}
	var latest int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision),0) FROM household_request`).Scan(&latest); err != nil {
		return ModuleState{}, err
	}
	return l.State(), nil
}
