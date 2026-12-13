package requests

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// CanSeeRequestIdentity is the one predicate for a shared-catalogue
// overlay: only a linked requester or a current admin may see request
// identity, status, reason or count. Library membership never grants
// it. Catalogue producers call this predicate; none copy it.
func CanSeeRequestIdentity(linked, isAdmin bool) bool {
	return linked || isAdmin
}

// OverlayForSlots returns the request details the actor may see for the
// given slots, keyed by slot id, so a shared catalogue page can carry
// each viewer's own overlay without exposing foreign requests. An
// actor without a persistent own-request identity gets an empty map
// and no error: the shared catalogue stays useful, identity stays
// absent. The predicate is applied here, before any row leaves the
// service, so page order, counts and cursors are never shaped by
// private existence.
func (s *Service) OverlayForSlots(ctx context.Context, actor auth.Actor, slotIDs []int64) (map[int64]Detail, error) {
	out := map[int64]Detail{}
	seen := map[int64]bool{}
	slots := make([]int64, 0, len(slotIDs))
	for _, id := range slotIDs {
		if id > 0 && !seen[id] {
			seen[id] = true
			slots = append(slots, id)
		}
	}
	if len(slots) == 0 {
		return out, nil
	}
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		userID, _, err := userIDOf(ctx, actor, q, auth.RightRequestsReadOwn, s.now().UTC(), s.current)
		if err != nil {
			if errors.Is(err, auth.ErrForbidden) {
				return nil
			}
			return err
		}
		var role string
		if err := tx.QueryRowContext(ctx, `SELECT role FROM "user" WHERE id = ? AND disabled = 0`, userID).Scan(&role); err != nil {
			return err
		}
		isAdmin := role == "admin"
		ph := make([]string, len(slots))
		args := make([]any, 0, len(slots)+2)
		args = append(args, userID)
		for i, id := range slots {
			ph[i] = "?" + strconv.Itoa(i+2)
			args = append(args, id)
		}
		query := `SELECT r.id, r.revision, r.title_id, r.slot_id, r.status, r.reason_code, r.scope_text, r.created_by, r.created_at, r.updated_at, l.need_id, l.linked
			FROM household_request r
			LEFT JOIN request_need_link l ON l.request_id = r.id AND l.user_id = ?1
			WHERE r.slot_id IN (` + strings.Join(ph, ",") + `)
			ORDER BY r.id`
		rows, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var r storedb.HouseholdRequest
			var needID sql.NullInt64
			var linked sql.NullString
			if err := rows.Scan(&r.ID, &r.Revision, &r.TitleID, &r.SlotID, &r.Status, &r.Reason, &r.ScopeText, &r.CreatedBy, &r.CreatedAt, &r.UpdatedAt, &needID, &linked); err != nil {
				return err
			}
			isLinked := linked.Valid && needID.Valid
			if !CanSeeRequestIdentity(isLinked, isAdmin) {
				continue
			}
			if _, dup := out[r.SlotID]; dup {
				continue
			}
			need := int64(0)
			link := ""
			if isLinked {
				need = needID.Int64
				link = linked.String
			}
			out[r.SlotID] = withDecision(ctx, q, detailOf(r, need, link))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
