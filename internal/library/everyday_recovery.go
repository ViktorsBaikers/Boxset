package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Supported affected path/root recovery over the durable
// client_recovery_attempt ledger (queue.RecoveryKey). Library cannot
// import queue (its tests import library), so the ledger SQL mirrors
// queue.ReserveRecovery semantics here: unchanged key dedupes and
// charges nothing, at most three attempts per key due after 1s, 5s
// and 30s, a repaired environment revision earns a fresh budget, and
// local root blockers never create a blocklist/strike row.

var (
	ErrEverydayUnsupported          = errors.New("library: unsupported everyday remedy")
	ErrEverydayCorrectionNotFound   = errors.New("library: everyday correction not found")
)

// OperationNamespace vocabulary is the original closed owning set;
// unknown or missing namespace never resolves to another owner.
var everydayOperationNamespaces = map[string]bool{
	"library.movie_action": true, "indexer.search_campaign": true,
	"grab.grabbing": true, "fileplace.file_operation": true,
	"client.removal": true, "library.bulk_operation": true,
	"media.artwork_clear": true, "library.series_operation": true,
	"library.anime_generation": true, "library.anime_correction": true,
}

var everydayRecoveryBackoffSeconds = [3]int64{1, 5, 30}

// EverydayCorrectionRequest is one operator-invoked supported remedy.
// Only recheck_root is supported in this slice; every other remedy is
// visible as unsupported, never silently routed to the root ledger.
type EverydayCorrectionRequest struct {
	RequestID                   string `json:"requestId"`
	RemedyID                    string `json:"remedyId"`
	OperationNamespace          string `json:"operationNamespace"`
	OperationID                 int64  `json:"operationId"`
	ExpectedEvidenceRevision    int64  `json:"expectedEvidenceRevision"`
	ExpectedEnvironmentRevision int64  `json:"expectedEnvironmentRevision"`
}

// EverydayCorrectionResult is one charged (or deduped) ledger attempt.
// CorrectionID is the attempt ordinal under its exact key.
type EverydayCorrectionResult struct {
	OperationNamespace  string `json:"operationNamespace"`
	OperationID         int64  `json:"operationId"`
	CorrectionID        int64  `json:"correctionId"`
	BlockerKind         string `json:"blockerKind"`
	EvidenceRevision    int64  `json:"evidenceRevision"`
	EnvironmentRevision int64  `json:"environmentRevision"`
	Revision            int64  `json:"revision"`
	State               string `json:"state"`
	DueAt               int64  `json:"dueAt"`
	Charged             bool   `json:"charged"`
	Exhausted           bool   `json:"exhausted"`
	NextAction          string `json:"nextAction"`
}

// EverydayCorrectionInspection precedes any supported command: the
// last committed attempt(s) for the exact operation, or none.
type EverydayCorrectionInspection struct {
	OperationNamespace       string                     `json:"operationNamespace"`
	OperationID              int64                      `json:"operationId"`
	LatestAcceptedCorrection *EverydayCorrectionResult  `json:"latestAcceptedCorrection"`
	Attempts                 []EverydayCorrectionResult `json:"attempts"`
}

func everydayRecoveryNextAction(state string) string {
	switch state {
	case "reserved", "failed":
		return "retry_affected"
	case "running", "unknown":
		return "reconciling"
	case "review":
		return "review"
	default:
		return "none"
	}
}

