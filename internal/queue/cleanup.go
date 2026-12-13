package queue

// Independent client cleanup consumer: the handler for the required
// client.cleanup jobs the completed/failed producers enqueue. It consumes
// only admitted intents: a waiting intent is first admitted through the
// removal owner (AcceptRemoval, saved-policy execution), and a removal is
// sent only for a pending intent through the configured client's real
// driver. A send error is never read as absence: the intent records
// unknown and reconciliation decides by observing the client, never by
// sending again. The job claim charges every attempt before any physical
// work, and this handler never returns Progress, so the persisted attempt
// count is the lifetime send ledger: at most cleanupMaxSends attempts may
// reach a send, across disable, re-enable and restart. Verified import
// state is never touched here.

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// cleanupMaxSends bounds lifetime removal sends for one intent, inner
// retry costs included: the outbound client never retries a mutation, so
// one charged attempt carries at most one removal send.
const cleanupMaxSends = 3

const (
	// cleanupDeadline bounds one admission, exchange and observation,
	// including the driver's own login and verification reads.
	cleanupDeadline = 15 * time.Second
	// cleanupDisabledRetry paces rechecks of a disabled client. A disabled
	// client receives no send and no observation.
	cleanupDisabledRetry = 5 * time.Minute
)

// CleanupDriverSource builds the configured driver for one client. The
// composition supplies the real clientDrivers; no other adapter is used.
type CleanupDriverSource interface {
	Driver(ctx context.Context, clientID string) (client.Driver, error)
}

type cleanupIntentRow struct {
	state            string
	effect           sql.NullString
	removalOperation sql.NullInt64
	itemRecordID     int64
	clientID         string
	itemID           string
	enabled          bool
}

// CleanupHandler runs the durable client.cleanup work. Reconcile never
// sends and never admits: it only observes whether the record is gone.
func CleanupHandler(machine *Machine, drivers func() CleanupDriverSource) jobs.Handler {
	run := func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
		return runCleanup(ctx, machine, drivers, attempt)
	}
	reconcile := func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
		return reconcileCleanup(ctx, machine, drivers, attempt)
	}
	return jobs.Handler{
		Kind: CleanupJobKind, Class: jobs.ClassRequired, Lane: jobs.LaneBackground,
		MaxAttempts: cleanupMaxSends, Deadline: cleanupDeadline,
		Run: run, Reconcile: reconcile,
	}
}

