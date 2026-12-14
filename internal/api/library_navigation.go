package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// LibraryNavigationService is the filtered random-access surface behind the
// anchor and window operations. A composition without it answers recovering,
// never a fabricated position.
type LibraryNavigationService interface {
	Anchors(context.Context, library.BrowseQuery) (library.AnchorPage, error)
	Window(context.Context, library.WindowQuery) (library.WindowPage, error)
}

// LibraryAnchor is one sampled position of a filtered order.
type LibraryAnchor struct {
	Rank    int64  `json:"rank" minimum:"0"`
	TitleID int64  `json:"titleId" minimum:"1"`
	Seek    string `json:"seek" maxLength:"256"`
}

// LibraryAnchorPage is the bounded anchor set of one filtered order.
type LibraryAnchorPage struct {
	Anchors            []LibraryAnchor `json:"anchors" nullable:"false" maxItems:"500"`
	Total              int64           `json:"total" minimum:"0"`
	CollectionRevision int64           `json:"collectionRevision" minimum:"0"`
	QueryFingerprint   string          `json:"queryFingerprint" pattern:"^[0-9a-f]{64}$"`
	ResolvedLanguage   string          `json:"resolvedLanguage" minLength:"1" maxLength:"64"`
}

// LibraryWindowPage is one landed window and where it landed.
type LibraryWindowPage struct {
	Page         LibraryPage `json:"page"`
	StartRank    int64       `json:"startRank" minimum:"0"`
	TargetStatus string      `json:"targetStatus" enum:"found,absent"`
	TargetID     *int64      `json:"targetId,omitempty" minimum:"1"`
}

// LibraryAnchorsInput is one filtered anchor request. The language is
// required, as on the titles page: the order is always the stored collation
// of a named language, never the client locale.
type LibraryAnchorsInput struct {
	LibraryID int64  `query:"libraryId" minimum:"0"`
	Kind      string `query:"kind" enum:"movie,series"`
	Language  string `query:"language" minLength:"1" maxLength:"64" required:"true"`
	Sort      string `query:"sort" enum:"monitored,title,studio,quality-profile,added,year,cinemas,digital,physical,release-date,tmdb-rating,imdb-rating,rotten-tomatoes-rating,trakt-rating,popularity,path,size,certification,original-title,original-language,tags,collection,runtime,minimum-availability,status-bar,release-groups" default:"title"`
	Direction string `query:"direction" enum:"asc,desc" default:"asc"`
	Q         string `query:"q" doc:"Literal title or alias search. One or two codepoints after normalization use exact/prefix matching."`
	Filter    string `query:"filter" maxLength:"16384" doc:"Bounded JSON predicate document over the closed 33-property movie matrix."`
}

// LibraryAnchorsOutput is the anchor response.
type LibraryAnchorsOutput struct {
	Body LibraryAnchorPage
}

// LibraryWindowInput is one filtered window request carrying exactly one
// target: a stable titleId, a rank, or a letter.
type LibraryWindowInput struct {
	Limit                      int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	LibraryID                  int64  `query:"libraryId" minimum:"0"`
	Kind                       string `query:"kind" enum:"movie,series"`
	Language                   string `query:"language" minLength:"1" maxLength:"64" required:"true"`
	Sort                       string `query:"sort" enum:"monitored,title,studio,quality-profile,added,year,cinemas,digital,physical,release-date,tmdb-rating,imdb-rating,rotten-tomatoes-rating,trakt-rating,popularity,path,size,certification,original-title,original-language,tags,collection,runtime,minimum-availability,status-bar,release-groups" default:"title"`
	Direction                  string `query:"direction" enum:"asc,desc" default:"asc"`
	Q                          string `query:"q" doc:"Literal title or alias search. One or two codepoints after normalization use exact/prefix matching."`
	Filter                     string `query:"filter" maxLength:"16384" doc:"Bounded JSON predicate document over the closed 33-property movie matrix."`
	ExpectedCollectionRevision int64  `query:"expectedCollectionRevision" minimum:"0" required:"true" doc:"The collection revision the caller's target was computed from; a mismatch is stale."`
	Mode                       string `query:"mode" enum:"id,rank,letter" required:"true"`
	TitleID                    int64  `query:"titleId" minimum:"0" doc:"Stable title target; 0 means absent (valid ids start at 1)."`
	Rank                       int64  `query:"rank" minimum:"-1" default:"-1" doc:"Zero-based rank target; -1 (default) means absent, so rank 0 stays valid."`
	Letter                     string `query:"letter" maxLength:"1"`
}

// LibraryWindowOutput is the window response.
type LibraryWindowOutput struct {
	Body LibraryWindowPage
}

func (in LibraryAnchorsInput) browseQuery() library.BrowseQuery {
	return library.BrowseQuery{
		LibraryID: library.LibraryID(in.LibraryID), Kind: in.Kind,
		Language: in.Language, Sort: in.Sort, Desc: in.Direction == "desc", Q: in.Q, Filter: in.Filter,
	}
}

func (in LibraryWindowInput) browseQuery() library.BrowseQuery {
	return library.BrowseQuery{
		Limit: in.Limit, LibraryID: library.LibraryID(in.LibraryID), Kind: in.Kind,
		Language: in.Language, Sort: in.Sort, Desc: in.Direction == "desc", Q: in.Q, Filter: in.Filter,
	}
}

