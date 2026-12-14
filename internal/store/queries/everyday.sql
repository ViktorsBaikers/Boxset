-- name: GetEverydayPreference :one
SELECT subject_key, subject_kind, user_id, bypass_scope_digest, revision, display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at
FROM everyday_preference WHERE subject_key = ?;

-- name: InsertEverydayPreference :one
INSERT INTO everyday_preference (subject_key, subject_kind, user_id, bypass_scope_digest, revision, display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING subject_key, subject_kind, user_id, bypass_scope_digest, revision, display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at;

-- name: CASEverydayPreferenceZone :one
UPDATE everyday_preference SET calendar_zone = ?, revision = revision + 1, updated_at = ?
WHERE subject_key = ? AND revision = ?
RETURNING subject_key, subject_kind, user_id, bypass_scope_digest, revision, display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at;

-- name: CASEverydayPreference :one
UPDATE everyday_preference SET display_language = ?, calendar_zone = ?, single_key_enabled = ?, first_weekday = ?, week_header_key = ?, revision = revision + 1, updated_at = ?
WHERE subject_key = ? AND revision = ?
RETURNING subject_key, subject_kind, user_id, bypass_scope_digest, revision, display_language, calendar_zone, single_key_enabled, first_weekday, week_header_key, updated_at;

-- name: ListEverydayShortcuts :many
SELECT subject_key, command, ordinal, key, modifier_mask, enabled
FROM everyday_shortcut WHERE subject_key = ? ORDER BY ordinal;

-- name: DeleteEverydayShortcuts :exec
DELETE FROM everyday_shortcut WHERE subject_key = ?;

-- name: InsertEverydayShortcut :one
INSERT INTO everyday_shortcut (subject_key, command, ordinal, key, modifier_mask, enabled)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING subject_key, command, ordinal, key, modifier_mask, enabled;

-- name: FindEverydayRequest :one
SELECT subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state, result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at
FROM everyday_request
WHERE subject_key = ? AND operation = ? AND request_id = ?;

-- name: InsertEverydayRequest :one
INSERT INTO everyday_request (subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state, result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at)
VALUES (?, ?, ?, ?, ?, ?, 'completed', ?, ?, ?, ?, ?, 1, ?, ?, ?)
RETURNING subject_key, operation, resource_kind, resource_key, request_id, payload_digest, state, result_namespace, result_id, result_revision, result_digest, result_kind, result_schema, result_status, result_body, created_at;
