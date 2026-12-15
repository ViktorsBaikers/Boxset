package queue

// Affected-wait recovery: one durable, restart-safe ledger over the existing
// client_recovery_attempt rows. A RecoveryKey names one operation, one
// blocker kind and the evidence/environment revisions that corroborated it.
// The unchanged key is the unchanged ambiguity: reserving it again returns
// the row already spent on it and charges nothing. A relevant repair is a
// changed evidence or environment revision, hence a changed key, hence a
// fresh ordinal-1 budget. At most three attempts per key, due after 1s, 5s
// and 30s respectively. One unresolved row per key latches the rest: an
// unknown (possibly dispatched) attempt blocks every successor until it is
// reconciled. Local environment blockers (root, permission, space) are the
// installation's problem, never the release's: this file writes no blocklist
// row and no strike, whatever the blocker class. The raw transaction SQL is
// the interim idiom while the sqlc output for this table lags; the matching
// queries live in downloads.sql for the next generation.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

const (
	RecoveryIdentity    = "identity"
	RecoverySelection   = "selection"
	RecoveryProbe       = "probe"
	RecoveryRoot        = "root"
	RecoveryPermission  = "permission"
	RecoverySpace       = "space"
	RecoveryCorrupt     = "corrupt"
	RecoveryIncomplete  = "incomplete"
	RecoveryEncrypted   = "encrypted"
	RecoveryUnsupported = "unsupported"
	RecoveryNonMedia    = "non_media"
)

const (
	RecoveryReserved   = "reserved"
	RecoveryRunning    = "running"
	RecoveryUnknown    = "unknown"
	RecoveryReconciled = "reconciled"
	RecoverySucceeded  = "succeeded"
	RecoveryFailed     = "failed"
	RecoveryReview     = "review"
)

// RecoveryMaxAttempts bounds one key at three charged attempts.
const RecoveryMaxAttempts = 3

var recoveryBackoffSeconds = [RecoveryMaxAttempts]int64{1, 5, 30}

var (
	ErrRecoveryInvalid   = errors.New("queue: invalid recovery key")
	ErrRecoveryConflict  = errors.New("queue: recovery conflict")
	ErrRecoveryExhausted = errors.New("queue: recovery attempts exhausted")
	ErrRecoveryNotDue    = errors.New("queue: recovery attempt not due")
)

// RecoveryBackoffSeconds is the wait before the ordinal-th attempt is due:
// 1s, 5s, then 30s. An out-of-range ordinal has no backoff and reports 0.
func RecoveryBackoffSeconds(ordinal int64) int64 {
	if ordinal < 1 || ordinal > RecoveryMaxAttempts {
		return 0
	}
	return recoveryBackoffSeconds[ordinal-1]
}

// RecoveryKey is the exact dedupe identity of one affected wait: operation
// namespace/ID, blocker kind, evidence revision and environment revision.
// Ordinal is the attempt number under the key, never part of it.
type RecoveryKey struct {
	OperationNamespace  string `json:"operationNamespace"`
	OperationID         int64  `json:"operationId"`
	BlockerKind         string `json:"blockerKind"`
	EvidenceRevision    int64  `json:"evidenceRevision"`
	EnvironmentRevision int64  `json:"environmentRevision"`
}

func (k RecoveryKey) Validate() error {
	if len(k.OperationNamespace) < 1 || len(k.OperationNamespace) > 128 {
		return fmt.Errorf("%w: operation namespace bound", ErrRecoveryInvalid)
	}
	if k.OperationID <= 0 {
		return fmt.Errorf("%w: operation id", ErrRecoveryInvalid)
	}
	switch k.BlockerKind {
	case RecoveryIdentity, RecoverySelection, RecoveryProbe, RecoveryRoot,
		RecoveryPermission, RecoverySpace, RecoveryCorrupt, RecoveryIncomplete,
		RecoveryEncrypted, RecoveryUnsupported, RecoveryNonMedia:
	default:
		return fmt.Errorf("%w: blocker kind %q", ErrRecoveryInvalid, k.BlockerKind)
	}
	if k.EvidenceRevision <= 0 || k.EnvironmentRevision <= 0 {
		return fmt.Errorf("%w: revisions must be positive", ErrRecoveryInvalid)
	}
	return nil
}

