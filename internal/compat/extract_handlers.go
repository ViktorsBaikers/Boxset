package compat

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ExtractWireRefusal is the extractor-handoff handler seam while
// HZN-001/HZN-007 are open: no manifest record carries an
// extractor operation, version or DTO and no selected external
// extractor production adapter exists, so dispatch must refuse
// rather than guess or extract in-process. The refusal still
// proves authority first — the presented key is rechecked
// against its current row and intersected with the resolved
// records' required rights before the wire-blocked outcome.
// The HTTP dispatcher stays fail-closed until the manifest and
// the selected extractor settle; this seam is what that
// dispatcher calls. The service-level ExecuteExtractHandoff
// path above is the handoff implementation it will invoke.
func (s *Service) ExtractWireRefusal(ctx context.Context, q *db.Queries, a Authority, records []Record) error {
	current, err := RecheckCompatAuthority(ctx, q, a)
	if err != nil {
		return err
	}
	if !Authorized(current.Rights, records) {
		return ErrCompatForbidden
	}
	return fmt.Errorf("extract wire records %d blocked (HZN-001/HZN-007): %w", len(records), ErrWireBlocked)
}
