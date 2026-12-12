-- name: GetOpsUpdate :one
SELECT channel, revision, state, current_version, available_version, source,
       checked_at, source_revision, reason_code, request_id
FROM ops_update WHERE channel = ?;

-- name: FindOpsRequest :one
SELECT installation_epoch, principal_ref, operation, request_id, payload_sha256,
       state, job_id, resource_id, created_at, revision
FROM ops_request
WHERE installation_epoch = ? AND principal_ref = ? AND operation = ? AND request_id = ?;

-- name: InsertOpsRequest :exec
INSERT INTO ops_request (
    installation_epoch, principal_ref, operation, request_id, payload_sha256,
    state, job_id, resource_id, created_at, revision
) VALUES (?, ?, ?, ?, ?, 'accepted', NULL, ?, ?, 1);

-- name: CASOpsUpdate :execrows
UPDATE ops_update
SET state = ?, available_version = ?, checked_at = ?, source_revision = ?,
    reason_code = ?, request_id = ?, revision = revision + 1
WHERE channel = ? AND revision = ? AND state = ?;

-- name: CompleteOpsRequest :execrows
UPDATE ops_request SET state = 'completed', revision = revision + 1
WHERE installation_epoch = ? AND principal_ref = ? AND operation = ?
  AND request_id = ? AND state = 'accepted';

-- name: RetireOpsRequest :execrows
UPDATE ops_request SET state = 'retired', revision = revision + 1
WHERE installation_epoch = ? AND principal_ref = ? AND operation = ?
  AND request_id = ? AND state = 'completed';
