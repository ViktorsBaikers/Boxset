-- name: InsertClientConfig :exec
INSERT INTO client_config (
    id, revision, kind, name, enabled, protocol, priority,
    implementation, version, api_version,
    origin_scheme, origin_host, origin_port, tls_pin_spki,
    category, scope_revision, settings,
    remove_completed_downloads, remove_failed_downloads,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetClientConfigByID :one
SELECT
    id, revision, kind, name, enabled, protocol, priority,
    implementation, version, api_version,
    origin_scheme, origin_host, origin_port, tls_pin_spki,
    category, scope_revision, settings,
    remove_completed_downloads, remove_failed_downloads,
    created_at, updated_at
FROM client_config WHERE id = ?;

-- name: CASClientConfig :execrows
UPDATE client_config SET
    revision = ?,
    name = ?,
    enabled = ?,
    priority = ?,
    origin_scheme = ?,
    origin_host = ?,
    origin_port = ?,
    tls_pin_spki = ?,
    category = ?,
    scope_revision = ?,
    settings = ?,
    remove_completed_downloads = ?,
    remove_failed_downloads = ?,
    updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertClientConfigSchema :exec
INSERT INTO client_config_schema (
    client_id, revision, digest, implementation, version, api_version, fields
) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetClientConfigSchema :one
SELECT client_id, revision, digest, implementation, version, api_version, fields
FROM client_config_schema WHERE client_id = ?;

-- name: InsertClientConfigCapability :exec
INSERT INTO client_config_capability (client_id, revision, digest, payload, tested_at)
VALUES (?, ?, ?, ?, ?);

-- name: UpsertClientConfigCapability :exec
INSERT INTO client_config_capability (client_id, revision, digest, payload, tested_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (client_id) DO UPDATE SET
    revision = excluded.revision,
    digest = excluded.digest,
    payload = excluded.payload,
    tested_at = excluded.tested_at;

-- name: GetClientConfigCapability :one
SELECT client_id, revision, digest, payload, tested_at
FROM client_config_capability WHERE client_id = ?;

-- name: InsertClientConfigCredential :exec
INSERT INTO client_config_credential (client_id, field, secret_id, secret_version, purpose)
VALUES (?, ?, ?, ?, ?);

-- name: DeleteClientConfigCredential :execrows
DELETE FROM client_config_credential WHERE client_id = ? AND field = ?;

-- name: GetClientConfigCredential :one
SELECT client_id, field, secret_id, secret_version, purpose
FROM client_config_credential WHERE client_id = ? AND field = ?;

-- name: ListClientConfigCredentials :many
SELECT client_id, field, secret_id, secret_version, purpose
FROM client_config_credential WHERE client_id = ? ORDER BY field;

-- name: InsertClientConfigSavedPolicy :exec
INSERT INTO client_config_saved_policy (
    client_id, branch, revision, config_revision, subject_kind, subject_id,
    installation_id, restore_epoch, scope_revision, scope_digest,
    source_contract_sha256, capability_digest, effect, provenance_digest
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetClientConfigSavedPolicy :one
SELECT
    client_id, branch, revision, config_revision, subject_kind, subject_id,
    installation_id, restore_epoch, scope_revision, scope_digest,
    source_contract_sha256, capability_digest, effect, provenance_digest
FROM client_config_saved_policy WHERE client_id = ? AND branch = ?;

-- name: FindClientConfigRequest :one
SELECT id, params, state
FROM job
WHERE kind = 'client.config' AND class = 'required' AND dedupe_key = ?
ORDER BY id LIMIT 1;

-- name: GetClientConfigReceiptByID :one
SELECT id, params, state
FROM job
WHERE id = ? AND kind = 'client.config' AND class = 'required';
