package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// MovieQuery selects one page of canonical movies. A zero value means 50 rows,
// every library, ascending id. After is the id of the last row of the previous
// page; it is not a cursor identity, so a changed collection simply continues
// from the next id.
type MovieQuery struct {
	Limit       int
	LibraryID   LibraryID
	After       int64
	Monitored   *bool
	Missing     bool
	OnDisk      bool
	Downloading bool
}

// MovieSummary is one Library row. Provider facts never replace the canonical
// name; a summary without a name is not served.
type MovieSummary struct {
	ID                    int64
	Name                  string
	NameUnavailableReason string
	Year                  *int
	Overview              string
	PosterPath            string
	MetadataState         string
	Revision              int64
	SlotID                SlotID
	Profile               string
	Monitored             bool
	MediaState            string
	SizeBytes             int64
	OnDisk                int64
	Missing               int64
	Episodes              int64
}

// MovieFile is one stored media file of the movie's primary slot.
type MovieFile struct {
	ID           int64
	RootKey      string
	RelativePath string
	SizeBytes    int64
	Quality      string
	Edition      string
	ReleaseGroup string
}

// MovieHistoryEntry is one append-only movie event.
type MovieHistoryEntry struct {
	ID        int64
	Kind      string
	Detail    string
	CreatedAt int64
}

// MovieTag is one local tag.
type MovieTag struct {
	ID        int64
	Name      string
	CreatedAt int64
}

// MovieDetail is the detail page's complete read: identity, provider facts,
// primary slot state, files and history. Independent local state is present even
// when provider metadata is stale or unavailable.
type MovieDetail struct {
	MovieSummary
	Files   []MovieFile
	History []MovieHistoryEntry
	Tags    []MovieTag
}

// AddMovieRequest is one canonical movie enrollment.
type AddMovieRequest struct {
	LibraryID LibraryID
	Profile   string
	Monitored bool
	Facts     metadata.MovieFacts
}

// AddMovie creates (or reuses) the canonical movie, one primary movie slot,
// membership, provider facts and the first history row in one transaction. The
// canonical identity is the TMDB metadata id, so a repeated add of the same
// facts, slot and membership is a no-op: it writes no history row and advances
// no revision. An unknown profile or library is invalid input, never a 404.
func (l *Library) AddMovie(ctx context.Context, req AddMovieRequest) (MovieDetail, error) {
	if req.Facts.TMDBID <= 0 || req.Facts.Title == "" {
		return MovieDetail{}, invalid("movie", "needs a positive TMDB id and a title")
	}
	if err := checkText("profile", req.Profile, maxText); err != nil {
		return MovieDetail{}, err
	}
	metadataID := metadata.MetadataID(req.Facts.TMDBID)
	var titleID int64
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		def, err := loadDefaults(ctx, tx, req.LibraryID)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return invalid("library", strconv.FormatInt(int64(req.LibraryID), 10)+" does not exist")
			}
			return err
		}
		if err := requireProfile(ctx, tx, req.Profile); err != nil {
			return err
		}
		def.Monitored = req.Monitored
		def.Profile = req.Profile
		created := false
		var have int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM title WHERE metadata_id = ? AND kind = 'movie'`, metadataID).Scan(&have)
		switch {
		case err == nil:
			titleID = have
		case errors.Is(err, sql.ErrNoRows):
			res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES (?, 'movie', ?)`, metadataID, req.Facts.Title)
			if err != nil {
				return err
			}
			if titleID, err = res.LastInsertId(); err != nil {
				return err
			}
			created = true
		default:
			return err
		}
		slot, _, err := ensureSlot(ctx, tx, titleID, kindMovie, "movie", def, OwnerLocal)
		if err != nil {
			return err
		}
		joined, err := addMembership(ctx, tx, req.LibraryID, titleID)
		if err != nil {
			return err
		}
		monitored := 0
		if req.Monitored {
			monitored = 1
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO movie_policy
			(title_id, profile, monitored, minimum_availability, revision, created_at)
			VALUES (?, ?, ?, 'released', 1, strftime('%s','now'))
			ON CONFLICT (title_id) DO UPDATE SET profile = excluded.profile, monitored = excluded.monitored,
				revision = movie_policy.revision + CASE
					WHEN movie_policy.profile = excluded.profile AND movie_policy.monitored = excluded.monitored
					THEN 0 ELSE 1 END`, titleID, req.Profile, monitored); err != nil {
			return err
		}
		changed, err := applyFactsIfChanged(ctx, tx, titleID, req.Facts)
		if err != nil {
			return err
		}
		if !created && !joined && !slot.created && !changed {
			return nil
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO movie_history (title_id, kind, detail, created_at)
			VALUES (?, 'added', ?, strftime('%s','now'))`, titleID, "publisher="+strconv.FormatInt(req.Facts.TMDBID, 10))
		return err
	})
	if err != nil {
		return MovieDetail{}, err
	}
	return l.MovieDetail(ctx, titleID)
}

