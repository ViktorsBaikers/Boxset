package auth

import (
	"errors"
	"net/http"
	"net/netip"
	"testing"
	"time"
)

func validForwardConfig() ForwardConfig {
	return ForwardConfig{
		Enabled: true, Issuer: "https://auth.example.test",
		TrustedPeers:   []string{"127.0.0.1/32"},
		SubjectHeader:  "X-Forwarded-User",
		GroupsHeader:   "X-Forwarded-Groups",
		GroupsEncoding: "json_array",
		GroupMap:       []GroupMapping{{Group: "admins", Role: RoleAdmin}, {Group: "family", Role: RoleMember}},
	}
}

func TestForwardConfigValidation(t *testing.T) {
	if err := validForwardConfig().Validate(); err != nil {
		t.Fatalf("valid config refused: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*ForwardConfig)
	}{
		{"non-canonical peer", func(c *ForwardConfig) { c.TrustedPeers = []string{"127.0.0.1/8"} }},
		{"duplicate peer", func(c *ForwardConfig) { c.TrustedPeers = []string{"127.0.0.1/32", "127.0.0.1/32"} }},
		{"no peers", func(c *ForwardConfig) { c.TrustedPeers = nil }},
		{"header with space", func(c *ForwardConfig) { c.SubjectHeader = "X Forwarded User" }},
		{"same header twice", func(c *ForwardConfig) { c.GroupsHeader = "x-forwarded-user" }},
		{"bad encoding", func(c *ForwardConfig) { c.GroupsEncoding = "csv" }},
		{"issuer with space", func(c *ForwardConfig) { c.Issuer = "https://auth.example.test x" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := validForwardConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil || err.Error() != "forward_config_invalid" {
				t.Fatalf("validate = %v, want forward_config_invalid", err)
			}
		})
	}
}

func TestForwardConfigureBindAndAuthenticate(t *testing.T) {
	store, sessions := identityStoreFixture(t)
	ctx := t.Context()
	admin, _, _, err := sessions.Login(ctx, "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	actor := ActorOf(admin)

	// Absent read: no fabricated config.
	if _, found, err := store.GetForwardConfig(ctx); err != nil || found {
		t.Fatalf("absent read found=%v err=%v", found, err)
	}
	// Binding before any config refuses.
	if _, _, err := store.BindForward(ctx, actor, ForwardBind{RequestID: "req-fbind-0", UserID: admin.User.ID, Subject: "alice"}, authority()); err == nil || err.Error() != "forward_config_invalid" {
		t.Fatalf("bind before config = %v", err)
	}

	cfg := validForwardConfig()
	saved, replayed, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-1", Config: cfg}, authority())
	if err != nil || replayed || saved.ID != 1 || saved.Revision != 1 || saved.GroupMapRevision != 1 {
		t.Fatalf("first save = %+v replayed=%v err=%v", saved, replayed, err)
	}
	// Zero OIDC provider rows are supported end to end.
	providers, err := store.ListProviders(ctx)
	if err != nil || len(providers) != 0 {
		t.Fatalf("providers = %v err=%v, want zero rows", providers, err)
	}
	// Replay returns the original acceptance without a new revision.
	again, replayed, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-1", Config: cfg}, authority())
	if err != nil || !replayed || again.Revision != 1 {
		t.Fatalf("replay = %+v replayed=%v err=%v", again, replayed, err)
	}
	// A competing first save conflicts and never overwrites the winner.
	other := cfg
	other.Issuer = "https://other.example.test"
	var conflict *RevisionConflict
	if _, _, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-2", Config: other}, authority()); !errors.As(err, &conflict) {
		t.Fatalf("competing first save = %v, want revision conflict", err)
	}
	if got, found, _ := store.GetForwardConfig(ctx); !found || got.Issuer != cfg.Issuer {
		t.Fatalf("winner overwritten: %+v", got)
	}
	// Stale CAS conflicts; current CAS advances once and bumps the map revision.
	if _, _, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-3", ExpectedRevision: 9, Config: cfg}, authority()); !errors.As(err, &conflict) {
		t.Fatalf("stale CAS = %v, want revision conflict", err)
	}
	changed := cfg
	changed.GroupMap = []GroupMapping{{Group: "admins", Role: RoleAdmin}, {Group: "family", Role: RoleViewer}}
	updated, _, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-4", ExpectedRevision: 1, Config: changed}, authority())
	if err != nil || updated.Revision != 2 || updated.GroupMapRevision != 2 {
		t.Fatalf("CAS = %+v err=%v", updated, err)
	}
	// Restore the member mapping for the authentication cases below.
	if _, _, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-5", ExpectedRevision: 2, Config: cfg}, authority()); err != nil {
		t.Fatal(err)
	}

	binding, _, err := store.BindForward(ctx, actor, ForwardBind{RequestID: "req-fbind-1", UserID: admin.User.ID, Subject: "alice"}, authority())
	if err != nil || binding.SourceKind != "forward" || binding.ProviderID != 0 || binding.ForwardConfigID != 1 {
		t.Fatalf("binding = %+v err=%v", binding, err)
	}

	trusted := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	headers := func(subject string, groups string) http.Header {
		h := http.Header{}
		h.Set("X-Forwarded-User", subject)
		h.Set("X-Forwarded-Groups", groups)
		return h
	}
	// Valid control: trusted proxy peer, configured peer equal, family maps
	// to member under the admin local ceiling.
	sess, ref, handled, err := store.AuthenticateForward(ctx, "127.0.0.1:5100", trusted, headers("alice", `["family"]`))
	if err != nil || !handled || sess.Credential != CredentialForward || sess.User.ID != admin.User.ID {
		t.Fatalf("valid = %+v handled=%v err=%v", sess, handled, err)
	}
	if sess.Has(RightIdentityManage) || !sess.Has(RightLibraryRead) {
		t.Fatalf("mapped rights = %v, want member set", sess.Rights)
	}
	if !ref.Valid() || ref.Credential() != CredentialForward {
		t.Fatalf("ref valid=%v credential=%q", ref.Valid(), ref.Credential())
	}
	if !sess.ExpiresAt.After(time.Now()) || time.Until(sess.ExpiresAt) > ForwardLease {
		t.Fatalf("lease expires %v", sess.ExpiresAt)
	}
	// The ref revalidates inside the lease, then a config withdrawal fences it.
	if _, _, err := Revalidate(ctx, store.DB, ref, time.Now(), authority()); err != nil {
		t.Fatalf("revalidate inside lease: %v", err)
	}

	// Untrusted peer: headers ignored entirely, never terminal.
	if _, _, handled, err := store.AuthenticateForward(ctx, "10.0.0.9:5100", trusted, headers("alice", `["family"]`)); handled || err != nil {
		t.Fatalf("untrusted peer handled=%v err=%v", handled, err)
	}
	// Trusted proxy range but peer not in the configured forward peers.
	if _, _, handled, err := store.AuthenticateForward(ctx, "127.0.0.2:5100", trusted, headers("alice", `["family"]`)); handled || err != nil {
		t.Fatalf("unconfigured peer handled=%v err=%v", handled, err)
	}
	// No identity headers from a trusted peer: fall through, no grant.
	if _, _, handled, err := store.AuthenticateForward(ctx, "127.0.0.1:5100", trusted, http.Header{}); handled || err != nil {
		t.Fatalf("no headers handled=%v err=%v", handled, err)
	}
	terminal := func(name string, h http.Header) {
		t.Run(name, func(t *testing.T) {
			_, _, handled, err := store.AuthenticateForward(ctx, "127.0.0.1:5100", trusted, h)
			if !handled || !errors.Is(err, ErrSessionInvalid) {
				t.Fatalf("handled=%v err=%v, want terminal credential_invalid", handled, err)
			}
		})
	}
	dup := headers("alice", `["family"]`)
	dup.Add("X-Forwarded-User", "mallory")
	terminal("duplicate subject header", dup)
	terminal("comma subject", headers("alice,bob", `["family"]`))
	terminal("groups not json", headers("alice", "family"))
	terminal("groups folded", headers("alice", `["family"],admins`))
	terminal("unmapped group", headers("alice", `["strangers"]`))
	terminal("empty groups", headers("alice", `[]`))
	terminal("unbound subject", headers("mallory", `["family"]`))

	// Config CAS withdrawal fences the earlier ref at its next frame.
	current, found, err := store.GetForwardConfig(ctx)
	if err != nil || !found {
		t.Fatal(err)
	}
	off := current
	off.Enabled = false
	if _, _, err := store.ConfigureForward(ctx, actor, ForwardConfigure{RequestID: "req-fwd-off", ExpectedRevision: current.Revision, Config: off}, authority()); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Revalidate(ctx, store.DB, ref, time.Now(), authority()); !errors.Is(err, ErrSessionInvalid) {
		t.Fatalf("revalidate after withdrawal = %v, want credential_invalid", err)
	}
	if _, _, handled, _ := store.AuthenticateForward(ctx, "127.0.0.1:5100", trusted, headers("alice", `["family"]`)); handled {
		t.Fatal("disabled config still handled forward identity")
	}
}

func TestForwardConfigureMemberDenied(t *testing.T) {
	store, sessions := identityStoreFixture(t)
	ctx := t.Context()
	admin, _, _, err := sessions.Login(ctx, "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.CreateAccount(ctx, ActorOf(admin), AccountCreate{RequestID: "req-fmember-1", Username: "member-fwd", Password: "synthetic-valid-password", Role: RoleMember}, authority()); err != nil {
		t.Fatal(err)
	}
	member, _, _, err := sessions.Login(ctx, "member-fwd", "synthetic-valid-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.ConfigureForward(ctx, ActorOf(member), ForwardConfigure{RequestID: "req-fwd-member", Config: validForwardConfig()}, authority()); !errors.Is(err, ErrForbidden) {
		t.Fatalf("member configure = %v, want ErrForbidden", err)
	}
}
