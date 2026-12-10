package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

type indexerFake struct {
	fakeService
	list       []Indexer
	saved      Indexer
	input      IndexerInput
	testCaps   IndexerCapability
	testStatus IndexerStatus
	testErr    error
	preview    IndexerPullPreview
	previewErr error
	applied    IndexerPullApplyResult
	applyErr   error
	search     indexer.RSSResult
	searchErr  error
	settings   IndexerSettings
	saveErr    error
	deleteErr  error
}

func (f *indexerFake) ListIndexers(context.Context) ([]Indexer, error) { return f.list, nil }
func (f *indexerFake) SaveIndexer(_ context.Context, in IndexerInput, id int64) (Indexer, error) {
	f.input = in
	if f.saveErr != nil {
		return Indexer{}, f.saveErr
	}
	saved := f.saved
	saved.ID = id
	return saved, nil
}
func (f *indexerFake) DeleteIndexer(context.Context, int64) error { return f.deleteErr }
func (f *indexerFake) TestIndexer(context.Context, int64) (IndexerCapability, IndexerStatus, error) {
	status := f.testStatus
	if status.State == "" {
		status = IndexerStatus{State: "ok"}
	}
	return f.testCaps, status, f.testErr
}
func (f *indexerFake) PreviewIndexerPull(context.Context, IndexerPull) (IndexerPullPreview, error) {
	return f.preview, f.previewErr
}
func (f *indexerFake) ApplyIndexerPull(context.Context, IndexerPullApply) (IndexerPullApplyResult, error) {
	return f.applied, f.applyErr
}
func (f *indexerFake) IndexerSettings(context.Context) (IndexerSettings, error) {
	return f.settings, nil
}
func (f *indexerFake) SaveIndexerSettings(context.Context, int64, int64) (IndexerSettings, error) {
	return f.settings, f.saveErr
}
func (f *indexerFake) SearchIndexer(context.Context, int64, string) (indexer.RSSResult, error) {
	return f.search, f.searchErr
}

// hdbitIndexerFake is the hdbit arm of the route harness: it proves the
// test route dispatches to TestHDBitsIndexer, not the feed Test.
type hdbitIndexerFake struct {
	*indexerFake
	err   error
	calls int
}

func (f *hdbitIndexerFake) TestHDBitsIndexer(context.Context, int64) (IndexerCapability, IndexerStatus, error) {
	f.calls++
	if f.err != nil {
		return IndexerCapability{}, IndexerStatus{State: "failed"}, f.err
	}
	return IndexerCapability{Protocol: "torrent", Representation: "hdbit"}, IndexerStatus{State: "ok"}, nil
}

// ptpIndexerFake is the ptp arm of the route harness: it proves the test
// route dispatches to TestPTPIndexer, not the feed Test.
type ptpIndexerFake struct {
	*indexerFake
	err   error
	calls int
}

func (f *ptpIndexerFake) TestPTPIndexer(context.Context, int64) (IndexerCapability, IndexerStatus, error) {
	f.calls++
	if f.err != nil {
		return IndexerCapability{}, IndexerStatus{State: "failed"}, f.err
	}
	return IndexerCapability{Protocol: "torrent", Representation: "ptp"}, IndexerStatus{State: "ok"}, nil
}

// torrentpotatoIndexerFake is the torrentpotato arm of the route harness: it
// proves the test route dispatches to TestTorrentPotatoIndexer, not the feed
// Test.
type torrentpotatoIndexerFake struct {
	*indexerFake
	err   error
	calls int
}

func (f *torrentpotatoIndexerFake) TestTorrentPotatoIndexer(context.Context, int64) (IndexerCapability, IndexerStatus, error) {
	f.calls++
	if f.err != nil {
		return IndexerCapability{}, IndexerStatus{State: "failed"}, f.err
	}
	return IndexerCapability{Protocol: "torrent", Representation: "torrentpotato"}, IndexerStatus{State: "ok"}, nil
}

