package requests

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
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

// ErrPolicyInvalid refuses a malformed policy shape: a
// non-positive window, a negative maximum, or an enabled policy
// with no maximum admissions.
var ErrPolicyInvalid = errors.New("request_policy_invalid")

// ErrPolicyConflict refuses a configure whose expected revision
// no longer matches the stored singleton.
var ErrPolicyConflict = errors.New("request_policy_conflict")

// LimitPolicy is the configured singleton limit. Configured is
// false only when no row exists: unknown (refuse) is never read
// as explicitly disabled (admit, charge nothing).
type LimitPolicy struct {
	Configured    bool
	Revision      int64
	Enabled       bool
	MaxAdmissions int64
	WindowSeconds int64
}

// ConfigurePolicyInput replaces the singleton: ExpectedRevision
// is the revision read (0 only when none exists yet).
type ConfigurePolicyInput struct {
	ExpectedRevision int64
	Enabled          bool
	MaxAdmissions    int64
	WindowSeconds    int64
}

func (in ConfigurePolicyInput) validate() error {
	if in.ExpectedRevision < 0 || in.WindowSeconds < 1 || in.MaxAdmissions < 0 {
		return ErrPolicyInvalid
	}
	if in.Enabled && in.MaxAdmissions < 1 {
		return ErrPolicyInvalid
	}
	return nil
}

func limitPolicyOf(p storedb.RequestPolicy) LimitPolicy {
	return LimitPolicy{Configured: true, Revision: p.Revision, Enabled: p.Enabled != 0,
		MaxAdmissions: p.MaxAdmissions, WindowSeconds: p.WindowSeconds}
}

// GetRequestPolicy rechecks the caller against current authority
// with the approve right, then reads the singleton. An absent row
// returns Configured=false, never an error and never disabled.
func (s *Service) GetRequestPolicy(ctx context.Context, actor auth.Actor) (LimitPolicy, error) {
	var out LimitPolicy
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, _, err := userIDOf(ctx, actor, q, auth.RightRequestsApprove, s.now().UTC(), s.current); err != nil {
			return err
		}
		p, err := q.GetRequestLimitPolicy(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		out = limitPolicyOf(p)
		return nil
	})
	return out, err
}

// ConfigurePolicy rechecks the caller inside the writer
// transaction (after the writer wait, never on a stale actor),
// refuses a stale expected revision, and replaces the singleton
// in one upsert. It touches no charge, decision or request row:
// work accepted under an earlier policy stays accepted.
func (s *Service) ConfigurePolicy(ctx context.Context, actor auth.Actor, in ConfigurePolicyInput) (LimitPolicy, error) {
	if err := in.validate(); err != nil {
		return LimitPolicy{}, err
	}
	var out LimitPolicy
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, _, err := userIDOf(ctx, actor, q, auth.RightRequestsApprove, s.now().UTC(), s.current); err != nil {
			return err
		}
		current, err := q.GetRequestLimitPolicy(ctx)
		var currentRevision int64
		if err == nil {
			currentRevision = current.Revision
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if in.ExpectedRevision != currentRevision {
			return ErrPolicyConflict
		}
		enabled := int64(0)
		if in.Enabled {
			enabled = 1
		}
		// UpsertRequestPolicy (queries/requests.sql), executed
		// inline: its generated home is request_decision.go,
		// outside this slice's writer allowlist.
		var p storedb.RequestPolicy
		err = tx.QueryRowContext(ctx, `INSERT INTO request_policy (id, revision, enabled, max_admissions, window_seconds)
			VALUES (1, 1, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET revision = revision + 1, enabled = excluded.enabled, max_admissions = excluded.max_admissions, window_seconds = excluded.window_seconds
			RETURNING id, revision, enabled, max_admissions, window_seconds`,
			enabled, in.MaxAdmissions, in.WindowSeconds).Scan(&p.ID, &p.Revision, &p.Enabled, &p.MaxAdmissions, &p.WindowSeconds)
		if err != nil {
			return err
		}
		out = limitPolicyOf(p)
		return nil
	})
	return out, err
}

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
