package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/preferences"
)

// PreferencesService is the current cookie user's five-field preference
// capability. A composition without it refuses, never an invented default.
type PreferencesService interface {
	CurrentPreferences(ctx context.Context, actor auth.Actor) (PreferenceSnapshot, error)
	PatchCurrentPreferences(ctx context.Context, actor auth.Actor, patch PreferencePatchBody, expected int64, requestID string) (PreferenceSnapshot, error)
	PreferenceLocales(ctx context.Context) (LocaleManifest, error)
}

// PreferenceSnapshot is the current user's five fields with their exact
// revision. Revision travels as a canonical decimal string so a user id
// or revision beside 2^53 never rounds. Absent is revision "0" with the
// defaults; the read that produced it created no row.
type PreferenceSnapshot struct {
	Subject       SettingsSubject `json:"subject"`
	State         string          `json:"state" enum:"absent,configured"`
	Revision      string          `json:"revision" pattern:"^(0|[1-9][0-9]*)$"`
	Theme         string          `json:"theme" enum:"dark,light,system"`
	Density       string          `json:"density" enum:"comfortable,compact"`
	ReducedMotion bool            `json:"reducedMotion"`
	Language      string          `json:"language" maxLength:"64"`
	Advanced      bool            `json:"advanced"`
}

// PreferencePatchBody is one CAS patch. ExpectedRevision "0" asserts the
// row is absent (first save from 0); a positive value asserts that exact
// revision. Omitted fields keep their stored value.
type PreferencePatchBody struct {
	RequestID        string  `json:"requestId" pattern:"^[0-9a-f]{32}$"`
	ExpectedRevision string  `json:"expectedRevision" pattern:"^(0|[1-9][0-9]*)$"`
	Theme            *string `json:"theme,omitempty" enum:"dark,light,system"`
	Density          *string `json:"density,omitempty" enum:"comfortable,compact"`
	ReducedMotion    *bool   `json:"reducedMotion,omitempty"`
	Language         *string `json:"language,omitempty" maxLength:"64"`
	Advanced         *bool   `json:"advanced,omitempty"`
}

// LocaleManifest is the compiled locale inventory with truthful fallback.
type LocaleManifest struct {
	Subject  SettingsSubject    `json:"subject"`
	Locales  []PreferenceLocale `json:"locales" minItems:"1" maxItems:"64" nullable:"false"`
	Fallback string             `json:"fallback" maxLength:"64"`
}

type PreferenceLocale struct {
	Tag      string `json:"tag" maxLength:"64"`
	Fallback string `json:"fallback" maxLength:"64"`
}

type PreferenceOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         PreferenceSnapshot
}

type LocaleManifestOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         LocaleManifest
}

func preferenceProblem(err error) error {
	switch {
	case errors.Is(err, preferences.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, preferences.ErrBypassConflict):
		return NewProblem(http.StatusConflict, "bypass_no_preference")
	case errors.Is(err, preferences.ErrReplayConflict):
		return NewProblem(http.StatusConflict, "idempotency_conflict")
	case errors.Is(err, preferences.ErrConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, preferences.ErrValidation):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, preferences.ErrUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	default:
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
}

func preferencesSvc(h *handlers) (PreferencesService, error) {
	svc, ok := h.svc.(PreferencesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func (h *handlers) getCurrentPreferences(ctx context.Context, _ *struct{}) (*PreferenceOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := preferencesSvc(h)
	if err != nil {
		return nil, err
	}
	snap, err := svc.CurrentPreferences(ctx, actor)
	if err != nil {
		return nil, preferenceProblem(err)
	}
	return &PreferenceOutput{CacheControl: "no-store", Body: snap}, nil
}

func (h *handlers) patchCurrentPreferences(ctx context.Context, in *struct{ Body PreferencePatchBody }) (*PreferenceOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := preferencesSvc(h)
	if err != nil {
		return nil, err
	}
	expected, perr := strconv.ParseInt(in.Body.ExpectedRevision, 10, 64)
	if perr != nil || expected < 0 || strconv.FormatInt(expected, 10) != in.Body.ExpectedRevision {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	snap, err := svc.PatchCurrentPreferences(ctx, actor, in.Body, expected, in.Body.RequestID)
	if err != nil {
		return nil, preferenceProblem(err)
	}
	return &PreferenceOutput{CacheControl: "no-store", Body: snap}, nil
}

func (h *handlers) listPreferenceLocales(ctx context.Context, _ *struct{}) (*LocaleManifestOutput, error) {
	if _, err := everydayActor(ctx); err != nil {
		return nil, err
	}
	svc, err := preferencesSvc(h)
	if err != nil {
		return nil, err
	}
	man, err := svc.PreferenceLocales(ctx)
	if err != nil {
		return nil, preferenceProblem(err)
	}
	return &LocaleManifestOutput{CacheControl: "no-store", Body: man}, nil
}

// preferencesOperations registers the current user's preference read,
// patch and locale manifest. GET is read-only and never creates a row.
func preferencesOperations(h *handlers) []operation {
	readErr := map[int][]string{
		http.StatusBadRequest:         {"secret_in_url"},
		http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:          {"forbidden"},
		http.StatusServiceUnavailable: {"draining", "recovering"},
	}
	writeErr := operationErrors(readErr, map[int][]string{
		http.StatusConflict:            {"revision_conflict", "idempotency_conflict", "bypass_no_preference"},
		http.StatusUnprocessableEntity: {"validation_failed"},
	})
	return []operation{
		{
			op:       huma.Operation{OperationID: "getCurrentPreferences", Method: http.MethodGet, Path: Prefix + "/preferences/current", Summary: "Read the current user's five-field preferences", Tags: []string{"preferences"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getCurrentPreferences) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "patchCurrentPreferences", Method: http.MethodPatch, Path: Prefix + "/preferences/current", Summary: "Patch the current user's five-field preferences", Tags: []string{"preferences"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchCurrentPreferences) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "listPreferenceLocales", Method: http.MethodGet, Path: Prefix + "/preferences/locales", Summary: "Read the compiled preference locale manifest", Tags: []string{"preferences"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listPreferenceLocales) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
	}
}
