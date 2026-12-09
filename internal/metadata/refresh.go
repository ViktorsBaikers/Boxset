package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrStaleRefresh: the accepted facts changed between the read and the writer,
// or the request binds a configuration or representation the row no longer
// carries. A stale response never overwrites the newer accepted state.
var ErrStaleRefresh = errors.New("metadata: refresh_stale")

// ErrRightsUnavailable: the source window is closed. No provider call is made
// and the source-derived projection stays unavailable until valid access is
// reacquired through a fresh admitted observation.
var ErrRightsUnavailable = errors.New("metadata: rights_unavailable")

// MovieRefreshRequest is one on-add, scheduled or manual refresh. Expected
// values are captured before the provider read and compared again after writer
// admission; zero or empty means the caller does not bind that dimension.
type MovieRefreshRequest struct {
	TitleID                int64
	ExpectedRevision       int64
	ExpectedConfiguration  int64
	ExpectedRepresentation string
}

// MovieRefreshResult is the accepted refresh outcome. ExpiresAt is the end of
// the admitted window; a later read refuses the fields once that instant has
// passed even when cache bytes or a 304 response still exist.
type MovieRefreshResult struct {
	TitleID     int64
	State       string
	Revision    int64
	Eligibility string
	RefreshedAt int64
	ExpiresAt   int64
	PosterPath  string
}

// Refresh re-reads one movie's provider facts and applies them. A provider
// outage marks the projection stale and preserves the identity, memberships,
// media and history; it never deletes or rebinds them.
func (c *Client) Refresh(ctx context.Context, titleID int64) error {
	_, err := c.RefreshMovie(ctx, MovieRefreshRequest{TitleID: titleID})
	return err
}

// RefreshMovie performs the bounded refresh cycle: read the captured binding,
// fetch the provider outside every writer, then compare the captured facts and
// the source window again under the writer before applying.
func (c *Client) RefreshMovie(ctx context.Context, req MovieRefreshRequest) (MovieRefreshResult, error) {
	captured, err := c.refreshHeader(ctx, req.TitleID)
	if err != nil {
		return MovieRefreshResult{}, err
	}
	if captured.tmdbID < 1 {
		return MovieRefreshResult{}, fmt.Errorf("%w: title %d has no TMDB identity", ErrNotFound, req.TitleID)
	}
	if req.ExpectedRevision > 0 && req.ExpectedRevision != captured.revision {
		return MovieRefreshResult{}, ErrStaleRefresh
	}
	reacquire := captured.reacquirable()
	if !captured.eligible(c.now()) && !reacquire {
		if err := c.expire(ctx, req.TitleID, captured.observationID, captured.revision); err != nil {
			return MovieRefreshResult{}, errors.Join(ErrRightsUnavailable, err)
		}
		return MovieRefreshResult{}, ErrRightsUnavailable
	}
	facts, err := c.GetMovie(ctx, captured.tmdbID)
	if err != nil {
		if reacquire {
			return MovieRefreshResult{}, err
		}
		if markErr := c.markStale(ctx, req.TitleID, captured.revision); markErr != nil {
			return MovieRefreshResult{}, errors.Join(err, markErr)
		}
		return MovieRefreshResult{}, err
	}
	binding := defaultBinding()
	if req.ExpectedConfiguration > 0 {
		binding.ConfigurationRevision = req.ExpectedConfiguration
	}
	if req.ExpectedRepresentation != "" {
		binding.Representation = req.ExpectedRepresentation
	}
	now := c.now()
	var result MovieRefreshResult
	err = c.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readRefreshHeader(ctx, tx, req.TitleID)
		if err != nil {
			return err
		}
		if req.ExpectedRevision > 0 && req.ExpectedRevision != current.revision {
			return ErrStaleRefresh
		}
		if !current.eligible(now) && !current.reacquirable() {
			return ErrRightsUnavailable
		}
		if current.configuration > 0 && binding.ConfigurationRevision != current.configuration {
			return ErrStaleRefresh
		}
		if current.representation != "" && binding.Representation != current.representation {
			return ErrStaleRefresh
		}
		if err := applyMovieFactsAt(ctx, tx, req.TitleID, facts, binding, now); err != nil {
			return err
		}
		result, err = readRefreshResult(ctx, tx, req.TitleID)
		return err
	})
	if err != nil {
		return MovieRefreshResult{}, err
	}
	return result, nil
}

// TitleObservation is the selected source state at one read: whether the
// provider-derived fields may be shown and the stored representation they
// belong to.
type TitleObservation struct {
	Eligible   bool
	Reason     string
	PosterPath string
}

// PosterEligible reports whether this title's selected provider identity may
// still be represented. A title without a selected observation keeps the
// historical accepted projection only while it is not marked unavailable.
func (c *Client) PosterEligible(ctx context.Context, titleID int64) (bool, string, error) {
	observation, err := c.ObserveMovie(ctx, titleID)
	return observation.Eligible, observation.Reason, err
}

