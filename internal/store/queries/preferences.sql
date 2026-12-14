-- Current-user five-field preferences. The user_preference and
-- preference_request tables land with the next migration ordinal; sqlc
-- generation stays blocked until that migration is admitted (see the
-- SLICE-021 evidence: durable tables blocked on ordinal widening).

-- name: GetUserPreference :one
SELECT subject_key, user_id, revision, theme, density, reduced_motion, language, advanced, updated_at
FROM user_preference WHERE subject_key = ?;

-- name: InsertUserPreference :exec
INSERT INTO user_preference (subject_key, user_id, revision, theme, density, reduced_motion, language, advanced, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: CASUserPreference :execrows
UPDATE user_preference
SET revision = ?, theme = ?, density = ?, reduced_motion = ?, language = ?, advanced = ?, updated_at = ?
WHERE subject_key = ? AND revision = ?;

-- name: FindPreferenceRequest :one
SELECT payload_digest, result_revision, theme, density, reduced_motion, language, advanced
FROM preference_request WHERE subject_key = ? AND request_id = ?;

-- name: InsertPreferenceRequest :exec
INSERT INTO preference_request (subject_key, request_id, payload_digest, result_revision, theme, density, reduced_motion, language, advanced, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
