-- name: ListConnectionAttempts :many
SELECT a.id, a.connection_id, a.kind, a.status, a.reason, a.status_code, a.actual_pin, a.created_at
FROM connection_attempt a
ORDER BY a.id DESC
LIMIT ?;
