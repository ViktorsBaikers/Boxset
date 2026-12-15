package server

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// recoveryScopeKind is the durable intent one checked-scope
// activation admits. The handler rechecks the scope before any
// effect: an epoch that advanced or a choice that is no longer
// the durable one fails the job instead of acting on stale rights.
const recoveryScopeKind = "recovery.scope"

const recoveryScopeDeadline = 30 * time.Second

// ChooseRecoveryScope is the chooseRecoveryScope service: a current
// system:recover administrator activates only the exact dated
// checked set read from the horizon. The snapshot is re-read and
// rechecked (actor, epoch, freshness, exact checked membership)
// here, then the household recovery writer rechecks the same facts
// and persists the choice in its own single write — a scope that
// drifted in between conflicts there and admits nothing. Only after
// the choice commits is the legacy job admitted; an open job of
// this kind is the same work, so a replay while it is open returns
// the same row. Durable request-id replay across completed jobs
// needs the ops_request tombstone, which has no landed migration
// in this tree (see the slice evidence); nothing here deletes or
// resets accepted work.
func (s *Server) ChooseRecoveryScope(ctx context.Context, choice api.RecoveryScopeChoice) (jobs.Job, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Jobs == nil {
		return jobs.Job{}, api.ErrRecoveryScopeNoService
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return jobs.Job{}, api.ErrRecoveryScopeForbidden
	}
	epoch, err := strconv.ParseInt(choice.RestoreEpoch, 10, 64)
	if err != nil || epoch < 1 || choice.CheckedAt < 1 || len(choice.CheckedIDs) > 500 {
		return jobs.Job{}, api.ErrRecoveryScopeInvalid
	}
	var userID int64
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightSystemRecover, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrRecoveryScopeForbidden
		}
		subject, err := auth.PersistentSubjectFor(p)
		if err != nil || subject.UserID < 1 {
			return api.ErrRecoveryScopeForbidden
		}
		userID = subject.UserID
		return nil
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, auth.ErrSessionInvalid) ||
			errors.Is(authErr, api.ErrRecoveryScopeForbidden) {
			return jobs.Job{}, api.ErrRecoveryScopeForbidden
		}
		return jobs.Job{}, authErr
	}

	snapshot, err := s.GetHouseholdRecovery(ctx, actor, 500)
	if err != nil {
		if errors.Is(err, auth.ErrForbidden) || errors.Is(err, auth.ErrSessionInvalid) {
			return jobs.Job{}, api.ErrRecoveryScopeForbidden
		}
		return jobs.Job{}, err
	}
	if snapshot.RestoreEpoch != epoch {
		return jobs.Job{}, api.ErrRecoveryScopeChanged
	}
	checkedAt := time.Unix(choice.CheckedAt, 0).UTC()
	report := scopeReportOf(snapshot, checkedAt)
	checkedIDs := make([]string, 0, len(choice.CheckedIDs))
	for _, id := range choice.CheckedIDs {
		checkedIDs = append(checkedIDs, strconv.FormatInt(id, 10))
	}
	switch err := library.CheckHistoricalAcquisitionScope(report, checkedIDs, checkedAt, time.Now().UTC()); {
	case err == nil:
	case errors.Is(err, library.ErrRestoreScopeStale):
		return jobs.Job{}, api.ErrRecoveryScopeStale
	case errors.Is(err, library.ErrRestoreScopeChanged):
		return jobs.Job{}, api.ErrRecoveryScopeChanged
	case errors.Is(err, library.ErrRestoreScopeUnchecked):
		return jobs.Job{}, api.ErrRecoveryScopeUnchecked
	default:
		return jobs.Job{}, api.ErrRecoveryScopeInvalid
	}

	idsOf := func(items []requests.RecoveryItem) []int64 {
		out := make([]int64, 0, len(items))
		for _, item := range items {
			out = append(out, item.ID)
		}
		return out
	}
	// The one writer: authority, epoch, bucket facts and exact
	// coverage are rechecked and persisted atomically by the
	// household recovery owner. Drift since the snapshot read
	// conflicts here and admits no job.
	if _, err := s.ChooseHouseholdRecovery(ctx, actor, requests.RecoveryChoice{
		RestoreEpoch: epoch,
		CheckedIDs:   choice.CheckedIDs,
		ExcludedIDs:  idsOf(snapshot.Excluded),
		UnknownIDs:   idsOf(snapshot.Unknown),
	}); err != nil {
		switch {
		case errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrSessionInvalid):
			return jobs.Job{}, api.ErrRecoveryScopeForbidden
		case errors.Is(err, requests.ErrRecoveryConflict), errors.Is(err, requests.ErrRecoveryInvalid):
			return jobs.Job{}, api.ErrRecoveryScopeChanged
		default:
			return jobs.Job{}, err
		}
	}

	job, err := b.Jobs.Accept(ctx, jobs.Caller{UserID: userID}, recoveryScopeKind)
	switch {
	case errors.Is(err, jobs.ErrKindNotRunnable):
		return jobs.Job{}, api.ErrRecoveryScopeNoService
	case err != nil:
		var refused *jobs.AdmissionError
		if errors.As(err, &refused) {
			return jobs.Job{}, api.ErrRecoveryScopeBusy
		}
		return jobs.Job{}, err
	}
	return job, nil
}

