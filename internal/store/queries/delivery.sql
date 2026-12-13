-- name: GetDeliveryConfig :one
SELECT * FROM delivery_config WHERE id = 1;

-- name: InsertDeliveryIntent :one
INSERT INTO delivery_intent (id, revision, request_id, operation_id, state, created_at)
VALUES (?, ?, ?, ?, 'queued', ?) RETURNING *;

-- name: GetDeliveryIntentForRequest :one
SELECT * FROM delivery_intent WHERE request_id = ?;

-- name: InsertDeliveryHandoff :one
INSERT INTO delivery_handoff (id, revision, intent_id, recipient_user_id, state, created_at)
VALUES (?, ?, ?, ?, 'pending', ?) RETURNING *;

-- name: ListDeliveryHandoffs :many
SELECT * FROM delivery_handoff WHERE intent_id = ? ORDER BY recipient_user_id;

-- name: ListActiveAdminIDs :many
SELECT id FROM "user" WHERE role = 'admin' AND disabled = 0 ORDER BY id;
