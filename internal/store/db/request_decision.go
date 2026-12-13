package db

import (
	"context"
	"database/sql"
)

// Hand-written in sqlc style (the generator cannot parse the full
// migration chain in this environment; see requests.sql). Types for
// the 00044 decision/limit queries declared in queries/requests.sql.

// RequestDecision is one immutable manual decision on a request.
type RequestDecision struct {
	ID              int64
	Revision        int64
	RequestID       int64
	DeciderID       int64
	Decision        string
	Note            string
	ClientRequestID string
	RequestDigest   string
	CreatedAt       int64
}

// RequestPolicy is the singleton request-limit policy; absence is unknown.
type RequestPolicy struct {
	ID            int64
	Revision      int64
	Enabled       int64
	MaxAdmissions int64
	WindowSeconds int64
}

// LimitCharge is one counted admission against the request policy.
type LimitCharge struct {
	ID        int64
	Revision  int64
	UserID    int64
	RequestID int64
	CreatedAt int64
}

const decideHouseholdRequest = `-- name: DecideHouseholdRequest :one
UPDATE household_request SET status = ?, reason_code = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ? RETURNING id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at
`

type DecideHouseholdRequestParams struct {
	Status           string
	ReasonCode       string
	UpdatedAt        int64
	ID               int64
	ExpectedRevision int64
}

func (q *Queries) DecideHouseholdRequest(ctx context.Context, arg DecideHouseholdRequestParams) (HouseholdRequest, error) {
	return scanHouseholdRequest(q.db.QueryRowContext(ctx, decideHouseholdRequest,
		arg.Status, arg.ReasonCode, arg.UpdatedAt, arg.ID, arg.ExpectedRevision))
}

const cancelHouseholdRequest = `-- name: CancelHouseholdRequest :one
UPDATE household_request SET status = ?, reason_code = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND status <> 'cancelled' RETURNING id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at
`

type CancelHouseholdRequestParams struct {
	Status     string
	ReasonCode string
	UpdatedAt  int64
	ID         int64
}

func (q *Queries) CancelHouseholdRequest(ctx context.Context, arg CancelHouseholdRequestParams) (HouseholdRequest, error) {
	return scanHouseholdRequest(q.db.QueryRowContext(ctx, cancelHouseholdRequest,
		arg.Status, arg.ReasonCode, arg.UpdatedAt, arg.ID))
}

const insertRequestDecision = `-- name: InsertRequestDecision :one
INSERT INTO request_decision (id, revision, request_id, decider_id, decision, note, client_request_id, request_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id, revision, request_id, decider_id, decision, note, client_request_id, request_digest, created_at
`

type InsertRequestDecisionParams struct {
	ID              int64
	Revision        int64
	RequestID       int64
	DeciderID       int64
	Decision        string
	Note            string
	ClientRequestID string
	RequestDigest   string
	CreatedAt       int64
}

func scanRequestDecision(row interface{ Scan(...any) error }) (RequestDecision, error) {
	var d RequestDecision
	err := row.Scan(&d.ID, &d.Revision, &d.RequestID, &d.DeciderID, &d.Decision, &d.Note, &d.ClientRequestID, &d.RequestDigest, &d.CreatedAt)
	return d, err
}

func (q *Queries) InsertRequestDecision(ctx context.Context, arg InsertRequestDecisionParams) (RequestDecision, error) {
	return scanRequestDecision(q.db.QueryRowContext(ctx, insertRequestDecision,
		arg.ID, arg.Revision, arg.RequestID, arg.DeciderID, arg.Decision, arg.Note, arg.ClientRequestID, arg.RequestDigest, arg.CreatedAt))
}

const getRequestDecision = `-- name: GetRequestDecision :one
SELECT id, revision, request_id, decider_id, decision, note, client_request_id, request_digest, created_at FROM request_decision WHERE request_id = ?
`

func (q *Queries) GetRequestDecision(ctx context.Context, requestID int64) (RequestDecision, error) {
	return scanRequestDecision(q.db.QueryRowContext(ctx, getRequestDecision, requestID))
}

const getRequestDecisionByClient = `-- name: GetRequestDecisionByClient :one
SELECT id, revision, request_id, decider_id, decision, note, client_request_id, request_digest, created_at FROM request_decision WHERE decider_id = ? AND client_request_id = ?
`

