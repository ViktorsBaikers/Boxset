package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Evidence-corrected matching/probe retry over the same durable
// client_recovery_attempt ledger as CorrectEveryday. A corrected
// alias/mapping (newer evidence revision) or a fresh probe admission
// (probe blocker) earns a fresh bounded budget under its exact key;
// an obsolete evidence revision refuses as a conflict and can never
// clear the current cause charged under newer evidence. Charging a
// row reserves the affected wait only: no probe is run here and no
// matching work resumes until the original owner consumes the due
// attempt, so this file fabricates no probe result.

var everydayMatchingBlockers = map[string]string{
	"retry_matching": "identity",
	"reprobe":        "probe",
}

func validateEverydayMatchingRequest(r EverydayCorrectionRequest) (string, error) {
	if !everydayOperationNamespaces[r.OperationNamespace] {
		return "", fmt.Errorf("%w: operation namespace", ErrInvalidInput)
	}
	if r.OperationID <= 0 {
		return "", fmt.Errorf("%w: operation id", ErrInvalidInput)
	}
	blocker, ok := everydayMatchingBlockers[r.RemedyID]
	if !ok {
		return "", fmt.Errorf("%w: %s", ErrEverydayUnsupported, r.RemedyID)
	}
	if len(r.RequestID) != 32 {
		return "", fmt.Errorf("%w: request id", ErrInvalidInput)
	}
	for _, c := range r.RequestID {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", fmt.Errorf("%w: request id", ErrInvalidInput)
		}
	}
	if r.ExpectedEvidenceRevision <= 0 || r.ExpectedEnvironmentRevision <= 0 {
		return "", fmt.Errorf("%w: revisions must be positive", ErrInvalidInput)
	}
	return blocker, nil
}

// CorrectEverydayMatching charges one bounded matching/probe attempt
// for the exact operation under its current evidence revision. The
// unchanged key dedupes, three failures exhaust the key, and an
// evidence revision older than the newest charged for this blocker
// conflicts without touching the current row or any sibling.
func CorrectEverydayMatching(ctx context.Context, tx *sql.Tx, r EverydayCorrectionRequest, now int64) (EverydayCorrectionResult, error) {
	blocker, err := validateEverydayMatchingRequest(r)
	if err != nil {
		return EverydayCorrectionResult{}, err
	}
	if now < 0 {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: time", ErrInvalidInput)
	}
	var newestEvidence sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT MAX(evidence_revision) FROM client_recovery_attempt
		 WHERE operation_namespace = ? AND operation_id = ? AND blocker_kind = ?`,
		r.OperationNamespace, r.OperationID, blocker).Scan(&newestEvidence); err != nil {
		return EverydayCorrectionResult{}, err
	}
	if newestEvidence.Valid && r.ExpectedEvidenceRevision < newestEvidence.Int64 {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: obsolete evidence", ErrEverydayConflict)
	}
	keyWhere := `operation_namespace = ? AND operation_id = ? AND
		blocker_kind = ? AND evidence_revision = ? AND environment_revision = ?`
	args := []any{r.OperationNamespace, r.OperationID, blocker, r.ExpectedEvidenceRevision, r.ExpectedEnvironmentRevision}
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
	insertArgs := []any{r.OperationNamespace, r.OperationID, blocker, r.ExpectedEvidenceRevision, r.ExpectedEnvironmentRevision, ordinal, 1, "reserved", due, now}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO client_recovery_attempt (operation_namespace, operation_id, blocker_kind,
			evidence_revision, environment_revision, ordinal, revision, state, due_at, reserved_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, insertArgs...); err != nil {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: reserve: %v", ErrEverydayConflict, err)
	}
	return EverydayCorrectionResult{
		OperationNamespace: r.OperationNamespace, OperationID: r.OperationID,
		CorrectionID: ordinal, BlockerKind: blocker,
		EvidenceRevision: r.ExpectedEvidenceRevision, EnvironmentRevision: r.ExpectedEnvironmentRevision,
		Revision: 1, State: "reserved", DueAt: due, Charged: true, NextAction: "retry_affected",
	}, nil
}
