package auth

import (
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

func identityStoreFixture(t *testing.T) (*IdentityStore, *Sessions) {
	t.Helper()
	dir := t.TempDir()
	db := openStore(t, dir)
	t.Cleanup(func() { _ = db.Close() })
	setup := NewSetup(db, NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-session-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), Verifier("synthetic-session-setup"), "owner", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	sessions := setup.Sessions()
	store := NewIdentityStore(db, secret.New(db, dir))
	return store, sessions
}

func TestIdentityStoreBindSignInAndUnbind(t *testing.T) {
	store, sessions := identityStoreFixture(t)
	admin, _, _, err := sessions.Login(t.Context(), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	actor := ActorOf(admin)
	cfg := validProviderConfig()
	cfg.ID = 0
	rec, replayed, err := store.CreateProvider(t.Context(), actor, ProviderCreate{RequestID: "req-prov-1", Config: cfg}, authority())
	if err != nil {
		t.Fatal(err)
	}
	if replayed || rec.Config.ID <= 0 || rec.Config.ClientSecret != "" || !rec.CredentialConfigured {
		t.Fatalf("created = %+v replayed=%v", rec, replayed)
	}
	// Replay returns the original acceptance; a changed payload conflicts.
	again, replayed, err := store.CreateProvider(t.Context(), actor, ProviderCreate{RequestID: "req-prov-1", Config: cfg}, authority())
	if err != nil || !replayed || again.Config.ID != rec.Config.ID {
		t.Fatalf("replay = %+v replayed=%v err=%v", again, replayed, err)
	}
	changed := cfg
	changed.DisplayName = "Other"
	if _, _, err := store.CreateProvider(t.Context(), actor, ProviderCreate{RequestID: "req-prov-1", Config: changed}, authority()); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("changed payload = %v, want ErrIdentityConflict", err)
	}
	// The sealed secret round-trips for the RP flow only.
	loaded, found, err := store.LoadProviderConfig(t.Context(), rec.Config.ID)
	if err != nil || !found || loaded.ClientSecret != "shh-secret" {
		t.Fatalf("loaded secret present=%v found=%v err=%v", loaded.ClientSecret != "", found, err)
	}

	claims := VerifiedClaims{Issuer: cfg.Issuer, Subject: "user-1", Groups: []string{"admins"}, ExpiresAt: time.Now().Add(time.Hour)}
	// Unbound refuses before any account or session exists.
	if _, err := store.Resolve(t.Context(), loaded, claims); !errors.Is(err, ErrBindingNotFound) {
		t.Fatalf("unbound resolve = %v, want ErrBindingNotFound", err)
	}
	binding, _, err := store.Bind(t.Context(), actor, ProviderBind{RequestID: "req-bind-1", ProviderID: rec.Config.ID, UserID: admin.User.ID, Subject: "user-1"}, authority())
	if err != nil {
		t.Fatal(err)
	}
	res, err := store.Resolve(t.Context(), loaded, claims)
	if err != nil || res.UserID != admin.User.ID || res.BindingID != binding.ID || res.EffectiveRole != RoleAdmin {
		t.Fatalf("bound resolve = %+v err=%v", res, err)
	}
	// The bound resolution mints a working local session.
	sess, token, err := sessions.LoginBoundUser(t.Context(), res.UserID, res.EffectiveRole, claims.ExpiresAt)
	if err != nil || sess.User.ID != admin.User.ID {
		t.Fatalf("bound login = %+v err=%v", sess, err)
	}
	if _, err := sessions.Authenticate(t.Context(), token); err != nil {
		t.Fatalf("bound token does not authenticate: %v", err)
	}
	// CAS stale configure conflicts; a current one succeeds and keeps the secret.
	if _, _, err := store.ConfigureProvider(t.Context(), actor, rec.Config.ID, ProviderConfigure{RequestID: "req-conf-0", ExpectedRevision: 99, Config: cfg}, authority()); err == nil {
		var conflict *RevisionConflict
		if !errors.As(err, &conflict) {
			t.Fatalf("stale configure = %v, want RevisionConflict", err)
		}
	}
	updated, _, err := store.ConfigureProvider(t.Context(), actor, rec.Config.ID, ProviderConfigure{RequestID: "req-conf-1", ExpectedRevision: rec.Config.Revision, Config: cfg}, authority())
	if err != nil || updated.Config.Revision != rec.Config.Revision+1 || updated.Config.ClientSecret != "" || !updated.CredentialConfigured {
		t.Fatalf("configure = %+v err=%v", updated, err)
	}
	// Unbind disables: sign-in refuses binding_disabled afterwards.
	if _, _, err := store.Unbind(t.Context(), actor, binding.ID, ProviderUnbind{RequestID: "req-unbind-1", ExpectedRevision: binding.Revision}, authority()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve(t.Context(), loaded, claims); !errors.Is(err, ErrBindingDisabled) {
		t.Fatalf("unbound-after-disable resolve = %v, want ErrBindingDisabled", err)
	}
}

func TestIdentityStoreMemberDenied(t *testing.T) {
	store, sessions := identityStoreFixture(t)
	admin, _, _, err := sessions.Login(t.Context(), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.CreateAccount(t.Context(), ActorOf(admin), AccountCreate{RequestID: "req-member-1", Username: "member-one", Password: "synthetic-valid-password", Role: RoleMember}, authority()); err != nil {
		t.Fatal(err)
	}
	member, _, _, err := sessions.Login(t.Context(), "member-one", "synthetic-valid-password")
	if err != nil {
		t.Fatal(err)
	}
	cfg := validProviderConfig()
	cfg.ID = 0
	if _, _, err := store.CreateProvider(t.Context(), ActorOf(member), ProviderCreate{RequestID: "req-prov-member", Config: cfg}, authority()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member create provider = %v, want ErrForbidden", err)
	}
}
