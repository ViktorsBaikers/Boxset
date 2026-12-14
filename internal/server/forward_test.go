package server

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func forwardInstallation(t *testing.T) (*installation, auth.ForwardConfig) {
	t.Helper()
	in, _ := signedIn(t, "")
	b := *in.s.backend.Load()
	b.TrustedProxies = []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	in.s.Attach(b)
	ctx := t.Context()
	admin, _, _, err := b.Sessions.Login(ctx, "owner", password)
	if err != nil {
		t.Fatal(err)
	}
	cfg := auth.ForwardConfig{
		Enabled: true, Issuer: "https://auth.example.test",
		TrustedPeers:   []string{"127.0.0.1/32"},
		SubjectHeader:  "X-Forwarded-User",
		GroupsHeader:   "X-Forwarded-Groups",
		GroupsEncoding: "json_array",
		GroupMap:       []auth.GroupMapping{{Group: "family", Role: auth.RoleMember}},
	}
	saved, _, err := b.Identity.ConfigureForward(ctx, auth.ActorOf(admin), auth.ForwardConfigure{RequestID: "req-guard-fwd-1", Config: cfg}, in.s)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Identity.BindForward(ctx, auth.ActorOf(admin), auth.ForwardBind{RequestID: "req-guard-fbind-1", UserID: admin.User.ID, Subject: "alice"}, in.s); err != nil {
		t.Fatal(err)
	}
	return in, saved
}

func forwardRequest(in *installation, peer, subject, groups string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/system/status", nil)
	r.RemoteAddr = peer
	if subject != "" {
		r.Header.Set("X-Forwarded-User", subject)
	}
	if groups != "" {
		r.Header.Set("X-Forwarded-Groups", groups)
	}
	w := httptest.NewRecorder()
	in.h.ServeHTTP(w, r)
	return w
}

func TestForwardGuardTrustedPeer(t *testing.T) {
	in, _ := forwardInstallation(t)

	// Valid configured peer + binding: authenticated, and no cookie minted.
	w := forwardRequest(in, "127.0.0.1:5100", "alice", `["family"]`)
	if w.Code != 200 {
		t.Fatalf("valid forward status=%d body=%s", w.Code, w.Body.String())
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("forward-auth minted cookies: %v", cookies)
	}
	// Forged forwarded address from an untrusted peer gains nothing, even
	// with a loopback X-Forwarded-For.
	r := httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/system/status", nil)
	r.RemoteAddr = "192.0.2.9:5100"
	r.Header.Set("X-Forwarded-For", "127.0.0.1")
	r.Header.Set("X-Forwarded-User", "alice")
	r.Header.Set("X-Forwarded-Groups", `["family"]`)
	w = httptest.NewRecorder()
	in.h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("untrusted peer status=%d, want 401", w.Code)
	}
	// Trusted proxy peer outside the configured forward peers: ignored.
	w = forwardRequest(in, "127.0.0.2:5100", "alice", `["family"]`)
	if w.Code != 401 {
		t.Fatalf("unconfigured peer status=%d, want 401", w.Code)
	}
	// Trusted peer with an invalid explicit identity is terminal: a valid
	// cookie presented beside it must not fall back.
	w = forwardRequest(in, "127.0.0.1:5100", "mallory", `["family"]`)
	if w.Code != 401 || code(t, w) != "credential_invalid" {
		t.Fatalf("unbound subject status=%d body=%s", w.Code, w.Body.String())
	}
	// Explicit invalid key stays terminal ahead of valid forward headers.
	r = httptest.NewRequest(http.MethodGet, "http://localhost/api/v1/system/status", nil)
	r.RemoteAddr = "127.0.0.1:5100"
	r.Header.Set("X-Forwarded-User", "alice")
	r.Header.Set("X-Forwarded-Groups", `["family"]`)
	r.Header.Set("X-Api-Key", "invalid")
	w = httptest.NewRecorder()
	in.h.ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatalf("invalid key + forward status=%d, want 401", w.Code)
	}
	// Forward browser mutations keep cross-origin protection.
	r = httptest.NewRequest(http.MethodPost, "http://localhost/api/v1/session", nil)
	r.RemoteAddr = "127.0.0.1:5100"
	r.Header.Set("X-Forwarded-User", "alice")
	r.Header.Set("X-Forwarded-Groups", `["family"]`)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	w = httptest.NewRecorder()
	in.h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("forward CSRF status=%d body=%s, want 403", w.Code, w.Body.String())
	}
}
