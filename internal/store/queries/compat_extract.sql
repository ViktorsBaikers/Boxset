-- name: ReadCompatExtractByOperation :one
SELECT id, operation_id, extractor, readiness, deadline_at, strikes, reason_code, updated_at
FROM compat_extract
WHERE operation_id = ?
ORDER BY id DESC LIMIT 1;
