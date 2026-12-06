package auth

// The provider side of the current-authority contract: a ref is decided by the
// same stored rows the guard read, and re-running the decision returns what the
// guard's own rule grants. A downgrade, disable, sign-out, key revocation, epoch
// change or expiry makes it fail closed; an untouched administrator and the
// direct-peer grant keep their rights.

import (
	"database/sql"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const revalidatePassword = "synthetic-valid-password"

type revalidateFixture struct {
	t        *testing.T
	db       *store.DB
	sessions *Sessions
	keys     *Keys
	now      time.Time
	admin    Session
	viewer   Session
}

func newRevalidateFixture(t *testing.T) *revalidateFixture {
	t.Helper()
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatalf("store: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ensureCurrent(t, db)
	hasher := NewHasher()
	if _, err := CreateUser(ctx, db, hasher, "admin", revalidatePassword, RoleAdmin); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	if _, err := CreateUser(ctx, db, hasher, "viewer", revalidatePassword, RoleAdmin); err != nil {
		t.Fatalf("create viewer: %v", err)
	}
	sessions := NewSetup(db, hasher, dir).Sessions()
	admin, _, _, err := sessions.Login(ctx, "admin", revalidatePassword)
	if err != nil {
		t.Fatalf("login admin: %v", err)
	}
	viewer, _, _, err := sessions.Login(ctx, "viewer", revalidatePassword)
	if err != nil {
		t.Fatalf("login viewer: %v", err)
	}
	return &revalidateFixture{t: t, db: db, sessions: sessions, keys: sessions.Keys(), now: time.Now().UTC(), admin: admin, viewer: viewer}
}

// TestRevalidateCurrentAuthority is the one revalidator's own proof: the rights
// it returns are the guard's decision for the same provenance, and every way a
// grant ends makes it refuse.
func TestRevalidateCurrentAuthority(t *testing.T) {
	ctx := t.Context()
	f := newRevalidateFixture(t)

	sessionPrincipal, expires, err := Revalidate(ctx, f.db, SessionRef(f.admin), f.now, authority())
	if err != nil || !sessionPrincipal.Has(RightAccountsManage) || !sessionPrincipal.Has(RightUsersRead) || !sessionPrincipal.Has(RightStatusRead) {
		t.Fatalf("admin session ref = %+v, %v, want the admin rights", sessionPrincipal, err)
	}
	if !expires.Equal(f.admin.ExpiresAt) {
		t.Fatalf("session expiry = %s, want %s", expires, f.admin.ExpiresAt)
	}

	keyID, token, err := f.keys.Create(ctx, "admin", "test", "read")
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	keySession, err := f.keys.Authenticate(ctx, token)
	if err != nil {
		t.Fatalf("authenticate key: %v", err)
	}
	keyPrincipal, keyExpires, err := Revalidate(ctx, f.db, KeyRef(keySession), f.now, authority())
	if err != nil || !keyPrincipal.Has(RightStatusRead) || !keyPrincipal.Has(RightUsersRead) || keyPrincipal.Has(RightAccountsManage) {
		t.Fatalf("key ref = %+v, %v, want the read scope's rights", keyPrincipal, err)
	}
	if !keyExpires.IsZero() {
		t.Fatalf("key expiry = %s, want none", keyExpires)
	}

	// The direct-peer grant is re-decided from the peer and the configuration the
	// ref kept; a peer only a trusted proxy presents gets no ref at all.
	local := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}
	published := reconcileLocal(t, f.db)
	bypass, ok := BypassRef("127.0.0.1:40000", published)
	if !ok {
		t.Fatal("a direct peer in the bypass list got no ref")
	}
	bypass = bypass.WithEpoch(f.admin.RestoreEpoch)
	bypassPrincipal, bypassExpires, err := Revalidate(ctx, f.db, bypass, f.now, testAuthority{cfg: published})
	if err != nil || !bypassPrincipal.Has(RightAccountsManage) || !bypassExpires.IsZero() {
		t.Fatalf("bypass ref = %+v, %v, want the grant's admin rights", bypassPrincipal, err)
	}
	cfg := bypassTestConfig(local, trusted)
	if _, ok := BypassRef("10.1.2.3:40000", cfg); ok {
		t.Fatal("a trusted-proxy peer minted a direct-peer ref")
	}
	trustedLoopback := bypassTestConfig(local, append(trusted, netip.MustParsePrefix("127.0.0.1/32")))
	if _, ok := BypassRef("127.0.0.1:40000", trustedLoopback); ok {
		t.Fatal("a peer that is also a trusted proxy minted a direct-peer ref")
	}
	// The grant's counting identity is the address, never the ephemeral port: the
	// same peer on a new connection stays one identity, so a per-identity cap
	// cannot be rotated by reconnecting.
	reconnected, ok := BypassRef("127.0.0.1:50001", published)
	if !ok {
		t.Fatal("the same direct peer on another port got no ref")
	}
	if bypass.Identity() != reconnected.Identity() {
		t.Fatalf("the direct-peer identity changed with the port: %q and %q", bypass.Identity(), reconnected.Identity())
	}
	if strings.Contains(bypass.Identity(), ":40000") {
		t.Fatalf("the direct-peer identity carries a port: %q", bypass.Identity())
	}

	// A downgrade the guard would refuse is refused here: the accepted right set
	// no longer matches the current role.
	viewerRef := SessionRef(f.viewer)
	if _, err := UpdateUser(ctx, f.db, f.viewer.User.ID, UserPatch{ExpectedRevision: f.viewer.User.Revision, Role: ptrValue(RoleViewer)}); err != nil {
		t.Fatalf("downgrade: %v", err)
	}
	if _, _, err := Revalidate(ctx, f.db, viewerRef, f.now, authority()); err == nil {
		t.Fatal("a downgraded session stayed current")
	}

	// A disable is refused even for a still-existing row and a still-wide role.
	disabled, token2, _, err := f.sessions.Login(ctx, "viewer", revalidatePassword)
	if err != nil {
		t.Fatalf("re-login viewer: %v", err)
	}
	_ = token2
	disabledRef := SessionRef(disabled)
	if _, err := UpdateUser(ctx, f.db, disabled.User.ID, UserPatch{ExpectedRevision: disabled.User.Revision, Disabled: ptrValue(true)}); err != nil {
		t.Fatalf("disable: %v", err)
	}
	if _, _, err := Revalidate(ctx, f.db, disabledRef, f.now, authority()); err == nil {
		t.Fatal("a disabled session stayed current")
	}

	// Signing out deletes the row.
	loggedOut := SessionRef(f.viewer)
	if err := f.sessions.Logout(ctx, f.viewer); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, _, err := Revalidate(ctx, f.db, loggedOut, f.now, authority()); err == nil {
		t.Fatal("a signed-out session stayed current")
	}

	// Revoking the key deletes its current row, so the same ref is refused.
	keyRef := KeyRef(keySession)
	if err := f.keys.Revoke(ctx, keyID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, _, err := Revalidate(ctx, f.db, keyRef, f.now, authority()); err == nil {
		t.Fatal("a revoked key stayed current")
	}

	// Expiry is decided by the accepted effective expiry, not by the stored
	// row's older value.
	if _, _, err := Revalidate(ctx, f.db, SessionRef(f.admin), f.now.Add(SessionTTL), authority()); err == nil {
		t.Fatal("an expired session stayed current")
	}

	// A restore epoch the credential was not issued under ends it.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE installation SET restore_epoch = restore_epoch + 1`)
		return err
	}); err != nil {
		t.Fatalf("bump epoch: %v", err)
	}
	if _, _, err := Revalidate(ctx, f.db, SessionRef(f.admin), f.now, authority()); err == nil {
		t.Fatal("a credential from another epoch stayed current")
	}
	if _, _, err := Revalidate(ctx, f.db, bypass, f.now, authority()); err == nil {
		t.Fatal("a direct-peer ref from another epoch stayed current")
	}
	// The same grant re-minted under the new epoch is current.
	fresh, _, _, err := f.sessions.Login(ctx, "admin", revalidatePassword)
	if err != nil {
		t.Fatalf("fresh login: %v", err)
	}
	if principal, _, err := Revalidate(ctx, f.db, SessionRef(fresh), f.now, authority()); err != nil || !principal.Has(RightAccountsManage) {
		t.Fatalf("a fresh session after the epoch change = %+v, %v", principal, err)
	}

	// The same grant re-minted under the current epoch is current.
	current, _ := BypassRef("127.0.0.1:40000", published)
	current = current.WithEpoch(fresh.RestoreEpoch)
	if principal, _, err := Revalidate(ctx, f.db, current, f.now, testAuthority{cfg: published}); err != nil || !principal.Has(RightAccountsManage) {
		t.Fatalf("the direct-peer grant under the current epoch = %+v, %v", principal, err)
	}

	// Setup being open grants no direct-peer identity: the one-time setup
	// credential is the only authority an installation without a user has.
	open := t.TempDir()
	openDB, err := store.Open(ctx, filepath.Join(open, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = openDB.Close() }()
	ensureCurrent(t, openDB)
	openPublished := reconcileLocal(t, openDB)
	setup := NewSetup(openDB, NewHasher(), open)
	if _, err := setup.Arm(ctx, ""); err != nil {
		t.Fatalf("arm setup: %v", err)
	}
	epoch, err := setup.Sessions().Epoch(ctx)
	if err != nil {
		t.Fatalf("epoch: %v", err)
	}
	openRef, _ := BypassRef("127.0.0.1:40000", openPublished)
	if _, _, err := Revalidate(ctx, openDB, openRef.WithEpoch(epoch), f.now, testAuthority{cfg: openPublished}); err == nil {
		t.Fatal("an installation with setup open accepted the direct-peer grant")
	}
}

// TestRevalidateRefusesOneMissingAcceptedRight proves the collapsed single
// decision still fails closed when the current role drops only one right of the
// accepted set while the others remain: a cookie session minted as Admin, then
// downgraded to a role that still holds the rest, is refused.
func TestRevalidateRefusesOneMissingAcceptedRight(t *testing.T) {
	ctx := t.Context()
	f := newRevalidateFixture(t)
	ref := SessionRef(f.admin)
	// The guard accepted a three-right subset; the current role must still hold
	// all of them for the stream to continue. The dropped right sorts between
	// the two it keeps, so a check of only the first or last right cannot pass.
	ref.rights = rightsKey([]string{RightLibraryRead, RightRequestsApprove, RightStatusRead})
	if principal, _, err := Revalidate(ctx, f.db, ref, f.now, authority()); err != nil || !principal.Has(RightStatusRead) {
		t.Fatalf("current admin subset = %+v, %v", principal, err)
	}
	if _, err := UpdateUser(ctx, f.db, f.admin.User.ID, UserPatch{ExpectedRevision: f.admin.User.Revision, Role: ptrValue(RoleMember)}); err != nil {
		t.Fatalf("downgrade: %v", err)
	}
	if _, _, err := Revalidate(ctx, f.db, ref, f.now, authority()); err == nil {
		t.Fatal("a session missing one accepted right stayed current")
	}
}

// bypassTestConfig is one published direct-peer configuration with the
// revisions and digest the Recheck snapshot comparison needs.
func bypassTestConfig(local, trusted []netip.Prefix) BypassConfig {
	return BypassConfig{
		LocalBypass: local, TrustedProxies: trusted, Revision: 1,
		ValidatedConfigDigest: strings.Repeat("0", 64), PermissionRevision: 1, IdentityConfigRevision: 1,
	}
}

// reconcileLocal publishes the direct-peer configuration the fixture's own row
// holds, so a ref minted from it is the current one the row names.
func reconcileLocal(t *testing.T, db *store.DB) BypassConfig {
	t.Helper()
	var published BypassConfig
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		published, err = ReconcileCurrentConfiguration(t.Context(), tx, BypassConfig{LocalBypass: []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return published
}

// TestCredentialAndBypassRevisionStaySeparate keeps the two current sources
// apart: a configuration change advances the bypass revision and the published
// digest, while the credential's own revision is still what the rechecked exact
// authority and permission key report.
func TestRevalidateCredentialAndBypassRevision(t *testing.T) {
	ctx := t.Context()
	f := newRevalidateFixture(t)
	local := []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32")}
	var published BypassConfig
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		published, err = ReconcileCurrentConfiguration(ctx, tx, BypassConfig{LocalBypass: local})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if published.Revision != 2 || published.PermissionRevision != 1 || published.IdentityConfigRevision != 1 {
		t.Fatalf("published config = %+v, want only the bypass component advanced", published)
	}
	current := testAuthority{cfg: published}

	principal, _, err := Revalidate(ctx, f.db, SessionRef(f.admin), f.now, current)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := principal.ExactAuthority().CredentialRevision, "1"; got != want {
		t.Fatalf("session exact credentialRevision = %q, want the session's own %q", got, want)
	}
	if principal.Key() == "" || principal.ExactAuthority().PermissionKey != principal.Key() {
		t.Fatal("the rechecked principal did not carry the key it hashed")
	}

	bypass, ok := BypassRef("127.0.0.1:40000", published)
	if !ok {
		t.Fatal("the eligible direct peer got no ref")
	}
	bypassPrincipal, _, err := Revalidate(ctx, f.db, bypass.WithEpoch(f.admin.RestoreEpoch), f.now, current)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bypassPrincipal.ExactAuthority().CredentialRevision, "2"; got != want {
		t.Fatalf("bypass exact credentialRevision = %q, want the bypass revision %q", got, want)
	}
	if bypassPrincipal.ExactAuthority().PermissionKey != bypassPrincipal.Key() {
		t.Fatal("bypass exact authority did not carry the key it hashed")
	}
}

// TestRevalidateRefusesChangedBypassConfiguration ends a stream's grant when the
// published configuration changes under it, even while the peer's old prefix is
// still the one the ref kept.
func TestRevalidateRefusesChangedBypassConfiguration(t *testing.T) {
	ctx := t.Context()
	f := newRevalidateFixture(t)
	cfg := reconcileLocal(t, f.db)
	bypass, ok := BypassRef("127.0.0.1:40000", cfg)
	if !ok {
		t.Fatal("the eligible direct peer got no ref")
	}
	bypass = bypass.WithEpoch(f.admin.RestoreEpoch)
	if _, _, err := Revalidate(ctx, f.db, bypass, f.now, testAuthority{cfg: cfg}); err != nil {
		t.Fatalf("current configuration = %v", err)
	}

	narrowed := cfg
	narrowed.AllowedHosts = []string{"narrowed.example"}
	narrowed.Revision = 2
	narrowed.ValidatedConfigDigest = strings.Repeat("1", 64)
	if _, _, err := Revalidate(ctx, f.db, bypass, f.now, testAuthority{cfg: narrowed}); err == nil {
		t.Fatal("a changed bypass configuration stayed current")
	}

	removed := cfg
	removed.Revision = 2
	removed.ValidatedConfigDigest = strings.Repeat("2", 64)
	if _, _, err := Revalidate(ctx, f.db, bypass, f.now, testAuthority{cfg: removed}); err == nil {
		t.Fatal("a removed bypass configuration stayed current")
	}
}

// TestRevalidateClampsExactAuthority mints the returned exact authority from
// the accepted rights: a scope widened after the guard cannot make the stream's
// permission key a superset of what it was granted.
func TestRevalidateClampsExactAuthority(t *testing.T) {
	ctx := t.Context()
	f := newRevalidateFixture(t)
	if _, token, err := f.keys.Create(ctx, "admin", "test", "read"); err != nil {
		t.Fatal(err)
	} else if keySession, err := f.keys.Authenticate(ctx, token); err != nil {
		t.Fatal(err)
	} else {
		ref := KeyRef(keySession)
		baseline, _, err := Revalidate(ctx, f.db, ref, f.now, authority())
		if err != nil {
			t.Fatal(err)
		}
		if baseline.Has(RightAccountsManage) || baseline.Key() == "" {
			t.Fatalf("read-scope baseline = %+v, want the read rights and a key", baseline)
		}

		// The same key's scope widens while its user and own revision stay put.
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE api_key SET scope='admin'")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		widened, _, err := Revalidate(ctx, f.db, ref, f.now, authority())
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(widened.Rights, baseline.Rights) || widened.Has(RightAccountsManage) {
			t.Fatalf("widened rights = %v, want the accepted %v", widened.Rights, baseline.Rights)
		}
		if widened.Key() != baseline.Key() {
			t.Fatalf("widened permission key = %q, want the accepted %q", widened.Key(), baseline.Key())
		}
		if widened.ExactAuthority().PermissionKey != widened.Key() {
			t.Fatal("the re-minted exact authority did not carry the clamped key")
		}
	}
}

func ptrValue[T any](v T) *T { return &v }
