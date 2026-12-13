-- name: ReadCompatImportSlot :one
SELECT id, title_id, slot_key FROM slot WHERE id = ?;

-- name: UpdateCompatOperationState :execrows
UPDATE compat_operation SET state = ?, result_json = ?, reason_code = ?, updated_at = ?
WHERE id = ?;

-- name: UpdateCompatImportFileState :execrows
UPDATE compat_import_file SET state = ?, receipt_json = ?, reason_code = ?
WHERE id = ? AND operation_id = ?;
