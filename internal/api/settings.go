package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
	"github.com/ViktorsBaikers/Boxset/internal/settings"
)

// Profile is one editable quality profile. customFormatScore is present on every
// item and inert at zero; the edit surface is the item order, the cutoff and the
// size bounds, never the name.
type Profile struct {
	Name       string           `json:"name" minLength:"1" maxLength:"128"`
	Cutoff     string           `json:"cutoff" minLength:"1" maxLength:"64"`
	SizeMinMiB int64            `json:"sizeMinMiB" minimum:"0"`
	SizeMaxMiB *int64           `json:"sizeMaxMiB,omitempty" minimum:"0"`
	Revision   int64            `json:"revision" minimum:"1"`
	Items      []ProfileQuality `json:"items" minItems:"1" maxItems:"500" nullable:"false"`
}

// ProfileQuality is one ordered quality fact.
type ProfileQuality struct {
	Quality           string `json:"quality" minLength:"1" maxLength:"64"`
	Allowed           bool   `json:"allowed"`
	CustomFormatScore int32  `json:"customFormatScore" minimum:"0" maximum:"0"`
}

type ProfilesOutput struct {
	Body []Profile `nullable:"false"`
}

type ProfileOutput struct {
	Body Profile
}

type ProfilePatch struct {
	ExpectedRevision int64            `json:"expectedRevision" minimum:"1"`
	Cutoff           string           `json:"cutoff" minLength:"1" maxLength:"64"`
	SizeMinMiB       int64            `json:"sizeMinMiB" minimum:"0"`
	SizeMaxMiB       *int64           `json:"sizeMaxMiB,omitempty" minimum:"0"`
	Items            []ProfileQuality `json:"items" minItems:"1" maxItems:"500" nullable:"false"`
}

type ProfileInput struct {
	Name string `path:"name" minLength:"1" maxLength:"128"`
	Body ProfilePatch
}

func (h *handlers) listProfiles(ctx context.Context, _ *struct{}) (*ProfilesOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(ProfileService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	profiles, err := svc.ListProfiles(ctx)
	if err != nil {
		return nil, profileProblem(err)
	}
	return &ProfilesOutput{Body: profiles}, nil
}

func (h *handlers) patchProfile(ctx context.Context, in *ProfileInput) (*ProfileOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	svc, ok := h.svc.(ProfileService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	updated, err := svc.UpdateProfile(ctx, in.Name, in.Body)
	if err != nil {
		return nil, profileProblem(err)
	}
	return &ProfileOutput{Body: updated}, nil
}

// profileProblem is the one profile error translation: the service returns the
// domain error and this layer names the wire code.
func profileProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	var conflict *profile.RevisionConflict
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, profile.ErrProfileNotFound):
		return NewProblem(http.StatusNotFound, "profile_not_found")
	case errors.Is(err, profile.ErrProfileInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "profile_invalid")
	case errors.As(err, &conflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// Register the settings profile operations in the shared operation table.
func profileOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "listProfiles", Method: http.MethodGet, Path: Prefix + "/settings/profiles", Summary: "List quality profiles", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listProfiles) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "updateProfile", Method: http.MethodPatch, Path: Prefix + "/settings/profiles/{name}", Summary: "Edit a quality profile", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchProfile) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"profile_not_found"}, 409: {"revision_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed", "profile_invalid"}, 503: {"draining", "recovering"}},
		},
	}
}

// ClientValues is one client configuration proposal's non-secret fields. A nil
// field keeps the stored value.
type ClientValues struct {
	Name                     *string           `json:"name,omitempty" maxLength:"128"`
	Enabled                  *bool             `json:"enabled,omitempty"`
	Priority                 *int              `json:"priority,omitempty" minimum:"0" maximum:"1000"`
	OriginScheme             *string           `json:"originScheme,omitempty" maxLength:"16"`
	OriginHost               *string           `json:"originHost,omitempty" maxLength:"255"`
	OriginPort               *int              `json:"originPort,omitempty" minimum:"1" maximum:"65535"`
	TLSPinSPKI               *string           `json:"tlsPinSPKI,omitempty" maxLength:"128"`
	Category                 *string           `json:"category,omitempty" maxLength:"128"`
	RemoveCompletedDownloads *bool             `json:"removeCompletedDownloads,omitempty"`
	RemoveFailedDownloads    *bool             `json:"removeFailedDownloads,omitempty"`
	Settings                 map[string]string `json:"settings,omitempty"`
}

