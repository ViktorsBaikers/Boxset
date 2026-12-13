package requests

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"unicode"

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
	// ErrAutoAdmissionDisabled refuses automatic admission because
	// the singleton policy is explicitly disabled: manual decision
	// is the only admission path then.
	ErrAutoAdmissionDisabled = errors.New("request_auto_admission_disabled")
)

// ErrPolicyInvalid refuses a malformed policy shape: a
// non-positive window, a negative maximum, an enabled policy with
// no maximum admissions, an unknown or duplicated dimension, or a
// member set over 256 values in one dimension.
var ErrPolicyInvalid = errors.New("request_policy_invalid")

// ErrPolicyConflict refuses a configure whose expected revision
// no longer matches the stored singleton.
var ErrPolicyConflict = errors.New("request_policy_conflict")

// Dimension words a per-dimension rule may limit.
const (
	PolicyDimensionUser    = "user"
	PolicyDimensionLibrary = "library"
	PolicyDimensionQuality = "quality"
)

// MaxPolicyMembers bounds members per dimension.
const MaxPolicyMembers = 256

// DimensionRule is one configured per-dimension limit. Members is
// the relational value set the rule limits; an enabled rule with
// no members is unrestricted for its dimension only.
type DimensionRule struct {
	Dimension     string
	Enabled       bool
	MaxAdmissions int64
	WindowSeconds int64
	Members       []string
}

// LimitPolicy is the configured singleton limit plus its dimension
// rules. Configured is false only when no singleton row exists:
// unknown (refuse) is never read as explicitly disabled.
type LimitPolicy struct {
	Configured    bool
	Revision      int64
	Enabled       bool
	MaxAdmissions int64
	WindowSeconds int64
	Rules         []DimensionRule
}

// ConfigurePolicyInput replaces the singleton and all dimension
// rules: ExpectedRevision is the singleton revision read (0 only
// when none exists yet). Rules replace the stored set wholesale.
type ConfigurePolicyInput struct {
	ExpectedRevision int64
	Enabled          bool
	MaxAdmissions    int64
	WindowSeconds    int64
	Rules            []DimensionRule
}

func (in ConfigurePolicyInput) validate() error {
	if in.ExpectedRevision < 0 || in.WindowSeconds < 1 || in.MaxAdmissions < 0 {
		return ErrPolicyInvalid
	}
	if in.Enabled && in.MaxAdmissions < 1 {
		return ErrPolicyInvalid
	}
	seen := map[string]bool{}
	for _, r := range in.Rules {
		switch r.Dimension {
		case PolicyDimensionUser, PolicyDimensionLibrary, PolicyDimensionQuality:
		default:
			return ErrPolicyInvalid
		}
		if seen[r.Dimension] || r.WindowSeconds < 1 || r.MaxAdmissions < 0 {
			return ErrPolicyInvalid
		}
		if r.Enabled && r.MaxAdmissions < 1 {
			return ErrPolicyInvalid
		}
		seen[r.Dimension] = true
		if len(r.Members) > MaxPolicyMembers {
			return ErrPolicyInvalid
		}
		memberSeen := map[string]bool{}
		for _, m := range r.Members {
			if len(m) == 0 || len(m) > 128 || memberSeen[m] {
				return ErrPolicyInvalid
			}
			for _, c := range m {
				if unicode.IsControl(c) {
					return ErrPolicyInvalid
				}
			}
			memberSeen[m] = true
		}
	}
	return nil
}

func limitPolicyOf(p storedb.RequestPolicy) LimitPolicy {
	return LimitPolicy{Configured: true, Revision: p.Revision, Enabled: p.Enabled != 0,
		MaxAdmissions: p.MaxAdmissions, WindowSeconds: p.WindowSeconds}
}

func loadRules(ctx context.Context, q *storedb.Queries) ([]DimensionRule, error) {
	stored, err := q.ListRequestPolicyRules(ctx)
	if err != nil {
		return nil, err
	}
	members, err := q.ListRequestPolicyMembers(ctx)
	if err != nil {
		return nil, err
	}
	byDimension := map[string][]string{}
	for _, m := range members {
		byDimension[m.Dimension] = append(byDimension[m.Dimension], m.Value)
	}
	out := make([]DimensionRule, 0, len(stored))
	for _, r := range stored {
		out = append(out, DimensionRule{
			Dimension: r.Dimension, Enabled: r.Enabled != 0,
			MaxAdmissions: r.MaxAdmissions, WindowSeconds: r.WindowSeconds,
			Members: byDimension[r.Dimension],
		})
	}
	return out, nil
}

// GetRequestPolicy rechecks the caller against current authority
// with the approve right, then reads the singleton and rules. An
// absent row returns Configured=false, never an error and never
// disabled.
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
		rules, err := loadRules(ctx, q)
		if err != nil {
			return err
		}
		out.Rules = rules
		return nil
	})
	return out, err
}