// MoviePatch is the title-level patch of a movie's primary version. It is
// the same explicit-policy writer as PatchVersion, addressed by title: the
// expected revision is the shared slot policy revision, so a stale movie
// patch and a stale version patch both refuse, in either order.
type MoviePatch struct {
	RequestID        string  `json:"requestId"`
	ExpectedRevision int64   `json:"expectedRevision"`
	Label            *string `json:"label,omitempty"`
	ProfileName      *string `json:"profileName,omitempty"`
	Monitored        *bool   `json:"monitored,omitempty"`
	NamingLanguage   *string `json:"namingLanguage,omitempty"`
	SearchLanguage   *string `json:"searchLanguage,omitempty"`
}

// PatchMovie applies a title-level patch to the movie's primary slot
// through the canonical version writer. Unmonitoring refuses with
// ErrRetirementRequired before anything changes.
func (l *Library) PatchMovie(ctx context.Context, titleID int64, p MoviePatch) (VersionSummary, string, error) {
	if titleID <= 0 {
		return VersionSummary{}, "", invalid("title_id", "must be positive")
	}
	if err := checkRequestID(p.RequestID); err != nil {
		return VersionSummary{}, "", err
	}
	if p.ExpectedRevision <= 0 {
		return VersionSummary{}, "", invalid("expected_revision", "must be positive")
	}
	vp := VersionPatch{
		RequestID: p.RequestID, ExpectedRevision: p.ExpectedRevision,
		Label: p.Label, ProfileName: p.ProfileName, Monitored: p.Monitored,
		NamingLanguage: p.NamingLanguage, SearchLanguage: p.SearchLanguage,
	}
	if vp.empty() {
		return VersionSummary{}, "", fmt.Errorf("%w: patch changes no field", ErrPatchEmpty)
	}
	var out VersionSummary
	status := "created"
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var slotID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM slot WHERE title_id = ? AND is_primary = 1`, titleID).Scan(&slotID)
		if err != nil {
			return notFound(err, "movie "+strconv.FormatInt(titleID, 10))
		}
		sum, replayed, noop, err := l.patchVersionTx(ctx, tx, SlotID(slotID), vp, true)
		if err != nil {
			return err
		}
		out = sum
		switch {
		case replayed:
			status = "replayed"
		case noop:
			status = "no-op"
		}
		return nil
	})
	if err != nil {
		return VersionSummary{}, "", err
	}
	return out, status, nil
}

// MediaFileRecord is one imported material file of a slot. Quality, edition
// and release group carry the release-name facts the identifier recorded; an
// empty quality means the material facts are unknown, never guessed.
type MediaFileRecord struct {
	SlotID       SlotID
	RootKey      string
	RelativePath string
	SizeBytes    int64
	Quality      string
	Edition      string
	ReleaseGroup string
}

// RecordMediaFile registers one imported media file. A replay of the exact
// path and slot changes nothing; a different slot or size for the same path is
// an identity conflict and writes nothing.
func (l *Library) RecordMediaFile(ctx context.Context, rec MediaFileRecord) (int64, error) {
	if rec.SlotID <= 0 || rec.RootKey == "" || rec.RelativePath == "" || rec.SizeBytes < 0 {
		return 0, invalid("file", "needs a slot, root, path and non-negative size")
	}
	if len(rec.RootKey) > 128 || len(rec.RelativePath) > 1024 {
		return 0, invalid("file", "path exceeds the stored bound")
	}
	var id int64
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := needSlot(ctx, tx, rec.SlotID); err != nil {
			return err
		}
		var slot SlotID
		var size int64
		err := tx.QueryRowContext(ctx, `SELECT id, slot_id, size_bytes FROM file WHERE root_key = ? AND relative_path = ?`,
			rec.RootKey, rec.RelativePath).Scan(&id, &slot, &size)
		switch {
		case err == nil:
			if slot != rec.SlotID || size != rec.SizeBytes {
				return fmt.Errorf("%w: file %s/%s is held by slot %d with %d bytes", ErrIdentityConflict, rec.RootKey, rec.RelativePath, slot, size)
			}
			_, err = tx.ExecContext(ctx, `UPDATE file SET
				quality = CASE WHEN quality = '' THEN ? ELSE quality END,
				edition = CASE WHEN edition = '' THEN ? ELSE edition END,
				release_group = CASE WHEN release_group = '' THEN ? ELSE release_group END
				WHERE id = ?`, rec.Quality, rec.Edition, rec.ReleaseGroup, id)
			return err
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes, quality, edition, release_group)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			rec.SlotID, rec.RootKey, rec.RelativePath, rec.SizeBytes, rec.Quality, rec.Edition, rec.ReleaseGroup)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// requireProfile refuses a profile the installation does not configure.
func requireProfile(ctx context.Context, tx *sql.Tx, name string) error {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM profile WHERE name = ?`, name).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return invalid("profile", strconv.Quote(name)+" does not exist")
	}
	return err
}

