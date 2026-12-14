package auth

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func validProviderConfig() ProviderConfig {
	return ProviderConfig{
		ID: 3, Revision: 2, Enabled: true, Kind: ProviderKeycloak,
		DisplayName: "Household Keycloak", Issuer: "https://idp.example.test/realms/household",
		ClientID: "boxset", ClientSecret: "shh-secret",
		TokenAuthStyle: TokenAuthClientSecretBasic, GroupSource: GroupSourceUserInfo,
		GroupClaim: "groups", Scopes: []string{"openid", "groups"},
		SigningAlgorithms: []string{SignRS256},
		GroupMap:          []GroupMapping{{Group: "admins", Role: RoleAdmin}, {Group: "family", Role: RoleMember}},
	}
}

func TestProviderConfigValidation(t *testing.T) {
	if err := validProviderConfig().Validate(); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*ProviderConfig)
	}{
		{"unknown kind", func(c *ProviderConfig) { c.Kind = "okta" }},
		{"http issuer", func(c *ProviderConfig) { c.Issuer = "http://idp.example.test" }},
		{"issuer with fragment", func(c *ProviderConfig) { c.Issuer = "https://idp.example.test/#x" }},
		{"missing secret for basic", func(c *ProviderConfig) { c.ClientSecret = "" }},
		{"secret with none style", func(c *ProviderConfig) { c.TokenAuthStyle = TokenAuthNone }},
		{"unknown style", func(c *ProviderConfig) { c.TokenAuthStyle = "client_secret_jwt" }},
		{"group claim with path", func(c *ProviderConfig) { c.GroupClaim = "realm_access.roles" }},
		{"missing openid scope", func(c *ProviderConfig) { c.Scopes = []string{"groups"} }},
		{"duplicate scope", func(c *ProviderConfig) { c.Scopes = []string{"openid", "openid"} }},
		{"hs256 admitted", func(c *ProviderConfig) { c.SigningAlgorithms = []string{"HS256"} }},
		{"duplicate group mapping", func(c *ProviderConfig) {
			c.GroupMap = append(c.GroupMap, GroupMapping{Group: "family", Role: RoleViewer})
		}},
		{"unknown mapped role", func(c *ProviderConfig) { c.GroupMap[0].Role = "owner" }},
		{"empty display name", func(c *ProviderConfig) { c.DisplayName = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validProviderConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("invalid config accepted")
			} else if strings.Contains(err.Error(), "shh-secret") {
				t.Fatalf("error leaks secret: %v", err)
			}
		})
	}
}

func TestMapGroupsAndCeiling(t *testing.T) {
	mappings := []GroupMapping{{Group: "admins", Role: RoleAdmin}, {Group: "family", Role: RoleMember}, {Group: "guests", Role: RoleViewer}}
	cases := []struct {
		groups []string
		state  string
		role   string
	}{
		{[]string{"family"}, "valid", RoleMember},
		{[]string{"family", "family"}, "valid", RoleMember},
		{[]string{"admins", "family"}, "conflict", ""},
		{[]string{"strangers"}, "no_role", ""},
		{nil, "no_role", ""},
		{[]string{"guests"}, "valid", RoleViewer},
	}
	for _, tc := range cases {
		d := MapGroups(tc.groups, mappings)
		if d.State != tc.state || d.Role != tc.role {
			t.Fatalf("MapGroups(%v) = %+v, want %s/%q", tc.groups, d, tc.state, tc.role)
		}
	}
	if got := EffectiveRole(RoleAdmin, RoleViewer); got != RoleViewer {
		t.Fatalf("ceiling admin∩viewer = %q", got)
	}
	if got := EffectiveRole(RoleMember, RoleAdmin); got != RoleMember {
		t.Fatalf("ceiling member∩admin = %q", got)
	}
	if got := EffectiveRole(RoleMember, ""); got != RoleMember {
		t.Fatalf("no mapping = %q", got)
	}
}

