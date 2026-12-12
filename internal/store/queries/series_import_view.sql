-- name: GetEpisodeFulfillmentSlotEpisode :one
SELECT se.monitored, se.state, se.size_bytes, e.season, e.number
FROM slot_episode se
JOIN episode e ON e.id = se.episode_id AND e.title_id = se.title_id
WHERE se.title_id = ? AND se.slot_id = ? AND se.episode_id = ?;

-- name: GetEpisodeFulfillmentWanted :one
SELECT row_revision, desired, available, remaining, state, COALESCE(reason, '') AS reason_text
FROM series_wanted_projection
WHERE title_id = ? AND slot_id = ? AND episode_id = ?;

-- name: ListEpisodeFulfillmentFiles :many
SELECT DISTINCT f.id, f.relative_path, f.size_bytes
FROM episode_file_part p
JOIN file f ON f.id = p.file_id
WHERE p.title_id = ? AND p.slot_id = ? AND p.episode_id = ? AND f.id > ?
ORDER BY f.id
LIMIT ?;

-- name: CountEpisodeFulfillmentFiles :one
SELECT count(DISTINCT f.id) AS total
FROM episode_file_part p
JOIN file f ON f.id = p.file_id
WHERE p.title_id = ? AND p.slot_id = ? AND p.episode_id = ?;

-- name: ListEpisodeFulfillmentHistory :many
SELECT DISTINCT h.id, h.event_time, h.indexer_name, m.file_path
FROM download_history_mapping m
JOIN download_history h ON h.id = m.history_id
WHERE m.title_id = ? AND m.episode_id = ? AND h.slot_id = ? AND h.id > ?
ORDER BY h.id
LIMIT ?;

-- name: CountEpisodeFulfillmentHistory :one
SELECT count(DISTINCT h.id) AS total
FROM download_history_mapping m
JOIN download_history h ON h.id = m.history_id
WHERE m.title_id = ? AND m.episode_id = ? AND h.slot_id = ?;
