package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// MovieService is the library capability behind the movie operations. A
// composition that does not attach it answers recovering, never a fabricated
// movie.
type MovieService interface {
	ListLibraries(context.Context) ([]library.LibraryInfo, error)
	ListMovies(context.Context, library.MovieQuery) ([]library.MovieSummary, int64, bool, error)
	AddMovie(context.Context, library.AddMovieRequest) (library.MovieDetail, error)
	MovieDetail(context.Context, int64) (library.MovieDetail, error)
	TagMovie(context.Context, int64, string) (library.MovieTag, error)
	UntagMovie(context.Context, int64, string) error
	DeleteUnusedTag(context.Context, string) error
}

// MoviePolicyService is the title-level patch of a movie's primary version:
// the same explicit-policy writer as the version patch, sharing one slot
// policy revision in both directions.
type MoviePolicyService interface {
	PatchMovie(context.Context, int64, library.MoviePatch) (library.VersionSummary, string, error)
}

// MoviePatchInput patches one movie's primary version policy.
type MoviePatchInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body library.MoviePatch
}

// MoviePatchOutput is the patched version summary.
type MoviePatchOutput struct {
	Body library.VersionSummary
}

// MetadataService is the provider capability behind the metadata settings and
// movie search operations.
type MetadataService interface {
	MetadataStatus(context.Context) (metadata.KeyStatus, error)
	SaveMetadataKey(context.Context, string) (metadata.KeyStatus, error)
	SearchMovies(context.Context, string) ([]metadata.SearchResult, error)
	MovieFacts(context.Context, int64) (metadata.MovieFacts, error)
	RefreshMovie(context.Context, metadata.MovieRefreshRequest) (metadata.MovieRefreshResult, error)
	MovieEligibility(context.Context, []int64) (map[int64]string, error)
}

// DecisionService is the current-authorized decision projection beside a movie.
// A composition that does not attach it simply serves no decision block.
type DecisionService interface {
	MovieDecision(context.Context, int64) (decision.MovieDecision, error)
}

// MovieWantedService pages monitored movies whose selected slot is missing or
// below its quality cutoff. The concrete Server answers it from the canonical
// lower reader; a composition without it refuses, never returns an empty page.
type MovieWantedService interface {
	ListWantedMovies(context.Context, auth.Actor, MovieWantedQuery) (MoviePage, error)
}

// MovieWantedKind selects one canonical wanted fact.
type MovieWantedKind string

const (
	MovieWantedMissing     MovieWantedKind = "missing"
	MovieWantedCutoffUnmet MovieWantedKind = "cutoff_unmet"
)

// MovieWantedQuery is one requested Wanted page. After binds the last emitted
// tuple of the previous page; nil starts at the first page. AfterRevision is
// the collection revision that page carried (0 when the cursor predates it).
type MovieWantedQuery struct {
	LibraryID     int64
	Kind          MovieWantedKind
	Limit         int
	After         *decision.MovieWantedTarget
	AfterRevision int64
}

// Movie is one Library row.
type Movie struct {
	ID                    int64  `json:"id"`
	Name                  string `json:"name" maxLength:"256"`
	NameUnavailableReason string `json:"nameUnavailableReason,omitempty" enum:"source_unavailable,rights_unavailable,identity_conflict"`
	Year                  *int   `json:"year,omitempty" minimum:"1800" maximum:"9999"`
	Overview              string `json:"overview"`
	PosterPath            string `json:"posterPath"`
	MetadataState         string `json:"metadataState" enum:"known,stale,unavailable"`
	Revision              int64  `json:"revision" minimum:"1"`
	SlotID                int64  `json:"slotId" minimum:"1"`
	Profile               string `json:"profile"`
	Monitored             bool   `json:"monitored"`
	MediaState            string `json:"mediaState" enum:"missing,on_disk,upgrade"`
	SizeBytes             int64  `json:"sizeBytes" minimum:"0"`
	OnDisk                int64  `json:"onDisk" minimum:"0"`
	Missing               int64  `json:"missing" minimum:"0"`
}

// MovieFile is one stored file of the primary slot.
type MovieFile struct {
	ID           int64  `json:"id"`
	RootKey      string `json:"rootKey"`
	RelativePath string `json:"relativePath"`
	SizeBytes    int64  `json:"sizeBytes" minimum:"0"`
	Quality      string `json:"quality"`
	Edition      string `json:"edition"`
	ReleaseGroup string `json:"releaseGroup"`
}

// MovieHistoryEntry is one append-only movie event.
type MovieHistoryEntry struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Detail    string `json:"detail"`
	CreatedAt int64  `json:"createdAt"`
}

// Tag is one local tag.
type Tag struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	CreatedAt int64  `json:"createdAt"`
}

// MovieReason is one stable, non-secret cause shown beside a movie.
type MovieReason string

const (
	MovieReasonSourceUnavailable   MovieReason = "source_unavailable"
	MovieReasonRightsUnavailable   MovieReason = "rights_unavailable"
	MovieReasonIdentityConflict    MovieReason = "identity_conflict"
	MovieReasonMetadataStale       MovieReason = "metadata_stale"
	MovieReasonMetadataUnavailable MovieReason = "metadata_unavailable"
	MovieReasonMediaMissing        MovieReason = "media_missing"
)

// Library is one configured library the add flow can target.
type Library struct {
	ID   int64  `json:"id" minimum:"1"`
	Name string `json:"name" minLength:"1" maxLength:"128"`
}

