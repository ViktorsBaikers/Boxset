// Generated from queries/series_import_view.sql; kept in the same sqlc
// output shape as the neighbouring files (the pinned sqlc cannot parse the
// older migration corpus, so this file is maintained beside its source).
// source: series_import_view.sql

package db

import (
	"context"
	"database/sql"
)

const getEpisodeFulfillmentSlotEpisode = `-- name: GetEpisodeFulfillmentSlotEpisode :one
SELECT se.monitored, se.state, se.size_bytes, e.season, e.number
FROM slot_episode se
JOIN episode e ON e.id = se.episode_id AND e.title_id = se.title_id
WHERE se.title_id = ? AND se.slot_id = ? AND se.episode_id = ?
`

type GetEpisodeFulfillmentSlotEpisodeParams struct {
	TitleID   int64
	SlotID    int64
	EpisodeID int64
}

type GetEpisodeFulfillmentSlotEpisodeRow struct {
	Monitored int64
	State     string
	SizeBytes int64
	Season    int64
	Number    int64
}

func (q *Queries) GetEpisodeFulfillmentSlotEpisode(ctx context.Context, arg GetEpisodeFulfillmentSlotEpisodeParams) (GetEpisodeFulfillmentSlotEpisodeRow, error) {
	row := q.db.QueryRowContext(ctx, getEpisodeFulfillmentSlotEpisode, arg.TitleID, arg.SlotID, arg.EpisodeID)
	var i GetEpisodeFulfillmentSlotEpisodeRow
	err := row.Scan(&i.Monitored, &i.State, &i.SizeBytes, &i.Season, &i.Number)
	return i, err
}

const getEpisodeFulfillmentWanted = `-- name: GetEpisodeFulfillmentWanted :one
SELECT row_revision, desired, available, remaining, state, COALESCE(reason, '') AS reason_text
FROM series_wanted_projection
WHERE title_id = ? AND slot_id = ? AND episode_id = ?
`

type GetEpisodeFulfillmentWantedParams struct {
	TitleID   int64
	SlotID    int64
	EpisodeID int64
}

type GetEpisodeFulfillmentWantedRow struct {
	RowRevision int64
	Desired     int64
	Available   int64
	Remaining   int64
	State       string
	ReasonText  string
}

func (q *Queries) GetEpisodeFulfillmentWanted(ctx context.Context, arg GetEpisodeFulfillmentWantedParams) (GetEpisodeFulfillmentWantedRow, error) {
	row := q.db.QueryRowContext(ctx, getEpisodeFulfillmentWanted, arg.TitleID, arg.SlotID, arg.EpisodeID)
	var i GetEpisodeFulfillmentWantedRow
	err := row.Scan(&i.RowRevision, &i.Desired, &i.Available, &i.Remaining, &i.State, &i.ReasonText)
	return i, err
}

const listEpisodeFulfillmentFiles = `-- name: ListEpisodeFulfillmentFiles :many
SELECT DISTINCT f.id, f.relative_path, f.size_bytes
FROM episode_file_part p
JOIN file f ON f.id = p.file_id
WHERE p.title_id = ? AND p.slot_id = ? AND p.episode_id = ? AND f.id > ?
ORDER BY f.id
LIMIT ?
`

type ListEpisodeFulfillmentFilesParams struct {
	TitleID   int64
	SlotID    int64
	EpisodeID int64
	ID        int64
	Limit     int64
}

type ListEpisodeFulfillmentFilesRow struct {
	ID           int64
	RelativePath string
	SizeBytes    int64
}

func (q *Queries) ListEpisodeFulfillmentFiles(ctx context.Context, arg ListEpisodeFulfillmentFilesParams) ([]ListEpisodeFulfillmentFilesRow, error) {
	rows, err := q.db.QueryContext(ctx, listEpisodeFulfillmentFiles, arg.TitleID, arg.SlotID, arg.EpisodeID, arg.ID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []ListEpisodeFulfillmentFilesRow
	for rows.Next() {
		var i ListEpisodeFulfillmentFilesRow
		if err := rows.Scan(&i.ID, &i.RelativePath, &i.SizeBytes); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const countEpisodeFulfillmentFiles = `-- name: CountEpisodeFulfillmentFiles :one
SELECT count(DISTINCT f.id) AS total
FROM episode_file_part p
JOIN file f ON f.id = p.file_id
WHERE p.title_id = ? AND p.slot_id = ? AND p.episode_id = ?
`

type CountEpisodeFulfillmentFilesParams struct {
	TitleID   int64
	SlotID    int64
	EpisodeID int64
}

func (q *Queries) CountEpisodeFulfillmentFiles(ctx context.Context, arg CountEpisodeFulfillmentFilesParams) (int64, error) {
	row := q.db.QueryRowContext(ctx, countEpisodeFulfillmentFiles, arg.TitleID, arg.SlotID, arg.EpisodeID)
	var total int64
	err := row.Scan(&total)
	return total, err
}

const listEpisodeFulfillmentHistory = `-- name: ListEpisodeFulfillmentHistory :many
SELECT DISTINCT h.id, h.event_time, h.indexer_name, m.file_path
FROM download_history_mapping m
JOIN download_history h ON h.id = m.history_id
WHERE m.title_id = ? AND m.episode_id = ? AND h.slot_id = ? AND h.id > ?
ORDER BY h.id
LIMIT ?
`

type ListEpisodeFulfillmentHistoryParams struct {
	TitleID   int64
	EpisodeID int64
	SlotID    int64
	ID        int64
	Limit     int64
}

type ListEpisodeFulfillmentHistoryRow struct {
	ID          int64
	EventTime   int64
	IndexerName sql.NullString
	FilePath    string
}

func (q *Queries) ListEpisodeFulfillmentHistory(ctx context.Context, arg ListEpisodeFulfillmentHistoryParams) ([]ListEpisodeFulfillmentHistoryRow, error) {
	rows, err := q.db.QueryContext(ctx, listEpisodeFulfillmentHistory, arg.TitleID, arg.EpisodeID, arg.SlotID, arg.ID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []ListEpisodeFulfillmentHistoryRow
	for rows.Next() {
		var i ListEpisodeFulfillmentHistoryRow
		if err := rows.Scan(&i.ID, &i.EventTime, &i.IndexerName, &i.FilePath); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const countEpisodeFulfillmentHistory = `-- name: CountEpisodeFulfillmentHistory :one
SELECT count(DISTINCT h.id) AS total
FROM download_history_mapping m
JOIN download_history h ON h.id = m.history_id
WHERE m.title_id = ? AND m.episode_id = ? AND h.slot_id = ?
`

type CountEpisodeFulfillmentHistoryParams struct {
	TitleID   int64
	EpisodeID int64
	SlotID    int64
}

func (q *Queries) CountEpisodeFulfillmentHistory(ctx context.Context, arg CountEpisodeFulfillmentHistoryParams) (int64, error) {
	row := q.db.QueryRowContext(ctx, countEpisodeFulfillmentHistory, arg.TitleID, arg.EpisodeID, arg.SlotID)
	var total int64
	err := row.Scan(&total)
	return total, err
}
