package queue

// Retained selected completion: the terminal queue transition over the exact
// accepted denominator. Every admitted member needs a verified imported
// outcome or an authorized skip before the work completes; a client-backed
// completion commits its waiting cleanup intent and required job in the same
// transaction, a clientless completion commits neither. This file never
// accepts a removal and never requires an Admin or removal right: the only
// authority it checks is the selected work's original import execution.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Cleanup variants. A completed work reports exactly one of them; the
// no-client variant is typed evidence, never inferred from a missing row.
const (
	CleanupNoClient = "no_client_cleanup"
	CleanupWaiting  = "waiting"
)

// CleanupJobKind is the required job a client-backed completion enqueues for
// the later cleanup consumer. The job is intent only: no removal is sent here.
const CleanupJobKind = "client.cleanup"

var (
	// ErrCompletionAuthority refuses a completion whose execution is not the
	// selected work's original import execution.
	ErrCompletionAuthority = errors.New("queue: completion authority mismatch")
	// ErrCompletionConflict refuses a stale outcome set, an unresolved
	// denominator or a carry that would rewrite a final member.
	ErrCompletionConflict = errors.New("queue: completion conflict")
	// ErrCompletionInvalid refuses a malformed completion request.
	ErrCompletionInvalid = errors.New("queue: invalid completion")
)

// CompletionRequest is one terminal attempt over one selected work.
type CompletionRequest struct {
	WorkID      int64
	ExecutionID int64
	// ExpectedOutcomeSetRef, when set, must equal the digest of the exact
	// retained outcome set at commit time.
	ExpectedOutcomeSetRef string
	Now                   int64
}

// CleanupHandoff is the typed cleanup consequence of a completion. For the
// waiting variant RemovalOperationID is always NULL here: genuine removal
// acceptance belongs to the later removal owner.
type CleanupHandoff struct {
	Variant            string `json:"variant"`
	CleanupIntentID    *int64 `json:"cleanupIntentId,omitempty"`
	RequiredJobID      *int64 `json:"requiredJobId,omitempty"`
	RemovalOperationID *int64 `json:"removalOperationId,omitempty"`
	ProducerDigest     string `json:"producerDigest,omitempty"`
}

// CompletionResult is the committed terminal state plus its handoff.
type CompletionResult struct {
	WorkID          int64          `json:"selectedWorkId"`
	OutcomeSetRef   string         `json:"outcomeSetRef"`
	Completed       bool           `json:"completed"`
	AlreadyComplete bool           `json:"alreadyComplete,omitempty"`
	Cleanup         CleanupHandoff `json:"cleanup"`
}

// OutcomeSetRefOf digests the exact retained outcome set: member identity,
// state, skip reason and placement evidence, in ordinal order.
func OutcomeSetRefOf(outcomes []FileOutcome) string {
	var b strings.Builder
	for _, o := range outcomes {
		fmt.Fprintf(&b, "%d|%d|%d|%s|%s|%s|%s|%v|%v|%d\n", o.SelectedWorkID, o.SlotID, o.Ordinal,
			o.State, o.Reason, o.EvidenceSHA256, o.CheckState, o.OperationID, o.PublicationReceiptID, o.Revision)
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func producerDigestOf(workID, itemID int64, clientID string, configRevision int64, outcomeSetRef string) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("completed|%d|%d|%s|%d|%s", workID, itemID, clientID, configRevision, outcomeSetRef)))
	return hex.EncodeToString(sum[:])
}

