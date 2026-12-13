package requests

import (
	"context"
	"database/sql"
	"errors"
)

// ErrLimitPolicyMissing refuses limit evaluation and charging
// because the current schema has no request-policy or
// limit-charge store: every policy is missing/unknown here, which
// is not the same as an explicitly disabled policy. Treating a
// missing policy as disabled (unlimited) would fabricate quota
// semantics, so admission fails closed until a forward migration
// creates the policy and charge tables with their counted
// unit/window.
var ErrLimitPolicyMissing = errors.New("request_limit_policy_missing")

// EvaluateLimit reports whether a request may be admitted under
// the current configured limit, inside the caller's transaction.
// On the reduced 00043 schema no policy store exists, so it
// always refuses with ErrLimitPolicyMissing and charges nothing.
func EvaluateLimit(_ context.Context, _ *sql.Tx, _ int64) error {
	return ErrLimitPolicyMissing
}

// ChargeLimit records one admission against the configured limit,
// inside the caller's transaction, so evaluation, charge,
// decision and handoff commit or roll back together. On the
// reduced 00043 schema no charge store exists, so it always
// refuses with ErrLimitPolicyMissing and records nothing.
func ChargeLimit(_ context.Context, _ *sql.Tx, _ int64) error {
	return ErrLimitPolicyMissing
}
