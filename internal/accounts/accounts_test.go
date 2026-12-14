package accounts_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/accounts"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

type fixtures struct {
	Device         json.RawMessage `json:"device"`
	Token          json.RawMessage `json:"token"`
	Refresh        json.RawMessage `json:"refresh"`
	Profile        json.RawMessage `json:"profile"`
	ProfileChanged json.RawMessage `json:"profile_changed"`
}

type fakeHTTP struct {
	fx            map[string]fixtures
	calls         int
	tokenCalls    int
	failToken     bool
	pendingDevice bool
	profile       map[string]string // provider -> raw profile override
	lastURL       string
	lastBody      string
}

func (f *fakeHTTP) Do(_ context.Context, op outbound.Op, _ func(context.Context, func(context.Context) error) error) (outbound.Response, error) {
	f.calls++
	f.lastURL = op.URL.String()
	f.lastBody = op.Body
	provider := providerOf(op.URL.Host)
	fx := f.fx[provider]
	stage := func(name string) json.RawMessage {
		if name == "profile" && f.profile != nil && f.profile[provider] != "" {
			return json.RawMessage(f.profile[provider])
		}
		switch name {
		case "device":
			return fx.Device
		case "token":
			return fx.Token
		case "refresh":
			return fx.Refresh
		case "profile":
			return fx.Profile
		}
		return nil
	}
	path := op.URL.Path
	switch {
	case strings.Contains(path, "device/code"):
		return outbound.Response{Status: 200, Body: string(stage("device"))}, nil
	case strings.Contains(path, "token") || strings.Contains(path, "access_token"):
		f.tokenCalls++
		if f.failToken {
			// Echoes the submitted code like a careless provider might;
			// the service must never forward it.
			return outbound.Response{Status: 401, Body: `{"error":"invalid_grant","detail":"` + op.Body + `"}`}, nil
		}
		if f.pendingDevice && strings.Contains(op.Body, "device_code") {
			return outbound.Response{Status: 400, Body: `{"error":"authorization_pending"}`}, nil
		}
		if strings.Contains(op.Body, "grant_type=refresh_token") || strings.Contains(op.Body, `"grant_type":"refresh_token"`) {
			if r := stage("refresh"); r != nil {
				return outbound.Response{Status: 200, Body: string(r)}, nil
			}
		}
		return outbound.Response{Status: 200, Body: string(stage("token"))}, nil
	default:
		return outbound.Response{Status: 200, Body: string(stage("profile"))}, nil
	}
}

func providerOf(host string) string {
	switch {
	case strings.Contains(host, "trakt"):
		return "trakt"
	case strings.Contains(host, "myanimelist"):
		return "mal"
	case strings.Contains(host, "simkl"):
		return "simkl"
	default:
		return "anilist"
	}
}

func loadFixtures(t *testing.T) map[string]fixtures {
	t.Helper()
	raw, err := os.ReadFile("testdata/providers.json")
	if err != nil {
		t.Fatal(err)
	}
	var all map[string]fixtures
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	return all
}