func TestResolveSignInExplicitBindingOnly(t *testing.T) {
	cfg := validProviderConfig()
	claims := VerifiedClaims{Issuer: cfg.Issuer, Subject: "user-9", Groups: []string{"family"}}
	admin := User{ID: 11, Username: "owner", Role: RoleAdmin}

	loadCalls := 0
	loadUser := func(id int64) (User, bool) {
		loadCalls++
		if id == admin.ID {
			return admin, true
		}
		return User{}, false
	}
	find := func(issuer, subject string) (Binding, bool) {
		if issuer == cfg.Issuer && subject == "user-9" {
			return Binding{ID: 5, UserID: admin.ID, ProviderID: cfg.ID, Issuer: issuer, Subject: subject, Enabled: true}, true
		}
		return Binding{}, false
	}
	res, err := ResolveSignIn(cfg, claims, find, loadUser)
	if err != nil {
		t.Fatal(err)
	}
	if res.UserID != admin.ID || res.BindingID != 5 || res.EffectiveRole != RoleMember {
		t.Fatalf("resolution = %+v", res)
	}

	// Unbound subject: refused before any account lookup, nothing created.
	before := loadCalls
	unbound := claims
	unbound.Subject = "never-bound"
	if _, err := ResolveSignIn(cfg, unbound, find, loadUser); !errors.Is(err, ErrBindingNotFound) {
		t.Fatalf("unbound err = %v", err)
	}
	if loadCalls != before {
		t.Fatal("unbound sign-in consulted an account (auto-provision path)")
	}

	// Issuer mismatch refuses even with a would-be binding.
	badIss := claims
	badIss.Issuer = "https://other.example.test"
	if _, err := ResolveSignIn(cfg, badIss, find, loadUser); !errors.Is(err, ErrIssuerMismatch) {
		t.Fatalf("issuer err = %v", err)
	}

	// No mapped group: no role, no session.
	noRole := claims
	noRole.Groups = []string{"strangers"}
	if _, err := ResolveSignIn(cfg, noRole, find, loadUser); !errors.Is(err, ErrNoRole) {
		t.Fatalf("no-role err = %v", err)
	}

	// Disabled bound account refuses.
	disabledFind := func(string, string) (Binding, bool) {
		return Binding{ID: 5, UserID: admin.ID, ProviderID: cfg.ID, Issuer: cfg.Issuer, Subject: "user-9", Enabled: true}, true
	}
	disabledLoad := func(int64) (User, bool) { u := admin; u.Disabled = true; return u, true }
	if _, err := ResolveSignIn(cfg, claims, disabledFind, disabledLoad); !errors.Is(err, ErrBoundUserDisabled) {
		t.Fatalf("disabled err = %v", err)
	}

	// Disabled provider refuses before binding lookup.
	off := cfg
	off.Enabled = false
	if _, err := ResolveSignIn(off, claims, find, loadUser); !errors.Is(err, ErrProviderDisabled) {
		t.Fatalf("disabled provider err = %v", err)
	}
}

func TestLoginBoundUserMintsAndCaps(t *testing.T) {
	s := sessionFixture(t, "owner")
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }

	// Fixture owner is the first admin account (id 1).
	sess, token, err := s.LoginBoundUser(t.Context(), 1, RoleAdmin, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if sess.User.Role != RoleAdmin || !sess.ExpiresAt.Equal(now.Add(time.Hour)) {
		t.Fatalf("session = %+v expires %v", sess.User, sess.ExpiresAt)
	}
	if _, err := s.Authenticate(t.Context(), token); err != nil {
		t.Fatalf("minted token does not authenticate: %v", err)
	}

	// A mapped role below the local role fails closed (see shortcut).
	if _, _, err := s.LoginBoundUser(t.Context(), 1, RoleViewer, time.Time{}); !errors.Is(err, ErrCredentialsInvalid) {
		t.Fatalf("downgrade mint err = %v", err)
	}
	// Unknown account and past bound refuse.
	if _, _, err := s.LoginBoundUser(t.Context(), 9999, RoleAdmin, time.Time{}); !errors.Is(err, ErrCredentialsInvalid) {
		t.Fatalf("unknown user err = %v", err)
	}
	if _, _, err := s.LoginBoundUser(t.Context(), 1, RoleAdmin, now.Add(-time.Minute)); !errors.Is(err, ErrCredentialsInvalid) {
		t.Fatalf("past bound err = %v", err)
	}
}