type GetRequestDecisionByClientParams struct {
	DeciderID       int64
	ClientRequestID string
}

func (q *Queries) GetRequestDecisionByClient(ctx context.Context, arg GetRequestDecisionByClientParams) (RequestDecision, error) {
	return scanRequestDecision(q.db.QueryRowContext(ctx, getRequestDecisionByClient, arg.DeciderID, arg.ClientRequestID))
}

const getRequestLimitPolicy = `-- name: GetRequestLimitPolicy :one
SELECT id, revision, enabled, max_admissions, window_seconds FROM request_policy WHERE id = 1
`

func (q *Queries) GetRequestLimitPolicy(ctx context.Context) (RequestPolicy, error) {
	var p RequestPolicy
	err := q.db.QueryRowContext(ctx, getRequestLimitPolicy).Scan(&p.ID, &p.Revision, &p.Enabled, &p.MaxAdmissions, &p.WindowSeconds)
	return p, err
}

const countRequestLimitAdmissions = `-- name: CountRequestLimitAdmissions :one
SELECT count(*) FROM limit_charge WHERE user_id = ? AND created_at > ?
`

type CountRequestLimitAdmissionsParams struct {
	UserID    int64
	CreatedAt int64
}

func (q *Queries) CountRequestLimitAdmissions(ctx context.Context, arg CountRequestLimitAdmissionsParams) (int64, error) {
	var n int64
	err := q.db.QueryRowContext(ctx, countRequestLimitAdmissions, arg.UserID, arg.CreatedAt).Scan(&n)
	return n, err
}

const getRequestLimitCharge = `-- name: GetRequestLimitCharge :one
SELECT id, revision, user_id, request_id, created_at FROM limit_charge WHERE request_id = ?
`

func scanLimitCharge(row interface{ Scan(...any) error }) (LimitCharge, error) {
	var c LimitCharge
	err := row.Scan(&c.ID, &c.Revision, &c.UserID, &c.RequestID, &c.CreatedAt)
	return c, err
}

func (q *Queries) GetRequestLimitCharge(ctx context.Context, requestID int64) (LimitCharge, error) {
	return scanLimitCharge(q.db.QueryRowContext(ctx, getRequestLimitCharge, requestID))
}

const recordRequestLimitCharge = `-- name: RecordRequestLimitCharge :one
INSERT INTO limit_charge (id, revision, user_id, request_id, created_at)
VALUES (?, ?, ?, ?, ?) RETURNING id, revision, user_id, request_id, created_at
`

type RecordRequestLimitChargeParams struct {
	ID        int64
	Revision  int64
	UserID    int64
	RequestID int64
	CreatedAt int64
}

func (q *Queries) RecordRequestLimitCharge(ctx context.Context, arg RecordRequestLimitChargeParams) (LimitCharge, error) {
	return scanLimitCharge(q.db.QueryRowContext(ctx, recordRequestLimitCharge,
		arg.ID, arg.Revision, arg.UserID, arg.RequestID, arg.CreatedAt))
}

// RequestPolicyRule is one per-dimension rule (00046).
type RequestPolicyRule struct {
	Dimension     string
	Revision      int64
	Enabled       int64
	MaxAdmissions int64
	WindowSeconds int64
}

// RequestPolicyMember is one value in a dimension rule's set.
type RequestPolicyMember struct {
	Dimension string
	Value     string
	Ordinal   int64
}

// PolicyDimensionCharge is one charged (request, dimension, value).
type PolicyDimensionCharge struct {
	ID        int64
	Revision  int64
	Dimension string
	Value     string
	RequestID int64
	CreatedAt int64
}

// RequestExpansionCursor pins the future rule and expansion ledger.
type RequestExpansionCursor struct {
	RequestID       int64
	Revision        int64
	PinnedSeason    int64
	CursorEpisodeID int64
	SpentCalls      int64
	UpdatedAt       int64
}

const listRequestPolicyRules = `-- name: ListRequestPolicyRules :many
SELECT dimension, revision, enabled, max_admissions, window_seconds FROM request_policy_rule ORDER BY dimension
`

func scanRequestPolicyRule(row interface{ Scan(...any) error }) (RequestPolicyRule, error) {
	var r RequestPolicyRule
	err := row.Scan(&r.Dimension, &r.Revision, &r.Enabled, &r.MaxAdmissions, &r.WindowSeconds)
	return r, err
}

