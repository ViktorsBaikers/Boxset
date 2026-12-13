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