// CommitSelectedCompletion terminally completes one selected work when every
// retained member has a verified imported outcome or an authorized skip.
// Client-backed: the terminal CAS, the waiting cleanup intent (removal NULL)
// and the required cleanup job commit together; any failure rolls all back.
// Clientless (no tracked client item for the work): only the terminal CAS
// commits and the result is the typed no_client_cleanup variant.
func CommitSelectedCompletion(ctx context.Context, tx *sql.Tx, req CompletionRequest) (CompletionResult, error) {
	if req.WorkID < 1 || req.ExecutionID < 1 || req.Now < 0 {
		return CompletionResult{}, fmt.Errorf("%w: work, execution, now", ErrCompletionInvalid)
	}
	if req.ExpectedOutcomeSetRef != "" && !isSHA256(req.ExpectedOutcomeSetRef) {
		return CompletionResult{}, fmt.Errorf("%w: outcome set ref", ErrCompletionInvalid)
	}
	var executionID int64
	var clientID, workState string
	if err := tx.QueryRowContext(ctx, `SELECT execution_id, client_id, state FROM selected_work WHERE id = ?`, req.WorkID).
		Scan(&executionID, &clientID, &workState); err != nil {
		return CompletionResult{}, err
	}
	if executionID != req.ExecutionID {
		return CompletionResult{}, fmt.Errorf("%w: work %d", ErrCompletionAuthority, req.WorkID)
	}
	if workState == "removed" || workState == "failed" {
		return CompletionResult{}, fmt.Errorf("%w: work is %s", ErrCompletionConflict, workState)
	}
	if err := EnsureOutcomes(ctx, tx, req.WorkID, req.Now); err != nil {
		return CompletionResult{}, err
	}
	outcomes, err := ListOutcomes(ctx, tx, req.WorkID)
	if err != nil {
		return CompletionResult{}, err
	}
	var admitted int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM selected_member WHERE selected_work_id = ? AND state = 'admitted'`, req.WorkID).
		Scan(&admitted); err != nil {
		return CompletionResult{}, err
	}
	if admitted == 0 || int64(len(outcomes)) < admitted {
		return CompletionResult{}, fmt.Errorf("%w: denominator incomplete", ErrCompletionConflict)
	}
	for _, o := range outcomes {
		switch o.State {
		case OutcomeImported:
			// evidence_sha256 is an immutable insert-time key (00019): digest was validated at AdvanceOutcome time; stored proof is verified check + placement ref.
			if o.CheckState != "verified" || (o.OperationID == nil && o.PublicationReceiptID == nil) {
				return CompletionResult{}, fmt.Errorf("%w: member %d lacks verified placement", ErrCompletionConflict, o.SlotID)
			}
		case OutcomeIgnored:
			if o.Reason == "" {
				return CompletionResult{}, fmt.Errorf("%w: member %d lacks an authorized skip reason", ErrCompletionConflict, o.SlotID)
			}
		default:
			return CompletionResult{}, fmt.Errorf("%w: member %d is %s", ErrCompletionConflict, o.SlotID, o.State)
		}
	}
	setRef := OutcomeSetRefOf(outcomes)
	if req.ExpectedOutcomeSetRef != "" && req.ExpectedOutcomeSetRef != setRef {
		return CompletionResult{}, fmt.Errorf("%w: outcome set changed", ErrCompletionConflict)
	}

	// The tracked client item is the actual client-backed evidence. Its
	// absence is the clientless/rooted_local variant, never a guess.
	var itemID, itemRevision int64
	itemErr := tx.QueryRowContext(ctx,
		`SELECT id, revision FROM download_item WHERE selected_work_id = ? ORDER BY id LIMIT 1`, req.WorkID).
		Scan(&itemID, &itemRevision)
	if errors.Is(itemErr, sql.ErrNoRows) {
		result := CompletionResult{WorkID: req.WorkID, OutcomeSetRef: setRef,
			Cleanup: CleanupHandoff{Variant: CleanupNoClient}}
		if workState == "completed" {
			result.Completed, result.AlreadyComplete = true, true
			return result, nil
		}
		moved, err := completeWorkCAS(ctx, tx, req.WorkID, req.Now)
		if err != nil {
			return CompletionResult{}, err
		}
		result.Completed = moved
		result.AlreadyComplete = !moved
		return result, nil
	}
	if itemErr != nil {
		return CompletionResult{}, itemErr
	}

	// Client-backed idempotency: an already-completed work returns its one
	// waiting intent, never a second.
	if workState == "completed" {
		return existingCompletion(ctx, tx, req.WorkID, itemID, setRef)
	}
	var configRevision int64
	var removeCompleted sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT revision, remove_completed_downloads FROM client_config WHERE id = ?`, clientID).
		Scan(&configRevision, &removeCompleted); err != nil {
		return CompletionResult{}, err
	}
	policyState := "unconfigured"
	var policyConfigRevision, policyRevision, policyEpoch sql.NullInt64
	var effect sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT revision, config_revision, restore_epoch, effect
		FROM client_config_saved_policy WHERE client_id = ? AND branch = 'completed'`, clientID).
		Scan(&policyRevision, &policyConfigRevision, &policyEpoch, &effect); err == nil {
		policyState = "configured"
	} else if !errors.Is(err, sql.ErrNoRows) {
		return CompletionResult{}, err
	} else if removeCompleted.Valid && removeCompleted.Int64 == 0 {
		policyState = "disabled"
	}
	digest := producerDigestOf(req.WorkID, itemID, clientID, configRevision, setRef)
	if _, err := completeWorkCAS(ctx, tx, req.WorkID, req.Now); err != nil {
		return CompletionResult{}, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = 'imported', reason = 'all_members_complete',
		revision = revision + 1, updated_at = ? WHERE selected_work_id = ?`, req.Now, req.WorkID); err != nil {
		return CompletionResult{}, err
	}
	// completion_id is the completing selected work: the exact producer the
	// later cleanup consumer joins on, with removal_operation_id NULL until
	// the genuine removal owner accepts it.
	var intentID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO client_cleanup_intent (
		revision, removal_operation_id, item_record_id, item_revision, branch,
		completion_id, failure_history_id, producer_digest, effect, config_revision,
		policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
		seeding_revision, dependency_namespace, dependency_id, dependency_revision,
		dependency_digest, state, reason)
		VALUES (1, NULL, ?, ?, 'completed', ?, NULL, ?, ?, ?, ?, ?, ?, ?, NULL, NULL, NULL, NULL, NULL,
		'waiting_eligibility', 'waiting_cleanup')
		RETURNING id`, itemID, itemRevision, req.WorkID, digest, effect, configRevision,
		policyState, policyConfigRevision, policyRevision, policyEpoch).Scan(&intentID); err != nil {
		return CompletionResult{}, err
	}
	jobID, _, err := store.EnqueueJob(ctx, tx, store.JobIntent{
		Kind: CleanupJobKind, Class: store.JobRequired, Lane: store.JobBackground,
		DedupeKey: fmt.Sprintf("cleanup:%d:%d", req.WorkID, itemID),
		ConcurrencyKey: fmt.Sprintf("cleanup:%d:%d", req.WorkID, itemID),
		Params: map[string]string{
			"cleanupIntentId": fmt.Sprint(intentID),
			"selectedWorkId":  fmt.Sprint(req.WorkID),
			"itemRecordId":    fmt.Sprint(itemID),
			"producerDigest":  digest,
		},
		MaxAttempts: 5, DueAt: req.Now,
	})
	if err != nil {
		return CompletionResult{}, err
	}
	return CompletionResult{WorkID: req.WorkID, OutcomeSetRef: setRef, Completed: true,
		Cleanup: CleanupHandoff{Variant: CleanupWaiting, CleanupIntentID: &intentID,
			RequiredJobID: &jobID, ProducerDigest: digest}}, nil
}

func completeWorkCAS(ctx context.Context, tx *sql.Tx, workID, now int64) (bool, error) {
	result, err := tx.ExecContext(ctx, `UPDATE selected_work SET state = 'completed', revision = revision + 1, updated_at = ?
		WHERE id = ? AND state NOT IN ('completed', 'removed', 'failed')`, now, workID)
	if err != nil {
		return false, err
	}
	moved, err := result.RowsAffected()
	return moved == 1, err
}

func existingCompletion(ctx context.Context, tx *sql.Tx, workID, itemID int64, setRef string) (CompletionResult, error) {
	var intentID, jobID int64
	var digest string
	if err := tx.QueryRowContext(ctx, `SELECT id, producer_digest FROM client_cleanup_intent
		WHERE branch = 'completed' AND completion_id = ? AND item_record_id = ?`, workID, itemID).
		Scan(&intentID, &digest); err != nil {
		return CompletionResult{}, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT id FROM job WHERE kind = ? AND dedupe_key = ? ORDER BY id LIMIT 1`,
		CleanupJobKind, fmt.Sprintf("cleanup:%d:%d", workID, itemID)).Scan(&jobID); err != nil {
		return CompletionResult{}, err
	}
	return CompletionResult{WorkID: workID, OutcomeSetRef: setRef, Completed: true, AlreadyComplete: true,
		Cleanup: CleanupHandoff{Variant: CleanupWaiting, CleanupIntentID: &intentID,
			RequiredJobID: &jobID, ProducerDigest: digest}}, nil
}