// MovieDetail is the detail page's complete response.
type MovieDetail struct {
	Movie
	Files              []MovieFile         `json:"files" nullable:"false"`
	History            []MovieHistoryEntry `json:"history" nullable:"false"`
	Tags               []Tag               `json:"tags" nullable:"false"`
	Reasons            []MovieReason       `json:"reasons" nullable:"false" enum:"source_unavailable,rights_unavailable,identity_conflict,metadata_stale,metadata_unavailable,media_missing"`
	Decision           *MovieDecision      `json:"decision,omitempty"`
	SearchOnAddRefused string              `json:"searchOnAddRefused,omitempty" maxLength:"64" pattern:"^[a-z_]{1,64}$"`
}

// MovieDecision is the latest persisted decision pass for one movie.
type MovieDecision struct {
	PassID      int64               `json:"passId" minimum:"1"`
	Kind        string              `json:"kind" enum:"release,file"`
	TitleID     int64               `json:"titleId" minimum:"1"`
	SlotID      int64               `json:"slotId" minimum:"1"`
	CommittedAt int64               `json:"committedAt"`
	Candidates  []DecisionCandidate `json:"candidates" nullable:"false"`
	Traces      []DecisionTrace     `json:"traces" nullable:"false"`
}

// DecisionCandidate is one release candidate of a decision pass.
type DecisionCandidate struct {
	ReleaseRef   string `json:"releaseRef"`
	Rank         *int64 `json:"rank,omitempty" minimum:"1"`
	Outcome      string `json:"outcome" enum:"accepted,rejected,review"`
	DecisionType string `json:"decisionType"`
	DecisionCode string `json:"decisionCode"`
}

// DecisionTrace is one ordered spec observation of a decision pass.
type DecisionTrace struct {
	Ordinal  int64  `json:"ordinal" minimum:"1"`
	Subject  string `json:"subject,omitempty"`
	SpecType string `json:"specType" enum:"allowed,cutoff,size,already_have,blocklist,minimum_availability,file"`
	Outcome  string `json:"outcome" enum:"accept,reject,review"`
	Code     string `json:"code"`
	Detail   string `json:"detail"`
}

// LibraryListOutput is every configured library.
type LibraryListOutput struct {
	Body []Library `nullable:"false"`
}

// MoviePage is one page of the Library or of one Wanted kind. The Wanted
// operations fill CollectionRevision and NextCursor; the plain Library list
// keeps Next and reports a zero revision.
type MoviePage struct {
	Items              []Movie `json:"items" nullable:"false"`
	Total              int64   `json:"total" minimum:"0"`
	CollectionRevision int64   `json:"collectionRevision" minimum:"0"`
	Changed            bool    `json:"changed"`
	Next               *int64  `json:"next,omitempty"`
	NextCursor         *string `json:"nextCursor,omitempty"`
}

// MetadataStatus is the masked provider credential state. Unreadable marks a
// stored key that cannot be opened; the owner must re-enter it.
type MetadataStatus struct {
	Configured bool   `json:"configured"`
	Masked     string `json:"masked,omitempty"`
	Source     string `json:"source,omitempty"`
	Unreadable bool   `json:"unreadable,omitempty"`
}

// SearchResult is one provider search hit.
type SearchResult struct {
	TMDBID     int64  `json:"tmdbId" minimum:"1"`
	Title      string `json:"title" minLength:"1"`
	Year       *int   `json:"year,omitempty"`
	Overview   string `json:"overview"`
	PosterPath string `json:"posterPath"`
}

type MovieInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type MovieRefreshBody struct {
	ExpectedRevision int64 `json:"expectedRevision,omitempty" minimum:"0"`
}

type MovieRefreshInput struct {
	ID   int64             `path:"id" minimum:"1"`
	Body *MovieRefreshBody `json:"body,omitempty"`
}

type MovieListInput struct {
	Limit       int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	LibraryID   int64  `query:"libraryId" minimum:"0"`
	After       int64  `query:"after" minimum:"0"`
	Sort        string `query:"sort" enum:"id" default:"id"`
	Monitored   bool   `query:"monitored" default:"false"`
	Missing     bool   `query:"missing" default:"false"`
	OnDisk      bool   `query:"onDisk" default:"false"`
	Downloading bool   `query:"downloading" default:"false"`
}

type MovieListOutput struct {
	Body MoviePage
}

type WantedMoviesInput struct {
	LibraryID int64  `query:"libraryId" minimum:"1" required:"true"`
	Kind      string `query:"kind" enum:"missing,cutoff_unmet" required:"true"`
	Limit     int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor    string `query:"cursor" maxLength:"8192"`
}

type WantedMoviesOutput struct {
	Body MoviePage
}

// MovieSearchService is the automatic wanted-search capability: accept and
// run one frozen campaign, then read its retained result page. A composition
// without it refuses, never fabricates a checkpoint.
type MovieSearchService interface {
	SearchMovieReleases(context.Context, auth.Actor, int64, SearchMovieRequest) (SearchCheckpoint, error)
	GetMovieSearch(context.Context, auth.Actor, int64, int64, SearchPageQuery) (SearchResultPage, error)
}

// SearchMovieRequest is one automatic search acceptance. RequestID is the
// caller's replay key: the same key with the same payload returns the
// original checkpoint with no new physical send.
type SearchMovieRequest struct {
	SlotID           int64
	Mode             string
	ExpectedRevision int64
	RequestID        string
}

