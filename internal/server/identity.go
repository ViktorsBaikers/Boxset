package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// identityStore resolves the attached identity owner or refuses recovering:
// an unattached store never answers a fabricated success.
func (s *Server) identityStore() (*auth.IdentityStore, error) {
	b := s.backend.Load()
	if b == nil || b.Identity == nil {
		return nil, auth.ErrIdentityUnavailable
	}
	return b.Identity, nil
}

func (s *Server) ListIdentityProviders(ctx context.Context) ([]auth.ProviderRecord, error) {
	store, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	return store.ListProviders(ctx)
}

func (s *Server) ListPublicIdentityProviders(ctx context.Context) ([]auth.ProviderRecord, error) {
	store, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	return store.ListProviders(ctx)
}

func (s *Server) CreateIdentityProvider(ctx context.Context, actor auth.Actor, in auth.ProviderCreate) (auth.ProviderRecord, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.ProviderRecord{}, err
	}
	rec, _, err := store.CreateProvider(ctx, actor, in, s)
	return rec, err
}

func (s *Server) ConfigureIdentityProvider(ctx context.Context, actor auth.Actor, id int64, in auth.ProviderConfigure) (auth.ProviderRecord, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.ProviderRecord{}, err
	}
	rec, _, err := store.ConfigureProvider(ctx, actor, id, in, s)
	return rec, err
}

func (s *Server) ListIdentityBindings(ctx context.Context, userID int64) ([]auth.Binding, error) {
	store, err := s.identityStore()
	if err != nil {
		return nil, err
	}
	return store.ListBindings(ctx, userID)
}

func (s *Server) BindIdentity(ctx context.Context, actor auth.Actor, in auth.ProviderBind) (auth.Binding, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.Binding{}, err
	}
	binding, _, err := store.Bind(ctx, actor, in, s)
	return binding, err
}

func (s *Server) UnbindIdentity(ctx context.Context, actor auth.Actor, id int64, in auth.ProviderUnbind) (auth.Binding, error) {
	store, err := s.identityStore()
	if err != nil {
		return auth.Binding{}, err
	}
	binding, _, err := store.Unbind(ctx, actor, id, in, s)
	return binding, err
}

// identityReturnCookieName carries the provider id and validated return
// path from Start to the provider's callback redirect, which reaches the
// callback with no body and no trusted query beyond code/state.
const identityReturnCookieName = "boxset-oidc-return"

func identityReturnCookieValue(providerID int64, returnPath string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(providerID, 10) + "\n" + returnPath))
}

func parseIdentityReturnCookie(value string) (int64, string, bool) {
	b, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return 0, "", false
	}
	idText, path, found := strings.Cut(string(b), "\n")
	if !found {
		return 0, "", false
	}
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id <= 0 || !auth.ValidReturnPath(path) {
		return 0, "", false
	}
	return id, path, true
}

func (s *Server) identityCallbackURI(r *http.Request) string {
	return "https://" + r.Host + s.base + api.Prefix + "/identity/callback"
}

// StartIdentity begins one provider sign-in. The redirect URI is derived
// from this request's host (the RP admits https callbacks only); the
// in-memory pending transaction is single-consumed by the callback.
func (s *Server) StartIdentity(ctx context.Context, providerID int64, returnPath string) (string, string, error) {
	store, err := s.identityStore()
	if err != nil {
		return "", "", err
	}
	if store.RP == nil {
		return "", "", auth.ErrIdentityUnavailable
	}
	b := s.backend.Load()
	r, ok := ctx.Value(requestKey{}).(*http.Request)
	if !ok || r == nil {
		return "", "", auth.ErrIdentityUnavailable
	}
	cfg, found, err := store.LoadProviderConfig(ctx, providerID)
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", auth.ErrIdentityNotFound
	}
	url, err := store.RP.Start(ctx, cfg, s.identityCallbackURI(r), returnPath)
	if err != nil {
		return "", "", err
	}
	cookie := &http.Cookie{
		Name: identityReturnCookieName, Value: identityReturnCookieValue(providerID, returnPath),
		Path: s.base + "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 300,
	}
	if secureRequest(r, b.TrustedProxies) {
		cookie.Secure = true
	}
	return url, cookie.String(), nil
}

