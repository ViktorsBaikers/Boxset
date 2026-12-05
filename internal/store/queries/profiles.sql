-- Canonical quality profiles. A profile's name is immutable; the editable facts
-- are the ordered quality rows, the cutoff quality name and the size bounds.

-- name: ListProfiles :many
SELECT id, name, cutoff, size_min_mib, size_max_mib, revision, created_at, updated_at
FROM profile ORDER BY id;

-- name: GetProfile :one
SELECT id, name, cutoff, size_min_mib, size_max_mib, revision, created_at, updated_at
FROM profile WHERE name = ?;

-- name: GetProfileQuality :many
SELECT profile_id, position, quality, allowed, custom_format_score
FROM profile_quality WHERE profile_id = ? ORDER BY position;

-- name: InsertProfile :one
INSERT INTO profile (name, cutoff, size_min_mib, size_max_mib, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, 1, ?, ?)
RETURNING id;

-- name: InsertProfileQuality :exec
INSERT INTO profile_quality (profile_id, position, quality, allowed, custom_format_score)
VALUES (?, ?, ?, ?, ?);

-- name: UpdateProfile :one
UPDATE profile SET cutoff = ?, size_min_mib = ?, size_max_mib = ?,
    revision = revision + 1, updated_at = ?
WHERE name = ? AND revision = ?
RETURNING id, name, cutoff, size_min_mib, size_max_mib, revision, created_at, updated_at;

-- name: DeleteProfileQuality :exec
DELETE FROM profile_quality WHERE profile_id = ?;

-- name: CountProfiles :one
SELECT count(*) FROM profile;
