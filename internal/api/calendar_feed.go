package api

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// CalendarFeedService is the sole tokenized-subscription capability. A
// composition that does not attach it refuses; it never invents a feed.
type CalendarFeedService interface {
	PreviewCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedPreviewInput) (library.FeedPreview, error)
	CreateCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedCreate) (library.FeedMeta, bool, error)
	ListCalendarFeeds(ctx context.Context, actor auth.Actor) ([]library.FeedMeta, error)
	PatchCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedPatch) (library.FeedMeta, bool, error)
	RevokeCalendarFeed(ctx context.Context, actor auth.Actor, in library.FeedRevoke) (bool, error)
}

type FeedMetaDTO struct {
	ID            string              `json:"id"`
	Revision      string              `json:"revision"`
	Label         string              `json:"label"`
	Query         library.FeedScope   `json:"query"`
	Options       library.FeedOptions `json:"options"`
	Configured    bool                `json:"configured"`
	Revoked       bool                `json:"revoked"`
	RelativePath  string              `json:"relativePath"`
	ScopeRevision string              `json:"scopeRevision"`
}

func feedMetaDTO(m library.FeedMeta) FeedMetaDTO {
	return FeedMetaDTO{
		ID: strconv.FormatInt(m.ID, 10), Revision: strconv.FormatInt(m.Revision, 10),
		Label: m.Label, Query: m.Query, Options: m.Options, Configured: m.Configured,
		Revoked: m.Revoked, RelativePath: m.RelativePath, ScopeRevision: m.ScopeRevision,
	}
}

type FeedPreviewBody struct {
	Query   library.FeedScope   `json:"query"`
	Options library.FeedOptions `json:"options"`
	From    string              `json:"from" minLength:"10" maxLength:"10"`
	To      string              `json:"to" minLength:"10" maxLength:"10"`
	Limit   *int                `json:"limit,omitempty" minimum:"1" maximum:"500"`
	Cursor  *string             `json:"cursor,omitempty" maxLength:"8192"`
}

type FeedPreviewInput struct {
	Body FeedPreviewBody
}

type FeedPreviewOutput struct {
	Body library.FeedPreview
}

type FeedCreateBody struct {
	RequestID             string              `json:"requestId" minLength:"1" maxLength:"128"`
	Label                 string              `json:"label" minLength:"1" maxLength:"80"`
	Token                 string              `json:"token" minLength:"64" maxLength:"64" format:"password"`
	Query                 library.FeedScope   `json:"query"`
	Options               library.FeedOptions `json:"options"`
	ExpectedScopeRevision string              `json:"expectedScopeRevision" minLength:"64" maxLength:"64"`
}

type FeedCreateInput struct {
	Body FeedCreateBody
}

type FeedCreateOutput struct {
	Status int
	Body   FeedMetaDTO
}

