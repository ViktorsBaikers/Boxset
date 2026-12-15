package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Bounded enumeration for the recovery check: every affected known
// job/attempt path is visited in keyset pages of at most 500 rows,
// each page under its own deadline, and the total scanned work is
// capped. Exhausting the budget fails closed (review required) —
// unscanned rows past the budget can never read as a clean recovery.
const (
	recoveryPageSize    = 500
	recoveryScanBudget  = 10000
	recoveryPageTimeout = 5 * time.Second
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
	var pending []api.RecoveryPendingItem
	var pendingTotal int64
	var bin api.RecoveryBin
	// Registered job kinds decide unknown version/provenance: a pending
	// row whose kind has no handler in this binary is explicit review,
	// never silent completion. Read before the main transaction so the
	// runtime's own read does not nest inside it.
	knownKinds := map[string]bool{}
	if b.Jobs != nil {
		if kinds, err := b.Jobs.TaskKinds(ctx); err == nil {
			for _, k := range kinds {
				knownKinds[k.Kind] = true
			}
		}
	}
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
		if err := rows.Err(); err != nil {
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		// Retained pending work: open jobs and failed handler_missing
		// jobs (unknown version/provenance), plus unresolved recovery
		// attempts with their spent ordinal. Review-class rows block
		// overall readiness for every reader; the keyed items
		// themselves are administrator detail only. The denominator
		// rides along so a capped page can never shrink it silently.
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM job WHERE state IN ('queued', 'running', 'reconciling', 'review') OR (state = 'failed' AND reason_code = 'handler_missing')`).Scan(&pendingTotal); err != nil {
			return err
		}
		var attemptCount int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM client_recovery_attempt WHERE state IN ('reserved', 'running', 'unknown', 'failed', 'review')`).Scan(&attemptCount); err != nil {
			return err
		}
		pendingTotal += attemptCount
		const pendingCap = recoveryPageSize
		scanned := 0
		budgetOut := false
		var afterJobID int64
		for {
			if scanned >= recoveryScanBudget {
				budgetOut = true
				break
			}
			pageCtx, cancel := context.WithTimeout(ctx, recoveryPageTimeout)
			jobRows, err := tx.QueryContext(pageCtx, `SELECT id, kind, state, coalesce(reason_code, ''), attempts, max_attempts, revision
				FROM job WHERE (state IN ('queued', 'running', 'reconciling', 'review')
					OR (state = 'failed' AND reason_code = 'handler_missing')) AND id > ?
				ORDER BY id LIMIT ?`, afterJobID, recoveryPageSize)
			if err != nil {
				cancel()
				return err
			}
			page := 0
			for jobRows.Next() {
				page++
				scanned++
				var item api.RecoveryPendingItem
				item.Family = "job"
				if err := jobRows.Scan(&item.ID, &item.Name, &item.State, &item.Reason, &item.Attempts, &item.MaxAttempts, &item.Revision); err != nil {
					_ = jobRows.Close()
					cancel()
					return err
				}
				afterJobID = item.ID
				unknownKind := knownKinds != nil && !knownKinds[item.Name]
				item.Review = item.State == "review" || item.Reason == "handler_missing" || unknownKind
				if item.Review {
					unresolved = true
					out.ReviewRequired = true
				}
				if detail && len(pending) < pendingCap {
					pending = append(pending, item)
				}
			}
			err = jobRows.Err()
			cerr := jobRows.Close()
			cancel()
			if err != nil {
				return err
			}
			if cerr != nil {
				return cerr
			}
			if page < recoveryPageSize {
				break
			}
		}
		var afterNS, afterBlocker string
		var afterOpID, afterOrdinal int64
		for {
			if scanned >= recoveryScanBudget {
				budgetOut = true
				break
			}
			pageCtx, cancel := context.WithTimeout(ctx, recoveryPageTimeout)
			attemptRows, err := tx.QueryContext(pageCtx, `SELECT operation_namespace, operation_id, blocker_kind, state, ordinal, revision
				FROM client_recovery_attempt
				WHERE state IN ('reserved', 'running', 'unknown', 'failed', 'review')
					AND (operation_namespace, operation_id, blocker_kind, ordinal) > (?, ?, ?, ?)
				ORDER BY operation_namespace, operation_id, blocker_kind, ordinal LIMIT ?`,
				afterNS, afterOpID, afterBlocker, afterOrdinal, recoveryPageSize)
			if err != nil {
				cancel()
				return err
			}
			page := 0
			for attemptRows.Next() {
				page++
				scanned++
				var item api.RecoveryPendingItem
				item.Family = "recovery_attempt"
				item.MaxAttempts = queue.RecoveryMaxAttempts
				if err := attemptRows.Scan(&item.OperationNamespace, &item.ID, &item.Name, &item.State, &item.Attempts, &item.Revision); err != nil {
					_ = attemptRows.Close()
					cancel()
					return err
				}
				afterNS, afterOpID, afterBlocker = item.OperationNamespace, item.ID, item.Name
				afterOrdinal = item.Attempts
				item.Review = item.State == queue.RecoveryReview || item.State == queue.RecoveryUnknown
				if item.Review {
					unresolved = true
					out.ReviewRequired = true
				}
				if detail && len(pending) < pendingCap {
					pending = append(pending, item)
				}
			}
			err = attemptRows.Err()
			cerr := attemptRows.Close()
			cancel()
			if err != nil {
				return err
			}
			if cerr != nil {
				return cerr
			}
			if page < recoveryPageSize {
				break
			}
		}
		if budgetOut {
			unresolved = true
			out.ReviewRequired = true
		}
		// Historical bin adoption: one durable origin per entry under
		// the bin owner. Eligibility buckets run from that origin
		// only — never media time. An adopted entry with no origin
		// is a dating hold: it blocks overall readiness for review,
		// and no count here purges anything.
		nowSeconds := time.Now().UTC().Unix()
		floorCutoff := nowSeconds - int64(fileplace.BinFloor/time.Second)
		normalCutoff := nowSeconds - int64(fileplace.BinRetention/time.Second)
		if err := tx.QueryRowContext(ctx, `SELECT
			count(*),
			coalesce(sum(CASE WHEN adopted_at IS NOT NULL AND adopted_at > ? THEN 1 ELSE 0 END), 0),
			coalesce(sum(CASE WHEN adopted_at IS NOT NULL AND adopted_at <= ? AND adopted_at > ? THEN 1 ELSE 0 END), 0),
			coalesce(sum(CASE WHEN adopted_at IS NOT NULL AND adopted_at <= ? THEN 1 ELSE 0 END), 0),
			coalesce(sum(CASE WHEN adopted_at IS NULL THEN 1 ELSE 0 END), 0)
			FROM fileplace_bin_entry WHERE origin = 'adopted' AND state = 'adopted'`,
			floorCutoff, floorCutoff, normalCutoff, normalCutoff).Scan(
			&bin.Adopted, &bin.Protected, &bin.PressureEligible, &bin.Eligible, &bin.UnknownOrigin); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT e.root_id)
			FROM fileplace_bin_entry e JOIN fileplace_root r ON r.id = e.root_id
			WHERE e.origin = 'adopted' AND e.state = 'adopted' AND r.state <> 'available'`).Scan(&bin.UnavailableRoots); err != nil {
			return err
		}
		if bin.UnknownOrigin > 0 {
			unresolved = true
			out.ReviewRequired = true
		}
		return nil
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
		out.Pending = pending
		out.PendingTotal = pendingTotal
		out.Bin = &bin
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