// RecoveryBlockerClass keeps local environment failures distinct from
// content outcomes: "local" for root/permission/space and the evidence
// blockers a repair or re-probe can clear, "content" for the media itself.
func RecoveryBlockerClass(blockerKind string) string {
	switch blockerKind {
	case RecoveryCorrupt, RecoveryIncomplete, RecoveryEncrypted, RecoveryUnsupported, RecoveryNonMedia:
		return "content"
	default:
		return "local"
	}
}

// RecoveryAttempt is one charged row of the ledger plus its visible next
// action. NextAction is derived from state, never stored.
type RecoveryAttempt struct {
	RecoveryKey
	Ordinal      int64  `json:"ordinal"`
	Revision     int64  `json:"revision"`
	State        string `json:"state"`
	DueAt        int64  `json:"dueAt"`
	ReservedAt   int64  `json:"reservedAt"`
	FinishedAt   *int64 `json:"finishedAt,omitempty"`
	Reason       string `json:"reason,omitempty"`
	BlockerClass string `json:"blockerClass"`
	NextAction   string `json:"nextAction"`
}

func (a RecoveryAttempt) nextAction() string {
	switch a.State {
	case RecoveryReserved, RecoveryFailed:
		return "retry_affected"
	case RecoveryRunning, RecoveryUnknown:
		return "reconciling"
	case RecoveryReview:
		return "review"
	default:
		return "none"
	}
}

const recoveryColumns = `operation_namespace, operation_id, blocker_kind,
	evidence_revision, environment_revision, ordinal, revision, state,
	due_at, reserved_at, finished_at, reason`

func scanRecovery(row interface{ Scan(...any) error }) (RecoveryAttempt, error) {
	var a RecoveryAttempt
	var finished sql.NullInt64
	err := row.Scan(&a.OperationNamespace, &a.OperationID, &a.BlockerKind,
		&a.EvidenceRevision, &a.EnvironmentRevision, &a.Ordinal, &a.Revision,
		&a.State, &a.DueAt, &a.ReservedAt, &finished, &a.Reason)
	if err != nil {
		return RecoveryAttempt{}, err
	}
	if finished.Valid {
		a.FinishedAt = &finished.Int64
	}
	a.BlockerClass = RecoveryBlockerClass(a.BlockerKind)
	a.NextAction = a.nextAction()
	return a, nil
}

const recoveryKeyWhere = `operation_namespace = ? AND operation_id = ? AND
	blocker_kind = ? AND evidence_revision = ? AND environment_revision = ?`

func recoveryKeyArgs(k RecoveryKey) []any {
	return []any{k.OperationNamespace, k.OperationID, k.BlockerKind, k.EvidenceRevision, k.EnvironmentRevision}
}

func readRecovery(tx *sql.Tx, ctx context.Context, k RecoveryKey, ordinal int64) (RecoveryAttempt, error) {
	args := append(recoveryKeyArgs(k), ordinal)
	return scanRecovery(tx.QueryRowContext(ctx,
		`SELECT `+recoveryColumns+` FROM client_recovery_attempt WHERE `+recoveryKeyWhere+` AND ordinal = ?`,
		args...))
}

