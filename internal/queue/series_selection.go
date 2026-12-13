// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Series selection membership (original009 contribution): accepting a series
// work retains one series_import_member row per admitted selected member in
// the same transaction as the pending queue handoff. An unresolved member is
// a valid retained member with no target; it never leaves the denominator.
var ErrSeriesSelectionInvalid = errors.New("queue: series selection invalid")

// AcceptSeriesSelection freezes the complete accepted membership of one
// series title's selected work plus its pending outcomes. A member whose
// slot belongs to another title refuses the whole acceptance (the caller
// rolls the transaction back). A replay of the same acceptance returns the
// retained count without inventing or dropping a member.
func AcceptSeriesSelection(ctx context.Context, tx *sql.Tx, workID, titleID, now int64) (int, error) {
	if workID <= 0 || titleID <= 0 || now < 0 {
		return 0, fmt.Errorf("%w: work, title or time", ErrSeriesSelectionInvalid)
	}
	type member struct {
		slotID, ordinal, memberTitleID int64
	}
	var members []member
	rows, err := tx.QueryContext(ctx, `
		SELECT m.slot_id, m.ordinal, s.title_id
		FROM selected_member m JOIN slot s ON s.id = m.slot_id
		WHERE m.selected_work_id = ? AND m.state = 'admitted'
		ORDER BY m.ordinal`, workID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.slotID, &m.ordinal, &m.memberTitleID); err != nil {
			return 0, err
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(members) == 0 {
		return 0, fmt.Errorf("%w: work %d has no admitted members", ErrSeriesSelectionInvalid, workID)
	}
	for _, m := range members {
		if m.memberTitleID != titleID {
			return 0, fmt.Errorf("%w: member slot %d belongs to title %d, not %d", ErrSeriesSelectionInvalid, m.slotID, m.memberTitleID, titleID)
		}
	}
	var existing int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_import_member WHERE selected_work_id = ?`, workID).Scan(&existing); err != nil {
		return 0, err
	}
	if existing == len(members) {
		// Exact replay: the retained set already names every member.
		return len(members), EnsureOutcomes(ctx, tx, workID, now)
	}
	if existing != 0 {
		return 0, fmt.Errorf("%w: work %d already retains %d of %d members", ErrSeriesSelectionInvalid, workID, existing, len(members))
	}
	for _, m := range members {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
			VALUES (?, ?, ?, ?, 'pending', '', 1, ?, ?)`, workID, m.slotID, titleID, m.ordinal, now, now); err != nil {
			return 0, err
		}
	}
	if err := EnsureOutcomes(ctx, tx, workID, now); err != nil {
		return 0, err
	}
	return len(members), nil
}

