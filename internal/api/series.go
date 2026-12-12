package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
)

// ErrProjectionSyncFailed names a post-commit Wanted projection sync failure:
// the underlying commit succeeded, but the read projection could not be
// rebuilt, so the caller hears a typed degradation instead of a silent pass.
var ErrProjectionSyncFailed = errors.New("api: projection_sync_failed")

// SeriesService is the native series capability behind the series operations:
// add, authority, scoped Wanted, scope preview/apply, durable Follow, the
// reviewed mapping flow, source refresh and the TVDB settings channel. A
// composition without it answers recovering, never a fabricated series.
type SeriesService interface {
	AddSeries(context.Context, AddSeriesRequest) (SeriesOperation, error)
	SeriesOperationByID(context.Context, int64, int64) (SeriesOperation, error)
	SeriesAuthority(context.Context, int64) (SeriesAuthority, error)
	WantedSeries(context.Context, library.WantedQuery) (library.WantedPage, error)
	PreviewSeriesScope(context.Context, int64, library.ScopeChange) (library.ScopePreview, error)
	ApplySeriesScope(context.Context, int64, int64, int64, string) (library.ScopeOperation, error)
	FollowSeries(context.Context, int64, int64) (SeriesFollow, error)
	PrepareSeriesMapping(context.Context, int64, PrepareMappingRequest) (library.MappingPreparation, error)
	SeriesMappingResult(context.Context, int64, int64, library.MappingPage) (library.MappingPreview, error)
	SeriesMapping(context.Context, int64, int64, library.MappingPage) (library.MappingPreview, error)
	ReviewSeriesMapping(context.Context, int64, int64, int64, []library.MappingDecisionInput) (library.MappingPreview, error)
	ApplySeriesMapping(context.Context, int64, int64, int64, string) (library.MappingOperation, error)
	RefreshSeries(context.Context, int64, *int64) (SeriesRefreshResult, error)
	TVDBAccess(context.Context) (metadata.TVDBAccess, error)
	SaveTVDBAccess(context.Context, TVDBAccessRequest) (metadata.TVDBAccess, error)
}

// ProviderRef is one candidate series identity.
type ProviderRef struct {
	Provider string `json:"provider" enum:"tmdb,tvdb"`
	ID       string `json:"id" pattern:"^[1-9][0-9]*$" maxLength:"19"`
}