func indexerServer(t *testing.T, svc *indexerFake, rights ...string) *httptest.Server {
	t.Helper()
	return indexerServerWith(t, svc, rights...)
}

func indexerServerWith(t *testing.T, svc Service, rights ...string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func doJSON(t *testing.T, method, url string, body any, target any) int {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}
	request, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if target != nil {
		_ = json.NewDecoder(resp.Body).Decode(target)
	}
	return resp.StatusCode
}

// TestIndexerAPI proves the configured-source surface is guarded by
// providers:manage, returns the masked credential and translates the source
// failures to their documented problems.
func TestIndexerAPI(t *testing.T) {
	masked := Indexer{ID: 1, Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", Masked: "••••-key", ConfigRevision: 1}
	fake := &indexerFake{
		list:     []Indexer{masked},
		saved:    masked,
		testCaps: IndexerCapability{Protocol: "usenet", Representation: "newznab", SearchModes: []string{"movie"}},
		settings: IndexerSettings{Fields: []IndexerField{{Name: "key", Label: "Key", Kind: "text", Required: true}, {Name: "name", Label: "Name", Kind: "text", Required: true}}, RSS: IndexerRSS{Minutes: 5, Clamped: 10, Enabled: true, Revision: 1}},
	}
	rights := []string{auth.RightProvidersManage}
	ts := indexerServer(t, fake, rights...)

	var list []Indexer
	if code := getJSON(t, ts.URL+"/api/v1/indexers", &list); code != 200 || len(list) != 1 || list[0].Masked != "••••-key" {
		t.Fatalf("list = %d %+v", code, list)
	}
	if strings.Contains(list[0].Masked, "secret") {
		t.Fatal("the API returned a usable secret")
	}

	var created Indexer
	code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers", IndexerInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APIKey: "secret-key",
		APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60,
	}, &created)
	if code != 201 || fake.input.APIKey != "secret-key" || created.Masked != "••••-key" {
		t.Fatalf("create = %d %+v input=%+v", code, created, fake.input)
	}

	var test IndexerTest
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &test); code != 200 || test.Capabilities.Representation != "newznab" {
		t.Fatalf("test = %d %+v", code, test)
	}

	var settings IndexerSettings
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/settings/indexers", nil, &settings); code != 200 || settings.RSS.Clamped != 10 || len(settings.Fields) != 2 || settings.Fields[0].Name != "key" {
		t.Fatalf("settings = %d %+v", code, settings)
	}

	fake.testErr = indexer.ErrTestFailed
	var problem Problem
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &problem); code != 422 || problem.Code != "indexer_test_failed" {
		t.Fatalf("failed test = %d %+v", code, problem)
	}
	for _, refusal := range []struct {
		err  error
		code string
	}{
		{indexer.ErrProviderAuth, "provider_auth_failed"},
		{indexer.ErrProviderBody, "provider_body_rejected"},
		{indexer.ErrProviderPartial, "provider_caps_incomplete"},
	} {
		fake.testErr = refusal.err
		if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &problem); code != 422 || problem.Code != refusal.code {
			t.Fatalf("refused test = %d %+v, want 422 %s", code, problem, refusal.code)
		}
	}

	fake.previewErr = indexer.ErrPullFailed
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull", IndexerPull{BaseURL: "http://prowlarr.test", APIKey: "k"}, &problem); code != 502 || problem.Code != "indexer_pull_failed" {
		t.Fatalf("pull preview = %d %+v", code, problem)
	}
	fake.applyErr = indexer.ErrPullConflict
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull/apply", IndexerPullApply{
		BaseURL: "http://prowlarr.test", APIKey: "k", PreviewID: strings.Repeat("a", 64),
		Digest: strings.Repeat("a", 64), ManagerRevision: strings.Repeat("b", 64),
		LocalRevision: strings.Repeat("c", 64), SchemaRevision: 1,
		TargetCount: 1, TargetRevision: strings.Repeat("d", 64),
	}, &problem); code != 409 || problem.Code != "pull_conflict" {
		t.Fatalf("pull apply = %d %+v", code, problem)
	}

	fake.saveErr = indexer.ErrInvalidInput
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers", IndexerInput{Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}, &problem); code != 400 || problem.Code != "body_invalid" {
		t.Fatalf("invalid create = %d %+v, want 400 body_invalid", code, problem)
	}
	fake.saveErr = indexer.ErrSourceExists
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers", IndexerInput{Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}, &problem); code != 409 || problem.Code != "indexer_exists" {
		t.Fatalf("duplicate create = %d %+v, want 409 indexer_exists", code, problem)
	}
	fake.saveErr = indexer.ErrRevisionConflict
	if code := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/indexers/1", IndexerInput{Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}, &problem); code != 409 || problem.Code != "revision_conflict" {
		t.Fatalf("stale edit = %d %+v, want 409 revision_conflict", code, problem)
	}
	if code := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/settings/indexers", IndexerSettingsPatch{RSSMinutes: 10, ExpectedRevision: 99}, &problem); code != 409 || problem.Code != "revision_conflict" {
		t.Fatalf("stale settings save = %d %+v, want 409 revision_conflict", code, problem)
	}
	fake.saveErr = indexer.ErrInvalidInput
	if code := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/indexers/1", IndexerInput{Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}, &problem); code != 400 || problem.Code != "body_invalid" {
		t.Fatalf("duplicate name edit = %d %+v, want 400 body_invalid", code, problem)
	}
	fake.saveErr = nil
	var keyless Indexer
	if code := doJSON(t, http.MethodPatch, ts.URL+"/api/v1/indexers/1", IndexerInput{Name: "News", Kind: "newznab", BaseURL: "http://indexer.test", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}, &keyless); code != 200 {
		t.Fatalf("keyless patch = %d %+v, want the edit to reach the revision check", code, keyless)
	}
	fake.testErr = nil
	fake.testStatus = IndexerStatus{State: "failed", Reason: "test_failed", ConfigRevision: 1, Revision: 2}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &test); code != 200 || test.Status.Reason != "test_failed" {
		t.Fatalf("failed test status = %d %+v, want the documented reason", code, test.Status)
	}
	fake.deleteErr = indexer.ErrSourceInUse
	if code := doJSON(t, http.MethodDelete, ts.URL+"/api/v1/indexers/1", nil, &problem); code != 409 || problem.Code != "indexer_in_use" {
		t.Fatalf("used delete = %d %+v, want 409 indexer_in_use", code, problem)
	}
}

