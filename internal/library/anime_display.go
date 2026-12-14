package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// AnimeDisplay is one title's persisted numbering display choice. It rides
// the seeded anime_title_property row (00028): changing it touches only
// that title's preferred_order and revision, never canonical IDs, slots,
// coverage or files, and never another title.
type AnimeDisplay struct {
	TitleID        TitleID
	PreferredOrder string
	Revision       int64
}

// SetAnimeDisplay persists one title's absolute/seasonal display under the
// property revision CAS. A title with no seeded anime property (or no such
// title) is ErrNotFound: display is never fabricated for a title outside
// explicit anime scope.
func (l *Library) SetAnimeDisplay(ctx context.Context, title TitleID, order string, expectedRevision int64) (AnimeDisplay, error) {
	if title <= 0 {
		return AnimeDisplay{}, invalid("title_id", "must be positive")
	}
	if order != "absolute" && order != "seasonal" {
		return AnimeDisplay{}, invalid("preferred_order", "must be absolute or seasonal")
	}
	if expectedRevision < 0 {
		return AnimeDisplay{}, invalid("expected_revision", "must not be negative")
	}
	var out AnimeDisplay
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		var have int64
		err := tx.QueryRowContext(ctx, `SELECT revision FROM anime_title_property WHERE title_id = ?`, int64(title)).Scan(&have)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: anime property for title %d", ErrNotFound, int64(title))
		}
		if err != nil {
			return err
		}
		if have != expectedRevision {
			return fmt.Errorf("%w: anime display revision %d, not %d", ErrIdentityConflict, have, expectedRevision)
		}
		rev := expectedRevision + 1
		res, err := tx.ExecContext(ctx, `UPDATE anime_title_property
			SET preferred_order = ?, revision = ? WHERE title_id = ? AND revision = ?`,
			order, rev, int64(title), expectedRevision)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return err
		}
		out = AnimeDisplay{TitleID: title, PreferredOrder: order, Revision: rev}
		return nil
	})
	if err != nil {
		return AnimeDisplay{}, err
	}
	return out, nil
}
