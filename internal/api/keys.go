package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// KeyService is the scoped-key metadata capability. The composition
// supplies it when the keys owner is attached; a service without it
// answers 503 recovering on key routes instead of a fabricated success.
// There is deliberately no create or reveal operation: a raw key is
// minted once by the stopped-installation terminal command and printed
// only there, so no response here can carry a token or verifier.
type KeyService interface {
	ListKeyMetadata(ctx context.Context, actor auth.Actor, q auth.KeyQuery) ([]auth.KeyMetadata, error)
	UpdateKeyMetadata(ctx context.Context, actor auth.Actor, id int64, patch auth.KeyPatch) (auth.KeyMetadata, error)
	RevokeKeyAuthorized(ctx context.Context, actor auth.Actor, id int64, in auth.KeyRevoke) (auth.KeyMetadata, error)
}

// KeyMetadata is one scoped key's masked metadata. It carries no token,
// verifier, or prefix/suffix material at any depth.
type KeyMetadata struct {
	ID           int64    `json:"id" minimum:"1"`
	UserID       int64    `json:"userId" minimum:"1"`
	Username     string   `json:"username"`
	UserRole     string   `json:"userRole" enum:"admin,member,viewer"`
	UserDisabled bool     `json:"userDisabled"`
	Name         string   `json:"name" maxLength:"128"`
	Scope        string   `json:"scope" enum:"read,write,indexer-admin,admin"`
	Rights       []string `json:"rights" nullable:"false"`
	Revision     int64    `json:"revision" minimum:"1"`
	CreatedAt    int64    `json:"createdAt"`
	LastUsedAt   int64    `json:"lastUsedAt"`
}

type KeyPage struct {
	Items      []KeyMetadata `json:"items" maxItems:"500" nullable:"false"`
	NextCursor string        `json:"nextCursor,omitempty" maxLength:"1024"`
}

type KeyListInput struct {
	Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Cursor string `query:"cursor" maxLength:"1024"`
}
type KeyListOutput struct{ Body KeyPage }

type KeyPatch struct {
	ExpectedRevision int64   `json:"expectedRevision" minimum:"1"`
	Name             *string `json:"name,omitempty" maxLength:"128"`
	Scope            *string `json:"scope,omitempty" enum:"read,write,indexer-admin,admin"`
}
type KeyPatchInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body KeyPatch
}
type KeyPatchOutput struct{ Body KeyMetadata }

type KeyRevoke struct {
	ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
	RequestID        string `json:"requestId" minLength:"1" maxLength:"128"`
}
type KeyRevokeInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body KeyRevoke
}
type KeyRevokeOutput struct{ Body KeyMetadata }

func keyMetadataOf(m auth.KeyMetadata) KeyMetadata {
	rights := m.Rights
	if rights == nil {
		rights = []string{}
	}
	return KeyMetadata{
		ID: m.ID, UserID: m.UserID, Username: m.Username, UserRole: m.UserRole,
		UserDisabled: m.UserDisabled, Name: m.Name, Scope: m.Scope, Rights: rights,
		Revision: m.Revision, CreatedAt: m.CreatedAt, LastUsedAt: m.LastUsedAt,
	}
}

func (h *handlers) keyService() (KeyService, error) {
	svc, ok := h.svc.(KeyService)
	if !ok || svc == nil {
		return nil, NewProblem(503, "recovering")
	}
	return svc, nil
}

func (h *handlers) keyActor(ctx context.Context) (auth.Actor, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightKeysManage) {
		return auth.Actor{}, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(401, "credential_invalid")
	}
	return actor, nil
}

type keyCursor struct {
	V     int   `json:"v"`
	After int64 `json:"after"`
}

func decodeKeyCursor(encoded string) (int64, error) {
	b, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || len(b) == 0 {
		return 0, NewProblem(400, "cursor_invalid")
	}
	var cursor keyCursor
	if err := json.Unmarshal(b, &cursor); err != nil || cursor.V != 1 || cursor.After < 0 {
		return 0, NewProblem(400, "cursor_invalid")
	}
	return cursor.After, nil
}

func encodeKeyCursor(after int64) string {
	b, _ := json.Marshal(keyCursor{V: 1, After: after})
	return base64.RawURLEncoding.EncodeToString(b)
}

