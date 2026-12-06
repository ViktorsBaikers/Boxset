// Package decision owns the canonical read model the movie decision and file
// evaluation run over. This owner supplies the persisted state and material
// facts; a later engine consumes these readers and never re-reads a private
// shape of its own.
package decision

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// MovieState is one authorized movie read: the canonical identity, its primary
// slot's policy and media state, and the stored rollup. A missing file and an
// unknown technical fact stay distinguishable; no reader invents either.
type MovieState struct {
	TitleID       int64
	SlotID        int64
	Name          string
	Year          *int
	Monitored     bool
	Profile       string
	MediaState    string
	MetadataState string
	SizeBytes     int64
	OnDisk        int64
	Missing       int64
	FileFacts     []FileFacts
}

// FileFacts are one stored file's material facts. An empty quality means the
// file is present but its technical facts are unknown; a caller must not treat
// that as a satisfied quality requirement.
type FileFacts struct {
	FileID       int64
	SlotID       int64
	SizeBytes    int64
	Quality      string
	Edition      string
	ReleaseGroup string
}

// ReadMovieStates reads 1..500 distinct movie titles in one snapshot. The
// caller has already authorized the request; this reader changes nothing.
func ReadMovieStates(ctx context.Context, tx *sql.Tx, targets []int64) ([]MovieState, error) {
	if len(targets) == 0 || len(targets) > 500 {
		return nil, errors.New("decision: 1-500 movie targets")
	}
	seen := make(map[int64]bool, len(targets))
	out := make([]MovieState, 0, len(targets))
	for _, id := range targets {
		if seen[id] {
			continue
		}
		seen[id] = true
		var s MovieState
		var year sql.NullInt64
		var name sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT t.id, t.name, t.year, t.metadata_state,
			s.id, s.monitored, s.profile, COALESCE(s.media_state, 'missing'), COALESCE(s.size_bytes, 0),
			r.on_disk, r.missing
			FROM title t JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
			JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
			WHERE t.id = ? AND t.kind = 'movie'`, id).
			Scan(&s.TitleID, &name, &year, &s.MetadataState, &s.SlotID, &s.Monitored, &s.Profile,
				&s.MediaState, &s.SizeBytes, &s.OnDisk, &s.Missing)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fmt.Errorf("decision: movie %d not found", id)
			}
			return nil, err
		}
		s.Name = name.String
		if year.Valid {
			y := int(year.Int64)
			s.Year = &y
		}
		facts, err := ReadFileFacts(ctx, tx, s.SlotID)
		if err != nil {
			return nil, err
		}
		s.FileFacts = facts
		out = append(out, s)
	}
	return out, nil
}

// ReadFileFacts reads the persisted material facts of one slot's files. It
// manufactures no quality, inspection, provenance or publication fact.
func ReadFileFacts(ctx context.Context, tx *sql.Tx, slotID int64) ([]FileFacts, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, slot_id, size_bytes, quality, edition, release_group
		FROM file WHERE slot_id = ? ORDER BY id`, slotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []FileFacts
	for rows.Next() {
		var f FileFacts
		if err := rows.Scan(&f.FileID, &f.SlotID, &f.SizeBytes, &f.Quality, &f.Edition, &f.ReleaseGroup); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
