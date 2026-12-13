// Package delivery owns the one logical notification intent of an
// accepted household request and its subordinate per-recipient
// handoffs. AcceptLogical runs inside the caller's transaction: the
// intent and every handoff commit or roll back with the acceptance
// that produced them, and no send can precede that commit. When
// delivery is not configured, the intent still records the
// acceptance with zero handoffs — an absent intent, never a send.
package delivery

import (
	"context"
	"database/sql"
	"errors"
	"time"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// IntentRef identifies one logical intent and its request.
type IntentRef struct {
	IntentID    int64
	RequestID   int64
	OperationID int64
	Handoffs    int
}

// ErrNotConfigured: delivery_config disables delivery; the caller
// still records its acceptance without any handoff.
var ErrNotConfigured = errors.New("delivery: not configured")

// AcceptLogical records one intent for requestID under operationID in
// tx, plus one independently progressing handoff per active admin
// recipient. A second intent for the same request is refused by the
// request_id UNIQUE. Returns the intent reference.
func AcceptLogical(ctx context.Context, tx *sql.Tx, requestID, operationID int64, now time.Time) (IntentRef, error) {
	q := storedb.New(tx)
	cfg, err := q.GetDeliveryConfig(ctx)
	if err != nil {
		return IntentRef{}, err
	}
	var intentID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM delivery_intent`).Scan(&intentID); err != nil {
		return IntentRef{}, err
	}
	intent, err := q.InsertDeliveryIntent(ctx, storedb.InsertDeliveryIntentParams{
		ID: intentID, Revision: 1, RequestID: requestID, OperationID: operationID, CreatedAt: now.Unix(),
	})
	if err != nil {
		return IntentRef{}, err
	}
	ref := IntentRef{IntentID: intent.ID, RequestID: requestID, OperationID: operationID}
	if cfg.Enabled == 0 {
		return ref, nil
	}
	admins, err := q.ListActiveAdminIDs(ctx)
	if err != nil {
		return IntentRef{}, err
	}
	for _, adminID := range admins {
		var hid int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM delivery_handoff`).Scan(&hid); err != nil {
			return IntentRef{}, err
		}
		if _, err := q.InsertDeliveryHandoff(ctx, storedb.InsertDeliveryHandoffParams{
			ID: hid, Revision: 1, IntentID: intent.ID, RecipientUserID: adminID, CreatedAt: now.Unix(),
		}); err != nil {
			return IntentRef{}, err
		}
		ref.Handoffs++
	}
	return ref, nil
}

// Delivery outcome words. A handoff is delivered only on a recorded
// sender ack; an attempt that recorded no ack is uncertain, never
// success. Withheld names a recipient who is no longer current.
const (
	OutcomePending   = "pending"
	OutcomeUncertain = "uncertain"
	OutcomeExhausted = "exhausted"
	OutcomeWithheld  = "withheld"
	OutcomeDelivered = "delivered"
)

// MaxHandoffAttempts bounds physical sends per handoff across the
// intent's life.
// shortcut: attempts are counted in the handoff revision because the
// schema has no attempt column and no migration is in this slice's
// allowlist; add an attempt/deadline column pair with a migration
// when the delivery schema next evolves.
const MaxHandoffAttempts = 3

// ErrNoIntent: the request has no recorded logical delivery intent.
var ErrNoIntent = errors.New("delivery: no intent for request")

// ErrAckLost is wrapped by a Sender whose send may have landed
// remotely while its ack was lost. The attempt stays counted and
// the handoff stays pending: redelivery reuses the same handoff
// under the same budget, never a second intent.
var ErrAckLost = errors.New("delivery: ack lost")

// HandoffRef is one recipient's subordinate delivery of an intent.
type HandoffRef struct {
	HandoffID       int64
	IntentID        int64
	RecipientUserID int64
	State           string
	Attempts        int
}

// LogicalDelivery is one intent with its subordinate handoffs.
type LogicalDelivery struct {
	Intent   IntentRef
	Handoffs []HandoffRef
}

// DeliveryResult is one handoff's outcome after a Deliver pass.
type DeliveryResult struct {
	Handoff HandoffRef
	Outcome string
}

