-- name: InsertCatalogueGeneration :one
INSERT INTO file_catalogue_generation (root_path, state, created_at)
VALUES (?, 'staging', ?)
RETURNING id;

-- name: CompleteCatalogueGeneration :execrows
UPDATE file_catalogue_generation
SET state = 'complete', completed_at = ?, entry_count = ?, candidate_count = ?, unknown_count = ?
WHERE id = ? AND state = 'staging';

-- name: FailCatalogueGeneration :execrows
UPDATE file_catalogue_generation
SET state = ?, completed_at = ?, entry_count = ?, candidate_count = ?, unknown_count = ?
WHERE id = ? AND state = 'staging';

-- name: ActivateCatalogueGeneration :execrows
UPDATE file_catalogue_generation
SET activated_at = ?
WHERE id = ? AND state = 'complete' AND activated_at IS NULL;

-- name: GetCatalogueGeneration :one
SELECT * FROM file_catalogue_generation WHERE id = ?;

-- name: GetActiveCatalogueGeneration :one
SELECT * FROM file_catalogue_generation
WHERE state = 'complete' AND activated_at IS NOT NULL
ORDER BY activated_at DESC, id DESC
LIMIT 1;

-- name: InsertFileObservation :one
INSERT INTO file_observation (generation_id, raw_relative_path, path_key, size_bytes, mtime_ns, kind, classification, observed_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetFileObservationByGenerationPath :one
SELECT * FROM file_observation
WHERE generation_id = ? AND raw_relative_path = ?;

-- name: ListFileObservations :many
SELECT * FROM file_observation
WHERE generation_id = ?
ORDER BY id
LIMIT ? OFFSET ?;

-- name: CountFileObservations :one
SELECT COUNT(*) FROM file_observation WHERE generation_id = ?;