// ClientSecret is one explicit credential action. A value is write-only and is
// never returned by any response.
type ClientSecret struct {
	Field  string `json:"field" minLength:"1" maxLength:"128"`
	Action string `json:"action" enum:"keep,replace,clear"`
	Value  string `json:"value,omitempty" maxLength:"4096" writeOnly:"true"`
}

// ClientCreateBody is one admitted client configuration create.
type ClientCreateBody struct {
	ClientID       string         `json:"clientId" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	RequestID      string         `json:"requestId" pattern:"^[0-9a-f]{32}$"`
	Kind           string         `json:"kind" enum:"qbittorrent,sabnzbd"`
	Implementation string         `json:"implementation" minLength:"1" maxLength:"64"`
	Version        string         `json:"version" minLength:"1" maxLength:"64"`
	APIVersion     string         `json:"apiVersion" minLength:"1" maxLength:"16"`
	SchemaRevision int64          `json:"schemaRevision" minimum:"1"`
	SchemaDigest   string         `json:"schemaDigest" pattern:"^[0-9a-f]{64}$"`
	Fields         []string       `json:"fields" maxItems:"128"`
	Values         ClientValues   `json:"values"`
	Secrets        []ClientSecret `json:"secrets" maxItems:"64"`
}

// ClientPatchBody is one admitted client configuration patch. The path id is the
// client identity; the body never carries one.
type ClientPatchBody struct {
	RequestID        string         `json:"requestId" pattern:"^[0-9a-f]{32}$"`
	ExpectedRevision int64          `json:"expectedRevision" minimum:"1"`
	SchemaRevision   int64          `json:"schemaRevision" minimum:"1"`
	SchemaDigest     string         `json:"schemaDigest" pattern:"^[0-9a-f]{64}$"`
	Fields           []string       `json:"fields" maxItems:"128"`
	Values           ClientValues   `json:"values"`
	Secrets          []ClientSecret `json:"secrets" maxItems:"64"`
}

// ClientPatchInput is one patch operation's path and body.
type ClientPatchInput struct {
	ID   string `path:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	Body ClientPatchBody
}

// ClientSchemaInput names the admitted profile whose field inventory is wanted:
// one configured client, or the server-owned inventory of an explicit create.
type ClientSchemaInput struct {
	ClientID       string `query:"clientId" maxLength:"128"`
	Kind           string `query:"kind" enum:"qbittorrent,sabnzbd"`
	Implementation string `query:"implementation" maxLength:"64"`
	Version        string `query:"version" maxLength:"64"`
	APIVersion     string `query:"apiVersion" maxLength:"16"`
}

// ClientView is one authorized client configuration. Pin and credential values
// are never part of it: only their presence is reported.
type ClientView struct {
	ID                       string            `json:"id"`
	Revision                 int64             `json:"revision" minimum:"1"`
	Kind                     string            `json:"kind"`
	Name                     string            `json:"name"`
	Enabled                  bool              `json:"enabled"`
	Protocol                 string            `json:"protocol"`
	Priority                 int               `json:"priority"`
	Implementation           string            `json:"implementation"`
	Version                  string            `json:"version"`
	APIVersion               string            `json:"apiVersion"`
	OriginScheme             string            `json:"originScheme"`
	OriginHost               string            `json:"originHost"`
	OriginPort               int               `json:"originPort"`
	Category                 string            `json:"category"`
	PinConfigured            bool              `json:"pinConfigured"`
	Credentials              []string          `json:"credentials" nullable:"false"`
	Settings                 map[string]string `json:"settings,omitempty"`
	RemoveCompletedDownloads *bool             `json:"removeCompletedDownloads,omitempty"`
	RemoveFailedDownloads    *bool             `json:"removeFailedDownloads,omitempty"`
}

// ClientField is one admitted configuration field. Masked names a write-only
// credential field; no value ever crosses this contract.
type ClientField struct {
	Field     string `json:"field"`
	Type      string `json:"type"`
	Required  bool   `json:"required"`
	Masked    bool   `json:"masked"`
	ReadOnly  bool   `json:"readOnly"`
	Nullable  bool   `json:"nullable"`
	MaxLength int    `json:"maxLength,omitempty"`
}

