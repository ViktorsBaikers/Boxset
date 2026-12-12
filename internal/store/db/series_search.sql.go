// Generated from queries/series_search.sql; kept in the same sqlc output
// shape as the neighbouring files (the pinned sqlc cannot parse the older
// migration corpus, so this file is maintained beside its source query).
// source: series_search.sql

package db

import (
	"context"
)

const getSeriesSearchTitleName = `-- name: GetSeriesSearchTitleName :one
SELECT name FROM title WHERE id = ? AND kind = 'series'
`

func (q *Queries) GetSeriesSearchTitleName(ctx context.Context, id int64) (string, error) {
	row := q.db.QueryRowContext(ctx, getSeriesSearchTitleName, id)
	var name string
	err := row.Scan(&name)
	return name, err
}

const listSeriesSearchTargets = `-- name: ListSeriesSearchTargets :many
SELECT e.id, e.season, e.number
FROM episode e
JOIN slot_episode se ON se.episode_id = e.id AND se.title_id = e.title_id
WHERE e.title_id = ? AND se.slot_id = ?
  AND se.monitored = 1 AND se.state IN ('missing', 'upgrade')
ORDER BY e.season, e.number, e.id
`

type ListSeriesSearchTargetsParams struct {
	TitleID int64
	SlotID  int64
}

type ListSeriesSearchTargetsRow struct {
	ID     int64
	Season int64
	Number int64
}

func (q *Queries) ListSeriesSearchTargets(ctx context.Context, arg ListSeriesSearchTargetsParams) ([]ListSeriesSearchTargetsRow, error) {
	rows, err := q.db.QueryContext(ctx, listSeriesSearchTargets, arg.TitleID, arg.SlotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []ListSeriesSearchTargetsRow
	for rows.Next() {
		var i ListSeriesSearchTargetsRow
		if err := rows.Scan(&i.ID, &i.Season, &i.Number); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}
