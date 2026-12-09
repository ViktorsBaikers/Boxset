package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/profile"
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

		http.StatusConflict:            {"client_schema_conflict"},
			errors: read,