// ObserveMovie returns eligibility with the stored poster representation of the
// same read. Poster bytes are cached by that representation, not by the title
// revision, so a stale marking that leaves the representation alone cannot
// evict eligible bytes.
func (c *Client) ObserveMovie(ctx context.Context, titleID int64) (TitleObservation, error) {
	var observation TitleObservation
	err := c.db.Read(ctx, func(tx *sql.Tx) error {
		header, err := readRefreshHeader(ctx, tx, titleID)
		if err != nil {
			return err
		}
		observation.Eligible, observation.Reason = header.servable(c.now())
		observation.PosterPath = header.posterPath
		return nil
	})
	return observation, err
}

// MovieEligibility answers one page of titles in one read. An id absent from
// the map is not a movie, so its provider fields are not servable. A present
// value is the reason those fields are withheld; an empty reason is servable.
func (c *Client) MovieEligibility(ctx context.Context, titleIDs []int64) (map[int64]string, error) {
	eligible := make(map[int64]string, len(titleIDs))
	if len(titleIDs) == 0 {
		return eligible, nil
	}
	args := make([]any, 0, len(titleIDs))
	for _, id := range titleIDs {
		args = append(args, id)
	}
	now := c.now()
	err := c.db.Read(ctx, func(tx *sql.Tx) error {
		var highWater int64
		if err := tx.QueryRowContext(ctx, `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).Scan(&highWater); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT t.id, t.metadata_id, t.metadata_state, t.revision, t.poster_path,
				o.id, COALESCE(o.eligibility, ''), COALESCE(o.origin, ''), o.expires_at
			FROM title t
			LEFT JOIN metadata_title_observation o ON o.id = (
				SELECT MAX(id) FROM metadata_title_observation
				WHERE title_id = t.id AND field = 'metadata_id')
			WHERE t.kind = 'movie' AND t.id IN (?`+strings.Repeat(",?", len(args)-1)+`)`, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var header refreshHeader
			var metadataID sql.NullString
			var observationID sql.NullInt64
			var expires sql.NullInt64
			header.highWater = highWater
			if err := rows.Scan(&header.titleID, &metadataID, &header.state, &header.revision, &header.posterPath,
				&observationID, &header.eligibility, &header.origin, &expires); err != nil {
				return err
			}
			if observationID.Valid {
				header.observationID = observationID.Int64
			}
			header.expiresAt = expires
			if metadataID.Valid {
				if id, ok := ParseTMDBID(metadataID.String); ok {
					header.tmdbID = id
				}
			}
			servable, reason := header.servable(now)
			if servable {
				reason = ""
			}
			eligible[header.titleID] = reason
		}
		return rows.Err()
	})
	return eligible, err
}

type refreshHeader struct {
	titleID        int64
	metadataID     string
	tmdbID         int64
	state          string
	revision       int64
	posterPath     string
	observationID  int64
	eligibility    string
	expiresAt      sql.NullInt64
	origin         string
	configuration  int64
	representation string
	highWater      int64
}

func (h refreshHeader) servable(now time.Time) (bool, string) {
	// A row with no selected observation and no parseable provider identity has
	// no source-derived content to withhold: its stored local values and cause
	// stand unchanged.
	if h.observationID == 0 && h.tmdbID == 0 && h.state != "unavailable" {
		return true, ""
	}
	eligible := h.eligible(now)
	if !eligible {
		if h.observationID != 0 {
			return false, "rights_unavailable"
		}
		return false, "source_unavailable"
	}
	return true, ""
}

func (h refreshHeader) eligible(now time.Time) bool {
	if h.observationID != 0 && h.state == "unavailable" {
		return false
	}
	if h.observationID == 0 {
		return h.tmdbID > 0
	}
	// A wall clock behind the retained source floor is uncertain: it never makes
	// an old window look current again.
	if now.Unix() < h.highWater {
		return false
	}
	if h.eligibility != "current" {
		return false
	}
	// A source observation without a stored window cannot be shown.
	return h.expiresAt.Valid && h.expiresAt.Int64 > now.Unix()
}

// reacquirable reports whether this observation may be renewed after its window
// closed. Only an expired observation can be reacquired, and only through a
// fresh provider call that proves valid access; terminated source content never
// returns.
func (h refreshHeader) reacquirable() bool {
	return h.observationID != 0 && h.eligibility == "expired"
}

func (c *Client) refreshHeader(ctx context.Context, titleID int64) (refreshHeader, error) {
	var header refreshHeader
	err := c.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		header, err = readRefreshHeader(ctx, tx, titleID)
		return err
	})
	return header, err
}

