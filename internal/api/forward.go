package api

import (
	"context"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/danielgtaylor/huma/v2"
)

// IdentityForwardConfig is the saved forward-trust row as the API exposes
// it. State absent carries no config at all: no fabricated peer, header,
// issuer or revision ever stands in for an unsaved trust row.
type IdentityForwardConfig struct {
	ID               int64                  `json:"id" minimum:"1"`
	Revision         int64                  `json:"revision" minimum:"1"`
	GroupMapRevision int64                  `json:"groupMapRevision" minimum:"1"`
	Enabled          bool                   `json:"enabled"`
	Issuer           string                 `json:"issuer" minLength:"1" maxLength:"2048"`
	ProviderID       *int64                 `json:"providerId,omitempty" minimum:"1"`
	TrustedPeers     []string               `json:"trustedPeers" minItems:"1" maxItems:"64" nullable:"false"`
	SubjectHeader    string                 `json:"subjectHeader" minLength:"1" maxLength:"64"`
	GroupsHeader     string                 `json:"groupsHeader" minLength:"1" maxLength:"64"`
	GroupsEncoding   string                 `json:"groupsEncoding" enum:"json_array"`
	GroupMappings    []IdentityGroupMapping `json:"groupMappings" maxItems:"256" nullable:"false"`
}

type IdentityForward struct {
	State  string                 `json:"state" enum:"absent,current"`
	Config *IdentityForwardConfig `json:"config,omitempty"`
}
type IdentityForwardOutput struct{ Body IdentityForward }

type IdentityForwardInput struct {
	RequestID        string                 `json:"requestId" minLength:"1" maxLength:"128"`
	ExpectedRevision *int64                 `json:"expectedRevision,omitempty" minimum:"1"`
	Enabled          bool                   `json:"enabled"`
	Issuer           string                 `json:"issuer" minLength:"1" maxLength:"2048"`
	ProviderID       *int64                 `json:"providerId,omitempty" minimum:"1"`
	TrustedPeers     []string               `json:"trustedPeers" minItems:"1" maxItems:"64"`
	SubjectHeader    string                 `json:"subjectHeader" minLength:"1" maxLength:"64"`
	GroupsHeader     string                 `json:"groupsHeader" minLength:"1" maxLength:"64"`
	GroupsEncoding   string                 `json:"groupsEncoding" enum:"json_array"`
	GroupMappings    []IdentityGroupMapping `json:"groupMappings,omitempty" maxItems:"256"`
}
type IdentityForwardBody struct{ Body IdentityForwardInput }
type IdentityForwardSaveOutput struct{ Body IdentityForward }

func identityForwardOf(cfg auth.ForwardConfig) IdentityForwardConfig {
	mappings := make([]IdentityGroupMapping, 0, len(cfg.GroupMap))
	for _, m := range cfg.GroupMap {
		mappings = append(mappings, IdentityGroupMapping{Group: m.Group, Role: m.Role})
	}
	peers := cfg.TrustedPeers
	if peers == nil {
		peers = []string{}
	}
	out := IdentityForwardConfig{
		ID: cfg.ID, Revision: cfg.Revision, GroupMapRevision: cfg.GroupMapRevision,
		Enabled: cfg.Enabled, Issuer: cfg.Issuer, TrustedPeers: peers,
		SubjectHeader: cfg.SubjectHeader, GroupsHeader: cfg.GroupsHeader,
		GroupsEncoding: cfg.GroupsEncoding, GroupMappings: mappings,
	}
	if cfg.ProviderID > 0 {
		id := cfg.ProviderID
		out.ProviderID = &id
	}
	return out
}

func forwardConfigOf(in IdentityForwardInput) auth.ForwardConfig {
	cfg := auth.ForwardConfig{
		Enabled: in.Enabled, Issuer: in.Issuer, TrustedPeers: in.TrustedPeers,
		SubjectHeader: in.SubjectHeader, GroupsHeader: in.GroupsHeader,
		GroupsEncoding: in.GroupsEncoding,
	}
	if in.ProviderID != nil {
		cfg.ProviderID = *in.ProviderID
	}
	for _, m := range in.GroupMappings {
		cfg.GroupMap = append(cfg.GroupMap, auth.GroupMapping{Group: m.Group, Role: m.Role})
	}
	return cfg
}

func (h *handlers) getIdentityForward(ctx context.Context, _ *struct{}) (*IdentityForwardOutput, error) {
	if _, err := h.identityActor(ctx); err != nil {
		return nil, err
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	cfg, found, err := svc.GetIdentityForward(ctx)
	if err != nil {
		return nil, identityProblem(err)
	}
	if !found {
		return &IdentityForwardOutput{Body: IdentityForward{State: "absent"}}, nil
	}
	current := identityForwardOf(cfg)
	return &IdentityForwardOutput{Body: IdentityForward{State: "current", Config: &current}}, nil
}

func (h *handlers) configureIdentityForward(ctx context.Context, in *IdentityForwardBody) (*IdentityForwardSaveOutput, error) {
	actor, err := h.identityActor(ctx)
	if err != nil {
		return nil, err
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok || !p.Has(auth.RightProvidersManage) {
		return nil, NewProblem(403, "forbidden")
	}
	svc, err := h.identityService()
	if err != nil {
		return nil, err
	}
	var expected int64
	if in.Body.ExpectedRevision != nil {
		expected = *in.Body.ExpectedRevision
	}
	cfg, err := svc.ConfigureIdentityForward(ctx, actor, auth.ForwardConfigure{
		RequestID: in.Body.RequestID, ExpectedRevision: expected,
		Config: forwardConfigOf(in.Body),
	})
	if err != nil {
		return nil, identityProblem(err)
	}
	current := identityForwardOf(cfg)
	return &IdentityForwardSaveOutput{Body: IdentityForward{State: "current", Config: &current}}, nil
}

func forwardOperations(h *handlers) []operation {
	manage := map[int][]string{
		400: {"body_invalid", "secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		404: {"identity_not_found"},
		409: {"identity_conflict", "revision_conflict"},
		413: {"body_too_large"},
		422: {"validation_failed", "forward_config_invalid"},
		503: {"draining", "recovering"},
	}
	read := map[int][]string{
		400: {"secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		503: {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getIdentityForward", Method: http.MethodGet, Path: Prefix + "/identity/forward", Summary: "Read the configured forward trust", Tags: []string{"identity"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getIdentityForward) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "configureIdentityForward", Method: http.MethodPut, Path: Prefix + "/identity/forward", Summary: "Configure forward trust", Tags: []string{"identity"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.configureIdentityForward) }, class: ClassPrincipal, right: auth.RightIdentityManage,
			errors: manage,
		},
	}
}
