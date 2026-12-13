package library

import (
	"context"
	"database/sql"
	"fmt"
)

// SeriesCalendarWindow is the bounded scalar window both precision arms
// read: instants by UTC seconds, dates by civil source date.
type SeriesCalendarWindow struct {
	FromDate  string
	ToDate    string
	FromUTC   int64
	ToUTCExcl int64
	LibraryID *int64
	SlotID    *int64
}

// ReadSeriesCalendarEvents reads episode airings in the window through the
// caller transaction: instants inside the UTC window, dates inside the
// civil window, unknowns separate (precision unknown, no date invented).
// Premiere/finale/special come from the episode's accepted observation and
// stay nil when that classification is unobserved.
func ReadSeriesCalendarEvents(ctx context.Context, tx *sql.Tx, w SeriesCalendarWindow) ([]EverydayEvent, error) {
	query := `
		SELECT e.id, e.title_id, t.name, e.season, e.number, e.air_precision,
			COALESCE(e.air_source_date, ''), e.air_utc, COALESCE(e.air_source_zone, ''),
			o.premiere, o.finale, o.special, COALESCE(e.air_committed_at, 0)
		FROM episode e
		JOIN title t ON t.id = e.title_id AND t.kind = 'series'
		LEFT JOIN episode_metadata_observation o
			ON o.id = e.air_observation_id AND o.revision = e.air_observation_revision
			AND o.episode_id = e.id AND o.title_id = e.title_id
		WHERE ((e.air_precision = 'instant' AND e.air_utc >= ? AND e.air_utc < ?)
			OR (e.air_precision = 'date' AND e.air_source_date BETWEEN ? AND ?)
			OR e.air_precision = 'unknown')`
	args := []any{w.FromUTC, w.ToUTCExcl, w.FromDate, w.ToDate}
	if w.LibraryID != nil {
		query += ` AND EXISTS (SELECT 1 FROM library_title lt WHERE lt.library_id = ? AND lt.title_id = e.title_id)`
		args = append(args, *w.LibraryID)
	}
	if w.SlotID != nil {
		query += ` AND EXISTS (SELECT 1 FROM slot_episode se WHERE se.slot_id = ? AND se.episode_id = e.id AND se.title_id = e.title_id)`
		args = append(args, *w.SlotID)
	}
	query += ` ORDER BY e.title_id, e.season, e.number, e.id`
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("series calendar: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []EverydayEvent
	for rows.Next() {
		var ev EverydayEvent
		var utc sql.NullInt64
		var premiere, finale, special sql.NullInt64
		if err := rows.Scan(&ev.EpisodeID, &ev.TitleID, &ev.TitleName, &ev.Season, &ev.Number,
			&ev.Precision, &ev.SourceDate, &utc, &ev.SourceZone, &premiere, &finale, &special, &ev.CommittedAt); err != nil {
			return nil, err
		}
		ev.Kind = "series"
		if w.SlotID != nil {
			ev.SlotID = *w.SlotID
		}
		if utc.Valid {
			v := utc.Int64
			ev.UTCSeconds = &v
		}
		ev.Premiere = nullBoolPtr(premiere)
		ev.Finale = nullBoolPtr(finale)
		ev.Special = nullBoolPtr(special)
		out = append(out, ev)
	}
	return out, rows.Err()
}

func nullBoolPtr(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}
