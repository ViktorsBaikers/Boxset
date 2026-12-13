package requests

import (
	"context"
	"database/sql"
	"errors"
)

// CancelRequesterNeed cancels userID's own linked need on requestID
// inside the caller's transaction and returns the cancelled need ID.
// Only the caller's request-need link is deleted: the version-need
// row stays active (cancellation is not retirement), the shared
// request row, every other member's link and need, wanted/monitor
// state, keeps and media are untouched, and no grab, removal or
// disposal runs. A publication afterwards satisfies only remaining
// linked needs, and the cancelled member's retained request root no
// longer rechecks for new effects (see RecheckRequestAuthority).
// A caller with no link on the request — foreign, or already
// cancelled — receives ErrRequestNotFound, exactly as a foreign
// read does, and nothing is deleted.
func CancelRequesterNeed(ctx context.Context, tx *sql.Tx, requestID, userID int64) (int64, error) {
	var needID int64
	if err := tx.QueryRowContext(ctx, `
		SELECT need_id FROM request_need_link WHERE request_id = ? AND user_id = ?`,
		requestID, userID).Scan(&needID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrRequestNotFound
		}
		return 0, err
	}
	var state, sourceKind string
	if err := tx.QueryRowContext(ctx, `
		SELECT state, source_kind FROM version_need WHERE id = ?`, needID).Scan(&state, &sourceKind); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ErrRequestConflict
		}
		return 0, err
	}
	if state != "active" || sourceKind != "accepted_request" {
		return 0, ErrRequestConflict
	}
	res, err := tx.ExecContext(ctx, `
		DELETE FROM request_need_link WHERE request_id = ? AND need_id = ? AND user_id = ?`,
		requestID, needID, userID)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if n != 1 {
		return 0, ErrRequestConflict
	}
	return needID, nil
}
