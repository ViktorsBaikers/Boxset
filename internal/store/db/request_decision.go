package db

import "context"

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