func TestIndexerAPIDenied(t *testing.T) {
	fake := &indexerFake{list: []Indexer{{ID: 1, Key: "news", Name: "News"}}}
	ts := indexerServer(t, fake, auth.RightLibraryRead)
	var problem Problem
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/indexers", nil, &problem); code != 403 || problem.Code != "forbidden" {
		t.Fatalf("denied list = %d %+v", code, problem)
	}
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &problem); code != 403 {
		t.Fatalf("denied test = %d", code)
	}
}

func TestIndexerAPIUnknownSource(t *testing.T) {
	fake := &indexerFake{testErr: indexer.ErrSourceNotFound}
	ts := indexerServer(t, fake, auth.RightProvidersManage)
	var problem Problem
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/9/test", nil, &problem); code != 404 || problem.Code != "indexer_not_found" {
		t.Fatalf("unknown source = %d %+v", code, problem)
	}
}

// TestGrabSearch proves the interactive search handler returns the source's
// retained releases without narrowing the canonical value.
func TestGrabSearch(t *testing.T) {
	fake := &indexerFake{search: indexer.RSSResult{State: "complete", Releases: []indexer.Release{{Key: "rel-1", Title: "Dune"}}}}
	h := &handlers{svc: fake}
	out, err := h.searchReleases(t.Context(), &struct{ Body ReleaseSearchInput }{Body: ReleaseSearchInput{IndexerID: 1, Query: "Dune"}})
	if err != nil || out.Body.State != "complete" || len(out.Body.Releases) != 1 || out.Body.Releases[0].Key != "rel-1" {
		t.Fatalf("search = %+v, %v", out, err)
	}
	fake.searchErr = indexer.ErrSourceNotFound
	if _, err := h.searchReleases(t.Context(), &struct{ Body ReleaseSearchInput }{Body: ReleaseSearchInput{IndexerID: 9, Query: "Dune"}}); err == nil {
		t.Fatal("an unknown source search was accepted")
	}

	t.Run("a malformed feed keeps the source unavailable", func(t *testing.T) {
		fake.search = indexer.RSSResult{SearchID: 2, State: "unavailable"}
		fake.searchErr = fmt.Errorf("%w: feed malformed", indexer.ErrTestFailed)
		out, err := h.searchReleases(t.Context(), &struct{ Body ReleaseSearchInput }{Body: ReleaseSearchInput{IndexerID: 1, Query: "Dune"}})
		if err != nil || out.Body.State != "unavailable" || len(out.Body.Releases) != 0 {
			t.Fatalf("malformed feed = %+v, %v", out, err)
		}
	})
	t.Run("an oversized answer keeps the first 500 ranked releases", func(t *testing.T) {
		releases := make([]indexer.Release, 0, 501)
		for i := 1; i <= 501; i++ {
			releases = append(releases, indexer.Release{Key: "rel-" + strconv.Itoa(i)})
		}
		fake.search = indexer.RSSResult{State: "complete", Releases: releases}
		fake.searchErr = nil
		out, err := h.searchReleases(t.Context(), &struct{ Body ReleaseSearchInput }{Body: ReleaseSearchInput{IndexerID: 1, Query: "Dune"}})
		if err != nil || len(out.Body.Releases) != 500 || out.Body.Releases[499].Key != "rel-500" {
			t.Fatalf("501-release search = %d releases, %v", len(out.Body.Releases), err)
		}
	})
}