func (q *Queries) ListRequestPolicyRules(ctx context.Context) ([]RequestPolicyRule, error) {
	rows, err := q.db.QueryContext(ctx, listRequestPolicyRules)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RequestPolicyRule
	for rows.Next() {
		r, err := scanRequestPolicyRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

const listRequestPolicyMembers = `-- name: ListRequestPolicyMembers :many
SELECT dimension, value, ordinal FROM request_policy_member ORDER BY dimension, ordinal
`

func (q *Queries) ListRequestPolicyMembers(ctx context.Context) ([]RequestPolicyMember, error) {
	rows, err := q.db.QueryContext(ctx, listRequestPolicyMembers)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RequestPolicyMember
	for rows.Next() {
		var m RequestPolicyMember
		if err := rows.Scan(&m.Dimension, &m.Value, &m.Ordinal); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

type InsertRequestPolicyRuleParams struct {
	Dimension     string
	Revision      int64
	Enabled       int64
	MaxAdmissions int64
	WindowSeconds int64
}

func (q *Queries) InsertRequestPolicyRule(ctx context.Context, arg InsertRequestPolicyRuleParams) (RequestPolicyRule, error) {
	return scanRequestPolicyRule(q.db.QueryRowContext(ctx, `-- name: InsertRequestPolicyRule :one
INSERT INTO request_policy_rule (dimension, revision, enabled, max_admissions, window_seconds) VALUES (?, ?, ?, ?, ?) RETURNING dimension, revision, enabled, max_admissions, window_seconds
`, arg.Dimension, arg.Revision, arg.Enabled, arg.MaxAdmissions, arg.WindowSeconds))
}

type InsertRequestPolicyMemberParams struct {
	Dimension string
	Value     string
	Ordinal   int64
}

func (q *Queries) InsertRequestPolicyMember(ctx context.Context, arg InsertRequestPolicyMemberParams) (RequestPolicyMember, error) {
	var m RequestPolicyMember
	err := q.db.QueryRowContext(ctx, `-- name: InsertRequestPolicyMember :one
INSERT INTO request_policy_member (dimension, value, ordinal) VALUES (?, ?, ?) RETURNING dimension, value, ordinal
`, arg.Dimension, arg.Value, arg.Ordinal).Scan(&m.Dimension, &m.Value, &m.Ordinal)
	return m, err
}

func (q *Queries) DeleteRequestPolicyMembers(ctx context.Context) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM request_policy_member`)
	return err
}

func (q *Queries) DeleteRequestPolicyRules(ctx context.Context) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM request_policy_rule`)
	return err
}

type CountPolicyDimensionChargesParams struct {
	Dimension string
	Value     string
	CreatedAt int64
}

func (q *Queries) CountPolicyDimensionCharges(ctx context.Context, arg CountPolicyDimensionChargesParams) (int64, error) {
	var n int64
	err := q.db.QueryRowContext(ctx, `-- name: CountPolicyDimensionCharges :one
SELECT count(*) FROM policy_dimension_charge WHERE dimension = ? AND value = ? AND created_at > ?
`, arg.Dimension, arg.Value, arg.CreatedAt).Scan(&n)
	return n, err
}

func (q *Queries) CountPolicyDimensionChargesForRequest(ctx context.Context, requestID int64) (int64, error) {
	var n int64
	err := q.db.QueryRowContext(ctx, `-- name: CountPolicyDimensionChargesForRequest :one
SELECT count(*) FROM policy_dimension_charge WHERE request_id = ?
`, requestID).Scan(&n)
	return n, err
}

type RecordPolicyDimensionChargeParams struct {
	ID        int64
	Revision  int64
	Dimension string
	Value     string
	RequestID int64
	CreatedAt int64
}

func (q *Queries) RecordPolicyDimensionCharge(ctx context.Context, arg RecordPolicyDimensionChargeParams) (PolicyDimensionCharge, error) {
	var c PolicyDimensionCharge
	err := q.db.QueryRowContext(ctx, `-- name: RecordPolicyDimensionCharge :one
INSERT INTO policy_dimension_charge (id, revision, dimension, value, request_id, created_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(request_id, dimension, value) DO NOTHING RETURNING id, revision, dimension, value, request_id, created_at
`, arg.ID, arg.Revision, arg.Dimension, arg.Value, arg.RequestID, arg.CreatedAt).Scan(&c.ID, &c.Revision, &c.Dimension, &c.Value, &c.RequestID, &c.CreatedAt)
	return c, err
}

func scanExpansionCursor(row interface{ Scan(...any) error }) (RequestExpansionCursor, error) {
	var c RequestExpansionCursor
	err := row.Scan(&c.RequestID, &c.Revision, &c.PinnedSeason, &c.CursorEpisodeID, &c.SpentCalls, &c.UpdatedAt)
	return c, err
}

func (q *Queries) GetRequestExpansionCursor(ctx context.Context, requestID int64) (RequestExpansionCursor, error) {
	return scanExpansionCursor(q.db.QueryRowContext(ctx, `-- name: GetRequestExpansionCursor :one
SELECT request_id, revision, pinned_season, cursor_episode_id, spent_calls, updated_at FROM request_expansion_cursor WHERE request_id = ?
`, requestID))
}

type InsertRequestExpansionCursorParams struct {
	RequestID       int64
	Revision        int64
	PinnedSeason    int64
	CursorEpisodeID int64
	SpentCalls      int64
	UpdatedAt       int64
}

func (q *Queries) InsertRequestExpansionCursor(ctx context.Context, arg InsertRequestExpansionCursorParams) (RequestExpansionCursor, error) {
	return scanExpansionCursor(q.db.QueryRowContext(ctx, `-- name: InsertRequestExpansionCursor :one
INSERT INTO request_expansion_cursor (request_id, revision, pinned_season, cursor_episode_id, spent_calls, updated_at) VALUES (?, ?, ?, ?, ?, ?) RETURNING request_id, revision, pinned_season, cursor_episode_id, spent_calls, updated_at
`, arg.RequestID, arg.Revision, arg.PinnedSeason, arg.CursorEpisodeID, arg.SpentCalls, arg.UpdatedAt))
}

type AdvanceRequestExpansionCursorParams struct {
	CursorEpisodeID  int64
	UpdatedAt        int64
	RequestID        int64
	ExpectedRevision int64
}

func (q *Queries) AdvanceRequestExpansionCursor(ctx context.Context, arg AdvanceRequestExpansionCursorParams) (RequestExpansionCursor, error) {
	return scanExpansionCursor(q.db.QueryRowContext(ctx, `-- name: AdvanceRequestExpansionCursor :one
UPDATE request_expansion_cursor SET revision = revision + 1, cursor_episode_id = ?, spent_calls = spent_calls + 1, updated_at = ?
WHERE request_id = ? AND revision = ? RETURNING request_id, revision, pinned_season, cursor_episode_id, spent_calls, updated_at
`, arg.CursorEpisodeID, arg.UpdatedAt, arg.RequestID, arg.ExpectedRevision))
}

type InsertRequestExpansionTargetParams struct {
	RequestID int64
	EpisodeID int64
	CreatedAt int64
}

func (q *Queries) InsertRequestExpansionTarget(ctx context.Context, arg InsertRequestExpansionTargetParams) error {
	_, err := q.db.ExecContext(ctx, `-- name: InsertRequestExpansionTarget :exec
INSERT INTO request_expansion_target (request_id, episode_id, created_at) VALUES (?, ?, ?) ON CONFLICT(request_id, episode_id) DO NOTHING
`, arg.RequestID, arg.EpisodeID, arg.CreatedAt)
	return err
}

func (q *Queries) CountRequestExpansionTargets(ctx context.Context, requestID int64) (int64, error) {
	var n int64
	err := q.db.QueryRowContext(ctx, `-- name: CountRequestExpansionTargets :one
SELECT count(*) FROM request_expansion_target WHERE request_id = ?
`, requestID).Scan(&n)
	return n, err
}

// HouseholdRecoveryChoice is one append-only durable recovery
// choice (00051): the effective partition the owner picked under
// one restore epoch, digested over epoch, actor and partition.
type HouseholdRecoveryChoice struct {
	ID              int64
	Revision        int64
	RestoreEpoch    int64
	ActorID         int64
	PartitionJSON   string
	PartitionDigest string
	CreatedAt       int64
}

const insertRecoveryChoice = `-- name: InsertRecoveryChoice :one
INSERT INTO recovery_choice (id, revision, restore_epoch, actor_id, partition_json, partition_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id, revision, restore_epoch, actor_id, partition_json, partition_digest, created_at
`

type InsertRecoveryChoiceParams struct {
	ID              int64
	Revision        int64
	RestoreEpoch    int64
	ActorID         int64
	PartitionJSON   string
	PartitionDigest string
	CreatedAt       int64
}

func scanHouseholdRecoveryChoice(row interface{ Scan(...any) error }) (HouseholdRecoveryChoice, error) {
	var c HouseholdRecoveryChoice
	err := row.Scan(&c.ID, &c.Revision, &c.RestoreEpoch, &c.ActorID, &c.PartitionJSON, &c.PartitionDigest, &c.CreatedAt)
	return c, err
}

func (q *Queries) InsertRecoveryChoice(ctx context.Context, arg InsertRecoveryChoiceParams) (HouseholdRecoveryChoice, error) {
	return scanHouseholdRecoveryChoice(q.db.QueryRowContext(ctx, insertRecoveryChoice,
		arg.ID, arg.Revision, arg.RestoreEpoch, arg.ActorID, arg.PartitionJSON, arg.PartitionDigest, arg.CreatedAt))
}

const getLatestRecoveryChoice = `-- name: GetLatestRecoveryChoice :one
SELECT id, revision, restore_epoch, actor_id, partition_json, partition_digest, created_at FROM recovery_choice WHERE restore_epoch = ? ORDER BY id DESC LIMIT 1
`

func (q *Queries) GetLatestRecoveryChoice(ctx context.Context, restoreEpoch int64) (HouseholdRecoveryChoice, error) {
	return scanHouseholdRecoveryChoice(q.db.QueryRowContext(ctx, getLatestRecoveryChoice, restoreEpoch))
}

// HouseholdModuleState is the single durable household module row
// (00052): lifecycle state plus the revision each transition bumps.
// UpdatedBy is NULL for a system transition with no acting user.
type HouseholdModuleState struct {
	ModuleKey string
	State     string
	Revision  int64
	UpdatedAt int64
	UpdatedBy sql.NullInt64
}

const getHouseholdModuleState = `-- name: GetHouseholdModuleState :one
SELECT module_key, state, revision, updated_at, updated_by FROM household_module_state WHERE module_key = ?
`

func scanHouseholdModuleState(row interface{ Scan(...any) error }) (HouseholdModuleState, error) {
	var s HouseholdModuleState
	err := row.Scan(&s.ModuleKey, &s.State, &s.Revision, &s.UpdatedAt, &s.UpdatedBy)
	return s, err
}

func (q *Queries) GetHouseholdModuleState(ctx context.Context, moduleKey string) (HouseholdModuleState, error) {
	return scanHouseholdModuleState(q.db.QueryRowContext(ctx, getHouseholdModuleState, moduleKey))
}

const insertHouseholdModuleState = `-- name: InsertHouseholdModuleState :one
INSERT INTO household_module_state (module_key, state, revision, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?) RETURNING module_key, state, revision, updated_at, updated_by
`

type InsertHouseholdModuleStateParams struct {
	ModuleKey string
	State     string
	Revision  int64
	UpdatedAt int64
	UpdatedBy sql.NullInt64
}

func (q *Queries) InsertHouseholdModuleState(ctx context.Context, arg InsertHouseholdModuleStateParams) (HouseholdModuleState, error) {
	return scanHouseholdModuleState(q.db.QueryRowContext(ctx, insertHouseholdModuleState,
		arg.ModuleKey, arg.State, arg.Revision, arg.UpdatedAt, arg.UpdatedBy))
}

const updateHouseholdModuleState = `-- name: UpdateHouseholdModuleState :one
UPDATE household_module_state SET state = ?, revision = ?, updated_at = ?, updated_by = ?
WHERE module_key = ? AND revision = ? RETURNING module_key, state, revision, updated_at, updated_by
`

type UpdateHouseholdModuleStateParams struct {
	State            string
	Revision         int64
	UpdatedAt        int64
	UpdatedBy        sql.NullInt64
	ModuleKey        string
	ExpectedRevision int64
}

func (q *Queries) UpdateHouseholdModuleState(ctx context.Context, arg UpdateHouseholdModuleStateParams) (HouseholdModuleState, error) {
	return scanHouseholdModuleState(q.db.QueryRowContext(ctx, updateHouseholdModuleState,
		arg.State, arg.Revision, arg.UpdatedAt, arg.UpdatedBy, arg.ModuleKey, arg.ExpectedRevision))
}
