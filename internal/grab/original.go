package grab

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/decision"
)

// retainGrabOriginals seals the original acquisition evidence of one accepted
// grab inside the intent transaction, one record per selected slot. The grab
// owner observed only the retained release binding (key, title, protocol and
// revision); parsed technical fields stay unknown here and are never
// backfilled from the later filename or a probe. A conflicting retained
// original fails the transaction, so an accepted effect never carries a
// rewritten history. The canonical release reference is the retained
// release's key: the same value the decision input carries as its Ref.
func retainGrabOriginals(ctx context.Context, tx *sql.Tx, req Request, release Release, now int64) error {
	for _, slotID := range req.Slots {
		var titleID int64
		if err := tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, slotID).Scan(&titleID); err != nil {
			return fmt.Errorf("grab: retain original for slot %d: %w", slotID, err)
		}
		facts, err := decision.NewOriginalFacts(decision.OriginalInput{
			TitleID:        titleID,
			SlotID:         slotID,
			ReleaseRef:     release.Key,
			Protocol:       string(release.Protocol),
			OriginalTitle:  release.Title,
			PolicyRevision: release.Revision,
			AcceptedAt:     now,
		})
		if err != nil {
			return fmt.Errorf("grab: retain original for slot %d: %w", slotID, err)
		}
		if _, _, err := decision.RetainOriginal(ctx, tx, facts); err != nil {
			return fmt.Errorf("grab: retain original for slot %d: %w", slotID, err)
		}
	}
	return nil
}
