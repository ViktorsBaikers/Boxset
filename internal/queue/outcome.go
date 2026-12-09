package queue

// The per-member queue outcome: one immutable key row per selected member and
// the only place the queue decides that a member imported or was truthfully
// skipped. The selected-work scope is 00017's; this file never invents a member.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Outcome states. A pending member stays pending while an admitted sibling
// imports; only imported and ignored are final.
const (
	OutcomePending   = "pending"
	OutcomeImporting = "importing"
	OutcomeImported  = "imported"
	OutcomeBlocked   = "blocked"
	OutcomeFailed    = "failed"
	OutcomeIgnored   = "ignored"
)

var (
	// ErrOutcomeInvalid refuses an outcome that violates the state machine or
	// the immutable key rules before any write.
	ErrOutcomeInvalid = errors.New("queue: invalid outcome")
	// ErrOutcomeConflict refuses a stale revision or a transition that would
	// rewrite a final member.
	ErrOutcomeConflict = errors.New("queue: outcome conflict")
)

// FileOutcome is one member's durable queue outcome. The key fields freeze on
// first write; placement fields advance only through AdvanceOutcome.
type FileOutcome struct {
	ID                   int64  `json:"id"`
	SelectedWorkID       int64  `json:"selectedWorkId"`
	SlotID               int64  `json:"slotId"`
	Ordinal              int64  `json:"ordinal"`
	State                string `json:"state"`
	Reason               string `json:"reason,omitempty"`
	ObservationID        *int64 `json:"observationId,omitempty"`
	AdmissionID          *int64 `json:"admissionId,omitempty"`
	IntentID             *int64 `json:"intentId,omitempty"`
	SubmissionID         *int64 `json:"submissionId,omitempty"`
	ExecutionID          *int64 `json:"executionId,omitempty"`
	ImportedIdentity     string `json:"importedIdentity,omitempty"`
	ImportedMaterial     string `json:"importedMaterial,omitempty"`
	SourceProfileBinding string `json:"sourceProfileBinding,omitempty"`
	SourceHeader         string `json:"sourceHeader,omitempty"`
	ReleaseKey           string `json:"releaseKey,omitempty"`
	EvidenceSHA256       string `json:"evidenceSha256,omitempty"`
	CheckState           string `json:"checkState"`
	BindingSHA256        string `json:"bindingSha256,omitempty"`
	OperationID          *int64 `json:"operationId,omitempty"`
	PublicationReceiptID *int64 `json:"publicationReceiptId,omitempty"`
	BinEntryID           *int64 `json:"binEntryId,omitempty"`
	Revision             int64  `json:"revision"`
	CreatedAt            int64  `json:"createdAt"`
	UpdatedAt            int64  `json:"updatedAt"`
}

// Placement is the accepted physical evidence one imported member records. A
// caller supplies the exact operation and its committed receipt; neither is
// inferred from a client item.
type Placement struct {
	OperationID          *int64
	PublicationReceiptID *int64
	BinEntryID           *int64
	EvidenceSHA256       string
	CheckState           string
}

// EnsureOutcomes freezes one pending outcome for every admitted member of a
// selected work that does not have one yet. The member scope never changes: a
// later admission appends another row, it never rewrites an existing one.
func EnsureOutcomes(ctx context.Context, tx *sql.Tx, workID int64, now int64) error {
	if workID < 1 {
		return fmt.Errorf("%w: work id", ErrOutcomeInvalid)
	}
	_, err := tx.ExecContext(ctx, `
		INSERT INTO download_outcome (
			selected_work_id, slot_id, ordinal, state, reason, observation_id, admission_id,
			intent_id, submission_id, execution_id, imported_identity, imported_material,
			source_profile_binding, source_header, release_key, evidence_sha256, check_state,
			binding_sha256, operation_id, publication_receipt_id, bin_entry_id,
			revision, created_at, updated_at
		)
		SELECT m.selected_work_id, m.slot_id, m.ordinal, 'pending', 'pending',
		       a.observation_id, a.observation_id, i.id, s.id, w.execution_id,
		       '', '', NULL, '', w.release_key, '', 'pending', '', NULL, NULL, NULL,
		       1, ?, ?
		FROM selected_member m
		JOIN selected_work w ON w.id = m.selected_work_id
		LEFT JOIN member_admission a
		       ON a.selected_work_id = m.selected_work_id AND a.slot_id = m.slot_id AND a.decision = 'admitted'
		LEFT JOIN grab_intent i ON i.selected_work_id = m.selected_work_id
		LEFT JOIN grab_submission s ON s.intent_id = i.id
		WHERE m.selected_work_id = ? AND m.state = 'admitted'
		ON CONFLICT (selected_work_id, slot_id) DO NOTHING`, now, now, workID)
	return err
}

