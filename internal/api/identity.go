package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/danielgtaylor/huma/v2"
)

// IdentityService is the federated-identity capability. The composition
// supplies it when the identity store is attached; a service without it
// answers 503 recovering on identity routes instead of a fabricated success.
type IdentityService interface {
	ListIdentityProviders(ctx context.Context) ([]auth.ProviderRecord, error)
	CreateIdentityProvider(ctx context.Context, actor auth.Actor, in auth.ProviderCreate) (auth.ProviderRecord, error)
	ConfigureIdentityProvider(ctx context.Context, actor auth.Actor, id int64, in auth.ProviderConfigure) (auth.ProviderRecord, error)
	ListIdentityBindings(ctx context.Context, userID int64) ([]auth.Binding, error)
	BindIdentity(ctx context.Context, actor auth.Actor, in auth.ProviderBind) (auth.Binding, error)
	ListPublicIdentityProviders(ctx context.Context) ([]auth.ProviderRecord, error)
	UnbindIdentity(ctx context.Context, actor auth.Actor, id int64, in auth.ProviderUnbind) (auth.Binding, error)
	RelinkIdentity(ctx context.Context, actor auth.Actor, id int64, in auth.ProviderRelink) (auth.Binding, error)
	ObserveIdentity(ctx context.Context, bindingID int64, limit int) (auth.BindingObservation, error)
	GetIdentityForward(ctx context.Context) (auth.ForwardConfig, bool, error)
	ConfigureIdentityForward(ctx context.Context, actor auth.Actor, in auth.ForwardConfigure) (auth.ForwardConfig, error)
	BindForwardIdentity(ctx context.Context, actor auth.Actor, in auth.ForwardBind) (auth.Binding, error)
	StartIdentity(ctx context.Context, providerID int64, returnPath string) (authorizationURL, returnCookie string, err error)
	CompleteIdentity(ctx context.Context, code, state string) (location, setCookie string, err error)
}

type IdentityGroupMapping struct {
	Group string `json:"group" minLength:"1" maxLength:"256"`
	Role  string `json:"role" enum:"admin,member,viewer"`
}

// IdentityProvider is one configured provider as the API exposes it. There
// is deliberately no client-secret member at any depth: the credential's
// presence is reported by credentialConfigured only.
type IdentityProvider struct {
	ID                     int64                  `json:"id" minimum:"1"`
	Revision               int64                  `json:"revision" minimum:"1"`
	GroupMapRevision       int64                  `json:"groupMapRevision" minimum:"1"`
	Enabled                bool                   `json:"enabled"`
	Kind                   string                 `json:"kind" enum:"authelia,authentik,keycloak,pocket_id"`
	DisplayName            string                 `json:"displayName" minLength:"1" maxLength:"128"`
	Issuer                 string                 `json:"issuer" minLength:"1" maxLength:"2048"`
	ClientID               string                 `json:"clientId" minLength:"1" maxLength:"256"`
	TokenAuthStyle         string                 `json:"authStyle" enum:"none,client_secret_basic,client_secret_post"`
	GroupSource            string                 `json:"groupSource" enum:"id_token,userinfo"`
	GroupClaim             string                 `json:"groupClaim" minLength:"1" maxLength:"128"`
	UserInfoURL            string                 `json:"userInfoUrl,omitempty" maxLength:"2048"`
	Scopes                 []string               `json:"scopes" maxItems:"8" nullable:"false"`
	SigningAlgorithms      []string               `json:"signingAlgorithms" maxItems:"3" nullable:"false"`
	GroupMappings          []IdentityGroupMapping `json:"groupMappings" maxItems:"256" nullable:"false"`
	ProviderArtifactDigest string                 `json:"providerArtifactDigest" pattern:"^[0-9a-f]{64}$"`
	CredentialConfigured   bool                   `json:"credentialConfigured"`
}