// ReserveRecovery charges the next attempt under k, or returns the row
// already charged on it. An unresolved row (the one-at-a-time latch) and a
// succeeded row both dedupe: the caller charges nothing and repeats no
// effect for the unchanged key. now is the machine clock in Unix seconds.
func ReserveRecovery(ctx context.Context, tx *sql.Tx, k RecoveryKey, now int64) (RecoveryAttempt, bool, error) {
	if err := k.Validate(); err != nil {
		return RecoveryAttempt{}, false, err
	}
	if now < 0 {
		return RecoveryAttempt{}, false, fmt.Errorf("%w: time", ErrRecoveryInvalid)
	}
	args := recoveryKeyArgs(k)
	attempt, err := scanRecovery(tx.QueryRowContext(ctx,
		`SELECT `+recoveryColumns+` FROM client_recovery_attempt WHERE `+recoveryKeyWhere+
			` AND state IN ('reserved', 'running', 'unknown', 'review') ORDER BY ordinal DESC LIMIT 1`, args...))
	if err == nil {
		if attempt.State == RecoveryReview && attempt.Ordinal >= RecoveryMaxAttempts {
			return attempt, false, fmt.Errorf("%w: key spent %d attempts", ErrRecoveryExhausted, attempt.Ordinal)
		}
		return attempt, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RecoveryAttempt{}, false, err
	}
	attempt, err = scanRecovery(tx.QueryRowContext(ctx,
		`SELECT `+recoveryColumns+` FROM client_recovery_attempt WHERE `+recoveryKeyWhere+
			` AND state = 'succeeded' ORDER BY ordinal DESC LIMIT 1`, args...))
	if err == nil {
		return attempt, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return RecoveryAttempt{}, false, err
	}
	var spent int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(ordinal), 0) FROM client_recovery_attempt WHERE `+recoveryKeyWhere, args...).Scan(&spent); err != nil {
		return RecoveryAttempt{}, false, err
	}
	if spent >= RecoveryMaxAttempts {
		latest, rerr := scanRecovery(tx.QueryRowContext(ctx,
			`SELECT `+recoveryColumns+` FROM client_recovery_attempt WHERE `+recoveryKeyWhere+
				` ORDER BY ordinal DESC LIMIT 1`, args...))
		if rerr != nil {
			return RecoveryAttempt{}, false, rerr
		}
		return latest, false, fmt.Errorf("%w: key spent %d attempts", ErrRecoveryExhausted, spent)
	}
	ordinal := spent + 1
	due := now + RecoveryBackoffSeconds(ordinal)
	insertArgs := append(recoveryKeyArgs(k), ordinal, 1, RecoveryReserved, due, now)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO client_recovery_attempt (operation_namespace, operation_id, blocker_kind,
			evidence_revision, environment_revision, ordinal, revision, state, due_at, reserved_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, insertArgs...); err != nil {
		return RecoveryAttempt{}, false, fmt.Errorf("%w: reserve: %v", ErrRecoveryConflict, err)
	}
	attempt, err = readRecovery(tx, ctx, k, ordinal)
	return attempt, err == nil, err
}

func transitionRecovery(ctx context.Context, tx *sql.Tx, k RecoveryKey, ordinal int64,
	from, to string, now int64, reason string, requireDue bool) (RecoveryAttempt, error) {
	if err := k.Validate(); err != nil {
		return RecoveryAttempt{}, err
	}
	if ordinal < 1 || ordinal > RecoveryMaxAttempts {
		return RecoveryAttempt{}, fmt.Errorf("%w: ordinal %d", ErrRecoveryInvalid, ordinal)
	}
	current, err := readRecovery(tx, ctx, k, ordinal)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return RecoveryAttempt{}, fmt.Errorf("%w: no such attempt", ErrRecoveryConflict)
		}
		return RecoveryAttempt{}, err
	}
	if current.State != from {
		return RecoveryAttempt{}, fmt.Errorf("%w: attempt is %s, want %s", ErrRecoveryConflict, current.State, from)
	}
	if requireDue && now < current.DueAt {
		return RecoveryAttempt{}, fmt.Errorf("%w: due at %d", ErrRecoveryNotDue, current.DueAt)
	}
	finished := any(nil)
	if to == RecoverySucceeded || to == RecoveryFailed || to == RecoveryReview ||
		to == RecoveryReconciled || to == RecoveryUnknown {
		finished = now
	}
	res, err := tx.ExecContext(ctx, `UPDATE client_recovery_attempt
		SET state = ?, finished_at = ?, reason = ?, revision = revision + 1
		WHERE `+recoveryKeyWhere+` AND ordinal = ? AND revision = ? AND state = ?`,
		to, finished, boundedReason(reason, ""), k.OperationNamespace, k.OperationID,
		k.BlockerKind, k.EvidenceRevision, k.EnvironmentRevision, ordinal, current.Revision, from)
	if err != nil {
		return RecoveryAttempt{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return RecoveryAttempt{}, fmt.Errorf("%w: stale revision", ErrRecoveryConflict)
	}
	return readRecovery(tx, ctx, k, ordinal)
}

// BeginRecovery moves a due reserved attempt to running. Beginning before
// due_at refuses, so the 1/5/30s backoff cannot be skipped by redelivery.
func BeginRecovery(ctx context.Context, tx *sql.Tx, k RecoveryKey, ordinal, now int64) (RecoveryAttempt, error) {
	return transitionRecovery(ctx, tx, k, ordinal, RecoveryReserved, RecoveryRunning, now, "", true)
}

// FinishRecovery closes a running attempt. A failed third attempt parks in
// review: exhausted, actionable, never silently retryable again.
func FinishRecovery(ctx context.Context, tx *sql.Tx, k RecoveryKey, ordinal, now int64, succeeded bool) (RecoveryAttempt, error) {
	to := RecoveryFailed
	if succeeded {
		to = RecoverySucceeded
	} else if ordinal >= RecoveryMaxAttempts {
		to = RecoveryReview
	}
	return transitionRecovery(ctx, tx, k, ordinal, RecoveryRunning, to, now, "", false)
}

// MarkRecoveryUnknown records a dispatch whose outcome is unknown. The
// unresolved latch keeps holding: no successor is reserved until the
// original attempt is reconciled via ReconcileRecovery.
func MarkRecoveryUnknown(ctx context.Context, tx *sql.Tx, k RecoveryKey, ordinal, now int64, reason string) (RecoveryAttempt, error) {
	return transitionRecovery(ctx, tx, k, ordinal, RecoveryRunning, RecoveryUnknown, now, reason, false)
}

// ReconcileRecovery closes an unknown attempt with the reconciled truth.
// Only then may the next ordinal be charged under the same key.
func ReconcileRecovery(ctx context.Context, tx *sql.Tx, k RecoveryKey, ordinal, now int64, reason string) (RecoveryAttempt, error) {
	return transitionRecovery(ctx, tx, k, ordinal, RecoveryUnknown, RecoveryReconciled, now, reason, false)
}

// RecoveryPage is one bounded ledger page for the activity surface.
type RecoveryPage struct {
	Items []RecoveryAttempt `json:"items"`
	More  bool              `json:"more"`
}

// Recoveries reads the ledger in fixed key order, bounded by limit. There
// is no cursor: the ledger is a small durable budget, and the page cap is
// the bound. Ages and next actions ride on each row.
func (m *Machine) Recoveries(ctx context.Context, limit int) (RecoveryPage, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		return RecoveryPage{}, fmt.Errorf("%w: page limit", ErrObservationInvalid)
	}
	var page RecoveryPage
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+recoveryColumns+` FROM client_recovery_attempt
			ORDER BY operation_namespace, operation_id, blocker_kind, evidence_revision,
				environment_revision, ordinal LIMIT ?`, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			attempt, err := scanRecovery(rows)
			if err != nil {
				return err
			}
			page.Items = append(page.Items, attempt)
		}
		return rows.Err()
	})
	if err != nil {
		return RecoveryPage{}, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.More = true
	}
	if page.Items == nil {
		page.Items = []RecoveryAttempt{}
	}
	return page, nil
}