// ConfigurePolicy rechecks the caller inside the writer
// transaction (after the writer wait, never on a stale actor),
// refuses a stale expected revision, and replaces the singleton
// and dimension rules in the same transaction. It touches no
// charge, decision or request row: work accepted under an earlier
// policy stays accepted.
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
		// inline: its generated home is request_decision.go.
		var p storedb.RequestPolicy
		err = tx.QueryRowContext(ctx, `INSERT INTO request_policy (id, revision, enabled, max_admissions, window_seconds)
			VALUES (1, 1, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET revision = revision + 1, enabled = excluded.enabled, max_admissions = excluded.max_admissions, window_seconds = excluded.window_seconds
			RETURNING id, revision, enabled, max_admissions, window_seconds`,
			enabled, in.MaxAdmissions, in.WindowSeconds).Scan(&p.ID, &p.Revision, &p.Enabled, &p.MaxAdmissions, &p.WindowSeconds)
		if err != nil {
			return err
		}
		if err := q.DeleteRequestPolicyMembers(ctx); err != nil {
			return err
		}
		if err := q.DeleteRequestPolicyRules(ctx); err != nil {
			return err
		}
		for _, r := range in.Rules {
			ruleEnabled := int64(0)
			if r.Enabled {
				ruleEnabled = 1
			}
			if _, err := q.InsertRequestPolicyRule(ctx, storedb.InsertRequestPolicyRuleParams{
				Dimension: r.Dimension, Revision: 1, Enabled: ruleEnabled,
				MaxAdmissions: r.MaxAdmissions, WindowSeconds: r.WindowSeconds,
			}); err != nil {
				return err
			}
			for i, m := range r.Members {
				if _, err := q.InsertRequestPolicyMember(ctx, storedb.InsertRequestPolicyMemberParams{
					Dimension: r.Dimension, Value: m, Ordinal: int64(i),
				}); err != nil {
					return err
				}
			}
		}
		out = limitPolicyOf(p)
		out.Rules = in.Rules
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

func limitRequester(ctx context.Context, tx *sql.Tx, requestID int64) (int64, int64, error) {
	var userID, titleID int64
	if err := tx.QueryRowContext(ctx, `SELECT created_by, title_id FROM household_request WHERE id = ?`, requestID).Scan(&userID, &titleID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, 0, ErrRequestNotFound
		}
		return 0, 0, err
	}
	return userID, titleID, nil
}

