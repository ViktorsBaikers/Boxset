package queue

// The tracked queue machine: one poll per client at a time, ordered
// observations, the item state a poll derives, and the restart recovery that
// leaves a lost poll idle instead of aliasing it.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Tracked item states are the queue-facing projection.
const (
	ItemDownloading   = "downloading"
	ItemFailed        = "failed"
	ItemImportPending = "import_pending"
	ItemImportBlocked = "import_blocked"
	ItemImporting     = "importing"
	ItemImported      = "imported"
	ItemIgnored       = "ignored"
)

// ErrPollBusy: another poll of the same client is running. The caller records
// the coalesced request and does not start a second external call.
var ErrPollBusy = errors.New("queue: poll already running")

// ErrHandlingConflict: a handling save named a stale revision.
var ErrHandlingConflict = errors.New("queue: handling_conflict")

// AcquisitionHandlingSettings is the one acquisition_handling_config row
// (00037). A nil field is unconfigured: no owner choice exists yet, so the
// landed caller policies stay in force rather than a default invented here.
// An explicit false governs; an explicit true confirms the landed path.
type AcquisitionHandlingSettings struct {
	Revision                          int64  `json:"revision"`
	CompletedHandling                 *bool  `json:"completedHandling,omitempty"`
	AutoRedownloadFailed              *bool  `json:"autoRedownloadFailed,omitempty"`
	AutoRedownloadInteractiveFailures *bool  `json:"autoRedownloadInteractiveFailures,omitempty"`
	ProvenanceDigest                  string `json:"provenanceDigest"`
	UpdatedAt                         int64  `json:"updatedAt"`
}

// AcquisitionHandlingPatch carries one save: a nil field preserves the
// stored value, a non-nil field replaces only that field.
type AcquisitionHandlingPatch struct {
	CompletedHandling                 *bool
	AutoRedownloadFailed              *bool
	AutoRedownloadInteractiveFailures *bool
}

func handlingField(v *bool) string {
	switch {
	case v == nil:
		return "null"
	case *v:
		return "true"
	default:
		return "false"
	}
}

// AcquisitionHandlingDigest digests the three stored choices, so a row can
// be checked against the exact handling it claims to carry.
func AcquisitionHandlingDigest(s AcquisitionHandlingSettings) string {
	sum := sha256.Sum256([]byte("acquisition-handling|" + handlingField(s.CompletedHandling) + "|" +
		handlingField(s.AutoRedownloadFailed) + "|" + handlingField(s.AutoRedownloadInteractiveFailures)))
	return hex.EncodeToString(sum[:])
}

const handlingColumns = `revision, completed_handling, auto_redownload_failed,
	auto_redownload_interactive_failures, provenance_digest, updated_at`

func scanHandling(row interface{ Scan(...any) error }) (AcquisitionHandlingSettings, error) {
	var s AcquisitionHandlingSettings
	var completed, autoFailed, autoInteractive sql.NullInt64
	err := row.Scan(&s.Revision, &completed, &autoFailed, &autoInteractive, &s.ProvenanceDigest, &s.UpdatedAt)
	if err != nil {
		return s, err
	}
	for _, f := range []struct {
		dst **bool
		src sql.NullInt64
	}{{&s.CompletedHandling, completed}, {&s.AutoRedownloadFailed, autoFailed}, {&s.AutoRedownloadInteractiveFailures, autoInteractive}} {
		if f.src.Valid {
			v := f.src.Int64 != 0
			*f.dst = &v
		}
	}
	return s, nil
}

func nullBool(v *bool) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	if *v {
		return sql.NullInt64{Int64: 1, Valid: true}
	}
	return sql.NullInt64{Int64: 0, Valid: true}
}

