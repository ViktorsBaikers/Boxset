package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
)

// Indexer is one configured source as the settings surface reads it. The API key
// never appears: masked names the retained credential only.
type Indexer struct {
	ID      int64  `json:"id" minimum:"1"`
	Key     string `json:"key" minLength:"1" maxLength:"128"`
	Name    string `json:"name" minLength:"1" maxLength:"256"`
	Kind    string `json:"kind" enum:"newznab,torznab,btn,filelist,hdbit,ptp,torrentpotato"`
	BaseURL string `json:"baseUrl" minLength:"1" maxLength:"2048"`
	APIPath string `json:"apiPath" minLength:"1" maxLength:"512"`
	// SizeUnit and SourceContractDigest are the torrentpotato-only producer
	// profile; empty for every other kind.
	SizeUnit             string `json:"sizeUnit,omitempty" enum:"decimal_megabytes,binary_mebibytes"`
	SourceContractDigest string `json:"sourceContractDigest,omitempty" maxLength:"64"`
	Masked               string `json:"masked" maxLength:"32"`
	Unreadable           bool   `json:"unreadable,omitempty"`
	Enabled              bool   `json:"enabled"`
	Priority             int    `json:"priority" minimum:"1" maximum:"1000"`
	ConfigRevision       int64  `json:"configRevision" minimum:"1"`
	CapabilityRevision   int64  `json:"capabilityRevision" minimum:"0"`
	APILimit             uint32 `json:"apiLimit" minimum:"1" maximum:"1000000"`
	APIWindowSeconds     uint32 `json:"apiWindowSeconds" minimum:"1" maximum:"604800"`
	GrabLimit            uint32 `json:"grabLimit" minimum:"1" maximum:"1000000"`
	GrabWindowSeconds    uint32 `json:"grabWindowSeconds" minimum:"1" maximum:"604800"`
}

// IndexerInput is one create or CAS edit.
type IndexerInput struct {
	Key                  string `json:"key,omitempty" maxLength:"128"`
	Name                 string `json:"name" minLength:"1" maxLength:"256"`
	Kind                 string `json:"kind" enum:"newznab,torznab,btn,filelist,hdbit,ptp,torrentpotato"`
	BaseURL              string `json:"baseUrl" minLength:"1" maxLength:"2048"`
	APIPath              string `json:"apiPath,omitempty" maxLength:"512"`
	APIKey               string `json:"apiKey,omitempty" maxLength:"512"`
	Username             string `json:"username,omitempty" maxLength:"512"`
	Passkey              string `json:"passkey,omitempty" maxLength:"512"`
	SizeUnit             string `json:"sizeUnit,omitempty" enum:"decimal_megabytes,binary_mebibytes"`
	SourceContractDigest string `json:"sourceContractDigest,omitempty" maxLength:"64"`
	Enabled              bool   `json:"enabled"`
	APILimit             uint32 `json:"apiLimit" minimum:"1" maximum:"1000000"`
	APIWindowSeconds     uint32 `json:"apiWindowSeconds" minimum:"1" maximum:"604800"`
	GrabLimit            uint32 `json:"grabLimit" minimum:"1" maximum:"1000000"`
	GrabWindowSeconds    uint32 `json:"grabWindowSeconds" minimum:"1" maximum:"604800"`
	ExpectedRevision     int64  `json:"expectedRevision,omitempty" minimum:"0"`
}

// IndexerID is one source addressed by id.
type IndexerID struct {
	ID int64 `path:"id" minimum:"1"`
}