const outcomeColumns = `id, selected_work_id, slot_id, ordinal, state, reason, observation_id, admission_id,
	intent_id, submission_id, execution_id, imported_identity, imported_material,
	source_profile_binding, source_header, release_key, evidence_sha256, check_state,
	binding_sha256, operation_id, publication_receipt_id, bin_entry_id, revision, created_at, updated_at`

func scanOutcome(row interface{ Scan(...any) error }) (FileOutcome, error) {
	var o FileOutcome
	var observation, admission, intent, submission, execution sql.NullInt64
	var profile, binding sql.NullString
	var operation, publication, bin sql.NullInt64
	if err := row.Scan(&o.ID, &o.SelectedWorkID, &o.SlotID, &o.Ordinal, &o.State, &o.Reason,
		&observation, &admission, &intent, &submission, &execution, &o.ImportedIdentity,
		&o.ImportedMaterial, &profile, &o.SourceHeader, &o.ReleaseKey, &o.EvidenceSHA256,
		&o.CheckState, &binding, &operation, &publication, &bin, &o.Revision, &o.CreatedAt, &o.UpdatedAt); err != nil {
		return FileOutcome{}, err
	}
	o.ObservationID = intPtr(observation)
	o.AdmissionID = intPtr(admission)
	o.IntentID = intPtr(intent)
	o.SubmissionID = intPtr(submission)
	o.ExecutionID = intPtr(execution)
	o.OperationID = intPtr(operation)
	o.PublicationReceiptID = intPtr(publication)
	o.BinEntryID = intPtr(bin)
	if profile.Valid {
		o.SourceProfileBinding = profile.String
	}
	if binding.Valid {
		o.BindingSHA256 = binding.String
	}
	return o, nil
}

func intPtr(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	v := value.Int64
	return &v
}

// GetOutcome reads one member's current outcome.
func GetOutcome(ctx context.Context, tx *sql.Tx, workID, slotID int64) (FileOutcome, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+outcomeColumns+` FROM download_outcome WHERE selected_work_id = ? AND slot_id = ?`, workID, slotID)
	return scanOutcome(row)
}

