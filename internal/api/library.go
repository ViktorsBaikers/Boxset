package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// LibraryBrowseService is the canonical title page behind the Library
// operations. A composition without it answers recovering, never a fabricated
// empty page.
type LibraryBrowseService interface {
	Browse(context.Context, library.BrowseQuery) (library.BrowsePage, error)
}

// LibrarySpineMark is one stable mark of a slot spine.
type LibrarySpineMark struct {
	ID    string `json:"id" minLength:"1" maxLength:"128"`
	State string `json:"state" enum:"missing,unaired,live,upgrade,on_disk,unmonitored"`
}

// LibrarySpine is the bounded spine window of one slot.
type LibrarySpine struct {
	Marks        []LibrarySpineMark `json:"marks" nullable:"false" maxItems:"24"`
	FullCount    int64              `json:"fullCount" minimum:"0"`
	OmittedCount int64              `json:"omittedCount" minimum:"0"`
}

// LibraryTitle is one Library Poster row. An unavailable provider identity or
// name is a typed absence, never an empty string standing for a value.
type LibraryTitle struct {
	ID                    int64        `json:"id" minimum:"1"`
	MetadataID            string       `json:"metadataId,omitempty"`
	MetadataUnavailable   bool         `json:"metadataUnavailable,omitempty"`
	Kind                  string       `json:"kind" enum:"movie,series"`
	SlotID                int64        `json:"slotId" minimum:"1"`
	Revision              int64        `json:"revision" minimum:"1"`
	Monitored             bool         `json:"monitored"`
	Profile               string       `json:"profile" maxLength:"128"`
	MediaState            string       `json:"mediaState" enum:"missing,on_disk,upgrade,live,unaired"`
	SizeBytes             int64        `json:"sizeBytes" minimum:"0"`
	Name                  string       `json:"name,omitempty" maxLength:"4096"`
	NameUnavailable       bool         `json:"nameUnavailable,omitempty"`
	NameUnavailableReason string       `json:"nameUnavailableReason,omitempty" enum:"source_unavailable,rights_unavailable,identity_conflict"`
	Spine                 LibrarySpine `json:"spine"`
	Request               *Request     `json:"request,omitempty" doc:"The caller's own request overlay for this slot, present only for its linked requester or an admin."`
}

// LibraryPage is one language-ordered page of canonical titles.
type LibraryPage struct {
	Items              []LibraryTitle `json:"items" nullable:"false" maxItems:"500"`
	Total              int64          `json:"total" minimum:"0"`
	CollectionRevision int64          `json:"collectionRevision" minimum:"0"`
	Changed            bool           `json:"changed"`
	ProjectionVersion  int64          `json:"projectionVersion" minimum:"1"`
	QueryFingerprint   string         `json:"queryFingerprint" pattern:"^[0-9a-f]{64}$"`
	ResolvedLanguage   string         `json:"resolvedLanguage" minLength:"1" maxLength:"64"`
	NextCursor         *string        `json:"nextCursor,omitempty" maxLength:"8192"`
}

// LibraryTitlesInput is one requested Poster page. The language is required:
// the order is always the stored collation of a named language, never the
// client locale.
type LibraryTitlesInput struct {
	Limit     int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	LibraryID int64  `query:"libraryId" minimum:"0"`
	Kind      string `query:"kind" enum:"movie,series"`
	Language  string `query:"language" minLength:"1" maxLength:"64" required:"true"`
	Sort      string `query:"sort" enum:"monitored,title,studio,quality-profile,added,year,cinemas,digital,physical,release-date,tmdb-rating,imdb-rating,rotten-tomatoes-rating,trakt-rating,popularity,path,size,certification,original-title,original-language,tags,collection,runtime,minimum-availability,status-bar,release-groups" default:"title"`
	Direction string `query:"direction" enum:"asc,desc" default:"asc"`
	Q         string `query:"q" doc:"Literal title or alias search. One or two codepoints after normalization use exact/prefix matching."`
	Filter    string `query:"filter" maxLength:"16384" doc:"Bounded JSON predicate document over the closed 33-property movie matrix."`
	Cursor    string `query:"cursor" maxLength:"8192"`
}

// LibraryTitlesOutput is the Poster page response.
type LibraryTitlesOutput struct {
	Body LibraryPage
}

