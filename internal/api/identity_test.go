package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// identityFakeService answers the identity capability with one provider
// whose in-memory config still carries its client secret, so the handlers
// are proved never to serialize it on any route.
type identityFakeService struct{ fakeService }

func identityRecord() auth.ProviderRecord {
	return auth.ProviderRecord{
		Config: auth.ProviderConfig{
			ID: 7, Revision: 1, GroupMapRevision: 1, Enabled: true,
			Kind: auth.ProviderKeycloak, DisplayName: "Household Keycloak",
			Issuer: "https://idp.example.test/realms/household", ClientID: "boxset",
			ClientSecret: "shh-secret", TokenAuthStyle: auth.TokenAuthClientSecretBasic,
			GroupSource: auth.GroupSourceIDToken, GroupClaim: "groups",
			Scopes: []string{"openid"}, SigningAlgorithms: []string{auth.SignRS256},
			GroupMap:               []auth.GroupMapping{{Group: "admins", Role: auth.RoleAdmin}},
			ProviderArtifactDigest: strings.Repeat("a", 64),
		},
		CredentialConfigured: true,
	}
}

func (identityFakeService) ListIdentityProviders(context.Context) ([]auth.ProviderRecord, error) {
	return []auth.ProviderRecord{identityRecord()}, nil
}
func (identityFakeService) CreateIdentityProvider(_ context.Context, _ auth.Actor, _ auth.ProviderCreate) (auth.ProviderRecord, error) {
	return identityRecord(), nil
}
func (identityFakeService) ConfigureIdentityProvider(_ context.Context, _ auth.Actor, _ int64, _ auth.ProviderConfigure) (auth.ProviderRecord, error) {
	rec := identityRecord()
	rec.Config.Revision = 2
	return rec, nil
}
func (identityFakeService) ListPublicIdentityProviders(context.Context) ([]auth.ProviderRecord, error) {
	return []auth.ProviderRecord{identityRecord()}, nil
}
func (identityFakeService) ListIdentityBindings(context.Context, int64) ([]auth.Binding, error) {
	return []auth.Binding{{ID: 3, Revision: 1, UserID: 1, ProviderID: 7, Issuer: "https://idp.example.test/realms/household", Subject: "user-1", Enabled: true}}, nil
}
func (identityFakeService) BindIdentity(_ context.Context, _ auth.Actor, _ auth.ProviderBind) (auth.Binding, error) {
	return auth.Binding{ID: 3, Revision: 1, UserID: 1, ProviderID: 7, Issuer: "https://idp.example.test/realms/household", Subject: "user-1", Enabled: true}, nil
}
func (identityFakeService) UnbindIdentity(_ context.Context, _ auth.Actor, _ int64, _ auth.ProviderUnbind) (auth.Binding, error) {
	return auth.Binding{ID: 3, Revision: 2, UserID: 1, ProviderID: 7, Issuer: "https://idp.example.test/realms/household", Subject: "user-1"}, nil
}
func (identityFakeService) RelinkIdentity(_ context.Context, _ auth.Actor, id int64, in auth.ProviderRelink) (auth.Binding, error) {
	return auth.Binding{ID: id, Revision: in.ExpectedRevision + 1, UserID: in.UserID, ProviderID: 7, Issuer: "https://idp.example.test/realms/household", Subject: "user-1", Enabled: true}, nil
}
func (identityFakeService) ObserveIdentity(context.Context, int64, int) (auth.BindingObservation, error) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	latest := auth.Observation{ID: 9, Revision: 1, BindingID: 3, BindingRevision: 1, GroupMapRevision: 1, ProviderConfigRevision: 1, ObservedAt: now, ValidUntil: now.Add(time.Hour), MappedRole: auth.RoleAdmin, State: "valid"}
	return auth.BindingObservation{
		Binding:         auth.Binding{ID: 3, Revision: 1, UserID: 1, ProviderID: 7, Issuer: "https://idp.example.test/realms/household", Subject: "user-1", Enabled: true},
		ProviderEnabled: true, LocalRole: auth.RoleAdmin, EffectiveRole: auth.RoleAdmin,
		State: "valid", Latest: &latest, Observations: []auth.Observation{latest},
	}, nil
}
func (identityFakeService) GetIdentityForward(context.Context) (auth.ForwardConfig, bool, error) {
	return auth.ForwardConfig{}, false, nil
}
func (identityFakeService) ConfigureIdentityForward(_ context.Context, _ auth.Actor, in auth.ForwardConfigure) (auth.ForwardConfig, error) {
	cfg := in.Config
	cfg.ID, cfg.Revision, cfg.GroupMapRevision = 1, 1, 1
	return cfg, nil
}
func (identityFakeService) BindForwardIdentity(_ context.Context, _ auth.Actor, in auth.ForwardBind) (auth.Binding, error) {
	return auth.Binding{ID: 4, Revision: 1, UserID: in.UserID, SourceKind: "forward", ForwardConfigID: 1, ForwardConfigRevision: 1, Issuer: "https://auth.example.test", Subject: in.Subject, Enabled: true}, nil
}
func (identityFakeService) StartIdentity(context.Context, int64, string) (string, string, error) {
	return "https://idp.example.test/authorize?state=x", "boxset-oidc-return=abc; Path=/; HttpOnly", nil
}
func (identityFakeService) CompleteIdentity(context.Context, string, string) (string, string, error) {
	return "/library", "boxset=synthetic; Path=/; HttpOnly", nil
}