// ClientSchema is the admitted field inventory of one client profile.
type ClientSchema struct {
	ID             string        `json:"id"`
	Revision       int64         `json:"revision"`
	Digest         string        `json:"digest"`
	Implementation string        `json:"implementation"`
	Version        string        `json:"version"`
	APIVersion     string        `json:"apiVersion"`
	Fields         []ClientField `json:"fields" nullable:"false"`
}

// ClientTest is the recorded outcome of one client Test. A refusal is the
// problem's code, never a stored credential value.
type ClientTest struct {
	State string `json:"state" enum:"ok"`
}

type ClientOutput struct {
	Body ClientView
}

// ClientConfigService is the download-client configuration capability the
// composition attaches. The concrete server owns the installation key and
// current-authority recheck, so no key material crosses this interface.
type ClientConfigService interface {
	ClientSchema(context.Context, client.ConfigSchemaQuery) (ClientSchema, error)
	SaveClientConfig(context.Context, client.ConfigSave) (ClientView, error)
	ClientConfig(context.Context, string) (ClientView, error)
	TestClientConfig(context.Context, string) (ClientTest, error)
}

func (in ClientValues) config() client.ConfigValues {
	return client.ConfigValues{
		Name: in.Name, Enabled: in.Enabled, Priority: in.Priority,
		OriginScheme: in.OriginScheme, OriginHost: in.OriginHost, OriginPort: in.OriginPort,
		TLSPinSPKI: in.TLSPinSPKI, Category: in.Category,
		RemoveCompletedDownloads: in.RemoveCompletedDownloads, RemoveFailedDownloads: in.RemoveFailedDownloads,
		Settings: in.Settings,
	}
}

func secretsOf(in []ClientSecret) []client.ConfigSecretWrite {
	out := make([]client.ConfigSecretWrite, 0, len(in))
	for _, secret := range in {
		// The supplied value travels even for keep or clear, so the owner's own
		// validation refuses a value those actions forbid instead of dropping it.
		out = append(out, client.ConfigSecretWrite{
			Field: secret.Field, Action: secret.Action, Value: []byte(secret.Value),
		})
	}
	return out
}

func (in ClientCreateBody) save() client.ConfigSave {
	return client.ConfigSave{
		Request: client.ConfigRequest{Mode: client.ModeCreate, ClientID: in.ClientID, RequestID: in.RequestID},
		Kind:    client.ClientKind(in.Kind), Implementation: in.Implementation, Version: in.Version, APIVersion: in.APIVersion,
		SchemaRevision: in.SchemaRevision, SchemaDigest: in.SchemaDigest, Fields: in.Fields,
		Values: in.Values.config(), Secrets: secretsOf(in.Secrets),
	}
}

func patchSave(id string, in ClientPatchBody) client.ConfigSave {
	revision := in.ExpectedRevision
	return client.ConfigSave{
		Request:          client.ConfigRequest{Mode: client.ModePatch, ClientID: id, RequestID: in.RequestID},
		ExpectedRevision: &revision,
		SchemaRevision:   in.SchemaRevision, SchemaDigest: in.SchemaDigest, Fields: in.Fields,
		Values: in.Values.config(), Secrets: secretsOf(in.Secrets),
	}
}

