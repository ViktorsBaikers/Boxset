package accounts

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// tokenResponse is the provider token endpoint's answer, reduced to
// the fields every OAuth2 contract here shares.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Error        string `json:"error"`
}

// deviceResponse is a device-flow start answer (Trakt).
type deviceResponse struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURL string `json:"verification_url"`
	ExpiresIn       int64  `json:"expires_in"`
	Interval        int64  `json:"interval"`
}

// Start begins one flow for a configured provider. Authorization-code
// flow (with PKCE where the provider requires it) returns the URL the
// owner approves in their browser; device flow returns the code to
// enter at the provider's activation page. No project server relays
// either.
func (s *Service) Start(ctx context.Context, provider, mode, redirectURI string) (StartResult, error) {
	p, ok := ProviderByID(provider)
	if !ok {
		return StartResult{}, ErrInvalid
	}
	if mode == "" {
		if p.Device {
			mode = ModeDevice
		} else {
			mode = ModeCode
		}
	}
	if err := s.ready(); err != nil {
		return StartResult{}, err
	}
	s.mu.Lock()
	a, exists := s.accounts[provider]
	if !exists || len(a.sealed) == 0 {
		s.mu.Unlock()
		return StartResult{}, ErrNotFound
	}
	b, err := s.openBundle(a)
	s.mu.Unlock()
	if err != nil || b.ClientID == "" {
		return StartResult{}, ErrNotFound
	}

	switch mode {
	case ModeDevice:
		if !p.Device {
			return StartResult{}, ErrUnsupported
		}
		return s.startDevice(ctx, p, a, b)
	case ModeCode:
		if !p.AuthCode {
			return StartResult{}, ErrUnsupported
		}
		return s.startCode(p, a, b, redirectURI)
	default:
		return StartResult{}, ErrInvalid
	}
}