// Sender is the physical provider seam. Nil means no provider is
// bound: Deliver performs no send and records no ack.
type Sender interface {
	Send(ctx context.Context, h HandoffRef) error
}

// RecipientCheck answers, inside the caller's transaction, whether
// a handoff recipient is still the current authorized recipient of
// the request. The composition supplies it through the concrete
// Server delegating to the requests owner's saved-state read, so
// delivery never imports requests.
type RecipientCheck func(ctx context.Context, tx *sql.Tx, requestID, recipientUserID int64) (bool, error)

// Store is the transaction surface Deliver needs.
type Store interface {
	Read(ctx context.Context, fn func(*sql.Tx) error) error
	Write(ctx context.Context, fn func(*sql.Tx) error) error
}

func handoffRef(h storedb.DeliveryHandoff) HandoffRef {
	attempts := h.Revision - 1
	if h.State == "delivered" && attempts > 1 {
		attempts--
	}
	if attempts < 0 {
		attempts = 0
	}
	return HandoffRef{HandoffID: h.ID, IntentID: h.IntentID, RecipientUserID: h.RecipientUserID, State: h.State, Attempts: int(attempts)}
}

// LogicalForRequest reads the one intent and its handoffs for a
// request inside tx. found is false when no intent is recorded.
func LogicalForRequest(ctx context.Context, tx *sql.Tx, requestID int64) (LogicalDelivery, bool, error) {
	q := storedb.New(tx)
	intent, err := q.GetDeliveryIntentForRequest(ctx, requestID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return LogicalDelivery{}, false, nil
		}
		return LogicalDelivery{}, false, err
	}
	rows, err := q.ListDeliveryHandoffs(ctx, intent.ID)
	if err != nil {
		return LogicalDelivery{}, false, err
	}
	out := LogicalDelivery{Intent: IntentRef{IntentID: intent.ID, RequestID: intent.RequestID, OperationID: intent.OperationID}}
	for _, h := range rows {
		out.Handoffs = append(out.Handoffs, handoffRef(h))
		out.Intent.Handoffs++
	}
	return out, true, nil
}

// OutcomeOf derives one handoff's outcome. current=false means the
// recipient is withdrawn and no new send may happen.
func OutcomeOf(h HandoffRef, current bool) string {
	switch {
	case h.State == "delivered":
		return OutcomeDelivered
	case !current:
		return OutcomeWithheld
	case h.Attempts >= MaxHandoffAttempts:
		return OutcomeExhausted
	case h.Attempts > 0:
		return OutcomeUncertain
	default:
		return OutcomePending
	}
}

// AggregateOutcome folds per-handoff outcomes into the one private
// outcome of the logical intent. No handoffs means delivery is not
// configured for this intent: withheld, never delivered.
func AggregateOutcome(outcomes []string) string {
	if len(outcomes) == 0 {
		return OutcomeWithheld
	}
	allDelivered, allWithheld, anyExhausted, anyUncertain, anyPending := true, true, false, false, false
	for _, o := range outcomes {
		switch o {
		case OutcomeDelivered:
			allWithheld = false
		case OutcomeWithheld:
			allDelivered = false
		case OutcomeExhausted:
			allDelivered, allWithheld, anyExhausted = false, false, true
		case OutcomeUncertain:
			allDelivered, allWithheld, anyUncertain = false, false, true
		default:
			allDelivered, allWithheld, anyPending = false, false, true
		}
	}
	switch {
	case allDelivered:
		return OutcomeDelivered
	case anyExhausted:
		return OutcomeExhausted
	case allWithheld:
		return OutcomeWithheld
	case anyUncertain:
		return OutcomeUncertain
	case anyPending:
		return OutcomePending
	default:
		return OutcomeWithheld
	}
}