func (h *handlers) clientSchema(ctx context.Context, in *ClientSchemaInput) (*struct{ Body ClientSchema }, error) {
	svc, ok := h.svc.(ClientConfigService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	schema, err := svc.ClientSchema(ctx, client.ConfigSchemaQuery{
		ClientID: in.ClientID, Kind: client.ClientKind(in.Kind), Implementation: in.Implementation,
		Version: in.Version, APIVersion: in.APIVersion,
	})
	if err != nil {
		return nil, clientProblem(err)
	}
	return &struct{ Body ClientSchema }{Body: schema}, nil
}

func (h *handlers) readClientConfig(ctx context.Context, in *struct {
	ID string `path:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
}) (*ClientOutput, error) {
	svc, ok := h.svc.(ClientConfigService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.ClientConfig(ctx, in.ID)
	if err != nil {
		return nil, clientProblem(err)
	}
	return &ClientOutput{Body: view}, nil
}

func (h *handlers) createClientConfig(ctx context.Context, in *struct{ Body ClientCreateBody }) (*ClientOutput, error) {
	svc, ok := h.svc.(ClientConfigService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.SaveClientConfig(ctx, in.Body.save())
	if err != nil {
		return nil, clientProblem(err)
	}
	return &ClientOutput{Body: view}, nil
}

func (h *handlers) updateClientConfig(ctx context.Context, in *ClientPatchInput) (*ClientOutput, error) {
	svc, ok := h.svc.(ClientConfigService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	view, err := svc.SaveClientConfig(ctx, patchSave(in.ID, in.Body))
	if err != nil {
		return nil, clientProblem(err)
	}
	return &ClientOutput{Body: view}, nil
}

func (h *handlers) testClientConfig(ctx context.Context, in *struct {
	ID string `path:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
}) (*struct{ Body ClientTest }, error) {
	svc, ok := h.svc.(ClientConfigService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	result, err := svc.TestClientConfig(ctx, in.ID)
	if err != nil {
		return nil, clientProblem(err)
	}
	return &struct{ Body ClientTest }{Body: result}, nil
}

// clientProblem is the one client configuration error translation.
func clientProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, client.ErrConfigNotFound):
		return NewProblem(http.StatusNotFound, "client_not_found")
	case errors.Is(err, client.ErrConfigRequest):
		return NewProblem(http.StatusBadRequest, "body_invalid")
	case errors.Is(err, client.ErrConfigConflict):
		return NewProblem(http.StatusConflict, "client_conflict")
	case errors.Is(err, client.ErrConfigKey), errors.Is(err, client.ErrConfigReplayKey):
		return NewProblem(http.StatusConflict, "client_key_unavailable")
	case errors.Is(err, client.ErrConfigSchema):
		return NewProblem(http.StatusConflict, "client_schema_conflict")
	case errors.Is(err, client.ErrConfigEmptyPatch):
		return NewProblem(http.StatusUnprocessableEntity, "client_patch_empty")
	case errors.Is(err, client.ErrConfigRequired):
		return NewProblem(http.StatusUnprocessableEntity, "client_secret_required")
	case errors.Is(err, client.ErrPinRequired), errors.Is(err, client.ErrPinMismatch):
		return NewProblem(http.StatusConflict, "client_pin_mismatch")
	case errors.Is(err, settings.ErrUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "schema_unsupported")
	case errors.Is(err, settings.ErrFieldInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "field_invalid")
	case errors.Is(err, settings.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, client.ErrConfigField):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, client.ErrItemNotFound):
		return NewProblem(http.StatusNotFound, "item_not_found")
	}
	var refusal *outbound.Error
	if errors.As(err, &refusal) {
		switch refusal.Reason {
		case outbound.ReasonBudgetExhausted:
			return WithRetryAfter(NewProblem(http.StatusTooManyRequests, refusal.Reason), transportRetryAfter(refusal))
		case outbound.ReasonQueueFull:
			return NewProblem(http.StatusServiceUnavailable, refusal.Reason)
		case outbound.ReasonHostForbidden:
			return NewProblem(http.StatusMisdirectedRequest, refusal.Reason)
		case outbound.ReasonRejected:
			if refusal.Params["tls"] == "pin_mismatch" {
				return NewProblem(http.StatusConflict, "client_pin_mismatch")
			}
		}
		return NewProblem(http.StatusUnprocessableEntity, "client_test_failed")
	}
	var refused *ingest.Error
	if errors.As(err, &refused) {
		return NewProblem(http.StatusUnprocessableEntity, "client_test_failed")
	}
	if errors.Is(err, client.ErrClientRejected) || errors.Is(err, client.ErrSABRefused) ||
		errors.Is(err, client.ErrArtifactBoundary) {
		return NewProblem(http.StatusUnprocessableEntity, "client_test_failed")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// Register the client settings operations in the shared operation table.
func clientOperations(h *handlers) []operation {
	unavailable := map[int][]string{http.StatusServiceUnavailable: {"draining", "recovering"}}
	read := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"client_not_found"},
		http.StatusConflict:            {"client_schema_conflict"},
		http.StatusUnprocessableEntity: {"validation_failed"},
	}
	for status, codes := range unavailable {
		read[status] = codes
	}
	write := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "secret_in_url"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden", "cross_origin_denied"},
		http.StatusNotFound:              {"client_not_found"},
		http.StatusConflict:              {"client_conflict", "client_key_unavailable", "client_schema_conflict", "client_pin_mismatch"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"validation_failed", "client_patch_empty", "client_secret_required", "client_test_failed"},
		http.StatusTooManyRequests:       {"budget_exhausted"},
		http.StatusServiceUnavailable:    {"queue_full", "draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getClientSchema", Method: http.MethodGet, Path: Prefix + "/settings/clients/schema", Summary: "Read a download client field inventory", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.clientSchema) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "getClientConfig", Method: http.MethodGet, Path: Prefix + "/settings/clients/{id}", Summary: "Read a download client", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.readClientConfig) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "createClientConfig", Method: http.MethodPost, Path: Prefix + "/settings/clients", Summary: "Add a download client", Tags: []string{"settings"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createClientConfig) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: write,
		},
		{
			op:       huma.Operation{OperationID: "updateClientConfig", Method: http.MethodPatch, Path: Prefix + "/settings/clients/{id}", Summary: "Edit a download client", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.updateClientConfig) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: write,
		},
		{
			op:       huma.Operation{OperationID: "testClientConfig", Method: http.MethodPost, Path: Prefix + "/settings/clients/{id}/test", Summary: "Test a download client", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.testClientConfig) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: write,
		},
	}
}

