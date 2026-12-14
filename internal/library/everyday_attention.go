package library

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

// Verified attention and attributable Health over the original
// client_recovery_attempt ledger the A001–A003 corrections charge.
// Grouping is by exact producer/resource/condition/evidence
// revision, never by translated text: the latest attempt for one
// exact key is the current observation, older attempts for its key
// only count toward its attempt total, and a newer evidence
// revision is a different observation that no late or partial read
// can clear. Reads run no provider call, filesystem probe or
// correction; a supported remedy here only re-invokes the original
// A001–A003 correction for that exact operation and revisions, so
// unresolved siblings stay visible and untouched. Configuration-only
// checks have no producer in this ledger and are never invented:
// their fields stay null (operation, cause, observedAt,
// settingsTarget) rather than a fabricated work row.

const everydayAttentionSeparator = "|"

// EverydayAttentionWorkRef names the one original operation an
// observation is attributable to.
type EverydayAttentionWorkRef struct {
	OperationNamespace string `json:"operationNamespace"`
	OperationID        int64  `json:"operationId"`
	OperationRevision  int64  `json:"operationRevision"`
}

// EverydayCause is one verified group: exact blocker condition,
// owning namespace and evidence revision across affected work.
type EverydayCause struct {
	ID               string `json:"id"`
	Revision         int64  `json:"revision"`
	Verification     string `json:"verification"`
	Producer         string `json:"producer"`
	ResourceID       string `json:"resourceId"`
	EvidenceRevision int64  `json:"evidenceRevision"`
	ConditionCode    string `json:"conditionCode"`
	ObservedAt       int64  `json:"observedAt"`
	AffectedCount    int64  `json:"affectedCount"`
}

// EverydayAttentionRemedy is the distinct remedy one observation
// offers. Supported remedies map to an original A001–A003 charge;
// every other blocker stays visible as unsupported.
type EverydayAttentionRemedy struct {
	ID               string  `json:"id"`
	Kind             string  `json:"kind"`
	State            string  `json:"state"`
	CauseID          string  `json:"causeId"`
	CauseRevision    int64   `json:"causeRevision"`
	EvidenceRevision int64   `json:"evidenceRevision"`
	SettingsTarget   *string `json:"settingsTarget,omitempty"`
}

// EverydayHealthObservation is one latest-per-key check result.
// Operation and cause are null only for a configuration-only check;
// this ledger always names its operation and its verified cause.
type EverydayHealthObservation struct {
	CheckID          string                    `json:"checkId"`
	Producer         string                    `json:"producer"`
	ResourceID       string                    `json:"resourceId"`
	ResourceRevision int64                     `json:"resourceRevision"`
	EvidenceRevision int64                     `json:"evidenceRevision"`
	SettingsRevision *int64                    `json:"settingsRevision,omitempty"`
	State            string                    `json:"state"`
	Severity         *string                   `json:"severity,omitempty"`
	ReasonCode       string                    `json:"reasonCode"`
	ObservedAt       *int64                    `json:"observedAt,omitempty"`
	ValidUntil       *int64                    `json:"validUntil,omitempty"`
	Attempts         int64                     `json:"attempts"`
	Cause            *EverydayCause            `json:"cause"`
	Remedies         []EverydayAttentionRemedy `json:"remedies"`
	Operation        *EverydayAttentionWorkRef `json:"operation"`
	SettingsTarget   *string                   `json:"settingsTarget,omitempty"`
}

// EverydayHealthObservationQuery is one bounded health read.
type EverydayHealthObservationQuery struct {
	Limit      int
	Cursor     string
	Producer   string
	ResourceID string
	CheckID    string
}

// EverydayHealthObservationPage is one bounded observation page.
type EverydayHealthObservationPage struct {
	Items      []EverydayHealthObservation `json:"items"`
	NextCursor string                      `json:"nextCursor,omitempty"`
}

// EverydayCauseQuery is one bounded cause read.
type EverydayCauseQuery struct {
	Limit  int
	Cursor string
}

// EverydayCausePage is one bounded cause page.
type EverydayCausePage struct {
	Items      []EverydayCause `json:"items"`
	NextCursor string          `json:"nextCursor,omitempty"`
}

