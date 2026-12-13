package queue

// The failed-download path: one client-reported release failure records its
// reason, keeps a native blocklist strike and asks for at most one bounded
// re-search. Local, probe and root refusals are never release strikes: they say
// something about this installation, not about the release.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// FailurePolicy is the configured failed-download policy. ReSearch asks the
// queue to run one bounded search after the failure committed; SkipReDownload
// is the owner's flag that suppresses it.
type FailurePolicy struct {
	ReSearch       bool
	SkipReDownload bool
}

// SearchFunc runs one bounded indexer search. The queue never imports the
// indexer package; the composition supplies the actual source.
type SearchFunc func(ctx context.Context, sourceID int64, query string) error

// FailureResult is what one failed observation decided.
type FailureResult struct {
	ClientID         string `json:"clientId"`
	ItemID           string `json:"itemId"`
	Strike           bool   `json:"strike"`
	BlocklistID      int64  `json:"blocklistId,omitempty"`
	ReleaseKey       string `json:"releaseKey,omitempty"`
	Query            string `json:"query,omitempty"`
	SourceID         int64  `json:"sourceId,omitempty"`
	ReSearch         bool   `json:"reSearch,omitempty"`
	Searched         bool   `json:"searched,omitempty"`
	SearchError      string `json:"searchError,omitempty"`
	Reason           string `json:"reason"`
	IntentID         int64  `json:"-"`
	FailureHistoryID int64  `json:"failureHistoryId,omitempty"`
	CleanupIntentID  int64  `json:"cleanupIntentId,omitempty"`
	ProducerDigest   string `json:"producerDigest,omitempty"`
}

// ErrFailureInvalid refuses a failure that names no tracked item.
var ErrFailureInvalid = errors.New("queue: invalid failure observation")

// localFailure reports a failure that is not about the release. The prefixes are
// the fixed reason families the import owners publish.
func localFailure(reason string) bool {
	for _, prefix := range []string{"local_", "probe_", "root_", "space_", "permission_"} {
		if strings.HasPrefix(reason, prefix) {
			return true
		}
	}
	return false
}

