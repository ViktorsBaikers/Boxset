package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// stubIdP is a recorded-protocol stand-in for the four supported providers:
// standard discovery, one code exchange, JWKS-signed id_tokens and userinfo.
// No live provider is ever contacted.
type stubIdP struct {
	mu        sync.Mutex
	srv       *httptest.Server
	rsaKey    *rsa.PrivateKey
	forgeKey  *rsa.PrivateKey
	ecKey     *ecdsa.PrivateKey
	edKey     ed25519.PrivateKey
	alg       string
	kid       string
	challenge string
	nonce     string
	claims    map[string]any // payload overrides; nil aud/iss/etc. filled by default
	rawGroups bool           // emit groups as a string, not an array
	userSub   string         // userinfo sub; empty = correct sub
	tokenHits int
	style     string // expected token auth style observed by the stub
	clientID  string
	secret    string
	basicOK   bool
	postOK    bool
	now       time.Time
}

func newStubIdP(t *testing.T, alg string) *stubIdP {
	t.Helper()
	s := &stubIdP{alg: alg, kid: "stub-" + strings.ToLower(alg), now: stubNow}
	switch alg {
	case SignRS256:
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		s.rsaKey = k
	case SignES256:
		k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		s.ecKey = k
	case SignEdDSA:
		_, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		s.edKey = k
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		iss := s.srv.URL
		s.mu.Unlock()
		writeJSON(t, w, map[string]any{
			"issuer":                 iss,
			"authorization_endpoint": iss + "/authorize",
			"token_endpoint":         iss + "/token",
			"jwks_uri":               iss + "/jwks",
			"userinfo_endpoint":      iss + "/userinfo",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, r *http.Request) { s.jwks(w) })
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) { s.token(w, r) })
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		sub := s.userSub
		if sub == "" {
			sub = "user-1"
		}
		s.mu.Unlock()
		writeJSON(t, w, map[string]any{"sub": sub, "groups": []string{"family"}})
	})
	s.srv = httptest.NewTLSServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

var stubNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func writeJSON(t *testing.T, w http.ResponseWriter, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(b)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (s *stubIdP) jwks(w http.ResponseWriter) {
	var key map[string]any
	switch s.alg {
	case SignRS256:
		n := s.rsaKey.N.Bytes()
		key = map[string]any{"kid": s.kid, "use": "sig", "kty": "RSA", "alg": "RS256",
			"n": b64(n), "e": b64(big.NewInt(int64(s.rsaKey.PublicKey.E)).Bytes())}
	case SignES256:
		x := make([]byte, 32)
		y := make([]byte, 32)
		s.ecKey.X.FillBytes(x)
		s.ecKey.Y.FillBytes(y)
		key = map[string]any{"kid": s.kid, "use": "sig", "kty": "EC", "alg": "ES256", "crv": "P-256",
			"x": b64(x), "y": b64(y)}
	case SignEdDSA:
		pub := s.edKey.Public().(ed25519.PublicKey)
		key = map[string]any{"kid": s.kid, "use": "sig", "kty": "OKP", "alg": "EdDSA", "crv": "Ed25519",
			"x": b64(pub)}
	}
	writeJSON(nil, w, map[string]any{"keys": []any{key}})
}

func (s *stubIdP) sign(header, payload map[string]any) string {
	hb, _ := json.Marshal(header)
	pb, _ := json.Marshal(payload)
	input := b64(hb) + "." + b64(pb)
	var sig []byte
	switch s.alg {
	case SignRS256:
		sum := sha256.Sum256([]byte(input))
		key := s.rsaKey
		if s.forgeKey != nil {
			key = s.forgeKey
		}
		sig, _ = rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	case SignES256:
		sum := sha256.Sum256([]byte(input))
		r, ss, _ := ecdsa.Sign(rand.Reader, s.ecKey, sum[:])
		sig = append(r.FillBytes(make([]byte, 32)), ss.FillBytes(make([]byte, 32))...)
	case SignEdDSA:
		sig = ed25519.Sign(s.edKey, []byte(input))
	}
	return input + "." + b64(sig)
}

func (s *stubIdP) token(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokenHits++
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	verifier := r.Form.Get("code_verifier")
	sum := sha256.Sum256([]byte(verifier))
	if b64(sum[:]) != s.challenge {
		http.Error(w, "bad verifier", http.StatusBadRequest)
		return
	}
	switch s.style {
	case TokenAuthClientSecretBasic:
		id, secret, ok := r.BasicAuth()
		if !ok || id != s.clientID || secret != s.secret {
			http.Error(w, "bad basic", http.StatusUnauthorized)
			return
		}
		s.basicOK = true
	case TokenAuthClientSecretPost:
		if r.Form.Get("client_id") != s.clientID || r.Form.Get("client_secret") != s.secret {
			http.Error(w, "bad post", http.StatusUnauthorized)
			return
		}
		s.postOK = true
	case TokenAuthNone:
		if r.Form.Get("client_id") != s.clientID || r.Form.Get("client_secret") != "" {
			http.Error(w, "bad none", http.StatusUnauthorized)
			return
		}
	}
	now := s.now.Unix()
	payload := map[string]any{
		"iss": s.srv.URL, "aud": s.clientID, "sub": "user-1",
		"iat": now - 10, "exp": now + 300, "nonce": s.nonce,
		"groups": []string{"family"},
	}
	for k, v := range s.claims {
		if v == nil {
			delete(payload, k)
		} else {
			payload[k] = v
		}
	}
	if s.rawGroups {
		payload["groups"] = "family"
	}
	idToken := s.sign(map[string]any{"alg": s.alg, "kid": s.kid, "typ": "JWT"}, payload)
	writeJSON(nil, w, map[string]any{
		"access_token": "access-1", "id_token": idToken, "token_type": "Bearer",
	})
}

func (s *stubIdP) config(kind, style, source string) ProviderConfig {
	return ProviderConfig{
		ID: 7, Revision: 1, Enabled: true, Kind: kind, DisplayName: "Stub " + kind,
		Issuer: s.srv.URL, ClientID: "boxset", ClientSecret: "shh-secret",
		TokenAuthStyle: style, GroupSource: source, GroupClaim: "groups",
		Scopes: []string{"openid", "groups"}, SigningAlgorithms: []string{s.alg},
	}
}

func (s *stubIdP) begin(t *testing.T, o *OIDC, cfg ProviderConfig) Callback {
	t.Helper()
	authURL, err := o.Start(context.Background(), cfg, "https://boxset.example.test/auth/callback", "/requests")
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	s.mu.Lock()
	s.challenge = q.Get("code_challenge")
	s.nonce = q.Get("nonce")
	s.mu.Unlock()
	if q.Get("code_challenge_method") != "S256" || len(q.Get("state")) != 43 || len(q.Get("nonce")) != 43 {
		t.Fatalf("authorize params = %s", q.Encode())
	}
	return Callback{Code: "the-code", State: q.Get("state")}
}

func oidcCode(t *testing.T, err error) string {
	t.Helper()
	var e *OIDCErr
	if !errors.As(err, &e) {
		t.Fatalf("error = %T %v, want OIDCErr", err, err)
	}
	return e.Code
}

func TestOIDCFourProviders(t *testing.T) {
	cases := []struct {
		kind, style, source, alg string
	}{
		{ProviderAuthelia, TokenAuthClientSecretBasic, GroupSourceUserInfo, SignRS256},
		{ProviderAuthentik, TokenAuthClientSecretPost, GroupSourceUserInfo, SignRS256},
		{ProviderKeycloak, TokenAuthClientSecretBasic, GroupSourceIDToken, SignES256},
		{ProviderPocketID, TokenAuthNone, GroupSourceIDToken, SignEdDSA},
	}
	for _, tc := range cases {
		t.Run(tc.kind, func(t *testing.T) {
			s := newStubIdP(t, tc.alg)
			s.style = tc.style
			s.clientID = "boxset"
			s.secret = "shh-secret"
			o := NewOIDC(s.srv.Client())
			o.Now = func() time.Time { return s.now }
			cfg := s.config(tc.kind, tc.style, tc.source)
			if tc.style == TokenAuthNone {
				cfg.ClientSecret = ""
			}
			cb := s.begin(t, o, cfg)
			claims, err := o.Complete(context.Background(), cfg, cb, "https://boxset.example.test/auth/callback")
			if err != nil {
				t.Fatalf("Complete: %v", err)
			}
			if claims.Issuer != s.srv.URL || claims.Subject != "user-1" || len(claims.Groups) != 1 || claims.Groups[0] != "family" {
				t.Fatalf("claims = %+v", claims)
			}
			if !claims.ExpiresAt.After(s.now) {
				t.Fatalf("ExpiresAt = %v", claims.ExpiresAt)
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.tokenHits != 1 {
				t.Fatalf("token hits = %d, want exactly 1", s.tokenHits)
			}
			if tc.style == TokenAuthClientSecretBasic && !s.basicOK {
				t.Fatal("basic auth style not observed")
			}
			if tc.style == TokenAuthClientSecretPost && !s.postOK {
				t.Fatal("post auth style not observed")
			}
		})
	}
}

func TestOIDCSingleConsumeAndSpentOnFailure(t *testing.T) {
	s := newStubIdP(t, SignRS256)
	s.style = TokenAuthClientSecretBasic
	s.clientID, s.secret = "boxset", "shh-secret"
	o := NewOIDC(s.srv.Client())
	o.Now = func() time.Time { return s.now }
	cfg := s.config(ProviderAuthelia, TokenAuthClientSecretBasic, GroupSourceUserInfo)

	cb := s.begin(t, o, cfg)
	if _, err := o.Complete(context.Background(), cfg, cb, "https://boxset.example.test/auth/callback"); err != nil {
		t.Fatal(err)
	}
	_, err := o.Complete(context.Background(), cfg, cb, "https://boxset.example.test/auth/callback")
	if got := oidcCode(t, err); got != "oidc_transaction_invalid" {
		t.Fatalf("replay code = %q", got)
	}
	s.mu.Lock()
	hits := s.tokenHits
	s.mu.Unlock()
	if hits != 1 {
		t.Fatalf("token hits after replay = %d, want 1", hits)
	}

	// A failed exchange spends the transaction: a retry with the same
	// state never reaches the token endpoint again.
	cb2 := s.begin(t, o, cfg)
	s.mu.Lock()
	s.challenge = "wrong-challenge"
	s.mu.Unlock()
	if _, err := o.Complete(context.Background(), cfg, cb2, "https://boxset.example.test/auth/callback"); err == nil {
		t.Fatal("wrong verifier accepted")
	}
	_, err = o.Complete(context.Background(), cfg, cb2, "https://boxset.example.test/auth/callback")
	if got := oidcCode(t, err); got != "oidc_transaction_invalid" {
		t.Fatalf("spent retry code = %q", got)
	}
	s.mu.Lock()
	hits = s.tokenHits
	s.mu.Unlock()
	if hits != 2 {
		t.Fatalf("token hits = %d, want 2 (one per transaction)", hits)
	}
}

func TestOIDCNegativeClaims(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(s *stubIdP)
		want   string
	}{
		{"wrong nonce", func(s *stubIdP) { s.claims = map[string]any{"nonce": "not-the-nonce-value-0000000000000x"} }, "oidc_claims_invalid"},
		{"expired", func(s *stubIdP) { s.claims = map[string]any{"exp": s.now.Unix() - 5, "iat": s.now.Unix() - 600} }, "oidc_claims_invalid"},
		{"issuer mismatch", func(s *stubIdP) { s.claims = map[string]any{"iss": "https://evil.example.test"} }, "oidc_claims_invalid"},
		{"wrong audience", func(s *stubIdP) { s.claims = map[string]any{"aud": "someone-else"} }, "oidc_claims_invalid"},
		{"multiple audiences without azp", func(s *stubIdP) { s.claims = map[string]any{"aud": []string{"boxset", "other"}} }, "oidc_claims_invalid"},
		{"userinfo sub mismatch", func(s *stubIdP) { s.userSub = "user-2" }, "oidc_userinfo_invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := newStubIdP(t, SignRS256)
			s.style = TokenAuthClientSecretBasic
			s.clientID, s.secret = "boxset", "shh-secret"
			tc.mutate(s)
			o := NewOIDC(s.srv.Client())
			o.Now = func() time.Time { return s.now }
			cfg := s.config(ProviderAuthelia, TokenAuthClientSecretBasic, GroupSourceUserInfo)
			cb := s.begin(t, o, cfg)
			_, err := o.Complete(context.Background(), cfg, cb, "https://boxset.example.test/auth/callback")
			if got := oidcCode(t, err); got != tc.want {
				t.Fatalf("code = %q, want %q (err %v)", got, tc.want, err)
			}
		})
	}
}