func (s *Service) startCode(p Provider, a *account, b bundle, redirectURI string) (StartResult, error) {
	q := url.Values{}
	q.Set("client_id", b.ClientID)
	q.Set("response_type", "code")
	if redirectURI != "" {
		q.Set("redirect_uri", redirectURI)
	}
	if p.PKCE {
		verifier, err := pkceVerifier()
		if err != nil {
			return StartResult{}, err
		}
		b.CodeVerifier = verifier
		q.Set("code_challenge", pkceChallenge(verifier))
		q.Set("code_challenge_method", "S256")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.sealBundle(a, b); err != nil {
		return StartResult{}, err
	}
	a.status, a.reason = StatusAwaiting, ""
	sep := "?"
	if strings.Contains(p.AuthorizeURL, "?") {
		sep = "&"
	}
	return StartResult{Provider: p.ID, Mode: ModeCode, AuthorizeURL: p.AuthorizeURL + sep + q.Encode()}, nil
}

func (s *Service) startDevice(ctx context.Context, p Provider, a *account, b bundle) (StartResult, error) {
	body, ct := tokenBody(p, map[string]string{"client_id": b.ClientID})
	resp, err := s.do(ctx, p, http.MethodPost, p.DeviceURL, body, ct, nil)
	if err != nil {
		return StartResult{}, err
	}
	var d deviceResponse
	if perr := providerJSON(resp, &d); perr != nil || d.DeviceCode == "" || d.UserCode == "" {
		return StartResult{}, &ProviderError{Reason: reasonOf(resp, perr)}
	}
	b.DeviceCode = d.DeviceCode
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.sealBundle(a, b); err != nil {
		return StartResult{}, err
	}
	a.status, a.reason = StatusAwaiting, ""
	out := StartResult{Provider: p.ID, Mode: ModeDevice, UserCode: d.UserCode,
		VerificationURL: d.VerificationURL, PollInterval: time.Duration(d.Interval) * time.Second}
	if d.ExpiresIn > 0 {
		at := s.now().Add(time.Duration(d.ExpiresIn) * time.Second)
		out.ExpiresAt = &at
	}
	return out, nil
}

// CompleteCode exchanges one authorization code once. A replay of the
// same code returns the already-connected account without a second
// exchange: callback retries converge, never double-connect.
func (s *Service) CompleteCode(ctx context.Context, provider, code, redirectURI string) (Account, error) {
	p, ok := ProviderByID(provider)
	if !ok || !p.AuthCode || strings.TrimSpace(code) == "" || len(code) > 2048 {
		return Account{}, ErrInvalid
	}
	if err := s.ready(); err != nil {
		return Account{}, err
	}
	hash := codeHashOf(code)
	s.mu.Lock()
	a, exists := s.accounts[provider]
	if exists && a.status == StatusConnected && a.codeHash == hash {
		defer s.mu.Unlock()
		return s.view(a), nil
	}
	s.mu.Unlock()
	if !exists {
		return Account{}, ErrNotFound
	}
	b, err := s.bundleOf(a)
	if err != nil {
		return Account{}, err
	}
	fields := map[string]string{
		"grant_type": "authorization_code", "client_id": b.ClientID,
		"client_secret": b.ClientSecret, "code": code, "redirect_uri": redirectURI,
	}
	if b.CodeVerifier != "" {
		fields["code_verifier"] = b.CodeVerifier
	}
	tok, perr := s.exchange(ctx, p, fields)
	return s.finishExchange(p, a, b, tok, perr, hash)
}

// CompleteDevice polls one device flow once; callers retry after the
// provider's interval. Pending keeps the account awaiting, never failed.
func (s *Service) CompleteDevice(ctx context.Context, provider string) (Account, error) {
	p, ok := ProviderByID(provider)
	if !ok || !p.Device {
		return Account{}, ErrInvalid
	}
	if err := s.ready(); err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	a, exists := s.accounts[provider]
	if exists && a.status == StatusConnected && a.codeHash == codeHashOf("device:"+provider) {
		defer s.mu.Unlock()
		return s.view(a), nil
	}
	s.mu.Unlock()
	if !exists {
		return Account{}, ErrNotFound
	}
	b, err := s.bundleOf(a)
	if err != nil || b.DeviceCode == "" {
		return Account{}, ErrNotFound
	}
	tok, perr := s.exchange(ctx, p, map[string]string{
		"grant_type": "urn:ietf:wparams:oauth:grant-type:device_code",
		"client_id":  b.ClientID, "client_secret": b.ClientSecret, "code": b.DeviceCode,
	})
	if perr != nil {
		var pe *ProviderError
		if errors.As(perr, &pe) && pe.Reason == "authorization_pending" {
			s.mu.Lock()
			a.status = StatusAwaiting
			s.mu.Unlock()
			return s.view(a), ErrPending
		}
	}
	return s.finishExchange(p, a, b, tok, perr, codeHashOf("device:"+provider))
}

func (s *Service) bundleOf(a *account) (bundle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(a.sealed) == 0 {
		return bundle{}, ErrNotFound
	}
	return s.openBundle(a)
}

func (s *Service) finishExchange(p Provider, a *account, b bundle, tok tokenResponse, perr error, hash string) (Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if perr != nil {
		var pe *ProviderError
		reason := "provider_rejected"
		if errors.As(perr, &pe) {
			reason = pe.Reason
		}
		a.status, a.reason = StatusFailed, reason
		return s.view(a), perr
	}
	b.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		b.RefreshToken = tok.RefreshToken
	}
	b.DeviceCode, b.CodeVerifier = "", ""
	if err := s.sealBundle(a, b); err != nil {
		return Account{}, err
	}
	a.codeHash = hash
	a.reason = ""
	if tok.ExpiresIn > 0 {
		at := s.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
		a.expiresAt = &at
	} else {
		a.expiresAt = nil
	}
	a.status = StatusConnected
	return s.view(a), nil
}

func (s *Service) exchange(ctx context.Context, p Provider, fields map[string]string) (tokenResponse, error) {
	body, ct := tokenBody(p, fields)
	resp, err := s.do(ctx, p, http.MethodPost, p.TokenURL, body, ct, nil)
	if err != nil {
		return tokenResponse{}, &ProviderError{Reason: reasonOf(resp, err)}
	}
	return parseToken(resp)
}