// applyFactsIfChanged writes the provider projection only when it differs from
// the stored one, so a repeat add that finds the same state advances no revision;
// a repeat after a stale withdrawal re-marks the row known and does advance one.
// A stored NULL name is unavailable and is never reacquired by an add; a row no
// provider write reached stays not-known even when its fields happen to match.
func applyFactsIfChanged(ctx context.Context, tx *sql.Tx, titleID int64, facts metadata.MovieFacts) (bool, error) {
	var name sql.NullString
	var nameUnavailableReason, overview, poster, metadataState string
	var year sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT name, name_unavailable_reason, year, overview, poster_path, metadata_state
		FROM title WHERE id = ? AND kind = 'movie'`, titleID).
		Scan(&name, &nameUnavailableReason, &year, &overview, &poster, &metadataState); err != nil {
		return false, err
	}
	_ = nameUnavailableReason // read beside the name; a repeat add never rewrites it
	// A withheld name stays withheld: a repeat add reuses the canonical row and
	// is not a reacquisition of provider content.
	if !name.Valid {
		return false, nil
	}
	// A sparse first add or a post-stale repeat must mark the row known even when
	// the projection fields already match.
	if metadataState != "known" {
		return true, metadata.ApplyMovieFacts(ctx, tx, titleID, facts)
	}
	sameYear := (!year.Valid && facts.Year == nil) || (year.Valid && facts.Year != nil && int(year.Int64) == *facts.Year)
	if name.String == facts.Title && sameYear && overview == facts.Overview && poster == facts.PosterPath {
		return false, nil
	}
	return true, metadata.ApplyMovieFacts(ctx, tx, titleID, facts)
}

// ListMovies returns one page of canonical movies, the filtered total without
// the after key, and whether another page exists.
func (l *Library) ListMovies(ctx context.Context, q MovieQuery) ([]MovieSummary, int64, bool, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		return nil, 0, false, invalid("limit", "must be 1-500")
	}
	var out []MovieSummary
	var total int64
	var more bool
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		var lib sql.NullInt64
		if q.LibraryID != 0 {
			lib = sql.NullInt64{Int64: int64(q.LibraryID), Valid: true}
		}
		var after sql.NullInt64
		if q.After != 0 {
			after = sql.NullInt64{Int64: q.After, Valid: true}
		}
		filter := `t.kind = 'movie'
			AND (? IS NULL OR EXISTS (SELECT 1 FROM library_title lt WHERE lt.title_id = t.id AND lt.library_id = ?))`
		args := []any{lib, lib}
		if q.Monitored != nil {
			filter += ` AND s.monitored = ?`
			v := 0
			if *q.Monitored {
				v = 1
			}
			args = append(args, v)
		}
		if q.Missing {
			filter += ` AND r.missing > 0`
		}
		if q.OnDisk {
			filter += ` AND r.on_disk > 0`
		}
		if q.Downloading {
			filter += ` AND EXISTS (SELECT 1 FROM download_slot ds WHERE ds.slot_id = s.id)`
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM title t
			JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
			JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
			WHERE `+filter, args...).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT t.id, t.name, t.name_unavailable_reason, t.year, t.overview, t.poster_path, t.metadata_state, t.revision,
			s.id, s.profile, s.monitored, COALESCE(s.media_state, 'missing'), COALESCE(s.size_bytes, 0),
			r.on_disk, r.missing, r.episodes
			FROM title t
			JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
			JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
			WHERE `+filter+` AND (? IS NULL OR t.id > ?) ORDER BY t.id LIMIT ?`, append(args, after, after, limit+1)...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			m, err := scanMovie(rows)
			if err != nil {
				return err
			}
			out = append(out, m)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(out) > limit {
			out = out[:limit]
			more = true
		}
		return nil
	})
	return out, total, more, err
}

// MovieDetail reads one movie's complete detail by canonical title id.
func (l *Library) MovieDetail(ctx context.Context, id int64) (MovieDetail, error) {
	var out MovieDetail
	err := l.db.Read(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, `SELECT t.id, t.name, t.name_unavailable_reason, t.year, t.overview, t.poster_path, t.metadata_state, t.revision,
			s.id, s.profile, s.monitored, COALESCE(s.media_state, 'missing'), COALESCE(s.size_bytes, 0),
			r.on_disk, r.missing, r.episodes
			FROM title t
			JOIN slot s ON s.title_id = t.id AND s.is_primary = 1
			JOIN title_rollup r ON r.title_id = t.id AND r.slot_id = s.id
			WHERE t.id = ? AND t.kind = 'movie'`, id)
		m, err := scanMovie(row)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: movie %d", ErrNotFound, id)
			}
			return err
		}
		out.MovieSummary = m
		files, err := movieFiles(ctx, tx, int64(m.SlotID))
		if err != nil {
			return err
		}
		out.Files = files
		history, err := movieHistory(ctx, tx, id)
		if err != nil {
			return err
		}
		out.History = history
		tags, err := movieTags(ctx, tx, id)
		if err != nil {
			return err
		}
		out.Tags = tags
		return nil
	})
	return out, err
}

type scanner interface{ Scan(...any) error }

func scanMovie(row scanner) (MovieSummary, error) {
	var m MovieSummary
	var year sql.NullInt64
	var name sql.NullString
	if err := row.Scan(&m.ID, &name, &m.NameUnavailableReason, &year, &m.Overview, &m.PosterPath, &m.MetadataState, &m.Revision,
		&m.SlotID, &m.Profile, &m.Monitored, &m.MediaState, &m.SizeBytes, &m.OnDisk, &m.Missing, &m.Episodes); err != nil {
		return MovieSummary{}, err
	}
	if name.Valid {
		m.Name = name.String
		// A present name never carries an unavailable reason, even when a stale
		// value survives in the column.
		m.NameUnavailableReason = ""
	} else if m.NameUnavailableReason == "" {
		// A withheld name without a stored cause still needs the fixed local
		// reason Common§4 requires beside an absent name.
		m.NameUnavailableReason = "source_unavailable"
	}
	if year.Valid {
		y := int(year.Int64)
		m.Year = &y
	}
	return m, nil
}

func movieFiles(ctx context.Context, tx *sql.Tx, slotID int64) ([]MovieFile, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, root_key, relative_path, size_bytes, quality, edition, release_group
		FROM file WHERE slot_id = ? ORDER BY id`, slotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MovieFile
	for rows.Next() {
		var f MovieFile
		if err := rows.Scan(&f.ID, &f.RootKey, &f.RelativePath, &f.SizeBytes, &f.Quality, &f.Edition, &f.ReleaseGroup); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func movieHistory(ctx context.Context, tx *sql.Tx, titleID int64) ([]MovieHistoryEntry, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, kind, detail, created_at FROM movie_history
		WHERE title_id = ? ORDER BY id DESC LIMIT 50`, titleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MovieHistoryEntry
	for rows.Next() {
		var h MovieHistoryEntry
		if err := rows.Scan(&h.ID, &h.Kind, &h.Detail, &h.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func movieTags(ctx context.Context, tx *sql.Tx, titleID int64) ([]MovieTag, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.id, t.name, t.created_at
		FROM tag t JOIN library_tag lt ON lt.tag_id = t.id WHERE lt.title_id = ? ORDER BY t.name`, titleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []MovieTag
	for rows.Next() {
		var t MovieTag
		if err := rows.Scan(&t.ID, &t.Name, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// TagMovie gives the movie the local tag, creating the tag by exact name when
// it is new. A repeated attach is a no-op.
func (l *Library) TagMovie(ctx context.Context, titleID int64, name string) (MovieTag, error) {
	name = strings.TrimSpace(name)
	if err := checkText("tag", name, 64); err != nil {
		return MovieTag{}, err
	}
	var tag MovieTag
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var one int
		if err := tx.QueryRowContext(ctx, `SELECT 1 FROM title WHERE id = ? AND kind = 'movie'`, titleID).Scan(&one); err != nil {
			return notFound(err, "movie "+strconv.FormatInt(titleID, 10))
		}
		err := tx.QueryRowContext(ctx, `SELECT id, name, created_at FROM tag WHERE name = ?`, name).
			Scan(&tag.ID, &tag.Name, &tag.CreatedAt)
		if errors.Is(err, sql.ErrNoRows) {
			res, err := tx.ExecContext(ctx, `INSERT INTO tag (name, created_at) VALUES (?, strftime('%s','now'))`, name)
			if err != nil {
				return err
			}
			if tag.ID, err = res.LastInsertId(); err != nil {
				return err
			}
			tag.Name = name
		} else if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_tag (title_id, tag_id, created_at)
			VALUES (?, ?, strftime('%s','now')) ON CONFLICT DO NOTHING`, titleID, tag.ID); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO tag_reference (tag_id, ref_kind, ref_id, created_at)
			VALUES (?, 'movie', ?, strftime('%s','now')) ON CONFLICT DO NOTHING`, tag.ID, titleID)
		return err
	})
	return tag, err
}

// UntagMovie removes one local tag from the movie. The tag row stays while any
// reference remains.
func (l *Library) UntagMovie(ctx context.Context, titleID int64, name string) error {
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM library_tag WHERE title_id = ? AND tag_id = (SELECT id FROM tag WHERE name = ?)`,
			titleID, name)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("%w: tag %q on movie %d", ErrTagNotFound, name, titleID)
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM tag_reference
			WHERE ref_kind = 'movie' AND ref_id = ? AND tag_id = (SELECT id FROM tag WHERE name = ?)`, titleID, name)
		return err
	})
}

// DeleteUnusedTag removes a tag that no reference names; a used tag is refused.
func (l *Library) DeleteUnusedTag(ctx context.Context, name string) error {
	return l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var id int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM tag WHERE name = ?`, name).Scan(&id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Errorf("%w: tag %s", ErrTagNotFound, strconv.Quote(name))
			}
			return err
		}
		var refs int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tag_reference WHERE tag_id = ?`, id).Scan(&refs); err != nil {
			return err
		}
		if refs > 0 {
			return fmt.Errorf("%w: tag %q is used", ErrIdentityConflict, name)
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM tag WHERE id = ?`, id)
		return err
	})
}
