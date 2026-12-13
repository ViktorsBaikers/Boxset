package requests

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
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

// Cancel cancels the caller's own linked need on one request inside
// one writer transaction: the caller's link is unlinked and, when no
// linked member remains, the request's exact recorded limit charges
// are refunded and the shared request becomes durably cancelled with
// a request_cancel operation row, all committing or rolling back
// together. While another member stays linked the shared request,
// its status and every other need are untouched and no charge is
// refunded. A caller with no link — foreign, or already cancelled —
// receives ErrRequestNotFound, exactly as a foreign read does. The
// cancelled request stays readable by its creator as cancelled (see
// Get and List); cancellation starts no grab, removal or disposal.
func (s *Service) Cancel(ctx context.Context, actor auth.Actor, id int64) (Detail, error) {
	var result Detail
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		now := s.now().UTC()
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsWriteOwn, now, s.current)
		if err != nil {
			return err
		}
		req, err := q.GetHouseholdRequest(ctx, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		link, err := q.GetRequestLinkForUser(ctx, storedb.GetRequestLinkForUserParams{RequestID: id, UserID: userID})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRequestNotFound
			}
			return err
		}
		needID, err := CancelRequesterNeed(ctx, tx, id, userID)
		if err != nil {
			return err
		}
		var remaining int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM request_need_link WHERE request_id = ?`, id).Scan(&remaining); err != nil {
			return err
		}
		if remaining > 0 {
			result = withDecision(ctx, q, detailOf(req, needID, link.Linked))
			return nil
		}
		var charges int64
		if err := tx.QueryRowContext(ctx, `
			SELECT (SELECT count(*) FROM limit_charge WHERE request_id = ?)
			 + (SELECT count(*) FROM policy_dimension_charge WHERE request_id = ?)`, id, id).Scan(&charges); err != nil {
			return err
		}
		if charges > 0 {
			if err := CancelLimit(ctx, tx, id); err != nil {
				return err
			}
		}
		updated, err := q.CancelHouseholdRequest(ctx, storedb.CancelHouseholdRequestParams{
			Status: StatusCancelled, ReasonCode: ReasonCancelled, UpdatedAt: now.Unix(), ID: id,
		})
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrRequestConflict
			}
			return err
		}
		inst, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		var opID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM household_operation`).Scan(&opID); err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00request_cancel\x00%d", userID, id)))
		digest := hex.EncodeToString(sum[:])
		if _, err := q.InsertHouseholdOperation(ctx, storedb.InsertHouseholdOperationParams{
			ID: opID, Revision: 1, InstallationRef: inst.InstallID, SubjectKind: "user",
			SubjectUserID: sql.NullInt64{Int64: userID, Valid: true},
			OperationCode: "request_cancel", ResourceNamespace: "household_request", ResourceID: id,
			RequestID: fmt.Sprintf("cancel:%d:%d", userID, id), PayloadDigest: digest, State: "completed",
			ResultNamespace: sql.NullString{String: "household_request", Valid: true},
			ResultID:        sql.NullInt64{Int64: id, Valid: true},
			ResultRevision:  sql.NullInt64{Int64: updated.Revision, Valid: true},
			ResultDigest:    sql.NullString{String: digest, Valid: true},
			CreatedAt:       now.Unix(),
		}); err != nil {
			return err
		}
		result = detailOf(updated, needID, link.Linked)
		return nil
	})
	if err != nil {
		return Detail{}, err
	}
	return result, nil
}