type IdentityProviderInput struct {
	RequestID              string                 `json:"requestId" minLength:"1" maxLength:"128"`
	ExpectedRevision       *int64                 `json:"expectedRevision,omitempty" minimum:"1"`
	Enabled                bool                   `json:"enabled"`
	Kind                   string                 `json:"kind" enum:"authelia,authentik,keycloak,pocket_id"`
	DisplayName            string                 `json:"displayName" minLength:"1" maxLength:"128"`
	Issuer                 string                 `json:"issuer" minLength:"1" maxLength:"2048"`
	ClientID               string                 `json:"clientId" minLength:"1" maxLength:"256"`
	ClientSecret           string                 `json:"clientSecret,omitempty" maxLength:"1024" writeOnly:"true"`
	TokenAuthStyle         string                 `json:"authStyle" enum:"none,client_secret_basic,client_secret_post"`
	GroupSource            string                 `json:"groupSource" enum:"id_token,userinfo"`
	GroupClaim             string                 `json:"groupClaim" minLength:"1" maxLength:"128"`
	UserInfoURL            string                 `json:"userInfoUrl,omitempty" maxLength:"2048"`
	Scopes                 []string               `json:"scopes" minItems:"1" maxItems:"8"`
	SigningAlgorithms      []string               `json:"signingAlgorithms" minItems:"1" maxItems:"3"`
	GroupMappings          []IdentityGroupMapping `json:"groupMappings,omitempty" maxItems:"256"`
	ProviderArtifactDigest string                 `json:"providerArtifactDigest,omitempty" pattern:"^([0-9a-f]{64})?$"`
}

// IdentityPublicProvider is the sign-in page's view of one enabled
// provider: identity and display name only, nothing about its config.
type IdentityPublicProvider struct {
	ID          int64  `json:"id" minimum:"1"`
	DisplayName string `json:"displayName" minLength:"1" maxLength:"128"`
}
type IdentityPublicProviderPage struct {
	Items []IdentityPublicProvider `json:"items" maxItems:"500" nullable:"false"`
}
type IdentityPublicProvidersOutput struct{ Body IdentityPublicProviderPage }

type IdentityProviderPage struct {
	Items []IdentityProvider `json:"items" maxItems:"500" nullable:"false"`
}
type IdentityProviderListOutput struct{ Body IdentityProviderPage }
type IdentityProviderCreateInput struct{ Body IdentityProviderInput }
type IdentityProviderCreateOutput struct {
	Status int
	Body   IdentityProvider
}
type IdentityProviderPatchInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body IdentityProviderInput
}
type IdentityProviderPatchOutput struct{ Body IdentityProvider }

type IdentityBinding struct {
	ID                     int64  `json:"id" minimum:"1"`
	Revision               int64  `json:"revision" minimum:"1"`
	UserID                 int64  `json:"userId" minimum:"1"`
	SourceKind             string `json:"sourceKind" enum:"oidc,forward"`
	ProviderID             *int64 `json:"providerId,omitempty" minimum:"1"`
	ProviderConfigRevision *int64 `json:"providerConfigRevision,omitempty" minimum:"1"`
	ForwardConfigID        *int64 `json:"forwardConfigId,omitempty" minimum:"1"`
	ForwardConfigRevision  *int64 `json:"forwardConfigRevision,omitempty" minimum:"1"`
	Issuer                 string `json:"issuer" minLength:"1" maxLength:"2048"`
	Subject                string `json:"subject" minLength:"1" maxLength:"255"`
	Enabled                bool   `json:"enabled"`
}
type IdentityBindingPage struct {
	Items []IdentityBinding `json:"items" maxItems:"500" nullable:"false"`
}
type IdentityBindingsInput struct {
	UserID int64 `query:"userId" minimum:"1"`
}
type IdentityBindingsOutput struct{ Body IdentityBindingPage }
type IdentityBindInput struct {
	RequestID       string `json:"requestId" minLength:"1" maxLength:"128"`
	ProviderID      *int64 `json:"providerId,omitempty" minimum:"1"`
	ForwardConfigID *int64 `json:"forwardConfigId,omitempty" minimum:"1"`
	UserID          int64  `json:"userId" minimum:"1"`
	Subject         string `json:"subject" minLength:"1" maxLength:"255"`
}
type IdentityBindBody struct{ Body IdentityBindInput }
type IdentityBindOutput struct {
	Status int
	Body   IdentityBinding
}
type IdentityUnbindInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		RequestID        string `json:"requestId" minLength:"1" maxLength:"128"`
		ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
	}
}
type IdentityUnbindOutput struct{ Body IdentityBinding }

type IdentityRelinkInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		RequestID        string `json:"requestId" minLength:"1" maxLength:"128"`
		ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
		UserID           int64  `json:"userId" minimum:"1"`
	}
}
type IdentityRelinkOutput struct{ Body IdentityBinding }

// IdentityObservation is one retained verified-assertion observation in
// bounded form: lease bounds and mapped role only, never group names or
// claim material.
type IdentityObservation struct {
	ID                     int64     `json:"id" minimum:"1"`
	Revision               int64     `json:"revision" minimum:"1"`
	BindingID              int64     `json:"bindingId" minimum:"1"`
	BindingRevision        int64     `json:"bindingRevision" minimum:"1"`
	GroupMapRevision       int64     `json:"groupMapRevision" minimum:"1"`
	ProviderConfigRevision int64     `json:"providerConfigRevision" minimum:"0"`
	ObservedAt             time.Time `json:"observedAt" format:"date-time"`
	ValidUntil             time.Time `json:"validUntil" format:"date-time"`
	MappedRole             string    `json:"mappedRole,omitempty" maxLength:"16"`
	State                  string    `json:"state" enum:"valid,no_role,unavailable,revoked"`
}

// IdentityBindingObservation is the current identity state of one binding.
// State is valid only while the latest observation still grants; the local
// role is the account ceiling and is never rewritten by a group map.
type IdentityBindingObservation struct {
	Binding         IdentityBinding       `json:"binding"`
	ProviderEnabled bool                  `json:"providerEnabled"`
	LocalRole       string                `json:"localRole" enum:"admin,member,viewer"`
	EffectiveRole   string                `json:"effectiveRole,omitempty" enum:"admin,member,viewer"`
	State           string                `json:"state" enum:"valid,no_role,unavailable,revoked,expired,unbound,unobserved"`
	Latest          *IdentityObservation  `json:"latest,omitempty"`
	Observations    []IdentityObservation `json:"observations" maxItems:"100" nullable:"false"`
}
type IdentityObserveInput struct {
	ID    int64 `path:"id" minimum:"1"`
	Limit int   `query:"limit" minimum:"1" maximum:"100" default:"20"`
}
type IdentityObserveOutput struct{ Body IdentityBindingObservation }

type IdentityStartInput struct {
	ProviderID int64  `json:"providerId" minimum:"1"`
	ReturnPath string `json:"returnPath" minLength:"1" maxLength:"1024"`
}
type IdentityStartBody struct{ Body IdentityStartInput }
type IdentityStartOutput struct {
	SetCookie string `header:"Set-Cookie"`
	Body      struct {
		AuthorizationURL string `json:"authorizationUrl" maxLength:"4096"`
	}
}
type IdentityCallbackInput struct {
	Code  string `query:"code" maxLength:"4096"`
	State string `query:"state" maxLength:"128"`
}
type IdentityCallbackOutput struct {
	Status    int
	Location  string `header:"Location"`
	SetCookie string `header:"Set-Cookie"`
}

func identityProviderOf(rec auth.ProviderRecord) IdentityProvider {
	cfg := rec.Config
	mappings := make([]IdentityGroupMapping, 0, len(cfg.GroupMap))
	for _, m := range cfg.GroupMap {
		mappings = append(mappings, IdentityGroupMapping{Group: m.Group, Role: m.Role})
	}
	scopes := cfg.Scopes
	if scopes == nil {
		scopes = []string{}
	}
	algs := cfg.SigningAlgorithms
	if algs == nil {
		algs = []string{}
	}
	return IdentityProvider{
		ID: cfg.ID, Revision: cfg.Revision, GroupMapRevision: cfg.GroupMapRevision,
		Enabled: cfg.Enabled, Kind: cfg.Kind, DisplayName: cfg.DisplayName,
		Issuer: cfg.Issuer, ClientID: cfg.ClientID, TokenAuthStyle: cfg.TokenAuthStyle,
		GroupSource: cfg.GroupSource, GroupClaim: cfg.GroupClaim, UserInfoURL: cfg.UserInfoURL,
		Scopes: scopes, SigningAlgorithms: algs, GroupMappings: mappings,
		ProviderArtifactDigest: cfg.ProviderArtifactDigest,
		CredentialConfigured:   rec.CredentialConfigured,
	}
}

