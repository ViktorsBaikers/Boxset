// Package modules is the module-switch substrate. This file is the
// participant primitive the household stop consumes: one declared
// module's desired state and revision, with admission refused unless
// the module is enabled. Registry, declaration and transition
// persistence belong to the presets/switches workspace's own slices;
// nothing here pretends to write those rows.
package modules

import (
	"context"
	"database/sql"
	"errors"
	"sync"
)

// State is one module's desired lifecycle state.
type State string

const (
	StateEnabled    State = "enabled"
	StateStopping   State = "stopping"
	StateDisabled   State = "disabled"
	StateRecovering State = "recovering"
)

// ErrDisabled refuses a new ordinary admission while the module is
// not enabled.
var ErrDisabled = errors.New("module_disabled")

// Lifecycle is one module participant: current desired state plus
// the revision each transition bumps. The zero value is not usable;
// construct with NewLifecycle.
type Lifecycle struct {
	mu       sync.Mutex
	state    State
	revision int64
}

// NewLifecycle returns an enabled participant at revision 1.
func NewLifecycle() *Lifecycle {
	return &Lifecycle{state: StateEnabled, revision: 1}
}

// Restore sets state and revision from the durable row loaded on
// install or restart. The caller validates the persisted words;
// Restore itself only adopts them.
func (l *Lifecycle) Restore(state State, revision int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state = state
	l.revision = revision
}

// StateRevision reads the current desired state and revision.
func (l *Lifecycle) StateRevision() (State, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.state, l.revision
}

// Stop moves enabled -> stopping. Already stopping or disabled is a
// no-op at the same revision.
func (l *Lifecycle) Stop() (State, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state == StateEnabled {
		l.state = StateStopping
		l.revision++
	}
	return l.state, l.revision
}

// Disable moves stopping -> disabled. From enabled it stops first,
// so a direct disable still passes through the stopping revision.
func (l *Lifecycle) Disable() (State, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state == StateEnabled {
		l.revision++
	}
	if l.state != StateDisabled {
		l.state = StateDisabled
		l.revision++
	}
	return l.state, l.revision
}

// Enable returns a stopped/disabled module to enabled. Enabling
// grants nothing by itself: callers recheck current authority and
// saved request state before any new effect.
func (l *Lifecycle) Enable() (State, int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != StateEnabled {
		l.state = StateEnabled
		l.revision++
	}
	return l.state, l.revision
}

// CheckAdmission is the caller-transaction admission read: inside
// the caller's transaction it refuses unless the module is enabled.
// The transaction is the caller's own; this read never writes, so
// accepted work already committed in the same transaction order is
// untouched by a later stop.
func (l *Lifecycle) CheckAdmission(_ context.Context, _ *sql.Tx) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != StateEnabled {
		return ErrDisabled
	}
	return nil
}