// IndexerCapability is the admitted knowledge of one source. A supported mode is
// advertised; a declared-unsupported one is named separately so it stays
// explicit rather than reading as an unmentioned capability.
type IndexerCapability struct {
	Protocol       string   `json:"protocol" enum:"torrent,usenet"`
	Representation string   `json:"representation" enum:"newznab,torznab,rss,btn,filelist,hdbit,ptp,torrentpotato"`
	Version        string   `json:"version,omitempty"`
	SearchModes    []string `json:"searchModes"`
	// UnsupportedModes lists only modes the provider declared unavailable.
	UnsupportedModes []string `json:"unsupportedModes,omitempty"`
	// ModeParams is the advertised parameter vocabulary of each admitted mode.
	ModeParams  map[string][]string `json:"modeParams,omitempty"`
	PageLimit   *uint16             `json:"pageLimit,omitempty"`
	PageDefault *uint16             `json:"pageDefault,omitempty"`
	Categories  []int               `json:"categories,omitempty"`
	// CategoryNames is the provider label at the same position as Categories.
	CategoryNames []string `json:"categoryNames,omitempty"`
	// AnimeCategories are advertised categories whose own label names anime.
	AnimeCategories []int `json:"animeCategories,omitempty"`
	// SizeUnit and SourceContractDigest are the torrentpotato-only producer
	// profile the capability was recorded under.
	SizeUnit             string `json:"sizeUnit,omitempty" enum:"decimal_megabytes,binary_mebibytes"`
	SourceContractDigest string `json:"sourceContractDigest,omitempty" maxLength:"64"`
}

// IndexerStatus is one source's recorded health.
type IndexerStatus struct {
	State              string `json:"state" enum:"unknown,ok,failed,disabled"`
	Reason             string `json:"reason" maxLength:"64"`
	ConfigRevision     int64  `json:"configRevision" minimum:"1"`
	CapabilityRevision int64  `json:"capabilityRevision" minimum:"0"`
	LastTestAt         *int64 `json:"lastTestAt,omitempty"`
	Revision           int64  `json:"revision" minimum:"1"`
}

// IndexerTest is one Test answer.
type IndexerTest struct {
	Capabilities IndexerCapability `json:"capabilities"`
	Status       IndexerStatus     `json:"status"`
}

// IndexerPull is one bounded Prowlarr inventory read at a digest-bound cursor.
type IndexerPull struct {
	BaseURL string `json:"baseUrl" minLength:"1" maxLength:"2048"`
	APIKey  string `json:"apiKey,omitempty" maxLength:"512"`
	Cursor  string `json:"cursor,omitempty" maxLength:"64"`
}

// IndexerPullChange is one reviewed field of one source. A secret value is
// never carried: the current and next text are masks only.
type IndexerPullChange struct {
	SourceKey  string `json:"sourceKey" maxLength:"128"`
	SourceID   int64  `json:"sourceId,omitempty" minimum:"0"`
	SourceName string `json:"sourceName" maxLength:"256"`
	Field      string `json:"field" maxLength:"32"`
	Action     string `json:"action" enum:"add,set,retain,stop"`
	Current    string `json:"current,omitempty" maxLength:"2048"`
	Next       string `json:"next,omitempty" maxLength:"2048"`
}

// IndexerPullSkip is one manager row the reviewed contract cannot apply, with
// its explicit reason.
type IndexerPullSkip struct {
	Name   string `json:"name" maxLength:"256"`
	Reason string `json:"reason" maxLength:"64"`
}

// IndexerPullPreview is the reviewed plan at one cursor.
type IndexerPullPreview struct {
	ID              string              `json:"id" pattern:"^[0-9a-f]{64}$"`
	Digest          string              `json:"digest" pattern:"^[0-9a-f]{64}$"`
	ManagerRevision string              `json:"managerRevision" pattern:"^[0-9a-f]{64}$"`
	LocalRevision   string              `json:"localRevision" pattern:"^[0-9a-f]{64}$"`
	SchemaRevision  int64               `json:"schemaRevision" minimum:"1"`
	TargetCount     int                 `json:"targetCount" minimum:"0"`
	TargetRevision  string              `json:"targetRevision" pattern:"^[0-9a-f]{64}$"`
	Cursor          string              `json:"cursor,omitempty" maxLength:"64"`
	Total           int                 `json:"total" minimum:"0"`
	Actionable      int                 `json:"actionable" minimum:"0"`
	Changes         []IndexerPullChange `json:"changes" nullable:"false"`
	Skipped         []IndexerPullSkip   `json:"skipped,omitempty"`
}