// SearchPageQuery pages one retained search result set.
type SearchPageQuery struct {
	Limit    int
	Offset   int64
	Revision int64
}

// QueryCheckpoint is one source query's retained state.
type QueryCheckpoint struct {
	QueryID      int64  `json:"queryId" minimum:"1"`
	SearchID     int64  `json:"searchId" minimum:"1"`
	SourceID     int64  `json:"sourceId" minimum:"1"`
	State        string `json:"state" enum:"pending,in_flight,complete,unavailable,exhausted,cancelled,decision_failed"`
	ResultCount  int    `json:"resultCount" minimum:"0"`
	PhysicalUsed uint32 `json:"physicalUsed" minimum:"0" maximum:"3"`
	Reason       string `json:"reason,omitempty" maxLength:"64"`
}

// SearchCheckpoint is one accepted automatic search's durable truth. State
// and Outcome stay distinct from no_result on every partial or outage leg.
type SearchCheckpoint struct {
	ID               int64             `json:"id" minimum:"1"`
	Revision         int64             `json:"revision" minimum:"1"`
	State            string            `json:"state" enum:"accepted,running,partial,complete,unavailable,exhausted,cancelled,reconciling,decision_failed"`
	Outcome          string            `json:"outcome,omitempty" enum:"results,no_result,partial,unavailable,exhausted,cancelled,decision_failed"`
	CompletedQueries uint32            `json:"completedQueries" minimum:"0"`
	TotalQueries     uint32            `json:"totalQueries" minimum:"0"`
	PhysicalReserved uint32            `json:"physicalReserved" minimum:"0"`
	PhysicalFinished uint32            `json:"physicalFinished" minimum:"0"`
	Searches         []int64           `json:"searches,omitempty"`
	Queries          []QueryCheckpoint `json:"queries" nullable:"false"`
}

// SearchResultPage is one retained page of an accepted search.
type SearchResultPage struct {
	SearchID   int64            `json:"searchId" minimum:"1"`
	Revision   int64            `json:"revision" minimum:"1"`
	Items      []ReleaseSummary `json:"items" nullable:"false"`
	Total      int              `json:"total" minimum:"0"`
	NextCursor string           `json:"nextCursor,omitempty"`
	Checkpoint SearchCheckpoint `json:"checkpoint"`
}

// ReleaseSummary is one retained release as the search page serves it.
type ReleaseSummary struct {
	ID          int64  `json:"id" minimum:"0"`
	SourceID    int64  `json:"sourceId" minimum:"1"`
	SearchID    int64  `json:"searchId" minimum:"1"`
	QueryID     int64  `json:"queryId" minimum:"1"`
	Key         string `json:"key" maxLength:"256"`
	Revision    int64  `json:"revision" minimum:"0"`
	Name        string `json:"name"`
	Protocol    string `json:"protocol" enum:"torrent,usenet"`
	SizeBytes   int64  `json:"sizeBytes" minimum:"0"`
	IndexerName string `json:"indexerName,omitempty"`
}

// wantedCursor binds the exact query a continuation belongs to. It carries no
// secret and no management predicate: only the addressed query and the last
// emitted numeric tuple.
type wantedCursor struct {
	V         int    `json:"v"`
	LibraryID int64  `json:"l"`
	Kind      string `json:"k"`
	Limit     int    `json:"n"`
	TitleID   int64  `json:"t"`
	SlotID    int64  `json:"s"`
	Revision  int64  `json:"r,omitempty"`
}

// EncodeWantedCursor is the opaque continuation of one Wanted page.
func EncodeWantedCursor(libraryID int64, kind MovieWantedKind, limit int, target decision.MovieWantedTarget) string {
	return EncodeWantedCursorRevision(libraryID, kind, limit, target, 0)
}