// CompleteIdentity finishes one provider sign-in at the callback: consume
// the pending transaction, verify the assertion, resolve the explicit
// binding and mint the bound local session. Every refusal redirects to the
// sign-in page carrying only its closed reason code; nothing is created.
func (s *Server) CompleteIdentity(ctx context.Context, code, state string) (string, string, error) {
	store, err := s.identityStore()
	if err != nil {
		return "", "", err
	}
	b := s.backend.Load()
	r, ok := ctx.Value(requestKey{}).(*http.Request)
	if !ok || r == nil || b.Sessions == nil || store.RP == nil {
		return "", "", api.NewProblem(503, "recovering")
	}
	refuse := func(reason string) (string, string, error) {
		return s.base + "/sign-in?identity_error=" + reason, "", nil
	}
	cookie, err := r.Cookie(identityReturnCookieName)
	if err != nil {
		return refuse("oidc_transaction_invalid")
	}
	providerID, returnPath, valid := parseIdentityReturnCookie(cookie.Value)
	if !valid {
		return refuse("oidc_transaction_invalid")
	}
	cfg, found, err := store.LoadProviderConfig(ctx, providerID)
	if err != nil {
		return "", "", api.NewProblem(502, "oidc_unavailable")
	}
	if !found {
		return refuse("oidc_transaction_invalid")
	}
	claims, err := store.RP.Complete(ctx, cfg, auth.Callback{Code: code, State: state}, s.identityCallbackURI(r))
	if err != nil {
		return refuse(identityRefusalCode(err))
	}
	resolution, err := store.Resolve(ctx, cfg, claims)
	if err != nil {
		return refuse(identityRefusalCode(err))
	}
	sess, token, err := b.Sessions.LoginBoundUser(ctx, resolution.UserID, resolution.EffectiveRole, claims.ExpiresAt)
	if err != nil {
		return refuse(identityRefusalCode(err))
	}
	return s.base + returnPath, s.sessionCookie(r, b, sess.InstallationID, token, sess.ExpiresAt).String(), nil
}

func identityRefusalCode(err error) string {
	var refusal *auth.IdentityRefusal
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	var oidcErr *auth.OIDCErr
	if errors.As(err, &oidcErr) {
		return oidcErr.Code
	}
	if errors.Is(err, auth.ErrCredentialsInvalid) || errors.Is(err, auth.ErrBoundUserNotFound) {
		return "credentials_invalid"
	}
	if err != nil && err.Error() == "identity_config_invalid" {
		return "identity_config_invalid"
	}
	return "oidc_unavailable"
}

// outboundRoundTripper adapts the shared outbound client to the http.Client
// the OIDC relying party sends through. Only the request body, content
// type and Authorization header (as the outbound credential) cross; every
// refusal surfaces as its closed reason token, never a URL or host.
type outboundRoundTripper struct{ client *outbound.Client }

func oidcHTTPClient(c *outbound.Client) *http.Client {
	if c == nil {
		return nil
	}
	return &http.Client{Transport: outboundRoundTripper{client: c}}
}

func (t outboundRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		b, err := io.ReadAll(io.LimitReader(req.Body, 1<<20))
		if err != nil {
			return nil, err
		}
		body = b
	}
	port := 443
	if req.URL.Port() != "" {
		port, _ = strconv.Atoi(req.URL.Port())
	} else if req.URL.Scheme == "http" {
		port = 80
	}
	target := &outbound.Target{
		ID:      "identity:" + req.URL.Hostname(),
		Origin:  outbound.Origin{Scheme: req.URL.Scheme, Host: req.URL.Hostname(), Port: port},
		Private: true,
	}
	authz := req.Header.Get("Authorization")
	if authz != "" {
		target.Credential = &outbound.Credential{
			Header: "Authorization",
			Value:  func(context.Context) ([]byte, error) { return []byte(authz), nil },
		}
	}
	scopeSum := sha256.Sum256([]byte(req.Method + "\n" + req.URL.String() + "\n" + string(body) + "\n" + authz))
	scope := hex.EncodeToString(scopeSum[:])[:32]
	resp, err := t.client.Do(req.Context(), outbound.Op{
		Name:               "identity",
		Target:             target,
		Method:             req.Method,
		URL:                req.URL,
		Body:               string(body),
		ContentType:        req.Header.Get("Content-Type"),
		Safe:               req.Method == http.MethodGet || req.Method == http.MethodHead,
		Representation:     scope,
		CredentialIdentity: scope,
	}, nil)
	if err != nil {
		var refused *outbound.Error
		if errors.As(err, &refused) {
			return nil, fmt.Errorf("oidc outbound refused: %s", refused.Reason)
		}
		return nil, fmt.Errorf("oidc outbound refused")
	}
	header := resp.Header.Clone()
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", resp.Status, http.StatusText(resp.Status)),
		StatusCode:    resp.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(resp.Body)),
		ContentLength: int64(len(resp.Body)),
		Request:       req,
	}, nil
}