func parseToken(resp outbound.Response) (tokenResponse, error) {
	var t tokenResponse
	if err := json.Unmarshal([]byte(resp.Body), &t); err != nil {
		return t, &ProviderError{Reason: reasonOf(resp, err)}
	}
	if resp.Status < 200 || resp.Status >= 300 || t.AccessToken == "" {
		reason := t.Error
		if reason == "" {
			reason = reasonOfStatus(resp.Status)
		}
		return t, &ProviderError{Reason: sanitizeReason(reason)}
	}
	return t, nil
}

func tokenBody(p Provider, fields map[string]string) (string, string) {
	if p.TokenJSON {
		plain, _ := json.Marshal(fields)
		return string(plain), "application/json"
	}
	q := url.Values{}
	for k, v := range fields {
		if v != "" {
			q.Set(k, v)
		}
	}
	return q.Encode(), "application/x-www-form-urlencoded"
}

// AccessToken returns the live access token for internal sends only.
// It refreshes first when the provider really issues refresh tokens
// and the access token is due; a provider without refresh expiry
// honesty (Simkl) stays usable until revoked. Revoked and
// identity-changed accounts never yield a token.
func (s *Service) AccessToken(ctx context.Context, provider string) (string, error) {
	p, ok := ProviderByID(provider)
	if !ok {
		return "", ErrInvalid
	}
	if err := s.ready(); err != nil {
		return "", err
	}
	s.mu.Lock()
	a, exists := s.accounts[provider]
	if !exists {
		s.mu.Unlock()
		return "", ErrNotFound
	}
	if a.status == StatusRevoked {
		s.mu.Unlock()
		return "", ErrRevoked
	}
	if a.status == StatusIdentity {
		s.mu.Unlock()
		return "", ErrIdentity
	}
	if a.status != StatusConnected && a.status != StatusExpired {
		s.mu.Unlock()
		return "", ErrExpired
	}
	expired := a.expiresAt != nil && !s.now().Before(*a.expiresAt)
	b, err := s.openBundle(a)
	s.mu.Unlock()
	if err != nil || b.AccessToken == "" {
		return "", ErrExpired
	}
	if !expired {
		return b.AccessToken, nil
	}
	if !p.Refresh || b.RefreshToken == "" {
		s.mu.Lock()
		if cur, ok := s.accounts[provider]; ok && cur.status == StatusConnected {
			cur.status, cur.reason = StatusExpired, "access_token_expired"
		}
		s.mu.Unlock()
		return "", ErrExpired
	}
	tok, perr := s.exchange(ctx, p, map[string]string{
		"grant_type": "refresh_token", "client_id": b.ClientID,
		"client_secret": b.ClientSecret, "refresh_token": b.RefreshToken,
	})
	if perr != nil {
		s.mu.Lock()
		if cur, ok := s.accounts[provider]; ok {
			cur.status, cur.reason = StatusExpired, "refresh_rejected"
		}
		s.mu.Unlock()
		return "", ErrExpired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cur := s.accounts[provider]
	b.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		b.RefreshToken = tok.RefreshToken
	}
	if err := s.sealBundle(cur, b); err != nil {
		return "", err
	}
	if tok.ExpiresIn > 0 {
		at := s.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
		cur.expiresAt = &at
	}
	cur.status, cur.reason = StatusConnected, ""
	return b.AccessToken, nil
}

// Verify fetches the provider profile with the sealed token and
// records the identity. A different identity refuses further effects
// until the owner reconnects deliberately.
func (s *Service) Verify(ctx context.Context, provider string) (Account, error) {
	p, ok := ProviderByID(provider)
	if !ok {
		return Account{}, ErrInvalid
	}
	if err := s.ready(); err != nil {
		return Account{}, err
	}
	token, err := s.AccessToken(ctx, provider)
	if err != nil {
		s.mu.Lock()
		a := s.accounts[provider]
		s.mu.Unlock()
		if a != nil {
			return s.view(a), err
		}
		return Account{}, err
	}
	cred := &outbound.Credential{Header: "Authorization",
		Value: func(context.Context) ([]byte, error) { return []byte("Bearer " + token), nil }}
	method, body, ct := http.MethodGet, "", ""
	if p.ProfilePOST {
		method, body, ct = http.MethodPost, `{"query":"{Viewer{id name}}"}`, "application/json"
	}
	resp, derr := s.do(ctx, p, method, p.ProfileURL, body, ct, cred)
	if derr != nil || resp.Status < 200 || resp.Status >= 300 {
		return s.view(s.accounts[provider]), &ProviderError{Reason: reasonOf(resp, derr)}
	}
	identity := identityOf(resp.Body)
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.accounts[provider]
	if a.identity != "" && identity != "" && a.identity != identity {
		a.status, a.reason = StatusIdentity, "identity_changed"
		return s.view(a), ErrIdentity
	}
	if identity != "" {
		a.identity = identity
	}
	return s.view(a), nil
}