// AddSeriesRequest is one add: a named candidate in one library. The server
// resolves the candidate's seasons itself; no client completeness claim rides
// in the request.
type AddSeriesRequest struct {
	LibraryID  int64       `json:"libraryId" minimum:"1"`
	Title      string      `json:"title" minLength:"1" maxLength:"200"`
	Candidate  ProviderRef `json:"candidate"`
	SeriesType string      `json:"seriesType,omitempty" enum:"standard,daily,anime"`
	RequestID  string      `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

// SeriesOperation is the one stored operation projection every series action
// returns: its persisted action and committed-item counters, never a
// browser-inferred progress word.
type SeriesOperation struct {
	ID       int64 `json:"id" minimum:"1"`
	Revision int64 `json:"revision" minimum:"1"`
	TitleID  int64 `json:"titleId" minimum:"1"`
	// ScopeOperationID names the sealed scope_operation row a Follow dispatch
	// must receive. It is distinct from ID (the series_operation row) and is
	// present on scope-apply results only.
	ScopeOperationID *int64    `json:"scopeOperationId,omitempty"`
	SlotID           *int64    `json:"slotId,omitempty"`
	Action           string    `json:"action"`
	State            string    `json:"state"`
	Applied          int64     `json:"applied" minimum:"0"`
	Total            int64     `json:"total" minimum:"0"`
	Reason           string    `json:"reason,omitempty"`
	CreatedAt        time.Time `json:"createdAt"`
}

// SourceHealth is the stored source state of one series authority.
type SourceHealth struct {
	State             string `json:"state"`
	AuthorityRevision int64  `json:"authorityRevision,omitempty"`
	Tier              string `json:"tier,omitempty"`
	LastAcceptedAt    int64  `json:"lastAcceptedAt,omitempty"`
	LastAttemptAt     int64  `json:"lastAttemptAt,omitempty"`
	RetryAt           int64  `json:"retryAt,omitempty"`
	NextDueAt         int64  `json:"nextDueAt,omitempty"`
	ExpiresAt         int64  `json:"expiresAt,omitempty"`
	Reason            string `json:"reason,omitempty"`
	FeedCheckpoint    string `json:"feedCheckpoint,omitempty"`
}

// FutureRule is the explicit future-interest rule of a scope.
type FutureRule struct {
	Kind            string `json:"kind"`
	Seasons         []int  `json:"seasons,omitempty"`
	MappingRevision int64  `json:"mappingRevision,omitempty"`
}

// SeriesScope is one slot's durable monitoring policy.
type SeriesScope struct {
	ID                 int64      `json:"id"`
	Revision           int64      `json:"revision"`
	TitleID            int64      `json:"titleId"`
	SlotID             int64      `json:"slotId"`
	Preset             string     `json:"preset"`
	DesiredSetRevision int64      `json:"desiredSetRevision"`
	FutureRule         FutureRule `json:"futureRule"`
	Follow             string     `json:"follow"`
	StopReason         string     `json:"stopReason,omitempty"`
}

// SeriesSlot is one wanted version of a series and its scope, when one exists.
type SeriesSlot struct {
	SlotID  int64        `json:"slotId"`
	Label   string       `json:"label"`
	Profile string       `json:"profile"`
	Primary bool         `json:"primary"`
	Scope   *SeriesScope `json:"scope,omitempty"`
}

// SeriesAuthority is the authority read: slots with their scopes and the
// stored source health. Provider-derived fields stay absent until admitted.
type SeriesAuthority struct {
	TitleID    int64        `json:"titleId"`
	Provider   string       `json:"provider,omitempty"`
	ProviderID string       `json:"providerId,omitempty"`
	Health     SourceHealth `json:"health"`
	Slots      []SeriesSlot `json:"slots" nullable:"false"`
}

// FactValue is one known/unknown episode fact. Unknown never carries a value.
type FactValue struct {
	Known bool `json:"known"`
	Value bool `json:"value"`
}

// AirValue is the precision-safe airing of one episode. An unavailable airing
// is the unknown precision with no date, instant, zone or evidence.
type AirValue struct {
	Precision       string `json:"precision" enum:"unknown,date,instant"`
	SourceDate      string `json:"sourceDate,omitempty"`
	SourceUTC       int64  `json:"sourceUtc,omitempty"`
	SourceZone      string `json:"sourceZone,omitempty"`
	EvidencePresent bool   `json:"evidencePresent"`
}

// SeriesWantedRow is one scoped episode row.
type SeriesWantedRow struct {
	TitleID      int64     `json:"titleId"`
	SlotID       int64     `json:"slotId"`
	EpisodeID    int64     `json:"episodeId"`
	RowRevision  int64     `json:"rowRevision"`
	Season       int       `json:"season"`
	Number       int       `json:"number"`
	Air          AirValue  `json:"air"`
	Desired      bool      `json:"desired"`
	Available    bool      `json:"available"`
	Remaining    bool      `json:"remaining"`
	CutoffMet    FactValue `json:"cutoffMet"`
	Released     FactValue `json:"released"`
	State        string    `json:"state"`
	Reason       string    `json:"reason,omitempty"`
	HeaderDenied bool      `json:"headerDenied"`
}

// SeriesWantedCounts are the same-snapshot facet counts.
type SeriesWantedCounts struct {
	Desired   int64 `json:"desired"`
	Available int64 `json:"available"`
	Remaining int64 `json:"remaining"`
}

// SeriesWantedPage is one Wanted page with its revisions and counts.
type SeriesWantedPage struct {
	Items              []SeriesWantedRow  `json:"items" nullable:"false"`
	Total              int64              `json:"total" minimum:"0"`
	Counts             SeriesWantedCounts `json:"counts"`
	CollectionRevision int64              `json:"collectionRevision"`
	ScopeRevision      int64              `json:"scopeRevision"`
	MappingRevision    int64              `json:"mappingRevision"`
	CoverageRevision   int64              `json:"coverageRevision"`
	AuthorityRevision  int64              `json:"authorityRevision"`
	ProjectionVersion  int64              `json:"projectionVersion"`
	QueryFingerprint   string             `json:"queryFingerprint"`
	Changed            bool               `json:"changed"`
	EarliestDeadline   *int64             `json:"earliestDeadline,omitempty"`
	NextCursor         *string            `json:"nextCursor,omitempty"`
}

// TargetScope is the exact scope a preview freezes.
type TargetScope struct {
	Kind            string  `json:"kind" enum:"series,season,episodes"`
	Season          int     `json:"season,omitempty" minimum:"0" maximum:"9999"`
	EpisodeIDs      []int64 `json:"episodeIds,omitempty" maxItems:"500"`
	MappingRevision int64   `json:"mappingRevision" minimum:"0"`
}

// ScopePreview is one frozen, expiring scope selection.
type ScopePreview struct {
	ID                   int64       `json:"id"`
	Revision             int64       `json:"revision"`
	TitleID              int64       `json:"titleId"`
	SlotID               int64       `json:"slotId"`
	Target               TargetScope `json:"target"`
	Preset               string      `json:"preset"`
	FutureRule           FutureRule  `json:"futureRule"`
	EvaluatedAt          int64       `json:"evaluatedAt"`
	EvaluationZone       string      `json:"evaluationZone"`
	BaseMappingRevision  int64       `json:"baseMappingRevision"`
	BaseCoverageRevision int64       `json:"baseCoverageRevision"`
	SelectedCount        int         `json:"selectedCount"`
	SelectedDigest       string      `json:"selectedDigest" pattern:"^[0-9a-f]{64}$"`
	ExpiresAt            int64       `json:"expiresAt"`
	Items                []int64     `json:"items" nullable:"false"`
}

// MappingEntry is one reviewed correspondence row.
type MappingEntry struct {
	ID          int64   `json:"id"`
	Ordinal     int     `json:"ordinal"`
	Disposition string  `json:"disposition"`
	Provider    string  `json:"provider"`
	ProviderID  string  `json:"providerId"`
	Season      int     `json:"season"`
	Number      int     `json:"number"`
	EpisodeIDs  []int64 `json:"episodeIds,omitempty"`
	Equivalence string  `json:"equivalence"`
	Decision    string  `json:"decision"`
}

// MappingPreview is one prepared, reviewable correspondence.
type MappingPreview struct {
	ID                    int64          `json:"id"`
	Revision              int64          `json:"revision"`
	TitleID               int64          `json:"titleId"`
	BaseAuthorityRevision int64          `json:"baseAuthorityRevision"`
	BaseMappingRevision   int64          `json:"baseMappingRevision"`
	SourceDigest          string         `json:"sourceDigest" pattern:"^[0-9a-f]{64}$"`
	Active                bool           `json:"active"`
	ExpiresAt             int64          `json:"expiresAt"`
	Matched               int            `json:"matched"`
	New                   int            `json:"new"`
	Ambiguous             int            `json:"ambiguous"`
	Removed               int            `json:"removed"`
	Items                 []MappingEntry `json:"items" nullable:"false"`
}

// MappingPreparation is one committed preparation and its preview.
type MappingPreparation struct {
	Operation SeriesOperation `json:"operation"`
	Preview   MappingPreview  `json:"preview"`
}

// PrepareMappingRequest asks the server to fetch one candidate catalogue and
// stage its correspondence. The client names only provider, order and CAS.
type PrepareMappingRequest struct {
	Provider         string `json:"provider" enum:"tmdb,tvdb"`
	Order            string `json:"order" minLength:"1" maxLength:"64"`
	ExpectedRevision int64  `json:"expectedRevision" minimum:"0"`
	RequestID        string `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

// SeriesFollow is one accepted durable Follow dispatch.
type SeriesFollow struct {
	WorkID    int64           `json:"workId"`
	State     string          `json:"state"`
	Reason    string          `json:"reason,omitempty"`
	Operation SeriesOperation `json:"operation"`
	SearchID  int64           `json:"searchId"`
}

// SeriesRefreshResult is one accepted source refresh.
type SeriesRefreshResult struct {
	TitleID           int64        `json:"titleId"`
	AuthorityRevision int64        `json:"authorityRevision"`
	ObservationID     int64        `json:"observationId"`
	Health            SourceHealth `json:"health"`
	Tier              string       `json:"tier"`
	NextDueAt         int64        `json:"nextDueAt"`
	Partial           bool         `json:"partial"`
}

// MetadataAccess is the safe TVDB settings view.
type MetadataAccess struct {
	Revision             int64  `json:"revision" minimum:"0"`
	Mode                 string `json:"mode" enum:"project,subscriber"`
	ProjectKeyConfigured bool   `json:"projectKeyConfigured"`
	PINConfigured        bool   `json:"pinConfigured"`
	Channel              string `json:"channel" enum:"development,release,unavailable"`
	AccessState          string `json:"accessState" enum:"ready,auth_required,unavailable"`
}

// TVDBAccessRequest is one TVDB settings write. The PIN is write-only: it is
// accepted here and never returned by any read.
type TVDBAccessRequest struct {
	ExpectedRevision int64  `json:"expectedRevision" minimum:"0"`
	Mode             string `json:"mode" enum:"project,subscriber"`
	PIN              string `json:"pin,omitempty" maxLength:"512"`
	ClearPIN         bool   `json:"clearPin,omitempty"`
}

type addSeriesInput struct {
	Body AddSeriesRequest
}

type addSeriesOutput struct {
	Body SeriesOperation
}

type seriesOperationInput struct {
	ID          int64 `path:"id" minimum:"1"`
	OperationID int64 `path:"operationId" minimum:"1"`
}

type seriesOperationOutput struct {
	Body SeriesOperation
}

type seriesAuthorityInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type seriesAuthorityOutput struct {
	Body SeriesAuthority
}

type seriesWantedInput struct {
	ID             int64  `path:"id" minimum:"1"`
	SlotID         int64  `query:"slotId" minimum:"1"`
	Season         string `query:"season,omitempty" pattern:"^[0-9]*$"`
	Desired        string `query:"desired,omitempty" enum:"true,false"`
	Available      string `query:"available,omitempty" enum:"true,false"`
	Remaining      string `query:"remaining,omitempty" enum:"true,false"`
	Cutoff         string `query:"cutoff,omitempty" enum:"known_met,known_unmet,unknown"`
	Sort           string `query:"sort,omitempty" enum:"episode,air"`
	Direction      string `query:"direction,omitempty" enum:"asc,desc"`
	Limit          int    `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	Cursor         string `query:"cursor,omitempty" maxLength:"8192"`
	EvaluationZone string `query:"evaluationZone,omitempty" maxLength:"128"`
}

func wantedBool(s string) *bool {
	if s == "" {
		return nil
	}
	v := s == "true"
	return &v
}

func wantedSeason(s string) (*int, error) {
	if s == "" {
		return nil, nil
	}
	if len(s) > 6 {
		return nil, library.ErrInvalidInput
	}
	n := 0
	for _, r := range s {
		n = n*10 + int(r-'0')
	}
	return &n, nil
}

type seriesWantedOutput struct {
	Body SeriesWantedPage
}

type scopePreviewInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body scopePreviewBody
}

type scopePreviewBody struct {
	SlotID           int64       `json:"slotId" minimum:"1"`
	Target           TargetScope `json:"target"`
	Preset           string      `json:"preset" enum:"all,future,missing,existing,first_season,latest_season,pilot,none"`
	FutureRule       FutureRule  `json:"futureRule"`
	EvaluationZone   string      `json:"evaluationZone" minLength:"1" maxLength:"128"`
	ExpectedRevision int64       `json:"expectedRevision" minimum:"0"`
	RequestID        string      `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

type scopePreviewOutput struct {
	Body ScopePreview
}

type scopeApplyInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body scopeApplyBody
}

type scopeApplyBody struct {
	PreviewID        int64  `json:"previewId" minimum:"1"`
	ExpectedRevision int64  `json:"expectedRevision" minimum:"0"`
	RequestID        string `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

type scopeApplyOutput struct {
	Body SeriesOperation
}

type followSeriesInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body followSeriesBody
}

type followSeriesBody struct {
	ScopeID int64 `json:"scopeId" minimum:"1"`
}

type followSeriesOutput struct {
	Body SeriesFollow
}

type mappingPrepareInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body PrepareMappingRequest
}

type mappingPrepareOutput struct {
	Body MappingPreparation
}

type mappingResultInput struct {
	ID           int64 `path:"id" minimum:"1"`
	OperationID  int64 `query:"operationId" minimum:"1" required:"true"`
	Limit        int   `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	AfterEntryID int64 `query:"afterEntryId,omitempty" minimum:"0"`
}

type mappingPreviewInput struct {
	ID           int64 `path:"id" minimum:"1"`
	PreviewID    int64 `path:"previewId" minimum:"1"`
	Limit        int   `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	AfterEntryID int64 `query:"afterEntryId,omitempty" minimum:"0"`
}

type mappingOutput struct {
	Body MappingPreview
}

type mappingReviewInput struct {
	ID        int64 `path:"id" minimum:"1"`
	PreviewID int64 `path:"previewId" minimum:"1"`
	Body      mappingReviewBody
}

type mappingReviewBody struct {
	ExpectedRevision int64             `json:"expectedRevision" minimum:"0"`
	Decisions        []MappingDecision `json:"decisions" minItems:"1" maxItems:"500"`
}

type MappingDecision struct {
	EntryID  int64  `json:"entryId" minimum:"1"`
	Decision string `json:"decision" enum:"pending,retain,accept,reject"`
}

type mappingApplyInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body mappingApplyBody
}

type mappingApplyBody struct {
	PreviewID        int64  `json:"previewId" minimum:"1"`
	ExpectedRevision int64  `json:"expectedRevision" minimum:"0"`
	RequestID        string `json:"requestId" pattern:"^[0-9a-f]{32}$"`
}

type mappingApplyOutput struct {
	Body SeriesOperation
}

type seriesRefreshInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body struct {
		ExpectedRevision *int64 `json:"expectedRevision,omitempty" minimum:"0"`
	}
}

type seriesRefreshOutput struct {
	Body SeriesRefreshResult
}

type tvdbAccessOutput struct {
	Body MetadataAccess
}

type tvdbAccessInput struct {
	Body TVDBAccessRequest
}

func seriesServiceFor(h *handlers) (SeriesService, error) {
	svc, ok := h.svc.(SeriesService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func (h *handlers) addSeries(ctx context.Context, in *addSeriesInput) (*addSeriesOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	op, err := svc.AddSeries(ctx, in.Body)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &addSeriesOutput{Body: op}, nil
}

func (h *handlers) getSeriesOperation(ctx context.Context, in *seriesOperationInput) (*seriesOperationOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	op, err := svc.SeriesOperationByID(ctx, in.ID, in.OperationID)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesOperationOutput{Body: op}, nil
}

func (h *handlers) getSeriesAuthority(ctx context.Context, in *seriesAuthorityInput) (*seriesAuthorityOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	auth, err := svc.SeriesAuthority(ctx, in.ID)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesAuthorityOutput{Body: auth}, nil
}

func (h *handlers) getSeriesWanted(ctx context.Context, in *seriesWantedInput) (*seriesWantedOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	var cursor *library.WantedCursor
	if in.Cursor != "" {
		parsed, perr := library.ParseWantedCursor(in.Cursor)
		if perr != nil {
			return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
		}
		cursor = parsed
	}
	season, serr := wantedSeason(in.Season)
	if serr != nil {
		return nil, seriesProblem(serr)
	}
	page, err := svc.WantedSeries(ctx, library.WantedQuery{
		Cursor:  cursor,
		TitleID: in.ID, SlotID: in.SlotID, Season: season,
		Desired: wantedBool(in.Desired), Available: wantedBool(in.Available), Remaining: wantedBool(in.Remaining),
		Cutoff: in.Cutoff, Sort: in.Sort, Direction: in.Direction, Limit: in.Limit,
		EvaluationZone: in.EvaluationZone,
	})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesWantedOutput{Body: apiWantedPage(page)}, nil
}

func (h *handlers) previewSeriesScope(ctx context.Context, in *scopePreviewInput) (*scopePreviewOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	preview, err := svc.PreviewSeriesScope(ctx, in.ID, library.ScopeChange{
		SlotID:           in.Body.SlotID,
		Target:           libraryTargetScope(in.Body.Target),
		Preset:           in.Body.Preset,
		FutureRule:       libraryFutureRule(in.Body.FutureRule),
		EvaluationZone:   in.Body.EvaluationZone,
		ExpectedRevision: in.Body.ExpectedRevision,
		RequestID:        in.Body.RequestID,
	})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &scopePreviewOutput{Body: apiScopePreview(preview)}, nil
}

func (h *handlers) applySeriesScope(ctx context.Context, in *scopeApplyInput) (*scopeApplyOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	op, err := svc.ApplySeriesScope(ctx, in.ID, in.Body.PreviewID, in.Body.ExpectedRevision, in.Body.RequestID)
	if err != nil {
		return nil, seriesProblem(err)
	}
	out := apiScopeOperation(op)
	out.TitleID = in.ID
	scopeID := in.Body.PreviewID
	out.ScopeOperationID = &scopeID
	return &scopeApplyOutput{Body: out}, nil
}

func (h *handlers) followSeries(ctx context.Context, in *followSeriesInput) (*followSeriesOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	follow, err := svc.FollowSeries(ctx, in.ID, in.Body.ScopeID)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &followSeriesOutput{Body: follow}, nil
}

func (h *handlers) prepareSeriesMapping(ctx context.Context, in *mappingPrepareInput) (*mappingPrepareOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	prep, err := svc.PrepareSeriesMapping(ctx, in.ID, in.Body)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &mappingPrepareOutput{Body: apiMappingPreparation(prep)}, nil
}

func (h *handlers) getSeriesMappingResult(ctx context.Context, in *mappingResultInput) (*mappingOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	preview, err := svc.SeriesMappingResult(ctx, in.ID, in.OperationID, library.MappingPage{Limit: in.Limit, AfterEntryID: in.AfterEntryID})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &mappingOutput{Body: apiMappingPreview(preview)}, nil
}

func (h *handlers) getSeriesMapping(ctx context.Context, in *mappingPreviewInput) (*mappingOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	preview, err := svc.SeriesMapping(ctx, in.ID, in.PreviewID, library.MappingPage{Limit: in.Limit, AfterEntryID: in.AfterEntryID})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &mappingOutput{Body: apiMappingPreview(preview)}, nil
}

func (h *handlers) reviewSeriesMapping(ctx context.Context, in *mappingReviewInput) (*mappingOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	decisions := make([]library.MappingDecisionInput, 0, len(in.Body.Decisions))
	for _, d := range in.Body.Decisions {
		decisions = append(decisions, library.MappingDecisionInput{EntryID: d.EntryID, Decision: d.Decision})
	}
	preview, err := svc.ReviewSeriesMapping(ctx, in.ID, in.PreviewID, in.Body.ExpectedRevision, decisions)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &mappingOutput{Body: apiMappingPreview(preview)}, nil
}

func (h *handlers) applySeriesMapping(ctx context.Context, in *mappingApplyInput) (*mappingApplyOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	op, err := svc.ApplySeriesMapping(ctx, in.ID, in.Body.PreviewID, in.Body.ExpectedRevision, in.Body.RequestID)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &mappingApplyOutput{Body: apiMappingOperation(op, in.ID)}, nil
}

func (h *handlers) refreshSeries(ctx context.Context, in *seriesRefreshInput) (*seriesRefreshOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	result, err := svc.RefreshSeries(ctx, in.ID, in.Body.ExpectedRevision)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesRefreshOutput{Body: result}, nil
}

func tvdbManager(ctx context.Context) error {
	if err := providersManager(ctx); err != nil {
		return err
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightAccountsManage) {
		return NewProblem(http.StatusForbidden, "forbidden")
	}
	return nil
}

func (h *handlers) getTVDBAccess(ctx context.Context, _ *struct{}) (*tvdbAccessOutput, error) {
	if err := tvdbManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	access, err := svc.TVDBAccess(ctx)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &tvdbAccessOutput{Body: apiMetadataAccess(access)}, nil
}

func (h *handlers) saveTVDBAccess(ctx context.Context, in *tvdbAccessInput) (*tvdbAccessOutput, error) {
	if err := tvdbManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesServiceFor(h)
	if err != nil {
		return nil, err
	}
	if in.Body.PIN != "" && in.Body.ClearPIN {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	access, err := svc.SaveTVDBAccess(ctx, in.Body)
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &tvdbAccessOutput{Body: apiMetadataAccess(access)}, nil
}

// seriesProblem maps series domain refusals to their wire codes. It never
// echoes a raw error: every branch names a fixed code.
func seriesProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, library.ErrScopeForbidden), errors.Is(err, library.ErrMappingForbidden),
		errors.Is(err, library.ErrFollowForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, library.ErrScopeNotFound), errors.Is(err, library.ErrMappingNotFound):
		return NewProblem(http.StatusNotFound, "preview_not_found")
	case errors.Is(err, library.ErrFollowNotFound):
		return NewProblem(http.StatusNotFound, "operation_not_found")
	case errors.Is(err, library.ErrNotFound):
		return NewProblem(http.StatusNotFound, "series_not_found")
	case errors.Is(err, library.ErrScopeStale), errors.Is(err, library.ErrMappingStale):
		return NewProblem(http.StatusConflict, "preview_stale")
	case errors.Is(err, library.ErrMappingNotReady):
		return NewProblem(http.StatusConflict, "preview_not_ready")
	case errors.Is(err, library.ErrScopeConflict), errors.Is(err, library.ErrMappingConflict),
		errors.Is(err, library.ErrFollowConflict), errors.Is(err, library.ErrIdentityConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, library.ErrFollowStale):
		return NewProblem(http.StatusConflict, "preview_stale")
	case errors.Is(err, library.ErrSeriesRefreshStale):
		return NewProblem(http.StatusConflict, "refresh_stale")
	case errors.Is(err, library.ErrSourceFieldDenied), errors.Is(err, library.ErrSeriesStaleSource),
		errors.Is(err, library.ErrSourceClockRollback):
		return NewProblem(http.StatusGone, "rights_unavailable")
	case errors.Is(err, library.ErrSeriesUnsupported), errors.Is(err, library.ErrSeriesPayload),
		errors.Is(err, library.ErrSeriesEvidence):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, library.ErrPageTooLarge):
		return NewProblem(http.StatusUnprocessableEntity, "page_too_large")
	case errors.Is(err, library.ErrCursorInvalid):
		return NewProblem(http.StatusBadRequest, "cursor_invalid")
	case errors.Is(err, library.ErrFollowDependency):
		return NewProblem(http.StatusServiceUnavailable, "dependency_unavailable")
	case errors.Is(err, metadata.ErrKeyMissing):
		return NewProblem(http.StatusConflict, "metadata_key_missing")
	case errors.Is(err, metadata.ErrKeyUnreadable):
		return NewProblem(http.StatusConflict, "metadata_key_unreadable")
	case errors.Is(err, metadata.ErrKeyInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "metadata_key_invalid")
	case errors.Is(err, ErrProjectionSyncFailed):
		return NewProblem(http.StatusServiceUnavailable, "projection_sync_failed")
	case errors.Is(err, metadata.ErrTVDBRevisionConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, metadata.ErrTVDBProjectKeyMissing):
		return NewProblem(http.StatusConflict, "tvdb_project_key_missing")
	case errors.Is(err, metadata.ErrTVDBPINInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, metadata.ErrNotFound):
		return NewProblem(http.StatusNotFound, "series_not_found")
	case errors.Is(err, metadata.ErrProvider):
		return NewProblem(http.StatusBadGateway, "upstream_unavailable")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

func apiFutureRule(r library.FutureRule) FutureRule {
	out := FutureRule{Kind: r.Kind, MappingRevision: r.MappingRevision}
	if len(r.Seasons) > 0 {
		out.Seasons = append([]int(nil), r.Seasons...)
	}
	return out
}
func apiTargetScope(t library.TargetScope) TargetScope {
	out := TargetScope{Kind: t.Kind, Season: t.Season, MappingRevision: t.MappingRevision}
	if len(t.EpisodeIDs) > 0 {
		out.EpisodeIDs = make([]int64, len(t.EpisodeIDs))
		for i, id := range t.EpisodeIDs {
			out.EpisodeIDs[i] = int64(id)
		}
	}
	return out
}

func apiScopePreview(p library.ScopePreview) ScopePreview {
	items := make([]int64, len(p.Items))
	for i, id := range p.Items {
		items[i] = int64(id)
	}
	return ScopePreview{
		ID: int64(p.ID), Revision: p.Revision, TitleID: p.TitleID, SlotID: p.SlotID,
		Target: apiTargetScope(p.Target), Preset: p.Preset, FutureRule: apiFutureRule(p.FutureRule),
		EvaluatedAt: p.EvaluatedAt, EvaluationZone: p.EvaluationZone,
		BaseMappingRevision: p.BaseMappingRevision, BaseCoverageRevision: p.BaseCoverageRevision,
		SelectedCount: p.SelectedCount, SelectedDigest: p.SelectedDigest, ExpiresAt: p.ExpiresAt,
		Items: items,
	}
}

func apiScopeOperation(op library.ScopeOperation) SeriesOperation {
	return SeriesOperation{
		ID: int64(op.ID), Revision: op.Revision, Action: op.Action, State: op.State,
		Applied: op.Applied, Total: op.Total, Reason: op.Reason,
		CreatedAt: time.Unix(op.CreatedAt, 0).UTC(),
	}
}

func apiMappingOperation(op library.MappingOperation, titleID int64) SeriesOperation {
	return SeriesOperation{
		ID: op.ID, Revision: op.Revision, TitleID: titleID, Action: op.Action, State: op.State,
		Applied: op.Applied, Total: op.Total, Reason: op.Reason,
		CreatedAt: time.Unix(op.CreatedAt, 0).UTC(),
	}
}

func apiMappingPreview(p library.MappingPreview) MappingPreview {
	items := make([]MappingEntry, 0, len(p.Items))
	for _, e := range p.Items {
		var ids []int64
		if len(e.EpisodeIDs) > 0 {
			ids = append([]int64(nil), e.EpisodeIDs...)
		}
		items = append(items, MappingEntry{
			ID: e.ID, Ordinal: e.Ordinal, Disposition: e.Disposition, Provider: e.Provider,
			ProviderID: e.ProviderID, Season: e.Season, Number: e.Number, EpisodeIDs: ids,
			Equivalence: e.Equivalence, Decision: e.Decision,
		})
	}
	return MappingPreview{
		ID: p.ID, Revision: p.Revision, TitleID: p.TitleID,
		BaseAuthorityRevision: p.BaseAuthorityRevision, BaseMappingRevision: p.BaseMappingRevision,
		SourceDigest: p.SourceDigest, Active: p.Active, ExpiresAt: p.ExpiresAt,
		Matched: p.Matched, New: p.New, Ambiguous: p.Ambiguous, Removed: p.Removed, Items: items,
	}
}

func apiMappingPreparation(p library.MappingPreparation) MappingPreparation {
	return MappingPreparation{
		Operation: apiMappingOperation(p.Operation, p.Preview.TitleID),
		Preview:   apiMappingPreview(p.Preview),
	}
}

func apiWantedPage(page library.WantedPage) SeriesWantedPage {
	items := make([]SeriesWantedRow, 0, len(page.Items))
	for _, r := range page.Items {
		items = append(items, SeriesWantedRow{
			TitleID: r.TitleID, SlotID: r.SlotID, EpisodeID: r.EpisodeID, RowRevision: r.RowRevision,
			Season: r.Season, Number: r.Number, Air: apiAir(r.Air),
			Desired: r.Desired, Available: r.Available, Remaining: r.Remaining,
			CutoffMet: FactValue{Known: r.CutoffMet.Known, Value: r.CutoffMet.Value},
			Released:  FactValue{Known: r.Released.Known, Value: r.Released.Value},
			State:     r.State, Reason: r.Reason, HeaderDenied: r.HeaderDenied,
		})
	}
	return SeriesWantedPage{
		Items: items, Total: page.Total,
		Counts: SeriesWantedCounts{
			Desired: page.Counts.Desired, Available: page.Counts.Available, Remaining: page.Counts.Remaining,
		},
		CollectionRevision: page.CollectionRevision, ScopeRevision: page.ScopeRevision,
		MappingRevision: page.MappingRevision, CoverageRevision: page.CoverageRevision,
		AuthorityRevision: page.AuthorityRevision, ProjectionVersion: page.ProjectionVersion,
		QueryFingerprint: page.QueryFingerprint, Changed: page.Changed, EarliestDeadline: page.EarliestDeadline,
		NextCursor: func() *string {
			if page.NextCursor == nil {
				return nil
			}
			token := page.NextCursor.Token()
			return &token
		}(),
	}
}

func apiAir(air library.Air) AirValue {
	out := AirValue{Precision: air.Precision, SourceDate: air.SourceDate, SourceUTC: air.SourceUTC, SourceZone: air.SourceZone}
	out.EvidencePresent = air.Evidence != library.SourceEvidence{}
	return out
}

func apiMetadataAccess(a metadata.TVDBAccess) MetadataAccess {
	return MetadataAccess{
		Revision: a.Revision, Mode: a.Mode, ProjectKeyConfigured: a.ProjectKeyConfigured,
		PINConfigured: a.PINConfigured, Channel: a.Channel, AccessState: a.AccessState,
	}
}

// seriesOperations registers the native series surface.
func seriesOperations(h *handlers) []operation {
	readErr := map[int][]string{
		400: {"secret_in_url", "cursor_invalid"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"}, 404: {"series_not_found", "preview_not_found", "operation_not_found"},
		409: {"cursor_stale", "preview_stale", "preview_not_ready"}, 410: {"rights_unavailable"},
		422: {"validation_failed"}, 502: {"upstream_unavailable"}, 503: {"draining", "recovering", "dependency_unavailable"},
	}
	writeErr := map[int][]string{
		400: {"body_invalid", "secret_in_url", "cursor_invalid"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden", "cross_origin_denied"}, 404: {"series_not_found", "preview_not_found", "operation_not_found"},
		409: {"revision_conflict", "preview_stale", "preview_not_ready", "refresh_stale", "metadata_key_missing", "metadata_key_unreadable", "tvdb_project_key_missing", "request_conflict"},
		410: {"rights_unavailable"}, 413: {"body_too_large"},
		422: {"validation_failed", "metadata_key_invalid", "page_too_large"}, 502: {"upstream_unavailable"},
		503: {"draining", "recovering", "dependency_unavailable", "projection_sync_failed"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "addSeries", Method: http.MethodPost, Path: Prefix + "/series", Summary: "Add a series from a provider candidate", Tags: []string{"series"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.addSeries) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesOperation", Method: http.MethodGet, Path: Prefix + "/series/{id}/operations/{operationId}", Summary: "Read one series operation", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesOperation) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesAuthority", Method: http.MethodGet, Path: Prefix + "/series/{id}/authority", Summary: "Read a series authority and its slots", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesAuthority) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesWanted", Method: http.MethodGet, Path: Prefix + "/series/{id}/wanted", Summary: "Page scoped wanted episodes", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesWanted) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "previewSeriesScope", Method: http.MethodPost, Path: Prefix + "/series/{id}/scope/preview", Summary: "Preview a scoped monitoring change", Tags: []string{"series"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewSeriesScope) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "applySeriesScope", Method: http.MethodPost, Path: Prefix + "/series/{id}/scope/apply", Summary: "Apply a previewed scope change", Tags: []string{"series"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.applySeriesScope) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "followSeries", Method: http.MethodPost, Path: Prefix + "/series/{id}/follow", Summary: "Dispatch durable Follow for an applied scope", Tags: []string{"series"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.followSeries) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "prepareSeriesMapping", Method: http.MethodPost, Path: Prefix + "/series/{id}/mapping/preview", Summary: "Prepare a reviewed mapping from a candidate catalogue", Tags: []string{"series"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.prepareSeriesMapping) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesMappingResult", Method: http.MethodGet, Path: Prefix + "/series/{id}/mapping/result", Summary: "Resolve a mapping preparation by its operation", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesMappingResult) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesMapping", Method: http.MethodGet, Path: Prefix + "/series/{id}/mapping/{previewId}", Summary: "Read one mapping preview", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesMapping) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "reviewSeriesMapping", Method: http.MethodPatch, Path: Prefix + "/series/{id}/mapping/{previewId}", Summary: "Record mapping review decisions", Tags: []string{"series"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.reviewSeriesMapping) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "applySeriesMapping", Method: http.MethodPost, Path: Prefix + "/series/{id}/mapping/apply", Summary: "Apply a reviewed mapping", Tags: []string{"series"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.applySeriesMapping) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "refreshSeries", Method: http.MethodPost, Path: Prefix + "/series/{id}/refresh", Summary: "Refresh a series from its selected source", Tags: []string{"series"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.refreshSeries) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "getTVDBAccess", Method: http.MethodGet, Path: Prefix + "/settings/metadata/tvdb", Summary: "Read the masked TVDB access state", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getTVDBAccess) }, class: ClassPrincipal, right: auth.RightProvidersManage, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "saveTVDBAccess", Method: http.MethodPatch, Path: Prefix + "/settings/metadata/tvdb", Summary: "Save the TVDB subscriber PIN", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.saveTVDBAccess) }, class: ClassPrincipal, right: auth.RightProvidersManage, errors: writeErr,
		},
	}
}
func libraryTargetScope(t TargetScope) library.TargetScope {
	out := library.TargetScope{Kind: t.Kind, Season: t.Season, MappingRevision: t.MappingRevision}
	if len(t.EpisodeIDs) > 0 {
		out.EpisodeIDs = append([]int64(nil), t.EpisodeIDs...)
	}
	return out
}

func libraryFutureRule(r FutureRule) library.FutureRule {
	out := library.FutureRule{Kind: r.Kind, MappingRevision: r.MappingRevision}
	if len(r.Seasons) > 0 {
		out.Seasons = append([]int(nil), r.Seasons...)
	}
	return out
}