// AttestSeriesOutcome records that one member's queue outcome is attested by
// its exact canonical target and, when published, its real publication
// receipt. A wrong outcome, member or receipt refuses; nothing is attested
// for a member that carries no assigned target.
func AttestSeriesOutcome(ctx context.Context, tx *sql.Tx, outcomeID, workID, slotID, episodeID, requiredPartID int64, receiptID *int64, evidenceSHA string, now int64) error {
	if outcomeID <= 0 || workID <= 0 || slotID <= 0 || episodeID <= 0 || requiredPartID <= 0 || !isSHA256(evidenceSHA) || now < 0 {
		return fmt.Errorf("%w: attestation identity", ErrSeriesSelectionInvalid)
	}
	var titleID int64
	err := tx.QueryRowContext(ctx, `SELECT title_id FROM series_member_target WHERE selected_work_id = ? AND slot_id = ? AND episode_id = ? AND required_part_id = ?`, workID, slotID, episodeID, requiredPartID).Scan(&titleID)
	if err != nil {
		return fmt.Errorf("%w: no such series member target", ErrSeriesSelectionInvalid)
	}
	var outcomeWork, outcomeSlot int64
	if err := tx.QueryRowContext(ctx, `SELECT selected_work_id, slot_id FROM download_outcome WHERE id = ?`, outcomeID).Scan(&outcomeWork, &outcomeSlot); err != nil {
		return fmt.Errorf("%w: no such outcome", ErrSeriesSelectionInvalid)
	}
	if outcomeWork != workID || outcomeSlot != slotID {
		return fmt.Errorf("%w: outcome %d does not own member %d/%d", ErrSeriesSelectionInvalid, outcomeID, workID, slotID)
	}
	if receiptID != nil {
		var receipt int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM fileplace_publication_receipt WHERE id = ?`, *receiptID).Scan(&receipt); err != nil {
			return fmt.Errorf("%w: no such publication receipt", ErrSeriesSelectionInvalid)
		}
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO series_member_outcome_attestation (outcome_id, selected_work_id, slot_id, title_id, episode_id, required_part_id, publication_receipt_id, evidence_sha256, attested_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, outcomeID, workID, slotID, titleID, episodeID, requiredPartID, receiptID, evidenceSHA, now)
	if err != nil {
		return fmt.Errorf("%w: attestation: %v", ErrSeriesSelectionInvalid, err)
	}
	return nil
}

// SeriesMemberStatus is one retained member's durable truth: the series
// membership row, its queue outcome, and how many of its assigned targets
// carry a matching attestation. Skipped is the authored skip receipt.
type SeriesMemberStatus struct {
	SlotID        int64  `json:"slotId"`
	TitleID       int64  `json:"titleId"`
	Ordinal       int64  `json:"ordinal"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	OutcomeState  string `json:"outcomeState,omitempty"`
	OutcomeReason string `json:"outcomeReason,omitempty"`
	Targets       int64  `json:"targets"`
	Attested      int64  `json:"attested"`
	Skipped       bool   `json:"skipped"`
}

// SeriesSelectionStatus is the native management view of one series
// selected work over its retained membership.
type SeriesSelectionStatus struct {
	WorkID          int64                `json:"selectedWorkId"`
	TitleID         int64                `json:"titleId"`
	WorkState       string               `json:"workState"`
	Members         []SeriesMemberStatus `json:"members" nullable:"false"`
	RemainingWanted int64                `json:"remainingWanted"`
}

// SeriesCompletionResult is the generic terminal result plus the exact
// series accounting: retained denominator, imported/skipped split, and the
// monitored episodes of the retained slots that stay Wanted (no file link
// covers them; a skip creates no coverage).
type SeriesCompletionResult struct {
	CompletionResult
	TitleID         int64 `json:"titleId"`
	TotalMembers    int64 `json:"totalMembers"`
	ImportedMembers int64 `json:"importedMembers"`
	SkippedMembers  int64 `json:"skippedMembers"`
	RemainingWanted int64 `json:"remainingWanted"`
}

// seriesRemainingWanted counts monitored missing episodes of the work's
// retained slots with no episode file link. Skipped members keep theirs.
func seriesRemainingWanted(ctx context.Context, tx *sql.Tx, workID, titleID int64) (int64, error) {
	var n int64
	err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM slot_episode se
		WHERE se.title_id = ? AND se.monitored = 1 AND se.state = 'missing'
		  AND EXISTS (SELECT 1 FROM series_import_member m
		              WHERE m.selected_work_id = ? AND m.slot_id = se.slot_id)
		  AND NOT EXISTS (SELECT 1 FROM episode_file_part f
		                  WHERE f.slot_id = se.slot_id AND f.episode_id = se.episode_id)`,
		titleID, workID).Scan(&n)
	return n, err
}

// GetSeriesSelectionStatus reads one work's retained series membership with
// outcome and attestation accounting. A work with no retained series
// membership is not a series selection.
func GetSeriesSelectionStatus(ctx context.Context, tx *sql.Tx, workID int64) (SeriesSelectionStatus, error) {
	if workID <= 0 {
		return SeriesSelectionStatus{}, fmt.Errorf("%w: work", ErrSeriesSelectionInvalid)
	}
	var workState string
	if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = ?`, workID).Scan(&workState); err != nil {
		return SeriesSelectionStatus{}, err
	}
	rows, err := tx.QueryContext(ctx, `
		SELECT m.slot_id, m.title_id, m.ordinal, m.state, m.reason,
			COALESCE(o.state, ''), COALESCE(o.reason, ''),
			(SELECT COUNT(*) FROM series_member_target t
			 WHERE t.selected_work_id = m.selected_work_id AND t.slot_id = m.slot_id),
			(SELECT COUNT(*) FROM series_member_outcome_attestation a
			 WHERE a.selected_work_id = m.selected_work_id AND a.slot_id = m.slot_id),
			EXISTS (SELECT 1 FROM series_skip_member s
			 WHERE s.selected_work_id = m.selected_work_id AND s.slot_id = m.slot_id)
		FROM series_import_member m
		LEFT JOIN download_outcome o ON o.selected_work_id = m.selected_work_id AND o.slot_id = m.slot_id
		WHERE m.selected_work_id = ?
		ORDER BY m.ordinal`, workID)
	if err != nil {
		return SeriesSelectionStatus{}, err
	}
	defer func() { _ = rows.Close() }()
	status := SeriesSelectionStatus{WorkID: workID, WorkState: workState, Members: []SeriesMemberStatus{}}
	for rows.Next() {
		var m SeriesMemberStatus
		var skipped int64
		if err := rows.Scan(&m.SlotID, &m.TitleID, &m.Ordinal, &m.State, &m.Reason,
			&m.OutcomeState, &m.OutcomeReason, &m.Targets, &m.Attested, &skipped); err != nil {
			return SeriesSelectionStatus{}, err
		}
		m.Skipped = skipped == 1
		if status.TitleID == 0 {
			status.TitleID = m.TitleID
		} else if status.TitleID != m.TitleID {
			return SeriesSelectionStatus{}, fmt.Errorf("%w: work %d spans titles", ErrSeriesSelectionInvalid, workID)
		}
		status.Members = append(status.Members, m)
	}
	if err := rows.Err(); err != nil {
		return SeriesSelectionStatus{}, err
	}
	_ = rows.Close()
	if len(status.Members) == 0 {
		return SeriesSelectionStatus{}, fmt.Errorf("%w: work %d has no series members", ErrSeriesSelectionInvalid, workID)
	}
	if status.RemainingWanted, err = seriesRemainingWanted(ctx, tx, workID, status.TitleID); err != nil {
		return SeriesSelectionStatus{}, err
	}
	return status, nil
}