// ReadAcquisitionHandling reads the handling row in tx; configured is false
// when no owner has saved one yet.
func ReadAcquisitionHandling(ctx context.Context, tx *sql.Tx) (AcquisitionHandlingSettings, bool, error) {
	s, err := scanHandling(tx.QueryRowContext(ctx,
		`SELECT `+handlingColumns+` FROM acquisition_handling_config WHERE id = 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return AcquisitionHandlingSettings{}, false, nil
	}
	return s, err == nil, err
}

// SaveAcquisitionHandling applies one patch under a compare-and-swap on the
// expected revision (0 inserts revision 1). Omitted fields preserve their
// stored values; the provenance digest is computed here, never by a caller.
func SaveAcquisitionHandling(ctx context.Context, tx *sql.Tx, expectedRevision int64, patch AcquisitionHandlingPatch, now int64) (AcquisitionHandlingSettings, error) {
	if expectedRevision < 0 || now < 0 {
		return AcquisitionHandlingSettings{}, fmt.Errorf("%w: handling revision and time", ErrHandlingConflict)
	}
	current, configured, err := ReadAcquisitionHandling(ctx, tx)
	if err != nil {
		return AcquisitionHandlingSettings{}, err
	}
	next := current
	if patch.CompletedHandling != nil {
		next.CompletedHandling = patch.CompletedHandling
	}
	if patch.AutoRedownloadFailed != nil {
		next.AutoRedownloadFailed = patch.AutoRedownloadFailed
	}
	if patch.AutoRedownloadInteractiveFailures != nil {
		next.AutoRedownloadInteractiveFailures = patch.AutoRedownloadInteractiveFailures
	}
	next.ProvenanceDigest = AcquisitionHandlingDigest(next)
	next.UpdatedAt = now
	if !configured {
		if expectedRevision != 0 {
			return AcquisitionHandlingSettings{}, fmt.Errorf("%w: handling unconfigured at revision %d", ErrHandlingConflict, expectedRevision)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO acquisition_handling_config
			(id, revision, completed_handling, auto_redownload_failed,
			 auto_redownload_interactive_failures, provenance_digest, updated_at)
			VALUES (1, 1, ?, ?, ?, ?, ?)`,
			nullBool(next.CompletedHandling), nullBool(next.AutoRedownloadFailed),
			nullBool(next.AutoRedownloadInteractiveFailures), next.ProvenanceDigest, now); err != nil {
			return AcquisitionHandlingSettings{}, fmt.Errorf("%w: handling exists: %v", ErrHandlingConflict, err)
		}
		next.Revision = 1
		return next, nil
	}
	if current.Revision != expectedRevision {
		return AcquisitionHandlingSettings{}, fmt.Errorf("%w: stale handling revision %d", ErrHandlingConflict, expectedRevision)
	}
	res, err := tx.ExecContext(ctx, `UPDATE acquisition_handling_config SET
		revision = revision + 1, completed_handling = ?, auto_redownload_failed = ?,
		auto_redownload_interactive_failures = ?, provenance_digest = ?, updated_at = ?
		WHERE id = 1 AND revision = ?`,
		nullBool(next.CompletedHandling), nullBool(next.AutoRedownloadFailed),
		nullBool(next.AutoRedownloadInteractiveFailures), next.ProvenanceDigest, now, expectedRevision)
	if err != nil {
		return AcquisitionHandlingSettings{}, err
	}
	if moved, _ := res.RowsAffected(); moved != 1 {
		return AcquisitionHandlingSettings{}, fmt.Errorf("%w: stale handling revision %d", ErrHandlingConflict, expectedRevision)
	}
	next.Revision++
	return next, nil
}

// PollReport is one poll's bounded result.
type PollReport struct {
	Coalesced  bool            `json:"coalesced"`
	Generation int64           `json:"generation"`
	Observed   int             `json:"observed"`
	Completed  int             `json:"completed"`
	Failed     int             `json:"failed"`
	Failures   []FailureResult `json:"failures,omitempty"`
}

// Machine is the queue over one installation store. Now is the one clock the
// poll and the outcome rows share.
type Machine struct {
	DB  *store.DB
	Now func() time.Time
	// Search is the one bounded re-search the failed-download policy may run.
	// Nil means a configured failure records its strike without a send.
	Search SearchFunc
	// Failure is the configured failed-download policy.
	Failure FailurePolicy
}

// NewMachine returns the queue over one store.
func NewMachine(db *store.DB) *Machine {
	return &Machine{DB: db, Now: func() time.Time { return time.Now().UTC() }}
}

func (m *Machine) now() int64 { return m.Now().Unix() }

