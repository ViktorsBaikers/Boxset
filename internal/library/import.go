package library

import (
	"context"
	"fmt"
	"strconv"
)

// Canonical per-file import entry points for the compatibility
// adapter (and any other caller that must record a verified file
// against a slot). Both paths record ownership through RecordFile
// only after their provenance checks pass, so a refusal writes no
// file row. Neither path moves, copies, renames or deletes media:
// publication to the library folder is the caller's verified step
// and RecordFile is the durable ownership record of its outcome.

// fileReceiptRef is the deterministic receipt identity of one
// recorded file: its root, canonical relative path and size. A
// replay of the same record yields the same reference.
func fileReceiptRef(rec FileRecord) string {
	return rec.RootKey + "/" + rec.RelativePath + "@" + strconv.FormatInt(rec.SizeBytes, 10)
}

// ImportUntrackedFile records one explicitly untracked file for a
// slot: the caller has previewed and confirmed an import that
// carries no download client and no acquisition. This path invents
// no client identity and creates no acquisition or download_slot
// row; it records file ownership only. Replaying the same record
// is a no-op returning the same receipt.
func (l *Library) ImportUntrackedFile(ctx context.Context, rec FileRecord) (string, error) {
	if err := rec.validate(); err != nil {
		return "", err
	}
	if err := l.RecordFile(ctx, rec); err != nil {
		return "", err
	}
	return fileReceiptRef(rec), nil
}

// ImportTrackedFile records one tracked file for a slot. The
// (clientID, releaseKey) acquisition must already exist and must
// already carry rec.SlotID; provenance is never inferred from a
// name, quality or folder, and a missing or wrong association
// refuses before any file effect. Holding the association through
// verified publication is the caller's duty: this entry point is
// called only once publication is verified, and the returned
// receipt is the durable per-file outcome the caller records.
func (l *Library) ImportTrackedFile(ctx context.Context, clientID, releaseKey string, rec FileRecord) (string, error) {
	if err := rec.validate(); err != nil {
		return "", err
	}
	scope, err := l.Acquisition(ctx, clientID, releaseKey)
	if err != nil {
		return "", fmt.Errorf("tracked import %s/%s: %w", clientID, releaseKey, err)
	}
	if !containsSlot(scope.Slots, rec.SlotID) {
		return "", fmt.Errorf("%w: acquisition %s/%s does not carry slot %d", ErrIdentityConflict, clientID, releaseKey, rec.SlotID)
	}
	if err := l.RecordFile(ctx, rec); err != nil {
		return "", err
	}
	return fileReceiptRef(rec), nil
}