// TestSearchBudgetIsRefused proves a spent source budget answers the mounted
// search route with the published 429 and its wait, not a 200 "unavailable".
func TestSearchBudgetIsRefused(t *testing.T) {
	fake := &indexerFake{searchErr: &outbound.Error{
		Reason: outbound.ReasonBudgetExhausted,
		Params: map[string]string{"retry_after_s": "3"},
	}}
	ts := indexerServer(t, fake, auth.RightLibraryManage)
	resp, problem := searchRoute(t, ts)
	if resp.StatusCode != http.StatusTooManyRequests || problem.Code != "budget_exhausted" {
		t.Fatalf("search = %d %+v, want 429 budget_exhausted", resp.StatusCode, problem)
	}
	if wait := resp.Header.Get("Retry-After"); wait != "3" {
		t.Fatalf("Retry-After = %q, want 3", wait)
	}
}

// TestSearchQueueFull proves a full search queue answers the mounted route with
// the published 503 queue_full, not a 200 "unavailable".
func TestSearchQueueFull(t *testing.T) {
	fake := &indexerFake{searchErr: &outbound.Error{Reason: outbound.ReasonQueueFull}}
	ts := indexerServer(t, fake, auth.RightLibraryManage)
	resp, problem := searchRoute(t, ts)
	if resp.StatusCode != http.StatusServiceUnavailable || problem.Code != "queue_full" {
		t.Fatalf("search = %d %+v, want 503 queue_full", resp.StatusCode, problem)
	}
}