// EverydayCauseWorkQuery reads the affected work of one exact cause.
type EverydayCauseWorkQuery struct {
	CauseID string
	Limit   int
	Cursor  string
}

// EverydayCauseWorkRow is one affected operation of a cause.
type EverydayCauseWorkRow struct {
	Operation           EverydayAttentionWorkRef `json:"operation"`
	EvidenceRevision    int64                    `json:"evidenceRevision"`
	EnvironmentRevision int64                    `json:"environmentRevision"`
	State               string                   `json:"state"`
	Attempts            int64                    `json:"attempts"`
	Remedy              EverydayAttentionRemedy  `json:"remedy"`
}

// EverydayCauseWorkPage is one cause's bounded affected-work page.
type EverydayCauseWorkPage struct {
	Cause      EverydayCause          `json:"cause"`
	Items      []EverydayCauseWorkRow `json:"items"`
	NextCursor string                 `json:"nextCursor,omitempty"`
}

// EverydayAttentionState maps one ledger attempt state onto the
// closed health states. A succeeded or reconciled attempt is
// current; reserved and running work is pending exactly as charged.
func EverydayAttentionState(attemptState string) string {
	switch attemptState {
	case "succeeded", "reconciled":
		return "current"
	case "reserved", "running":
		return "pending"
	case "unknown":
		return "unknown"
	default:
		return "failed"
	}
}

// EverydayAttentionRemedyKind names the supported original remedy
// for a blocker, or an unsupported review remedy when none exists.
func EverydayAttentionRemedyKind(blocker string) (string, string) {
	switch blocker {
	case "root":
		return "recheck_root", "supported"
	case "identity":
		return "retry_matching", "supported"
	case "probe":
		return "reprobe", "supported"
	case "incomplete":
		return "reconcile_client", "supported"
	default:
		return "review_identity", "unsupported"
	}
}

func everydayCauseID(blocker, namespace string, evidence int64) string {
	return blocker + ":" + namespace + ":" + strconv.FormatInt(evidence, 10)
}

func parseEverydayCauseID(id string) (string, string, int64, error) {
	parts := strings.Split(id, ":")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || len(id) > 256 {
		return "", "", 0, fmt.Errorf("%w: cause id", ErrInvalidInput)
	}
	evidence, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || evidence <= 0 || strconv.FormatInt(evidence, 10) != parts[2] {
		return "", "", 0, fmt.Errorf("%w: cause id", ErrInvalidInput)
	}
	return parts[0], parts[1], evidence, nil
}

func everydaySeverityFor(state string) *string {
	if state == "current" {
		return nil
	}
	s := "warning"
	if state == "failed" || state == "unknown" {
		s = "error"
	}
	return &s
}

func everydayRemedy(blocker string, cause EverydayCause) EverydayAttentionRemedy {
	kind, remedyState := EverydayAttentionRemedyKind(blocker)
	return EverydayAttentionRemedy{
		ID: kind, Kind: kind, State: remedyState,
		CauseID: cause.ID, CauseRevision: cause.Revision,
		EvidenceRevision: cause.EvidenceRevision,
	}
}

// latestEverydayAttentionRows is the latest attempt for each exact
// ledger key, with per-key attempt totals.
const latestEverydayAttentionRows = `
SELECT operation_namespace, operation_id, blocker_kind, evidence_revision,
	environment_revision, ordinal, revision, state, due_at, reserved_at, attempts
FROM (
	SELECT *, COUNT(*) OVER (PARTITION BY operation_namespace, operation_id,
		blocker_kind, evidence_revision, environment_revision) AS attempts,
		ROW_NUMBER() OVER (PARTITION BY operation_namespace, operation_id,
		blocker_kind, evidence_revision, environment_revision
		ORDER BY ordinal DESC, reserved_at DESC) AS rn
	FROM client_recovery_attempt)
WHERE rn = 1`

// groupedEverydayAttentionRows adds verified-cause aggregates over
// the latest rows only, before any page filter or limit applies.
const groupedEverydayAttentionRows = `
SELECT *, COUNT(*) OVER (PARTITION BY blocker_kind, operation_namespace,
	evidence_revision) AS affected,
	MAX(revision) OVER (PARTITION BY blocker_kind, operation_namespace,
	evidence_revision) AS cause_revision,
	MAX(reserved_at) OVER (PARTITION BY blocker_kind, operation_namespace,
	evidence_revision) AS cause_observed
FROM (` + latestEverydayAttentionRows + `)`