// IndexerPullApply is the exact reviewed request. It carries no field values or
// secret; the manager is read again and the reviewed plan is rebuilt.
type IndexerPullApply struct {
	BaseURL         string `json:"baseUrl" minLength:"1" maxLength:"2048"`
	APIKey          string `json:"apiKey,omitempty" maxLength:"512"`
	PreviewID       string `json:"previewId" pattern:"^[0-9a-f]{64}$"`
	Digest          string `json:"digest" pattern:"^[0-9a-f]{64}$"`
	ManagerRevision string `json:"managerRevision" pattern:"^[0-9a-f]{64}$"`
	LocalRevision   string `json:"localRevision" pattern:"^[0-9a-f]{64}$"`
	SchemaRevision  int64  `json:"schemaRevision" minimum:"1"`
	TargetCount     int    `json:"targetCount" minimum:"0"`
	TargetRevision  string `json:"targetRevision" pattern:"^[0-9a-f]{64}$"`
}

// IndexerPullApplyResult is what the reviewed request committed.
type IndexerPullApplyResult struct {
	Applied   int       `json:"applied" minimum:"0"`
	Unchanged int       `json:"unchanged" minimum:"0"`
	Stopped   int       `json:"stopped" minimum:"0"`
	Sources   []Indexer `json:"sources" nullable:"false"`
}

// IndexerField is one generated form field the settings surface renders.
type IndexerField struct {
	Name     string   `json:"name" minLength:"1" maxLength:"64"`
	Label    string   `json:"label" minLength:"1" maxLength:"200"`
	Kind     string   `json:"kind" enum:"text,secret,number,boolean"`
	Required bool     `json:"required"`
	Options  []string `json:"options,omitempty" maxItems:"16"`
}

// IndexerRSS is the clamped RSS sync interval in minutes.
type IndexerRSS struct {
	Minutes  int   `json:"minutes"`
	Clamped  int   `json:"clamped" minimum:"0" maximum:"500"`
	Enabled  bool  `json:"enabled"`
	Revision int64 `json:"revision" minimum:"1"`
}

// IndexerSettings is the generated indexer settings surface.
type IndexerSettings struct {
	Fields []IndexerField `json:"fields"`
	RSS    IndexerRSS     `json:"rss"`
}

// IndexerSettingsPatch is one CAS edit of the RSS sync interval.
type IndexerSettingsPatch struct {
	RSSMinutes       int   `json:"rssMinutes" minimum:"-1000" maximum:"1000"`
	ExpectedRevision int64 `json:"expectedRevision" minimum:"1"`
}

type IndexerListOutput struct {
	Body []Indexer `nullable:"false"`
}

type IndexerOutput struct {
	Body Indexer
}

type IndexerTestOutput struct {
	Body IndexerTest
}

type IndexerPullOutput struct {
	Body IndexerPullPreview
}

type IndexerPullApplyOutput struct {
	Body IndexerPullApplyResult
}

type IndexerSettingsOutput struct {
	Body IndexerSettings
}

// IndexerService is the configured-source capability the composition supplies.
type IndexerService interface {
	ListIndexers(context.Context) ([]Indexer, error)
	SaveIndexer(context.Context, IndexerInput, int64) (Indexer, error)
	DeleteIndexer(context.Context, int64) error
	TestIndexer(context.Context, int64) (IndexerCapability, IndexerStatus, error)
	PreviewIndexerPull(context.Context, IndexerPull) (IndexerPullPreview, error)
	ApplyIndexerPull(context.Context, IndexerPullApply) (IndexerPullApplyResult, error)
	IndexerSettings(context.Context) (IndexerSettings, error)
	SaveIndexerSettings(context.Context, int64, int64) (IndexerSettings, error)
}

func (h *handlers) listIndexers(ctx context.Context, _ *struct{}) (*IndexerListOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	list, err := svc.ListIndexers(ctx)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerListOutput{Body: list}, nil
}

func (h *handlers) createIndexer(ctx context.Context, in *struct{ Body IndexerInput }) (*IndexerOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	saved, err := svc.SaveIndexer(ctx, in.Body, 0)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerOutput{Body: saved}, nil
}