// OutcomeCarry names the one retained outcome a changed selection carries
// into newly accepted work. The placement must be the source outcome's own
// verified evidence; status is never copied by name or position.
type OutcomeCarry struct {
	FromWorkID int64
	FromSlotID int64
	ToWorkID   int64
	ToSlotID   int64
	Placement  Placement
	Now        int64
}

// CarrySelectedOutcome closes the destination member with the source
// member's exact verified placement (or exact skip reason). Unresolved
// siblings on both works are untouched, and a destination already final
// with different evidence is a conflict, never a rewrite.
func CarrySelectedOutcome(ctx context.Context, tx *sql.Tx, carry OutcomeCarry) (FileOutcome, error) {
	if carry.FromWorkID < 1 || carry.FromSlotID < 1 || carry.ToWorkID < 1 || carry.ToSlotID < 1 || carry.Now < 0 {
		return FileOutcome{}, fmt.Errorf("%w: carry identity", ErrCompletionInvalid)
	}
	source, err := GetOutcome(ctx, tx, carry.FromWorkID, carry.FromSlotID)
	if err != nil {
		return FileOutcome{}, err
	}
	if err := EnsureOutcomes(ctx, tx, carry.ToWorkID, carry.Now); err != nil {
		return FileOutcome{}, err
	}
	dest, err := GetOutcome(ctx, tx, carry.ToWorkID, carry.ToSlotID)
	if err != nil {
		return FileOutcome{}, err
	}
	switch source.State {
	case OutcomeImported:
		if source.CheckState != "verified" || (source.OperationID == nil && source.PublicationReceiptID == nil) {
			return FileOutcome{}, fmt.Errorf("%w: source member is not verified", ErrCompletionConflict)
		}
		if !isSHA256(carry.Placement.EvidenceSHA256) {
			return FileOutcome{}, fmt.Errorf("%w: carry needs the original evidence digest", ErrCompletionConflict)
		}
		if samePlacement(source, carry.Placement) != "" {
			return FileOutcome{}, fmt.Errorf("%w: carry placement differs from source", ErrCompletionConflict)
		}
		placement := Placement{OperationID: source.OperationID, PublicationReceiptID: source.PublicationReceiptID,
			BinEntryID: source.BinEntryID, EvidenceSHA256: carry.Placement.EvidenceSHA256, CheckState: "verified"}
		return advanceCarried(ctx, tx, dest, OutcomeImported, source.Reason, placement, carry.Now)
	case OutcomeIgnored:
		if source.Reason == "" {
			return FileOutcome{}, fmt.Errorf("%w: source member has no skip reason", ErrCompletionConflict)
		}
		return advanceCarried(ctx, tx, dest, OutcomeIgnored, source.Reason, Placement{}, carry.Now)
	default:
		return FileOutcome{}, fmt.Errorf("%w: source member is %s, not final", ErrCompletionConflict, source.State)
	}
}

