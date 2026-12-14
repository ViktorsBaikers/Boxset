package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayPreferencesService is the current subject's persisted preference
// capability. A composition without it refuses, never an invented default.
type EverydayPreferencesService interface {
	EverydayPreferences(ctx context.Context, actor auth.Actor) (library.EverydayPreference, bool, error)
	PatchEverydayPreferences(ctx context.Context, actor auth.Actor, patch library.EverydayPreferencePatch, expected *int64, requestID string) (library.EverydayPreference, bool, error)
}

// ShortcutBindingDTO is one delivered command's chord.
type ShortcutBindingDTO struct {
	Command   string   `json:"command" minLength:"1" maxLength:"64"`
	Key       string   `json:"key" minLength:"1" maxLength:"128"`
	Modifiers []string `json:"modifiers" maxItems:"4" uniqueItems:"true"`
	Enabled   bool     `json:"enabled"`
}

// ShortcutPreferenceDTO is the configured shortcut slice; its revision is
// the parent preference revision.
type ShortcutPreferenceDTO struct {
	Revision         string               `json:"revision" pattern:"^[1-9][0-9]*$"`
	SingleKeyEnabled bool                 `json:"singleKeyEnabled"`
	Bindings         []ShortcutBindingDTO `json:"bindings" maxItems:"64"`
}

// UserPreferenceDTO is the closed absent/configured representation. Absent
// carries no revision and no configuration field; configured fields stay
// null while no override was ever saved.
type UserPreferenceDTO struct {
	State           string                 `json:"state" enum:"absent,configured"`
	Revision        *string                `json:"revision"`
	DisplayLanguage *string                `json:"displayLanguage"`
	CalendarZone    *string                `json:"calendarZone"`
	Shortcuts       *ShortcutPreferenceDTO `json:"shortcuts"`
	FirstWeekday    *int64                 `json:"firstWeekday"`
	WeekHeaderKey   *string                `json:"weekHeaderKey"`
}

func apiUserPreference(p library.EverydayPreference, configured bool) UserPreferenceDTO {
	if !configured {
		return UserPreferenceDTO{State: "absent"}
	}
	rev := strconv.FormatInt(p.Revision, 10)
	out := UserPreferenceDTO{
		State: "configured", Revision: &rev,
		DisplayLanguage: p.DisplayLanguage, CalendarZone: p.CalendarZone,
		FirstWeekday: p.FirstWeekday, WeekHeaderKey: p.WeekHeaderKey,
	}
	if p.Shortcuts != nil {
		bindings := make([]ShortcutBindingDTO, 0, len(p.Shortcuts.Bindings))
		for _, b := range p.Shortcuts.Bindings {
			mods := b.Modifiers
			if mods == nil {
				mods = []string{}
			}
			bindings = append(bindings, ShortcutBindingDTO{Command: b.Command, Key: b.Key, Modifiers: mods, Enabled: b.Enabled})
		}
		out.Shortcuts = &ShortcutPreferenceDTO{
			Revision:         strconv.FormatInt(p.Shortcuts.Revision, 10),
			SingleKeyEnabled: p.Shortcuts.SingleKeyEnabled, Bindings: bindings,
		}
	}
	return out
}

type EverydayPreferenceOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         UserPreferenceDTO
}

// PatchEverydayPreferencesBody is the exact preference patch: expectedRevision
// is required, explicit null asserting absence and a positive canonical
// string asserting that exact existing parent revision.
type PatchEverydayPreferencesBody struct {
	RequestID        string            `json:"requestId" minLength:"1" maxLength:"128"`
	ExpectedRevision *string           `json:"expectedRevision"`
	DisplayLanguage  *string           `json:"displayLanguage,omitempty" maxLength:"64"`
	CalendarZone     *string           `json:"calendarZone,omitempty" maxLength:"128"`
	Shortcuts        *ShortcutPatchDTO `json:"shortcuts,omitempty"`
	FirstWeekday     *int64            `json:"firstWeekday,omitempty" minimum:"1" maximum:"7"`
	WeekHeaderKey    *string           `json:"weekHeaderKey,omitempty" maxLength:"128"`
}