// Poll observes one configured client once. A second call while the first is
// running coalesces instead of starting another external call. A lost session
// advances the generation so a later poll never aliases the old sequence.
func (m *Machine) Poll(ctx context.Context, clientID string, poller client.Poller) (PollReport, error) {
	if clientID == "" || poller == nil {
		return PollReport{}, fmt.Errorf("%w: client and poller are required", ErrObservationInvalid)
	}
	now := m.now()
	var report PollReport
	var generation int64
	started := false
	err := m.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := ensurePoll(ctx, tx, clientID); err != nil {
			return err
		}
		poll, err := readPoll(ctx, tx, clientID)
		if err != nil {
			return err
		}
		generation = poll.Generation
		report.Generation = generation
		if poll.State == "running" {
			if err := coalescePoll(ctx, tx, clientID); err != nil {
				return err
			}
			report.Coalesced = true
			return nil
		}
		res, err := tx.ExecContext(ctx, `UPDATE download_poll SET state = 'running', started_at = ?, revision = revision + 1
			WHERE client_id = ? AND state = 'idle'`, now, clientID)
		if err != nil {
			return err
		}
		moved, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if moved != 1 {
			report.Coalesced = true
			return nil
		}
		started = true
		return nil
	})
	if err != nil {
		return PollReport{}, err
	}
	if !started {
		return report, nil
	}

	observations, observeErr := poller.Observe(ctx)
	if observeErr != nil {
		// The poll must go idle even when the caller's context is the one the
		// observer just ended: leaving it running would alias the next poll.
		resetCtx := context.WithoutCancel(ctx)
		resetErr := m.DB.Write(resetCtx, func(tx *sql.Tx) error {
			if sessionLoss(observeErr) {
				_, err := tx.ExecContext(resetCtx, `UPDATE download_poll SET generation = generation + 1,
					reset_at = ?, state = 'idle', finished_at = ?, revision = revision + 1 WHERE client_id = ?`,
					now, now, clientID)
				return err
			}
			_, err := tx.ExecContext(resetCtx, `UPDATE download_poll SET state = 'idle', finished_at = ?, revision = revision + 1
				WHERE client_id = ? AND state = 'running'`, now, clientID)
			return err
		})
		if resetErr != nil {
			return report, errors.Join(observeErr, fmt.Errorf("queue: poll reset: %w", resetErr))
		}
		return report, observeErr
	}

	err = m.DB.Write(ctx, func(tx *sql.Tx) error {
		sequence, err := NextSequence(ctx, tx, clientID, generation)
		if err != nil {
			return err
		}
		for _, observation := range observations {
			if observation.ClientID != "" && observation.ClientID != clientID {
				continue
			}
			observation.ClientID = clientID
			if err := ValidateObservation(Observation{
				ClientID: observation.ClientID, ItemID: observation.ItemID, Generation: generation,
				Sequence: sequence, State: observation.State, Reason: observation.Reason, ObservedAt: now,
			}); err != nil {
				continue
			}
			if _, err := RecordObservation(ctx, tx, Observation{
				ClientID: clientID, ItemID: observation.ItemID, Generation: generation, Sequence: sequence,
				State: observation.State, Reason: observation.Reason, ObservedAt: now,
			}); err != nil {
				return err
			}
			sequence++
			report.Observed++
			var failure FailureResult
			completing, err := applyObservation(ctx, tx, clientID, observation, now, m.Failure, &failure)
			if err != nil {
				return err
			}
			if failure.ClientID != "" {
				report.Failures = append(report.Failures, failure)
			}
			if completing {
				report.Completed++
			}
			if observation.State == client.ItemFailed {
				report.Failed++
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE download_poll SET state = 'idle', finished_at = ?, revision = revision + 1
			WHERE client_id = ? AND state = 'running'`, m.now(), clientID)
		return err
	})
	if err != nil {
		return report, err
	}
	for i := range report.Failures {
		if err := m.runResearch(ctx, &report.Failures[i]); err != nil {
			return report, err
		}
	}
	return report, nil
}

// RecoverPoll restarts a poll that a crash left running. The generation is kept:
// the observations already stored under it remain ordered, and the next poll
// continues at the next sequence instead of rewriting the prefix.
func (m *Machine) RecoverPoll(ctx context.Context, clientID string) error {
	return m.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE download_poll SET state = 'idle', finished_at = ?, revision = revision + 1
			WHERE client_id = ? AND state = 'running'`, m.now(), clientID)
		return err
	})
}

// TrackItem registers the client item one accepted selected work produced. It is
// idempotent on the client's own item identity.
func (m *Machine) TrackItem(ctx context.Context, clientID string, workID int64, itemID, protocol, name string, sizeBytes int64) (int64, error) {
	var id int64
	err := m.DB.Write(ctx, func(tx *sql.Tx) error {
		return trackItem(ctx, tx, clientID, workID, itemID, protocol, name, sizeBytes, m.now(), &id)
	})
	return id, err
}

