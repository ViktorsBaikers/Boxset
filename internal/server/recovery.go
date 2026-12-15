package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ScopedRecovery is the getScopedRecovery service: current authority
// first, then the durable affected-recovery ledger grouped by blocker
// kind and state. It writes nothing and runs no owner: restart already
// invoked the real owners (restore journal, key check, restored-work
// reconcile, jobs recovery) inside Start, and the ledger rows they left
// unresolved are exactly the affected scopes that stay fenced. Safe
// reads therefore stay available in the ready state while OverallReady
// stays false until every group resolves. Only a private-read-eligible
// administrator receives groups and counts; a member receives the same
// readiness words with no private detail at all.
func (s *Server) ScopedRecovery(ctx context.Context) (api.ScopedRecovery, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.ScopedRecovery{}, api.ErrBackupNoService
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.ScopedRecovery{}, api.ErrBackupForbidden
	}
	state := s.currentState()
	out := api.ScopedRecovery{
		State:     string(state),
		ReadReady: state == Ready || state == Draining,
	}
	detail := false
	unresolved := false
	var groups []api.RecoveryGroup
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		detail = privateReadEligible(actor, p)
		rows, err := tx.QueryContext(ctx, `SELECT blocker_kind, state, count(*) FROM client_recovery_attempt
			WHERE state IN ('reserved', 'running', 'unknown', 'failed', 'review')
			GROUP BY blocker_kind, state ORDER BY blocker_kind, state`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var blocker, rowState string
			var count int64
			if err := rows.Scan(&blocker, &rowState, &count); err != nil {
				return err
			}
			if count <= 0 {
				continue
			}
			unresolved = true
			if rowState == queue.RecoveryReview || rowState == queue.RecoveryUnknown {
				out.ReviewRequired = true
			}
			if detail {
				groups = append(groups, api.RecoveryGroup{
					BlockerKind: blocker,
					State:       rowState,
					NextAction:  recoveryNextAction(rowState),
					Count:       count,
				})
			}
		}
		return rows.Err()
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, api.ErrBackupForbidden) ||
			errors.Is(authErr, auth.ErrSessionInvalid) {
			return api.ScopedRecovery{}, api.ErrBackupForbidden
		}
		return api.ScopedRecovery{}, authErr
	}
	out.OverallReady = state == Ready && !unresolved
	if detail {
		out.Groups = groups
	}
	return out, nil
}

// HistoricalHorizon is the getHistoricalHorizon service: the actual
// household recovery reader's dated checked/excluded/unknown
// partition, stamped with the instant it was checked. It writes
// nothing and grants nothing: unknown work stays unknown for review
// and no newer effect follows from reading the horizon.
func (s *Server) HistoricalHorizon(ctx context.Context, limit int64) (api.Horizon, error) {
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.Horizon{}, api.ErrBackupForbidden
	}
	scope, err := s.GetHouseholdRecovery(ctx, actor, limit)
	if err != nil {
		if errors.Is(err, auth.ErrForbidden) || errors.Is(err, auth.ErrSessionInvalid) {
			return api.Horizon{}, api.ErrBackupForbidden
		}
		return api.Horizon{}, err
	}
	items := func(in []requests.RecoveryItem) []api.RecoveryItem {
		out := make([]api.RecoveryItem, 0, len(in))
		for _, i := range in {
			out = append(out, api.RecoveryItem{
				ID: i.ID, TitleID: i.TitleID, Status: i.Status, Reason: i.Reason,
				Bucket: i.Bucket, CreatedAt: i.CreatedAt.Unix(), UpdatedAt: i.UpdatedAt.Unix(),
			})
		}
		return out
	}
	return api.Horizon{
		RestoreEpoch: scope.RestoreEpoch,
		Mode:         scope.Mode,
		CheckedAt:    time.Now().UTC().Unix(),
		Checked:      items(scope.Checked),
		Excluded:     items(scope.Excluded),
		Unknown:      items(scope.Unknown),
	}, nil
}

// recoveryNextAction mirrors the queue ledger's derived next action for
// an unresolved state; an unexpected state is review, never none.
func recoveryNextAction(state string) string {
	switch state {
	case queue.RecoveryReserved, queue.RecoveryFailed:
		return "retry_affected"
	case queue.RecoveryRunning, queue.RecoveryUnknown:
		return "reconciling"
	default:
		return "review"
	}
}