// TestSearchCapabilityUnsupported proves a declared-unsupported mode answers the
// mounted route as an explicit refusal, not an empty success.
func TestSearchCapabilityUnsupported(t *testing.T) {
	fake := &indexerFake{searchErr: NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")}
	ts := indexerServer(t, fake, auth.RightLibraryManage)
	resp, problem := searchRoute(t, ts)
	if resp.StatusCode != http.StatusUnprocessableEntity || problem.Code != "capability_unsupported" {
		t.Fatalf("search = %d %+v, want 422 capability_unsupported", resp.StatusCode, problem)
	}
}

// TestIndexerCapabilityViewNamesUnsupportedModes proves a declared-unsupported
// mode is explicit in the view and is never listed as available.
func TestIndexerCapabilityViewNamesUnsupportedModes(t *testing.T) {
	view := IndexerCapabilityView(indexer.Capabilities{
		Protocol: "usenet", Representation: "newznab",
		SearchModes: []indexer.Mode{
			{Mode: "text", State: "supported"},
			{Mode: "tv", State: "unknown"},
			{Mode: "audio", State: "unsupported"},
			{Mode: "book", State: "unsupported"},
		},
	})
	if len(view.SearchModes) != 1 || view.SearchModes[0] != "text" {
		t.Fatalf("search modes = %v, want the supported text mode only", view.SearchModes)
	}
	if len(view.UnsupportedModes) != 2 || view.UnsupportedModes[0] != "audio" || view.UnsupportedModes[1] != "book" {
		t.Fatalf("unsupported modes = %v, want audio and book", view.UnsupportedModes)
	}
}

// TestIndexerCapabilityViewTorrentFacts proves advertised torrent categories,
// their anime labels and the supported parameter vocabulary reach the API view
// without inventing a local category catalogue.
func TestIndexerCapabilityViewTorrentFacts(t *testing.T) {
	view := IndexerCapabilityView(indexer.Capabilities{
		Protocol: "torrent", Representation: "torznab",
		Categories:      []int{2000, 5070},
		CategoryNames:   []string{"Movies", "TV/Anime"},
		AnimeCategories: []int{5070},
		SearchModes: []indexer.Mode{
			{Mode: "text", State: "supported", Params: []string{"q"}},
			{Mode: "movie", State: "unsupported", Params: []string{"q", "imdbid"}},
		},
	})
	if view.Protocol != "torrent" || view.Representation != "torznab" {
		t.Fatalf("protocol = %+v", view)
	}
	if len(view.AnimeCategories) != 1 || view.AnimeCategories[0] != 5070 ||
		len(view.CategoryNames) != 2 || view.CategoryNames[1] != "TV/Anime" {
		t.Fatalf("categories = %+v", view)
	}
	if len(view.ModeParams["text"]) != 1 || view.ModeParams["text"][0] != "q" {
		t.Fatalf("text params = %+v", view.ModeParams)
	}
	if _, ok := view.ModeParams["movie"]; ok {
		t.Fatalf("an unsupported mode kept params: %+v", view.ModeParams)
	}
}

// TestBTNFieldSchemaAndProblems proves the schema-driven form offers the btn
// kind with a write-only apiKey, and the BTN refusals map to their typed
// HTTP problems without carrying provider text.
func TestBTNFieldSchemaAndProblems(t *testing.T) {
	var kindOptions []string
	apiKeyKind := ""
	for _, field := range IndexerFieldSchema() {
		switch field.Name {
		case "kind":
			kindOptions = field.Options
		case "apiKey":
			apiKeyKind = field.Kind
		}
	}
	if len(kindOptions) != 7 || kindOptions[2] != "btn" || kindOptions[3] != "filelist" || kindOptions[4] != "hdbit" || kindOptions[5] != "ptp" || kindOptions[6] != "torrentpotato" {
		t.Fatalf("kind options = %v", kindOptions)
	}
	if apiKeyKind != "secret" {
		t.Fatalf("apiKey field kind = %q, want secret", apiKeyKind)
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrBTNQuota:              {http.StatusTooManyRequests, "provider_quota_exceeded"},
		indexer.ErrBTNAuth:               {http.StatusUnprocessableEntity, "provider_auth_failed"},
		indexer.ErrCapabilityUnsupported: {http.StatusUnprocessableEntity, "capability_unsupported"},
	} {
		problem, ok := indexerProblem(err).(*Problem)
		if !ok || problem.Status != want.status || problem.Code != want.code {
			t.Fatalf("problem for %v = %+v, want %d %s", err, indexerProblem(err), want.status, want.code)
		}
	}
}

// TestFileListFieldSchemaAndProblems proves the schema-driven form offers
// the filelist kind with write-only username and passkey fields, and the
// FileList refusals map to their typed HTTP problems.
func TestFileListFieldSchemaAndProblems(t *testing.T) {
	kinds := map[string]string{}
	for _, field := range IndexerFieldSchema() {
		kinds[field.Name] = field.Kind
	}
	if kinds["username"] != "secret" || kinds["passkey"] != "secret" {
		t.Fatalf("filelist credential fields = username %q passkey %q, want both secret", kinds["username"], kinds["passkey"])
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrFileListQuota: {http.StatusTooManyRequests, "provider_quota_exceeded"},
		indexer.ErrFileListAuth:  {http.StatusUnprocessableEntity, "provider_auth_failed"},
	} {
		problem, ok := indexerProblem(err).(*Problem)
		if !ok || problem.Status != want.status || problem.Code != want.code {
			t.Fatalf("problem for %v = %+v, want %d %s", err, indexerProblem(err), want.status, want.code)
		}
	}
}

// TestHDBitsFieldSchemaAndProblems proves the schema-driven form offers
// the hdbit kind with write-only username and passkey fields, and the
// HDBits refusals map to their typed HTTP problems.
func TestHDBitsFieldSchemaAndProblems(t *testing.T) {
	kinds := map[string]string{}
	var kindOptions []string
	for _, field := range IndexerFieldSchema() {
		kinds[field.Name] = field.Kind
		if field.Name == "kind" {
			kindOptions = field.Options
		}
	}
	if len(kindOptions) != 7 || kindOptions[5] != "ptp" || kindOptions[6] != "torrentpotato" {
		t.Fatalf("kind options = %v, want ptp offered", kindOptions)
	}
	if kinds["username"] != "secret" || kinds["passkey"] != "secret" {
		t.Fatalf("hdbit credential fields = username %q passkey %q, want both secret", kinds["username"], kinds["passkey"])
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrHDBitsQuota: {http.StatusTooManyRequests, "provider_quota_exceeded"},
		indexer.ErrHDBitsAuth:  {http.StatusUnprocessableEntity, "provider_auth_failed"},
	} {
		problem, ok := indexerProblem(err).(*Problem)
		if !ok || problem.Status != want.status || problem.Code != want.code {
			t.Fatalf("problem for %v = %+v, want %d %s", err, indexerProblem(err), want.status, want.code)
		}
	}
}

// TestHDBitsTestRoute proves the live test route dispatches to the hdbit
// arm and maps its refusals to their typed problems.
func TestHDBitsTestRoute(t *testing.T) {
	fake := &hdbitIndexerFake{indexerFake: &indexerFake{}}
	ts := indexerServerWith(t, fake, auth.RightProvidersManage)
	var test IndexerTest
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &test); code != 200 || test.Capabilities.Representation != "hdbit" || fake.calls != 1 {
		t.Fatalf("hdbit test = %d %+v calls %d, want 200 hdbit via the hdbit arm", code, test, fake.calls)
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrHDBitsAuth:  {http.StatusUnprocessableEntity, "provider_auth_failed"},
		indexer.ErrHDBitsQuota: {http.StatusTooManyRequests, "provider_quota_exceeded"},
	} {
		fake.err = err
		var problem Problem
		if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &problem); code != want.status || problem.Code != want.code {
			t.Fatalf("refused hdbit test = %d %+v, want %d %s", code, problem, want.status, want.code)
		}
	}
}

