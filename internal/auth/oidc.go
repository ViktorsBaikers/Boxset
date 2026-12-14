package auth

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// OIDC transaction bounds (OC3): pending state is memory-only, hashed at
// rest in the map key, single-consumed before the one code exchange, and
// dropped on restart by construction.
const (
	oidcMaxPending     = 64
	oidcPendingTTL     = 300 * time.Second
	oidcDiscoveryBytes = 65536
	oidcTokenBytes     = 65536
	oidcIDTokenBytes   = 16384
	oidcJWKSBytes      = 262144
	oidcMaxKeys        = 32
	oidcMaxGroups      = 256
	oidcMaxGroupBytes  = 256
	oidcGroupsBytes    = 65536
	oidcMaxAudiences   = 8
)

// OIDCErr is a closed provider-protocol refusal: a reason code only. The
// raw provider text, URLs and token material never enter the error.
type OIDCErr struct{ Code string }

func (e *OIDCErr) Error() string { return e.Code }

func oidcErr(code string) error { return &OIDCErr{Code: code} }

// VerifiedClaims is declared in identity.go.

// Callback is the validated provider callback input: one code, one state.
type Callback struct {
	Code  string
	State string
}

type pendingTx struct {
	providerID  int64
	issuer      string
	clientID    string
	nonce       string
	verifier    string
	returnPath  string
	expires     time.Time
	tokenURL    string
	jwksURL     string
	userInfoURL string
}

// OIDC is the relying-party owner for the four configured providers. HTTP
// is the injected transport (production: the shared outbound client);
// Now is injectable for tests. Pending transactions live only in memory.
type OIDC struct {
	HTTP *http.Client
	Now  func() time.Time

	mu      sync.Mutex
	pending map[string]*pendingTx
}

func NewOIDC(httpClient *http.Client) *OIDC {
	return &OIDC{HTTP: httpClient, Now: time.Now, pending: make(map[string]*pendingTx)}
}

func (o *OIDC) now() time.Time {
	if o.Now != nil {
		return o.Now().UTC()
	}
	return time.Now().UTC()
}

func (o *OIDC) client() *http.Client {
	if o.HTTP != nil {
		clone := *o.HTTP
		clone.CheckRedirect = func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}
		if clone.Timeout == 0 {
			clone.Timeout = 15 * time.Second
		}
		return &clone
	}
	return &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	UserInfoEndpoint      string `json:"userinfo_endpoint"`
}

func readBounded(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errors.New("overbound")
	}
	return b, nil
}

func (o *OIDC) fetchDiscovery(ctx context.Context, issuer string) (discovery, error) {
	var d discovery
	u := strings.TrimSuffix(issuer, "/") + "/.well-known/openid-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return d, oidcErr("oidc_discovery_invalid")
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return d, oidcErr("oidc_unavailable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return d, oidcErr("oidc_unavailable")
	}
	b, err := readBounded(resp.Body, oidcDiscoveryBytes)
	if err != nil {
		return d, oidcErr("oidc_discovery_invalid")
	}
	if err := decodeStrictObject(b, &d); err != nil {
		return d, oidcErr("oidc_discovery_invalid")
	}
	if d.Issuer != issuer {
		return d, oidcErr("oidc_discovery_invalid")
	}
	for _, ep := range []string{d.AuthorizationEndpoint, d.TokenEndpoint, d.JWKSURI} {
		if !validHTTPSBounded(ep, 2048) {
			return d, oidcErr("oidc_discovery_invalid")
		}
	}
	if d.UserInfoEndpoint != "" && !validHTTPSBounded(d.UserInfoEndpoint, 2048) {
		return d, oidcErr("oidc_discovery_invalid")
	}
	return d, nil
}

func randomToken() (string, []byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", nil, err
	}
	return base64.RawURLEncoding.EncodeToString(b), b, nil
}

func stateKey(state string) string {
	h := sha256.Sum256([]byte(state))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// ValidReturnPath reports whether p is a registered same-base SPA path: a
// relative path with no scheme, host, traversal or encoding tricks.
func ValidReturnPath(p string) bool {
	if len(p) > 1024 || p == "" || p[0] != '/' || strings.HasPrefix(p, "//") {
		return false
	}
	if strings.ContainsAny(p, "\\ \t\r\n") || hasControlOrSpace(p) {
		return false
	}
	u, err := url.Parse(p)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return false
	}
	for _, seg := range strings.Split(u.Path, "/") {
		if seg == ".." || seg == "." {
			return false
		}
		if dec, err := url.PathUnescape(seg); err != nil || dec != seg {
			return false
		}
	}
	return true
}