// scopeReportOf projects the live household partition onto the
// dated horizon shape the library checker owns. The partition
// itself is never reclassified here: buckets stay the owner's.
func scopeReportOf(scope requests.RecoveryScope, checkedAt time.Time) library.HorizonReport {
	itemsOf := func(items []requests.RecoveryItem, bucket string) []library.ClassifiedHorizonItem {
		out := make([]library.ClassifiedHorizonItem, 0, len(items))
		for _, item := range items {
			out = append(out, library.ClassifiedHorizonItem{
				ID:          strconv.FormatInt(item.ID, 10),
				Kind:        library.HorizonKindRequest,
				Bucket:      bucket,
				FirstSeenAt: item.CreatedAt,
				ObservedAt:  item.UpdatedAt,
			})
		}
		return out
	}
	return library.HorizonReport{
		CheckedAt: checkedAt,
		Checked:   itemsOf(scope.Checked, library.HorizonChecked),
		Excluded:  itemsOf(scope.Excluded, library.HorizonExcluded),
		Unknown:   itemsOf(scope.Unknown, library.HorizonUnknown),
	}
}

// recoveryScopeHandler is the effect owner for one activation: it
// rechecks that a durable choice still stands under the current
// restore epoch before reporting the scope checked. An advanced
// epoch or a vanished choice fails honestly; no acquisition
// follows from this job beyond the checked scope it rechecks.
func recoveryScopeHandler(db *store.DB) jobs.Handler {
	return jobs.Handler{
		Kind:        recoveryScopeKind,
		Class:       jobs.ClassRequired,
		Lane:        jobs.LaneBackground,
		RunNow:      true,
		MaxAttempts: 1,
		Deadline:    recoveryScopeDeadline,
		Run: func(ctx context.Context, _ *jobs.Attempt) jobs.Outcome {
			var standing bool
			err := db.Read(ctx, func(tx *sql.Tx) error {
				q := storedb.New(tx)
				inst, err := q.GetInstallation(ctx)
				if err != nil {
					return err
				}
				var n int64
				if err := tx.QueryRowContext(ctx,
					`SELECT count(*) FROM recovery_choice WHERE restore_epoch = ?`, inst.RestoreEpoch).Scan(&n); err != nil {
					return err
				}
				standing = n > 0
				return nil
			})
			if err != nil || !standing {
				return jobs.Outcome{Result: jobs.Failed, Reason: "scope_changed"}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "scope_checked"}
		},
	}
}
