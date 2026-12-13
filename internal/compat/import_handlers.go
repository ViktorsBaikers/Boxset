package compat

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ImportWireRefusal is the manual-import handler seam while
// HZN-001 is open: the manifest carries manualimport records but
// no settled advertised version or import DTO, so dispatch must
// refuse rather than guess. The refusal still proves authority
// first — the presented key is rechecked against its current row
// and intersected with the resolved records' required rights
// before the wire-blocked outcome. The HTTP dispatcher stays
// fail-closed until the manifest settles; this seam is what that
// dispatcher calls. The service-level ExecuteImport path above is
// the import implementation the dispatcher will invoke.
func (s *Service) ImportWireRefusal(ctx context.Context, q *db.Queries, a Authority, records []Record) error {
	current, err := RecheckCompatAuthority(ctx, q, a)
	if err != nil {
		return err
	}
	if !Authorized(current.Rights, records) {
		return ErrCompatForbidden
	}
	return fmt.Errorf("manualimport wire records %d blocked (HZN-001): %w", len(records), ErrWireBlocked)
}