// SettingsSubject is the current delivery subject projected onto every
// authorized settings response. It is minted per delivery from the current
// principal; historical operations never rewrite it.
type SettingsSubject struct {
	Kind          string `json:"kind" enum:"user,local_bypass"`
	PermissionKey string `json:"permissionKey" pattern:"^[0-9a-f]{64}$"`
	InstallID     string `json:"installId" pattern:"^[0-9a-f]{12}$"`
	URLBase       string `json:"urlBase" maxLength:"1024"`
	RestoreEpoch  string `json:"restoreEpoch" pattern:"^[1-9][0-9]*$"`
	SubjectID     string `json:"subjectId,omitempty" pattern:"^[1-9][0-9]*$"`
	UserRevision  string `json:"userRevision,omitempty" pattern:"^[1-9][0-9]*$"`
	Role          string `json:"role,omitempty" enum:"admin,member,viewer"`
}

// SettingsField is one admitted field in the generic settings grammar.
type SettingsField struct {
	ID       string   `json:"id" maxLength:"128"`
	Kind     string   `json:"kind" enum:"boolean,string,integer,enum,secret"`
	Required bool     `json:"required"`
	Nullable bool     `json:"nullable"`
	ReadOnly bool     `json:"readOnly"`
	Masked   bool     `json:"masked"`
	MaxBytes int      `json:"maxBytes,omitempty" maximum:"65536"`
	Unit     string   `json:"unit" enum:"none,count,port"`
	Minimum  string   `json:"minimum,omitempty" maxLength:"32"`
	Maximum  string   `json:"maximum,omitempty" maxLength:"32"`
	Options  []string `json:"options,omitempty" maxItems:"256"`
}

// SettingsSchema is the admitted field inventory of one settings resource.
type SettingsSchema struct {
	Subject      SettingsSubject `json:"subject"`
	ID           string          `json:"id" maxLength:"256"`
	Revision     string          `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
	ProviderKind string          `json:"providerKind" maxLength:"256"`
	ResourceKind string          `json:"resourceKind" maxLength:"64"`
	Group        string          `json:"group" maxLength:"64"`
	Digest       string          `json:"schemaDigest" pattern:"^[0-9a-f]{64}$"`
	Fields       []SettingsField `json:"fields" maxItems:"128" nullable:"false"`
}

// SettingsSafeValue is one projected non-secret value.
type SettingsSafeValue struct {
	FieldID string `json:"fieldId" maxLength:"128"`
	Kind    string `json:"kind" maxLength:"32"`
	Value   string `json:"value,omitempty" maxLength:"4096"`
	Bool    *bool  `json:"bool,omitempty"`
	Null    bool   `json:"null,omitempty"`
}

// SettingsSecretState reports only credential presence.
type SettingsSecretState struct {
	FieldID      string `json:"fieldId" maxLength:"128"`
	Configured   bool   `json:"configured"`
	NeedsReentry bool   `json:"needsReentry"`
}

// SettingsSnapshot is the current authorized projection of one resource.
type SettingsSnapshot struct {
	Subject        SettingsSubject       `json:"subject"`
	Kind           string                `json:"kind" maxLength:"64"`
	ID             string                `json:"id" maxLength:"128"`
	Revision       string                `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
	SchemaID       string                `json:"schemaId" maxLength:"256"`
	SchemaRevision string                `json:"schemaRevision" pattern:"^[1-9][0-9]{0,18}$"`
	Values         []SettingsSafeValue   `json:"values" maxItems:"128" nullable:"false"`
	SecretStates   []SettingsSecretState `json:"credentialStates" maxItems:"128" nullable:"false"`
}