// Start begins one authorization-code transaction for cfg and returns the
// provider authorization URL. redirectURI is the server-derived exact
// callback; returnPath is a validated same-base SPA path kept only inside
// the pending transaction. Start performs discovery only (a safe read).
func (o *OIDC) Start(ctx context.Context, cfg ProviderConfig, redirectURI, returnPath string) (string, error) {
	if err := cfg.Validate(); err != nil {
		return "", err
	}
	if !cfg.Enabled {
		return "", ErrProviderDisabled
	}
	if !ValidReturnPath(returnPath) {
		return "", oidcErr("oidc_transaction_invalid")
	}
	if !validHTTPSBounded(redirectURI, 2048) {
		return "", oidcErr("oidc_transaction_invalid")
	}
	d, err := o.fetchDiscovery(ctx, cfg.Issuer)
	if err != nil {
		return "", err
	}
	userInfo := cfg.UserInfoURL
	if userInfo == "" {
		userInfo = d.UserInfoEndpoint
	}
	state, _, err := randomToken()
	if err != nil {
		return "", oidcErr("oidc_unavailable")
	}
	nonce, _, err := randomToken()
	if err != nil {
		return "", oidcErr("oidc_unavailable")
	}
	verifier, _, err := randomToken()
	if err != nil {
		return "", oidcErr("oidc_unavailable")
	}
	challengeSum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(challengeSum[:])

	o.mu.Lock()
	if o.pending == nil {
		o.pending = make(map[string]*pendingTx)
	}
	now := o.now()
	for k, tx := range o.pending {
		if now.After(tx.expires) {
			delete(o.pending, k)
		}
	}
	if len(o.pending) >= oidcMaxPending {
		o.mu.Unlock()
		return "", oidcErr("oidc_unavailable")
	}
	o.pending[stateKey(state)] = &pendingTx{
		providerID: cfg.ID, issuer: cfg.Issuer, clientID: cfg.ClientID,
		nonce: nonce, verifier: verifier, returnPath: returnPath,
		expires:  now.Add(oidcPendingTTL),
		tokenURL: d.TokenEndpoint, jwksURL: d.JWKSURI, userInfoURL: userInfo,
	}
	o.mu.Unlock()

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {cfg.ClientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {strings.Join(cfg.Scopes, " ")},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return d.AuthorizationEndpoint + "?" + q.Encode(), nil
}

func (o *OIDC) consume(state string) (*pendingTx, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := stateKey(state)
	tx, ok := o.pending[key]
	if !ok {
		return nil, oidcErr("oidc_transaction_invalid")
	}
	delete(o.pending, key) // single consume, before any exchange
	if o.now().After(tx.expires) {
		return nil, oidcErr("oidc_transaction_expired")
	}
	return tx, nil
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	IDToken     string `json:"id_token"`
	TokenType   string `json:"token_type"`
}

// Complete consumes the pending transaction, performs exactly one code
// exchange and returns the verified claims. A spent transaction is never
// reusable: a lost exchange requires a fresh sign-in.
func (o *OIDC) Complete(ctx context.Context, cfg ProviderConfig, cb Callback, redirectURI string) (VerifiedClaims, error) {
	if err := cfg.Validate(); err != nil {
		return VerifiedClaims{}, err
	}
	if !cfg.Enabled {
		return VerifiedClaims{}, ErrProviderDisabled
	}
	if len(cb.Code) < 1 || len(cb.Code) > 4096 || len(cb.State) != 43 {
		return VerifiedClaims{}, oidcErr("oidc_transaction_invalid")
	}
	tx, err := o.consume(cb.State)
	if err != nil {
		return VerifiedClaims{}, err
	}
	if tx.providerID != cfg.ID || tx.issuer != cfg.Issuer || tx.clientID != cfg.ClientID {
		return VerifiedClaims{}, oidcErr("oidc_transaction_invalid")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {cb.Code},
		"redirect_uri":  {redirectURI},
		"code_verifier": {tx.verifier},
	}
	switch cfg.TokenAuthStyle {
	case TokenAuthClientSecretPost:
		form.Set("client_id", cfg.ClientID)
		form.Set("client_secret", cfg.ClientSecret)
	case TokenAuthNone:
		form.Set("client_id", cfg.ClientID)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tx.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_exchange_failed")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if cfg.TokenAuthStyle == TokenAuthClientSecretBasic {
		req.SetBasicAuth(cfg.ClientID, cfg.ClientSecret)
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_exchange_failed")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return VerifiedClaims{}, oidcErr("oidc_token_exchange_failed")
	}
	body, err := readBounded(resp.Body, oidcTokenBytes)
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_exchange_failed")
	}
	var tok tokenResponse
	if err := decodeStrictObject(body, &tok); err != nil || tok.IDToken == "" || len(tok.IDToken) > oidcIDTokenBytes {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	if cfg.GroupSource == GroupSourceUserInfo && (tok.AccessToken == "" || tx.userInfoURL == "") {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}

	claims, err := o.verifyIDToken(ctx, cfg, tx, tok.IDToken)
	if err != nil {
		return VerifiedClaims{}, err
	}

	if cfg.GroupSource == GroupSourceUserInfo {
		groups, err := o.fetchUserInfoGroups(ctx, cfg, tx, tok.AccessToken, claims.Subject)
		if err != nil {
			return VerifiedClaims{}, err
		}
		claims.Groups = groups
	} else {
		groups, err := groupsFromClaims(claims.raw, cfg.GroupClaim)
		if err != nil {
			return VerifiedClaims{}, err
		}
		claims.Groups = groups
	}
	claims.raw = nil
	return claims, nil
}

type jwk struct {
	KID string `json:"kid"`
	Use string `json:"use"`
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
	X   string `json:"x"`
	Y   string `json:"y"`
	CRV string `json:"crv"`
	key crypto.PublicKey
}

func (o *OIDC) fetchJWKS(ctx context.Context, jwksURL string, allowed []string) (map[string]crypto.PublicKey, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	if err != nil {
		return nil, oidcErr("oidc_key_invalid")
	}
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, oidcErr("oidc_unavailable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, oidcErr("oidc_unavailable")
	}
	b, err := readBounded(resp.Body, oidcJWKSBytes)
	if err != nil {
		return nil, oidcErr("oidc_key_invalid")
	}
	var doc struct {
		Keys []jwk `json:"keys"`
	}
	if err := json.Unmarshal(b, &doc); err != nil || len(doc.Keys) < 1 || len(doc.Keys) > oidcMaxKeys {
		return nil, oidcErr("oidc_key_invalid")
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, a := range allowed {
		allowedSet[a] = true
	}
	out := make(map[string]crypto.PublicKey)
	for i := range doc.Keys {
		k := &doc.Keys[i]
		if len(k.KID) < 1 || len(k.KID) > 128 || k.Use != "" && k.Use != "sig" {
			return nil, oidcErr("oidc_key_invalid")
		}
		if k.Alg != "" && !allowedSet[k.Alg] {
			continue
		}
		key, err := jwkPublicKey(k)
		if err != nil {
			return nil, oidcErr("oidc_key_invalid")
		}
		k.key = key
		if _, dup := out[k.KID]; dup {
			return nil, oidcErr("oidc_key_invalid")
		}
		out[k.KID] = key
	}
	if len(out) == 0 {
		return nil, oidcErr("oidc_key_invalid")
	}
	return out, nil
}

func jwkPublicKey(k *jwk) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		nb, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil || len(nb) < 1 || len(nb) > 512 {
			return nil, errors.New("bad rsa")
		}
		eb, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil || len(eb) < 1 || len(eb) > 4 {
			return nil, errors.New("bad rsa e")
		}
		e := 0
		for _, c := range eb {
			e = e<<8 | int(c)
		}
		n := new(big.Int).SetBytes(nb)
		if n.BitLen() < 2048 || e < 3 || e%2 == 0 {
			return nil, errors.New("weak rsa")
		}
		return &rsa.PublicKey{N: n, E: e}, nil
	case "EC":
		if k.CRV != "P-256" {
			return nil, errors.New("bad curve")
		}
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xb) != 32 {
			return nil, errors.New("bad x")
		}
		yb, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil || len(yb) != 32 {
			return nil, errors.New("bad y")
		}
		ecKey, err := ecdh.P256().NewPublicKey(append([]byte{4}, append(xb, yb...)...))
		if err != nil {
			return nil, errors.New("off curve")
		}
		der, err := x509.MarshalPKIXPublicKey(ecKey)
		if err != nil {
			return nil, errors.New("off curve")
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, errors.New("off curve")
		}
		pub, ok := parsed.(*ecdsa.PublicKey)
		if !ok {
			return nil, errors.New("off curve")
		}
		return pub, nil
	case "OKP":
		if k.CRV != "Ed25519" {
			return nil, errors.New("bad curve")
		}
		xb, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(xb) != ed25519.PublicKeySize {
			return nil, errors.New("bad x")
		}
		return ed25519.PublicKey(xb), nil
	}
	return nil, errors.New("bad kty")
}