func (h *handlers) updateIndexer(ctx context.Context, in *struct {
	ID   int64 `path:"id" minimum:"1"`
	Body IndexerInput
}) (*IndexerOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	saved, err := svc.SaveIndexer(ctx, in.Body, in.ID)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerOutput{Body: saved}, nil
}

func (h *handlers) deleteIndexer(ctx context.Context, in *IndexerID) (*struct{}, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := svc.DeleteIndexer(ctx, in.ID); err != nil {
		return nil, indexerProblem(err)
	}
	return nil, nil
}

// btnIndexerTester is the optional BTN arm of TestIndexer. The composition
// implements it beside the feed Test so a btn source runs its JSON-RPC
// exchange instead of the caps document it does not have.
type btnIndexerTester interface {
	TestBTNIndexer(ctx context.Context, id int64) (IndexerCapability, IndexerStatus, error)
}

// filelistIndexerTester is the optional FileList arm of TestIndexer. The
// composition implements it beside the feed Test so a filelist source runs
// its Basic-auth JSON exchange instead of the caps document it does not have.
type filelistIndexerTester interface {
	TestFileListIndexer(ctx context.Context, id int64) (IndexerCapability, IndexerStatus, error)
}

// hdbitIndexerTester is the optional HDBits arm of TestIndexer. The
// composition implements it beside the feed Test so an hdbit source runs
// its Basic-auth JSON exchange instead of the caps document it does not have.
type hdbitIndexerTester interface {
	TestHDBitsIndexer(ctx context.Context, id int64) (IndexerCapability, IndexerStatus, error)
}

// ptpIndexerTester is the optional PassThePopcorn arm of TestIndexer. The
// composition implements it beside the feed Test so a ptp source runs its
// JSON exchange instead of the caps document it does not have.
type ptpIndexerTester interface {
	TestPTPIndexer(ctx context.Context, id int64) (IndexerCapability, IndexerStatus, error)
}

// torrentpotatoIndexerTester is the optional TorrentPotato arm of TestIndexer.
// The composition implements it beside the feed Test so a torrentpotato
// source runs its recent-form exchange instead of the caps document it
// does not have.
type torrentpotatoIndexerTester interface {
	TestTorrentPotatoIndexer(ctx context.Context, id int64) (IndexerCapability, IndexerStatus, error)
}

func (h *handlers) testIndexer(ctx context.Context, in *IndexerID) (*IndexerTestOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var caps IndexerCapability
	var status IndexerStatus
	var err error
	if potatoSvc, ok := svc.(torrentpotatoIndexerTester); ok {
		caps, status, err = potatoSvc.TestTorrentPotatoIndexer(ctx, in.ID)
	} else if ptpSvc, ok := svc.(ptpIndexerTester); ok {
		caps, status, err = ptpSvc.TestPTPIndexer(ctx, in.ID)
	} else if hdbitSvc, ok := svc.(hdbitIndexerTester); ok {
		caps, status, err = hdbitSvc.TestHDBitsIndexer(ctx, in.ID)
	} else if filelistSvc, ok := svc.(filelistIndexerTester); ok {
		caps, status, err = filelistSvc.TestFileListIndexer(ctx, in.ID)
	} else if btnSvc, ok := svc.(btnIndexerTester); ok {
		caps, status, err = btnSvc.TestBTNIndexer(ctx, in.ID)
	} else {
		caps, status, err = svc.TestIndexer(ctx, in.ID)
	}
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerTestOutput{Body: IndexerTest{Capabilities: caps, Status: status}}, nil
}

func (h *handlers) previewIndexerPull(ctx context.Context, in *struct{ Body IndexerPull }) (*IndexerPullOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	preview, err := svc.PreviewIndexerPull(ctx, in.Body)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerPullOutput{Body: preview}, nil
}

func (h *handlers) applyIndexerPull(ctx context.Context, in *struct{ Body IndexerPullApply }) (*IndexerPullApplyOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	result, err := svc.ApplyIndexerPull(ctx, in.Body)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerPullApplyOutput{Body: result}, nil
}

