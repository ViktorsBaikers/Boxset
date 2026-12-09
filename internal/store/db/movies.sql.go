// Generated from queries/movies.sql; the Wanted row types stay beside their
// queries because the expression columns are not table rows.
// source: movies.sql

package db

import (
	"context"
	"database/sql"
)

// CountWantedMovieStatesRow is the full filtered count and the collection
// revision of one Wanted kind, computed over the same predicate as the page.
type CountWantedMovieStatesRow struct {
	Total              int64
	CollectionRevision int64
}

// ListWantedMovieStatesParams binds one keyset page of a Wanted kind. A zero
// after tuple starts at the first row.
type ListWantedMovieStatesParams struct {
	LibraryID      int64
	Kind           string
	Kind_2         string
	AfterTitleID   int64
	AfterTitleID_2 int64
	AfterSlotID    int64
	Limit          int64
}

// ListWantedMovieStatesRow is one canonical Wanted movie state row.
type ListWantedMovieStatesRow struct {
	TitleID               int64
	Name                  sql.NullString
	Year                  sql.NullInt64
	MetadataState         string
	Revision              int64
	NameUnavailableReason string
	SlotID                int64
	Monitored             int64
	Profile               string
	MediaState            string
	SizeBytes             int64
	OnDisk                int64
	Missing               int64
	SlotRevision          int64
}

const countWantedMovieStates = `-- name: CountWantedMovieStates :one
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
    OR (? = 'cutoff_unmet' AND s.media_state = 'upgrade'))
`

func (q *Queries) CountWantedMovieStates(ctx context.Context, libraryID int64, kind string) (CountWantedMovieStatesRow, error) {
	row := q.db.QueryRowContext(ctx, countWantedMovieStates, libraryID, kind, kind)
	var i CountWantedMovieStatesRow
	err := row.Scan(&i.Total, &i.CollectionRevision)
	return i, err
}

const listWantedMovieStates = `-- name: ListWantedMovieStates :many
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
LIMIT ?
`

func (q *Queries) ListWantedMovieStates(ctx context.Context, arg ListWantedMovieStatesParams) ([]ListWantedMovieStatesRow, error) {
	rows, err := q.db.QueryContext(ctx, listWantedMovieStates,
		arg.LibraryID,
		arg.Kind,
		arg.Kind_2,
		arg.AfterTitleID,
		arg.AfterTitleID_2,
		arg.AfterSlotID,
		arg.Limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []ListWantedMovieStatesRow
	for rows.Next() {
		var i ListWantedMovieStatesRow
		if err := rows.Scan(
			&i.TitleID,
			&i.Name,
			&i.Year,
			&i.MetadataState,
			&i.Revision,
			&i.NameUnavailableReason,
			&i.SlotID,
			&i.Monitored,
			&i.Profile,
			&i.MediaState,
			&i.SizeBytes,
			&i.OnDisk,
			&i.Missing,
			&i.SlotRevision,
		); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

var _ = sql.ErrNoRows