// identityOf extracts a stable name#id from the shapes these four
// providers return (flat, nested user, or GraphQL Viewer).
func identityOf(body string) string {
	var v any
	if err := json.Unmarshal([]byte(body), &v); err != nil {
		return ""
	}
	name, id := "", ""
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			for _, key := range []string{"username", "name"} {
				if name == "" {
					if str, ok := t[key].(string); ok && str != "" {
						name = str
					}
				}
			}
			if num, ok := t["id"].(float64); ok && id == "" {
				id = strconv.FormatInt(int64(num), 10)
			}
			if id == "" {
				if sub, ok := t["ids"].(map[string]any); ok {
					if num, ok := sub["trakt"].(float64); ok {
						id = strconv.FormatInt(int64(num), 10)
					}
				}
			}
			for _, next := range t {
				walk(next)
			}
		case []any:
			for _, next := range t {
				walk(next)
			}
		}
	}
	walk(v)
	if id != "" {
		return name + "#" + id
	}
	return name
}

// Revoke stops new effects now: sealed tokens are wiped, so no stale
// grant can revive. None of the four providers here declares a safe
// remote-revoke call this code makes, so the honest claim is local
// revocation with the app credentials kept for a fresh consent.
func (s *Service) Revoke(provider string) (Account, error) {
	if _, ok := ProviderByID(provider); !ok {
		return Account{}, ErrInvalid
	}
	if err := s.ready(); err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, exists := s.accounts[provider]
	if !exists {
		return Account{}, ErrNotFound
	}
	b, err := s.openBundle(a)
	if err != nil {
		return Account{}, err
	}
	if err := s.sealBundle(a, bundle{ClientID: b.ClientID, ClientSecret: b.ClientSecret}); err != nil {
		return Account{}, err
	}
	a.status, a.reason, a.identity, a.expiresAt, a.codeHash = StatusRevoked, "revoked", "", nil, ""
	return s.view(a), nil
}

func pkceVerifier() (string, error) {
	buf := make([]byte, 48)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func providerJSON(resp outbound.Response, dst any) error {
	if resp.Status < 200 || resp.Status >= 300 {
		return &ProviderError{Reason: reasonOfStatus(resp.Status)}
	}
	if err := json.Unmarshal([]byte(resp.Body), dst); err != nil {
		return &ProviderError{Reason: "provider_bad_response"}
	}
	return nil
}

func reasonOf(resp outbound.Response, err error) string {
	if err != nil {
		var pe *ProviderError
		if errors.As(err, &pe) {
			return pe.Reason
		}
		return "provider_unavailable"
	}
	return reasonOfStatus(resp.Status)
}

func reasonOfStatus(status int) string {
	switch {
	case status == 400 || status == 401 || status == 403:
		return "provider_rejected"
	case status >= 500:
		return "provider_unavailable"
	case status == 0:
		return "provider_unavailable"
	default:
		return "provider_rejected"
	}
}

var allowedReasons = map[string]bool{
	"authorization_pending": true, "invalid_grant": true, "invalid_client": true,
	"access_denied": true, "expired_token": true, "slow_down": true,
}

func sanitizeReason(reason string) string {
	reason = strings.ToLower(strings.TrimSpace(reason))
	if allowedReasons[reason] {
		return reason
	}
	// Provider error strings are never echoed: they may carry codes.
	return "provider_rejected"
}