// SettingsResourceSummary is one catalog resource entry.
type SettingsResourceSummary struct {
	Kind     string `json:"kind" maxLength:"64"`
	ID       string `json:"id" maxLength:"128"`
	SchemaID string `json:"schemaId" maxLength:"256"`
	Revision string `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
	State    string `json:"state" enum:"configured,empty,denied,unavailable,partial"`
}

// SettingsGroupDescriptor is one settings group in the catalog.
type SettingsGroupDescriptor struct {
	ID        string                    `json:"id" maxLength:"64"`
	Resources []SettingsResourceSummary `json:"resources" maxItems:"500" nullable:"false"`
}

// SettingsCatalog is the eight-group settings catalog.
type SettingsCatalog struct {
	Subject  SettingsSubject           `json:"subject"`
	Contract string                    `json:"contract" enum:"settings.1"`
	Revision string                    `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
	Groups   []SettingsGroupDescriptor `json:"groups" minItems:"8" maxItems:"8" nullable:"false"`
}

// SettingsResourcePage is one keyset page of resources.
type SettingsResourcePage struct {
	Subject            SettingsSubject           `json:"subject"`
	Items              []SettingsResourceSummary `json:"items" maxItems:"500" nullable:"false"`
	Total              int                       `json:"total" maximum:"1000000"`
	CollectionRevision string                    `json:"collectionRevision" pattern:"^[1-9][0-9]{0,18}$"`
	NextCursor         string                    `json:"nextCursor,omitempty" maxLength:"8192"`
	Changed            bool                      `json:"changed"`
}

// SettingsValueInput is one submitted field value. A secret replacement
// value is write-only and never appears in any response.
type SettingsValueInput struct {
	FieldID string `json:"fieldId" minLength:"1" maxLength:"128"`
	Kind    string `json:"kind" enum:"boolean,string,integer,enum,secret,null"`
	Value   string `json:"value,omitempty" maxLength:"4096"`
	Bool    *bool  `json:"bool,omitempty"`
	Action  string `json:"action,omitempty" enum:"keep,replace,clear"`
}

// SettingsSaveBody is one CAS patch proposal against a read snapshot.
type SettingsSaveBody struct {
	RequestID        string               `json:"requestId" pattern:"^[0-9a-f]{32}$"`
	ExpectedRevision string               `json:"expectedRevision" pattern:"^[1-9][0-9]{0,18}$"`
	SchemaRevision   string               `json:"schemaRevision" pattern:"^[1-9][0-9]{0,18}$"`
	SchemaDigest     string               `json:"schemaDigest" pattern:"^[0-9a-f]{64}$"`
	Values           []SettingsValueInput `json:"values" minItems:"1" maxItems:"128"`
	Origin           string               `json:"origin" enum:"settings.downloaders,wizard.downloader"`
}

// SettingsDecision is one bounded diagnostic step. It carries no values.
type SettingsDecision struct {
	Sequence   int    `json:"sequence" minimum:"1" maximum:"32"`
	Origin     string `json:"origin" maxLength:"64"`
	Phase      string `json:"phase" enum:"validate,refuse,commit,reconcile"`
	ReasonCode string `json:"reasonCode" maxLength:"64"`
	Outcome    string `json:"outcome" enum:"committed,refused,unknown,reconciled"`
	ObservedAt int64  `json:"observedAt"`
	JobID      int64  `json:"jobId,omitempty" minimum:"1"`
	BoundaryID string `json:"boundaryId" maxLength:"128"`
}