func (h *handlers) getIndexerSettings(ctx context.Context, _ *struct{}) (*IndexerSettingsOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	settings, err := svc.IndexerSettings(ctx)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerSettingsOutput{Body: settings}, nil
}

func (h *handlers) saveIndexerSettings(ctx context.Context, in *struct{ Body IndexerSettingsPatch }) (*IndexerSettingsOutput, error) {
	if _, err := indexerCaller(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(IndexerService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	settings, err := svc.SaveIndexerSettings(ctx, int64(in.Body.RSSMinutes), in.Body.ExpectedRevision)
	if err != nil {
		return nil, indexerProblem(err)
	}
	return &IndexerSettingsOutput{Body: settings}, nil
}

func indexerCaller(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Principal{}, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightProvidersManage) {
		return auth.Principal{}, NewProblem(http.StatusForbidden, "forbidden")
	}
	return p, nil
}

func indexerProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, indexer.ErrSourceNotFound):
		return NewProblem(http.StatusNotFound, "indexer_not_found")
	case errors.Is(err, indexer.ErrInvalidInput):
		return NewProblem(http.StatusBadRequest, "body_invalid")
	case errors.Is(err, indexer.ErrRevisionConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, indexer.ErrSourceInUse):
		return NewProblem(http.StatusConflict, "indexer_in_use")
	case errors.Is(err, indexer.ErrSourceExists):
		return NewProblem(http.StatusConflict, "indexer_exists")
	case errors.Is(err, indexer.ErrProviderAuth):
		return NewProblem(http.StatusUnprocessableEntity, "provider_auth_failed")
	case errors.Is(err, indexer.ErrProviderBody):
		return NewProblem(http.StatusUnprocessableEntity, "provider_body_rejected")
	case errors.Is(err, indexer.ErrProviderPartial):
		return NewProblem(http.StatusUnprocessableEntity, "provider_caps_incomplete")
	case errors.Is(err, indexer.ErrBTNQuota):
		return NewProblem(http.StatusTooManyRequests, "provider_quota_exceeded")
	case errors.Is(err, indexer.ErrFileListQuota):
		return NewProblem(http.StatusTooManyRequests, "provider_quota_exceeded")
	case errors.Is(err, indexer.ErrHDBitsQuota):
		return NewProblem(http.StatusTooManyRequests, "provider_quota_exceeded")
	case errors.Is(err, indexer.ErrPTPQuota):
		return NewProblem(http.StatusTooManyRequests, "provider_quota_exceeded")
	case errors.Is(err, indexer.ErrTorrentPotatoQuota):
		return NewProblem(http.StatusTooManyRequests, "provider_quota_exceeded")
	case errors.Is(err, indexer.ErrCapabilityUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")
	case errors.Is(err, indexer.ErrTestFailed):
		return NewProblem(http.StatusUnprocessableEntity, "indexer_test_failed")
	case errors.Is(err, indexer.ErrPullConflict):
		return NewProblem(http.StatusConflict, "pull_conflict")
	case errors.Is(err, indexer.ErrPullFailed):
		return NewProblem(http.StatusBadGateway, "indexer_pull_failed")
	case errors.Is(err, indexer.ErrSourceDisabled):
		return NewProblem(http.StatusConflict, "indexer_disabled")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// indexerOperations registers the configured-source and indexer-settings surface.
func indexerOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "listIndexers", Method: http.MethodGet, Path: Prefix + "/indexers", Summary: "List configured indexers", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listIndexers) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "createIndexer", Method: http.MethodPost, Path: Prefix + "/indexers", Summary: "Add a configured indexer", Tags: []string{"settings"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createIndexer) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 409: {"indexer_exists"}, 413: {"body_too_large"}, 422: {"validation_failed", "indexer_test_failed", "provider_auth_failed", "provider_body_rejected", "provider_caps_incomplete", "capability_unsupported"}, 429: {"provider_quota_exceeded"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "updateIndexer", Method: http.MethodPatch, Path: Prefix + "/indexers/{id}", Summary: "Edit a configured indexer", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.updateIndexer) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"indexer_not_found"}, 409: {"revision_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed", "indexer_test_failed", "provider_auth_failed", "provider_body_rejected", "provider_caps_incomplete", "capability_unsupported"}, 429: {"provider_quota_exceeded"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "deleteIndexer", Method: http.MethodDelete, Path: Prefix + "/indexers/{id}", Summary: "Remove a configured indexer", Tags: []string{"settings"}, DefaultStatus: http.StatusNoContent},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.deleteIndexer) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"indexer_not_found"}, 409: {"indexer_in_use"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "testIndexer", Method: http.MethodPost, Path: Prefix + "/indexers/{id}/test", Summary: "Test a configured indexer", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.testIndexer) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 404: {"indexer_not_found"}, 422: {"indexer_test_failed", "provider_auth_failed", "provider_body_rejected", "provider_caps_incomplete", "capability_unsupported"}, 429: {"provider_quota_exceeded"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "previewIndexerPull", Method: http.MethodPost, Path: Prefix + "/indexers/pull", Summary: "Preview indexers from Prowlarr", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewIndexerPull) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 409: {"pull_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed"}, 502: {"indexer_pull_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "applyIndexerPull", Method: http.MethodPost, Path: Prefix + "/indexers/pull/apply", Summary: "Apply a reviewed Prowlarr pull", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.applyIndexerPull) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 409: {"pull_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed"}, 502: {"indexer_pull_failed"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "getIndexerSettings", Method: http.MethodGet, Path: Prefix + "/settings/indexers", Summary: "Read indexer settings", Tags: []string{"settings"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getIndexerSettings) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 503: {"draining", "recovering"}},
		},
		{
			op:       huma.Operation{OperationID: "saveIndexerSettings", Method: http.MethodPatch, Path: Prefix + "/settings/indexers", Summary: "Edit indexer settings", Tags: []string{"settings"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.saveIndexerSettings) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden", "cross_origin_denied"}, 409: {"revision_conflict"}, 413: {"body_too_large"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
	}
}

