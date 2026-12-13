package requests

import (
	"context"
	"database/sql"
	"errors"
	"time"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

var (
	// ErrLimitPolicyMissing refuses limit evaluation and charging
	// because no request-policy row exists: unknown is not the same
	// as an explicitly disabled policy, so admission fails closed.
	ErrLimitPolicyMissing = errors.New("request_limit_policy_missing")
	// ErrLimitExceeded refuses admission because the requester's
	// counted admissions in the policy window reached the maximum.
	ErrLimitExceeded = errors.New("request_limit_exceeded")
)

func limitPolicy(ctx context.Context, tx *sql.Tx) (storedb.RequestPolicy, error) {
	p, err := storedb.New(tx).GetRequestLimitPolicy(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return storedb.RequestPolicy{}, ErrLimitPolicyMissing
	}
	return p, err
}

func limitRequester(ctx context.Context, tx *sql.Tx, requestID int64) (int64, error) {
	var userID int64
	if err := tx.QueryRowContext(ctx, `SELECT created_by FROM household_request WHERE id = ?`, requestID).Scan(&userID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrRequestNotFound
		}
		return 0, err
	}
	return userID, nil
}

// EvaluateLimit reports whether requestID may be admitted under the
// current configured limit, inside the caller's transaction. An
// explicitly disabled policy admits; a missing policy refuses.
func EvaluateLimit(ctx context.Context, tx *sql.Tx, requestID int64) error {
	p, err := limitPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if p.Enabled == 0 {
		return nil
	}
	userID, err := limitRequester(ctx, tx, requestID)
	if err != nil {
		return err
	}
	since := time.Now().UTC().Unix() - p.WindowSeconds
	n, err := storedb.New(tx).CountRequestLimitAdmissions(ctx, storedb.CountRequestLimitAdmissionsParams{
		UserID: userID, CreatedAt: since,
	})
	if err != nil {
		return err
	}
	if n >= p.MaxAdmissions {
		return ErrLimitExceeded
	}
	return nil
}

// ChargeLimit records one admission against the configured limit,
// inside the caller's transaction, so evaluation, charge, decision
// and handoff commit or roll back together. A replayed charge for
// the same request records nothing new; a disabled policy charges
// nothing.
func ChargeLimit(ctx context.Context, tx *sql.Tx, requestID int64) error {
	q := storedb.New(tx)
	if _, err := q.GetRequestLimitCharge(ctx, requestID); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	p, err := limitPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if p.Enabled == 0 {
		return nil
	}
	if err := EvaluateLimit(ctx, tx, requestID); err != nil {
		return err
	}
	userID, err := limitRequester(ctx, tx, requestID)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM limit_charge`).Scan(&id); err != nil {
		return err
	}
	_, err = q.RecordRequestLimitCharge(ctx, storedb.RecordRequestLimitChargeParams{
		ID: id, Revision: 1, UserID: userID, RequestID: requestID, CreatedAt: now,
	})
	return err
}
