package library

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
)

// Exact standing-intent retirement over migration 30. PreviewRetirement
// discloses the complete current consequence through the sole
// EvaluateProtection evaluator (never a second one) and seals a preview
// plus its scope pin. RetireVersionTx is the shared caller-transaction
// helper: preview, consequence, loss grant, history reference and the
// current execution bind atomically with the policy change, receipt and
// suppression. Retirement is intent-only: media, finite search state and
// movie history are preserved, never rewritten or invented. Bulk
// publication over this helper belongs to the later bulk slices.
const (
	retirementPreviewOperation = "retirement_preview"
	retirementAcceptOperation  = "retirement_accept"
	retirementRenewOperation   = "retirement_renew"
	retirementNamespace        = "library.movie_action"
	retirementPreviewTTL       = 900
)

// ErrRetirementSuppressed refuses an unchanged echo of already-retired
// standing intent from the same source at the same standing revision.
var ErrRetirementSuppressed = errors.New("library: retirement_suppressed")

// RetirementPreviewInput previews retiring one slot's standing intent.
// A nil SeriesPreview pair retires the entire version; a set pair pins
// the exact original Series scope preview instead.
type RetirementPreviewInput struct {
	RequestID             string `json:"requestId"`
	SlotID                SlotID `json:"slotId"`
	OperationID           int64  `json:"operationId"`
	SourceKind            string `json:"sourceKind"`
	SourceIdentity        string `json:"sourceIdentity"`
	SeriesPreviewID       *int64 `json:"seriesPreviewId,omitempty"`
	SeriesPreviewRevision *int64 `json:"seriesPreviewRevision,omitempty"`
	ExpiresAt             int64  `json:"expiresAt,omitempty"`
}

// RetirementPreview is the sealed (or, on unknown coverage, unsealed)
// disclosed consequence of one retirement.
type RetirementPreview struct {
	ID                int64   `json:"id"`
	Revision          int64   `json:"revision"`
	SelectionID       int64   `json:"selectionId"`
	SelectionRevision int64   `json:"selectionRevision"`
	OperationID       int64   `json:"operationId"`
	SlotID            *int64  `json:"slotId,omitempty"`
	ScopeKind         string  `json:"scopeKind"`
	ScopeDigest       string  `json:"scopeDigest"`
	ConsequenceDigest string  `json:"consequenceDigest"`
	Decision          string  `json:"decision"`
	LostNeeds         []int64 `json:"lostNeeds"`
	KeptArtifacts     []int64 `json:"keptArtifacts"`
	AcceptedWork      int64   `json:"acceptedWork"`
	RemainingWanted   int64   `json:"remainingWanted"`
	ExpiresAt         int64   `json:"expiresAt"`
	Sealed            bool    `json:"sealed"`
	SourceKind        string  `json:"sourceKind"`
	SourceIdentity    string  `json:"sourceIdentity"`
}

// RetirementAccept activates one sealed preview. HistoryRef is optional
// and may only name genuine applicable existing history.
type RetirementAccept struct {
	RequestID        string `json:"requestId"`
	PreviewID        int64  `json:"previewId"`
	PreviewRevision  int64  `json:"previewRevision"`
	ExecutionRef     int64  `json:"executionRef"`
	LossGrantID      *int64 `json:"lossGrantId,omitempty"`
	HistoryRef       *int64 `json:"historyRef,omitempty"`
	SourceKind       string `json:"sourceKind"`
	SourceIdentity   string `json:"sourceIdentity"`
}

// RetirementReceipt is the durable accepted retirement of one slot.
type RetirementReceipt struct {
	ID                     int64  `json:"id"`
	Revision               int64  `json:"revision"`
	PreviewID              int64  `json:"previewId"`
	PreviewRevision        int64  `json:"previewRevision"`
	OperationID            int64  `json:"operationId"`
	ExecutionRef           int64  `json:"executionRef"`
	TitleID                int64  `json:"titleId"`
	SlotID                 int64  `json:"slotId"`
	ScopeDigest            string `json:"scopeDigest"`
	SuppressionRevision    int64  `json:"suppressionRevision"`
	HistoryRef             *int64 `json:"historyRef,omitempty"`
	AcceptedWorkRetained   int64  `json:"acceptedWorkRetained"`
	CommittedAt            int64  `json:"committedAt"`
}

