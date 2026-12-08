-- Canonical retained releases and the artifacts a release points at. The release
-- body column is the complete canonical value a later engine consumes; the cache
-- row keeps the exact source and query relationship it was observed under.

-- name: InsertReleaseArtifact :one
INSERT INTO release_artifact (kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetReleaseArtifact :one
SELECT id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at
FROM release_artifact WHERE id = ?;

-- The source/key binding is immutable. A caller checks the row in the same write
-- transaction and this store has one writer, so a conflict is unreachable; if it
-- ever happened it would fail closed instead of rewriting the retained binding.
-- name: InsertRelease :one
INSERT INTO release_cache (source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateReleaseBody :exec
UPDATE release_cache SET protocol = ?, name = ?, artifact_id = ?, body = ? WHERE id = ?;

-- name: GetRelease :one
SELECT id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at
FROM release_cache WHERE id = ?;

-- name: GetReleaseBySourceKey :one
SELECT id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at
FROM release_cache WHERE source_id = ? AND key = ?;

-- name: InsertReleaseSearchResult :exec
INSERT INTO release_search_result (search_id, release_id, position)
VALUES (?, ?, ?)
ON CONFLICT DO NOTHING;

-- name: ListSearchResults :many
SELECT r.id, r.source_id, r.search_id, r.query_id, r.key, r.revision, r.protocol, r.name, r.artifact_id, r.body, r.created_at
FROM release_search_result s
JOIN release_cache r ON r.id = s.release_id
WHERE s.search_id = ?
ORDER BY s.position;

-- name: GetReleaseArtifactForRelease :one
SELECT a.id, a.kind, a.sha256, a.infohash_v1, a.infohash_v2, a.size_bytes, a.expires_at, a.staging, a.locator, a.decoded_length, a.created_at
FROM release_cache r
JOIN release_artifact a ON a.id = r.artifact_id
WHERE r.id = ?;

-- The artifact seal is written once, from the validated spool. A row already
-- carrying a digest is never rewritten by a second fetch.
-- name: SealReleaseArtifact :execrows
UPDATE release_artifact SET
    sha256 = ?, infohash_v1 = ?, infohash_v2 = ?, size_bytes = ?, decoded_length = ?,
    staging = 'validated'
WHERE id = ? AND staging IN ('unknown', 'staging') AND sha256 IS NULL;
