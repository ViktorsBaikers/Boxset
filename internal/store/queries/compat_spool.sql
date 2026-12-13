-- name: ReadCollectionRevision :one
SELECT revision FROM collection_revision WHERE name = ?;

-- name: EnsureCollectionRevision :execrows
INSERT INTO collection_revision (name, revision) VALUES (?, 1)
ON CONFLICT (name) DO NOTHING;

-- name: BumpCollectionRevision :execrows
UPDATE collection_revision SET revision = revision + 1 WHERE name = ?;

-- name: ListRepresentedTitles :many
SELECT t.id, t.metadata_id, t.kind, t.name,
       s.id AS slot_id, s.slot_key, s.label, s.profile, s.monitored,
       s.media_state, s.size_bytes
FROM title t
JOIN slot s ON s.title_id = t.id
WHERE s.slot_key = ?
ORDER BY t.id;