func validateEverydayCorrectionRequest(r EverydayCorrectionRequest) error {
	if !everydayOperationNamespaces[r.OperationNamespace] {
		return fmt.Errorf("%w: operation namespace", ErrInvalidInput)
	}
	if r.OperationID <= 0 {
		return fmt.Errorf("%w: operation id", ErrInvalidInput)
	}
	if r.RemedyID != "recheck_root" {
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

const everydayRecoveryColumns = `operation_namespace, operation_id, blocker_kind,
	evidence_revision, environment_revision, ordinal, revision, state, due_at`

func scanEverydayRecovery(row interface{ Scan(...any) error }) (EverydayCorrectionResult, error) {
	var out EverydayCorrectionResult
	err := row.Scan(&out.OperationNamespace, &out.OperationID, &out.BlockerKind,
		&out.EvidenceRevision, &out.EnvironmentRevision, &out.CorrectionID,
		&out.Revision, &out.State, &out.DueAt)
	if err != nil {
		return out, err
	}
	out.NextAction = everydayRecoveryNextAction(out.State)
	return out, nil
}

const everydayRecoveryKeyWhere = `operation_namespace = ? AND operation_id = ? AND
	blocker_kind = 'root' AND evidence_revision = ? AND environment_revision = ?`

// CorrectEveryday charges one bounded recheck_root attempt for the
// exact operation under its observed evidence/environment revisions.
// An unchanged key returns the row already charged and repeats no
// effect; an exhausted key returns its latest row marked exhausted.
func CorrectEveryday(ctx context.Context, tx *sql.Tx, r EverydayCorrectionRequest, now int64) (EverydayCorrectionResult, error) {
	if err := validateEverydayCorrectionRequest(r); err != nil {
		return EverydayCorrectionResult{}, err
	}
	if now < 0 {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: time", ErrInvalidInput)
	}
	args := []any{r.OperationNamespace, r.OperationID, r.ExpectedEvidenceRevision, r.ExpectedEnvironmentRevision}
	for _, states := range []string{"'reserved','running','unknown'", "'succeeded'"} {
		out, err := scanEverydayRecovery(tx.QueryRowContext(ctx,
			`SELECT `+everydayRecoveryColumns+` FROM client_recovery_attempt WHERE `+everydayRecoveryKeyWhere+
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
		`SELECT COUNT(*) FROM client_recovery_attempt WHERE `+everydayRecoveryKeyWhere, args...).Scan(&spent); err != nil {
		return EverydayCorrectionResult{}, err
	}
	if spent >= 3 {
		out, err := scanEverydayRecovery(tx.QueryRowContext(ctx,
			`SELECT `+everydayRecoveryColumns+` FROM client_recovery_attempt WHERE `+everydayRecoveryKeyWhere+
				` ORDER BY ordinal DESC LIMIT 1`, args...))
		if err != nil {
			return EverydayCorrectionResult{}, err
		}
		out.Exhausted = true
		return out, nil
	}
	ordinal := spent + 1
	due := now + everydayRecoveryBackoffSeconds[ordinal-1]
	insertArgs := []any{r.OperationNamespace, r.OperationID, "root", r.ExpectedEvidenceRevision, r.ExpectedEnvironmentRevision, ordinal, 1, "reserved", due, now}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO client_recovery_attempt (operation_namespace, operation_id, blocker_kind,
			evidence_revision, environment_revision, ordinal, revision, state, due_at, reserved_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, insertArgs...); err != nil {
		return EverydayCorrectionResult{}, fmt.Errorf("%w: reserve: %v", ErrEverydayConflict, err)
	}
	out := EverydayCorrectionResult{
		OperationNamespace: r.OperationNamespace, OperationID: r.OperationID,
		CorrectionID: ordinal, BlockerKind: "root",
		EvidenceRevision: r.ExpectedEvidenceRevision, EnvironmentRevision: r.ExpectedEnvironmentRevision,
		Revision: 1, State: "reserved", DueAt: due, Charged: true, NextAction: "retry_affected",
	}
	return out, nil
}

// ReadEverydayCorrection inspects one exact operation's committed
// recovery attempts (newest first, bounded). correctionID 0 returns
// the latest; a positive ID selects that ordinal or refuses not found.
func ReadEverydayCorrection(ctx context.Context, tx *sql.Tx, namespace string, operationID, correctionID int64) (EverydayCorrectionInspection, error) {
	if !everydayOperationNamespaces[namespace] {
		return EverydayCorrectionInspection{}, fmt.Errorf("%w: operation namespace", ErrInvalidInput)
	}
	if operationID <= 0 || correctionID < 0 {
		return EverydayCorrectionInspection{}, fmt.Errorf("%w: operation id", ErrInvalidInput)
	}
	out := EverydayCorrectionInspection{
		OperationNamespace: namespace, OperationID: operationID,
		Attempts: []EverydayCorrectionResult{},
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT `+everydayRecoveryColumns+` FROM client_recovery_attempt
		 WHERE operation_namespace = ? AND operation_id = ?
		 ORDER BY reserved_at DESC, ordinal DESC LIMIT 50`, namespace, operationID)
	if err != nil {
		return EverydayCorrectionInspection{}, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		attempt, err := scanEverydayRecovery(rows)
		if err != nil {
			return EverydayCorrectionInspection{}, err
		}
		out.Attempts = append(out.Attempts, attempt)
	}
	if err := rows.Err(); err != nil {
		return EverydayCorrectionInspection{}, err
	}
	if len(out.Attempts) == 0 {
		if correctionID > 0 {
			return EverydayCorrectionInspection{}, ErrEverydayCorrectionNotFound
		}
		return out, nil
	}
	latest := out.Attempts[0]
	if correctionID > 0 {
		found := false
		for i := range out.Attempts {
			if out.Attempts[i].CorrectionID == correctionID {
				latest = out.Attempts[i]
				found = true
				break
			}
		}
		if !found {
			return EverydayCorrectionInspection{}, ErrEverydayCorrectionNotFound
		}
	}
	out.LatestAcceptedCorrection = &latest
	return out, nil
}
