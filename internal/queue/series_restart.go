// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Series restart / changed-selection convergence (original010 contribution):
// a newly accepted series selection over the same title inherits only the
// source work's final members, by exact slot + canonical target + evidence
// identity. Added dest members and unresolved intersection members stay
// pending new work in the dest; source-only members stay retained in the
// source. Nothing here reads file paths, positions or counts as identity,
// and nothing creates a physical, probe or grab effect.
type SeriesConvergence struct {
	FromWorkID  int64
	ToWorkID    int64
	TitleID     int64
	Carried     []int64
	Added       []int64
	RemovedHeld []int64
	Unresolved  []int64
}

type seriesTargetRow struct {
	episodeID, partID, season, number, mappingRev, authRev int64
	evidence                                               string
	titleID                                                int64
}

func seriesTargetsOf(ctx context.Context, tx *sql.Tx, workID, slotID int64) ([]seriesTargetRow, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT episode_id, required_part_id, title_id, season, number, mapping_revision, authority_revision, evidence_sha256
		FROM series_member_target WHERE selected_work_id = ? AND slot_id = ?
		ORDER BY episode_id, required_part_id`, workID, slotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []seriesTargetRow
	for rows.Next() {
		var r seriesTargetRow
		if err := rows.Scan(&r.episodeID, &r.partID, &r.titleID, &r.season, &r.number, &r.mappingRev, &r.authRev, &r.evidence); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ConvergeSeriesSelection carries every final intersection member from the
// source work into the dest work under its exact evidence: imported members
// keep the source operation/receipt, gain dest attestations for the exact
// source targets and one series_selection_carry row per target; skipped
// members keep the source skip reason + receipt evidence in a dest skip
// receipt. Replaying a committed convergence (lost ack, restart) returns
// the same accounting without a second carry, attestation or receipt.
func ConvergeSeriesSelection(ctx context.Context, tx *sql.Tx, fromWorkID, toWorkID int64, evidenceSHA string, now int64) (SeriesConvergence, error) {
	if fromWorkID < 1 || toWorkID < 1 || fromWorkID == toWorkID || !isSHA256(evidenceSHA) || now < 0 {
		return SeriesConvergence{}, fmt.Errorf("%w: convergence identity", ErrSeriesSelectionInvalid)
	}
	from, err := GetSeriesSelectionStatus(ctx, tx, fromWorkID)
	if err != nil {
		return SeriesConvergence{}, err
	}
	to, err := GetSeriesSelectionStatus(ctx, tx, toWorkID)
	if err != nil {
		return SeriesConvergence{}, err
	}
	if from.TitleID != to.TitleID {
		return SeriesConvergence{}, fmt.Errorf("%w: works span titles %d/%d", ErrSeriesSelectionInvalid, from.TitleID, to.TitleID)
	}
	if err := EnsureOutcomes(ctx, tx, fromWorkID, now); err != nil {
		return SeriesConvergence{}, err
	}
	if err := EnsureOutcomes(ctx, tx, toWorkID, now); err != nil {
		return SeriesConvergence{}, err
	}
	fromSlots := make(map[int64]SeriesMemberStatus, len(from.Members))
	for _, m := range from.Members {
		fromSlots[m.SlotID] = m
	}
	toSlots := make(map[int64]bool, len(to.Members))
	conv := SeriesConvergence{FromWorkID: fromWorkID, ToWorkID: toWorkID, TitleID: from.TitleID,
		Carried: []int64{}, Added: []int64{}, RemovedHeld: []int64{}, Unresolved: []int64{}}
	// Removed-held: source-only slots, retained untouched in the source.
	inTo := func(slot int64) bool {
		for _, m := range to.Members {
			if m.SlotID == slot {
				return true
			}
		}
		return false
	}
	for _, m := range from.Members {
		if !inTo(m.SlotID) {
			conv.RemovedHeld = append(conv.RemovedHeld, m.SlotID)
		}
	}
	for _, m := range to.Members {
		toSlots[m.SlotID] = true
		if _, ok := fromSlots[m.SlotID]; !ok {
			conv.Added = append(conv.Added, m.SlotID)
		}
	}

	type pending struct {
		slot   int64
		source FileOutcome
		dest   FileOutcome
	}
	var imported, skipped []pending
	for _, m := range to.Members {
		if _, ok := fromSlots[m.SlotID]; !ok {
			continue
		}
		srcOutcome, err := GetOutcome(ctx, tx, fromWorkID, m.SlotID)
		if err != nil {
			return SeriesConvergence{}, err
		}
		destOutcome, err := GetOutcome(ctx, tx, toWorkID, m.SlotID)
		if err != nil {
			return SeriesConvergence{}, err
		}
		switch srcOutcome.State {
		case OutcomeImported, OutcomeIgnored:
			if srcOutcome.State == OutcomeImported {
				imported = append(imported, pending{m.SlotID, srcOutcome, destOutcome})
			} else {
				skipped = append(skipped, pending{m.SlotID, srcOutcome, destOutcome})
			}
		default:
			if destOutcome.State == OutcomeImported || destOutcome.State == OutcomeIgnored {
				return SeriesConvergence{}, fmt.Errorf("%w: dest member %d final while source unresolved", ErrCompletionConflict, m.SlotID)
			}
			conv.Unresolved = append(conv.Unresolved, m.SlotID)
		}
	}

	// Pre-validate every imported carry before any mutation: exact evidence,
	// verified receipt placement, full source attestation, and dest target
	// identity equal to the source set when the dest already has targets.
	type importPlan struct {
		p       pending
		targets []seriesTargetRow
	}
	var plans []importPlan
	for _, p := range imported {
		if p.source.CheckState != "verified" || p.source.OperationID == nil || p.source.PublicationReceiptID == nil {
			return SeriesConvergence{}, fmt.Errorf("%w: source member %d lacks verified receipt placement", ErrCompletionConflict, p.slot)
		}
		targets, err := seriesTargetsOf(ctx, tx, fromWorkID, p.slot)
		if err != nil {
			return SeriesConvergence{}, err
		}
		if len(targets) == 0 {
			return SeriesConvergence{}, fmt.Errorf("%w: source member %d has no assigned target", ErrCompletionConflict, p.slot)
		}
		// Evidence identity lives in the attestation (the outcome column is
		// an insert-time key): every target must attest this receipt under
		// exactly the carried evidence digest.
		var attested int64
		if err := tx.QueryRowContext(ctx, `
			SELECT COUNT(*) FROM series_member_outcome_attestation a
			JOIN series_member_target t
			  ON t.selected_work_id = a.selected_work_id AND t.slot_id = a.slot_id
			  AND t.episode_id = a.episode_id AND t.required_part_id = a.required_part_id
			WHERE a.outcome_id = ? AND a.publication_receipt_id = ? AND a.evidence_sha256 = ?`,
			p.source.ID, *p.source.PublicationReceiptID, evidenceSHA).Scan(&attested); err != nil {
			return SeriesConvergence{}, err
		}
		if attested != int64(len(targets)) {
			return SeriesConvergence{}, fmt.Errorf("%w: source member %d attests %d of %d targets", ErrCompletionConflict, p.slot, attested, len(targets))
		}
		destTargets, err := seriesTargetsOf(ctx, tx, toWorkID, p.slot)
		if err != nil {
			return SeriesConvergence{}, err
		}
		if len(destTargets) > 0 {
			if len(destTargets) != len(targets) {
				return SeriesConvergence{}, fmt.Errorf("%w: dest member %d target identity changed", ErrCompletionConflict, p.slot)
			}
			for i := range targets {
				if destTargets[i].episodeID != targets[i].episodeID || destTargets[i].partID != targets[i].partID {
					return SeriesConvergence{}, fmt.Errorf("%w: dest member %d target identity changed", ErrCompletionConflict, p.slot)
				}
			}
		}
		switch p.dest.State {
		case OutcomeImported:
			if p.dest.OperationID == nil || *p.dest.OperationID != *p.source.OperationID ||
				p.dest.PublicationReceiptID == nil || *p.dest.PublicationReceiptID != *p.source.PublicationReceiptID ||
				p.dest.CheckState != "verified" {
				return SeriesConvergence{}, fmt.Errorf("%w: dest member %d already imported with other evidence", ErrCompletionConflict, p.slot)
			}
		case OutcomeIgnored:
			return SeriesConvergence{}, fmt.Errorf("%w: dest member %d already skipped", ErrCompletionConflict, p.slot)
		}
		plans = append(plans, importPlan{p, targets})
	}
	type skipPlan struct {
		p            pending
		reason       string
		skipEvidence string
	}
	var skipPlans []skipPlan
	for _, p := range skipped {
		if p.source.Reason == "" {
			return SeriesConvergence{}, fmt.Errorf("%w: source member %d lacks skip reason", ErrCompletionConflict, p.slot)
		}
		var reason, skipEvidence string
		if err := tx.QueryRowContext(ctx,
			`SELECT reason, evidence_sha256 FROM series_skip_member WHERE outcome_id = ? AND selected_work_id = ? AND slot_id = ?`,
			p.source.ID, fromWorkID, p.slot).Scan(&reason, &skipEvidence); err != nil || reason != p.source.Reason || !isSHA256(skipEvidence) {
			return SeriesConvergence{}, fmt.Errorf("%w: source member %d lacks its exact skip receipt", ErrCompletionConflict, p.slot)
		}
		var destAttested int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_outcome_attestation WHERE outcome_id = ?`, p.dest.ID).Scan(&destAttested); err != nil {
			return SeriesConvergence{}, err
		}
		if destAttested != 0 {
			return SeriesConvergence{}, fmt.Errorf("%w: dest member %d skipped yet attested", ErrCompletionConflict, p.slot)
		}
		if p.dest.State == OutcomeImported {
			return SeriesConvergence{}, fmt.Errorf("%w: dest member %d already imported", ErrCompletionConflict, p.slot)
		}
		skipPlans = append(skipPlans, skipPlan{p, reason, skipEvidence})
	}

	carriedSet := map[int64]bool{}
	for _, plan := range plans {
		p := plan.p
		for _, tg := range plan.targets {
			var n int64
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = ? AND slot_id = ? AND episode_id = ? AND required_part_id = ?`,
				toWorkID, p.slot, tg.episodeID, tg.partID).Scan(&n); err != nil {
				return SeriesConvergence{}, err
			}
			if n == 0 {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					toWorkID, p.slot, tg.titleID, tg.episodeID, tg.partID, tg.season, tg.number, tg.mappingRev, tg.authRev, tg.evidence, now); err != nil {
					return SeriesConvergence{}, err
				}
			}
		}
		if _, err := CarrySelectedOutcome(ctx, tx, OutcomeCarry{
			FromWorkID: fromWorkID, FromSlotID: p.slot, ToWorkID: toWorkID, ToSlotID: p.slot,
			Placement: Placement{OperationID: p.source.OperationID, PublicationReceiptID: p.source.PublicationReceiptID,
				EvidenceSHA256: evidenceSHA, CheckState: "verified"},
			Now: now,
		}); err != nil {
			return SeriesConvergence{}, err
		}
		destOutcome, err := GetOutcome(ctx, tx, toWorkID, p.slot)
		if err != nil {
			return SeriesConvergence{}, err
		}
		for _, tg := range plan.targets {
			var receipt sql.NullInt64
			var ev string
			err := tx.QueryRowContext(ctx,
				`SELECT publication_receipt_id, evidence_sha256 FROM series_member_outcome_attestation WHERE outcome_id = ? AND episode_id = ? AND required_part_id = ?`,
				destOutcome.ID, tg.episodeID, tg.partID).Scan(&receipt, &ev)
			if err == nil {
				if !receipt.Valid || receipt.Int64 != *p.source.PublicationReceiptID || ev != evidenceSHA {
					return SeriesConvergence{}, fmt.Errorf("%w: dest member %d attestation differs", ErrCompletionConflict, p.slot)
				}
			} else if errors.Is(err, sql.ErrNoRows) {
				if err := AttestSeriesOutcome(ctx, tx, destOutcome.ID, toWorkID, p.slot, tg.episodeID, tg.partID, p.source.PublicationReceiptID, evidenceSHA, now); err != nil {
					return SeriesConvergence{}, err
				}
			} else {
				return SeriesConvergence{}, err
			}
			var carryEvidence string
			err = tx.QueryRowContext(ctx,
				`SELECT evidence_sha256 FROM series_selection_carry WHERE from_outcome_id = ? AND to_work_id = ? AND to_slot_id = ? AND episode_id = ? AND required_part_id = ?`,
				p.source.ID, toWorkID, p.slot, tg.episodeID, tg.partID).Scan(&carryEvidence)
			if err == nil {
				if carryEvidence != evidenceSHA {
					return SeriesConvergence{}, fmt.Errorf("%w: carry for member %d differs", ErrCompletionConflict, p.slot)
				}
			} else if errors.Is(err, sql.ErrNoRows) {
				if _, err := tx.ExecContext(ctx, `
					INSERT INTO series_selection_carry (from_outcome_id, to_work_id, to_slot_id, title_id, episode_id, required_part_id, evidence_sha256, created_at)
					VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
					p.source.ID, toWorkID, p.slot, tg.titleID, tg.episodeID, tg.partID, evidenceSHA, now); err != nil {
					return SeriesConvergence{}, err
				}
			} else {
				return SeriesConvergence{}, err
			}
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE series_import_member SET state = 'published', reason = '', revision = revision + 1, updated_at = ?
			WHERE selected_work_id = ? AND slot_id = ? AND state IN ('pending', 'assigned', 'ambiguous', 'held')`,
			now, toWorkID, p.slot); err != nil {
			return SeriesConvergence{}, err
		}
		carriedSet[p.slot] = true
	}
	for _, plan := range skipPlans {
		p := plan.p
		if _, err := CarrySelectedOutcome(ctx, tx, OutcomeCarry{
			FromWorkID: fromWorkID, FromSlotID: p.slot, ToWorkID: toWorkID, ToSlotID: p.slot, Now: now,
		}); err != nil {
			return SeriesConvergence{}, err
		}
		destOutcome, err := GetOutcome(ctx, tx, toWorkID, p.slot)
		if err != nil {
			return SeriesConvergence{}, err
		}
		var reason, ev string
		err = tx.QueryRowContext(ctx, `SELECT reason, evidence_sha256 FROM series_skip_member WHERE outcome_id = ?`, destOutcome.ID).Scan(&reason, &ev)
		if err == nil {
			if reason != plan.reason || ev != plan.skipEvidence {
				return SeriesConvergence{}, fmt.Errorf("%w: dest member %d skip receipt differs", ErrCompletionConflict, p.slot)
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO series_skip_member (outcome_id, selected_work_id, slot_id, reason, evidence_sha256, created_at)
				VALUES (?, ?, ?, ?, ?, ?)`, destOutcome.ID, toWorkID, p.slot, plan.reason, plan.skipEvidence, now); err != nil {
				return SeriesConvergence{}, fmt.Errorf("%w: dest skip receipt: %v", ErrSeriesSelectionInvalid, err)
			}
		} else {
			return SeriesConvergence{}, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE series_import_member SET state = 'held', reason = ?, revision = revision + 1, updated_at = ?
			WHERE selected_work_id = ? AND slot_id = ? AND state IN ('pending', 'assigned', 'ambiguous', 'held')`,
			plan.reason, now, toWorkID, p.slot); err != nil {
			return SeriesConvergence{}, err
		}
		carriedSet[p.slot] = true
	}
	// Carried in dest ordinal order, independent of plan grouping.
	for _, m := range to.Members {
		if carriedSet[m.SlotID] {
			conv.Carried = append(conv.Carried, m.SlotID)
		}
	}
	return conv, nil
}