func identityRequest(t *testing.T, method, target, body string, rights []string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, identityFakeService{})
	r := httptest.NewRequest(method, Prefix+target, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	ctx := auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})
	ctx = auth.WithActor(ctx, auth.ActorOf(auth.Session{Credential: "cookie", User: auth.User{ID: 1}}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r.WithContext(ctx))
	return w
}

var identityManageRights = []string{auth.RightIdentityManage}

const identityProviderBody = `{
  "requestId":"req-1","enabled":true,"kind":"keycloak","displayName":"Household Keycloak",
  "issuer":"https://idp.example.test/realms/household","clientId":"boxset","clientSecret":"shh-secret",
  "authStyle":"client_secret_basic","groupSource":"id_token","groupClaim":"groups",
  "scopes":["openid"],"signingAlgorithms":["RS256"],
  "groupMappings":[{"group":"admins","role":"admin"}]
}`

func TestIdentityProviderSecretMasked(t *testing.T) {
	w := identityRequest(t, http.MethodPost, "/identity/providers", identityProviderBody, identityManageRights)
	if w.Code != 201 {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	if strings.Contains(body, "shh-secret") || strings.Contains(body, "clientSecret") {
		t.Fatalf("create response leaks the client secret: %s", body)
	}
	var provider IdentityProvider
	if err := json.Unmarshal(w.Body.Bytes(), &provider); err != nil {
		t.Fatal(err)
	}
	if provider.ID != 7 || !provider.CredentialConfigured || provider.Revision != 1 {
		t.Fatalf("provider = %+v", provider)
	}
	w = identityRequest(t, http.MethodGet, "/identity/providers", "", identityManageRights)
	if w.Code != 200 || strings.Contains(w.Body.String(), "shh-secret") {
		t.Fatalf("list status=%d body=%s", w.Code, w.Body.String())
	}
}

func TestIdentityProviderRightRequired(t *testing.T) {
	w := identityRequest(t, http.MethodPost, "/identity/providers", identityProviderBody, []string{auth.RightUsersRead})
	if w.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
	}
}