// IndexerFieldSchema is the admitted provider form inventory. The settings form
// renders these fields; the source owner validates the submitted values.
func IndexerFieldSchema() []IndexerField {
	return []IndexerField{
		{Name: "key", Label: "Key", Kind: "text", Required: true},
		{Name: "name", Label: "Name", Kind: "text", Required: true},
		{Name: "kind", Label: "Kind", Kind: "text", Required: true, Options: []string{"newznab", "torznab", "btn", "filelist", "hdbit", "ptp", "torrentpotato"}},
		{Name: "baseUrl", Label: "Base URL", Kind: "text", Required: true},
		{Name: "apiPath", Label: "API path", Kind: "text"},
		{Name: "apiKey", Label: "API key", Kind: "secret"},
		{Name: "username", Label: "Username", Kind: "secret"},
		{Name: "passkey", Label: "Passkey", Kind: "secret"},
		{Name: "sizeUnit", Label: "Size unit", Kind: "text", Options: indexer.TorrentPotatoSizeUnits()},
		{Name: "sourceContractDigest", Label: "Source contract digest", Kind: "text"},
		{Name: "enabled", Label: "Enabled", Kind: "boolean"},
		{Name: "apiLimit", Label: "API limit", Kind: "number", Required: true},
		{Name: "apiWindowSeconds", Label: "API window", Kind: "number", Required: true},
		{Name: "grabLimit", Label: "Grab limit", Kind: "number", Required: true},
		{Name: "grabWindowSeconds", Label: "Grab window", Kind: "number", Required: true},
	}
}

// IndexerSettingsOf builds the settings surface from the stored interval. The
// clamp is the same one the RSS pass serves, so the form and the schedule agree.
func IndexerSettingsOf(setting indexer.RSSSetting) IndexerSettings {
	clamped, enabled := indexer.RSSMinutes(setting.Minutes)
	return IndexerSettings{
		Fields: IndexerFieldSchema(),
		RSS:    IndexerRSS{Minutes: setting.Minutes, Clamped: clamped, Enabled: enabled, Revision: setting.Revision},
	}
}

