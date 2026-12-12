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