// SkipSeriesOutcome records one member's authorized explicit skip: the
// outcome advances to ignored and its series_skip_member receipt commits in
// the same transaction. A skip creates no episode coverage and no
// attestation. Replaying the same skip returns the retained outcome.
func SkipSeriesOutcome(ctx context.Context, tx *sql.Tx, workID, slotID int64, reason, evidenceSHA string, now int64) (FileOutcome, error) {
	if workID <= 0 || slotID <= 0 || len(reason) == 0 || len(reason) > 64 || !isSHA256(evidenceSHA) || now < 0 {
		return FileOutcome{}, fmt.Errorf("%w: skip identity", ErrSeriesSelectionInvalid)
	}
	var memberState string
	if err := tx.QueryRowContext(ctx,
		`SELECT state FROM series_import_member WHERE selected_work_id = ? AND slot_id = ?`,
		workID, slotID).Scan(&memberState); err != nil {
		return FileOutcome{}, fmt.Errorf("%w: no retained series member %d/%d", ErrSeriesSelectionInvalid, workID, slotID)
	}
	outcome, err := GetOutcome(ctx, tx, workID, slotID)
	if err != nil {
		return FileOutcome{}, err
	}
	if outcome.State == OutcomeIgnored {
		var heldReason string
		if err := tx.QueryRowContext(ctx,
			`SELECT reason FROM series_skip_member WHERE outcome_id = ? AND selected_work_id = ? AND slot_id = ?`,
			outcome.ID, workID, slotID).Scan(&heldReason); err != nil || heldReason != reason || outcome.Reason != reason {
			return FileOutcome{}, fmt.Errorf("%w: member %d already resolved without this skip", ErrCompletionConflict, slotID)
		}
		return outcome, nil
	}
	if outcome.State == OutcomeImported || memberState == "published" {
		return FileOutcome{}, fmt.Errorf("%w: member %d is already final", ErrCompletionConflict, slotID)
	}
	outcome, err = AdvanceOutcome(ctx, tx, workID, slotID, OutcomeIgnored, reason, Placement{}, now)
	if err != nil {
		return FileOutcome{}, err
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO series_skip_member (outcome_id, selected_work_id, slot_id, reason, evidence_sha256, created_at)
		VALUES (?, ?, ?, ?, ?, ?)`, outcome.ID, workID, slotID, reason, evidenceSHA, now); err != nil {
		return FileOutcome{}, fmt.Errorf("%w: skip receipt: %v", ErrSeriesSelectionInvalid, err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE series_import_member SET state = 'held', reason = ?, revision = revision + 1, updated_at = ?
		WHERE selected_work_id = ? AND slot_id = ? AND state IN ('pending', 'assigned', 'ambiguous', 'held')`,
		reason, now, workID, slotID); err != nil {
		return FileOutcome{}, err
	}
	return outcome, nil
}