func samePlacement(source FileOutcome, p Placement) string {
	if p.EvidenceSHA256 != "" && source.EvidenceSHA256 != "" && p.EvidenceSHA256 != source.EvidenceSHA256 {
		return "evidence"
	}
	if p.OperationID != nil && (source.OperationID == nil || *p.OperationID != *source.OperationID) {
		return "operation"
	}
	if p.PublicationReceiptID != nil && (source.PublicationReceiptID == nil || *p.PublicationReceiptID != *source.PublicationReceiptID) {
		return "receipt"
	}
	return ""
}

func advanceCarried(ctx context.Context, tx *sql.Tx, dest FileOutcome, state, reason string, placement Placement, now int64) (FileOutcome, error) {
	if dest.State == state {
		if state == OutcomeImported {
			if dest.EvidenceSHA256 != "" && placement.EvidenceSHA256 != "" && dest.EvidenceSHA256 != placement.EvidenceSHA256 {
				return FileOutcome{}, fmt.Errorf("%w: destination already imported with other evidence", ErrCompletionConflict)
			}
		}
		return dest, nil
	}
	if dest.State == OutcomeImported || dest.State == OutcomeIgnored {
		return FileOutcome{}, fmt.Errorf("%w: destination already final as %s", ErrCompletionConflict, dest.State)
	}
	if dest.State == OutcomePending && state == OutcomeImported {
		if _, err := AdvanceOutcome(ctx, tx, dest.SelectedWorkID, dest.SlotID, OutcomeImporting, "", Placement{}, now); err != nil {
			return FileOutcome{}, err
		}
	}
	return AdvanceOutcome(ctx, tx, dest.SelectedWorkID, dest.SlotID, state, reason, placement, now)
}