// IndexerView maps one configured source to its public view. The credential is
// masked by the owner before it reaches this value.
func IndexerView(item indexer.Indexer) Indexer {
	return Indexer{
		ID: int64(item.ID), Key: item.Key, Name: item.Name, Kind: item.Kind,
		SizeUnit: item.SizeUnit, SourceContractDigest: item.SourceContractDigest,
		BaseURL: item.BaseURL, APIPath: item.APIPath, Masked: item.Masked, Unreadable: item.Unreadable,
		Enabled: item.Enabled, Priority: item.Priority, ConfigRevision: item.ConfigRevision,
		CapabilityRevision: item.CapabilityRevision, APILimit: item.APILimit,
		APIWindowSeconds: item.APIWindowSeconds, GrabLimit: item.GrabLimit,
		GrabWindowSeconds: item.GrabWindowSeconds,
	}
}

// IndexerStatusView maps one stored health to its public view.
func IndexerStatusView(status indexer.Status) IndexerStatus {
	return IndexerStatus{
		State: status.State, Reason: status.Reason, ConfigRevision: status.ConfigRevision,
		CapabilityRevision: status.CapabilityRevision, LastTestAt: status.LastTestAt, Revision: status.Revision,
	}
}

// IndexerPullPreviewView maps the reviewed plan to the public preview.
func IndexerPullPreviewView(preview indexer.PullPreview) IndexerPullPreview {
	out := IndexerPullPreview{
		ID: preview.ID, Digest: preview.Digest, ManagerRevision: preview.ManagerRevision,
		LocalRevision: preview.LocalRevision, SchemaRevision: preview.SchemaRevision,
		TargetCount: preview.TargetCount, TargetRevision: preview.TargetRevision,
		Cursor: preview.Cursor, Total: preview.Total, Actionable: preview.Actionable,
		Changes: make([]IndexerPullChange, 0, len(preview.Changes)),
	}
	for _, change := range preview.Changes {
		out.Changes = append(out.Changes, IndexerPullChange{
			SourceKey: change.SourceKey, SourceID: int64(change.SourceID),
			SourceName: change.SourceName, Field: change.Field, Action: change.Action,
			Current: change.Current, Next: change.Next,
		})
	}
	for _, skip := range preview.Skipped {
		out.Skipped = append(out.Skipped, IndexerPullSkip{Name: skip.Name, Reason: skip.Reason})
	}
	return out
}

// IndexerPullApplyView maps the committed apply result to the public view.
func IndexerPullApplyView(result indexer.PullApplyResult) IndexerPullApplyResult {
	out := IndexerPullApplyResult{
		Applied: result.Applied, Unchanged: result.Unchanged, Stopped: result.Stopped,
		Sources: make([]Indexer, 0, len(result.Sources)),
	}
	for _, item := range result.Sources {
		out.Sources = append(out.Sources, IndexerView(item))
	}
	return out
}

// IndexerCapabilityView maps the admitted knowledge to the public view. Only a
// supported mode is advertised as available; a declared-unsupported one is
// named in its own list, and an unknown mode stays out of both and is never
// inferred from a default.
func IndexerCapabilityView(caps indexer.Capabilities) IndexerCapability {
	out := IndexerCapability{
		Protocol: caps.Protocol, Representation: caps.Representation, Version: caps.Version,
		SizeUnit: caps.SizeUnit, SourceContractDigest: caps.SourceContractDigest,
		PageLimit: caps.PageLimit, PageDefault: caps.PageDefault, Categories: caps.Categories,
		CategoryNames: caps.CategoryNames, AnimeCategories: caps.AnimeCategories,
	}
	for _, mode := range caps.SearchModes {
		switch mode.State {
		case "supported":
			out.SearchModes = append(out.SearchModes, mode.Mode)
			if len(mode.Params) > 0 {
				if out.ModeParams == nil {
					out.ModeParams = make(map[string][]string, len(caps.SearchModes))
				}
				out.ModeParams[mode.Mode] = mode.Params
			}
		case "unsupported":
			out.UnsupportedModes = append(out.UnsupportedModes, mode.Mode)
		}
	}
	return out
}
