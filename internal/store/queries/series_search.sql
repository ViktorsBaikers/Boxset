-- name: ListSeriesSearchTargets :many
SELECT e.id, e.season, e.number
FROM episode e
JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
WHERE e.title_id = ? AND se.slot_id = ?
  AND se.monitored = 1 AND se.state IN ('missing', 'upgrade')
ORDER BY e.season, e.number, e.id;

-- name: GetSeriesSearchTitleName :one
SELECT name FROM title WHERE id = ? AND kind = 'series';
