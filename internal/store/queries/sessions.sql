-- name: LoginUser :one
SELECT id, username, username_key, password_phc, role, disabled, revision, created_at
FROM user WHERE username_key = ?;

-- name: CreateSession :one
INSERT INTO session (token_sha256, user_id, epoch, revision, created_at, expires_at)
VALUES (?, ?, ?, 1, ?, ?) RETURNING id;

-- name: ReadSession :one
SELECT s.id, s.token_sha256, s.epoch, s.revision AS credential_revision, s.expires_at,
       u.id AS user_id, u.username, u.role, u.disabled, u.revision AS user_revision, u.created_at,
       i.install_id, i.restore_epoch, c.permission_revision, c.identity_config_revision
FROM session s JOIN user u ON u.id = s.user_id JOIN installation i ON i.id = 1 CROSS JOIN auth_current_config c
WHERE s.token_sha256 = ?;

-- name: ExtendSession :exec
UPDATE session SET expires_at = sqlc.arg(expires_at) WHERE token_sha256 = sqlc.arg(token_sha256) AND expires_at < sqlc.arg(expires_at);

-- name: DeleteSession :exec
DELETE FROM session WHERE token_sha256 = ?;