// TestIdentityRelinkObserveWithdrawal proves the retained-row lifecycle:
// unbind fences the federated session and its stream ref but not the same
// account's password session; relink to another account retains the row id
// and fences the old account's federated session; a stale admin view
// conflicts; explicit reactivation reuses the disabled row; a group-map
// change fences the observation minted under the old map. The local role
// of every account is read back unchanged throughout.
func TestIdentityRelinkObserveWithdrawal(t *testing.T) {
	ctx := t.Context()
	store, sessions := identityStoreFixture(t)
	admin, _, _, err := sessions.Login(ctx, "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	actor := ActorOf(admin)
	if _, err := sessions.CreateAccount(ctx, actor, AccountCreate{RequestID: "req-member-1", Username: "member-one", Password: "synthetic-valid-password", Role: RoleMember}, authority()); err != nil {
		t.Fatal(err)
	}
	member, _, _, err := sessions.Login(ctx, "member-one", "synthetic-valid-password")
	if err != nil {
		t.Fatal(err)
	}
	cfg := validProviderConfig()
	cfg.ID = 0
	rec, _, err := store.CreateProvider(ctx, actor, ProviderCreate{RequestID: "req-prov-1", Config: cfg}, authority())
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := store.Bind(ctx, actor, ProviderBind{RequestID: "req-bind-1", ProviderID: rec.Config.ID, UserID: admin.User.ID, Subject: "user-1"}, authority())
	if err != nil {
		t.Fatal(err)
	}
	loaded, found, err := store.LoadProviderConfig(ctx, rec.Config.ID)
	if err != nil || !found {
		t.Fatalf("loaded provider found=%v err=%v", found, err)
	}
	claims := VerifiedClaims{Issuer: cfg.Issuer, Subject: "user-1", Groups: []string{"admins"}, ExpiresAt: time.Now().Add(time.Hour)}
	res, err := store.Resolve(ctx, loaded, claims)
	if err != nil {
		t.Fatal(err)
	}
	_, fedToken, err := sessions.LoginBoundUser(ctx, res.UserID, res.EffectiveRole, claims.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	fed, err := sessions.AuthenticateReadOnly(ctx, fedToken)
	if err != nil || !fed.federated {
		t.Fatalf("federated session = %+v err=%v", fed, err)
	}
	if _, _, err := Revalidate(ctx, store.DB, SessionRef(fed), fed.ExpiresAt.Add(-time.Minute), authority()); err != nil {
		t.Fatalf("revalidate before withdrawal: %v", err)
	}
	obs, err := store.Observe(ctx, binding.ID, 20)
	if err != nil || obs.State != "valid" || obs.LocalRole != RoleAdmin || obs.EffectiveRole != RoleAdmin || obs.Latest == nil || obs.Latest.MappedRole != RoleAdmin {
		t.Fatalf("observe valid = %+v err=%v", obs, err)
	}

	// Unbind fences the federated session and its stream ref, never the
	// same account's password session.
	unbound, _, err := store.Unbind(ctx, actor, binding.ID, ProviderUnbind{RequestID: "req-unbind-1", ExpectedRevision: binding.Revision}, authority())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.AuthenticateReadOnly(ctx, fedToken); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("federated after unbind err = %v, want credential_invalid", err)
	}
	if _, _, err := Revalidate(ctx, store.DB, SessionRef(fed), fed.ExpiresAt.Add(-time.Minute), authority()); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("revalidate after unbind err = %v, want credential_invalid", err)
	}
	if _, _, _, err := sessions.Login(ctx, "owner", "correct horse battery"); err != nil {
		t.Fatalf("password session of same account fenced by unbind: %v", err)
	}
	obs, err = store.Observe(ctx, binding.ID, 20)
	if err != nil || obs.State != "unbound" {
		t.Fatalf("observe unbound = %+v err=%v", obs, err)
	}

	// Explicit reactivation reuses the retained row; replay returns it.
	back, replayed, err := store.Relink(ctx, actor, binding.ID, ProviderRelink{RequestID: "req-react-1", ExpectedRevision: unbound.Revision, UserID: admin.User.ID}, authority())
	if err != nil || !back.Enabled || back.ID != binding.ID || back.Revision != unbound.Revision+1 {
		t.Fatalf("reactivate = %+v replayed=%v err=%v", back, replayed, err)
	}
	again, replayed, err := store.Relink(ctx, actor, binding.ID, ProviderRelink{RequestID: "req-react-1", ExpectedRevision: unbound.Revision, UserID: admin.User.ID}, authority())
	if err != nil || !replayed || again.Revision != back.Revision {
		t.Fatalf("replay = %+v replayed=%v err=%v", again, replayed, err)
	}
	// The reactivated binding's old observation is superseded, not valid.
	obs, err = store.Observe(ctx, binding.ID, 20)
	if err != nil || obs.State != "revoked" {
		t.Fatalf("observe after reactivate = %+v err=%v, want revoked", obs, err)
	}

	// Relink U1->U2 retains the row; the stale expected revision conflicts.
	moved, _, err := store.Relink(ctx, actor, binding.ID, ProviderRelink{RequestID: "req-relink-1", ExpectedRevision: back.Revision, UserID: member.User.ID}, authority())
	if err != nil || moved.ID != binding.ID || moved.UserID != member.User.ID || !moved.Enabled {
		t.Fatalf("relink = %+v err=%v", moved, err)
	}
	var conflict *RevisionConflict
	if _, _, err := store.Relink(ctx, actor, binding.ID, ProviderRelink{RequestID: "req-relink-2", ExpectedRevision: back.Revision, UserID: admin.User.ID}, authority()); !errors.As(err, &conflict) {
		t.Fatalf("stale relink err = %v, want RevisionConflict", err)
	}
	obs, err = store.Observe(ctx, binding.ID, 20)
	if err != nil || obs.LocalRole != RoleMember {
		t.Fatalf("observe relinked = %+v err=%v, want local member ceiling", obs, err)
	}
	// The member account itself keeps its local role (groups never rewrite it).
	memberNow, err := sessions.AuthenticateReadOnly(ctx, mustToken(t, sessions, "member-one", "synthetic-valid-password"))
	if err != nil || memberNow.User.Role != RoleMember {
		t.Fatalf("member role = %+v err=%v", memberNow.User, err)
	}

	// A fresh federated sign-in for the member, then a group-map change
	// fences it: the observation names the old group-map revision.
	res2, err := store.Resolve(ctx, loaded, VerifiedClaims{Issuer: cfg.Issuer, Subject: "user-1", Groups: []string{"family"}, ExpiresAt: claims.ExpiresAt})
	if err != nil {
		t.Fatal(err)
	}
	_, fedToken2, err := sessions.LoginBoundUser(ctx, res2.UserID, res2.EffectiveRole, claims.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.AuthenticateReadOnly(ctx, fedToken2); err != nil {
		t.Fatalf("member federated session refused: %v", err)
	}
	remapped := loaded
	remapped.GroupMap = []GroupMapping{{Group: "admins", Role: RoleAdmin}}
	if _, _, err := store.ConfigureProvider(ctx, actor, rec.Config.ID, ProviderConfigure{RequestID: "req-conf-map", ExpectedRevision: rec.Config.Revision, Config: remapped}, authority()); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.AuthenticateReadOnly(ctx, fedToken2); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("federated after map change err = %v, want credential_invalid", err)
	}
	obs, err = store.Observe(ctx, binding.ID, 20)
	if err != nil || obs.State != "unavailable" {
		t.Fatalf("observe after map change = %+v err=%v, want unavailable", obs, err)
	}
}

