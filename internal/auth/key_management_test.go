package auth

import (
	"errors"
	"strings"
	"testing"
)

// TestKeyMetadataManagement proves the terminal-issued key lifecycle under
// current authority: an admin lists masked metadata, renames and rescopes
// under revision CAS, and revokes; scopes never promote the owner's role,
// and no weaker credential manages keys.
func TestKeyMetadataManagement(t *testing.T) {
	s := sessionFixture(t, "owner")
	admin, _, _, err := s.Login(t.Context(), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	adminActor := ActorOf(admin)
	keys := s.Keys()

	id, token, err := keys.Create(t.Context(), "owner", "automation", "read")
	if err != nil {
		t.Fatal(err)
	}
	if len(token) != 47 || !strings.HasPrefix(token, "bxk_") {
		t.Fatalf("factory token shape = %q", token)
	}

	items, err := keys.ListMetadata(t.Context(), adminActor, authority(), KeyQuery{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("metadata items = %d, want 1", len(items))
	}
	m := items[0]
	if m.ID != id || m.Name != "automation" || m.Scope != "read" || m.Revision != 1 {
		t.Fatalf("metadata = %+v", m)
	}
	if !m.RightsHas(RightLibraryRead) || m.RightsHas(RightLibraryManage) {
		t.Fatalf("read-scope rights = %v", m.Rights)
	}

	// A write-scope key of the same admin lacks keys:manage and is refused
	// inside the transaction, not only at the route.
	_, writeToken, err := keys.Create(t.Context(), "owner", "writer", "write")
	if err != nil {
		t.Fatal(err)
	}
	writeSession, err := keys.Authenticate(t.Context(), writeToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.ListMetadata(t.Context(), ActorOf(writeSession), authority(), KeyQuery{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("write-scope list = %v, want ErrForbidden", err)
	}

	// An indexer-admin key manages providers only, never keys.
	_, ixToken, err := keys.Create(t.Context(), "owner", "indexers", "indexer-admin")
	if err != nil {
		t.Fatal(err)
	}
	ixSession, err := keys.Authenticate(t.Context(), ixToken)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := keys.UpdateMetadata(t.Context(), ActorOf(ixSession), id, KeyPatch{ExpectedRevision: 1, Scope: new("admin")}, authority()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("indexer-admin rescope = %v, want ErrForbidden", err)
	}

	// Stale revision conflicts and reports the current revision.
	name := "renamed"
	if _, err := keys.UpdateMetadata(t.Context(), adminActor, id, KeyPatch{ExpectedRevision: 9, Name: &name}, authority()); err == nil {
		t.Fatal("stale patch accepted")
	} else {
		var conflict *RevisionConflict
		if !errors.As(err, &conflict) || conflict.CurrentRevision != 1 {
			t.Fatalf("stale patch err = %v", err)
		}
	}

	// Rename + rescope to write: effective rights follow role ∩ scope, so
	// library writes appear but account administration never does.
	scope := "write"
	patched, err := keys.UpdateMetadata(t.Context(), adminActor, id, KeyPatch{ExpectedRevision: 1, Name: &name, Scope: &scope}, authority())
	if err != nil {
		t.Fatal(err)
	}
	if patched.Name != "renamed" || patched.Scope != "write" || patched.Revision != 2 {
		t.Fatalf("patched = %+v", patched)
	}
	if !patched.RightsHas(RightLibraryManage) || patched.RightsHas(RightAccountsManage) || patched.RightsHas(RightKeysManage) {
		t.Fatalf("write-scope rights = %v", patched.Rights)
	}
	after, err := keys.Authenticate(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	if !after.Has(RightLibraryManage) || after.Has(RightKeysManage) {
		t.Fatalf("rescoped key rights = %v", after.Rights)
	}

	// Unknown key and invalid scope are typed refusals.
	if _, err := keys.UpdateMetadata(t.Context(), adminActor, 9999, KeyPatch{ExpectedRevision: 1, Name: &name}, authority()); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("missing patch = %v, want ErrKeyNotFound", err)
	}
	bad := "root"
	if _, err := keys.UpdateMetadata(t.Context(), adminActor, id, KeyPatch{ExpectedRevision: 2, Scope: &bad}, authority()); !errors.Is(err, ErrKeyInput) {
		t.Fatalf("bad scope = %v, want ErrKeyInput", err)
	}

	// Revoke under CAS: the token dies at once and a replay reports the
	// key gone rather than reviving it.
	revoked, err := keys.RevokeAuthorized(t.Context(), adminActor, id, KeyRevoke{ExpectedRevision: 2, RequestID: "req-1"}, authority())
	if err != nil {
		t.Fatal(err)
	}
	if revoked.ID != id || revoked.Rights != nil {
		t.Fatalf("revoked = %+v", revoked)
	}
	if _, err := keys.Authenticate(t.Context(), token); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("revoked token = %v, want ErrKeyInvalid", err)
	}
	if _, err := keys.RevokeAuthorized(t.Context(), adminActor, id, KeyRevoke{ExpectedRevision: 2, RequestID: "req-1"}, authority()); !errors.Is(err, ErrKeyNotFound) {
		t.Fatalf("revoke replay = %v, want ErrKeyNotFound", err)
	}
}

func (m KeyMetadata) RightsHas(right string) bool {
	for _, r := range m.Rights {
		if r == right {
			return true
		}
	}
	return false
}