// TestPTPTestRoute proves the live test route dispatches to the ptp arm
// and maps its refusals to their typed problems.
func TestPTPTestRoute(t *testing.T) {
	fake := &ptpIndexerFake{indexerFake: &indexerFake{}}
	ts := indexerServerWith(t, fake, auth.RightProvidersManage)
	var test IndexerTest
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &test); code != 200 || test.Capabilities.Representation != "ptp" || fake.calls != 1 {
		t.Fatalf("ptp test = %d %+v calls %d, want 200 ptp via the ptp arm", code, test, fake.calls)
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrPTPAuth:  {http.StatusUnprocessableEntity, "provider_auth_failed"},
		indexer.ErrPTPQuota: {http.StatusTooManyRequests, "provider_quota_exceeded"},
	} {
		fake.err = err
		var problem Problem
		if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &problem); code != want.status || problem.Code != want.code {
			t.Fatalf("refused ptp test = %d %+v, want %d %s", code, problem, want.status, want.code)
		}
	}
}

// TestTorrentPotatoFieldSchemaAndProblems proves the schema-driven form
// offers the torrentpotato kind with its digest-bound sizeUnit options and
// write-only username/passkey fields, and the TorrentPotato refusals map to
// their typed HTTP problems.
func TestTorrentPotatoFieldSchemaAndProblems(t *testing.T) {
	kinds := map[string]string{}
	var unitOptions []string
	for _, field := range IndexerFieldSchema() {
		kinds[field.Name] = field.Kind
		if field.Name == "sizeUnit" {
			unitOptions = field.Options
		}
	}
	if len(unitOptions) != 2 || unitOptions[0] != "binary_mebibytes" || unitOptions[1] != "decimal_megabytes" {
		t.Fatalf("sizeUnit options = %v, want the admitted closed pair", unitOptions)
	}
	if kinds["username"] != "secret" || kinds["passkey"] != "secret" || kinds["sourceContractDigest"] != "text" {
		t.Fatalf("torrentpotato fields = username %q passkey %q digest %q", kinds["username"], kinds["passkey"], kinds["sourceContractDigest"])
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrTorrentPotatoAuth:           {http.StatusUnprocessableEntity, "provider_auth_failed"},
		indexer.ErrTorrentPotatoQuota:          {http.StatusTooManyRequests, "provider_quota_exceeded"},
		indexer.ErrTorrentPotatoProfileUnknown: {http.StatusUnprocessableEntity, "capability_unsupported"},
	} {
		problem, ok := indexerProblem(err).(*Problem)
		if !ok || problem.Status != want.status || problem.Code != want.code {
			t.Fatalf("problem for %v = %+v, want %d %s", err, indexerProblem(err), want.status, want.code)
		}
	}
}