// SettingsOperation is the reconstructed outcome of one save request.
type SettingsOperation struct {
	Subject        SettingsSubject    `json:"subject"`
	ID             string             `json:"id" maxLength:"128"`
	Revision       string             `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
	ResourceKind   string             `json:"resourceKind" maxLength:"64"`
	ResourceID     string             `json:"resourceId" maxLength:"128"`
	RequestID      string             `json:"requestId" pattern:"^[0-9a-f]{32}$"`
	State          string             `json:"state" enum:"pending,committed,reconciling,refused,failed"`
	Effect         string             `json:"effect" enum:"not_started,accepted,unknown,reconciled"`
	ConfigRevision string             `json:"configRevision,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	JobID          int64              `json:"jobId,omitempty" minimum:"1"`
	Origin         string             `json:"origin" maxLength:"64"`
	Replayed       bool               `json:"replayed,omitempty"`
	Decisions      []SettingsDecision `json:"decisions" maxItems:"32" nullable:"false"`
	CreatedAt      int64              `json:"createdAt"`
	UpdatedAt      int64              `json:"updatedAt"`
}

// SettingsResult is a committed or replayed save.
type SettingsResult struct {
	Subject   SettingsSubject   `json:"subject"`
	Snapshot  SettingsSnapshot  `json:"snapshot"`
	Operation SettingsOperation `json:"operation"`
}

// SettingsOperationPage is one keyset page of diagnostic history.
type SettingsOperationPage struct {
	Subject    SettingsSubject     `json:"subject"`
	Items      []SettingsOperation `json:"items" maxItems:"50" nullable:"false"`
	Total      int                 `json:"total" maximum:"1000000"`
	NextCursor string              `json:"nextCursor,omitempty" maxLength:"8192"`
}

// SettingsService is the backend-schema settings capability the composition
// attaches. Implementations project the current delivery subject onto every
// response; a service without it answers 503 recovering.
type SettingsService interface {
	SettingsCatalog(ctx context.Context) (SettingsCatalog, error)
	SettingsResources(ctx context.Context, group, cursor string, limit int) (SettingsResourcePage, error)
	SettingsSchema(ctx context.Context, kind, id string) (SettingsSchema, error)
	SettingsRead(ctx context.Context, kind, id string) (SettingsSnapshot, error)
	SettingsSave(ctx context.Context, kind, id string, in SettingsSaveBody) (SettingsResult, error)
	SettingsOperation(ctx context.Context, kind, id, operationID string) (SettingsOperation, error)
	SettingsOperations(ctx context.Context, kind, id, cursor string, limit int) (SettingsOperationPage, error)
}

func settingsSvc(h *handlers) (SettingsService, error) {
	svc, ok := h.svc.(SettingsService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

// settingsProblem is the one settings error translation.
func settingsProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, client.ErrConfigNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, client.ErrConfigConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, client.ErrConfigSchema):
		return NewProblem(http.StatusConflict, "schema_changed")
	case errors.Is(err, client.ErrConfigRequest), errors.Is(err, client.ErrConfigKey):
		if errors.Is(err, client.ErrConfigKey) {
			return NewProblem(http.StatusConflict, "client_key_unavailable")
		}
		return NewProblem(http.StatusBadRequest, "body_invalid")
	case errors.Is(err, client.ErrConfigEmptyPatch):
		return NewProblem(http.StatusUnprocessableEntity, "patch_empty")
	case errors.Is(err, client.ErrConfigRequired):
		return NewProblem(http.StatusUnprocessableEntity, "secret_required")
	case errors.Is(err, settings.ErrUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "schema_unsupported")
	case errors.Is(err, settings.ErrFieldInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "field_invalid")
	case errors.Is(err, settings.ErrNotFound):
		return NewProblem(http.StatusNotFound, "resource_not_found")
	case errors.Is(err, client.ErrConfigField):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

type settingsResourceInput struct {
	Kind string `path:"kind" pattern:"^[a-z_]{1,64}$"`
	ID   string `path:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
}

func (h *handlers) settingsCatalog(ctx context.Context, _ *struct{}) (*struct{ Body SettingsCatalog }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsCatalog(ctx)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsCatalog }{Body: body}, nil
}

func (h *handlers) settingsResources(ctx context.Context, in *struct {
	Group  string `query:"group" maxLength:"64"`
	Cursor string `query:"cursor" maxLength:"8192"`
	Limit  int    `query:"limit" minimum:"0" maximum:"500"`
}) (*struct{ Body SettingsResourcePage }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsResources(ctx, in.Group, in.Cursor, in.Limit)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsResourcePage }{Body: body}, nil
}

func (h *handlers) settingsSchema(ctx context.Context, in *settingsResourceInput) (*struct{ Body SettingsSchema }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsSchema(ctx, in.Kind, in.ID)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsSchema }{Body: body}, nil
}

func (h *handlers) settingsRead(ctx context.Context, in *settingsResourceInput) (*struct{ Body SettingsSnapshot }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsRead(ctx, in.Kind, in.ID)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsSnapshot }{Body: body}, nil
}

func (h *handlers) settingsSave(ctx context.Context, in *struct {
	Kind string `path:"kind" pattern:"^[a-z_]{1,64}$"`
	ID   string `path:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	Body SettingsSaveBody
}) (*struct{ Body SettingsResult }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsSave(ctx, in.Kind, in.ID, in.Body)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsResult }{Body: body}, nil
}