func keyProblem(err error) error {
	var conflict *auth.RevisionConflict
	switch {
	case errors.As(err, &conflict):
		problem := NewProblem(409, "revision_conflict")
		problem.CurrentRevision = conflict.CurrentRevision
		return problem
	case errors.Is(err, auth.ErrKeyNotFound):
		return NewProblem(404, "key_not_found")
	case errors.Is(err, auth.ErrKeyInput):
		return NewProblem(422, "validation_failed")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(403, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(401, "credential_invalid")
	}
	return NewProblem(500, "internal_error")
}

func (h *handlers) listKeyMetadata(ctx context.Context, in *KeyListInput) (*KeyListOutput, error) {
	actor, err := h.keyActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.keyService()
	if err != nil {
		return nil, err
	}
	var after int64
	if in.Cursor != "" {
		after, err = decodeKeyCursor(in.Cursor)
		if err != nil {
			return nil, err
		}
	}
	items, err := svc.ListKeyMetadata(ctx, actor, auth.KeyQuery{Limit: in.Limit, AfterID: after})
	if err != nil {
		return nil, keyProblem(err)
	}
	page := KeyPage{Items: make([]KeyMetadata, 0, min(in.Limit, len(items)))}
	for _, m := range items[:min(in.Limit, len(items))] {
		page.Items = append(page.Items, keyMetadataOf(m))
	}
	if len(items) > in.Limit {
		page.NextCursor = encodeKeyCursor(page.Items[len(page.Items)-1].ID)
	}
	return &KeyListOutput{Body: page}, nil
}

func (h *handlers) patchKeyMetadata(ctx context.Context, in *KeyPatchInput) (*KeyPatchOutput, error) {
	actor, err := h.keyActor(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body.Name == nil && in.Body.Scope == nil {
		return nil, NewProblem(422, "validation_failed")
	}
	svc, err := h.keyService()
	if err != nil {
		return nil, err
	}
	m, err := svc.UpdateKeyMetadata(ctx, actor, in.ID, auth.KeyPatch{
		ExpectedRevision: in.Body.ExpectedRevision, Name: in.Body.Name, Scope: in.Body.Scope,
	})
	if err != nil {
		return nil, keyProblem(err)
	}
	return &KeyPatchOutput{Body: keyMetadataOf(m)}, nil
}

func (h *handlers) revokeKey(ctx context.Context, in *KeyRevokeInput) (*KeyRevokeOutput, error) {
	actor, err := h.keyActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := h.keyService()
	if err != nil {
		return nil, err
	}
	m, err := svc.RevokeKeyAuthorized(ctx, actor, in.ID, auth.KeyRevoke{
		ExpectedRevision: in.Body.ExpectedRevision, RequestID: in.Body.RequestID,
	})
	if err != nil {
		return nil, keyProblem(err)
	}
	return &KeyRevokeOutput{Body: keyMetadataOf(m)}, nil
}

func keyOperations(h *handlers) []operation {
	errs := map[int][]string{
		400: {"body_invalid", "cursor_invalid", "secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		404: {"key_not_found"},
		409: {"revision_conflict"},
		413: {"body_too_large"},
		422: {"validation_failed"},
		503: {"recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listKeyMetadata", Method: http.MethodGet, Path: Prefix + "/keys", Summary: "List scoped key metadata", Tags: []string{"keys"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listKeyMetadata) }, class: ClassPrincipal, right: auth.RightKeysManage,
			errors: errs,
		},
		{
			op:       huma.Operation{OperationID: "patchKeyMetadata", Method: http.MethodPatch, Path: Prefix + "/keys/{id}", Summary: "Rename or rescope one key", Tags: []string{"keys"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchKeyMetadata) }, class: ClassPrincipal, right: auth.RightKeysManage,
			errors: errs,
		},
		{
			op:       huma.Operation{OperationID: "revokeKey", Method: http.MethodPost, Path: Prefix + "/keys/{id}/revoke", Summary: "Revoke one scoped key", Tags: []string{"keys"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.revokeKey) }, class: ClassPrincipal, right: auth.RightKeysManage,
			errors: errs,
		},
	}
}