// TestTorrentPotatoTestRoute proves the live test route dispatches to the
// torrentpotato arm and maps its refusals to their typed problems.
func TestTorrentPotatoTestRoute(t *testing.T) {
	fake := &torrentpotatoIndexerFake{indexerFake: &indexerFake{}}
	ts := indexerServerWith(t, fake, auth.RightProvidersManage)
	var test IndexerTest
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &test); code != 200 || test.Capabilities.Representation != "torrentpotato" || fake.calls != 1 {
		t.Fatalf("torrentpotato test = %d %+v calls %d, want 200 torrentpotato via the torrentpotato arm", code, test, fake.calls)
	}
	for err, want := range map[error]struct {
		status int
		code   string
	}{
		indexer.ErrTorrentPotatoAuth:  {http.StatusUnprocessableEntity, "provider_auth_failed"},
		indexer.ErrTorrentPotatoQuota: {http.StatusTooManyRequests, "provider_quota_exceeded"},
	} {
		fake.err = err
		var problem Problem
		if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/1/test", nil, &problem); code != want.status || problem.Code != want.code {
			t.Fatalf("refused torrentpotato test = %d %+v, want %d %s", code, problem, want.status, want.code)
		}
	}
}

func searchRoute(t *testing.T, ts *httptest.Server) (*http.Response, Problem) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/releases/search", strings.NewReader(`{"indexerId":1,"query":"Dune"}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	var problem Problem
	_ = json.NewDecoder(resp.Body).Decode(&problem)
	return resp, problem
}