// strikeFailure records one native blocklist row for a tracked client failure.
// It reads only durable accepted work; a failure with no accepted release key
// stays a plain failed item and never invents a strike.
func strikeFailure(ctx context.Context, tx *sql.Tx, clientID, itemID, reason string, now int64, policy FailurePolicy, serverLocal bool) (FailureResult, error) {
	out := FailureResult{ClientID: clientID, ItemID: itemID, Reason: boundedReason(reason, "client_failed")}
	if serverLocal && localFailure(out.Reason) {
		return out, nil
	}
	var (
		workID                 int64
		executionID            int64
		itemRecordID           int64
		itemRevision           int64
		workState              string
		releaseKey, protocol   string
		titleName, indexer     sql.NullString
		infohashV1, infohashV2 sql.NullString
		sourceID               sql.NullInt64
		titleID, slotID        sql.NullInt64
	)
	err := tx.QueryRowContext(ctx, `SELECT w.id, w.release_key, w.protocol, w.execution_id, w.state,
			d.id, d.revision,
			(SELECT t.name FROM selected_member m
				JOIN slot s ON s.id = m.slot_id
				JOIN title t ON t.id = s.title_id
				WHERE m.selected_work_id = w.id ORDER BY m.ordinal LIMIT 1),
			(SELECT s.title_id FROM selected_member m
				JOIN slot s ON s.id = m.slot_id
				WHERE m.selected_work_id = w.id ORDER BY m.ordinal LIMIT 1),
			(SELECT m.slot_id FROM selected_member m
				WHERE m.selected_work_id = w.id ORDER BY m.ordinal LIMIT 1),
			COALESCE(ic.name, CAST(r.source_id AS TEXT)), a.infohash_v1, a.infohash_v2, r.source_id
		FROM download_item d
		JOIN selected_work w ON w.id = d.selected_work_id
		JOIN release_cache r ON r.id = w.release_id
		LEFT JOIN indexer_config ic ON ic.id = r.source_id
		LEFT JOIN release_artifact a ON a.id = r.artifact_id
		WHERE d.client_id = ? AND d.item_id = ?`, clientID, itemID).
		Scan(&workID, &releaseKey, &protocol, &executionID, &workState, &itemRecordID, &itemRevision,
			&titleName, &titleID, &slotID, &indexer, &infohashV1, &infohashV2, &sourceID)
	if errors.Is(err, sql.ErrNoRows) {
		// An untracked completion has no accepted release to strike.
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("queue: failure strike: %w", err)
	}
	if releaseKey == "" {
		out.Reason = "no_release_key"
		return out, nil
	}
	title := strings.TrimSpace(titleName.String)
	if title == "" {
		title = releaseKey
	}
	if len(title) > 512 {
		title = title[:512]
	}
	infohash := infohashV1.String
	if infohash == "" {
		infohash = infohashV2.String
	}
	indexerName := indexer.String
	if len(indexerName) > 128 {
		indexerName = indexerName[:128]
	}
	out.ReleaseKey = releaseKey
	out.Query = title
	out.SourceID = sourceID.Int64
	var removeFailed sql.NullInt64
	if err := tx.QueryRowContext(ctx, `SELECT remove_failed_downloads FROM client_config WHERE id = ?`, clientID).Scan(&removeFailed); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	if removeFailed.Valid && removeFailed.Int64 == 0 {
		// The owner chose to keep failed downloads: the same choice skips the
		// automatic re-download search.
		policy.SkipReDownload = true
	}
	if handling, configured, herr := ReadAcquisitionHandling(ctx, tx); herr != nil {
		return out, herr
	} else if configured {
		// An explicit handling choice governs this failure in the same
		// transaction that records it. Unconfigured fields preserve the
		// caller policy above; the interactive field applies only to a
		// user-origin grab, never to an automatic one.
		if handling.AutoRedownloadFailed != nil && !*handling.AutoRedownloadFailed {
			policy.ReSearch = false
		}
		if handling.AutoRedownloadInteractiveFailures != nil && !*handling.AutoRedownloadInteractiveFailures {
			var origin string
			if err := tx.QueryRowContext(ctx, `SELECT origin FROM auth_execution WHERE id = ?`, executionID).Scan(&origin); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return out, err
			} else if origin == "user_execution" {
				policy.ReSearch = false
			}
		}
	}
	if policy.ReSearch && !policy.SkipReDownload && out.SourceID > 0 {
		out.ReSearch = true
		if err := enqueueResearch(ctx, tx, workID, &out, now); err != nil {
			return out, err
		}
	}

	var existing int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM blocklist WHERE release_key = ?`, releaseKey).Scan(&existing)
	switch {
	case err == nil:
		out.BlocklistID = existing
	case errors.Is(err, sql.ErrNoRows):
		res, ierr := tx.ExecContext(ctx, `INSERT INTO blocklist
			(release_key, title, protocol, indexer, infohash, reason, origin, state, created_at)
			VALUES (?, ?, ?, ?, ?, ?, 'native', 'active', ?)`,
			releaseKey, title, protocol, indexerName, infohash, out.Reason, now)
		if ierr != nil {
			// A concurrent strike of the same release converges on the one row.
			if lookup := tx.QueryRowContext(ctx, `SELECT id FROM blocklist WHERE release_key = ?`, releaseKey).Scan(&existing); lookup == nil {
				out.BlocklistID = existing
			} else {
				return out, ierr
			}
		} else if out.BlocklistID, err = res.LastInsertId(); err != nil {
			return out, err
		}
	default:
		return out, err
	}
	out.Strike = true
	// The causal failed-cleanup handoff commits in this same transaction:
	// history row, waiting intent (removal NULL until genuine acceptance)
	// and its required job, or none of it. Client-backed work only: this
	// join already proved a tracked item over accepted work, and a
	// completed work keeps its own completion cleanup instead.
	if workState != "completed" && workState != "removed" && titleID.Valid {
		if err := recordFailedCleanup(ctx, tx, failedCleanupInput{
			clientID: clientID, itemID: itemID, workID: workID, executionID: executionID,
			itemRecordID: itemRecordID, itemRevision: itemRevision,
			titleID: titleID.Int64, slotID: slotID, title: title, protocol: protocol,
			indexerName: indexerName, releaseKey: releaseKey, reason: out.Reason, now: now,
		}, &out); err != nil {
			return out, err
		}
	}
	return out, nil
}

type failedCleanupInput struct {
	clientID     string
	itemID       string
	workID       int64
	executionID  int64
	itemRecordID int64
	itemRevision int64
	titleID      int64
	slotID       sql.NullInt64
	title        string
	protocol     string
	indexerName  string
	releaseKey   string
	reason       string
	now          int64
}

// recordFailedCleanup writes the causal failure history row for the grab
// execution, then the failed-branch waiting cleanup intent tied to it with
// removal_operation_id NULL and its required job, all in the caller's
// transaction. A replay of the same failure converges on the one history
// row and the one intent; neither a second search nor a fake completion is
// created here.
func recordFailedCleanup(ctx context.Context, tx *sql.Tx, in failedCleanupInput, out *FailureResult) error {
	historyID, err := ImportHistory(ctx, tx, HistoryEntry{
		Kind: HistoryNativeOperation, TitleID: in.titleID, SlotID: intPtr(in.slotID),
		NativeOperationID: &in.executionID, EventTime: in.now, ObservedAt: in.now,
		Outcome: HistoryFailed, Reason: in.reason,
		Detail: ImportedDetail{
			Release:  ImportedReleaseFacts{Title: in.title, Protocol: in.protocol, IndexerName: in.indexerName},
			Download: ImportedDownloadFacts{Client: in.clientID, ClientItemID: in.itemID},
		},
	})
	if err != nil {
		return fmt.Errorf("queue: failed history: %w", err)
	}
	out.FailureHistoryID = historyID
	var existingID int64
	var existingDigest string
	err = tx.QueryRowContext(ctx, `SELECT id, producer_digest FROM client_cleanup_intent
		WHERE branch = 'failed' AND failure_history_id = ? AND item_record_id = ?`,
		historyID, in.itemRecordID).Scan(&existingID, &existingDigest)
	if err == nil {
		out.CleanupIntentID = existingID
		out.ProducerDigest = existingDigest
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var configRevision int64
	var removeFailed sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT revision, remove_failed_downloads FROM client_config WHERE id = ?`, in.clientID).
		Scan(&configRevision, &removeFailed); err != nil {
		return err
	}
	policyState := "unconfigured"
	var policyConfigRevision, policyRevision, policyEpoch sql.NullInt64
	var effect sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT revision, config_revision, restore_epoch, effect
		FROM client_config_saved_policy WHERE client_id = ? AND branch = 'failed'`, in.clientID).
		Scan(&policyRevision, &policyConfigRevision, &policyEpoch, &effect); err == nil {
		policyState = "configured"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	} else if removeFailed.Valid && removeFailed.Int64 == 0 {
		policyState = "disabled"
	}
	causal := sha256.Sum256([]byte(fmt.Sprintf("failed|%s|%s|%s|%s|%d",
		in.clientID, in.itemID, in.reason, in.releaseKey, historyID)))
	digest := sha256.Sum256([]byte(fmt.Sprintf("failed-cleanup|%d|%d|%s|%d|%s",
		in.workID, in.itemRecordID, in.clientID, configRevision, hex.EncodeToString(causal[:]))))
	producerDigest := hex.EncodeToString(digest[:])
	var intentID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO client_cleanup_intent (
		revision, removal_operation_id, item_record_id, item_revision, branch,
		completion_id, failure_history_id, producer_digest, effect, config_revision,
		policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
		seeding_revision, dependency_namespace, dependency_id, dependency_revision,
		dependency_digest, state, reason)
		VALUES (1, NULL, ?, ?, 'failed', NULL, ?, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL, NULL, NULL,
		'waiting_eligibility', 'waiting_cleanup')
		RETURNING id`, in.itemRecordID, in.itemRevision, historyID, producerDigest, effect,
		configRevision, policyState, policyConfigRevision, policyRevision, policyEpoch).Scan(&intentID); err != nil {
		return err
	}
	if _, _, err := store.EnqueueJob(ctx, tx, store.JobIntent{
		Kind: CleanupJobKind, Class: store.JobRequired, Lane: store.JobBackground,
		DedupeKey:      fmt.Sprintf("cleanup-failed:%d:%d", historyID, in.itemRecordID),
		ConcurrencyKey: fmt.Sprintf("cleanup-failed:%d:%d", historyID, in.itemRecordID),
		Params: map[string]string{
			"branch":           "failed",
			"cleanupIntentId":  fmt.Sprint(intentID),
			"failureHistoryId": fmt.Sprint(historyID),
			"selectedWorkId":   fmt.Sprint(in.workID),
			"itemRecordId":     fmt.Sprint(in.itemRecordID),
			"producerDigest":   producerDigest,
		},
		MaxAttempts: 5, DueAt: in.now,
	}); err != nil {
		return err
	}
	out.CleanupIntentID = intentID
	out.ProducerDigest = producerDigest
	return nil
}

