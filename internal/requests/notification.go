package requests

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/delivery"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// RecipientCurrent is the saved-state read behind the delivery
// owner's current-recipient callback: the recipient must still be
// an active admin of the still-existing request at send time. A
// demoted or disabled recipient is withdrawn and receives no new
// send. It runs inside the caller's transaction and imports nothing
// from delivery beyond its callback type.
func (s *Service) RecipientCurrent(ctx context.Context, tx *sql.Tx, requestID, recipientUserID int64) (bool, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM household_request r JOIN "user" u ON u.id = ?
		WHERE r.id = ? AND u.role = 'admin' AND u.disabled = 0`,
		recipientUserID, requestID).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// DeliverNotification is the notification consumer: it drives the
// one logical intent recorded at acceptance through the delivery
// owner, one subordinate handoff at a time. It is the requests
// owner's own saved-state read that answers the current-recipient
// callback unless the concrete composition supplies its own check
// delegating back here. No physical sender is bound in-tree yet,
// so a nil sender leaves every handoff pending — never a fake ack.
func (s *Service) DeliverNotification(ctx context.Context, requestID int64, sender delivery.Sender, check delivery.RecipientCheck) ([]delivery.DeliveryResult, error) {
	if check == nil {
		check = s.RecipientCurrent
	}
	return delivery.Deliver(ctx, s.db, sender, check, requestID)
}

// NotificationOutcome is the one private aggregate outcome of a
// request's logical delivery intent, read under the same authority
// as Get: a linked member or an admin. It names no recipient,
// destination or handoff. An empty outcome means the request has
// no recorded intent yet.
func (s *Service) NotificationOutcome(ctx context.Context, actor auth.Actor, id int64) (string, error) {
	var outcome string
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			return err
		}
		if _, err := loadOwnDetail(ctx, q, id, userID); err != nil {
			if !errors.Is(err, ErrRequestNotFound) {
				return err
			}
			var role string
			if err := tx.QueryRowContext(ctx, `SELECT role FROM "user" WHERE id = ? AND disabled = 0`, userID).Scan(&role); err != nil {
				return err
			}
			if role != "admin" {
				return ErrRequestNotFound
			}
			if _, err := q.GetHouseholdRequest(ctx, id); err != nil {
				return ErrRequestNotFound
			}
		}
		logical, found, err := delivery.LogicalForRequest(ctx, tx, id)
		if err != nil || !found {
			return err
		}
		out := make([]string, 0, len(logical.Handoffs))
		for _, h := range logical.Handoffs {
			current, err := s.RecipientCurrent(ctx, tx, id, h.RecipientUserID)
			if err != nil {
				return err
			}
			out = append(out, delivery.OutcomeOf(h, current))
		}
		outcome = delivery.AggregateOutcome(out)
		return nil
	})
	if err != nil {
		return "", err
	}
	return outcome, nil
}