func TestIdentityBindAndUnbind(t *testing.T) {
	w := identityRequest(t, http.MethodPost, "/identity/bindings",
		`{"requestId":"req-bind","providerId":7,"userId":1,"subject":"user-1"}`, identityManageRights)
	if w.Code != 201 {
		t.Fatalf("bind status=%d body=%s", w.Code, w.Body.String())
	}
	var binding IdentityBinding
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.ID != 3 || binding.ProviderID == nil || *binding.ProviderID != 7 || !binding.Enabled {
		t.Fatalf("binding = %+v", binding)
	}
	w = identityRequest(t, http.MethodPost, "/identity/bindings/3/unbind",
		`{"requestId":"req-unbind","expectedRevision":1}`, identityManageRights)
	if w.Code != 200 {
		t.Fatalf("unbind status=%d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.Enabled || binding.Revision != 2 {
		t.Fatalf("unbound = %+v", binding)
	}
}

func TestIdentityStartAndCallbackRedirect(t *testing.T) {
	w := identityRequest(t, http.MethodPost, "/identity/start",
		`{"providerId":7,"returnPath":"/library"}`, nil)
	if w.Code != 200 {
		t.Fatalf("start status=%d body=%s", w.Code, w.Body.String())
	}
	var started struct {
		AuthorizationURL string `json:"authorizationUrl"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &started); err != nil {
		t.Fatal(err)
	}
	if started.AuthorizationURL != "https://idp.example.test/authorize?state=x" {
		t.Fatalf("authorizationUrl = %q", started.AuthorizationURL)
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "boxset-oidc-return=") {
		t.Fatalf("start Set-Cookie = %q", w.Header().Get("Set-Cookie"))
	}

	w = identityRequest(t, http.MethodGet, "/identity/callback?code=the-code&state="+strings.Repeat("s", 43), "", nil)
	if w.Code != http.StatusFound {
		t.Fatalf("callback status=%d body=%s, want 302", w.Code, w.Body.String())
	}
	if w.Header().Get("Location") != "/library" {
		t.Fatalf("callback Location = %q", w.Header().Get("Location"))
	}
	if !strings.Contains(w.Header().Get("Set-Cookie"), "boxset=") {
		t.Fatalf("callback Set-Cookie = %q", w.Header().Get("Set-Cookie"))
	}
}

func TestIdentityRelinkAndObserve(t *testing.T) {
	w := identityRequest(t, http.MethodPost, "/identity/bindings/3/relink",
		`{"requestId":"req-relink","expectedRevision":2,"userId":9}`, identityManageRights)
	if w.Code != 200 {
		t.Fatalf("relink status=%d body=%s", w.Code, w.Body.String())
	}
	var binding IdentityBinding
	if err := json.Unmarshal(w.Body.Bytes(), &binding); err != nil {
		t.Fatal(err)
	}
	if binding.ID != 3 || binding.Revision != 3 || binding.UserID != 9 || !binding.Enabled {
		t.Fatalf("relinked = %+v", binding)
	}
	w = identityRequest(t, http.MethodPost, "/identity/bindings/3/relink",
		`{"requestId":"req-relink-2","expectedRevision":3,"userId":9}`, []string{auth.RightUsersRead})
	if w.Code != http.StatusForbidden {
		t.Fatalf("relink without right status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	w = identityRequest(t, http.MethodGet, "/identity/bindings/3/observation", "", identityManageRights)
	if w.Code != 200 {
		t.Fatalf("observe status=%d body=%s", w.Code, w.Body.String())
	}
	var obs IdentityBindingObservation
	if err := json.Unmarshal(w.Body.Bytes(), &obs); err != nil {
		t.Fatal(err)
	}
	if obs.State != "valid" || obs.LocalRole != auth.RoleAdmin || obs.EffectiveRole != auth.RoleAdmin ||
		obs.Latest == nil || obs.Latest.State != "valid" || len(obs.Observations) != 1 {
		t.Fatalf("observation = %+v", obs)
	}
	if strings.Contains(w.Body.String(), "groups") && strings.Contains(w.Body.String(), "admins") {
		t.Fatalf("observation leaks group names: %s", w.Body.String())
	}
}

const identityForwardBody = `{
  "requestId":"req-fwd-api","enabled":true,"issuer":"https://auth.example.test",
  "trustedPeers":["127.0.0.1/32"],"subjectHeader":"X-Forwarded-User",
  "groupsHeader":"X-Forwarded-Groups","groupsEncoding":"json_array",
  "groupMappings":[{"group":"family","role":"member"}]
}`

func TestIdentityForwardAbsentAndConfigure(t *testing.T) {
	w := identityRequest(t, http.MethodGet, "/identity/forward", "", identityManageRights)
	if w.Code != 200 {
		t.Fatalf("get forward status=%d body=%s", w.Code, w.Body.String())
	}
	var forward IdentityForward
	if err := json.Unmarshal(w.Body.Bytes(), &forward); err != nil {
		t.Fatal(err)
	}
	if forward.State != "absent" || forward.Config != nil {
		t.Fatalf("absent forward = %+v, want no fabricated config", forward)
	}
	w = identityRequest(t, http.MethodPut, "/identity/forward", identityForwardBody, identityManageRights)
	if w.Code != http.StatusForbidden {
		t.Fatalf("configure without providers:manage status=%d body=%s, want 403", w.Code, w.Body.String())
	}
	both := []string{auth.RightIdentityManage, auth.RightProvidersManage}
	w = identityRequest(t, http.MethodPut, "/identity/forward", identityForwardBody, both)
	if w.Code != 200 {
		t.Fatalf("configure status=%d body=%s", w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), &forward); err != nil {
		t.Fatal(err)
	}
	if forward.State != "current" || forward.Config == nil || forward.Config.Revision != 1 || forward.Config.Issuer != "https://auth.example.test" {
		t.Fatalf("saved forward = %+v", forward)
	}
}
