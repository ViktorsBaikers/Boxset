-- Canonical selection identity reads. Writes live with the version model in
-- versions.sql; these reads serve the selection consumers.

-- name: GetLibrarySelection :one
SELECT * FROM library_selection WHERE id = ? AND revision = ?;

-- name: ListLibrarySelectionItems :many
SELECT * FROM library_selection_item
WHERE selection_id = ? AND selection_revision = ? AND ordinal > ? ORDER BY ordinal LIMIT ?;