func trackItem(ctx context.Context, tx *sql.Tx, clientID string, workID int64, itemID, protocol, name string, sizeBytes, now int64, out *int64) error {
	var existing int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM download_item WHERE client_id = ? AND item_id = ?`, clientID, itemID).Scan(&existing)
	if err == nil {
		// An item first observed before its submission was bound attaches to the
		// work now. The CAS leaves an item already bound to another work alone.
		if workID > 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE download_item SET selected_work_id = ?,
				revision = revision + 1, updated_at = ?
				WHERE id = ? AND selected_work_id IS NULL`, workID, now, existing); err != nil {
				return err
			}
		}
		if out != nil {
			*out = existing
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var work sql.NullInt64
	if workID > 0 {
		work = sql.NullInt64{Int64: workID, Valid: true}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO download_item
		(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason,
		 completed_at, import_started_at, revision, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 'downloading', '', NULL, NULL, 1, ?, ?)`,
		clientID, work, itemID, protocol, name, sizeBytes, now, now)
	if err != nil {
		// A concurrent tracker won the pair: attach through the same CAS instead
		// of returning its duplicate-key error.
		var won int64
		if lookup := tx.QueryRowContext(ctx, `SELECT id FROM download_item WHERE client_id = ? AND item_id = ?`, clientID, itemID).Scan(&won); lookup == nil {
			if workID > 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE download_item SET selected_work_id = ?,
					revision = revision + 1, updated_at = ?
					WHERE id = ? AND selected_work_id IS NULL`, workID, now, won); err != nil {
					return err
				}
			}
			if out != nil {
				*out = won
			}
			return nil
		}
		return err
	}
	if out != nil {
		*out, err = res.LastInsertId()
	}
	return err
}

