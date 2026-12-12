package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// VersionPatchItem addresses one slot's patch inside a bulk/browse request.
// The patch carries its own request id, expected revision and fields.
type VersionPatchItem struct {
	SlotID SlotID       `json:"slotId"`
	Patch  VersionPatch `json:"patch"`
}

// PatchVersions applies explicit version patches as one bounded bulk unit.
// Every item is validated first - current revision CAS, profile existence
// and the retirement guard - so an ordinary unmonitor or scope reduction
// anywhere in the batch rejects the whole batch before any mutation. A
// refused batch changes no slot.
func (l *Library) PatchVersions(ctx context.Context, items []VersionPatchItem) ([]VersionSummary, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("%w: patch changes no field", ErrPatchEmpty)
	}
	if len(items) > 500 {
		return nil, invalid("items", "must have at most 500 entries")
	}
	seen := make(map[SlotID]bool, len(items))
	for _, it := range items {
		if it.SlotID <= 0 {
			return nil, invalid("slot_id", "must be positive")
		}
		if seen[it.SlotID] {
			return nil, invalid("items", "a slot may appear only once")
		}
		seen[it.SlotID] = true
		if err := checkRequestID(it.Patch.RequestID); err != nil {
			return nil, err
		}
		if it.Patch.ExpectedRevision <= 0 {
			return nil, invalid("expected_revision", "must be positive")
		}
		if it.Patch.empty() {
			return nil, fmt.Errorf("%w: patch changes no field", ErrPatchEmpty)
		}
	}
	var out []VersionSummary
	err := l.db.Write(ctx, func(tx *sql.Tx) error {
		if err := l.authorize(ctx, tx); err != nil {
			return err
		}
		// Validate every item against current state before mutating any.
		for _, it := range items {
			r, err := loadSlotPolicy(ctx, tx, it.SlotID)
			if err != nil {
				return err
			}
			if r.policy.Revision != it.Patch.ExpectedRevision {
				return fmt.Errorf("%w: slot %d is at revision %d", ErrRevisionConflict, int64(it.SlotID), r.policy.Revision)
			}
			if err := retirementGuard(r.policy, it.Patch); err != nil {
				return err
			}
			if err := validatePatchFields(ctx, tx, r, it.Patch, true); err != nil {
				return err
			}
		}
		for _, it := range items {
			sum, _, _, err := l.patchVersionTx(ctx, tx, it.SlotID, it.Patch, true)
			if err != nil {
				if errors.Is(err, ErrRetirementRequired) || errors.Is(err, ErrRevisionConflict) {
					return err
				}
				return err
			}
			out = append(out, sum)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
