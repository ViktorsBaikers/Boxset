package notify

import (
	"context"
	"encoding/json"
)

// Reconciler probes a destination for the actual outcome of one
// uncertain attempt after a lost acknowledgement. OutcomeFailed means
// the effect definitely did not happen, so the attempt may be retried
// within its remaining budget; anything else leaves it unknown.
type Reconciler interface {
	Reconcile(ctx context.Context, intent Intent, attempt int) (string, error)
}

// ReconcileUnknown resolves every unknown attempt through the
// reconciler, in acceptance order, one destination at a time. It sends
// nothing: a not-delivered verdict returns the attempt to pending for
// the next Retry, a delivered verdict closes it. A probe error leaves
// that attempt unknown and does not stop the others.
func (d *Dispatcher) ReconcileUnknown(ctx context.Context) ([]Attempt, error) {
	if d.reconciler == nil {
		return nil, errInvalid("no_reconciler")
	}
	d.mu.Lock()
	var unknown []string
	for _, rec := range d.attempts {
		if rec.State == StateUnknown {
			unknown = append(unknown, rec.Intent.Identity)
		}
	}
	d.mu.Unlock()

	var out []Attempt
	for _, identity := range unknown {
		d.mu.Lock()
		rec := d.byIdentity[identity]
		if rec == nil {
			d.mu.Unlock()
			continue
		}
		intent, attempts := rec.Intent, rec.Attempts
		d.mu.Unlock()

		outcome, err := d.reconciler.Reconcile(ctx, intent, attempts)
		if err != nil {
			continue
		}
		d.mu.Lock()
		rec = d.byIdentity[identity]
		if rec == nil || rec.State != StateUnknown {
			d.mu.Unlock()
			continue
		}
		switch outcome {
		case OutcomeDelivered:
			rec.State, rec.Reason = StateDelivered, "reconciled_delivered"
			out = append(out, *rec)
		case OutcomeFailed:
			if rec.Attempts >= d.maxAttempts {
				rec.State, rec.Reason = StateExhausted, "attempts_exhausted"
			} else {
				rec.State, rec.Reason = StatePending, "reconciled_not_delivered"
			}
			out = append(out, *rec)
		}
		d.mu.Unlock()
	}
	return out, nil
}

// DeliverySnapshot is the restart image: every attempt verbatim plus the
// disable fences. Attempt counts are preserved, so a restart never
// refills a spent budget.
type DeliverySnapshot struct {
	Attempts []Attempt
	Disabled []int64
}

// Snapshot copies the dispatcher state for durable retention by the
// caller. An attempt live at snapshot time is recorded in-flight; a
// restore of that image turns it unknown (see Restore).
func (d *Dispatcher) Snapshot() DeliverySnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := DeliverySnapshot{Disabled: append([]int64(nil), d.disabledList...)}
	for _, rec := range d.attempts {
		s.Attempts = append(s.Attempts, *rec)
	}
	return s
}

// Restore loads a snapshot into this dispatcher, replacing its state.
// An attempt recorded in-flight was live when the previous process
// stopped, so its effect is uncertain: it restores as unknown and only
// reconciliation may close or return it — never a blind replay. Pending,
// delivered, unknown and exhausted attempts restore verbatim, as do the
// disable fences.
func (d *Dispatcher) Restore(s DeliverySnapshot) error {
	attempts := make([]*Attempt, 0, len(s.Attempts))
	byIdentity := map[string]*Attempt{}
	for _, a := range s.Attempts {
		if err := a.Intent.validate(); err != nil {
			return err
		}
		if !validState(a.State) {
			return errInvalid("bad_attempt_state")
		}
		if a.Attempts < 0 || a.Attempts > d.maxAttempts {
			return errInvalid("bad_attempt_count")
		}
		if _, dup := byIdentity[a.Intent.Identity]; dup {
			return errInvalid("duplicate_intent")
		}
		rec := a
		if rec.State == StateInFlight {
			rec.State, rec.Reason = StateUnknown, "lost_ack"
		}
		attempts = append(attempts, &rec)
		byIdentity[rec.Intent.Identity] = &rec
	}
	disabled := map[int64]bool{}
	for _, id := range s.Disabled {
		if id <= 0 || disabled[id] {
			return errInvalid("bad_disabled_destination")
		}
		disabled[id] = true
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	d.attempts, d.byIdentity = attempts, byIdentity
	d.disabled = disabled
	d.disabledList = append([]int64(nil), s.Disabled...)
	return nil
}

// MarshalDeliverySnapshot encodes a restart image; UnmarshalDeliverySnapshot is its door.
func MarshalDeliverySnapshot(s DeliverySnapshot) ([]byte, error) { return json.Marshal(s) }

// UnmarshalDeliverySnapshot decodes a restart image produced by MarshalDeliverySnapshot.
func UnmarshalDeliverySnapshot(data []byte) (DeliverySnapshot, error) {
	var s DeliverySnapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return DeliverySnapshot{}, errInvalid("bad_delivery_snapshot_json")
	}
	return s, nil
}