const everydayAttentionOrder = `operation_namespace, operation_id, blocker_kind,
	evidence_revision, environment_revision`

type everydayAttentionRow struct {
	namespace     string
	operation     int64
	blocker       string
	evidence      int64
	environment   int64
	ordinal       int64
	revision      int64
	state         string
	dueAt         int64
	reserved      int64
	attempts      int64
	affected      int64
	causeRevision int64
	causeObserved int64
}

func scanEverydayAttentionRow(rows *sql.Rows) (everydayAttentionRow, error) {
	var out everydayAttentionRow
	err := rows.Scan(&out.namespace, &out.operation, &out.blocker, &out.evidence,
		&out.environment, &out.ordinal, &out.revision, &out.state, &out.dueAt,
		&out.reserved, &out.attempts, &out.affected, &out.causeRevision, &out.causeObserved)
	return out, err
}

func (r everydayAttentionRow) cause() EverydayCause {
	return EverydayCause{
		ID:       everydayCauseID(r.blocker, r.namespace, r.evidence),
		Revision: r.causeRevision, Verification: "verified",
		Producer: r.blocker, ResourceID: r.namespace,
		EvidenceRevision: r.evidence, ConditionCode: r.blocker,
		ObservedAt: r.causeObserved, AffectedCount: r.affected,
	}
}

func (r everydayAttentionRow) observation() EverydayHealthObservation {
	cause := r.cause()
	state := EverydayAttentionState(r.state)
	observed := r.reserved
	return EverydayHealthObservation{
		CheckID: r.blocker, Producer: r.namespace,
		ResourceID:       r.namespace + ":" + strconv.FormatInt(r.operation, 10),
		ResourceRevision: r.environment, EvidenceRevision: r.evidence,
		State: state, Severity: everydaySeverityFor(state), ReasonCode: r.blocker,
		ObservedAt: &observed, Attempts: r.attempts, Cause: &cause,
		Remedies: []EverydayAttentionRemedy{everydayRemedy(r.blocker, cause)},
		Operation: &EverydayAttentionWorkRef{
			OperationNamespace: r.namespace, OperationID: r.operation,
			OperationRevision: r.revision,
		},
	}
}

func (r everydayAttentionRow) cursor() string {
	return strings.Join([]string{
		r.namespace, strconv.FormatInt(r.operation, 10), r.blocker,
		strconv.FormatInt(r.evidence, 10), strconv.FormatInt(r.environment, 10),
	}, everydayAttentionSeparator)
}

type everydayAttentionCursorKey struct {
	namespace   string
	operation   int64
	blocker     string
	evidence    int64
	environment int64
}

func parseEverydayAttentionCursor(cursor string) (everydayAttentionCursorKey, error) {
	var out everydayAttentionCursorKey
	if cursor == "" {
		return out, nil
	}
	parts := strings.Split(cursor, everydayAttentionSeparator)
	if len(parts) != 5 || parts[0] == "" || parts[2] == "" || len(cursor) > 8192 {
		return out, fmt.Errorf("%w: attention cursor", ErrInvalidInput)
	}
	var err error
	if out.operation, err = strconv.ParseInt(parts[1], 10, 64); err != nil || out.operation <= 0 {
		return out, fmt.Errorf("%w: attention cursor", ErrInvalidInput)
	}
	if out.evidence, err = strconv.ParseInt(parts[3], 10, 64); err != nil || out.evidence <= 0 {
		return out, fmt.Errorf("%w: attention cursor", ErrInvalidInput)
	}
	if out.environment, err = strconv.ParseInt(parts[4], 10, 64); err != nil || out.environment <= 0 {
		return out, fmt.Errorf("%w: attention cursor", ErrInvalidInput)
	}
	out.namespace, out.blocker = parts[0], parts[2]
	return out, nil
}