// Deliver drives every pending handoff of the request's one intent
// independently: each handoff is claimed (its attempt counted in
// its revision) inside a write transaction that first rechecks the
// current recipient, the physical send runs outside any
// transaction, and only a sender ack marks the handoff delivered.
// A lost ack leaves the handoff pending and uncertain under the
// same intent; exhausted handoffs are never sent again.
func Deliver(ctx context.Context, store Store, sender Sender, check RecipientCheck, requestID int64) ([]DeliveryResult, error) {
	var logical LogicalDelivery
	err := store.Read(ctx, func(tx *sql.Tx) error {
		var found bool
		var err error
		logical, found, err = LogicalForRequest(ctx, tx, requestID)
		if err != nil {
			return err
		}
		if !found {
			return ErrNoIntent
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	results := make([]DeliveryResult, 0, len(logical.Handoffs))
	for _, h := range logical.Handoffs {
		res, err := deliverOne(ctx, store, sender, check, requestID, h)
		if err != nil {
			return nil, err
		}
		results = append(results, res)
	}
	return results, nil
}

func deliverOne(ctx context.Context, store Store, sender Sender, check RecipientCheck, requestID int64, h HandoffRef) (DeliveryResult, error) {
	if h.State == "delivered" {
		return DeliveryResult{Handoff: h, Outcome: OutcomeDelivered}, nil
	}
	if check == nil {
		check = func(ctx context.Context, tx *sql.Tx, requestID, recipientUserID int64) (bool, error) {
			admins, err := storedb.New(tx).ListActiveAdminIDs(ctx)
			if err != nil {
				return false, err
			}
			for _, id := range admins {
				if id == recipientUserID {
					return true, nil
				}
			}
			return false, nil
		}
	}
	var claimed HandoffRef
	outcome := ""
	err := store.Write(ctx, func(tx *sql.Tx) error {
		var row storedb.DeliveryHandoff
		err := tx.QueryRowContext(ctx, `SELECT id, revision, intent_id, recipient_user_id, state, created_at FROM delivery_handoff WHERE id = ?`, h.HandoffID).
			Scan(&row.ID, &row.Revision, &row.IntentID, &row.RecipientUserID, &row.State, &row.CreatedAt)
		if err != nil {
			return err
		}
		cur := handoffRef(row)
		if row.State == "delivered" {
			claimed = cur
			outcome = OutcomeDelivered
			return nil
		}
		current, err := check(ctx, tx, requestID, row.RecipientUserID)
		if err != nil {
			return err
		}
		switch {
		case !current:
			claimed, outcome = cur, OutcomeWithheld
		case cur.Attempts >= MaxHandoffAttempts:
			claimed, outcome = cur, OutcomeExhausted
		case sender == nil:
			claimed, outcome = cur, OutcomePending
		default:
			var upd storedb.DeliveryHandoff
			if err := tx.QueryRowContext(ctx, `UPDATE delivery_handoff SET revision = revision + 1 WHERE id = ? AND state = 'pending' RETURNING id, revision, intent_id, recipient_user_id, state, created_at`, row.ID).
				Scan(&upd.ID, &upd.Revision, &upd.IntentID, &upd.RecipientUserID, &upd.State, &upd.CreatedAt); err != nil {
				return err
			}
			claimed = handoffRef(upd)
		}
		return nil
	})
	if err != nil {
		return DeliveryResult{}, err
	}
	if outcome != "" {
		return DeliveryResult{Handoff: claimed, Outcome: outcome}, nil
	}
	if err := sender.Send(ctx, claimed); err != nil {
		return DeliveryResult{Handoff: claimed, Outcome: OutcomeOf(claimed, true)}, nil
	}
	err = store.Write(ctx, func(tx *sql.Tx) error {
		var upd storedb.DeliveryHandoff
		if err := tx.QueryRowContext(ctx, `UPDATE delivery_handoff SET state = 'delivered', revision = revision + 1 WHERE id = ? AND state = 'pending' RETURNING id, revision, intent_id, recipient_user_id, state, created_at`, claimed.HandoffID).
			Scan(&upd.ID, &upd.Revision, &upd.IntentID, &upd.RecipientUserID, &upd.State, &upd.CreatedAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		}
		claimed = handoffRef(upd)
		var pending int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM delivery_handoff WHERE intent_id = ? AND state = 'pending'`, claimed.IntentID).Scan(&pending); err != nil {
			return err
		}
		if pending > 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, `UPDATE delivery_intent SET state = 'handed_off', revision = revision + 1 WHERE id = ?`, claimed.IntentID)
		return err
	})
	if err != nil {
		return DeliveryResult{}, err
	}
	return DeliveryResult{Handoff: claimed, Outcome: OutcomeDelivered}, nil
}
