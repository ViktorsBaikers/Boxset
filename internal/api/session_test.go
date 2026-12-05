package api

import (
	"context"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// TestProfileSessionPermissionKey requires the session response to carry the
// current auth-produced identity and key. The session route never rebuilds the
// key from a rounded user id. The stream hello's half of the same parity is
// proved by TestProfileSessionHelloParity in internal/server.
func TestProfileSessionPermissionKey(t *testing.T) {
	base := auth.Session{
		User:                   auth.User{ID: 9007199254740992, Username: "admin", Role: auth.RoleAdmin, Revision: 1},
		Rights:                 []string{auth.RightStatusRead, auth.RightLibraryRead},
		Credential:             "cookie",
		RestoreEpoch:           1,
		InstallationID:         "123456abcdef",
		CredentialRevision:     1,
		UserRevision:           1,
		PermissionRevision:     1,
		IdentityConfigRevision: 1,
	}
	principal, err := auth.SessionPrincipal(base)
	if err != nil {
		t.Fatal(err)
	}
	ctx := auth.WithSession(auth.WithPrincipal(context.Background(), principal), base)
	h := &handlers{svc: fakeService{}}
	out, err := h.session(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if out.Body.PermissionKey == "" || out.Body.PermissionKey != principal.Key() {
		t.Fatalf("session key = %q, want principal key %q", out.Body.PermissionKey, principal.Key())
	}
	if out.Body.ExactAuthority == nil {
		t.Fatal("session omitted the exact authority")
	}
	want := principal.ExactAuthority()
	if *out.Body.ExactAuthority != want || out.Body.ExactAuthority.PermissionKey != out.Body.PermissionKey {
		t.Fatalf("session exact authority = %+v, want the same auth-produced %+v", *out.Body.ExactAuthority, want)
	}
	if got := out.Body.ExactAuthority.CredentialRevision; got != "1" {
		t.Fatalf("session credential revision = %q, want the session's own revision", got)
	}
	if out.Body.ExactAuthority.Subject.UserID != "9007199254740992" {
		t.Fatalf("subject userId = %q, want the full int64 decimal", out.Body.ExactAuthority.Subject.UserID)
	}

	adjacent := base
	adjacent.User.ID = 9007199254740993
	other, err := auth.SessionPrincipal(adjacent)
	if err != nil {
		t.Fatal(err)
	}
	if other.Key() == principal.Key() {
		t.Fatal("adjacent full int64 users share a permission key")
	}
}