// ListOutcomes reads every outcome of one selected work in ordinal order.
func ListOutcomes(ctx context.Context, tx *sql.Tx, workID int64) ([]FileOutcome, error) {
	rows, err := tx.QueryContext(ctx, `SELECT `+outcomeColumns+` FROM download_outcome WHERE selected_work_id = ? ORDER BY ordinal`, workID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []FileOutcome
	for rows.Next() {
		o, err := scanOutcome(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// AdvanceOutcome moves one member through the closed state machine and records
// the placement evidence an import produced. It fails closed on a stale
// revision, a final member or an invalid transition.
func AdvanceOutcome(ctx context.Context, tx *sql.Tx, workID, slotID int64, state, reason string, placement Placement, now int64) (FileOutcome, error) {
	current, err := GetOutcome(ctx, tx, workID, slotID)
	if err != nil {
		return FileOutcome{}, err
	}
	if !allowedTransition(current.State, state) {
		return FileOutcome{}, fmt.Errorf("%w: %s to %s", ErrOutcomeInvalid, current.State, state)
	}
	checkState := current.CheckState
	if state == OutcomeImported {
		if placement.CheckState != "verified" {
			return FileOutcome{}, fmt.Errorf("%w: imported member needs a verified check", ErrOutcomeInvalid)
		}
		if placement.OperationID == nil && placement.PublicationReceiptID == nil {
			return FileOutcome{}, fmt.Errorf("%w: imported member needs a placement reference", ErrOutcomeInvalid)
		}
		if placement.EvidenceSHA256 == "" || !isSHA256(placement.EvidenceSHA256) {
			return FileOutcome{}, fmt.Errorf("%w: imported member needs its evidence digest", ErrOutcomeInvalid)
		}
		checkState = placement.CheckState
	} else if placement.CheckState != "" {
		checkState = placement.CheckState
	}
	result, err := tx.ExecContext(ctx, `UPDATE download_outcome SET
			state = ?, reason = ?, check_state = ?,
			operation_id = COALESCE(?, operation_id),
			publication_receipt_id = COALESCE(?, publication_receipt_id),
			bin_entry_id = COALESCE(?, bin_entry_id),
			revision = revision + 1, updated_at = ?
		WHERE id = ? AND revision = ?`,
		state, reason, checkState, placement.OperationID, placement.PublicationReceiptID,
		placement.BinEntryID, now, current.ID, current.Revision)
	if err != nil {
		return FileOutcome{}, err
	}
	moved, err := result.RowsAffected()
	if err != nil {
		return FileOutcome{}, err
	}
	if moved != 1 {
		return FileOutcome{}, fmt.Errorf("%w: stale revision", ErrOutcomeConflict)
	}
	if state == OutcomeImporting {
		if err := MarkWorkImporting(ctx, tx, workID, now); err != nil {
			return FileOutcome{}, err
		}
	}
	return GetOutcome(ctx, tx, workID, slotID)
}

func allowedTransition(from, to string) bool {
	switch from {
	case OutcomePending:
		return to == OutcomeImporting || to == OutcomeBlocked || to == OutcomeFailed || to == OutcomeIgnored
	case OutcomeImporting:
		return to == OutcomeImported || to == OutcomeBlocked || to == OutcomeFailed
	case OutcomeBlocked:
		return to == OutcomeImporting || to == OutcomeIgnored || to == OutcomeFailed
	default:
		return false
	}
}

func isSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := range len(value) {
		c := value[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// CompleteSelectedWork reports whether every retained selected member has a
// final outcome and, only then, marks the selected work and its tracked item
// imported. A single imported member never completes the work.
func CompleteSelectedWork(ctx context.Context, tx *sql.Tx, workID int64, now int64) (bool, error) {
	// The denominator is exactly what EnsureOutcomes admitted: a member that was
	// still admitted gets its pending key here, so a late admission blocks the
	// completion instead of slipping past it.
	if err := EnsureOutcomes(ctx, tx, workID, now); err != nil {
		return false, err
	}
	var members, outcomes, open int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM selected_member
		WHERE selected_work_id = ? AND state = 'admitted'`, workID).Scan(&members); err != nil {
		return false, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(CASE WHEN state NOT IN ('imported','ignored') THEN 1 ELSE 0 END), 0)
		FROM download_outcome WHERE selected_work_id = ?`, workID).Scan(&outcomes, &open); err != nil {
		return false, err
	}
	// Every admitted member needs its key, and a member removed after admission
	// keeps its retained outcome in the denominator. A missing key or one open
	// outcome (pending, blocked, importing or failed) is not completion.
	if members == 0 || outcomes < members || open != 0 {
		return false, nil
	}
	// Only the caller that moves the work to completed may mark the item
	// imported: a work already completed, removed or failed leaves the item
	// alone and reports no new completion.
	result, err := tx.ExecContext(ctx, `UPDATE selected_work SET state = 'completed', revision = revision + 1, updated_at = ?
		WHERE id = ? AND state NOT IN ('completed', 'removed', 'failed')`, now, workID)
	if err != nil {
		return false, err
	}
	moved, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if moved != 1 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE download_item SET state = 'imported', reason = 'all_members_complete',
		revision = revision + 1, updated_at = ? WHERE selected_work_id = ?`, now, workID); err != nil {
		return false, err
	}
	return true, nil
}

// MarkWorkImporting reflects one admitted member starting its placement on the
// tracked item without touching any pending sibling.
func MarkWorkImporting(ctx context.Context, tx *sql.Tx, workID int64, now int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE download_item SET
			state = CASE WHEN state IN ('import_pending','import_blocked') THEN 'importing' ELSE state END,
			import_started_at = COALESCE(import_started_at, ?),
			revision = revision + 1, updated_at = ?
		WHERE selected_work_id = ?`, now, now, workID)
	return err
}
