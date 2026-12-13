package compat

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// SpoolScope is the permission-scope component of a spool key for
// one authority: current user, key, role, scope and every revision
// that fences a conditional response. It is hashed into the key;
// the raw string never reaches a filename.
func SpoolScope(a Authority) string {
	return fmt.Sprintf("user:%d:key:%d:role:%s:scope:%s:cred:%d:userrev:%d:perm:%d:identity:%d:epoch:%d:install:%s",
		a.UserID, a.KeyID, a.Role, a.Scope, a.CredentialRevision, a.UserRevision,
		a.PermissionRevision, a.IdentityRevision, a.RestoreEpoch, a.InstallationID)
}

// SpoolWireRefusal is the collection-spool handler seam while
// HZN-001 is open: the finite manifest carries no settled
// collection record (every record is collection:false with no
// advertised version), so dispatch must refuse rather than guess a
// DTO, route or validator. The refusal still proves authority
// first; the spool core itself (internal/compat/spool,
// internal/compat/collection) is the service-level implementation
// the future transport calls, and the production store — whose
// directory must sit outside every backup source — is constructed
// by that wiring slice, not here.
func (s *Service) SpoolWireRefusal(ctx context.Context, q *db.Queries, a Authority, records []Record) error {
	current, err := RecheckCompatAuthority(ctx, q, a)
	if err != nil {
		return err
	}
	if !Authorized(current.Rights, records) {
		return ErrCompatForbidden
	}
	return fmt.Errorf("spool wire records %d blocked (HZN-001): %w", len(records), ErrWireBlocked)
}
