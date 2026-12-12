-- name: InsertConnection :one
INSERT INTO connection (kind, name, url, private, enabled, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, 1, ?, ?)
RETURNING id;

-- name: GetConnection :one
SELECT * FROM connection WHERE id = ?;

-- name: ListConnections :many
SELECT * FROM connection ORDER BY id;

-- name: UpdateConnection :execrows
UPDATE connection
SET name = ?, url = ?, private = ?, enabled = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: DeleteConnection :execrows
DELETE FROM connection WHERE id = ?;

-- name: InsertConnectionTarget :exec
INSERT INTO connection_target (connection_id, scheme, host, port, pin, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (connection_id) DO UPDATE SET
    scheme = excluded.scheme, host = excluded.host, port = excluded.port,
    pin = excluded.pin, updated_at = excluded.updated_at;

-- name: GetConnectionTarget :one
SELECT * FROM connection_target WHERE connection_id = ?;

-- name: InsertConnectionSecret :exec
INSERT INTO connection_secret (connection_id, secret_id, version, purpose, key_id, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (connection_id) DO UPDATE SET
    secret_id = excluded.secret_id, version = excluded.version,
    purpose = excluded.purpose, key_id = excluded.key_id, updated_at = excluded.updated_at;

-- name: GetConnectionSecret :one
SELECT * FROM connection_secret WHERE connection_id = ?;

-- name: DeleteConnectionSecret :exec
DELETE FROM connection_secret WHERE connection_id = ?;

-- name: InsertConnectionAttempt :one
INSERT INTO connection_attempt (connection_id, kind, status, reason, status_code, actual_pin, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetConnectionAttempt :one
SELECT * FROM connection_attempt WHERE id = ?;

-- name: LatestConnectionAttempt :one
SELECT * FROM connection_attempt WHERE connection_id = ? ORDER BY id DESC LIMIT 1;