func loadCleanupIntent(ctx context.Context, db *store.DB, id int64) (cleanupIntentRow, error) {
	var in cleanupIntentRow
	err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT state, effect, removal_operation_id, item_record_id
			FROM client_cleanup_intent WHERE id = ?`, id).
			Scan(&in.state, &in.effect, &in.removalOperation, &in.itemRecordID); err != nil {
			return err
		}
		var enabled int64
		if err := tx.QueryRowContext(ctx, `SELECT d.client_id, d.item_id, c.enabled
			FROM download_item d JOIN client_config c ON c.id = d.client_id WHERE d.id = ?`, in.itemRecordID).
			Scan(&in.clientID, &in.itemID, &enabled); err != nil {
			return err
		}
		in.enabled = enabled != 0
		return nil
	})
	return in, err
}

func cleanupIntentID(attempt *jobs.Attempt) (int64, bool) {
	id, err := strconv.ParseInt(attempt.Params["cleanupIntentId"], 10, 64)
	return id, err == nil && id > 0
}

func runCleanup(ctx context.Context, machine *Machine, drivers func() CleanupDriverSource, attempt *jobs.Attempt) jobs.Outcome {
	id, ok := cleanupIntentID(attempt)
	if !ok || machine == nil || machine.DB == nil {
		return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_invalid"}
	}
	in, err := loadCleanupIntent(ctx, machine.DB, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
		}
		return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_unavailable"}
	}
	switch in.state {
	case RemovalStateComplete:
		return jobs.Outcome{Result: jobs.Succeeded, Reason: "cleanup_complete"}
	case RemovalStateUnknown, RemovalStateReconciling:
		// An unobserved send owns no new send; reconciliation decides.
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	case RemovalStateWaiting:
		if !in.enabled {
			return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_client_disabled", RetryAfter: cleanupDisabledRetry}
		}
		if !in.effect.Valid {
			return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
		}
		now := machine.now()
		if err := machine.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := AcceptRemoval(ctx, tx, RemovalRequest{CleanupIntentID: id, Effect: in.effect.String, Now: now})
			return err
		}); err != nil {
			switch {
			case errors.Is(err, ErrRemovalAuthority):
				return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
			case errors.Is(err, ErrRemovalHeld):
				return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_held"}
			case errors.Is(err, ErrRemovalConflict):
				return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_conflict"}
			default:
				return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_admission_failed"}
			}
		}
		in, err = loadCleanupIntent(ctx, machine.DB, id)
		if err != nil {
			return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_unavailable"}
		}
		if in.state != RemovalStatePending {
			if in.state == RemovalStateComplete {
				return jobs.Outcome{Result: jobs.Succeeded, Reason: "cleanup_complete"}
			}
			return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
		}
	case RemovalStatePending:
		// Already admitted: only a pending intent is consumable.
	default:
		return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
	}
	if !in.enabled {
		return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_client_disabled", RetryAfter: cleanupDisabledRetry}
	}
	if !in.removalOperation.Valid || in.itemID == "" {
		return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
	}
	if attempt.Attempts > cleanupMaxSends {
		// Lifetime send budget spent: separate review, import untouched.
		if err := machine.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE client_cleanup_intent
				SET state = 'review', reason = 'cleanup_exhausted', revision = revision + 1
				WHERE id = ? AND state = 'pending' AND removal_operation_id = ?`,
				id, in.removalOperation.Int64)
			return err
		}); err != nil {
			return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_record_failed"}
		}
		return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_exhausted"}
	}
	source := drivers()
	if source == nil {
		return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_driver_unavailable"}
	}
	driver, err := source.Driver(ctx, in.clientID)
	if err != nil || driver == nil {
		return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_driver_unavailable"}
	}
	ref := client.ItemRef{ClientID: in.clientID, ItemID: in.itemID}
	if err := driver.Remove(ctx, ref); err != nil {
		recordCleanupUnknown(ctx, machine, id)
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	if _, err := driver.Locate(ctx, ref); err != nil {
		if errors.Is(err, client.ErrItemNotFound) {
			if recordErr := recordCleanupAbsent(ctx, machine, id); recordErr != nil {
				return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_record_failed"}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "cleanup_removed"}
		}
		recordCleanupUnknown(ctx, machine, id)
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	// The record is observably still there: the send did not apply.
	return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_still_present"}
}

func reconcileCleanup(ctx context.Context, machine *Machine, drivers func() CleanupDriverSource, attempt *jobs.Attempt) jobs.Outcome {
	id, ok := cleanupIntentID(attempt)
	if !ok || machine == nil || machine.DB == nil {
		return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_invalid"}
	}
	in, err := loadCleanupIntent(ctx, machine.DB, id)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
		}
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	if in.state == RemovalStateComplete {
		return jobs.Outcome{Result: jobs.Succeeded, Reason: "cleanup_complete"}
	}
	if in.state != RemovalStatePending && in.state != RemovalStateUnknown && in.state != RemovalStateReconciling {
		return jobs.Outcome{Result: jobs.Failed, Reason: "cleanup_not_eligible"}
	}
	if !in.enabled || in.itemID == "" || !in.removalOperation.Valid {
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	source := drivers()
	if source == nil {
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	driver, err := source.Driver(ctx, in.clientID)
	if err != nil || driver == nil {
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	ref := client.ItemRef{ClientID: in.clientID, ItemID: in.itemID}
	if _, err := driver.Locate(ctx, ref); err != nil {
		if errors.Is(err, client.ErrItemNotFound) {
			if recordErr := recordCleanupAbsent(ctx, machine, id); recordErr != nil {
				return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
			}
			return jobs.Outcome{Result: jobs.Succeeded, Reason: "cleanup_removed"}
		}
		return jobs.Outcome{Result: jobs.Unknown, Reason: "cleanup_unknown"}
	}
	return jobs.Outcome{Result: jobs.Retry, Reason: "cleanup_still_present"}
}

func recordCleanupAbsent(ctx context.Context, machine *Machine, id int64) error {
	return machine.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := RecordRemoval(ctx, tx, RemovalObservation{CleanupIntentID: id, RecordAbsent: true, Now: machine.now()})
		return err
	})
}

func recordCleanupUnknown(ctx context.Context, machine *Machine, id int64) {
	// Best effort only: the job row carries the unknown to reconciliation
	// even when this recording is refused, and reconciliation re-reads the
	// intent state before it acts.
	_ = machine.DB.Write(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		_, err := RecordRemoval(ctx, tx, RemovalObservation{CleanupIntentID: id, Unknown: true, Now: machine.now()})
		return err
	})
}