func (h *handlers) settingsOperation(ctx context.Context, in *struct {
	OperationID string `path:"operationId" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	Kind        string `query:"kind" pattern:"^[a-z_]{1,64}$"`
	ID          string `query:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
}) (*struct{ Body SettingsOperation }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsOperation(ctx, in.Kind, in.ID, in.OperationID)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsOperation }{Body: body}, nil
}

func (h *handlers) settingsOperations(ctx context.Context, in *struct {
	Kind   string `path:"kind" pattern:"^[a-z_]{1,64}$"`
	ID     string `path:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	Cursor string `query:"cursor" maxLength:"8192"`
	Limit  int    `query:"limit" minimum:"0" maximum:"50"`
}) (*struct{ Body SettingsOperationPage }, error) {
	svc, err := settingsSvc(h)
	if err != nil {
		return nil, err
	}
	body, err := svc.SettingsOperations(ctx, in.Kind, in.ID, in.Cursor, in.Limit)
	if err != nil {
		return nil, settingsProblem(err)
	}
	return &struct{ Body SettingsOperationPage }{Body: body}, nil
}

// Register the backend-schema settings operations in the shared table.
func settingsGenericOperations(h *handlers) []operation {
	unavailable := map[int][]string{http.StatusServiceUnavailable: {"draining", "recovering"}}
	read := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"resource_not_found"},
		http.StatusConflict:            {"schema_changed", "client_key_unavailable"},
		http.StatusUnprocessableEntity: {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"},
	}
	for status, codes := range unavailable {
		read[status] = codes
	}
	write := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "secret_in_url"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden", "cross_origin_denied"},
		http.StatusNotFound:              {"resource_not_found"},
		http.StatusConflict:              {"revision_conflict", "schema_changed", "client_key_unavailable", "request_conflict"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"validation_failed", "schema_unsupported", "field_invalid", "secret_required", "patch_empty"},
		http.StatusServiceUnavailable:    {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getSettingsCatalog", Method: http.MethodGet, Path: Prefix + "/settings/catalog", Summary: "Read the settings catalog", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsCatalog) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "listSettingsResources", Method: http.MethodGet, Path: Prefix + "/settings/resources", Summary: "List settings resources", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsResources) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "getSettingsSchema", Method: http.MethodGet, Path: Prefix + "/settings/schemas/{kind}/{id}", Summary: "Read a settings resource schema", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsSchema) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "getSettingsResource", Method: http.MethodGet, Path: Prefix + "/settings/resources/{kind}/{id}", Summary: "Read a settings resource", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsRead) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "saveSettingsResource", Method: http.MethodPost, Path: Prefix + "/settings/resources/{kind}/{id}/save", Summary: "Save a settings resource", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsSave) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: write,
		},
		{
			op:       huma.Operation{OperationID: "getSettingsOperation", Method: http.MethodGet, Path: Prefix + "/settings/operations/{operationId}", Summary: "Read a settings operation", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsOperation) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
		{
			op:       huma.Operation{OperationID: "listSettingsOperations", Method: http.MethodGet, Path: Prefix + "/settings/resources/{kind}/{id}/operations", Summary: "List settings operation history", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.settingsOperations) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: read,
		},
	}
}