// EncodeWantedCursorRevision binds the page's collection revision so the
// next page can report whether the collection changed across the crossing.
func EncodeWantedCursorRevision(libraryID int64, kind MovieWantedKind, limit int, target decision.MovieWantedTarget, revision int64) string {
	raw, _ := json.Marshal(wantedCursor{
		V: 1, LibraryID: libraryID, Kind: string(kind), Limit: limit,
		TitleID: target.TitleID, SlotID: target.SlotID, Revision: revision,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodeWantedCursor parses a continuation and refuses a cursor that belongs to
// another query. Malformed and mismatched cursors stay distinguishable.
func decodeWantedCursor(raw string, q MovieWantedQuery) (*decision.MovieWantedTarget, int64, error) {
	if raw == "" {
		return nil, 0, nil
	}
	if len(raw) > 8192 {
		return nil, 0, errors.New("cursor_invalid")
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return nil, 0, errors.New("cursor_invalid")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var cursor wantedCursor
	if err := decoder.Decode(&cursor); err != nil {
		return nil, 0, errors.New("cursor_invalid")
	}
	// Strict framing: trailing bytes after the one object are invalid.
	var extra struct{}
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, 0, errors.New("cursor_invalid")
	}
	if cursor.V != 1 || cursor.TitleID <= 0 || cursor.SlotID <= 0 || cursor.Revision < 0 {
		return nil, 0, errors.New("cursor_invalid")
	}
	if cursor.LibraryID != q.LibraryID || cursor.Kind != string(q.Kind) || cursor.Limit != q.Limit {
		return nil, 0, errors.New("cursor_stale")
	}
	return &decision.MovieWantedTarget{TitleID: cursor.TitleID, SlotID: cursor.SlotID}, cursor.Revision, nil
}

type MovieOutput struct {
	Body MovieDetail
}

// MovieRefreshResult is one accepted source refresh: the projection state, the
// admitted window and the current poster pointer. It carries no provider body
// or credential.
type MovieRefreshResult struct {
	TitleID     int64  `json:"titleId" minimum:"1"`
	State       string `json:"state" enum:"known,stale,unavailable"`
	Revision    int64  `json:"revision" minimum:"1"`
	Eligibility string `json:"eligibility" enum:"current,expired,terminated,unavailable"`
	RefreshedAt int64  `json:"refreshedAt,omitempty"`
	ExpiresAt   int64  `json:"expiresAt,omitempty"`
	PosterPath  string `json:"posterPath"`
}

type MovieRefreshOutput struct {
	Body MovieRefreshResult
}

type AddMovieInput struct {
	Body AddMovieBody
}

type AddMovieBody struct {
	TMDBID      int64  `json:"tmdbId" minimum:"1"`
	LibraryID   int64  `json:"libraryId" minimum:"1"`
	Profile     string `json:"profile" minLength:"1" maxLength:"64"`
	Monitored   bool   `json:"monitored"`
	SearchOnAdd bool   `json:"searchOnAdd,omitempty"`
}

type SearchInput struct {
	Query string `query:"q" minLength:"1" maxLength:"200"`
}

type SearchOutput struct {
	Body []SearchResult `nullable:"false"`
}

type MetadataInput struct{}

type MetadataOutput struct {
	Body MetadataStatus
}

type SaveMetadataInput struct {
	Body SaveMetadataBody
}

type SaveMetadataBody struct {
	Key string `json:"key" minLength:"8" maxLength:"64"`
}

type TagInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body TagBody
}

type TagBody struct {
	Name string `json:"name" minLength:"1" maxLength:"64"`
}

type TagOutput struct {
	Body Tag
}

type UntagInput struct {
	ID   int64  `path:"id" minimum:"1"`
	Name string `path:"name" minLength:"1" maxLength:"64"`
}

type DeleteTagInput struct {
	Name string `path:"name" minLength:"1" maxLength:"64"`
}

func (h *handlers) listLibraries(ctx context.Context, _ *struct{}) (*LibraryListOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	infos, err := svc.ListLibraries(ctx)
	if err != nil {
		return nil, movieProblem(err)
	}
	out := LibraryListOutput{Body: make([]Library, 0, len(infos))}
	for _, info := range infos {
		out.Body = append(out.Body, Library{ID: int64(info.ID), Name: info.Name})
	}
	return &out, nil
}

func (h *handlers) listMovies(ctx context.Context, in *MovieListInput) (*MovieListOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	items, total, more, err := svc.ListMovies(ctx, library.MovieQuery{
		Limit: in.Limit, LibraryID: library.LibraryID(in.LibraryID), After: in.After,
		Monitored: monitoredFilter(in.Monitored), Missing: in.Missing, OnDisk: in.OnDisk, Downloading: in.Downloading,
	})
	if err != nil {
		return nil, movieProblem(err)
	}
	out := MovieListOutput{Body: MoviePage{Items: make([]Movie, 0, len(items)), Total: total}}
	for _, m := range items {
		out.Body.Items = append(out.Body.Items, apiMovie(m))
	}
	if err := h.withholdExpired(ctx, out.Body.Items); err != nil {
		return nil, err
	}
	if more && len(items) > 0 {
		last := items[len(items)-1].ID
		out.Body.Next = &last
	}
	return &out, nil
}

func (h *handlers) getWantedMovies(ctx context.Context, in *WantedMoviesInput) (*WantedMoviesOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieWantedService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	kind := MovieWantedKind(in.Kind)
	if kind != MovieWantedMissing && kind != MovieWantedCutoffUnmet {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	query := MovieWantedQuery{LibraryID: in.LibraryID, Kind: kind, Limit: in.Limit}
	after, afterRevision, err := decodeWantedCursor(in.Cursor, query)
	if err != nil {
		if err.Error() == "cursor_stale" {
			return nil, NewProblem(http.StatusConflict, "cursor_stale")
		}
		return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
	}
	query.After = after
	query.AfterRevision = afterRevision
	page, err := svc.ListWantedMovies(ctx, auth.Actor{}, query)
	if err != nil {
		return nil, movieProblem(err)
	}
	if err := h.withholdExpired(ctx, page.Items); err != nil {
		return nil, err
	}
	return &WantedMoviesOutput{Body: page}, nil
}

type SearchMovieInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body SearchMovieBody
}

type SearchMovieBody struct {
	SlotID           int64  `json:"slotId,omitempty" minimum:"0"`
	Mode             string `json:"mode" enum:"automatic"`
	ExpectedRevision int64  `json:"expectedRevision,omitempty" minimum:"0"`
	RequestID        string `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

type SearchMovieOutput struct {
	Body SearchCheckpoint
}

type GetMovieSearchInput struct {
	ID       int64  `path:"id" minimum:"1"`
	SearchID int64  `path:"searchId" minimum:"1"`
	Limit    int    `query:"limit" minimum:"1" maximum:"500" default:"50"`
	Cursor   string `query:"cursor" maxLength:"8192"`
}

type GetMovieSearchOutput struct {
	Body SearchResultPage
}

// searchCursor binds one result-page continuation to its search, title and
// revision plus offset.
type searchCursor struct {
	V        int   `json:"v"`
	SearchID int64 `json:"s"`
	TitleID  int64 `json:"t"`
	Revision int64 `json:"r"`
	Offset   int64 `json:"o"`
}

func encodeSearchCursor(searchID, titleID, revision, offset int64) string {
	raw, _ := json.Marshal(searchCursor{V: 1, SearchID: searchID, TitleID: titleID, Revision: revision, Offset: offset})
	return base64.RawURLEncoding.EncodeToString(raw)
}

// EncodeSearchCursor is the opaque continuation of one search result page.
func EncodeSearchCursor(searchID, titleID, revision, offset int64) string {
	return encodeSearchCursor(searchID, titleID, revision, offset)
}

func decodeSearchCursor(raw string, searchID, titleID int64) (int64, int64, error) {
	if raw == "" {
		return 0, 0, nil
	}
	if len(raw) > 8192 {
		return 0, 0, errors.New("cursor_invalid")
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, 0, errors.New("cursor_invalid")
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var cursor searchCursor
	if err := decoder.Decode(&cursor); err != nil || cursor.V != 1 || cursor.Offset < 0 || cursor.Revision < 0 {
		return 0, 0, errors.New("cursor_invalid")
	}
	if cursor.SearchID != searchID || cursor.TitleID != titleID {
		return 0, 0, errors.New("cursor_stale")
	}
	// Search revisions are always >= 1 (indexer_search CHECK), so a bound
	// cursor carrying revision 0 is hand-forged, never a live continuation.
	if cursor.Revision == 0 {
		return 0, 0, errors.New("cursor_stale")
	}
	return cursor.Offset, cursor.Revision, nil
}

func (h *handlers) searchMovieReleases(ctx context.Context, in *SearchMovieInput) (*SearchMovieOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieSearchService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	if in.Body.Mode != "automatic" {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	checkpoint, err := svc.SearchMovieReleases(ctx, actor, in.ID, SearchMovieRequest{
		SlotID: in.Body.SlotID, Mode: in.Body.Mode,
		ExpectedRevision: in.Body.ExpectedRevision, RequestID: in.Body.RequestID,
	})
	if err != nil {
		return nil, err
	}
	return &SearchMovieOutput{Body: checkpoint}, nil
}

func (h *handlers) getMovieSearch(ctx context.Context, in *GetMovieSearchInput) (*GetMovieSearchOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieSearchService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "credential_invalid")
	}
	offset, revision, err := decodeSearchCursor(in.Cursor, in.SearchID, in.ID)
	if err != nil {
		if err.Error() == "cursor_stale" {
			return nil, NewProblem(http.StatusConflict, "cursor_stale")
		}
		return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
	}
	page, err := svc.GetMovieSearch(ctx, actor, in.ID, in.SearchID, SearchPageQuery{Limit: in.Limit, Offset: offset, Revision: revision})
	if err != nil {
		return nil, err
	}
	return &GetMovieSearchOutput{Body: page}, nil
}

func (h *handlers) addMovie(ctx context.Context, in *AddMovieInput) (*MovieOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var facts metadata.MovieFacts
	md, ok := h.svc.(MetadataService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	facts, err := md.MovieFacts(ctx, in.Body.TMDBID)
	if err != nil {
		return nil, movieProblem(err)
	}
	detail, err := svc.AddMovie(ctx, library.AddMovieRequest{
		LibraryID: library.LibraryID(in.Body.LibraryID),
		Profile:   in.Body.Profile,
		Monitored: in.Body.Monitored,
		Facts:     facts,
	})
	if err != nil {
		return nil, movieProblem(err)
	}
	// Search-on-add runs the same automatic acceptance the Wanted leg uses,
	// with a server-generated request id. The add already committed, so a
	// refused search never rewrites that truth; the refusal code rides the
	// 201 body instead of silently starting no campaign.
	searchOnAddRefused := ""
	if in.Body.SearchOnAdd && in.Body.Monitored {
		searchSvc, svcOK := h.svc.(MovieSearchService)
		actor, actorOK := auth.ActorFrom(ctx)
		switch {
		case !svcOK:
			searchOnAddRefused = "recovering"
		case !actorOK:
			searchOnAddRefused = "credential_invalid"
		default:
			var raw [16]byte
			if _, err := rand.Read(raw[:]); err != nil {
				searchOnAddRefused = "search_refused"
			} else if _, err := searchSvc.SearchMovieReleases(ctx, actor, detail.ID, SearchMovieRequest{
				Mode: "automatic", RequestID: hex.EncodeToString(raw[:]),
			}); err != nil {
				searchOnAddRefused = "search_refused"
				var problem *Problem
				if errors.As(err, &problem) && problem.Code != "" {
					searchOnAddRefused = problem.Code
				}
			}
		}
	}
	body := apiMovieDetail(detail)
	body.SearchOnAddRefused = searchOnAddRefused
	items := []Movie{body.Movie}
	if err := h.withholdExpired(ctx, items); err != nil {
		return nil, err
	}
	body.Movie = items[0]
	body.Reasons = apiMovieReasons(body.Movie)
	return &MovieOutput{Body: body}, nil
}

func (h *handlers) refreshMovie(ctx context.Context, in *MovieRefreshInput) (*MovieRefreshOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MetadataService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	req := metadata.MovieRefreshRequest{TitleID: in.ID}
	if in.Body != nil {
		req.ExpectedRevision = in.Body.ExpectedRevision
	}
	result, err := svc.RefreshMovie(ctx, req)
	if err != nil {
		switch {
		case errors.Is(err, metadata.ErrStaleRefresh):
			return nil, NewProblem(http.StatusConflict, "refresh_stale")
		case errors.Is(err, metadata.ErrRightsUnavailable):
			return nil, NewProblem(http.StatusGone, "rights_unavailable")
		case errors.Is(err, metadata.ErrProvider):
			return nil, NewProblem(http.StatusBadGateway, "upstream_unavailable")
		}
		return nil, movieProblem(err)
	}
	return &MovieRefreshOutput{Body: MovieRefreshResult{
		TitleID: result.TitleID, State: result.State, Revision: result.Revision,
		Eligibility: result.Eligibility, RefreshedAt: result.RefreshedAt,
		ExpiresAt: result.ExpiresAt, PosterPath: result.PosterPath,
	}}, nil
}

func (h *handlers) movieDetail(ctx context.Context, in *MovieInput) (*MovieOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	d, err := svc.MovieDetail(ctx, in.ID)
	if err != nil {
		return nil, movieProblem(err)
	}
	body := apiMovieDetail(d)
	items := []Movie{body.Movie}
	if err := h.withholdExpired(ctx, items); err != nil {
		return nil, err
	}
	body.Movie = items[0]
	body.Reasons = apiMovieReasons(body.Movie)
	if ds, ok := h.svc.(DecisionService); ok {
		decisionView, err := ds.MovieDecision(ctx, in.ID)
		switch {
		case err == nil:
			body.Decision = apiDecision(decisionView)
		case errors.Is(err, decision.ErrNoDecision):
		default:
			return nil, movieProblem(err)
		}
	}
	return &MovieOutput{Body: body}, nil
}
func (h *handlers) patchMovie(ctx context.Context, in *MoviePatchInput) (*MoviePatchOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MoviePolicyService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	sum, _, err := svc.PatchMovie(ctx, in.ID, in.Body)
	if err != nil {
		return nil, versionsProblem(err)
	}
	return &MoviePatchOutput{Body: sum}, nil
}

func (h *handlers) tagMovie(ctx context.Context, in *TagInput) (*TagOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	tag, err := svc.TagMovie(ctx, in.ID, in.Body.Name)
	if err != nil {
		return nil, movieProblem(err)
	}
	return &TagOutput{Body: Tag{ID: tag.ID, Name: tag.Name, CreatedAt: tag.CreatedAt}}, nil
}

func (h *handlers) untagMovie(ctx context.Context, in *UntagInput) (*struct{}, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := svc.UntagMovie(ctx, in.ID, in.Name); err != nil {
		return nil, movieProblem(err)
	}
	return nil, nil
}

func (h *handlers) deleteTag(ctx context.Context, in *DeleteTagInput) (*struct{}, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MovieService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := svc.DeleteUnusedTag(ctx, in.Name); err != nil {
		return nil, movieProblem(err)
	}
	return nil, nil
}

func (h *handlers) metadataStatus(ctx context.Context, _ *MetadataInput) (*MetadataOutput, error) {
	if err := providersManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MetadataService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	st, err := svc.MetadataStatus(ctx)
	if err != nil {
		return nil, movieProblem(err)
	}
	return &MetadataOutput{Body: MetadataStatus{Configured: st.Configured, Masked: st.Masked, Source: st.Source, Unreadable: st.Unreadable}}, nil
}

func (h *handlers) saveMetadata(ctx context.Context, in *SaveMetadataInput) (*MetadataOutput, error) {
	if err := providersManager(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MetadataService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	st, err := svc.SaveMetadataKey(ctx, in.Body.Key)
	if err != nil {
		return nil, movieProblem(err)
	}
	return &MetadataOutput{Body: MetadataStatus{Configured: st.Configured, Masked: st.Masked, Source: st.Source, Unreadable: st.Unreadable}}, nil
}

func (h *handlers) searchMovies(ctx context.Context, in *SearchInput) (*SearchOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(MetadataService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	results, err := svc.SearchMovies(ctx, in.Query)
	if err != nil {
		return nil, movieProblem(err)
	}
	out := SearchOutput{Body: make([]SearchResult, 0, len(results))}
	for _, r := range results {
		out.Body = append(out.Body, SearchResult{TMDBID: r.TMDBID, Title: r.Title, Year: r.Year, Overview: r.Overview, PosterPath: r.PosterPath})
	}
	return &out, nil
}

// movieReader requires the route's read right, independent of the service
// availability answer.
func movieReader(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Principal{}, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return auth.Principal{}, NewProblem(http.StatusForbidden, "forbidden")
	}
	return p, nil
}

func movieManager(ctx context.Context) error {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryManage) {
		return NewProblem(http.StatusForbidden, "forbidden")
	}
	return nil
}

// providersManager requires the provider-management right. The metadata key is
// a provider credential, so library:manage alone never reads or replaces it.
func providersManager(ctx context.Context) error {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightProvidersManage) {
		return NewProblem(http.StatusForbidden, "forbidden")
	}
	return nil
}

// withholdExpired drops every provider-derived field whose selected
// observation is no longer servable. Local identity, memberships, files,
// history, monitoring and accepted work stay exactly as stored. A composition
// that cannot answer eligibility fails closed instead of serving unchecked
// provider content.
func (h *handlers) withholdExpired(ctx context.Context, movies []Movie) error {
	svc, ok := h.svc.(MetadataService)
	if !ok {
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	ids := make([]int64, 0, len(movies))
	for _, movie := range movies {
		ids = append(ids, movie.ID)
	}
	eligible, err := svc.MovieEligibility(ctx, ids)
	if err != nil {
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	for i := range movies {
		reason, present := eligible[movies[i].ID]
		if present && reason == "" {
			continue
		}
		if !present {
			reason = string(MovieReasonSourceUnavailable)
		}
		movies[i].Name = ""
		movies[i].NameUnavailableReason = reason
		movies[i].Year = nil
		movies[i].Overview = ""
		movies[i].PosterPath = ""
		movies[i].MetadataState = "unavailable"
	}
	return nil
}

func movieProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, library.ErrNotFound), errors.Is(err, metadata.ErrNotFound):
		return NewProblem(http.StatusNotFound, "movie_not_found")
	case errors.Is(err, library.ErrTagNotFound):
		return NewProblem(http.StatusNotFound, "tag_not_found")
	case errors.Is(err, metadata.ErrKeyMissing):
		return NewProblem(http.StatusConflict, "metadata_key_missing")
	case errors.Is(err, metadata.ErrKeyInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "metadata_key_invalid")
	case errors.Is(err, metadata.ErrKeyUnreadable):
		return NewProblem(http.StatusConflict, "metadata_key_unreadable")
	case errors.Is(err, metadata.ErrRightsUnavailable):
		return NewProblem(http.StatusGone, "rights_unavailable")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "movie_invalid")
	case errors.Is(err, library.ErrIdentityConflict):
		return NewProblem(http.StatusConflict, "tag_in_use")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// monitoredFilter turns the presence-only monitored query flag into a query
// constraint; an absent flag applies no monitored filter.
func monitoredFilter(set bool) *bool {
	if !set {
		return nil
	}
	v := true
	return &v
}

func apiMovie(m library.MovieSummary) Movie {
	return Movie{
		ID: m.ID, Name: m.Name, NameUnavailableReason: reason(m), Year: m.Year, Overview: m.Overview, PosterPath: m.PosterPath,
		MetadataState: m.MetadataState, Revision: m.Revision, SlotID: int64(m.SlotID), Profile: m.Profile,
		Monitored: m.Monitored, MediaState: m.MediaState, SizeBytes: m.SizeBytes, OnDisk: m.OnDisk, Missing: m.Missing,
	}
}

// reason carries the stored non-secret cause exactly when the canonical name is
// absent; a present name never carries one, and no reader invents a cause the
// row does not hold.
func reason(m library.MovieSummary) string {
	if m.Name != "" {
		return ""
	}
	return m.NameUnavailableReason
}

func apiMovieDetail(d library.MovieDetail) MovieDetail {
	out := MovieDetail{Movie: apiMovie(d.MovieSummary), Files: make([]MovieFile, 0, len(d.Files)),
		History: make([]MovieHistoryEntry, 0, len(d.History)), Tags: make([]Tag, 0, len(d.Tags)),
		Reasons: movieReasons(d.MovieSummary)}
	for _, f := range d.Files {
		out.Files = append(out.Files, MovieFile{ID: f.ID, RootKey: f.RootKey, RelativePath: f.RelativePath,
			SizeBytes: f.SizeBytes, Quality: f.Quality, Edition: f.Edition, ReleaseGroup: f.ReleaseGroup})
	}
	for _, h := range d.History {
		out.History = append(out.History, MovieHistoryEntry{ID: h.ID, Kind: h.Kind, Detail: h.Detail, CreatedAt: h.CreatedAt})
	}
	for _, t := range d.Tags {
		out.Tags = append(out.Tags, Tag{ID: t.ID, Name: t.Name, CreatedAt: t.CreatedAt})
	}
	return out
}

func apiDecision(d decision.MovieDecision) *MovieDecision {
	out := &MovieDecision{
		PassID: d.PassID, Kind: d.Kind, TitleID: d.TitleID, SlotID: d.SlotID, CommittedAt: d.CommittedAt,
		Candidates: make([]DecisionCandidate, 0, len(d.Candidates)),
		Traces:     make([]DecisionTrace, 0, len(d.Traces)),
	}
	for _, c := range d.Candidates {
		out.Candidates = append(out.Candidates, DecisionCandidate{
			ReleaseRef: c.ReleaseRef, Rank: c.Rank, Outcome: c.Outcome,
			DecisionType: c.DecisionType, DecisionCode: c.DecisionCode,
		})
	}
	for _, t := range d.Traces {
		out.Traces = append(out.Traces, DecisionTrace{
			Ordinal: t.Ordinal, Subject: t.Subject, SpecType: t.SpecType,
			Outcome: t.Outcome, Code: t.Code, Detail: t.Detail,
		})
	}
	return out
}

// movieReasons is the stable cause list the detail page renders: the stored
// missing-name cause, the provider projection state and absent media. A present
// name never carries a name cause, even when a stale value survives on the row.
func movieReasons(m library.MovieSummary) []MovieReason {
	return apiMovieReasons(Movie{
		Name: m.Name, NameUnavailableReason: m.NameUnavailableReason,
		MetadataState: m.MetadataState, MediaState: m.MediaState,
	})
}

func apiMovieReasons(m Movie) []MovieReason {
	out := make([]MovieReason, 0, 3)
	if m.Name == "" {
		switch m.NameUnavailableReason {
		case string(MovieReasonSourceUnavailable):
			out = append(out, MovieReasonSourceUnavailable)
		case string(MovieReasonRightsUnavailable):
			out = append(out, MovieReasonRightsUnavailable)
		case string(MovieReasonIdentityConflict):
			out = append(out, MovieReasonIdentityConflict)
		}
	}
	switch m.MetadataState {
	case "stale":
		out = append(out, MovieReasonMetadataStale)
	case "unavailable":
		out = append(out, MovieReasonMetadataUnavailable)
	}
	if m.MediaState == "missing" {
		out = append(out, MovieReasonMediaMissing)
	}
	return out
}

// movieOperations registers the useful movie surface: list, add, detail, local
// tags and the masked provider credential. No management, queue or
// download-client operation is registered before its owner lands.
func movieOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "listLibraries", Method: http.MethodGet, Path: Prefix + "/libraries", Summary: "List libraries", Tags: []string{"library"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listLibraries) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 500: {"internal_error"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "listMovies", Method: http.MethodGet, Path: Prefix + "/movies", Summary: "List library movies", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listMovies) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{400: {"cursor_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "addMovie", Method: http.MethodPost, Path: Prefix + "/movies", Summary: "Add a movie", Tags: []string{"movies"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.addMovie) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 409: {"metadata_key_missing", "metadata_key_unreadable"}, 410: {"rights_unavailable"}, 413: {"body_too_large"}, 422: {"validation_failed", "metadata_key_invalid", "movie_invalid"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "refreshMovie", Method: http.MethodPost, Path: Prefix + "/movies/{id}/refresh", Summary: "Refresh a movie's provider facts", Tags: []string{"movies"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.refreshMovie) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"movie_not_found"}, 409: {"refresh_stale", "metadata_key_missing", "metadata_key_unreadable"}, 410: {"rights_unavailable"}, 413: {"body_too_large"}, 422: {"validation_failed", "metadata_key_invalid"}, 502: {"upstream_unavailable"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "getWantedMovies", Method: http.MethodGet, Path: Prefix + "/movies/wanted", Summary: "Page wanted movies", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getWantedMovies) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{400: {"cursor_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"cursor_stale"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "searchMovieReleases", Method: http.MethodPost, Path: Prefix + "/movies/{id}/search", Summary: "Run an automatic wanted search", Tags: []string{"movies"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.searchMovieReleases) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"movie_not_found"}, 409: {"revision_conflict", "request_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed", "capability_unsupported", "source_unhealthy"}, 429: {"budget_exhausted"}, 503: {"draining", "recovering", "dependency_unavailable"}},
		},
		{
			op:       huma.Operation{OperationID: "getMovieSearch", Method: http.MethodGet, Path: Prefix + "/movies/{id}/searches/{searchId}", Summary: "Read an automatic search result page", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getMovieSearch) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"cursor_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"movie_not_found", "search_not_found"}, 409: {"cursor_stale"}, 422: {"validation_failed"}, 503: {"draining", "recovering", "dependency_unavailable"}},
		},
		{
			op:       huma.Operation{OperationID: "getMovie", Method: http.MethodGet, Path: Prefix + "/movies/{id}", Summary: "Read a movie", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.movieDetail) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"movie_not_found"}, 422: {"validation_failed"}, 503: {"recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "patchMovie", Method: http.MethodPatch, Path: Prefix + "/movies/{id}", Summary: "Patch a movie's primary version policy", Tags: []string{"movies"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchMovie) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"resource_not_found"}, 409: {"revision_conflict", "request_conflict", "identity_conflict", "retirement_required"}, 413: {"body_too_large"}, 422: {"validation_failed", "patch_empty"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "tagMovie", Method: http.MethodPost, Path: Prefix + "/movies/{id}/tags", Summary: "Tag a movie", Tags: []string{"movies"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.tagMovie) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"movie_not_found"}, 413: {"body_too_large"}, 422: {"validation_failed"}},
		},
		{
			op:       huma.Operation{OperationID: "untagMovie", Method: http.MethodDelete, Path: Prefix + "/movies/{id}/tags/{name}", Summary: "Remove a movie tag", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.untagMovie) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"movie_not_found", "tag_not_found"}},
		},
		{
			op:       huma.Operation{OperationID: "deleteTag", Method: http.MethodDelete, Path: Prefix + "/settings/tags/{name}", Summary: "Delete an unused tag", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.deleteTag) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"tag_not_found"}, 409: {"tag_in_use"}},
		},
		{
			op:       huma.Operation{OperationID: "getMetadataSettings", Method: http.MethodGet, Path: Prefix + "/settings/metadata", Summary: "Read the masked metadata key", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.metadataStatus) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "saveMetadataKey", Method: http.MethodPatch, Path: Prefix + "/settings/metadata", Summary: "Save the TMDB key", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.saveMetadata) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 409: {"metadata_key_unreadable"}, 413: {"body_too_large"}, 422: {"validation_failed", "metadata_key_invalid"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "searchMovies", Method: http.MethodGet, Path: Prefix + "/metadata/search", Summary: "Search TMDB movies", Tags: []string{"movies"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.searchMovies) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 409: {"metadata_key_missing", "metadata_key_unreadable"}, 422: {"validation_failed", "metadata_key_invalid"}, 503: {"draining", "recovering"}},
		},
	}
}