func TestOIDCMalformedGroups(t *testing.T) {
	s := newStubIdP(t, SignRS256)
	s.style = TokenAuthClientSecretBasic
	s.clientID, s.secret = "boxset", "shh-secret"
	s.rawGroups = true
	o := NewOIDC(s.srv.Client())
	o.Now = func() time.Time { return s.now }
	cfg := s.config(ProviderKeycloak, TokenAuthClientSecretBasic, GroupSourceIDToken)
	cb := s.begin(t, o, cfg)
	_, err := o.Complete(context.Background(), cfg, cb, "https://boxset.example.test/auth/callback")
	if got := oidcCode(t, err); got != "oidc_groups_malformed" {
		t.Fatalf("groups code = %q", got)
	}
}

func TestOIDCForgedSignature(t *testing.T) {
	s := newStubIdP(t, SignRS256)
	s.style = TokenAuthClientSecretBasic
	s.clientID, s.secret = "boxset", "shh-secret"
	forge, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.forgeKey = forge
	s.mu.Unlock()
	o := NewOIDC(s.srv.Client())
	o.Now = func() time.Time { return s.now }
	cfg := s.config(ProviderKeycloak, TokenAuthClientSecretBasic, GroupSourceIDToken)
	cb := s.begin(t, o, cfg)
	_, err = o.Complete(context.Background(), cfg, cb, "https://boxset.example.test/auth/callback")
	if got := oidcCode(t, err); got != "oidc_signature_invalid" {
		t.Fatalf("forged code = %q err=%v", got, err)
	}
}

func TestValidReturnPath(t *testing.T) {
	for _, p := range []string{"/requests", "/settings/identity", "/", "/requests?tab=mine"} {
		if !ValidReturnPath(p) {
			t.Errorf("ValidReturnPath(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"", "requests", "//evil.example.test", "https://evil.example.test/x", "/../secret", "/a/../b", "/%2e%2e/secret", "/a b", "/\\windows"} {
		if ValidReturnPath(p) {
			t.Errorf("ValidReturnPath(%q) = true, want false", p)
		}
	}
}