type harness struct {
	svc  *accounts.Service
	fake *fakeHTTP
	now  time.Time
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{fake: &fakeHTTP{fx: loadFixtures(t)}, now: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	h.svc = &accounts.Service{HTTP: h.fake, Sealer: accounts.NewAESSealer(key), Now: func() time.Time { return h.now }}
	return h
}

const (
	testClientID     = "owner-app-id"
	testClientSecret = "app-secret-sentinel"
	testRedirect     = "http://127.0.0.1:9032/callback"
)

func (h *harness) configure(t *testing.T, provider string) accounts.Account {
	t.Helper()
	acct, err := h.svc.Configure(provider, testClientID, testClientSecret)
	if err != nil {
		t.Fatalf("configure %s: %v", provider, err)
	}
	return acct
}

// connect runs the provider's real flow shape to a connected state.
func (h *harness) connect(t *testing.T, provider string) accounts.Account {
	t.Helper()
	ctx := context.Background()
	h.configure(t, provider)
	if provider == "trakt" {
		start, err := h.svc.Start(ctx, provider, accounts.ModeDevice, "")
		if err != nil {
			t.Fatalf("start device: %v", err)
		}
		if start.UserCode != "ABCD1234" || start.VerificationURL == "" {
			t.Fatalf("device start = %+v", start)
		}
		acct, err := h.svc.CompleteDevice(ctx, provider)
		if err != nil {
			t.Fatalf("complete device: %v", err)
		}
		return acct
	}
	start, err := h.svc.Start(ctx, provider, accounts.ModeCode, testRedirect)
	if err != nil {
		t.Fatalf("start %s: %v", provider, err)
	}
	if start.AuthorizeURL == "" {
		t.Fatalf("start %s: no authorize URL", provider)
	}
	acct, err := h.svc.CompleteCode(ctx, provider, "auth-code-"+provider, testRedirect)
	if err != nil {
		t.Fatalf("complete %s: %v", provider, err)
	}
	return acct
}

func assertNoSentinel(t *testing.T, what string, values ...string) {
	t.Helper()
	for _, v := range values {
		for _, sentinel := range []string{"trakt-access-sentinel", "mal-access-sentinel", "simkl-access-sentinel", "anilist-access-sentinel", "trakt-refresh-sentinel", "mal-refresh-sentinel", testClientSecret, "auth-code-"} {
			if strings.Contains(v, sentinel) {
				t.Fatalf("%s leaks %q: %q", what, sentinel, v)
			}
		}
	}
}

// TestAccountsConnectEach proves connect per provider arm through the
// recorded fixtures: device for Trakt, code (+PKCE for MAL) for the
// rest, identity verified, and a replayed completion converging
// without a second exchange.
func TestAccountsConnectEach(t *testing.T) {
	for _, provider := range []string{"trakt", "mal", "simkl", "anilist"} {
		t.Run(provider, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			acct := h.connect(t, provider)
			if acct.Status != accounts.StatusConnected || !acct.HasToken || !acct.ClientIDSet {
				t.Fatalf("connected = %+v", acct)
			}
			assertNoSentinel(t, "view", fmt.Sprintf("%+v", acct))

			verified, err := h.svc.Verify(ctx, provider)
			if err != nil {
				t.Fatalf("verify: %v", err)
			}
			wantID := map[string]string{"trakt": "casey#42", "mal": "casey#7", "simkl": "casey#9", "anilist": "casey#11"}[provider]
			if verified.Identity != wantID {
				t.Fatalf("identity = %q, want %q", verified.Identity, wantID)
			}
			tok, err := h.svc.AccessToken(ctx, provider)
			if err != nil || tok == "" {
				t.Fatalf("access token: %q err %v", tok, err)
			}

			calls := h.fake.tokenCalls
			if provider == "trakt" {
				again, err := h.svc.CompleteDevice(ctx, provider)
				if err != nil || again.Status != accounts.StatusConnected {
					t.Fatalf("replay device: %+v err %v", again, err)
				}
			} else {
				again, err := h.svc.CompleteCode(ctx, provider, "auth-code-"+provider, testRedirect)
				if err != nil || again.Status != accounts.StatusConnected {
					t.Fatalf("replay code: %+v err %v", again, err)
				}
			}
			if h.fake.tokenCalls != calls {
				t.Fatalf("replay exchanged again: token calls %d -> %d", calls, h.fake.tokenCalls)
			}
		})
	}
}

// TestAccountsExpiry proves per-provider expiry honesty: Trakt and
// MAL refresh through their real refresh grant; AniList expires into
// an honest expired state with no refresh attempt; Simkl's token,
// which states no expiry, stays usable.
func TestAccountsExpiry(t *testing.T) {
	ctx := context.Background()

	h := newHarness(t)
	if acct := h.connect(t, "trakt"); acct.ExpiresAt == nil {
		t.Fatal("trakt: want expiry from expires_in")
	}
	h.now = h.now.Add(31 * 24 * time.Hour)
	tok, err := h.svc.AccessToken(ctx, "trakt")
	if err != nil || tok != "trakt-access-refreshed" {
		t.Fatalf("trakt refreshed token = %q err %v", tok, err)
	}
	calls := h.fake.tokenCalls
	if tok2, _ := h.svc.AccessToken(ctx, "trakt"); tok2 != tok || h.fake.tokenCalls != calls {
		t.Fatalf("trakt second read = %q calls %d, want %q calls %d", tok2, h.fake.tokenCalls, tok, calls)
	}

	h2 := newHarness(t)
	h2.connect(t, "mal")
	h2.now = h2.now.Add(32 * 24 * time.Hour)
	tok, err = h2.svc.AccessToken(ctx, "mal")
	if err != nil || tok != "mal-access-refreshed" {
		t.Fatalf("mal refreshed token = %q err %v", tok, err)
	}

	h3 := newHarness(t)
	h3.connect(t, "anilist")
	h3.now = h3.now.Add(400 * 24 * time.Hour)
	calls = h3.fake.tokenCalls
	if _, err := h3.svc.AccessToken(ctx, "anilist"); !errors.Is(err, accounts.ErrExpired) {
		t.Fatalf("anilist expired err = %v, want ErrExpired", err)
	}
	if h3.fake.tokenCalls != calls {
		t.Fatal("anilist attempted an invented refresh")
	}
	if acct, _ := h3.svc.Get("anilist"); acct.Status != accounts.StatusExpired {
		t.Fatalf("anilist status = %+v, want expired", acct)
	}

	h4 := newHarness(t)
	acct := h4.connect(t, "simkl")
	if acct.ExpiresAt != nil {
		t.Fatalf("simkl expiry invented: %+v", acct.ExpiresAt)
	}
	h4.now = h4.now.Add(10 * 365 * 24 * time.Hour)
	if tok, err := h4.svc.AccessToken(ctx, "simkl"); err != nil || tok != "simkl-access-sentinel" {
		t.Fatalf("simkl long-lived token = %q err %v", tok, err)
	}
}