// applyObservation derives the tracked item's state and freezes the pending
// outcomes a completion now owns. It reports whether this observation first
// completed the item.
func applyObservation(ctx context.Context, tx *sql.Tx, clientID string, observation client.ItemObservation, now int64, policy FailurePolicy, failure *FailureResult) (bool, error) {
	item, err := getItem(ctx, tx, clientID, observation.ItemID)
	if errors.Is(err, sql.ErrNoRows) {
		workID, err := resolveWork(ctx, tx, clientID, observation.ItemID, now)
		if err != nil {
			return false, err
		}
		// An unmatched client item is observed for history but owns no queue
		// row: tracking it would invent a work it never had.
		if workID == 0 {
			return false, nil
		}
		if err := trackItem(ctx, tx, clientID, workID, observation.ItemID, protocolOf(ctx, tx, workID), observation.Name, observation.SizeBytes, now, nil); err != nil {
			return false, err
		}
		item, err = getItem(ctx, tx, clientID, observation.ItemID)
		if err != nil {
			return false, err
		}
	} else if err != nil {
		return false, err
	}
	// A tracked row without its work is not bound yet. Only the exact accepted
	// submission item binds it; a title guess would attach the wrong work.
	if !item.SelectedWorkID.Valid {
		workID, err := resolveWork(ctx, tx, clientID, observation.ItemID, now)
		if err != nil {
			return false, err
		}
		if workID == 0 {
			return false, nil
		}
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET selected_work_id = ?,
			revision = revision + 1, updated_at = ?
			WHERE id = ? AND selected_work_id IS NULL`, workID, now, item.ID); err != nil {
			return false, err
		}
		item.SelectedWorkID = sql.NullInt64{Int64: workID, Valid: true}
	}
	if item.Name == "" || item.SizeBytes == 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET name = ?, size_bytes = ? WHERE id = ?`,
			observation.Name, observation.SizeBytes, item.ID); err != nil {
			return false, err
		}
	}
	switch observation.State {
	case client.ItemDownloading:
		return false, nil
	case client.ItemCompleted:
		// A repeat completion observation never resurrects an item whose work is
		// already final: imported, or deliberately ignored after a user removal.
		if item.State == ItemImportPending || item.State == ItemImporting || item.State == ItemImported || item.State == ItemIgnored {
			return false, nil
		}
		state, reason := ItemImportPending, "completed"
		if item.SelectedWorkID.Valid {
			if err := EnsureOutcomes(ctx, tx, item.SelectedWorkID.Int64, now); err != nil {
				return false, err
			}
			open, err := openOutcomeCount(ctx, tx, item.SelectedWorkID.Int64)
			if err != nil {
				return false, err
			}
			// A completed item whose work has no open member cannot start an
			// import. Name that cause instead of reporting a healthy completion.
			if open == 0 {
				state, reason = ItemImportBlocked, "no_admitted_member"
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = ?, reason = ?,
			completed_at = COALESCE(completed_at, ?), revision = revision + 1, updated_at = ? WHERE id = ?`,
			state, reason, now, now, item.ID); err != nil {
			return false, err
		}
		return true, nil
	case client.ItemFailed:
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = 'failed', reason = ?,
			revision = revision + 1, updated_at = ? WHERE id = ? AND state NOT IN ('imported','ignored')`,
			boundedReason(observation.Reason, "client_failed"), now, item.ID); err != nil {
			return false, err
		}
		if failure != nil {
			strike, err := strikeFailure(ctx, tx, clientID, observation.ItemID, observation.Reason, now, policy, false)
			if err != nil {
				return false, err
			}
			if item.State == "failed" {
				// A repeated failure observation never sends another search.
				strike.ReSearch = false
			}
			*failure = strike
		}
		if item.SelectedWorkID.Valid {
			// A client failure before any member completion still freezes one
			// failed outcome per admitted member, so the cause is retained.
			if err := EnsureOutcomes(ctx, tx, item.SelectedWorkID.Int64, now); err != nil {
				return false, err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE download_outcome SET state = 'failed', reason = ?,
				revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND state IN ('pending','blocked')`,
				boundedReason(observation.Reason, "client_failed"), now, item.SelectedWorkID.Int64); err != nil {
				return false, err
			}
		}
		return false, nil
	case client.ItemRemoved:
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = 'ignored', reason = 'client_removed',
			revision = revision + 1, updated_at = ? WHERE id = ? AND state NOT IN ('imported','ignored')`, now, item.ID); err != nil {
			return false, err
		}
		if item.SelectedWorkID.Valid {
			// Removal skips only what never started. A failed sibling keeps its
			// failure and an importing member keeps its placement in flight, so
			// the removal cannot erase why the work did not complete.
			if _, err := tx.ExecContext(ctx, `UPDATE download_outcome SET state = 'ignored', reason = 'client_removed',
				revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND state IN ('pending','blocked')`,
				now, item.SelectedWorkID.Int64); err != nil {
				return false, err
			}
		}
		return false, nil
	}
	return false, nil
}

// resolveWork matches one observed item to an accepted submission by the exact
// client item id the submission recorded. qBittorrent's add endpoints return no
// item id, so a submission with an empty item_id also binds through the retained
// artifact's btih/v1 against the observed torrent hash; a title or name is never
// a binding. An unmatched item is observed but never tracked.
func resolveWork(ctx context.Context, tx *sql.Tx, clientID, itemID string, now int64) (int64, error) {
	if itemID == "" {
		return 0, nil
	}
	var workID int64
	err := tx.QueryRowContext(ctx, `SELECT i.selected_work_id
		FROM grab_intent i JOIN grab_submission s ON s.intent_id = i.id
		WHERE i.client_id = ? AND s.item_id = ?
		ORDER BY i.id LIMIT 1`, clientID, itemID).Scan(&workID)
	if err == nil {
		return workID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var submissionID int64
	err = tx.QueryRowContext(ctx, `SELECT s.id, i.selected_work_id
		FROM grab_submission s JOIN grab_intent i ON i.id = s.intent_id
		JOIN release_artifact a ON a.id = i.artifact_id
		WHERE i.client_id = ? AND s.item_id = '' AND a.infohash_v1 = ?
		ORDER BY i.id LIMIT 1`, clientID, itemID).Scan(&submissionID, &workID)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	// The matched id is persisted before the item is tracked, so the next poll
	// binds through the exact submission identity instead of matching again.
	if _, err := tx.ExecContext(ctx, `UPDATE grab_submission SET item_id = ?, revision = revision + 1, updated_at = ?
		WHERE id = ? AND item_id = ''`, itemID, now, submissionID); err != nil {
		return 0, err
	}
	return workID, nil
}

func protocolOf(ctx context.Context, tx *sql.Tx, workID int64) string {
	if workID == 0 {
		return "torrent"
	}
	var protocol string
	if err := tx.QueryRowContext(ctx, `SELECT protocol FROM selected_work WHERE id = ?`, workID).Scan(&protocol); err == nil {
		return protocol
	}
	return "torrent"
}

func openOutcomeCount(ctx context.Context, tx *sql.Tx, workID int64) (int64, error) {
	var open int64
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_outcome
		WHERE selected_work_id = ? AND state NOT IN ('imported','ignored')`, workID).Scan(&open)
	return open, err
}

func getItem(ctx context.Context, tx *sql.Tx, clientID, itemID string) (downloadItem, error) {
	var item downloadItem
	err := tx.QueryRowContext(ctx, `SELECT id, client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason
		FROM download_item WHERE client_id = ? AND item_id = ?`, clientID, itemID).
		Scan(&item.ID, &item.ClientID, &item.SelectedWorkID, &item.ItemID, &item.Protocol, &item.Name, &item.SizeBytes, &item.State, &item.Reason)
	return item, err
}

type downloadItem struct {
	ID             int64
	ClientID       string
	SelectedWorkID sql.NullInt64
	ItemID         string
	Protocol       string
	Name           string
	SizeBytes      int64
	State          string
	Reason         string
}

func ensurePoll(ctx context.Context, tx *sql.Tx, clientID string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO download_poll (client_id, generation, state, coalesced, revision)
		VALUES (?, 0, 'idle', 0, 1) ON CONFLICT (client_id) DO NOTHING`, clientID)
	return err
}

type pollRow struct {
	ClientID   string
	Generation int64
	State      string
	Revision   int64
}

func readPoll(ctx context.Context, tx *sql.Tx, clientID string) (pollRow, error) {
	var p pollRow
	err := tx.QueryRowContext(ctx, `SELECT client_id, generation, state, revision FROM download_poll WHERE client_id = ?`, clientID).
		Scan(&p.ClientID, &p.Generation, &p.State, &p.Revision)
	return p, err
}

func coalescePoll(ctx context.Context, tx *sql.Tx, clientID string) error {
	_, err := tx.ExecContext(ctx, `UPDATE download_poll SET coalesced = coalesced + 1, revision = revision + 1
		WHERE client_id = ? AND state = 'running'`, clientID)
	return err
}

// sessionLoss reports a client refusal that invalidated the session, never a
// transport failure: only a lost session resets the poll cursor.
func sessionLoss(err error) bool {
	var refusal *outbound.Error
	if !errors.As(err, &refusal) {
		return false
	}
	return refusal.Params["status"] == fmt.Sprint(http.StatusUnauthorized) ||
		refusal.Params["status"] == fmt.Sprint(http.StatusForbidden)
}

func boundedReason(value, fallback string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return fallback
	}
	if len(value) > 64 {
		return value[:64]
	}
	return value
}