func identityBindingOf(b auth.Binding) IdentityBinding {
	kind := b.SourceKind
	if kind == "" {
		kind = "oidc"
	}
	out := IdentityBinding{
		ID: b.ID, Revision: b.Revision, UserID: b.UserID, SourceKind: kind, Issuer: b.Issuer,
		Subject: b.Subject, Enabled: b.Enabled,
	}
	if b.ProviderID > 0 {
		id := b.ProviderID
		out.ProviderID = &id
	}
	if b.ProviderConfigRevision > 0 {
		rev := b.ProviderConfigRevision
		out.ProviderConfigRevision = &rev
	}
	if b.ForwardConfigID > 0 {
		id := b.ForwardConfigID
		out.ForwardConfigID = &id
	}
	if b.ForwardConfigRevision > 0 {
		rev := b.ForwardConfigRevision
		out.ForwardConfigRevision = &rev
	}
	return out
}

func identityConfigOf(in IdentityProviderInput, id, expectedRevision int64) auth.ProviderConfig {
	cfg := auth.ProviderConfig{
		ID: id, Revision: expectedRevision, Enabled: in.Enabled, Kind: in.Kind,
		DisplayName: in.DisplayName, Issuer: in.Issuer, ClientID: in.ClientID,
		ClientSecret: in.ClientSecret, TokenAuthStyle: in.TokenAuthStyle,
		GroupSource: in.GroupSource, GroupClaim: in.GroupClaim, UserInfoURL: in.UserInfoURL,
		Scopes: in.Scopes, SigningAlgorithms: in.SigningAlgorithms,
		ProviderArtifactDigest: in.ProviderArtifactDigest,
	}
	for _, m := range in.GroupMappings {
		cfg.GroupMap = append(cfg.GroupMap, auth.GroupMapping{Group: m.Group, Role: m.Role})
	}
	return cfg
}

func (h *handlers) identityService() (IdentityService, error) {
	svc, ok := h.svc.(IdentityService)
	if !ok || svc == nil {
		return nil, NewProblem(503, "recovering")
	}
	return svc, nil
}

func (h *handlers) identityActor(ctx context.Context) (auth.Actor, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightIdentityManage) {
		return auth.Actor{}, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(401, "credential_invalid")
	}
	return actor, nil
}

