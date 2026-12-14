-- name: ListSettingsClientConfigs :many
SELECT id, kind, revision, implementation FROM client_config
WHERE id > ?
ORDER BY id
LIMIT ?;

-- name: CountSettingsClientConfigs :one
SELECT COUNT(*) FROM client_config;

-- name: ListSettingsClientOperations :many
SELECT id, params, state, revision, created_at, updated_at
FROM job
WHERE kind = 'client.config' AND class = 'required'
  AND json_extract(params, '$.client_id') = ?
  AND id < ?
ORDER BY id DESC
LIMIT ?;

-- name: GetSettingsClientOperation :one
SELECT id, params, state, revision, created_at, updated_at
FROM job
WHERE kind = 'client.config' AND class = 'required' AND id = ?;
