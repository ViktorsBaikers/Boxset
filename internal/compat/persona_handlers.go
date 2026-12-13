package compat

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// PersonaWireRefusal is the persona handler seam while HZN-001 is
// open: no manifest record carries a settled advertised version or
// a persona title DTO, so dispatch must refuse rather than guess.
// The refusal still proves authority first — the presented key is
// rechecked against its current row (revocation, disable, role)
// and intersected with the resolved records' required rights
// before the wire-blocked outcome. A revoked or under-righted
// caller gets its auth refusal, never the wire one. The HTTP
// dispatcher stays the server's fail-closed 503 until the
// manifest settles; this seam is what that dispatcher calls.
func (s *Service) PersonaWireRefusal(ctx context.Context, q *db.Queries, a Authority, records []Record) error {
	current, err := RecheckCompatAuthority(ctx, q, a)
	if err != nil {
		return err
	}
	if !Authorized(current.Rights, records) {
		return ErrCompatForbidden
	}
	return fmt.Errorf("persona wire records %d blocked (HZN-001): %w", len(records), ErrWireBlocked)
}