// RetirementRenew is explicit renewed standing intent after retirement.
type RetirementRenew struct {
	RequestID string `json:"requestId"`
	SlotID    SlotID `json:"slotId"`
}

func sha256Hex(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(h[:])
}

func retirementScopeDigest(titleID, slotID int64, existing, future bool, seriesID, seriesRev *int64) string {
	if seriesID != nil {
		return sha256Hex("series_previews", strconv.FormatInt(titleID, 10), strconv.FormatInt(slotID, 10),
			strconv.FormatInt(*seriesID, 10), strconv.FormatInt(*seriesRev, 10))
	}
	return sha256Hex("entire_version", strconv.FormatInt(titleID, 10), strconv.FormatInt(slotID, 10),
		strconv.FormatBool(existing), strconv.FormatBool(future))
}

func retirementConsequenceDigest(res ProtectionResult, acceptedWork, remaining int64) string {
	ids := func(v []int64) string {
		parts := make([]string, len(v))
		for i, id := range v {
			parts[i] = strconv.FormatInt(id, 10)
		}
		return strings.Join(parts, ",")
	}
	// Bind consequence facts only: Decision/Reason legitimately change
	// when a loss grant is presented at accept, so authorization is
	// checked separately (res.Decision) and never rides the digest.
	return sha256Hex(ids(res.LostNeeds), ids(res.KeptArtifacts),
		strconv.FormatInt(acceptedWork, 10), strconv.FormatInt(remaining, 10))
}

func (in RetirementPreviewInput) validate() error {
	if err := checkRequestID(in.RequestID); err != nil {
		return err
	}
	if in.SlotID <= 0 || in.OperationID <= 0 {
		return invalid("retirement_preview", "slot and operation id must be positive")
	}
	if err := checkSourceToken("source_kind", in.SourceKind); err != nil {
		return err
	}
	if err := checkSourceToken("source_identity", in.SourceIdentity); err != nil {
		return err
	}
	if (in.SeriesPreviewID == nil) != (in.SeriesPreviewRevision == nil) {
		return invalid("series_preview", "preview id and revision must be set together")
	}
	if in.SeriesPreviewID != nil && (*in.SeriesPreviewID <= 0 || *in.SeriesPreviewRevision <= 0) {
		return invalid("series_preview", "preview id and revision must be positive")
	}
	return nil
}

