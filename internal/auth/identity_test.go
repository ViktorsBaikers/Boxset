package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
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
