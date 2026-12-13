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

// EverydayService is the authorized agenda + persisted-zone capability. A
// composition that does not attach it refuses, never answers an empty page
// or an invented zone.
type EverydayService interface {
	EverydayCalendar(ctx context.Context, actor auth.Actor, q library.EverydayCalendarQuery) (library.EverydayCalendarPage, error)
	EverydayZone(ctx context.Context, actor auth.Actor) (library.EverydayPreference, bool, error)
	PatchEverydayZone(ctx context.Context, actor auth.Actor, zone string, expected *int64, requestID string) (library.EverydayPreference, bool, error)
}

// CalendarZonePreference is the zone slice of the subject's preference
// representation: absent until first configured, revision as text.
type CalendarZonePreference struct {
	State        string  `json:"state" enum:"absent,configured"`
	Revision     *string `json:"revision"`
	CalendarZone *string `json:"calendarZone"`
}

func apiZonePreference(p library.EverydayPreference, configured bool) CalendarZonePreference {
	if !configured {
		return CalendarZonePreference{State: "absent"}
	}
	rev := strconv.FormatInt(p.Revision, 10)
	return CalendarZonePreference{State: "configured", Revision: &rev, CalendarZone: p.CalendarZone}
}

type CalendarInput struct {
	From      string `query:"from" minLength:"10" maxLength:"10"`
	To        string `query:"to" minLength:"10" maxLength:"10"`
	Zone      string `query:"zone" minLength:"1" maxLength:"128"`
	Kind      string `query:"kind,omitempty" enum:"all,movie,series"`
	LibraryID int64  `query:"libraryId" minimum:"0" default:"0"`
	SlotID    int64  `query:"slotId" minimum:"0" default:"0"`
	Limit     int    `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	Cursor    string `query:"cursor,omitempty" maxLength:"512"`
}

type CalendarOutput struct {
	Body library.EverydayCalendarPage
}

type CalendarZoneOutput struct {
	Body CalendarZonePreference
}

type PatchCalendarZoneBody struct {
	Zone             string  `json:"zone" minLength:"1" maxLength:"128"`
	ExpectedRevision *string `json:"expectedRevision"`
	RequestID        string  `json:"requestId" minLength:"1" maxLength:"128"`
}

type PatchCalendarZoneInput struct {
	Body PatchCalendarZoneBody
}

func everydayActor(ctx context.Context) (auth.Actor, error) {
	if _, err := movieReader(ctx); err != nil {
		return auth.Actor{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	return actor, nil
}

func (h *handlers) everydayCalendar(ctx context.Context, in *CalendarInput) (*CalendarOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	q := library.EverydayCalendarQuery{From: in.From, To: in.To, Zone: in.Zone, Kind: in.Kind,
		Limit: in.Limit, Cursor: in.Cursor}
	if in.LibraryID > 0 {
		q.LibraryID = &in.LibraryID
	}
	if in.SlotID > 0 {
		q.SlotID = &in.SlotID
	}
	page, err := svc.EverydayCalendar(ctx, actor, q)
	if err != nil {
		return nil, everydayProblem(err)
	}
	return &CalendarOutput{Body: page}, nil
}

func (h *handlers) everydayZone(ctx context.Context, _ *struct{}) (*CalendarZoneOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	p, configured, err := svc.EverydayZone(ctx, actor)
	if err != nil {
		return nil, everydayProblem(err)
	}
	return &CalendarZoneOutput{Body: apiZonePreference(p, configured)}, nil
}

func (h *handlers) patchEverydayZone(ctx context.Context, in *PatchCalendarZoneInput) (*CalendarZoneOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayService)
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
	p, _, err := svc.PatchEverydayZone(ctx, actor, in.Body.Zone, expected, in.Body.RequestID)
	if err != nil {
		return nil, everydayProblem(err)
	}
	return &CalendarZoneOutput{Body: apiZonePreference(p, true)}, nil
}

func everydayProblem(err error) error {
	switch {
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

// everydayOperations registers the agenda read and the persisted zone.
func everydayOperations(h *handlers) []operation {
	readErr := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	writeErr := operationErrors(readErr, map[int][]string{
		http.StatusConflict: {"revision_conflict"},
	})
	return []operation{
		{
			op:       huma.Operation{OperationID: "listCalendar", Method: http.MethodGet, Path: Prefix + "/calendar", Summary: "Read the authorized agenda window", Tags: []string{"calendar"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.everydayCalendar) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "getCalendarZone", Method: http.MethodGet, Path: Prefix + "/calendar/zone", Summary: "Read the selected Calendar zone", Tags: []string{"calendar"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.everydayZone) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "patchCalendarZone", Method: http.MethodPatch, Path: Prefix + "/calendar/zone", Summary: "Persist the selected Calendar zone", Tags: []string{"calendar"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchEverydayZone) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: writeErr,
		},
	}
}
