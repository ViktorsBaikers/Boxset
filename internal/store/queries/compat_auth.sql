-- name: ReadCompatKeyForAuth :one
SELECT k.id, k.key_sha256, k.scope, k.revoked_at, k.revision AS credential_revision,
       u.id AS user_id, u.username, u.role, u.disabled, u.revision AS user_revision, u.created_at,
       i.install_id, i.restore_epoch, c.permission_revision, c.identity_config_revision
FROM compat_key k JOIN user u ON u.id = k.user_id JOIN installation i ON i.id = 1 CROSS JOIN auth_current_config c
WHERE k.key_sha256 = ?;

-- name: CompatKeyUser :one
SELECT id, username, role, disabled FROM user WHERE username_key = ?;

-- name: RevokeCompatKeyByID :execrows
UPDATE compat_key SET revoked_at = ?, revision = revision + 1
WHERE id = ? AND revoked_at IS NULL;
