-- name: CreateAPIKey :one
INSERT INTO api_key (token_sha256, user_id, name, scope, epoch, revision, created_at)
VALUES (?, ?, ?, ?, ?, 1, ?) RETURNING id;

-- name: ReadAPIKey :one
SELECT k.id, k.token_sha256, k.scope, k.epoch, k.last_used_at, k.revision AS credential_revision,
       u.id AS user_id, u.username, u.role, u.disabled, u.revision AS user_revision, u.created_at,
       i.install_id, i.restore_epoch, c.permission_revision, c.identity_config_revision
FROM api_key k JOIN user u ON u.id = k.user_id JOIN installation i ON i.id = 1 CROSS JOIN auth_current_config c
WHERE k.token_sha256 = ?;

-- name: RevokeAPIKey :one
DELETE FROM api_key WHERE id = ? RETURNING token_sha256;

-- name: TouchAPIKey :execrows
UPDATE api_key SET last_used_at = sqlc.arg(last_used_at)
WHERE token_sha256 = sqlc.arg(token_sha256)
  AND epoch = sqlc.arg(epoch)
  AND epoch = (SELECT restore_epoch FROM installation WHERE id = 1)
  AND last_used_at < sqlc.arg(last_used_at);