func (h *handlers) listLibraryAnchors(ctx context.Context, in *LibraryAnchorsInput) (*LibraryAnchorsOutput, error) {
	if err := libraryReader(ctx); err != nil {
		return nil, err
	}
	if in.Kind == "series" {
		return nil, NewProblem(http.StatusBadRequest, "query_invalid")
	}
	svc, ok := h.svc.(LibraryNavigationService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := svc.Anchors(ctx, in.browseQuery())
	if err != nil {
		return nil, libraryProblem(err)
	}
	out := LibraryAnchorsOutput{Body: LibraryAnchorPage{
		Anchors: make([]LibraryAnchor, 0, len(page.Anchors)), Total: page.Total,
		CollectionRevision: page.CollectionRevision, QueryFingerprint: page.QueryFingerprint,
		ResolvedLanguage: page.ResolvedLanguage,
	}}
	for _, anchor := range page.Anchors {
		out.Body.Anchors = append(out.Body.Anchors, LibraryAnchor{
			Rank: anchor.Rank, TitleID: int64(anchor.TitleID), Seek: anchor.Seek,
		})
	}
	return &out, nil
}

func (h *handlers) getLibraryWindow(ctx context.Context, in *LibraryWindowInput) (*LibraryWindowOutput, error) {
	if err := libraryReader(ctx); err != nil {
		return nil, err
	}
	if in.Kind == "series" {
		return nil, NewProblem(http.StatusBadRequest, "query_invalid")
	}
	targets := 0
	for _, present := range []bool{in.TitleID > 0, in.Rank >= 0, in.Letter != ""} {
		if present {
			targets++
		}
	}
	if targets != 1 {
		return nil, NewProblem(http.StatusBadRequest, "query_invalid")
	}
	query := library.WindowQuery{
		Query: in.browseQuery(), ExpectedCollectionRevision: in.ExpectedCollectionRevision,
		Mode: library.WindowMode(in.Mode),
	}
	switch in.Mode {
	case "id":
		if in.TitleID <= 0 {
			return nil, NewProblem(http.StatusBadRequest, "query_invalid")
		}
		query.TitleID = library.TitleID(in.TitleID)
	case "rank":
		if in.Rank < 0 {
			return nil, NewProblem(http.StatusBadRequest, "query_invalid")
		}
		query.Rank = in.Rank
	case "letter":
		if in.Letter == "" {
			return nil, NewProblem(http.StatusBadRequest, "query_invalid")
		}
		query.Letter = in.Letter
	}
	svc, ok := h.svc.(LibraryNavigationService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	window, err := svc.Window(ctx, query)
	if err != nil {
		return nil, libraryProblem(err)
	}
	body, err := h.libraryWindowBody(ctx, window)
	if err != nil {
		return nil, err
	}
	return &LibraryWindowOutput{Body: body}, nil
}

// libraryWindowBody converts one landed domain page exactly as the titles
// page does: source eligibility withholding, the caller's request overlay,
// and the hard per-row bound all apply before any row is returned.
func (h *handlers) libraryWindowBody(ctx context.Context, window library.WindowPage) (LibraryWindowPage, error) {
	page := window.Page
	out := LibraryWindowPage{
		Page: LibraryPage{
			Items: make([]LibraryTitle, 0, len(page.Items)), Total: page.Total,
			CollectionRevision: page.CollectionRevision, Changed: page.Changed,
			ProjectionVersion: int64(page.ProjectionVersion),
			QueryFingerprint:  page.QueryFingerprint, ResolvedLanguage: page.ResolvedLanguage,
		},
		StartRank: window.StartRank, TargetStatus: window.TargetStatus,
	}
	if window.TargetID != 0 {
		id := int64(window.TargetID)
		out.TargetID = &id
	}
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
		out.Page.Items = append(out.Page.Items, row)
	}
	if err := h.withholdExpiredLibrary(ctx, out.Page.Items); err != nil {
		return LibraryWindowPage{}, err
	}
	if err := h.applyRequestOverlay(ctx, out.Page.Items); err != nil {
		return LibraryWindowPage{}, err
	}
	for i := range out.Page.Items {
		row, err := json.Marshal(out.Page.Items[i])
		if err != nil {
			return LibraryWindowPage{}, NewProblem(http.StatusInternalServerError, "internal_error")
		}
		if len(row) > libraryHardRowBytes {
			return LibraryWindowPage{}, NewProblem(http.StatusUnprocessableEntity, "page_too_large")
		}
	}
	if page.Next != nil {
		cursor := encodeBrowseCursor(page.Next)
		out.Page.NextCursor = &cursor
	}
	return out, nil
}

var libraryNavigationErrors = map[int][]string{
	http.StatusBadRequest:          {"cursor_invalid", "query_invalid", "secret_in_url"},
	http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
	http.StatusForbidden:           {"forbidden"},
	http.StatusConflict:            {"cursor_stale"},
	http.StatusUnprocessableEntity: {"validation_failed", "page_too_large"},
	http.StatusServiceUnavailable:  {"draining", "recovering"},
}

// libraryNavigationOperations registers the Library anchor and window reads.
func libraryNavigationOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "getLibraryAnchors", Method: http.MethodGet, Path: Prefix + "/library/anchors", Summary: "List bounded anchors of one filtered library order", Tags: []string{"library"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listLibraryAnchors) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: libraryNavigationErrors,
		},
		{
			op:       huma.Operation{OperationID: "getLibraryWindow", Method: http.MethodGet, Path: Prefix + "/library/window", Summary: "Land one filtered library window at an id, rank or letter", Tags: []string{"library"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getLibraryWindow) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: libraryNavigationErrors,
		},
	}
}