func verifySignature(alg string, key crypto.PublicKey, signingInput, sig []byte) bool {
	switch alg {
	case SignRS256:
		pub, ok := key.(*rsa.PublicKey)
		if !ok {
			return false
		}
		sum := sha256.Sum256(signingInput)
		return rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) == nil
	case SignES256:
		pub, ok := key.(*ecdsa.PublicKey)
		if !ok || len(sig) != 64 {
			return false
		}
		sum := sha256.Sum256(signingInput)
		r := new(big.Int).SetBytes(sig[:32])
		s := new(big.Int).SetBytes(sig[32:])
		return ecdsa.Verify(pub, sum[:], r, s)
	case SignEdDSA:
		pub, ok := key.(ed25519.PublicKey)
		if !ok {
			return false
		}
		return ed25519.Verify(pub, signingInput, sig)
	}
	return false
}

// decodeStrictObject decodes one JSON object, rejecting duplicate top-level
// members, which a plain map decode would silently collapse.
func decodeStrictObject(b []byte, v any) error {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return errors.New("not object")
	}
	seen := make(map[string]bool)
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return err
		}
		name, ok := kt.(string)
		if !ok || seen[name] {
			return errors.New("duplicate member")
		}
		seen[name] = true
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func decodeClaimsObject(b []byte) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	t, err := dec.Token()
	if err != nil {
		return nil, err
	}
	if d, ok := t.(json.Delim); !ok || d != '{' {
		return nil, errors.New("not object")
	}
	out := make(map[string]json.RawMessage)
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, ok := kt.(string)
		if !ok {
			return nil, errors.New("bad member")
		}
		if _, dup := out[name]; dup {
			return nil, errors.New("duplicate member")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		out[name] = raw
	}
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	return out, nil
}