func identityProblem(err error) error {
	var conflict *auth.RevisionConflict
	switch {
	case errors.Is(err, auth.ErrIdentityConflict):
		return NewProblem(409, "identity_conflict")
	case errors.As(err, &conflict):
		return NewProblem(409, "revision_conflict")
	case errors.Is(err, auth.ErrIdentityNotFound):
		return NewProblem(404, "identity_not_found")
	case errors.Is(err, auth.ErrUserNotFound):
		return NewProblem(422, "user_not_found")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(403, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(401, "credential_invalid")
	case errors.Is(err, auth.ErrIdentityUnavailable):
		return NewProblem(503, "recovering")
	case err != nil && err.Error() == "forward_config_invalid":
		return NewProblem(422, "forward_config_invalid")
	case err != nil && (err.Error() == "secret_required" || err.Error() == "identity_config_invalid"):
		if err.Error() == "secret_required" {
			return NewProblem(422, "secret_required")
		}
		return NewProblem(422, "validation_failed")
	case errors.Is(err, auth.ErrProviderDisabled):
		return NewProblem(409, "provider_disabled")
	}
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	return NewProblem(500, "internal_error")
}

func (h *handlers) listIdentityProviders(ctx context.Context, _ *struct{}) (*IdentityProviderListOutput, error) {
	if _, err := h.identityActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	records, err := svc.ListIdentityProviders(ctx)
	if err != nil {
		return nil, identityProblem(err)
	}
	items := make([]IdentityProvider, 0, len(records))
	for _, rec := range records {
		items = append(items, identityProviderOf(rec))
	}
	return &IdentityProviderListOutput{Body: IdentityProviderPage{Items: items}}, nil
}

func (h *handlers) listPublicIdentityProviders(ctx context.Context, _ *struct{}) (*IdentityPublicProvidersOutput, error) {
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	records, err := svc.ListPublicIdentityProviders(ctx)
	if err != nil {
		return nil, identityProblem(err)
	}
	items := make([]IdentityPublicProvider, 0, len(records))
	for _, rec := range records {
		if rec.Config.Enabled {
			items = append(items, IdentityPublicProvider{ID: rec.Config.ID, DisplayName: rec.Config.DisplayName})
		}
	}
	return &IdentityPublicProvidersOutput{Body: IdentityPublicProviderPage{Items: items}}, nil
}

func (h *handlers) createIdentityProvider(ctx context.Context, in *IdentityProviderCreateInput) (*IdentityProviderCreateOutput, error) {
	actor, err := h.identityActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	rec, err := svc.CreateIdentityProvider(ctx, actor, auth.ProviderCreate{
		RequestID: in.Body.RequestID, Config: identityConfigOf(in.Body, 0, 0),
	})
	if err != nil {
		return nil, identityProblem(err)
	}
	return &IdentityProviderCreateOutput{Status: 201, Body: identityProviderOf(rec)}, nil
}

func (h *handlers) configureIdentityProvider(ctx context.Context, in *IdentityProviderPatchInput) (*IdentityProviderPatchOutput, error) {
	actor, err := h.identityActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	if in.Body.ExpectedRevision == nil {
		return nil, NewProblem(422, "validation_failed")
	}
	rec, err := svc.ConfigureIdentityProvider(ctx, actor, in.ID, auth.ProviderConfigure{
		RequestID: in.Body.RequestID, ExpectedRevision: *in.Body.ExpectedRevision,
		Config: identityConfigOf(in.Body, in.ID, *in.Body.ExpectedRevision),
	})
	if err != nil {
		return nil, identityProblem(err)
	}
	return &IdentityProviderPatchOutput{Body: identityProviderOf(rec)}, nil
}

func identityOperations(h *handlers) []operation {
	manage := map[int][]string{
		400: {"body_invalid", "secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		404: {"identity_not_found"},
		409: {"identity_conflict", "revision_conflict", "provider_disabled"},
		413: {"body_too_large"},
		422: {"validation_failed", "secret_required", "user_not_found"},
		503: {"draining", "recovering"},
	}
	read := map[int][]string{
		400: {"secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		503: {"draining", "recovering"},
	}
	login := map[int][]string{
		400: {"body_invalid", "secret_in_url"},
		401: {"credentials_invalid"},
		403: {"cross_origin_denied"},
		404: {"identity_not_found"},
		409: {"provider_disabled"},
		413: {"body_too_large"},
		422: {"validation_failed"},
		502: {"oidc_unavailable"},
		503: {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listIdentityProviders", Method: http.MethodGet, Path: Prefix + "/identity/providers", Summary: "List identity providers", Tags: []string{"identity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listIdentityProviders) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "createIdentityProvider", Method: http.MethodPost, Path: Prefix + "/identity/providers", Summary: "Create identity provider", Tags: []string{"identity"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createIdentityProvider) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: manage,
		},
		{
			op:       huma.Operation{OperationID: "configureIdentityProvider", Method: http.MethodPatch, Path: Prefix + "/identity/providers/{id}", Summary: "Configure identity provider", Tags: []string{"identity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.configureIdentityProvider) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: manage,
		},
		{
			op:       huma.Operation{OperationID: "listIdentityBindings", Method: http.MethodGet, Path: Prefix + "/identity/bindings", Summary: "List identity bindings for one user", Tags: []string{"identity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listIdentityBindings) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "bindIdentity", Method: http.MethodPost, Path: Prefix + "/identity/bindings", Summary: "Bind one provider subject to one account", Tags: []string{"identity"}, DefaultStatus: 201, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.bindIdentity) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: operationErrors(manage, map[int][]string{422: {"forward_config_invalid"}}),
		},
		{
			op:       huma.Operation{OperationID: "unbindIdentity", Method: http.MethodPost, Path: Prefix + "/identity/bindings/{id}/unbind", Summary: "Disable one identity binding", Tags: []string{"identity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.unbindIdentity) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: manage,
		},
		{
			op:       huma.Operation{OperationID: "relinkIdentity", Method: http.MethodPost, Path: Prefix + "/identity/bindings/{id}/relink", Summary: "Replace the account of one identity binding or reactivate it", Tags: []string{"identity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.relinkIdentity) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: manage,
		},
		{
			op:       huma.Operation{OperationID: "getIdentityBindingObservation", Method: http.MethodGet, Path: Prefix + "/identity/bindings/{id}/observation", Summary: "Read the current identity state of one binding", Tags: []string{"identity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.observeIdentity) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: map[int][]string{
				400: {"secret_in_url"},
				401: {"unauthenticated", "credential_invalid"},
				403: {"forbidden"},
				404: {"identity_not_found"},
				503: {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "listPublicIdentityProviders", Method: http.MethodGet, Path: Prefix + "/identity/providers/public", Summary: "List enabled identity providers for sign-in", Tags: []string{"identity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listPublicIdentityProviders) }, class: ClassLogin,
			errors: map[int][]string{
				400: {"secret_in_url"},
				503: {"draining", "recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "startIdentity", Method: http.MethodPost, Path: Prefix + "/identity/start", Summary: "Start one provider sign-in", Tags: []string{"identity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.startIdentity) }, class: ClassLogin,
			errors: login,
		},
		{
			op:       huma.Operation{OperationID: "completeIdentity", Method: http.MethodGet, Path: Prefix + "/identity/callback", Summary: "Complete one provider sign-in", Tags: []string{"identity"}, DefaultStatus: http.StatusFound},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.completeIdentity) }, class: ClassLogin,
			errors: map[int][]string{
				400: {"secret_in_url"},
				401: {"credentials_invalid"},
				403: {"cross_origin_denied"},
				404: {"identity_not_found"},
				409: {"provider_disabled"},
				422: {"validation_failed"},
				502: {"oidc_unavailable"},
				503: {"draining", "recovering"},
			},
		},
	}
}

func (h *handlers) listIdentityBindings(ctx context.Context, in *IdentityBindingsInput) (*IdentityBindingsOutput, error) {
	if _, err := h.identityActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	bindings, err := svc.ListIdentityBindings(ctx, in.UserID)
	if err != nil {
		return nil, identityProblem(err)
	}
	items := make([]IdentityBinding, 0, len(bindings))
	for _, b := range bindings {
		items = append(items, identityBindingOf(b))
	}
	return &IdentityBindingsOutput{Body: IdentityBindingPage{Items: items}}, nil
}

func (h *handlers) bindIdentity(ctx context.Context, in *IdentityBindBody) (*IdentityBindOutput, error) {
	actor, err := h.identityActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	var binding auth.Binding
	switch {
	case in.Body.ForwardConfigID != nil && in.Body.ProviderID == nil:
		binding, err = svc.BindForwardIdentity(ctx, actor, auth.ForwardBind{
			RequestID: in.Body.RequestID, UserID: in.Body.UserID, Subject: in.Body.Subject,
		})
	case in.Body.ProviderID != nil && in.Body.ForwardConfigID == nil:
		binding, err = svc.BindIdentity(ctx, actor, auth.ProviderBind{
			RequestID: in.Body.RequestID, ProviderID: *in.Body.ProviderID,
			UserID: in.Body.UserID, Subject: in.Body.Subject,
		})
	default:
		return nil, NewProblem(422, "validation_failed")
	}
	if err != nil {
		return nil, identityProblem(err)
	}
	return &IdentityBindOutput{Status: 201, Body: identityBindingOf(binding)}, nil
}

func (h *handlers) unbindIdentity(ctx context.Context, in *IdentityUnbindInput) (*IdentityUnbindOutput, error) {
	actor, err := h.identityActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	binding, err := svc.UnbindIdentity(ctx, actor, in.ID, auth.ProviderUnbind{
		RequestID: in.Body.RequestID, ExpectedRevision: in.Body.ExpectedRevision,
	})
	if err != nil {
		return nil, identityProblem(err)
	}
	return &IdentityUnbindOutput{Body: identityBindingOf(binding)}, nil
}

func identityObservationOf(o auth.Observation) IdentityObservation {
	return IdentityObservation{
		ID: o.ID, Revision: o.Revision, BindingID: o.BindingID,
		BindingRevision: o.BindingRevision, GroupMapRevision: o.GroupMapRevision,
		ProviderConfigRevision: o.ProviderConfigRevision,
		ObservedAt:             o.ObservedAt, ValidUntil: o.ValidUntil,
		MappedRole: o.MappedRole, State: o.State,
	}
}

func (h *handlers) relinkIdentity(ctx context.Context, in *IdentityRelinkInput) (*IdentityRelinkOutput, error) {
	actor, err := h.identityActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	binding, err := svc.RelinkIdentity(ctx, actor, in.ID, auth.ProviderRelink{
		RequestID: in.Body.RequestID, ExpectedRevision: in.Body.ExpectedRevision, UserID: in.Body.UserID,
	})
	if err != nil {
		return nil, identityProblem(err)
	}
	return &IdentityRelinkOutput{Body: identityBindingOf(binding)}, nil
}

func (h *handlers) observeIdentity(ctx context.Context, in *IdentityObserveInput) (*IdentityObserveOutput, error) {
	if _, err := h.identityActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	obs, err := svc.ObserveIdentity(ctx, in.ID, in.Limit)
	if err != nil {
		return nil, identityProblem(err)
	}
	out := IdentityBindingObservation{
		Binding: identityBindingOf(obs.Binding), ProviderEnabled: obs.ProviderEnabled,
		LocalRole: obs.LocalRole, EffectiveRole: obs.EffectiveRole, State: obs.State,
		Observations: make([]IdentityObservation, 0, len(obs.Observations)),
	}
	for _, o := range obs.Observations {
		out.Observations = append(out.Observations, identityObservationOf(o))
	}
	if obs.Latest != nil {
		latest := identityObservationOf(*obs.Latest)
		out.Latest = &latest
	}
	return &IdentityObserveOutput{Body: out}, nil
}

func (h *handlers) startIdentity(ctx context.Context, in *IdentityStartBody) (*IdentityStartOutput, error) {
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	url, cookie, err := svc.StartIdentity(ctx, in.Body.ProviderID, in.Body.ReturnPath)
	if err != nil {
		var oidcErr *auth.OIDCErr
		switch {
		case errors.Is(err, auth.ErrIdentityNotFound):
			return nil, NewProblem(404, "identity_not_found")
		case errors.Is(err, auth.ErrProviderDisabled):
			return nil, NewProblem(409, "provider_disabled")
		case errors.As(err, &oidcErr):
			if oidcErr.Code == "oidc_transaction_invalid" {
				return nil, NewProblem(422, "validation_failed")
			}
			return nil, NewProblem(502, "oidc_unavailable")
		}
		return nil, identityProblem(err)
	}
	out := &IdentityStartOutput{SetCookie: cookie}
	out.Body.AuthorizationURL = url
	return out, nil
}

func (h *handlers) completeIdentity(ctx context.Context, in *IdentityCallbackInput) (*IdentityCallbackOutput, error) {
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	location, cookie, err := svc.CompleteIdentity(ctx, in.Code, in.State)
	if err != nil {
		var problem *Problem
		if errors.As(err, &problem) {
			return nil, err
		}
		return nil, NewProblem(502, "oidc_unavailable")
	}
	return &IdentityCallbackOutput{Status: http.StatusFound, Location: location, SetCookie: cookie}, nil
}