func validateEverydayAttentionFilters(q EverydayHealthObservationQuery) error {
	if q.Limit < 1 || q.Limit > 500 {
		return fmt.Errorf("%w: attention limit", ErrInvalidInput)
	}
	for _, v := range []string{q.Producer, q.ResourceID, q.CheckID} {
		if len(v) > 128 || strings.Contains(v, everydayAttentionSeparator) {
			return fmt.Errorf("%w: attention filter", ErrInvalidInput)
		}
	}
	if q.ResourceID != "" {
		parts := strings.Split(q.ResourceID, ":")
		id, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
		if len(parts) != 2 || err != nil || id <= 0 || parts[0] == "" {
			return fmt.Errorf("%w: attention resource", ErrInvalidInput)
		}
	}
	_, err := parseEverydayAttentionCursor(q.Cursor)
	return err
}

// ReadEverydayHealthObservations returns one bounded page of
// latest-per-key health observations in stable producer/resource/
// check order. The cursor continues strictly after its last key;
// filters apply before the page, never as post-page hiding.
func ReadEverydayHealthObservations(ctx context.Context, tx *sql.Tx, q EverydayHealthObservationQuery) (EverydayHealthObservationPage, error) {
	if err := validateEverydayAttentionFilters(q); err != nil {
		return EverydayHealthObservationPage{}, err
	}
	key, _ := parseEverydayAttentionCursor(q.Cursor)
	query := `SELECT * FROM (` + groupedEverydayAttentionRows + `) WHERE 1 = 1`
	args := []any{}
	if q.Producer != "" {
		query += ` AND operation_namespace = ?`
		args = append(args, q.Producer)
	}
	if q.CheckID != "" {
		query += ` AND blocker_kind = ?`
		args = append(args, q.CheckID)
	}
	if q.ResourceID != "" {
		parts := strings.Split(q.ResourceID, ":")
		id, _ := strconv.ParseInt(parts[1], 10, 64)
		query += ` AND operation_namespace = ? AND operation_id = ?`
		args = append(args, parts[0], id)
	}
	if q.Cursor != "" {
		query += ` AND (` + everydayAttentionOrder + `) > (?, ?, ?, ?, ?)`
		args = append(args, key.namespace, key.operation, key.blocker, key.evidence, key.environment)
	}
	query += ` ORDER BY ` + everydayAttentionOrder + ` LIMIT ?`
	args = append(args, q.Limit+1)

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return EverydayHealthObservationPage{}, err
	}
	defer func() { _ = rows.Close() }()
	var all []everydayAttentionRow
	for rows.Next() {
		row, err := scanEverydayAttentionRow(rows)
		if err != nil {
			return EverydayHealthObservationPage{}, err
		}
		all = append(all, row)
	}
	if err := rows.Err(); err != nil {
		return EverydayHealthObservationPage{}, err
	}
	page := EverydayHealthObservationPage{Items: []EverydayHealthObservation{}}
	if len(all) > q.Limit {
		page.NextCursor = all[q.Limit-1].cursor()
		all = all[:q.Limit]
	}
	for _, row := range all {
		page.Items = append(page.Items, row.observation())
	}
	return page, nil
}