// TestAccountsRevoke proves revocation stops new effects: the sealed
// token is wiped, AccessToken refuses, views and snapshots carry no
// credential bytes, and a stale replay cannot revive the grant.
func TestAccountsRevoke(t *testing.T) {
	for _, provider := range []string{"trakt", "mal", "simkl", "anilist"} {
		t.Run(provider, func(t *testing.T) {
			h := newHarness(t)
			ctx := context.Background()
			h.connect(t, provider)
			revoked, err := h.svc.Revoke(provider)
			if err != nil || revoked.Status != accounts.StatusRevoked || revoked.HasToken {
				t.Fatalf("revoked = %+v err %v", revoked, err)
			}
			if _, err := h.svc.AccessToken(ctx, provider); !errors.Is(err, accounts.ErrRevoked) {
				t.Fatalf("access after revoke err = %v, want ErrRevoked", err)
			}
			snap, err := h.svc.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			plain, _ := json.Marshal(snap)
			assertNoSentinel(t, "snapshot", string(plain), fmt.Sprintf("%+v", revoked))

			// Fresh consent may start again; the old code hash is gone.
			start, err := h.svc.Start(ctx, provider, "", testRedirect)
			if err != nil {
				t.Fatalf("restart after revoke: %v", err)
			}
			if start.Mode == accounts.ModeCode && start.AuthorizeURL == "" {
				t.Fatalf("restart = %+v", start)
			}
			if acct, _ := h.svc.Get(provider); acct.Status != accounts.StatusAwaiting {
				t.Fatalf("status after restart = %+v", acct)
			}
		})
	}
}

func TestAccountsFailuresHonest(t *testing.T) {
	ctx := context.Background()

	h := newHarness(t)
	if _, err := h.svc.Start(ctx, "mal", accounts.ModeCode, testRedirect); !errors.Is(err, accounts.ErrNotFound) {
		t.Fatalf("start unconfigured err = %v", err)
	}
	if _, err := h.svc.Configure("nope", "x", "y"); !errors.Is(err, accounts.ErrInvalid) {
		t.Fatalf("configure unknown err = %v", err)
	}

	// Provider refusal: failed state, reason token only, no echoed code.
	h.configure(t, "mal")
	if _, err := h.svc.Start(ctx, "mal", accounts.ModeCode, testRedirect); err != nil {
		t.Fatal(err)
	}
	h.fake.failToken = true
	_, err := h.svc.CompleteCode(ctx, "mal", "auth-code-mal", testRedirect)
	if err == nil {
		t.Fatal("refused exchange succeeded")
	}
	assertNoSentinel(t, "provider error", err.Error())
	if acct, _ := h.svc.Get("mal"); acct.Status != accounts.StatusFailed || acct.Reason != "invalid_grant" {
		t.Fatalf("failed account = %+v", acct)
	}

	// Device pending stays awaiting, not failed.
	h2 := newHarness(t)
	h2.configure(t, "trakt")
	if _, err := h2.svc.Start(ctx, "trakt", accounts.ModeDevice, ""); err != nil {
		t.Fatal(err)
	}
	h2.fake.pendingDevice = true
	if _, err := h2.svc.CompleteDevice(ctx, "trakt"); !errors.Is(err, accounts.ErrPending) {
		t.Fatalf("pending err = %v, want ErrPending", err)
	}
	if acct, _ := h2.svc.Get("trakt"); acct.Status != accounts.StatusAwaiting {
		t.Fatalf("pending status = %+v", acct)
	}

	// Identity change refuses further effects.
	h3 := newHarness(t)
	h3.connect(t, "trakt")
	if _, err := h3.svc.Verify(ctx, "trakt"); err != nil {
		t.Fatal(err)
	}
	h3.fake.profile = map[string]string{"trakt": string(loadFixtures(t)["trakt"].ProfileChanged)}
	if _, err := h3.svc.Verify(ctx, "trakt"); !errors.Is(err, accounts.ErrIdentity) {
		t.Fatalf("identity change err = %v", err)
	}
	if _, err := h3.svc.AccessToken(ctx, "trakt"); !errors.Is(err, accounts.ErrIdentity) {
		t.Fatalf("access after identity change err = %v", err)
	}
}

func TestAccountsSnapshotRestoreSealedOnly(t *testing.T) {
	h := newHarness(t)
	h.connect(t, "mal")
	snap, err := h.svc.Snapshot()
	if err != nil || len(snap) != 1 {
		t.Fatalf("snapshot = %+v err %v", snap, err)
	}
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	restored, err := accounts.Restore(h.fake, accounts.NewAESSealer(key), func() time.Time { return h.now }, snap)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := restored.AccessToken(context.Background(), "mal")
	if err != nil || tok != "mal-access-sentinel" {
		t.Fatalf("restored token = %q err %v", tok, err)
	}
	plain, _ := json.Marshal(snap)
	assertNoSentinel(t, "restored snapshot", string(plain))
}
