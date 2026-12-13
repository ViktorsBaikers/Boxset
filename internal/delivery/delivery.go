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