func readRefreshHeader(ctx context.Context, tx *sql.Tx, titleID int64) (refreshHeader, error) {
	var header refreshHeader
	var metadataID sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT metadata_id, metadata_state, revision, poster_path
		FROM title WHERE id = ? AND kind = 'movie'`, titleID).
		Scan(&metadataID, &header.state, &header.revision, &header.posterPath)
	if errors.Is(err, sql.ErrNoRows) {
		return refreshHeader{}, fmt.Errorf("%w: title %d", ErrNotFound, titleID)
	}
	if err != nil {
		return refreshHeader{}, err
	}
	header.metadataID = metadataID.String
	if metadataID.Valid {
		if id, ok := ParseTMDBID(metadataID.String); ok {
			header.tmdbID = id
		}
	}
	var sourceContext string
	err = tx.QueryRowContext(ctx, `SELECT id, eligibility, expires_at, COALESCE(configuration_revision, 0), origin, source_context
		FROM metadata_title_observation WHERE title_id = ? AND field = 'metadata_id'
		ORDER BY id DESC LIMIT 1`, titleID).
		Scan(&header.observationID, &header.eligibility, &header.expiresAt, &header.configuration, &header.origin, &sourceContext)
	if errors.Is(err, sql.ErrNoRows) {
		header.observationID = 0
		return header, nil
	}
	if err != nil {
		return refreshHeader{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT high_water_utc FROM metadata_source_clock WHERE id = 1`).Scan(&header.highWater); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return refreshHeader{}, err
	}
	var context struct {
		Representation string `json:"representation"`
	}
	if err := json.Unmarshal([]byte(sourceContext), &context); err != nil {
		return refreshHeader{}, err
	}
	header.representation = context.Representation
	return header, nil
}

func readRefreshResult(ctx context.Context, tx *sql.Tx, titleID int64) (MovieRefreshResult, error) {
	var result MovieRefreshResult
	var metadataID sql.NullString
	var expires sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT t.id, t.metadata_id, t.metadata_state, t.revision, t.poster_path,
		COALESCE(o.eligibility, ''), o.acquired_at, o.expires_at
		FROM title t LEFT JOIN metadata_title_observation o ON o.id = t.metadata_observation_id
		WHERE t.id = ? AND t.kind = 'movie'`, titleID).
		Scan(&result.TitleID, &metadataID, &result.State, &result.Revision, &result.PosterPath,
			&result.Eligibility, &result.RefreshedAt, &expires)
	if err != nil {
		return MovieRefreshResult{}, err
	}
	if expires.Valid {
		result.ExpiresAt = expires.Int64
	}
	return result, nil
}

// expire closes the source window for one title and withholds its
// source-derived projection. Independent identity, memberships, files,
// history, monitoring and accepted work are not touched. The write re-reads the
// header under the transaction and refuses a row that moved since the captured
// read, so an expiry never lands on newer accepted facts.
func (c *Client) expire(ctx context.Context, titleID, observationID, revision int64) error {
	now := c.now()
	return c.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readRefreshHeader(ctx, tx, titleID)
		if err != nil {
			return err
		}
		if current.revision != revision {
			return ErrStaleRefresh
		}
		// An independently owned observation is never revoked by a source
		// expiry.
		if current.observationID != 0 && current.origin == "independent" {
			return ErrRightsUnavailable
		}
		if err := advanceSourceClock(ctx, tx, now.Unix()); err != nil {
			return err
		}
		closed := true
		if observationID != 0 {
			res, err := tx.ExecContext(ctx, `UPDATE metadata_title_observation
				SET eligibility = 'expired', eligibility_revision = eligibility_revision + 1
				WHERE id = ? AND eligibility = 'current'`, observationID)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			// A termination or another writer already closed this observation;
			// nothing was revoked by this attempt, so the title row stays as is.
			closed = n > 0
		}
		if !closed {
			return nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE title
			SET metadata_state = 'unavailable', poster_path = '', overview = '', year = NULL,
				revision = revision + 1
			WHERE id = ? AND kind = 'movie' AND revision = ?`, titleID, revision)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrStaleRefresh
		}
		return nil
	})
}

// markStale records a provider outage without overwriting a row a competing
// writer changed since the captured read.
func (c *Client) markStale(ctx context.Context, titleID, revision int64) error {
	return c.db.Write(ctx, func(tx *sql.Tx) error {
		current, err := readRefreshHeader(ctx, tx, titleID)
		if err != nil {
			return err
		}
		if current.revision != revision {
			return ErrStaleRefresh
		}
		res, err := tx.ExecContext(ctx, `UPDATE title SET metadata_state = 'stale', revision = revision + 1
			WHERE id = ? AND kind = 'movie' AND revision = ?`, titleID, revision)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrStaleRefresh
		}
		return nil
	})
}
