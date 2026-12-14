package notify

// MaxAttempts is the delivery attempt ceiling. It mirrors the store's
// job attempt ceiling so a later persistence layer needs no second bound.
const MaxAttempts = 10

// Attempt states. Pending is retryable; in-flight is claimed by exactly
// one sender; unknown means the effect may have happened and only
// reconciliation may resolve it; exhausted is terminal until redrive.
const (
	StatePending   = "pending"
	StateInFlight  = "in_flight"
	StateDelivered = "delivered"
	StateUnknown   = "unknown"
	StateExhausted = "exhausted"
)

// Sender and reconciler outcomes. Failed means the effect definitely did
// not happen and a retry is safe. Unknown means it may have happened, so
// a blind retry could duplicate the effect.
const (
	OutcomeDelivered = "delivered"
	OutcomeFailed    = "failed"
	OutcomeUnknown   = "unknown"
)

// Intent is one accepted delivery unit: the emitted message plus the
// identity the caller commits it under. The identity is retained across
// restart so a replay never creates a second live attempt.
type Intent struct {
	Identity string
	Message  Message
}

func (in Intent) validate() error {
	switch {
	case in.Identity == "":
		return errInvalid("missing_delivery_identity")
	case in.Message.Destination.ID <= 0 || !ValidKind(in.Message.Destination.Kind):
		return errInvalid("bad_delivery_destination")
	case len(in.Message.Identities) == 0:
		return errInvalid("missing_message_identities")
	}
	for _, id := range in.Message.Identities {
		if id == "" {
			return errInvalid("missing_message_identities")
		}
	}
	return nil
}

// Attempt is one intent's delivery record: state, attempts spent and a
// structured reason token for the last transition (P-10). Delivery is
// at-least-once: without destination idempotency no exactly-once claim
// is made for external effects.
type Attempt struct {
	Intent   Intent
	State    string
	Attempts int
	Reason   string
}

// NextAction names the visible next step for this attempt, or "" once
// delivered.
func (a Attempt) NextAction() string {
	switch a.State {
	case StatePending:
		return "retry"
	case StateInFlight:
		return "wait"
	case StateUnknown:
		return "reconcile"
	case StateExhausted:
		return "inspect_then_redrive"
	}
	return ""
}

func validState(state string) bool {
	switch state {
	case StatePending, StateInFlight, StateDelivered, StateUnknown, StateExhausted:
		return true
	}
	return false
}
