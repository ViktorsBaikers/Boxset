-- name: InsertCompatID :execrows
INSERT INTO compat_id (kind, canonical_id, created_at)
VALUES (?, ?, ?)
ON CONFLICT (kind, canonical_id) DO NOTHING;

-- name: GetCompatWireID :one
SELECT wire_id FROM compat_id WHERE kind = ? AND canonical_id = ?;

-- name: CreateCompatKey :one
INSERT INTO compat_key (key_sha256, user_id, scope, revision, created_at)
VALUES (?, ?, ?, 1, ?) RETURNING id;

-- name: ReadCompatKey :one
SELECT k.id, k.key_sha256, k.scope, k.revoked_at, k.revision AS credential_revision,
       u.id AS user_id, u.username, u.role, u.disabled, u.revision AS user_revision, u.created_at
FROM compat_key k JOIN user u ON u.id = k.user_id
WHERE k.key_sha256 = ?;

-- name: RevokeCompatKey :execrows
UPDATE compat_key SET revoked_at = ?, revision = revision + 1
WHERE key_sha256 = ? AND revoked_at IS NULL;

-- name: CreateCompatOperation :one
INSERT INTO compat_operation (scope_key, operation_key, payload_hash, state, result_json, reason_code, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: ReadCompatOperation :one
SELECT id, scope_key, operation_key, payload_hash, state, result_json, reason_code, created_at, updated_at
FROM compat_operation
WHERE scope_key = ? AND operation_key = ?;

-- name: CreateCompatImportFile :one
INSERT INTO compat_import_file (operation_id, ordinal, client_key, download_key, slot_id, path, state, receipt_json, reason_code)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: ReadCompatImportFiles :many
SELECT id, operation_id, ordinal, client_key, download_key, slot_id, path, state, receipt_json, reason_code
FROM compat_import_file
WHERE operation_id = ?
ORDER BY ordinal;

-- name: UpsertCompatIndexer :one
INSERT INTO compat_indexer (source_url, external_id, fields_json, revision, created_at, updated_at)
VALUES (?, ?, ?, 1, ?, ?)
ON CONFLICT (source_url, external_id) DO UPDATE
SET fields_json = excluded.fields_json, revision = compat_indexer.revision + 1, updated_at = excluded.updated_at
RETURNING id;

-- name: ReadCompatIndexer :one
SELECT id, source_url, external_id, fields_json, revision, created_at, updated_at
FROM compat_indexer
WHERE source_url = ? AND external_id = ?;

-- name: UpsertCompatIndexerMembership :execrows
INSERT INTO compat_indexer_membership (persona_key, indexer_id, created_at)
VALUES (?, ?, ?)
ON CONFLICT (persona_key, indexer_id) DO NOTHING;

-- name: DeleteCompatIndexerMembership :execrows
DELETE FROM compat_indexer_membership
WHERE persona_key = ? AND indexer_id = ?;

-- name: UpsertCompatConfigScope :one
INSERT INTO compat_config_scope (scope_key, managed_json, durable_location, conflict_state, reapply_count, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT (scope_key) DO UPDATE
SET managed_json = excluded.managed_json, durable_location = excluded.durable_location,
    conflict_state = excluded.conflict_state, reapply_count = excluded.reapply_count,
    updated_at = excluded.updated_at
RETURNING scope_key;

-- name: ReadCompatConfigScope :one
SELECT scope_key, managed_json, durable_location, conflict_state, reapply_count, updated_at
FROM compat_config_scope
WHERE scope_key = ?;

-- name: CreateCompatExtract :one
INSERT INTO compat_extract (operation_id, extractor, readiness, deadline_at, strikes, reason_code, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id;

-- name: UpdateCompatExtractReadiness :execrows
UPDATE compat_extract SET readiness = ?, strikes = ?, reason_code = ?, updated_at = ?
WHERE id = ?;