// CommitSeriesSelectedCompletion terminally completes one series selected
// work over its retained series membership. Every retained member must be
// either imported with verified placement whose publication receipt matches
// an attestation for every assigned target, or explicitly skipped with its
// skip receipt and no attestation. Only then does the generic retained
// completion (terminal CAS, queue clear, cleanup handoff) commit.
func CommitSeriesSelectedCompletion(ctx context.Context, tx *sql.Tx, req CompletionRequest) (SeriesCompletionResult, error) {
	if req.WorkID < 1 || req.ExecutionID < 1 || req.Now < 0 {
		return SeriesCompletionResult{}, fmt.Errorf("%w: work, execution, now", ErrCompletionInvalid)
	}
	type member struct{ slotID, titleID int64 }
	var members []member
	rows, err := tx.QueryContext(ctx,
		`SELECT slot_id, title_id FROM series_import_member WHERE selected_work_id = ? ORDER BY ordinal`, req.WorkID)
	if err != nil {
		return SeriesCompletionResult{}, err
	}
	for rows.Next() {
		var m member
		if err := rows.Scan(&m.slotID, &m.titleID); err != nil {
			_ = rows.Close()
			return SeriesCompletionResult{}, err
		}
		members = append(members, m)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return SeriesCompletionResult{}, err
	}
	_ = rows.Close()
	if len(members) == 0 {
		return SeriesCompletionResult{}, fmt.Errorf("%w: work %d has no series members", ErrSeriesSelectionInvalid, req.WorkID)
	}
	titleID := members[0].titleID
	for _, m := range members {
		if m.titleID != titleID {
			return SeriesCompletionResult{}, fmt.Errorf("%w: work %d spans titles", ErrSeriesSelectionInvalid, req.WorkID)
		}
	}
	if err := EnsureOutcomes(ctx, tx, req.WorkID, req.Now); err != nil {
		return SeriesCompletionResult{}, err
	}
	result := SeriesCompletionResult{TitleID: titleID, TotalMembers: int64(len(members))}
	for _, m := range members {
		outcome, err := GetOutcome(ctx, tx, req.WorkID, m.slotID)
		if err != nil {
			return SeriesCompletionResult{}, fmt.Errorf("%w: member %d has no outcome", ErrCompletionConflict, m.slotID)
		}
		switch outcome.State {
		case OutcomeImported:
			if outcome.CheckState != "verified" || outcome.PublicationReceiptID == nil {
				return SeriesCompletionResult{}, fmt.Errorf("%w: member %d lacks verified receipt placement", ErrCompletionConflict, m.slotID)
			}
			var targets, attested int64
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = ? AND slot_id = ?`,
				req.WorkID, m.slotID).Scan(&targets); err != nil {
				return SeriesCompletionResult{}, err
			}
			if targets == 0 {
				return SeriesCompletionResult{}, fmt.Errorf("%w: member %d imported without an assigned target", ErrCompletionConflict, m.slotID)
			}
			// Only attestations naming this outcome's exact receipt and a
			// retained target count; a wrong-member or wrong-receipt
			// attestation leaves targets uncovered and refuses below.
			if err := tx.QueryRowContext(ctx, `
				SELECT COUNT(*) FROM series_member_outcome_attestation a
				JOIN series_member_target t
				  ON t.selected_work_id = a.selected_work_id AND t.slot_id = a.slot_id
				  AND t.episode_id = a.episode_id AND t.required_part_id = a.required_part_id
				WHERE a.outcome_id = ? AND a.publication_receipt_id = ?`,
				outcome.ID, *outcome.PublicationReceiptID).Scan(&attested); err != nil {
				return SeriesCompletionResult{}, err
			}
			if attested != targets {
				return SeriesCompletionResult{}, fmt.Errorf("%w: member %d attests %d of %d targets with its receipt", ErrCompletionConflict, m.slotID, attested, targets)
			}
			result.ImportedMembers++
		case OutcomeIgnored:
			if outcome.Reason == "" {
				return SeriesCompletionResult{}, fmt.Errorf("%w: member %d lacks an authorized skip reason", ErrCompletionConflict, m.slotID)
			}
			var skips, attested int64
			if err := tx.QueryRowContext(ctx, `
				SELECT (SELECT COUNT(*) FROM series_skip_member
				 WHERE outcome_id = ? AND selected_work_id = ? AND slot_id = ? AND reason = ?),
					(SELECT COUNT(*) FROM series_member_outcome_attestation WHERE outcome_id = ?)`,
				outcome.ID, req.WorkID, m.slotID, outcome.Reason, outcome.ID).Scan(&skips, &attested); err != nil {
				return SeriesCompletionResult{}, err
			}
			if skips != 1 {
				return SeriesCompletionResult{}, fmt.Errorf("%w: member %d lacks its skip receipt", ErrCompletionConflict, m.slotID)
			}
			if attested != 0 {
				return SeriesCompletionResult{}, fmt.Errorf("%w: member %d skipped yet attested coverage", ErrCompletionConflict, m.slotID)
			}
			result.SkippedMembers++
		default:
			return SeriesCompletionResult{}, fmt.Errorf("%w: member %d is %s", ErrCompletionConflict, m.slotID, outcome.State)
		}
	}
	generic, err := CommitSelectedCompletion(ctx, tx, req)
	if err != nil {
		return SeriesCompletionResult{}, err
	}
	result.CompletionResult = generic
	if result.RemainingWanted, err = seriesRemainingWanted(ctx, tx, req.WorkID, titleID); err != nil {
		return SeriesCompletionResult{}, err
	}
	return result, nil
}