func mustToken(t *testing.T, s *Sessions, username, password string) string {
	t.Helper()
	_, token, _, err := s.Login(t.Context(), username, password)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// TestRestorePreservesPinnedUnbind proves a snapshot taken while a binding
// was enabled cannot resurrect it: the pinned copy's disabled row wins at a
// revision above both sides, and a binding the snapshot holds but the
// pinned copy does not is disabled too.
func TestRestorePreservesPinnedUnbind(t *testing.T) {
	ctx := t.Context()
	store, sessions := identityStoreFixture(t)
	admin, _, _, err := sessions.Login(ctx, "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	actor := ActorOf(admin)
	cfg := validProviderConfig()
	cfg.ID = 0
	rec, _, err := store.CreateProvider(ctx, actor, ProviderCreate{RequestID: "req-prov-1", Config: cfg}, authority())
	if err != nil {
		t.Fatal(err)
	}
	binding, _, err := store.Bind(ctx, actor, ProviderBind{RequestID: "req-bind-1", ProviderID: rec.Config.ID, UserID: admin.User.ID, Subject: "user-1"}, authority())
	if err != nil {
		t.Fatal(err)
	}
	snapshotOnly, _, err := store.Bind(ctx, actor, ProviderBind{RequestID: "req-bind-2", ProviderID: rec.Config.ID, UserID: admin.User.ID, Subject: "user-2"}, authority())
	if err != nil {
		t.Fatal(err)
	}
	var row storedb.User
	if err := store.DB.Read(ctx, func(tx *sql.Tx) error {
		users, e := storedb.New(tx).ListUserAuthority(ctx)
		if e != nil {
			return e
		}
		for _, u := range users {
			if u.ID == admin.User.ID {
				row = u
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	installation, err := sessions.Installation(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pinned := install.Authority{
		InstallID: installation,
		Users: []install.AuthorityUser{{
			ID: row.ID, Username: row.Username, UsernameKey: row.UsernameKey,
			PasswordPHC: row.PasswordPhc, Role: row.Role, Disabled: row.Disabled,
			Revision: row.Revision, CreatedAt: row.CreatedAt,
		}},
		IdentityCapable: true,
		Providers: []install.AuthorityProvider{{
			ID: rec.Config.ID, Revision: rec.Config.Revision, Enabled: 1,
			Issuer: cfg.Issuer, GroupMapRevision: 1,
		}},
		Bindings: []install.AuthorityBinding{{
			ID: binding.ID, Revision: binding.Revision + 4, UserID: admin.User.ID,
			SourceKind: "oidc", ProviderID: sql.NullInt64{Int64: rec.Config.ID, Valid: true},
			ProviderConfigRevision: sql.NullInt64{Int64: rec.Config.Revision, Valid: true},
			Issuer:                 cfg.Issuer, Subject: "user-1", Enabled: 0, CreatedAt: binding.CreatedAt.Unix(),
		}},
	}
	if err := ReconcileRestore(ctx, store.DB, pinned, install.Recovery{Epoch: 7}); err != nil {
		t.Fatal(err)
	}
	obs, err := store.Observe(ctx, binding.ID, 20)
	if err != nil || obs.State != "unbound" || obs.Binding.Revision != binding.Revision+5 {
		t.Fatalf("observe after restore = %+v err=%v, want unbound rev %d", obs, err, binding.Revision+5)
	}
	obs2, err := store.Observe(ctx, snapshotOnly.ID, 20)
	if err != nil || obs2.State != "unbound" {
		t.Fatalf("snapshot-only binding after restore = %+v err=%v, want unbound", obs2, err)
	}
}