func claimString(raw map[string]json.RawMessage, name string) (string, bool) {
	v, ok := raw[name]
	if !ok {
		return "", false
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", false
	}
	return s, true
}

func claimInt(raw map[string]json.RawMessage, name string) (int64, bool) {
	v, ok := raw[name]
	if !ok {
		return 0, false
	}
	var n int64
	if err := json.Unmarshal(v, &n); err != nil {
		return 0, false
	}
	return n, true
}

func groupsFromClaims(rawClaims map[string]json.RawMessage, claim string) ([]string, error) {
	v, ok := rawClaims[claim]
	if !ok {
		return nil, oidcErr("oidc_groups_malformed")
	}
	return parseGroups(v)
}

func parseGroups(v json.RawMessage) ([]string, error) {
	if len(v) > oidcGroupsBytes {
		return nil, oidcErr("oidc_groups_malformed")
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(v, &arr); err != nil || len(arr) > oidcMaxGroups {
		return nil, oidcErr("oidc_groups_malformed")
	}
	out := make([]string, 0, len(arr))
	total := 0
	for _, item := range arr {
		var s string
		if err := json.Unmarshal(item, &s); err != nil || len(s) < 1 || len(s) > oidcMaxGroupBytes {
			return nil, oidcErr("oidc_groups_malformed")
		}
		total += len(s)
		if total > oidcGroupsBytes {
			return nil, oidcErr("oidc_groups_malformed")
		}
		out = append(out, s)
	}
	return out, nil
}

func (o *OIDC) verifyIDToken(ctx context.Context, cfg ProviderConfig, tx *pendingTx, token string) (VerifiedClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	header, err := decodeClaimsObject(headerBytes)
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	if _, crit := header["crit"]; crit {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	if _, bad := header["jku"]; bad {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	if _, bad := header["x5u"]; bad {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	alg, ok := claimString(header, "alg")
	if !ok {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	algAllowed := false
	for _, a := range cfg.SigningAlgorithms {
		if a == alg {
			algAllowed = true
		}
	}
	switch alg {
	case SignRS256, SignES256, SignEdDSA:
	default:
		algAllowed = false
	}
	if !algAllowed {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	kid, ok := claimString(header, "kid")
	if !ok || len(kid) < 1 || len(kid) > 128 {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) < 1 {
		return VerifiedClaims{}, oidcErr("oidc_signature_invalid")
	}
	keys, err := o.fetchJWKS(ctx, tx.jwksURL, cfg.SigningAlgorithms)
	if err != nil {
		return VerifiedClaims{}, err
	}
	key, ok := keys[kid]
	if !ok {
		return VerifiedClaims{}, oidcErr("oidc_signature_invalid")
	}
	if !verifySignature(alg, key, []byte(parts[0]+"."+parts[1]), sig) {
		return VerifiedClaims{}, oidcErr("oidc_signature_invalid")
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	raw, err := decodeClaimsObject(payloadBytes)
	if err != nil {
		return VerifiedClaims{}, oidcErr("oidc_token_invalid")
	}
	iss, ok := claimString(raw, "iss")
	if !ok || iss != cfg.Issuer {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	now := o.now()
	exp, ok := claimInt(raw, "exp")
	if !ok {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	iat, ok := claimInt(raw, "iat")
	if !ok {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	if !now.Before(time.Unix(exp, 0)) || exp <= iat || time.Unix(iat, 0).After(now.Add(60*time.Second)) {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	if nbf, ok := claimInt(raw, "nbf"); ok && time.Unix(nbf, 0).After(now.Add(60*time.Second)) {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	// Audience: string or array of at most 8; client must be present; a
	// present azp must always be exact, and multiple audiences require it.
	var auds []string
	if s, ok := claimString(raw, "aud"); ok {
		auds = []string{s}
	} else if v, present := raw["aud"]; present {
		var arr []string
		if err := json.Unmarshal(v, &arr); err != nil || len(arr) > oidcMaxAudiences {
			return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
		}
		auds = arr
	} else {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	audOK := false
	for _, a := range auds {
		if a == cfg.ClientID {
			audOK = true
		}
	}
	azp, hasAZP := claimString(raw, "azp")
	if hasAZP && azp != cfg.ClientID {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	if len(auds) > 1 && !hasAZP {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	if !audOK {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	nonce, ok := claimString(raw, "nonce")
	if !ok || subtle.ConstantTimeCompare([]byte(nonce), []byte(tx.nonce)) != 1 {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	sub, ok := claimString(raw, "sub")
	if !ok || len(sub) < 1 || len(sub) > 255 || !utf8Valid(sub) {
		return VerifiedClaims{}, oidcErr("oidc_claims_invalid")
	}
	return VerifiedClaims{Issuer: iss, Subject: sub, ExpiresAt: time.Unix(exp, 0).UTC(), raw: raw}, nil
}

func utf8Valid(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func (o *OIDC) fetchUserInfoGroups(ctx context.Context, cfg ProviderConfig, tx *pendingTx, accessToken, wantSubject string) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, tx.userInfoURL, nil)
	if err != nil {
		return nil, oidcErr("oidc_userinfo_invalid")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := o.client().Do(req)
	if err != nil {
		return nil, oidcErr("oidc_unavailable")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, oidcErr("oidc_userinfo_invalid")
	}
	b, err := readBounded(resp.Body, oidcTokenBytes)
	if err != nil {
		return nil, oidcErr("oidc_userinfo_invalid")
	}
	raw, err := decodeClaimsObject(b)
	if err != nil {
		return nil, oidcErr("oidc_userinfo_invalid")
	}
	sub, ok := claimString(raw, "sub")
	if !ok || sub != wantSubject {
		return nil, oidcErr("oidc_userinfo_invalid")
	}
	return groupsFromClaims(raw, cfg.GroupClaim)
}