// slotFiles lists the slot's artifact ids (one past the evaluator bound
// so an overbound slot fails closed as unknown, never truncated).
func slotFiles(ctx context.Context, tx *sql.Tx, slotID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id FROM file WHERE slot_id = ? ORDER BY id LIMIT ?`, slotID, maxProtectionMembers+1)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (l *Library) evaluateRetirement(ctx context.Context, tx *sql.Tx, slotID, operationID int64, grantID *int64) (ProtectionResult, int64, int64, error) {
	files, err := slotFiles(ctx, tx, slotID)
	if err != nil {
		return ProtectionResult{}, 0, 0, err
	}
	res, err := l.EvaluateProtection(ctx, tx, ProtectionInput{
		OperationID: operationID, OperationNamespace: retirementNamespace,
		RemovedArtifacts: files, LossGrantID: grantID,
	})
	if err != nil {
		return res, 0, 0, err
	}
	var accepted, activeNeeds int64
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM version_coverage_witness w
		JOIN version_need n ON n.id = w.need_id AND n.revision = w.need_revision
		WHERE n.slot_id = ? AND n.state = 'active' AND w.state = 'satisfied'`, slotID).Scan(&accepted); err != nil {
		return res, 0, 0, err
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM version_need WHERE slot_id = ? AND state = 'active'`, slotID).Scan(&activeNeeds); err != nil {
		return res, 0, 0, err
	}
	remaining := activeNeeds - int64(len(res.LostNeeds))
	if remaining < 0 {
		remaining = 0
	}
	return res, accepted, remaining, nil
}

func ensureVersionPolicyRow(ctx context.Context, tx *sql.Tx, r slotPolicyRow) error {
	if r.hasRow {
		return nil
	}
	var edValue any
	if r.edition.Value != nil {
		edValue = *r.edition.Value
	}
	return insertVersionPolicyRow(ctx, tx, int64(r.slot.ID), int64(r.slot.TitleID), r.edition.State, edValue,
		r.wanted.Kind, int64(b2i(r.wanted.Existing)), int64(b2i(r.wanted.Future)),
		nullablePtrInt(r.wanted.TargetSetID), nullablePtrInt(r.wanted.TargetSetRevision),
		int64(b2i(r.stopping.UpgradesAllowed)), r.stopping.CutoffPolicyID, r.stopping.CutoffRevision,
		nullablePtrInt(r.stopping.FiniteSearchID), r.stopping.FiniteState)
}

func isSuppressedTx(ctx context.Context, tx *sql.Tx, slotID int64, sourceKind, sourceIdentity string, standingRev int64, scopeDigest string) (bool, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `SELECT count(*) FROM version_retirement_suppression
		WHERE slot_id = ? AND active = 1 AND source_kind = ? AND source_identity = ?
		AND standing_intent_revision = ? AND scope_digest = ?`,
		slotID, sourceKind, sourceIdentity, standingRev, scopeDigest).Scan(&n)
	return n > 0, err
}

// IsRetirementSuppressed reports whether an unchanged echo of retired
// standing intent from this source is actively suppressed.
func (l *Library) IsRetirementSuppressed(ctx context.Context, tx *sql.Tx, slotID int64, sourceKind, sourceIdentity string, standingRev int64, scopeDigest string) (bool, error) {
	if tx == nil {
		return false, invalid("suppression", "transaction is required")
	}
	return isSuppressedTx(ctx, tx, slotID, sourceKind, sourceIdentity, standingRev, scopeDigest)
}

// PreviewRetirement evaluates and seals one exact retirement preview.
// The preview discloses loss; it authorizes nothing by itself.
func (l *Library) PreviewRetirement(ctx context.Context, in RetirementPreviewInput) (RetirementPreview, error) {
	if err := in.validate(); err != nil {
		return RetirementPreview{}, err
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return RetirementPreview{}, err
	}
	var out RetirementPreview
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[RetirementPreview](ctx, tx, inst, retirementPreviewOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out = prior
			return nil
		}
		r, err := loadSlotPolicy(ctx, tx, in.SlotID)
		if err != nil {
			return err
		}
		scopeKind := "entire_version"
		scopeDigest := retirementScopeDigest(int64(r.slot.TitleID), int64(in.SlotID), r.wanted.Existing, r.wanted.Future, nil, nil)
		if in.SeriesPreviewID != nil {
			scopeKind = "series_previews"
			scopeDigest = retirementScopeDigest(int64(r.slot.TitleID), int64(in.SlotID), false, false, in.SeriesPreviewID, in.SeriesPreviewRevision)
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM scope_operation
				WHERE id = ? AND revision = ? AND title_id = ? AND slot_id = ?`,
				*in.SeriesPreviewID, *in.SeriesPreviewRevision, int64(r.slot.TitleID), int64(in.SlotID)).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return notFound(fmt.Errorf("scope preview %d revision %d", *in.SeriesPreviewID, *in.SeriesPreviewRevision), "series scope preview")
			}
		}
		var retiredFlag int64
		if r.hasRow {
			if err := tx.QueryRowContext(ctx, `SELECT retired FROM version_policy WHERE slot_id = ?`, int64(in.SlotID)).Scan(&retiredFlag); err != nil {
				return err
			}
		}
		if retiredFlag == 1 {
			// Suppression was recorded at the pre-retirement standing
			// revision; retirement already bumped it, so match the
			// active row by slot/source/scope, not current revision.
			// Renewal deactivates the row, so active-only is exact.
			var n int64
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM version_retirement_suppression
				WHERE slot_id = ? AND active = 1 AND source_kind = ? AND source_identity = ?
				AND scope_digest = ?`, int64(in.SlotID), in.SourceKind, in.SourceIdentity, scopeDigest).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return fmt.Errorf("%w: slot %d standing intent already retired by this source", ErrRetirementSuppressed, int64(in.SlotID))
			}
			return invalid("retirement", "slot standing intent is already retired")
		}
		if !r.policy.Monitored && !r.wanted.Existing && !r.wanted.Future {
			return invalid("retirement", "slot has no standing intent to retire")
		}
		res, accepted, remaining, err := l.evaluateRetirement(ctx, tx, int64(in.SlotID), in.OperationID, nil)
		if err != nil {
			return err
		}
		expires := in.ExpiresAt
		if expires <= 0 {
			expires = time.Now().Unix() + retirementPreviewTTL
		}
		sealed := res.Decision != "unknown"
		var selID, prevID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM library_selection`).Scan(&selID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM version_retirement_preview`).Scan(&prevID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_selection (id, revision, mode, state) VALUES (?, 1, 'versions', 'inactive')`, selID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO library_selection_item
			(selection_id, selection_revision, ordinal, title_id, slot_id, library_id)
			VALUES (?, 1, 0, ?, ?, NULL)`, selID, int64(r.slot.TitleID), int64(in.SlotID)); err != nil {
			return err
		}
		var previewSlot any
		if scopeKind == "entire_version" {
			previewSlot = int64(in.SlotID)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_retirement_preview
			(id, revision, selection_id, selection_revision, operation_namespace, operation_id, slot_id,
			 scope_kind, scope_digest, consequence_digest, accepted_work, remaining_wanted, expires_at, sealed)
			VALUES (?, 1, ?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
			prevID, selID, retirementNamespace, in.OperationID, previewSlot, scopeKind, scopeDigest,
			retirementConsequenceDigest(res, accepted, remaining), accepted, remaining, expires); err != nil {
			return err
		}
		if scopeKind == "entire_version" {
			if _, err := tx.ExecContext(ctx, `INSERT INTO version_retirement_scope
				(preview_id, preview_revision, selection_id, selection_revision, ordinal, scope_kind, title_id, slot_id, existing, future, entire_version, series_preview_id, series_preview_revision)
				VALUES (?, 1, ?, 1, 0, 'entire_version', ?, ?, ?, ?, 1, NULL, NULL)`,
				prevID, selID, int64(r.slot.TitleID), int64(in.SlotID), b2i(r.wanted.Existing), b2i(r.wanted.Future)); err != nil {
				return err
			}
		} else {
			if _, err := tx.ExecContext(ctx, `INSERT INTO version_retirement_scope
				(preview_id, preview_revision, selection_id, selection_revision, ordinal, scope_kind, title_id, slot_id, existing, future, entire_version, series_preview_id, series_preview_revision)
				VALUES (?, 1, ?, 1, 0, 'series_previews', ?, ?, NULL, NULL, 0, ?, ?)`,
				prevID, selID, int64(r.slot.TitleID), int64(in.SlotID), *in.SeriesPreviewID, *in.SeriesPreviewRevision); err != nil {
				return err
			}
		}
		if sealed {
			if _, err := tx.ExecContext(ctx, `UPDATE version_retirement_preview SET sealed = 1 WHERE id = ? AND revision = 1 AND sealed = 0`, prevID); err != nil {
				return err
			}
		}
		out = RetirementPreview{
			ID: prevID, Revision: 1, SelectionID: selID, SelectionRevision: 1,
			OperationID: in.OperationID, ScopeKind: scopeKind, ScopeDigest: scopeDigest,
			ConsequenceDigest: retirementConsequenceDigest(res, accepted, remaining),
			Decision: res.Decision, LostNeeds: nonNilInt64(res.LostNeeds), KeptArtifacts: nonNilInt64(res.KeptArtifacts),
			AcceptedWork: accepted, RemainingWanted: remaining, ExpiresAt: expires, Sealed: sealed,
			SourceKind: in.SourceKind, SourceIdentity: in.SourceIdentity,
		}
		if scopeKind == "entire_version" {
			sid := int64(in.SlotID)
			out.SlotID = &sid
		}
		return storeProtectionReplay(ctx, tx, inst, retirementPreviewOperation, in.RequestID, digest, "retirement_preview", int64(in.SlotID), prevID, 1, out)
	})
	if err != nil {
		return RetirementPreview{}, err
	}
	return out, nil
}

func nonNilInt64(v []int64) []int64 {
	if v == nil {
		return []int64{}
	}
	return v
}

func (in RetirementAccept) validate() error {
	if err := checkRequestID(in.RequestID); err != nil {
		return err
	}
	if in.PreviewID <= 0 || in.PreviewRevision <= 0 || in.ExecutionRef <= 0 {
		return invalid("retirement_accept", "preview and execution ref must be positive")
	}
	if err := checkSourceToken("source_kind", in.SourceKind); err != nil {
		return err
	}
	return checkSourceToken("source_identity", in.SourceIdentity)
}

type retirementScopeRow struct {
	titleID, slotID                 int64
	existing, future, entireVersion int64
	seriesID, seriesRev             sql.NullInt64
}

// RetireVersionTx activates one sealed preview inside the caller's
// transaction. It is the shared helper later bulk publication consumes;
// the caller owns authorization and request replay.
func (l *Library) RetireVersionTx(ctx context.Context, tx *sql.Tx, in RetirementAccept) (RetirementReceipt, error) {
	var zero RetirementReceipt
	if tx == nil {
		return zero, invalid("retirement_accept", "transaction is required")
	}
	if in.PreviewID <= 0 || in.PreviewRevision <= 0 || in.ExecutionRef <= 0 {
		return zero, invalid("retirement_accept", "preview and execution ref must be positive")
	}
	if err := checkSourceToken("source_kind", in.SourceKind); err != nil {
		return zero, err
	}
	if err := checkSourceToken("source_identity", in.SourceIdentity); err != nil {
		return zero, err
	}
	var selID, selRev, opID, acceptedWork, expiresAt int64
	var previewSlot sql.NullInt64
	var scopeKind, scopeDigest, consequenceDigest string
	var sealed int64
	err := tx.QueryRowContext(ctx, `SELECT selection_id, selection_revision, operation_id, slot_id,
		scope_kind, scope_digest, consequence_digest, accepted_work, expires_at, sealed
		FROM version_retirement_preview WHERE id = ? AND revision = ?`,
		in.PreviewID, in.PreviewRevision).
		Scan(&selID, &selRev, &opID, &previewSlot, &scopeKind, &scopeDigest, &consequenceDigest, &acceptedWork, &expiresAt, &sealed)
	if err != nil {
		return zero, notFound(err, "retirement preview")
	}
	if sealed != 1 {
		return zero, fmt.Errorf("%w: retirement preview %d is not sealed", ErrRequestConflict, in.PreviewID)
	}
	if expiresAt <= time.Now().Unix() {
		return zero, fmt.Errorf("%w: retirement preview %d is expired", ErrRequestConflict, in.PreviewID)
	}
	var scopes []retirementScopeRow
	rows, err := tx.QueryContext(ctx, `SELECT title_id, slot_id, COALESCE(existing, 0), COALESCE(future, 0), entire_version, series_preview_id, series_preview_revision
		FROM version_retirement_scope WHERE preview_id = ? AND preview_revision = ? ORDER BY ordinal`,
		in.PreviewID, in.PreviewRevision)
	if err != nil {
		return zero, err
	}
	for rows.Next() {
		var s retirementScopeRow
		if err := rows.Scan(&s.titleID, &s.slotID, &s.existing, &s.future, &s.entireVersion, &s.seriesID, &s.seriesRev); err != nil {
			_ = rows.Close()
			return zero, err
		}
		scopes = append(scopes, s)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return zero, err
	}
	_ = rows.Close()
	if len(scopes) != 1 {
		return zero, invalid("retirement_preview", "single-version retirement requires exactly one scope row")
	}
	sc := scopes[0]

	// Idempotent within the helper: an existing receipt for this
	// preview and slot is the original outcome.
	var existing RetirementReceipt
	var histRef sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT id, revision, operation_id, execution_ref, title_id, slot_id,
		scope_digest, suppression_revision, history_ref, accepted_work_retained, committed_at
		FROM version_retirement_receipt WHERE preview_id = ? AND slot_id = ?`,
		in.PreviewID, sc.slotID).
		Scan(&existing.ID, &existing.Revision, &existing.OperationID, &existing.ExecutionRef, &existing.TitleID, &existing.SlotID,
			&existing.ScopeDigest, &existing.SuppressionRevision, &histRef, &existing.AcceptedWorkRetained, &existing.CommittedAt)
	if err == nil {
		existing.PreviewID, existing.PreviewRevision = in.PreviewID, in.PreviewRevision
		if histRef.Valid {
			existing.HistoryRef = &histRef.Int64
		}
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return zero, err
	}

	// Re-evaluate current consequence; drift from the sealed preview
	// (new need, changed coverage) refuses before any mutation.
	res, acceptedNow, remainingNow, err := l.evaluateRetirement(ctx, tx, sc.slotID, opID, in.LossGrantID)
	if err != nil {
		return zero, err
	}
	if retirementConsequenceDigest(res, acceptedNow, remainingNow) != consequenceDigest {
		return zero, fmt.Errorf("%w: retirement consequence changed since preview %d", ErrRequestConflict, in.PreviewID)
	}
	if res.Decision != "allow" {
		return zero, fmt.Errorf("%w: retirement loss not authorized (%s)", ErrRequestConflict, strings.Join(res.Reason, ","))
	}
	if in.HistoryRef != nil {
		var hTitle int64
		var hSlot sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT title_id, slot_id FROM movie_history WHERE id = ?`, *in.HistoryRef).Scan(&hTitle, &hSlot)
		if err != nil {
			return zero, fmt.Errorf("%w: history %d is not genuine applicable history", ErrRequestConflict, *in.HistoryRef)
		}
		if hTitle != sc.titleID || (hSlot.Valid && hSlot.Int64 != sc.slotID) {
			return zero, fmt.Errorf("%w: history %d does not apply to this retirement", ErrRequestConflict, *in.HistoryRef)
		}
	}

	r, err := loadSlotPolicy(ctx, tx, SlotID(sc.slotID))
	if err != nil {
		return zero, err
	}
	if err := ensureVersionPolicyRow(ctx, tx, r); err != nil {
		return zero, err
	}
	standingRev := r.retRev
	newRetRev := standingRev + 1
	var receiptID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM version_retirement_receipt`).Scan(&receiptID); err != nil {
		return zero, err
	}
	now := time.Now().Unix()
	var histAny any
	if in.HistoryRef != nil {
		histAny = *in.HistoryRef
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO version_retirement_receipt
		(id, revision, preview_id, preview_revision, operation_id, execution_ref, title_id, slot_id,
		 scope_digest, suppression_revision, history_ref, accepted_work_retained, committed_at)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		receiptID, in.PreviewID, in.PreviewRevision, opID, in.ExecutionRef, sc.titleID, sc.slotID,
		scopeDigest, newRetRev, histAny, acceptedWork, now); err != nil {
		return zero, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE version_policy SET retired = 1, retirement_revision = ?
		WHERE slot_id = ?`, newRetRev, sc.slotID); err != nil {
		return zero, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE slot SET monitored = 0 WHERE id = ?`, sc.slotID); err != nil {
		return zero, err
	}
	var suppID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) + 1 FROM version_retirement_suppression`).Scan(&suppID); err != nil {
		return zero, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO version_retirement_suppression
		(id, revision, slot_id, source_kind, source_identity, standing_intent_revision, scope_digest, receipt_id, active)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, 1)
		ON CONFLICT (source_kind, source_identity, slot_id, standing_intent_revision, scope_digest)
		DO UPDATE SET receipt_id = excluded.receipt_id, active = 1, revision = revision + 1`,
		suppID, sc.slotID, in.SourceKind, in.SourceIdentity, standingRev, scopeDigest, receiptID); err != nil {
		return zero, err
	}
	if in.LossGrantID != nil {
		if err := l.ConsumeLossGrantTx(ctx, tx, *in.LossGrantID, in.ExecutionRef); err != nil {
			return zero, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE library_selection SET state = 'active' WHERE id = ? AND revision = ?`, selID, selRev); err != nil {
		return zero, err
	}
	out := RetirementReceipt{
		ID: receiptID, Revision: 1, PreviewID: in.PreviewID, PreviewRevision: in.PreviewRevision,
		OperationID: opID, ExecutionRef: in.ExecutionRef, TitleID: sc.titleID, SlotID: sc.slotID,
		ScopeDigest: scopeDigest, SuppressionRevision: newRetRev,
		AcceptedWorkRetained: acceptedWork, CommittedAt: now,
	}
	if in.HistoryRef != nil {
		out.HistoryRef = in.HistoryRef
	}
	return out, nil
}

// RetireVersion activates one sealed preview in its own transaction.
// Replaying the same request returns the original receipt.
func (l *Library) RetireVersion(ctx context.Context, in RetirementAccept) (RetirementReceipt, error) {
	if err := in.validate(); err != nil {
		return RetirementReceipt{}, err
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return RetirementReceipt{}, err
	}
	var out RetirementReceipt
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[RetirementReceipt](ctx, tx, inst, retirementAcceptOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out = prior
			return nil
		}
		receipt, err := l.RetireVersionTx(ctx, tx, in)
		if err != nil {
			return err
		}
		out = receipt
		return storeProtectionReplay(ctx, tx, inst, retirementAcceptOperation, in.RequestID, digest, "retirement_receipt", receipt.SlotID, receipt.ID, receipt.Revision, out)
	})
	if err != nil {
		return RetirementReceipt{}, err
	}
	return out, nil
}

// RenewRetirementIntent is explicit renewed standing intent: standing
// returns at a new retirement revision and suppression deactivates.
// Finite search state is never refilled or erased.
func (l *Library) RenewRetirementIntent(ctx context.Context, in RetirementRenew) (VersionSummary, error) {
	if err := checkRequestID(in.RequestID); err != nil {
		return VersionSummary{}, err
	}
	if in.SlotID <= 0 {
		return VersionSummary{}, invalid("retirement_renew", "slot must be positive")
	}
	digest, err := payloadDigest(in)
	if err != nil {
		return VersionSummary{}, err
	}
	var out VersionSummary
	err = l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		inst, err := installationID(ctx, tx)
		if err != nil {
			return err
		}
		if prior, found, err := protectionReplay[VersionSummary](ctx, tx, inst, retirementRenewOperation, in.RequestID, digest); err != nil {
			return err
		} else if found {
			out = prior
			return nil
		}
		r, err := loadSlotPolicy(ctx, tx, in.SlotID)
		if err != nil {
			return err
		}
		if err := ensureVersionPolicyRow(ctx, tx, r); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE version_policy SET retired = 0, retirement_revision = retirement_revision + 1
			WHERE slot_id = ?`, int64(in.SlotID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE slot SET monitored = 1 WHERE id = ?`, int64(in.SlotID)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE version_retirement_suppression SET active = 0, revision = revision + 1
			WHERE slot_id = ? AND active = 1`, int64(in.SlotID)); err != nil {
			return err
		}
		fresh, err := loadSlotPolicy(ctx, tx, in.SlotID)
		if err != nil {
			return err
		}
		out = VersionSummary{Policy: fresh.policy}
		return storeProtectionReplay(ctx, tx, inst, retirementRenewOperation, in.RequestID, digest, "version_summary", int64(in.SlotID), int64(in.SlotID), fresh.policy.Revision, out)
	})
	if err != nil {
		return VersionSummary{}, err
	}
	return out, nil
}
