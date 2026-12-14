package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Transfer/cleanup reconciliation over the same durable
// client_recovery_attempt ledger as CorrectEveryday. An uncertain
// transfer or cleanup outcome (removal acknowledgement lost, receipt
// unseen) stays owned by its original attempt: this charge reserves
// one bounded observation-only reconciliation under the exact
// operation/item incarnation and sends nothing new. No charge here
// disposes payload, completes a removal or reopens a completed
// selected work for seeding/cleanup.
//
// Custody fence for client.removal operations (mirrors the queue
// custody reader; library cannot import queue): the exact cleanup
// intent bound to this removal operation must exist and be in
// unknown/reconciling. Pending, kept-by-policy (policy not
// configured) and seeding payloads are held and charge nothing, a
// complete intent is already resolved by its receipt and never
// reopens, and a stale item incarnation refuses. Record absence is
// never labelled payload disposal here.

const everydayTransferBlocker = "incomplete"

func validateEverydayTransferRequest(r EverydayCorrectionRequest) error {
	if !everydayOperationNamespaces[r.OperationNamespace] {
		return fmt.Errorf("%w: operation namespace", ErrInvalidInput)
	}
	if r.OperationID <= 0 {
		return fmt.Errorf("%w: operation id", ErrInvalidInput)
	}
	if r.RemedyID != "reconcile_client" {
		return fmt.Errorf("%w: %s", ErrEverydayUnsupported, r.RemedyID)
	}
	if len(r.RequestID) != 32 {
		return fmt.Errorf("%w: request id", ErrInvalidInput)
	}
	for _, c := range r.RequestID {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return fmt.Errorf("%w: request id", ErrInvalidInput)
		}
	}
	if r.ExpectedEvidenceRevision <= 0 || r.ExpectedEnvironmentRevision <= 0 {
		return fmt.Errorf("%w: revisions must be positive", ErrInvalidInput)
	}
	return nil
}

// everydayTransferCustodyFence refuses to charge a reconciliation for
// a client.removal operation whose exact cleanup intent does not
// currently hold an unknown outcome for this removal operation.
func everydayTransferCustodyFence(ctx context.Context, tx *sql.Tx, r EverydayCorrectionRequest) error {
	if r.OperationNamespace != "client.removal" {
		return nil
	}
	var state, policyState string
	var itemRevision, seedingRevision sql.NullInt64
	var intentItemRevision, itemRecordID int64
	err := tx.QueryRowContext(ctx,
		`SELECT i.state, i.policy_state, i.seeding_revision, i.item_revision, i.item_record_id, d.revision
		 FROM client_cleanup_intent i LEFT JOIN download_item d ON d.id = i.item_record_id
		 WHERE i.removal_operation_id = ? ORDER BY i.id DESC LIMIT 1`, r.OperationID).
		Scan(&state, &policyState, &seedingRevision, &intentItemRevision, &itemRecordID, &itemRevision)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrEverydayCorrectionNotFound
	}
	if err != nil {
		return err
	}
	_ = itemRecordID
	if !itemRevision.Valid || itemRevision.Int64 < intentItemRevision {
		return fmt.Errorf("%w: transfer item incarnation stale", ErrEverydayConflict)
	}
	if seedingRevision.Valid || state == "waiting_seed" {
		return fmt.Errorf("%w: transfer cleanup held: seeding", ErrEverydayConflict)
	}
	if policyState != "configured" {
		return fmt.Errorf("%w: transfer cleanup held: kept_by_policy", ErrEverydayConflict)
	}
	switch state {
	case "unknown", "reconciling":
		return nil
	case "complete":
		return fmt.Errorf("%w: transfer already resolved", ErrEverydayConflict)
	default:
		return fmt.Errorf("%w: transfer cleanup held: %s", ErrEverydayConflict, state)
	}
}

// CorrectEverydayTransfer charges one bounded observation-only
// reconciliation attempt for the exact operation under its current
// evidence revision. The unchanged key dedupes (no new send), three
// failures exhaust the key, an obsolete evidence revision conflicts
// without touching the current row or any sibling, and a protected
// cleanup payload (pending/kept/seeding/complete) charges nothing.
func CorrectEverydayTransfer(ctx context.Context, tx *sql.Tx, r EverydayCorrectionRequest, now int64) (EverydayCorrectionResult, error) {
	if err := validateEverydayTransferRequest(r); err != nil {
		return EverydayCorrectionResult{}, err
	}
	if now < 0 {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: time", ErrInvalidInput)
	}
	if err := everydayTransferCustodyFence(ctx, tx, r); err != nil {
		return EverydayCorrectionResult{}, err
	}
	var newestEvidence sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT MAX(evidence_revision) FROM client_recovery_attempt
		 WHERE operation_namespace = ? AND operation_id = ? AND blocker_kind = ?`,
		r.OperationNamespace, r.OperationID, everydayTransferBlocker).Scan(&newestEvidence); err != nil {
		return EverydayCorrectionResult{}, err
	}
	if newestEvidence.Valid && r.ExpectedEvidenceRevision < newestEvidence.Int64 {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: obsolete evidence", ErrEverydayConflict)
	}
	keyWhere := `operation_namespace = ? AND operation_id = ? AND
		blocker_kind = ? AND evidence_revision = ? AND environment_revision = ?`
	args := []any{r.OperationNamespace, r.OperationID, everydayTransferBlocker, r.ExpectedEvidenceRevision, r.ExpectedEnvironmentRevision}
	for _, states := range []string{"'reserved','running','unknown'", "'succeeded'"} {
		out, err := scanEverydayRecovery(tx.QueryRowContext(ctx,
			`SELECT `+everydayRecoveryColumns+` FROM client_recovery_attempt WHERE `+keyWhere+
				` AND state IN (`+states+`) ORDER BY ordinal DESC LIMIT 1`, args...))
		if err == nil {
			out.Charged = false
			return out, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return EverydayCorrectionResult{}, err
		}
	}
	var spent int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM client_recovery_attempt WHERE `+keyWhere, args...).Scan(&spent); err != nil {
		return EverydayCorrectionResult{}, err
	}
	if spent >= 3 {
		out, err := scanEverydayRecovery(tx.QueryRowContext(ctx,
			`SELECT `+everydayRecoveryColumns+` FROM client_recovery_attempt WHERE `+keyWhere+
				` ORDER BY ordinal DESC LIMIT 1`, args...))
		if err != nil {
			return EverydayCorrectionResult{}, err
		}
		out.Exhausted = true
		return out, nil
	}
	ordinal := spent + 1
	due := now + everydayRecoveryBackoffSeconds[ordinal-1]
	insertArgs := []any{r.OperationNamespace, r.OperationID, everydayTransferBlocker, r.ExpectedEvidenceRevision, r.ExpectedEnvironmentRevision, ordinal, 1, "reserved", due, now}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO client_recovery_attempt (operation_namespace, operation_id, blocker_kind,
			evidence_revision, environment_revision, ordinal, revision, state, due_at, reserved_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, insertArgs...); err != nil {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: reserve: %v", ErrEverydayConflict, err)
	}
	return EverydayCorrectionResult{
		OperationNamespace: r.OperationNamespace, OperationID: r.OperationID,
		CorrectionID: ordinal, BlockerKind: everydayTransferBlocker,
		EvidenceRevision: r.ExpectedEvidenceRevision, EnvironmentRevision: r.ExpectedEnvironmentRevision,
		Revision: 1, State: "reserved", DueAt: due, Charged: true, NextAction: "retry_affected",
	}, nil
}