type ShortcutPatchDTO struct {
	SingleKeyEnabled bool                 `json:"singleKeyEnabled"`
	Bindings         []ShortcutBindingDTO `json:"bindings" maxItems:"64"`
}

type PatchEverydayPreferencesInput struct {
	Body PatchEverydayPreferencesBody
}

func everydayPreferenceProblem(err error) error {
	switch {
	case errors.Is(err, library.ErrEverydayReplayConflict):
		return NewProblem(http.StatusConflict, "idempotency_conflict")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, library.ErrEverydayConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	default:
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
}

func (h *handlers) getEverydayPreferences(ctx context.Context, _ *struct{}) (*EverydayPreferenceOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayPreferencesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	p, configured, err := svc.EverydayPreferences(ctx, actor)
	if err != nil {
		return nil, everydayPreferenceProblem(err)
	}
	return &EverydayPreferenceOutput{CacheControl: "no-store", Body: apiUserPreference(p, configured)}, nil
}

func (h *handlers) patchEverydayPreferences(ctx context.Context, in *PatchEverydayPreferencesInput) (*EverydayPreferenceOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayPreferencesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var expected *int64
	if in.Body.ExpectedRevision != nil {
		v, perr := strconv.ParseInt(*in.Body.ExpectedRevision, 10, 64)
		if perr != nil || v <= 0 || strconv.FormatInt(v, 10) != *in.Body.ExpectedRevision {
			return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		expected = &v
	}
	patch := library.EverydayPreferencePatch{
		DisplayLanguage: in.Body.DisplayLanguage,
		CalendarZone:    in.Body.CalendarZone,
		FirstWeekday:    in.Body.FirstWeekday,
		WeekHeaderKey:   in.Body.WeekHeaderKey,
	}
	if in.Body.Shortcuts != nil {
		bindings := make([]library.EverydayShortcutBinding, 0, len(in.Body.Shortcuts.Bindings))
		for _, b := range in.Body.Shortcuts.Bindings {
			bindings = append(bindings, library.EverydayShortcutBinding{
				Command: b.Command, Key: b.Key, Modifiers: b.Modifiers, Enabled: b.Enabled,
			})
		}
		patch.Shortcuts = &library.EverydayShortcutPatch{
			SingleKeyEnabled: in.Body.Shortcuts.SingleKeyEnabled, Bindings: bindings,
		}
	}
	p, _, err := svc.PatchEverydayPreferences(ctx, actor, patch, expected, in.Body.RequestID)
	if err != nil {
		return nil, everydayPreferenceProblem(err)
	}
	// The acknowledgement is historical: callers refetch the current GET
	// before painting hints or bindings.
	return &EverydayPreferenceOutput{CacheControl: "no-store", Body: apiUserPreference(p, true)}, nil
}

// everydayPreferencesOperations registers the current subject's preference
// read and patch. GET is read-only and never fabricates a revision.
func everydayPreferencesOperations(h *handlers) []operation {
	readErr := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	writeErr := operationErrors(readErr, map[int][]string{
		http.StatusConflict: {"revision_conflict", "idempotency_conflict"},
	})
	return []operation{
		{
			op:       huma.Operation{OperationID: "getEverydayPreferences", Method: http.MethodGet, Path: Prefix + "/preferences/everyday", Summary: "Read the current subject's everyday preferences", Tags: []string{"preferences"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getEverydayPreferences) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "patchEverydayPreferences", Method: http.MethodPatch, Path: Prefix + "/preferences/everyday", Summary: "Patch the current subject's everyday preferences", Tags: []string{"preferences"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchEverydayPreferences) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: writeErr,
		},
	}
}