type FeedListInput struct {
	Limit  int    `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	Cursor string `query:"cursor,omitempty" maxLength:"8192"`
}

type FeedPageDTO struct {
	Items      []FeedMetaDTO `json:"items"`
	NextCursor string        `json:"nextCursor,omitempty"`
}

type FeedListOutput struct {
	Body FeedPageDTO
}

type FeedPatchBody struct {
	RequestID             string               `json:"requestId" minLength:"1" maxLength:"128"`
	ExpectedRevision      string               `json:"expectedRevision" minLength:"1"`
	ExpectedScopeRevision string               `json:"expectedScopeRevision" minLength:"64" maxLength:"64"`
	Label                 *string              `json:"label,omitempty" minLength:"1" maxLength:"80"`
	Query                 *library.FeedScope   `json:"query,omitempty"`
	Options               *library.FeedOptions `json:"options,omitempty"`
}

type FeedPatchInput struct {
	ID   string `path:"id"`
	Body FeedPatchBody
}

type FeedPatchOutput struct {
	Body FeedMetaDTO
}

type FeedRevokeBody struct {
	RequestID        string `json:"requestId" minLength:"1" maxLength:"128"`
	ExpectedRevision string `json:"expectedRevision" minLength:"1"`
}

type FeedRevokeInput struct {
	ID   string `path:"id"`
	Body FeedRevokeBody
}

type FeedRevokeOutput struct {
	Status int
}

func feedProblem(err error) error {
	switch {
	case errors.Is(err, library.ErrFeedTokenConflict):
		return NewProblem(http.StatusConflict, "token_conflict")
	case errors.Is(err, library.ErrFeedRevoked):
		return NewProblem(http.StatusConflict, "feed_revoked")
	case errors.Is(err, library.ErrFeedTooLarge):
		return NewProblem(http.StatusUnprocessableEntity, "feed_too_large")
	case errors.Is(err, library.ErrFeedStampUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
	default:
		return everydayProblem(err)
	}
}

func parseRevision(s string) (int64, error) {
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil || v <= 0 || strconv.FormatInt(v, 10) != s {
		return 0, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return v, nil
}

func (h *handlers) feedSvc(ctx context.Context) (CalendarFeedService, auth.Actor, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, auth.Actor{}, err
	}
	svc, ok := h.svc.(CalendarFeedService)
	if !ok {
		return nil, auth.Actor{}, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, actor, nil
}

func (h *handlers) previewCalendarFeed(ctx context.Context, in *FeedPreviewInput) (*FeedPreviewOutput, error) {
	svc, actor, err := h.feedSvc(ctx)
	if err != nil {
		return nil, err
	}
	if in.Body.Cursor != nil && *in.Body.Cursor == "" {
		return nil, NewProblem(http.StatusBadRequest, "body_invalid")
	}
	limit := 0
	if in.Body.Limit != nil {
		limit = *in.Body.Limit
	}
	cursor := ""
	if in.Body.Cursor != nil {
		cursor = *in.Body.Cursor
	}
	p, err := svc.PreviewCalendarFeed(ctx, actor, library.FeedPreviewInput{
		Scope: in.Body.Query, Options: in.Body.Options,
		From: in.Body.From, To: in.Body.To, Limit: limit, Cursor: cursor,
	})
	if err != nil {
		return nil, feedProblem(err)
	}
	return &FeedPreviewOutput{Body: p}, nil
}

func (h *handlers) createCalendarFeed(ctx context.Context, in *FeedCreateInput) (*FeedCreateOutput, error) {
	svc, actor, err := h.feedSvc(ctx)
	if err != nil {
		return nil, err
	}
	m, replayed, err := svc.CreateCalendarFeed(ctx, actor, library.FeedCreate{
		RequestID: in.Body.RequestID, Label: in.Body.Label, Token: in.Body.Token,
		Query: in.Body.Query, Options: in.Body.Options, ExpectedScopeRevision: in.Body.ExpectedScopeRevision,
	})
	if err != nil {
		return nil, feedProblem(err)
	}
	status := http.StatusCreated
	if replayed {
		status = http.StatusOK
	}
	return &FeedCreateOutput{Status: status, Body: feedMetaDTO(m)}, nil
}

func (h *handlers) listCalendarFeeds(ctx context.Context, in *FeedListInput) (*FeedListOutput, error) {
	svc, actor, err := h.feedSvc(ctx)
	if err != nil {
		return nil, err
	}
	feeds, err := svc.ListCalendarFeeds(ctx, actor)
	if err != nil {
		return nil, feedProblem(err)
	}
	var after int64
	if in.Cursor != "" {
		raw, err := base64.RawURLEncoding.DecodeString(in.Cursor)
		if err != nil {
			return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
		}
		v, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || v < 0 {
			return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
		}
		after = v
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 50
	}
	page := FeedPageDTO{Items: []FeedMetaDTO{}}
	for _, m := range feeds {
		if m.ID <= after {
			continue
		}
		if len(page.Items) >= limit {
			page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(page.Items[len(page.Items)-1].IDInt(), 10)))
			break
		}
		page.Items = append(page.Items, feedMetaDTO(m))
	}
	return &FeedListOutput{Body: page}, nil
}

func (d FeedMetaDTO) IDInt() int64 {
	v, _ := strconv.ParseInt(d.ID, 10, 64)
	return v
}

func (h *handlers) patchCalendarFeed(ctx context.Context, in *FeedPatchInput) (*FeedPatchOutput, error) {
	svc, actor, err := h.feedSvc(ctx)
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(in.ID, 10, 64)
	if err != nil || id <= 0 {
		return nil, NewProblem(http.StatusNotFound, "feed_not_found")
	}
	rev, err := parseRevision(in.Body.ExpectedRevision)
	if err != nil {
		return nil, err
	}
	m, _, err := svc.PatchCalendarFeed(ctx, actor, library.FeedPatch{
		ID: id, RequestID: in.Body.RequestID, ExpectedRevision: rev,
		ExpectedScopeRevision: in.Body.ExpectedScopeRevision,
		Label:                 in.Body.Label, Query: in.Body.Query, Options: in.Body.Options,
	})
	if err != nil {
		return nil, feedProblem(err)
	}
	return &FeedPatchOutput{Body: feedMetaDTO(m)}, nil
}

func (h *handlers) revokeCalendarFeed(ctx context.Context, in *FeedRevokeInput) (*FeedRevokeOutput, error) {
	svc, actor, err := h.feedSvc(ctx)
	if err != nil {
		return nil, err
	}
	id, err := strconv.ParseInt(in.ID, 10, 64)
	if err != nil || id <= 0 {
		return nil, NewProblem(http.StatusNotFound, "feed_not_found")
	}
	rev, err := parseRevision(in.Body.ExpectedRevision)
	if err != nil {
		return nil, err
	}
	if _, err := svc.RevokeCalendarFeed(ctx, actor, library.FeedRevoke{
		ID: id, RequestID: in.Body.RequestID, ExpectedRevision: rev,
	}); err != nil {
		return nil, feedProblem(err)
	}
	return &FeedRevokeOutput{Status: http.StatusNoContent}, nil
}

// calendarFeedOperations registers the sole feed configuration surface.
func calendarFeedOperations(h *handlers) []operation {
	readErr := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url", "body_invalid", "cursor_invalid"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"feed_not_found"},
		http.StatusUnprocessableEntity: {"validation_failed", "feed_too_large"},
		http.StatusServiceUnavailable:  {"draining", "recovering", "dependency_unavailable"},
	}
	writeErr := operationErrors(readErr, map[int][]string{
		http.StatusConflict: {"revision_conflict", "token_conflict", "feed_revoked"},
	})
	return []operation{
		{
			op:       huma.Operation{OperationID: "previewCalendarFeed", Method: http.MethodPost, Path: Prefix + "/calendar/feed-previews", Summary: "Preview the tokenized Calendar feed", Tags: []string{"calendar"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewCalendarFeed) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "createCalendarFeed", Method: http.MethodPost, Path: Prefix + "/calendar/feeds", Summary: "Create the tokenized Calendar feed", Tags: []string{"calendar"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createCalendarFeed) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "listCalendarFeeds", Method: http.MethodGet, Path: Prefix + "/calendar/feeds", Summary: "List the caller's Calendar feeds", Tags: []string{"calendar"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listCalendarFeeds) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "patchCalendarFeed", Method: http.MethodPatch, Path: Prefix + "/calendar/feeds/{id}", Summary: "Replace feed label, scope or options", Tags: []string{"calendar"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchCalendarFeed) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "revokeCalendarFeed", Method: http.MethodDelete, Path: Prefix + "/calendar/feeds/{id}", Summary: "Revoke the tokenized Calendar feed", Tags: []string{"calendar"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.revokeCalendarFeed) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: writeErr,
		},
	}
}
