package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// SeriesImportService is the scoped series search + public fulfillment
// capability. A composition without it answers recovering, never a
// fabricated checkpoint.
type SeriesImportService interface {
	SearchSeriesReleases(context.Context, auth.Actor, int64, SeriesSearchRequest) (SeriesSearchCheckpoint, error)
	GetSeriesSearch(context.Context, auth.Actor, int64, int64, SearchPageQuery) (SeriesSearchPage, error)
	GrabSeriesRelease(context.Context, auth.Actor, int64, int64, SeriesGrabRequest) (GrabResult, error)
	SeriesFulfillment(context.Context, auth.Actor, int64, int64, library.FulfillmentQuery) (library.Fulfillment, error)
}

// SeriesSearchScope is the exact scope a series search freezes.
type SeriesSearchScope struct {
	Kind       string  `json:"kind" enum:"episode,season,series"`
	Season     int     `json:"season,omitempty" minimum:"0" maximum:"9999"`
	EpisodeIDs []int64 `json:"episodeIds,omitempty" maxItems:"500"`
}

// SeriesSearchRequest is one scoped search acceptance. RequestID is the
// caller's replay key: the same key with the same payload returns the
// original checkpoint with no new physical send.
type SeriesSearchRequest struct {
	SlotID           int64
	Mode             string
	Scope            indexer.SeriesScope
	ExpectedRevision int64
	RequestID        string
}

// SeriesTargetView is one frozen desired episode on the wire.
type SeriesTargetView struct {
	EpisodeID int64 `json:"episodeId" minimum:"1"`
	Season    int   `json:"season" minimum:"0"`
	Number    int   `json:"number" minimum:"0"`
}

// SeriesSearchCheckpoint is one accepted scoped search's durable truth:
// the campaign checkpoint plus the frozen scope it ran over.
type SeriesSearchCheckpoint struct {
	ID               int64              `json:"id" minimum:"1"`
	Revision         int64              `json:"revision" minimum:"1"`
	State            string             `json:"state" enum:"accepted,running,partial,complete,unavailable,exhausted,cancelled,reconciling,decision_failed"`
	Outcome          string             `json:"outcome,omitempty" enum:"results,no_result,partial,unavailable,exhausted,cancelled,decision_failed"`
	Mode             string             `json:"mode" enum:"automatic,interactive"`
	ScopeKind        string             `json:"scopeKind" enum:"episode,season,series"`
	SlotID           int64              `json:"slotId" minimum:"1"`
	CompletedQueries uint32             `json:"completedQueries" minimum:"0"`
	TotalQueries     uint32             `json:"totalQueries" minimum:"0"`
	PhysicalReserved uint32             `json:"physicalReserved" minimum:"0"`
	PhysicalFinished uint32             `json:"physicalFinished" minimum:"0"`
	Searches         []int64            `json:"searches,omitempty"`
	Queries          []QueryCheckpoint  `json:"queries" nullable:"false"`
	Targets          []SeriesTargetView `json:"targets" nullable:"false"`
}

// SeriesReleaseSummary is one retained release judged against the frozen
// scope of its search.
type SeriesReleaseSummary struct {
	ID           int64   `json:"id" minimum:"0"`
	SourceID     int64   `json:"sourceId" minimum:"1"`
	SearchID     int64   `json:"searchId" minimum:"1"`
	QueryID      int64   `json:"queryId" minimum:"1"`
	Key          string  `json:"key" maxLength:"256"`
	Revision     int64   `json:"revision" minimum:"0"`
	Name         string  `json:"name"`
	Protocol     string  `json:"protocol" enum:"torrent,usenet"`
	SizeBytes    int64   `json:"sizeBytes" minimum:"0"`
	IndexerName  string  `json:"indexerName,omitempty"`
	ArtifactID   int64   `json:"artifactId,omitempty" minimum:"0"`
	ArtifactKind string  `json:"artifactKind,omitempty" enum:"torrent,nzb,magnet"`
	Outcome      string  `json:"outcome" enum:"accepted,rejected,review"`
	Reason       string  `json:"reason" maxLength:"64"`
	EpisodeIDs   []int64 `json:"episodeIds" nullable:"false"`
}

// SeriesSearchPage is one retained page of a scoped search.
type SeriesSearchPage struct {
	SearchID   int64                  `json:"searchId" minimum:"1"`
	Revision   int64                  `json:"revision" minimum:"1"`
	Items      []SeriesReleaseSummary `json:"items" nullable:"false"`
	Total      int                    `json:"total" minimum:"0"`
	NextCursor string                 `json:"nextCursor,omitempty"`
	Checkpoint SeriesSearchCheckpoint `json:"checkpoint"`
}

