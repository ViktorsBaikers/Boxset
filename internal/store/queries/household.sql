-- name: FindHouseholdAccountCreateOperation :one
SELECT * FROM household_operation
WHERE installation_ref = ? AND operation_code = 'account_create' AND request_id = ?
  AND ((subject_kind = 'user' AND subject_user_id = ?) OR (subject_kind = 'local_bypass' AND qualified_bypass_scope = ?))
ORDER BY id LIMIT 2;

-- name: FindHouseholdOperation :one
SELECT * FROM household_operation
WHERE installation_ref = ? AND subject_kind = 'user' AND subject_user_id = ? AND operation_code = ? AND request_id = ?
ORDER BY id LIMIT 2;

-- name: InsertHouseholdOperation :one
INSERT INTO household_operation (id, revision, installation_ref, subject_kind, subject_user_id, qualified_bypass_scope, operation_code, resource_namespace, resource_id, request_id, payload_digest, digest_key_id, state, result_namespace, result_id, result_revision, result_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetHouseholdOperation :one
SELECT * FROM household_operation WHERE id = ?;
