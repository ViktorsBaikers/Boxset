-- name: ReadPersonaSlotKey :one
SELECT slot_key FROM persona WHERE key = ?;

-- name: ReadPersonaSlotRow :one
SELECT id, title_id, slot_key, label, profile, monitored, media_state, size_bytes
FROM slot
WHERE title_id = ? AND slot_key = ?;

-- name: ListPersonaSlotFiles :many
SELECT id, root_key, relative_path, size_bytes
FROM file
WHERE slot_id = ?
ORDER BY id;

-- name: ListPersonaSlotEpisodes :many
SELECT se.episode_id, e.season, e.number, se.monitored, se.state, se.size_bytes
FROM slot_episode se
JOIN episode e ON e.id = se.episode_id
WHERE se.slot_id = ?
ORDER BY se.episode_id;
