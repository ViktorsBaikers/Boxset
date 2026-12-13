package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/danielgtaylor/huma/v2"
)

// RequestPolicyService is the singleton limit-policy capability,
// supplied by the same requests owner as manual decisions.
type RequestPolicyService interface {
	GetRequestPolicy(context.Context, auth.Actor) (requests.LimitPolicy, error)
	ConfigurePolicy(context.Context, auth.Actor, requests.ConfigurePolicyInput) (requests.LimitPolicy, error)
}

func requestPolicyOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "getRequestPolicy", Method: http.MethodGet, Path: Prefix + "/settings/request-policy", Summary: "Read the request limit policy", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getRequestPolicy) }, class: ClassPrincipal, right: auth.RightRequestsApprove,
			errors: map[int][]string{401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "configureRequestPolicy", Method: http.MethodPatch, Path: Prefix + "/settings/request-policy", Summary: "Configure the request limit policy", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.configureRequestPolicy) }, class: ClassPrincipal, right: auth.RightRequestsApprove,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"request_policy_conflict"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
	}
}

// RequestLimitPolicy is the stored singleton as an Admin reads it:
// Configured=false is the unknown state (no row), distinct from an
// explicitly disabled policy.
type RequestLimitPolicy struct {
	Configured    bool                         `json:"configured"`
	Revision      int64                        `json:"revision,omitempty"`
	Enabled       bool                         `json:"enabled"`
	MaxAdmissions int64                        `json:"maxAdmissions,omitempty"`
	WindowSeconds int64                        `json:"windowSeconds,omitempty"`
	Rules         []RequestPolicyDimensionRule `json:"rules,omitempty"`
}

// RequestPolicyDimensionRule is one per-dimension rule as an Admin
// reads or writes it; Members is the value set the rule limits.
type RequestPolicyDimensionRule struct {
	Dimension     string   `json:"dimension" enum:"user,library,quality"`
	Enabled       bool     `json:"enabled"`
	MaxAdmissions int64    `json:"maxAdmissions" minimum:"0"`
	WindowSeconds int64    `json:"windowSeconds" minimum:"1"`
	Members       []string `json:"members,omitempty"`
}

// ConfigureRequestPolicyBody replaces the singleton; ExpectedRevision
// is the revision read (0 only when none exists yet).
type ConfigureRequestPolicyBody struct {
	ExpectedRevision int64                        `json:"expectedRevision" minimum:"0"`
	Enabled          bool                         `json:"enabled"`
	MaxAdmissions    int64                        `json:"maxAdmissions" minimum:"0"`
	WindowSeconds    int64                        `json:"windowSeconds" minimum:"1"`
	Rules            []RequestPolicyDimensionRule `json:"rules,omitempty"`
}

type GetRequestPolicyOutput struct{ Body RequestLimitPolicy }
type ConfigureRequestPolicyInput struct{ Body ConfigureRequestPolicyBody }
type ConfigureRequestPolicyOutput struct{ Body RequestLimitPolicy }

func requestPolicyOf(p requests.LimitPolicy) RequestLimitPolicy {
	out := RequestLimitPolicy{
		Configured: p.Configured, Revision: p.Revision, Enabled: p.Enabled,
		MaxAdmissions: p.MaxAdmissions, WindowSeconds: p.WindowSeconds,
	}
	for _, r := range p.Rules {
		out.Rules = append(out.Rules, RequestPolicyDimensionRule{
			Dimension: r.Dimension, Enabled: r.Enabled, MaxAdmissions: r.MaxAdmissions,
			WindowSeconds: r.WindowSeconds, Members: r.Members,
		})
	}
	return out
}

func dimensionRulesOf(in []RequestPolicyDimensionRule) []requests.DimensionRule {
	out := make([]requests.DimensionRule, 0, len(in))
	for _, r := range in {
		out = append(out, requests.DimensionRule{
			Dimension: r.Dimension, Enabled: r.Enabled, MaxAdmissions: r.MaxAdmissions,
			WindowSeconds: r.WindowSeconds, Members: r.Members,
		})
	}
	return out
}

func policyProblem(err error) error {
	switch {
	case errors.Is(err, requests.ErrPolicyInvalid):
		return NewProblem(422, "validation_failed")
	case errors.Is(err, requests.ErrPolicyConflict):
		return NewProblem(409, "request_policy_conflict")
	}
	return requestProblem(err)
}

func (h *handlers) requestPolicySvc() (RequestPolicyService, error) {
	svc, ok := h.svc.(RequestPolicyService)
	if !ok {
		return nil, NewProblem(503, "recovering")
	}
	return svc, nil
}

func (h *handlers) getRequestPolicy(ctx context.Context, _ *struct{}) (*GetRequestPolicyOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsApprove) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestPolicySvc()
	if err != nil {
		return nil, err
	}
	pol, err := svc.GetRequestPolicy(ctx, actor)
	if err != nil {
		return nil, policyProblem(err)
	}
	return &GetRequestPolicyOutput{Body: requestPolicyOf(pol)}, nil
}

func (h *handlers) configureRequestPolicy(ctx context.Context, in *ConfigureRequestPolicyInput) (*ConfigureRequestPolicyOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsApprove) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestPolicySvc()
	if err != nil {
		return nil, err
	}
	pol, err := svc.ConfigurePolicy(ctx, actor, requests.ConfigurePolicyInput{
		ExpectedRevision: in.Body.ExpectedRevision, Enabled: in.Body.Enabled,
		MaxAdmissions: in.Body.MaxAdmissions, WindowSeconds: in.Body.WindowSeconds,
		Rules: dimensionRulesOf(in.Body.Rules),
	})
	if err != nil {
		return nil, policyProblem(err)
	}
	return &ConfigureRequestPolicyOutput{Body: requestPolicyOf(pol)}, nil
}
