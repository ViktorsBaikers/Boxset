-- name: InsertHouseholdRequest :one
INSERT INTO household_request (id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetHouseholdRequest :one
SELECT * FROM household_request WHERE id = ?;

-- name: FindOpenRequestForSlot :one
SELECT * FROM household_request WHERE slot_id = ? AND status IN ('requested', 'awaiting_approval') ORDER BY id LIMIT 1;

-- name: ListHouseholdRequestsForUser :many
SELECT r.* FROM household_request r
WHERE r.created_by = ? OR EXISTS (SELECT 1 FROM request_need_link l WHERE l.request_id = r.id AND l.user_id = ?)
ORDER BY r.id DESC LIMIT ?;

-- name: GetRequestLinkForUser :one
SELECT * FROM request_need_link WHERE request_id = ? AND user_id = ?;

-- name: InsertRequestNeedLink :one
INSERT INTO request_need_link (request_id, need_id, user_id, linked, created_at)
VALUES (?, ?, ?, ?, ?) RETURNING *;

-- name: ListRequestLinks :many
SELECT * FROM request_need_link WHERE request_id = ? ORDER BY created_at, need_id;

-- name: DecideHouseholdRequest :one
UPDATE household_request SET status = ?, reason_code = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ? RETURNING *;

-- name: InsertRequestDecision :one
INSERT INTO request_decision (id, revision, request_id, decider_id, decision, note, client_request_id, request_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetRequestDecision :one
SELECT * FROM request_decision WHERE request_id = ?;

-- name: GetRequestDecisionByClient :one
SELECT * FROM request_decision WHERE decider_id = ? AND client_request_id = ?;

-- name: GetRequestLimitPolicy :one
SELECT * FROM request_policy WHERE id = 1;

-- name: CountRequestLimitAdmissions :one
SELECT count(*) FROM limit_charge WHERE user_id = ? AND created_at > ?;

-- name: GetRequestLimitCharge :one
SELECT * FROM limit_charge WHERE request_id = ?;

-- name: RecordRequestLimitCharge :one
INSERT INTO limit_charge (id, revision, user_id, request_id, created_at)
VALUES (?, ?, ?, ?, ?) RETURNING *;

-- name: UpsertRequestPolicy :one
INSERT INTO request_policy (id, revision, enabled, max_admissions, window_seconds)
VALUES (1, 1, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET revision = revision + 1, enabled = excluded.enabled, max_admissions = excluded.max_admissions, window_seconds = excluded.window_seconds
RETURNING *;
