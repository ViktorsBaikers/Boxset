package metadata

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Refresh re-reads one movie's provider facts and applies them. A provider
// outage marks the projection stale and preserves the identity, memberships,
// media and history; it never deletes or rebinds them.
func (c *Client) Refresh(ctx context.Context, titleID int64) error {
	var metadataID sql.NullString
	if err := c.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT metadata_id FROM title WHERE id = ? AND kind = 'movie'`, titleID).Scan(&metadataID)
	}); err != nil {
		return fmt.Errorf("%w: title %d", ErrNotFound, titleID)
	}
	tmdbID, ok := ParseTMDBID(metadataID.String)
	if !metadataID.Valid || !ok {
		return fmt.Errorf("%w: title %d has no TMDB identity", ErrNotFound, titleID)
	}
	facts, err := c.GetMovie(ctx, tmdbID)
	if err != nil {
		if markErr := c.db.Write(ctx, func(tx *sql.Tx) error {
			return SetMetadataState(ctx, tx, titleID, "stale")
		}); markErr != nil {
			return errors.Join(err, markErr)
		}
		return err
	}
	return c.db.Write(ctx, func(tx *sql.Tx) error {
		return ApplyMovieFacts(ctx, tx, titleID, facts)
	})
}
