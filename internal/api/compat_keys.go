package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
)

// CompatKeyCreate is the key-administration body: the user the key
// is issued for and its scope. The raw key never appears in a
// request; it is returned exactly once, in the creation response.
type CompatKeyCreate struct {
	Username string `json:"username" minLength:"1" maxLength:"64"`
	Scope    string `json:"scope" enum:"read,write,indexer-admin,admin"`
}

// CompatKeyCreated is the one-time creation view. Key is the raw
// 32-hex compatibility key; only its SHA-256 verifier is stored.
type CompatKeyCreated struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Scope    string `json:"scope"`
	Key      string `json:"key"`
}

type CompatKeyCreateInput struct{ Body CompatKeyCreate }

type CompatKeyCreateOutput struct {
	Status int
	Body   CompatKeyCreated
}

type CompatKeyRevokeInput struct {
	ID int64 `path:"id"`
}

type CompatKeyRevokeOutput struct{ Status int }

func (h *handlers) createCompatKey(ctx context.Context, in *CompatKeyCreateInput) (*CompatKeyCreateOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightKeysManage) {
		return nil, NewProblem(403, "forbidden")
	}
	created, err := h.svc.CreateCompatKey(ctx, in.Body.Username, in.Body.Scope)
	if err == nil {
		return &CompatKeyCreateOutput{Status: http.StatusCreated, Body: created}, nil
	}
	if errors.Is(err, compat.ErrCompatKeyInput) {
		return nil, NewProblem(422, "validation_failed")
	}
	return nil, NewProblem(500, "internal_error")
}

func (h *handlers) revokeCompatKey(ctx context.Context, in *CompatKeyRevokeInput) (*CompatKeyRevokeOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightKeysManage) {
		return nil, NewProblem(403, "forbidden")
	}
	revoked, err := h.svc.RevokeCompatKey(ctx, in.ID)
	if err != nil {
		return nil, NewProblem(500, "internal_error")
	}
	if !revoked {
		return nil, NewProblem(404, "compat_key_not_found")
	}
	return &CompatKeyRevokeOutput{Status: http.StatusNoContent}, nil
}

// compatKeyOperations registers the native key administration:
// additive /api/v1 operations beside the native keys, never a
// compatibility route and never part of the wire manifest.
func compatKeyOperations(h *handlers) []operation {
	createErrors := map[int][]string{
		400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden", "cross_origin_denied"}, 413: {"body_too_large"},
		422: {"validation_failed"}, 503: {"draining", "recovering"},
	}
	revokeErrors := map[int][]string{
		400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden", "cross_origin_denied"}, 404: {"compat_key_not_found"},
		503: {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "createCompatKey", Method: http.MethodPost, Path: Prefix + "/compat-keys", Summary: "Issue one compatibility key", Tags: []string{"users"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createCompatKey) }, class: ClassPrincipal, right: auth.RightKeysManage,
			errors: createErrors,
		},
		{
			op:       huma.Operation{OperationID: "revokeCompatKey", Method: http.MethodDelete, Path: Prefix + "/compat-keys/{id}", Summary: "Revoke one compatibility key", Tags: []string{"users"}, DefaultStatus: http.StatusNoContent},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.revokeCompatKey) }, class: ClassPrincipal, right: auth.RightKeysManage,
			errors: revokeErrors,
		},
	}
}
