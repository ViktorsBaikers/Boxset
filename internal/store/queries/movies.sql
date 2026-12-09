-- Movie wanted pages. The predicate is the canonical selected-slot fact: an
-- addressed library membership, a monitored movie and slot, and one stored
-- media state that is exactly missing or exactly upgrade. A NULL or unknown
-- state never becomes a wanted row. The count and the page use the same
-- predicate, so a terminal page still reports the full filtered total and the
-- collection revision.

-- name: CountWantedMovieStates :one
SELECT CAST(count(*) AS INTEGER) AS total,
       COALESCE(MAX(t.revision + mp.revision + r.revision), 0) + 1 AS collection_revision
FROM title t
JOIN slot s ON s.title_id = t.id
JOIN movie_policy mp ON mp.title_id = t.id
JOIN movie_membership mm ON mm.title_id = t.id AND mm.library_id = ?
JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
WHERE t.kind = 'movie'
  AND mp.monitored = 1
  AND s.monitored = 1
  AND ((? = 'missing' AND s.media_state = 'missing')
    OR (? = 'cutoff_unmet' AND s.media_state = 'upgrade'));

-- name: ListWantedMovieStates :many
SELECT t.id, t.name, t.year, t.metadata_state, t.revision, t.name_unavailable_reason,
       s.id, s.monitored, s.profile, COALESCE(s.media_state, ''), COALESCE(s.size_bytes, 0),
       r.on_disk, r.missing, r.revision
FROM title t
JOIN slot s ON s.title_id = t.id
JOIN movie_policy mp ON mp.title_id = t.id
JOIN movie_membership mm ON mm.title_id = t.id AND mm.library_id = ?
JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
WHERE t.kind = 'movie'
  AND mp.monitored = 1
  AND s.monitored = 1
  AND ((? = 'missing' AND s.media_state = 'missing')
    OR (? = 'cutoff_unmet' AND s.media_state = 'upgrade'))
  AND (t.id > ? OR (t.id = ? AND s.id > ?))
ORDER BY t.id ASC, s.id ASC
LIMIT ?;
