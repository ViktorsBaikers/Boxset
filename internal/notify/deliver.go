package notify

import (
	"context"
	"sync"
)

// Committer atomically retains one intent before it may be published.
// The dispatcher calls it before any send; a failed commit retains and
// sends nothing.
type Committer interface {
	CommitIntent(ctx context.Context, intent Intent) error
}

// Sender performs one delivery attempt through the shared bounded
// client. The returned outcome must distinguish a definite refusal
// (OutcomeFailed) from an uncertain effect (OutcomeUnknown); a non-nil
// error is treated as unknown.
type Sender interface {
	Send(ctx context.Context, intent Intent, attempt int) (string, error)
}

// Dispatcher delivers accepted intents independently per destination
// with bounded attempts. Disable is a fence: new claims stop, accepted
// effects finish. The zero value is not usable; build with NewDispatcher.
type Dispatcher struct {
	committer   Committer
	sender      Sender
	reconciler  Reconciler
	maxAttempts int

	mu           sync.Mutex
	attempts     []*Attempt
	byIdentity   map[string]*Attempt
	disabled     map[int64]bool
	disabledList []int64
}

// NewDispatcher builds a dispatcher over its commit, send and reconcile
// seams. Reconcile may be nil when no unknown-resolution probe exists;
// unknown attempts then stay visible until one is configured.
func NewDispatcher(committer Committer, sender Sender, reconciler Reconciler, maxAttempts int) (*Dispatcher, error) {
	if committer == nil || sender == nil {
		return nil, errInvalid("missing_delivery_seam")
	}
	if maxAttempts < 1 || maxAttempts > MaxAttempts {
		return nil, errInvalid("bad_max_attempts")
	}
	return &Dispatcher{
		committer: committer, sender: sender, reconciler: reconciler,
		maxAttempts: maxAttempts,
		byIdentity:  map[string]*Attempt{},
		disabled:    map[int64]bool{},
	}, nil
}

// Accept commits one intent, then publishes it: a first delivery attempt
// runs immediately unless the destination is disabled, in which case the
// committed intent is retained pending. A replayed identity returns the
// existing attempt without recommitting or resending.
func (d *Dispatcher) Accept(ctx context.Context, intent Intent) (Attempt, error) {
	if err := intent.validate(); err != nil {
		return Attempt{}, err
	}
	d.mu.Lock()
	if existing, ok := d.byIdentity[intent.Identity]; ok {
		got := *existing
		d.mu.Unlock()
		return got, nil
	}
	if err := d.committer.CommitIntent(ctx, intent); err != nil {
		d.mu.Unlock()
		return Attempt{}, err
	}
	rec := &Attempt{Intent: intent, State: StatePending}
	d.attempts = append(d.attempts, rec)
	d.byIdentity[intent.Identity] = rec
	disabled := d.disabled[intent.Message.Destination.ID]
	got := *rec
	d.mu.Unlock()

	if disabled {
		return got, nil
	}
	return d.dispatch(ctx, intent.Identity)
}

// Retry makes one dispatch pass over every pending attempt. Each
// destination progresses independently: one destination's failure or
// disable fence never stops another's attempt. Unknown and exhausted
// attempts are never redispatched here.
func (d *Dispatcher) Retry(ctx context.Context) ([]Attempt, error) {
	d.mu.Lock()
	var pending []string
	for _, rec := range d.attempts {
		if rec.State == StatePending {
			pending = append(pending, rec.Intent.Identity)
		}
	}
	d.mu.Unlock()

	var out []Attempt
	for _, identity := range pending {
		got, err := d.dispatch(ctx, identity)
		if err != nil {
			return out, err
		}
		out = append(out, got)
	}
	return out, nil
}

// dispatch claims one pending attempt atomically, sends outside the
// lock, then records the outcome against that claim. A claim that is no
// longer pending — in-flight, disabled, unknown or exhausted — is
// skipped, so no live attempt ever overlaps a replay.
func (d *Dispatcher) dispatch(ctx context.Context, identity string) (Attempt, error) {
	d.mu.Lock()
	rec := d.byIdentity[identity]
	if rec == nil {
		d.mu.Unlock()
		return Attempt{}, errInvalid("unknown_intent")
	}
	if rec.State != StatePending || d.disabled[rec.Intent.Message.Destination.ID] {
		got := *rec
		d.mu.Unlock()
		return got, nil
	}
	rec.State = StateInFlight
	attemptNo := rec.Attempts + 1
	rec.Attempts = attemptNo
	intent := rec.Intent
	d.mu.Unlock()

	outcome, err := d.sender.Send(ctx, intent, attemptNo)
	if err != nil {
		outcome = OutcomeUnknown
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	switch outcome {
	case OutcomeDelivered:
		rec.State, rec.Reason = StateDelivered, "acknowledged"
	case OutcomeFailed:
		if rec.Attempts >= d.maxAttempts {
			rec.State, rec.Reason = StateExhausted, "attempts_exhausted"
		} else {
			rec.State, rec.Reason = StatePending, "send_failed"
		}
	default:
		rec.State, rec.Reason = StateUnknown, "lost_ack"
	}
	return *rec, nil
}

// Disable fences one destination: no new attempt is claimed for it, but
// an attempt already in flight finishes and its outcome is recorded.
// Accepted intents keep their committed, pending record.
func (d *Dispatcher) Disable(destinationID int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.disabled[destinationID] {
		d.disabled[destinationID] = true
		d.disabledList = append(d.disabledList, destinationID)
	}
}

// Enable lifts the fence. It dispatches nothing itself: pending work
// resumes on the next Retry, and an in-flight attempt is never replayed.
func (d *Dispatcher) Enable(destinationID int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.disabled[destinationID] {
		delete(d.disabled, destinationID)
		for i, id := range d.disabledList {
			if id == destinationID {
				d.disabledList = append(d.disabledList[:i], d.disabledList[i+1:]...)
				break
			}
		}
	}
}

// Redrive returns one exhausted attempt to pending with a fresh attempt
// budget for an operator who inspected the destination. It sends
// nothing itself; the next Retry redispatches.
func (d *Dispatcher) Redrive(identity string) (Attempt, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := d.byIdentity[identity]
	if rec == nil {
		return Attempt{}, errInvalid("unknown_intent")
	}
	if rec.State != StateExhausted {
		return Attempt{}, errInvalid("not_exhausted")
	}
	rec.State, rec.Attempts, rec.Reason = StatePending, 0, "operator_redrive"
	return *rec, nil
}

// Get returns one attempt by intent identity.
func (d *Dispatcher) Get(identity string) (Attempt, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	rec := d.byIdentity[identity]
	if rec == nil {
		return Attempt{}, false
	}
	return *rec, true
}

// Attempts returns every delivery record in acceptance order.
func (d *Dispatcher) Attempts() []Attempt {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]Attempt, 0, len(d.attempts))
	for _, rec := range d.attempts {
		out = append(out, *rec)
	}
	return out
}