// KindResearch is the durable one-shot re-search a failed download requested.
const KindResearch = "queue.research"

// enqueueResearch writes the re-search intent in the same transaction as the
// failure and its strike, so a crash before the send resumes it at start.
func enqueueResearch(ctx context.Context, tx *sql.Tx, workID int64, out *FailureResult, now int64) error {
	id, _, err := store.EnqueueJob(ctx, tx, store.JobIntent{
		Kind:           KindResearch,
		Class:          store.JobOptional,
		Lane:           store.JobBackground,
		DedupeKey:      "research:" + strconv.FormatInt(workID, 10),
		ConcurrencyKey: "research:" + strconv.FormatInt(out.SourceID, 10),
		Params: map[string]string{
			"sourceId": strconv.FormatInt(out.SourceID, 10),
			"query":    out.Query,
			"clientId": out.ClientID,
			"itemId":   out.ItemID,
		},
		MaxAttempts: 1,
		DueAt:       now,
	})
	if err != nil {
		return err
	}
	out.IntentID = id
	return nil
}

// ResearchHandler runs the durable re-search intent. A search is a bounded read,
// so reconciling one that a crash left running repeats it without an effect.
func ResearchHandler(machine *Machine) jobs.Handler {
	run := func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
		sourceID, err := strconv.ParseInt(attempt.Params["sourceId"], 10, 64)
		query := attempt.Params["query"]
		if err != nil || sourceID <= 0 || strings.TrimSpace(query) == "" || len(query) > 512 ||
			len(attempt.Params["clientId"]) > 64 || len(attempt.Params["itemId"]) > 512 {
			return jobs.Outcome{Result: jobs.Failed, Reason: "research_invalid"}
		}
		if err := machine.search(ctx, sourceID, query); err != nil {
			return jobs.Outcome{Result: jobs.Failed, Reason: "search_failed"}
		}
		return jobs.Outcome{Result: jobs.Succeeded, Reason: "research_complete"}
	}
	return jobs.Handler{
		Kind: KindResearch, Class: jobs.ClassOptional, Lane: jobs.LaneBackground,
		RunNow: true, MaxAttempts: 1, Deadline: 60 * time.Second,
		Run: run, Reconcile: run,
	}
}