// SeriesGrabRequest is one grab of an accepted in-scope release.
type SeriesGrabRequest struct {
	ClientID        string
	ExecutionID     int64
	ReleaseID       int64
	ReleaseRevision int64
	QueryID         int64
	ArtifactID      int64
	ArtifactKind    string
}

type searchSeriesInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body SeriesSearchBody
}

type SeriesSearchBody struct {
	SlotID           int64             `json:"slotId,omitempty" minimum:"0"`
	Mode             string            `json:"mode" enum:"automatic,interactive"`
	Scope            SeriesSearchScope `json:"scope"`
	ExpectedRevision int64             `json:"expectedRevision,omitempty" minimum:"0"`
	RequestID        string            `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

type searchSeriesOutput struct {
	Body SeriesSearchCheckpoint
}

type getSeriesSearchInput struct {
	ID       int64  `path:"id" minimum:"1"`
	SearchID int64  `path:"searchId" minimum:"1"`
	Limit    int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor   string `query:"cursor" maxLength:"8192"`
}

type getSeriesSearchOutput struct {
	Body SeriesSearchPage
}

type SeriesGrabBody struct {
	ClientID        string `json:"clientId" minLength:"1" maxLength:"128"`
	ExecutionID     int64  `json:"executionId" minimum:"1"`
	ReleaseID       int64  `json:"releaseId" minimum:"1"`
	ReleaseRevision int64  `json:"releaseRevision" minimum:"1"`
	QueryID         int64  `json:"queryId" minimum:"1"`
	ArtifactID      int64  `json:"artifactId" minimum:"1"`
	ArtifactKind    string `json:"artifactKind" enum:"torrent,nzb,magnet"`
}

type grabSeriesInput struct {
	ID       int64 `path:"id" minimum:"1"`
	SearchID int64 `path:"searchId" minimum:"1"`
	Body     SeriesGrabBody
}

type seriesFulfillmentInput struct {
	ID            string `path:"id" pattern:"^[1-9][0-9]*$" maxLength:"19"`
	EpisodeID     string `path:"episodeId" pattern:"^[1-9][0-9]*$" maxLength:"19"`
	SlotID        string `query:"slotId" pattern:"^[1-9][0-9]*$" maxLength:"19"`
	Limit         int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	FileCursor    string `query:"fileCursor" maxLength:"8192"`
	HistoryCursor string `query:"historyCursor" maxLength:"8192"`
}

type seriesFulfillmentOutput struct {
	Body library.Fulfillment
}

func seriesImportServiceFor(h *handlers) (SeriesImportService, error) {
	svc, ok := h.svc.(SeriesImportService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func seriesImportActor(ctx context.Context) (auth.Actor, error) {
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	return actor, nil
}

// seriesImportProblem maps the import owner's refusals to their fixed wire
// codes; a raw error (and any secret it might carry) never reaches the wire.
func seriesImportProblem(err error) error {
	switch {
	case errors.Is(err, library.ErrFulfillmentNotFound):
		return NewProblem(http.StatusNotFound, "series_not_found")
	case errors.Is(err, library.ErrFulfillmentCursorInvalid):
		return NewProblem(http.StatusBadRequest, "cursor_invalid")
	case errors.Is(err, library.ErrFulfillmentCursorStale):
		return NewProblem(http.StatusConflict, "cursor_stale")
	case errors.Is(err, library.ErrFulfillmentTooLarge):
		return NewProblem(http.StatusUnprocessableEntity, "page_too_large")
	case errors.Is(err, indexer.ErrSeriesScopeNotFound):
		return NewProblem(http.StatusUnprocessableEntity, "scope_not_found")
	case errors.Is(err, indexer.ErrCapabilityUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")
	case errors.Is(err, indexer.ErrSourceUnhealthy):
		return NewProblem(http.StatusUnprocessableEntity, "source_unhealthy")
	case errors.Is(err, indexer.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	return err
}

func (h *handlers) searchSeriesReleases(ctx context.Context, in *searchSeriesInput) (*searchSeriesOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesImportServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	checkpoint, err := svc.SearchSeriesReleases(ctx, actor, in.ID, SeriesSearchRequest{
		SlotID: in.Body.SlotID, Mode: in.Body.Mode,
		Scope:            indexer.SeriesScope{Kind: indexer.SeriesScopeKind(in.Body.Scope.Kind), Season: in.Body.Scope.Season, EpisodeIDs: in.Body.Scope.EpisodeIDs},
		ExpectedRevision: in.Body.ExpectedRevision, RequestID: in.Body.RequestID,
	})
	if err != nil {
		return nil, seriesImportProblem(err)
	}
	return &searchSeriesOutput{Body: checkpoint}, nil
}

func (h *handlers) getSeriesSearch(ctx context.Context, in *getSeriesSearchInput) (*getSeriesSearchOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesImportServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	offset, revision, err := decodeSearchCursor(in.Cursor, in.SearchID, in.ID)
	if err != nil {
		if err.Error() == "cursor_stale" {
			return nil, NewProblem(http.StatusConflict, "cursor_stale")
		}
		return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
	}
	page, err := svc.GetSeriesSearch(ctx, actor, in.ID, in.SearchID, SearchPageQuery{Limit: in.Limit, Offset: offset, Revision: revision})
	if err != nil {
		return nil, seriesImportProblem(err)
	}
	return &getSeriesSearchOutput{Body: page}, nil
}

func (h *handlers) grabSeriesRelease(ctx context.Context, in *grabSeriesInput) (*GrabOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesImportServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	result, err := svc.GrabSeriesRelease(ctx, actor, in.ID, in.SearchID, SeriesGrabRequest{
		ClientID: in.Body.ClientID, ExecutionID: in.Body.ExecutionID,
		ReleaseID: in.Body.ReleaseID, ReleaseRevision: in.Body.ReleaseRevision,
		QueryID: in.Body.QueryID, ArtifactID: in.Body.ArtifactID, ArtifactKind: in.Body.ArtifactKind,
	})
	if err != nil {
		if problem := grabProblem(err); problem != nil {
			// grabProblem falls back to a bare error for unknown shapes; only
			// typed problems pass through, everything else keeps its code.
			if p, ok := problem.(*Problem); ok {
				return nil, p
			}
		}
		return nil, seriesImportProblem(err)
	}
	return &GrabOutput{Body: result}, nil
}

func (h *handlers) getSeriesFulfillment(ctx context.Context, in *seriesFulfillmentInput) (*seriesFulfillmentOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesImportServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	titleID, err1 := strconv.ParseInt(in.ID, 10, 64)
	episodeID, err2 := strconv.ParseInt(in.EpisodeID, 10, 64)
	slotID, err3 := strconv.ParseInt(in.SlotID, 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || titleID <= 0 || episodeID <= 0 || slotID <= 0 {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	page, err := svc.SeriesFulfillment(ctx, actor, titleID, episodeID, library.FulfillmentQuery{
		SlotID: slotID, Limit: in.Limit, FileCursor: in.FileCursor, HistoryCursor: in.HistoryCursor,
	})
	if err != nil {
		return nil, seriesImportProblem(err)
	}
	return &seriesFulfillmentOutput{Body: page}, nil
}

// seriesImportOperations registers the scoped series search, grab and public
// fulfillment surface. Both reads are ClassPrincipal: no row is serialized
// before the current authority check runs.
func seriesImportOperations(h *handlers) []operation {
	readErr := map[int][]string{
		400: {"secret_in_url", "cursor_invalid"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"}, 404: {"series_not_found", "search_not_found"},
		409: {"cursor_stale", "request_conflict", "revision_conflict"},
		410: {"rights_unavailable"}, 422: {"validation_failed", "page_too_large", "scope_not_found"},
		502: {"upstream_unavailable"}, 503: {"draining", "recovering", "dependency_unavailable"},
	}
	writeErr := map[int][]string{
		400: {"body_invalid", "secret_in_url", "cursor_invalid"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden", "cross_origin_denied"}, 404: {"series_not_found", "search_not_found", "release_not_found"},
		409: {"revision_conflict", "request_conflict", "cursor_stale", "grab_conflict", "release_blocked"},
		410: {"rights_unavailable", "release_expired"}, 413: {"body_too_large"},
		422: {"validation_failed", "scope_not_found", "capability_unsupported", "source_unhealthy", "release_out_of_scope"},
		429: {"budget_exhausted"}, 502: {"upstream_unavailable", "client_rejected"}, 503: {"draining", "recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "searchSeriesReleases", Method: http.MethodPost, Path: Prefix + "/series/{id}/searches", Summary: "Search one scoped series scope for releases", Tags: []string{"series"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.searchSeriesReleases) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesSearch", Method: http.MethodGet, Path: Prefix + "/series/{id}/searches/{searchId}", Summary: "Read one scoped series search page", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesSearch) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "grabSeriesRelease", Method: http.MethodPost, Path: Prefix + "/series/{id}/searches/{searchId}/grabs", Summary: "Grab one accepted scoped series release", Tags: []string{"series"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.grabSeriesRelease) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesFulfillment", Method: http.MethodGet, Path: Prefix + "/series/{id}/episodes/{episodeId}/fulfillment", Summary: "Read one episode committed fulfillment", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesFulfillment) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
	}
}