func (h *handlers) listLibraryTitles(ctx context.Context, in *LibraryTitlesInput) (*LibraryTitlesOutput, error) {
	if err := libraryReader(ctx); err != nil {
		return nil, err
	}
	if in.Kind == "series" {
		return nil, NewProblem(http.StatusBadRequest, "query_invalid")
	}
	svc, ok := h.svc.(LibraryBrowseService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	q := library.BrowseQuery{
		Limit: in.Limit, LibraryID: library.LibraryID(in.LibraryID), Kind: in.Kind,
		Language: in.Language, Sort: in.Sort, Desc: in.Direction == "desc", Q: in.Q, Filter: in.Filter,
	}
	if in.Cursor != "" {
		q.After = library.BrowseCursorFromToken(in.Cursor)
	}
	page, err := svc.Browse(ctx, q)
	if err != nil {
		return nil, libraryProblem(err)
	}
	out := LibraryTitlesOutput{Body: LibraryPage{
		Items: make([]LibraryTitle, 0, len(page.Items)), Total: page.Total,
		CollectionRevision: page.CollectionRevision, Changed: page.Changed,
		ProjectionVersion: int64(page.ProjectionVersion),
		QueryFingerprint:  page.QueryFingerprint, ResolvedLanguage: page.ResolvedLanguage,
	}}
	for _, item := range page.Items {
		row := LibraryTitle{
			ID: int64(item.ID), MetadataID: item.MetadataID, MetadataUnavailable: item.MetadataUnavailable,
			Kind: item.Kind, SlotID: int64(item.SlotID), Revision: item.Revision,
			Monitored: item.Monitored, Profile: item.Profile, MediaState: item.MediaState,
			SizeBytes: item.SizeBytes, Name: item.Name, NameUnavailable: item.NameUnavailable,
			NameUnavailableReason: item.NameUnavailableReason,
			Spine: LibrarySpine{
				Marks:        make([]LibrarySpineMark, 0, len(item.Spine.Marks)),
				FullCount:    item.Spine.FullCount,
				OmittedCount: item.Spine.OmittedCount,
			},
		}
		for _, mark := range item.Spine.Marks {
			row.Spine.Marks = append(row.Spine.Marks, LibrarySpineMark{ID: mark.ID, State: mark.State})
		}
		out.Body.Items = append(out.Body.Items, row)
	}
	if err := h.withholdExpiredLibrary(ctx, out.Body.Items); err != nil {
		return nil, err
	}
	if err := h.applyRequestOverlay(ctx, out.Body.Items); err != nil {
		return nil, err
	}
	for i := range out.Body.Items {
		row, err := json.Marshal(out.Body.Items[i])
		if err != nil {
			return nil, NewProblem(http.StatusInternalServerError, "internal_error")
		}
		if len(row) > libraryHardRowBytes {
			return nil, NewProblem(http.StatusUnprocessableEntity, "page_too_large")
		}
	}
	if page.Next != nil {
		cursor := encodeBrowseCursor(page.Next)
		out.Body.NextCursor = &cursor
	}
	return &out, nil
}

// libraryHardRowBytes is the wire bound of one row. A row above it refuses the
// request rather than truncating a value.
const libraryHardRowBytes = 1 << 20

// withholdExpiredLibrary applies the same current source eligibility the movie
// read uses: a withheld name and provider identity are typed absences, while
// local identity, slot state, monitoring and spine stay exactly as stored.
func (h *handlers) withholdExpiredLibrary(ctx context.Context, rows []LibraryTitle) error {
	svc, ok := h.svc.(MetadataService)
	if !ok {
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	eligible, err := svc.MovieEligibility(ctx, ids)
	if err != nil {
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	for i := range rows {
		reason, present := eligible[rows[i].ID]
		if present && reason == "" {
			continue
		}
		if !present {
			reason = "source_unavailable"
		}
		rows[i].Name = ""
		rows[i].NameUnavailable = true
		rows[i].NameUnavailableReason = reason
		rows[i].MetadataID = ""
		rows[i].MetadataUnavailable = true
	}
	return nil
}

// libraryReader refuses a caller without the current library read right before
// any page or cursor is read.
func libraryReader(ctx context.Context) error {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return NewProblem(http.StatusForbidden, "forbidden")
	}
	return nil
}

// libraryProblem maps the domain's cursor and input errors to the stable wire
// codes and never echoes a raw SQL or path error.
func libraryProblem(err error) error {
	var stale library.ListCursorStale
	switch {
	case errors.As(err, &stale):
		return NewProblem(http.StatusConflict, "cursor_stale")
	case errors.Is(err, library.ErrCursorInvalid):
		return NewProblem(http.StatusBadRequest, "cursor_invalid")
	case errors.Is(err, library.ErrPageTooLarge):
		return NewProblem(http.StatusUnprocessableEntity, "page_too_large")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusBadRequest, "query_invalid")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// encodeBrowseCursor exposes the opaque cursor the domain page carries.
func encodeBrowseCursor(c *library.BrowseCursor) string {
	return c.Token()
}

// libraryOperations registers the Library Poster page.
func libraryOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "listLibraryTitles", Method: http.MethodGet, Path: Prefix + "/library/titles", Summary: "List language-ordered library titles", Tags: []string{"library"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listLibraryTitles) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{
				http.StatusBadRequest:          {"cursor_invalid", "query_invalid", "secret_in_url"},
				http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:           {"forbidden"},
				http.StatusConflict:            {"cursor_stale"},
				http.StatusUnprocessableEntity: {"validation_failed", "page_too_large"},
				http.StatusServiceUnavailable:  {"draining", "recovering"},
			},
		},
	}
}