// ListItems returns one keyset page of tracked items and the total count.
func (m *Machine) ListItems(ctx context.Context, after int64, limit int) ([]QueueItem, int64, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		return nil, 0, false, fmt.Errorf("%w: page limit", ErrObservationInvalid)
	}
	var items []QueueItem
	var total int64
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_item`).Scan(&total); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT d.id, d.client_id, d.item_id, d.protocol, d.name, d.size_bytes,
			d.state, d.reason, d.completed_at, d.import_started_at, d.selected_work_id, d.updated_at
			FROM download_item d WHERE d.id > ? ORDER BY d.id LIMIT ?`, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var item QueueItem
			var completed, started, work sql.NullInt64
			if err := rows.Scan(&item.ID, &item.ClientID, &item.ItemID, &item.Protocol, &item.Name,
				&item.SizeBytes, &item.State, &item.Reason, &completed, &started, &work, &item.UpdatedAt); err != nil {
				return err
			}
			item.CompletedAt = intPtr(completed)
			item.ImportStartedAt = intPtr(started)
			item.SelectedWorkID = intPtr(work)
			items = append(items, item)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, 0, false, err
	}
	more := false
	if len(items) > limit {
		items = items[:limit]
		more = true
	}
	return items, total, more, nil
}

// QueueItem is one tracked activity item.
type QueueItem struct {
	ID              int64  `json:"id"`
	ClientID        string `json:"clientId"`
	SelectedWorkID  *int64 `json:"selectedWorkId,omitempty"`
	ItemID          string `json:"itemId"`
	Protocol        string `json:"protocol"`
	Name            string `json:"name"`
	SizeBytes       int64  `json:"sizeBytes"`
	State           string `json:"state"`
	Reason          string `json:"reason,omitempty"`
	CompletedAt     *int64 `json:"completedAt,omitempty"`
	ImportStartedAt *int64 `json:"importStartedAt,omitempty"`
	UpdatedAt       int64  `json:"updatedAt"`
}