// dimensionValues derives the request's value in each dimension:
// the requester, every library holding the title, and the quality
// policy of the first linked need. No linked library or need means
// no values on that axis, so that dimension cannot limit it.
func dimensionValues(ctx context.Context, tx *sql.Tx, requestID, userID, titleID int64) (map[string][]string, error) {
	values := map[string][]string{PolicyDimensionUser: {fmt.Sprint(userID)}}
	rows, err := tx.QueryContext(ctx, `SELECT library_id FROM library_title WHERE title_id = ? ORDER BY library_id`, titleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var libraryID int64
		if err := rows.Scan(&libraryID); err != nil {
			return nil, err
		}
		values[PolicyDimensionLibrary] = append(values[PolicyDimensionLibrary], fmt.Sprint(libraryID))
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var qualityID int64
	err = tx.QueryRowContext(ctx, `SELECT v.quality_policy_id FROM version_need v
		JOIN request_need_link l ON l.need_id = v.id WHERE l.request_id = ? ORDER BY v.id LIMIT 1`, requestID).Scan(&qualityID)
	if err == nil {
		values[PolicyDimensionQuality] = []string{fmt.Sprint(qualityID)}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	return values, nil
}

// applicableDimensions returns the (rule, value) pairs an enabled
// rule with a non-empty member set actually limits for this
// request. A disabled rule, an absent rule, an enabled rule with
// no members, and values outside the member set are unrestricted
// on that dimension.
func applicableDimensions(rules []DimensionRule, values map[string][]string) []struct {
	Rule  DimensionRule
	Value string
} {
	var out []struct {
		Rule  DimensionRule
		Value string
	}
	for _, r := range rules {
		if !r.Enabled || len(r.Members) == 0 {
			continue
		}
		member := map[string]bool{}
		for _, m := range r.Members {
			member[m] = true
		}
		for _, v := range values[r.Dimension] {
			if member[v] {
				out = append(out, struct {
					Rule  DimensionRule
					Value string
				}{r, v})
			}
		}
	}
	return out
}

func evaluateDimensions(ctx context.Context, tx *sql.Tx, requestID int64) error {
	q := storedb.New(tx)
	rules, err := loadRules(ctx, q)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		return nil
	}
	userID, titleID, err := limitRequester(ctx, tx, requestID)
	if err != nil {
		return err
	}
	values, err := dimensionValues(ctx, tx, requestID, userID, titleID)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	for _, pair := range applicableDimensions(rules, values) {
		n, err := q.CountPolicyDimensionCharges(ctx, storedb.CountPolicyDimensionChargesParams{
			Dimension: pair.Rule.Dimension, Value: pair.Value,
			CreatedAt: now - pair.Rule.WindowSeconds,
		})
		if err != nil {
			return err
		}
		if n >= pair.Rule.MaxAdmissions {
			return ErrLimitExceeded
		}
	}
	return nil
}

func chargeDimensions(ctx context.Context, tx *sql.Tx, requestID int64) error {
	q := storedb.New(tx)
	rules, err := loadRules(ctx, q)
	if err != nil {
		return err
	}
	if len(rules) == 0 {
		return nil
	}
	userID, titleID, err := limitRequester(ctx, tx, requestID)
	if err != nil {
		return err
	}
	values, err := dimensionValues(ctx, tx, requestID, userID, titleID)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	for _, pair := range applicableDimensions(rules, values) {
		var existing int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM policy_dimension_charge WHERE request_id = ? AND dimension = ? AND value = ?`,
			requestID, pair.Rule.Dimension, pair.Value).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			continue
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM policy_dimension_charge`).Scan(&id); err != nil {
			return err
		}
		if _, err := q.RecordPolicyDimensionCharge(ctx, storedb.RecordPolicyDimensionChargeParams{
			ID: id, Revision: 1, Dimension: pair.Rule.Dimension, Value: pair.Value,
			RequestID: requestID, CreatedAt: now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func evaluateSingleton(ctx context.Context, tx *sql.Tx, p storedb.RequestPolicy, requestID int64) error {
	userID, _, err := limitRequester(ctx, tx, requestID)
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

func recordSingletonCharge(ctx context.Context, tx *sql.Tx, requestID int64) error {
	userID, _, err := limitRequester(ctx, tx, requestID)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Unix()
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM limit_charge`).Scan(&id); err != nil {
		return err
	}
	_, err = storedb.New(tx).RecordRequestLimitCharge(ctx, storedb.RecordRequestLimitChargeParams{
		ID: id, Revision: 1, UserID: userID, RequestID: requestID, CreatedAt: now,
	})
	return err
}

// EvaluateLimit reports whether requestID may be admitted under the
// current configured limit, inside the caller's transaction. An
// explicitly disabled policy admits; a missing policy refuses.
// With an enabled singleton, configured dimension rules also limit.
func EvaluateLimit(ctx context.Context, tx *sql.Tx, requestID int64) error {
	p, err := limitPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if p.Enabled == 0 {
		return nil
	}
	if err := evaluateSingleton(ctx, tx, p, requestID); err != nil {
		return err
	}
	return evaluateDimensions(ctx, tx, requestID)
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
	if err := recordSingletonCharge(ctx, tx, requestID); err != nil {
		return err
	}
	return chargeDimensions(ctx, tx, requestID)
}

// EvaluateAutoAdmission reports whether requestID may be admitted
// automatically under the current policy, inside the caller's
// transaction. A missing policy refuses unknown; a disabled
// singleton refuses with ErrAutoAdmissionDisabled (manual decision
// only); an enabled singleton evaluates its limit plus every
// configured dimension rule.
func EvaluateAutoAdmission(ctx context.Context, tx *sql.Tx, requestID int64) error {
	p, err := limitPolicy(ctx, tx)
	if err != nil {
		return err
	}
	if p.Enabled == 0 {
		return ErrAutoAdmissionDisabled
	}
	if err := evaluateSingleton(ctx, tx, p, requestID); err != nil {
		return err
	}
	return evaluateDimensions(ctx, tx, requestID)
}

// ChargeAutoAdmission records one automatic admission in the
// caller's transaction: singleton charge plus one dimension charge
// per applicable (dimension, value). A replay for the same request
// records nothing new, so auto admission charges exactly once.
func ChargeAutoAdmission(ctx context.Context, tx *sql.Tx, requestID int64) error {
	q := storedb.New(tx)
	if _, err := q.GetRequestLimitCharge(ctx, requestID); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if n, err := q.CountPolicyDimensionChargesForRequest(ctx, requestID); err != nil {
		return err
	} else if n > 0 {
		return nil
	}
	if err := EvaluateAutoAdmission(ctx, tx, requestID); err != nil {
		return err
	}
	if err := recordSingletonCharge(ctx, tx, requestID); err != nil {
		return err
	}
	return chargeDimensions(ctx, tx, requestID)
}

// CancelLimit refunds the exact recorded limit charge of requestID
// inside the caller's transaction: the singleton charge and every
// dimension charge recorded for that request are deleted together,
// so evaluation, scoped cancel, decision and handoff commit or roll
// back together. The refund is the recorded charge only, never a
// guessed amount, reset or another request's charge. Repeating the
// cancel deletes nothing further. A missing policy refuses: unknown
// configuration is never read as a refundable disabled policy. An
// explicitly disabled policy charged nothing at admission under it;
// any charge recorded while enabled is refunded the same exact way.
// shortcut: raw tx SQL instead of generated GetRequestLimitCancellation/
// RecordRequestLimitCancellation queries; no cancellation ledger table
// exists in the applied schema, and the charge rows themselves are the
// refund record. Add generated queries when a cancellation ledger lands.
func CancelLimit(ctx context.Context, tx *sql.Tx, requestID int64) error {
	if _, _, err := limitRequester(ctx, tx, requestID); err != nil {
		return err
	}
	if _, err := limitPolicy(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM policy_dimension_charge WHERE request_id = ?`, requestID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM limit_charge WHERE request_id = ?`, requestID)
	return err
}