// researchInlineLease names the row the inline path claimed. A later boot
// reconciles an interrupted attempt instead of silently treating it as the
// runtime's.
const researchInlineLease = "queue:inline-research"

// claimResearch takes the queued intent the failure transaction wrote. The
// runtime claims only queued rows, so a row claimed here cannot also run as a
// scheduled attempt; a row the runtime already took is left to it.
func (m *Machine) claimResearch(ctx context.Context, id int64) (bool, error) {
	now := m.now()
	var claimed int64
	err := m.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE job SET state = 'running', lease_owner = ?,
			attempts = attempts + 1, attempt_started_at = ?, updated_at = ?, revision = revision + 1
			WHERE id = ? AND state = 'queued'
			  AND NOT EXISTS (
			    SELECT 1 FROM job AS k
			    WHERE k.concurrency_key = job.concurrency_key
			      AND k.state IN ('running', 'reconciling', 'review'))`,
			researchInlineLease, now, now, id)
		if err != nil {
			return err
		}
		claimed, err = res.RowsAffected()
		return err
	})
	return claimed == 1, err
}

// runResearch performs the one bounded search after the failure committed and
// closes the durable intent it claimed. A row the runtime already took, a
// missing searcher or a cancelled caller leaves the send to the start
// reconciler instead of sending twice.
func (m *Machine) runResearch(ctx context.Context, out *FailureResult) error {
	if !out.ReSearch || out.IntentID == 0 || m.Search == nil {
		return nil
	}
	claimed, err := m.claimResearch(ctx, out.IntentID)
	if err != nil || !claimed {
		return err
	}
	searchErr := m.search(ctx, out.SourceID, out.Query)
	if ctx.Err() != nil {
		// The attempt was interrupted; requeue it so the reconciler owns the send.
		return m.requeueResearch(context.WithoutCancel(ctx), out.IntentID)
	}
	out.Searched = searchErr == nil
	state, reason := store.JobSucceeded, "research_complete"
	if searchErr != nil {
		state, reason = store.JobFailed, "search_failed"
		out.SearchError = reason
	}
	ok, err := m.DB.FinishJob(context.WithoutCancel(ctx), out.IntentID, state, reason, nil, m.now())
	if err != nil {
		return err
	}
	if !ok {
		// The intent row is not open; the reconciler owns the retry.
		out.Searched = false
	}
	return nil
}

// requeueResearch returns an interrupted inline attempt to the queue with its
// attempt count reset, so the one bounded send is not spent by a refused claim.
func (m *Machine) requeueResearch(ctx context.Context, id int64) error {
	now := m.now()
	_, err := m.DB.RequeueJob(ctx, id, 0, now, "research_interrupted", nil, now)
	return err
}

// RecordFailure records one producer-side failure for a tracked item. A local,
// probe or root refusal is retained on the item and its member outcomes but
// never becomes a release strike or a re-search.
func (m *Machine) RecordFailure(ctx context.Context, clientID, itemID, reason string, policy FailurePolicy) (FailureResult, error) {
	if clientID == "" || itemID == "" {
		return FailureResult{}, ErrFailureInvalid
	}
	var out FailureResult
	err := m.DB.Write(ctx, func(tx *sql.Tx) error {
		item, err := getItem(ctx, tx, clientID, itemID)
		if err != nil {
			return err
		}
		now := m.now()
		if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = 'failed', reason = ?,
			revision = revision + 1, updated_at = ? WHERE id = ? AND state NOT IN ('imported','ignored')`,
			boundedReason(reason, "client_failed"), now, item.ID); err != nil {
			return err
		}
		if item.SelectedWorkID.Valid {
			if err := EnsureOutcomes(ctx, tx, item.SelectedWorkID.Int64, now); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE download_outcome SET state = 'failed', reason = ?,
				revision = revision + 1, updated_at = ? WHERE selected_work_id = ? AND state IN ('pending','blocked')`,
				boundedReason(reason, "client_failed"), now, item.SelectedWorkID.Int64); err != nil {
				return err
			}
		}
		out, err = strikeFailure(ctx, tx, clientID, itemID, reason, now, policy, true)
		return err
	})
	if err != nil {
		return out, err
	}
	if err := m.runResearch(ctx, &out); err != nil {
		return out, err
	}
	return out, nil
}

// search runs the injected one bounded search. A missing searcher is reported
// as no search, never as a successful one.
func (m *Machine) search(ctx context.Context, sourceID int64, query string) error {
	if m.Search == nil || sourceID <= 0 || strings.TrimSpace(query) == "" {
		return ErrFailureInvalid
	}
	return m.Search(ctx, sourceID, query)
}

// ImportedRemovalParticipant names the production participant over the existing
// 00014 rows. The scalar capture and reconciliation live in install so the
// restore owner, stopped command and pre-Server startup share one codec.
type ImportedRemovalParticipant = install.OriginalImportedRemovalRecovery

// NewImportedRemovalParticipant returns the stateless production participant.
func NewImportedRemovalParticipant() ImportedRemovalParticipant {
	return install.OriginalImportedRemovalRecovery{}
}

// QualifyImportedBlocklist reports whether an imported prohibition may match a
// native candidate. Only an active row with a known protocol and an exact
// profile binding is usable; an unknown or unsupported row is retained but
// never treated as a known nonmatch or an active strike.
func QualifyImportedBlocklist(e BlocklistEntry) (string, error) {
	if e.Origin != BlocklistImported {
		return "native", nil
	}
	if e.State == BlocklistRemoved {
		return "removed", nil
	}
	if e.Protocol != "torrent" && e.Protocol != "usenet" {
		return "unknown", nil
	}
	if e.SourceHeader == "" {
		return "unsupported", nil
	}
	if err := ValidateBlocklistEntry(e); err != nil {
		return "", err
	}
	return "usable", nil
}