// ReadEverydayCauses returns verified causes in stable
// condition/producer/evidence order, one page at a time.
func ReadEverydayCauses(ctx context.Context, tx *sql.Tx, q EverydayCauseQuery) (EverydayCausePage, error) {
	if q.Limit < 1 || q.Limit > 500 {
		return EverydayCausePage{}, fmt.Errorf("%w: attention limit", ErrInvalidInput)
	}
	var afterBlocker, afterNamespace string
	var afterEvidence int64
	if q.Cursor != "" {
		parts := strings.Split(q.Cursor, everydayAttentionSeparator)
		if len(parts) != 3 || parts[0] == "" || parts[1] == "" || len(q.Cursor) > 8192 {
			return EverydayCausePage{}, fmt.Errorf("%w: cause cursor", ErrInvalidInput)
		}
		var err error
		if afterEvidence, err = strconv.ParseInt(parts[2], 10, 64); err != nil || afterEvidence <= 0 {
			return EverydayCausePage{}, fmt.Errorf("%w: cause cursor", ErrInvalidInput)
		}
		afterBlocker, afterNamespace = parts[0], parts[1]
	}
	query := `
	SELECT blocker_kind, operation_namespace, evidence_revision,
		COUNT(*) AS affected, MAX(revision) AS revision, MAX(reserved_at) AS observed
	FROM (` + latestEverydayAttentionRows + `)
	WHERE 1 = 1`
	args := []any{}
	if q.Cursor != "" {
		query += ` AND (blocker_kind, operation_namespace, evidence_revision) > (?, ?, ?)`
		args = append(args, afterBlocker, afterNamespace, afterEvidence)
	}
	query += ` GROUP BY blocker_kind, operation_namespace, evidence_revision
	ORDER BY blocker_kind, operation_namespace, evidence_revision LIMIT ?`
	args = append(args, q.Limit+1)

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return EverydayCausePage{}, err
	}
	defer func() { _ = rows.Close() }()
	page := EverydayCausePage{Items: []EverydayCause{}}
	var lastKey string
	for rows.Next() {
		var blocker, namespace string
		var evidence, affected, revision, observed int64
		if err := rows.Scan(&blocker, &namespace, &evidence, &affected, &revision, &observed); err != nil {
			return EverydayCausePage{}, err
		}
		if len(page.Items) == q.Limit {
			page.NextCursor = lastKey
			break
		}
		page.Items = append(page.Items, EverydayCause{
			ID: everydayCauseID(blocker, namespace, evidence), Revision: revision,
			Verification: "verified", Producer: blocker, ResourceID: namespace,
			EvidenceRevision: evidence, ConditionCode: blocker,
			ObservedAt: observed, AffectedCount: affected,
		})
		lastKey = strings.Join([]string{blocker, namespace, strconv.FormatInt(evidence, 10)}, everydayAttentionSeparator)
	}
	if err := rows.Err(); err != nil {
		return EverydayCausePage{}, err
	}
	return page, nil
}

// ReadEverydayCauseWork returns one exact cause's affected work.
// An unknown cause refuses not found rather than an empty page that
// could be mistaken for resolved work.
func ReadEverydayCauseWork(ctx context.Context, tx *sql.Tx, q EverydayCauseWorkQuery) (EverydayCauseWorkPage, error) {
	blocker, namespace, evidence, err := parseEverydayCauseID(q.CauseID)
	if err != nil {
		return EverydayCauseWorkPage{}, err
	}
	if q.Limit < 1 || q.Limit > 500 {
		return EverydayCauseWorkPage{}, fmt.Errorf("%w: attention limit", ErrInvalidInput)
	}
	key, err := parseEverydayAttentionCursor(q.Cursor)
	if err != nil {
		return EverydayCauseWorkPage{}, err
	}
	query := `SELECT * FROM (` + groupedEverydayAttentionRows + `)
	WHERE blocker_kind = ? AND operation_namespace = ? AND evidence_revision = ?`
	args := []any{blocker, namespace, evidence}
	if q.Cursor != "" {
		query += ` AND (` + everydayAttentionOrder + `) > (?, ?, ?, ?, ?)`
		args = append(args, key.namespace, key.operation, key.blocker, key.evidence, key.environment)
	}
	query += ` ORDER BY ` + everydayAttentionOrder + ` LIMIT ?`
	args = append(args, q.Limit+1)

	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return EverydayCauseWorkPage{}, err
	}
	defer func() { _ = rows.Close() }()
	var all []everydayAttentionRow
	for rows.Next() {
		row, err := scanEverydayAttentionRow(rows)
		if err != nil {
			return EverydayCauseWorkPage{}, err
		}
		all = append(all, row)
	}
	if err := rows.Err(); err != nil {
		return EverydayCauseWorkPage{}, err
	}
	if len(all) == 0 {
		return EverydayCauseWorkPage{}, ErrEverydayCorrectionNotFound
	}
	page := EverydayCauseWorkPage{Items: []EverydayCauseWorkRow{}}
	cause := all[0].cause()
	if len(all) > q.Limit {
		page.NextCursor = all[q.Limit-1].cursor()
		all = all[:q.Limit]
	}
	for _, row := range all {
		page.Items = append(page.Items, EverydayCauseWorkRow{
			Operation: EverydayAttentionWorkRef{
				OperationNamespace: row.namespace, OperationID: row.operation,
				OperationRevision: row.revision,
			},
			EvidenceRevision: row.evidence, EnvironmentRevision: row.environment,
			State: EverydayAttentionState(row.state), Attempts: row.attempts,
			Remedy: everydayRemedy(row.blocker, cause),
		})
	}
	page.Cause = cause
	return page, nil
}
