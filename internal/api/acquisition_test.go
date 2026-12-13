package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type acquisitionFake struct {
	fakeService
	scope   library.AcquisitionScope
	err     error
	custody string
}

func (f *acquisitionFake) Acquisition(context.Context, string, string) (library.AcquisitionScope, error) {
	return f.scope, f.err
}
func (f *acquisitionFake) Admit(context.Context, int64, int64, int64, string, string) error {
	return f.err
}
func (f *acquisitionFake) Custody(_ context.Context, _, _ int64, _, _, state string) error {
	f.custody = state
	return f.err
}

func TestAcquisition(t *testing.T) {
	fake := &acquisitionFake{scope: library.AcquisitionScope{ID: 3, ClientID: "cinema", ReleaseKey: "rel-1", Slots: []library.SlotID{1, 2}}}
	h := &handlers{svc: fake}
	out, err := h.acquisitionScope(t.Context(), &struct{ Body AcquisitionInput }{Body: AcquisitionInput{ClientID: "cinema", ReleaseKey: "rel-1"}})
	if err != nil || out.Body.ID != 3 || len(out.Body.Slots) != 2 || out.Body.Slots[1] != 2 {
		t.Fatalf("acquisition = %+v, %v", out, err)
	}

	fake.err = library.ErrNotFound
	_, err = h.acquisitionScope(t.Context(), &struct{ Body AcquisitionInput }{Body: AcquisitionInput{ClientID: "cinema", ReleaseKey: "gone"}})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "acquisition_not_found" {
		t.Fatalf("missing = %v", err)
	}
}

func TestMemberAdmission(t *testing.T) {
	fake := &acquisitionFake{}
	h := &handlers{svc: fake}
	in := AdmissionInput{SelectedWorkID: 7, SlotID: 1, ObservationID: 2, Decision: "admitted"}
	if _, err := h.admitMember(t.Context(), &struct{ Body AdmissionInput }{Body: in}); err != nil {
		t.Fatal(err)
	}
	fake.err = grab.ErrMemberNotFound
	_, err := h.admitMember(t.Context(), &struct{ Body AdmissionInput }{Body: in})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "member_not_found" {
		t.Fatalf("missing member = %v", err)
	}
	fake.err = grab.ErrInvalidRequest
	_, err = h.admitMember(t.Context(), &struct{ Body AdmissionInput }{Body: in})
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid = %v", err)
	}
	fake.err = nil
	if _, err := h.custodyMember(t.Context(), &struct{ Body CustodyInput }{Body: CustodyInput{SelectedWorkID: 7, SlotID: 1, State: "imported"}}); err != nil {
		t.Fatal(err)
	}
	if fake.custody != "imported" {
		t.Fatalf("custody = %q", fake.custody)
	}
	fake.err = grab.ErrMemberNotFound
	_, err = h.custodyMember(t.Context(), &struct{ Body CustodyInput }{Body: CustodyInput{SelectedWorkID: 7, SlotID: 99, State: "held"}})
	if !errors.As(err, &problem) || problem.Status != http.StatusNotFound || problem.Code != "member_not_found" {
		t.Fatalf("missing custody member = %v", err)
	}
}

// composedIndexers is the API-side adapter over the real configured source
// owner. It maps the documented views exactly as the production composition
// does, so the HTTP test reads the same rows and schema.
type composedIndexers struct {
	fakeService
	source *indexer.Source
}

func (c composedIndexers) ListIndexers(ctx context.Context) ([]Indexer, error) {
	list, err := c.source.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Indexer, 0, len(list))
	for _, item := range list {
		out = append(out, IndexerView(item))
	}
	return out, nil
}

func (c composedIndexers) SaveIndexer(ctx context.Context, in IndexerInput, id int64) (Indexer, error) {
	saved, err := c.source.Save(ctx, indexer.SaveInput{
		ID: indexer.SourceID(id), Key: in.Key, Name: in.Name, Kind: in.Kind, BaseURL: in.BaseURL,
		APIPath: in.APIPath, APIKey: in.APIKey, Enabled: in.Enabled,
		APILimit: in.APILimit, APIWindowSeconds: in.APIWindowSeconds,
		GrabLimit: in.GrabLimit, GrabWindowSeconds: in.GrabWindowSeconds, ExpectedRevision: in.ExpectedRevision,
	})
	if err != nil {
		return Indexer{}, err
	}
	return IndexerView(saved), nil
}

func (c composedIndexers) DeleteIndexer(ctx context.Context, id int64) error {
	return c.source.Delete(ctx, indexer.SourceID(id))
}

func (c composedIndexers) TestIndexer(ctx context.Context, id int64) (IndexerCapability, IndexerStatus, error) {
	caps, status, err := c.source.Test(ctx, indexer.SourceID(id))
	if err != nil {
		return IndexerCapability{}, IndexerStatus{}, err
	}
	return IndexerCapabilityView(caps), IndexerStatusView(status), nil
}

func (c composedIndexers) SearchIndexer(ctx context.Context, id int64, query string) (indexer.RSSResult, error) {
	return c.source.Search(ctx, indexer.SourceID(id), query)
}

func (c composedIndexers) PreviewIndexerPull(ctx context.Context, in IndexerPull) (IndexerPullPreview, error) {
	preview, err := c.source.PullPreview(ctx, indexer.PullPreviewInput{BaseURL: in.BaseURL, APIKey: in.APIKey, Cursor: in.Cursor})
	if err != nil {
		return IndexerPullPreview{}, err
	}
	return IndexerPullPreviewView(preview), nil
}

func (c composedIndexers) ApplyIndexerPull(ctx context.Context, in IndexerPullApply) (IndexerPullApplyResult, error) {
	applied, err := c.source.PullApply(ctx, indexer.PullApplyInput{
		BaseURL: in.BaseURL, APIKey: in.APIKey, PreviewID: in.PreviewID, Digest: in.Digest,
		ManagerRevision: in.ManagerRevision, LocalRevision: in.LocalRevision, SchemaRevision: in.SchemaRevision,
		TargetCount: in.TargetCount, TargetRevision: in.TargetRevision,
	})
	if err != nil {
		return IndexerPullApplyResult{}, err
	}
	return IndexerPullApplyView(applied), nil
}

func (c composedIndexers) IndexerSettings(ctx context.Context) (IndexerSettings, error) {
	setting, err := c.source.Settings(ctx)
	if err != nil {
		return IndexerSettings{}, err
	}
	return IndexerSettingsOf(setting), nil
}

func (c composedIndexers) SaveIndexerSettings(ctx context.Context, minutes, expected int64) (IndexerSettings, error) {
	setting, err := c.source.SaveSettings(ctx, int(minutes), expected)
	if err != nil {
		return IndexerSettings{}, err
	}
	return IndexerSettingsOf(setting), nil
}

const m06Caps = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="0.1" title="Neutral Newznab"/>
  <limits max="60" default="25"/>
  <searching>
    <search available="yes" supportedParams="q"/>
    <movie-search available="yes" supportedParams="q,imdbid"/>
    <audio-search available="no"/>
  </searching>
  <categories><category id="2000" name="Movies"/><category id="5070" name="Anime"/></categories>
</caps>`

const m06Feed = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<title>Neutral Newznab</title>
<item><title>M06.Movie.2024.1080p</title><link>https://peer.test/get/9</link><guid>m06-9</guid>
<enclosure url="https://peer.test/get/9" length="1183105773" type="application/x-nzb"/>
<newznab:attr name="size" value="1183105773"/><newznab:attr name="tmdbid" value="603"/></item>
</channel></rss>`

func m06HTTPServer(t *testing.T, rights ...string) (*httptest.Server, *composedIndexers) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), dir+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	svc := &composedIndexers{source: source}
	mux := http.NewServeMux()
	New(mux, svc)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights})))
	}))
	t.Cleanup(ts.Close)
	return ts, svc
}

// m06Queries is the provider request shape the HTTP test last observed.
type m06Queries struct {
	mu     sync.Mutex
	values []map[string][]string
}

func (q *m06Queries) record(r *http.Request) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.values = append(q.values, r.URL.Query())
}

func (q *m06Queries) last() map[string][]string {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.values) == 0 {
		return nil
	}
	return q.values[len(q.values)-1]
}

func m06Provider(t *testing.T) (*httptest.Server, *atomic.Int64, *atomic.Int64, *m06Queries) {
	t.Helper()
	var capsCalls, searchCalls atomic.Int64
	queries := &m06Queries{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.record(r)
		if r.URL.Query().Get("t") == "caps" {
			capsCalls.Add(1)
			_, _ = fmt.Fprint(w, m06Caps)
			return
		}
		searchCalls.Add(1)
		_, _ = fmt.Fprint(w, m06Feed)
	}))
	t.Cleanup(provider.Close)
	return provider, &capsCalls, &searchCalls, queries
}

func m06Body(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestM06IndexerHTTP proves the authorized HTTP surface saves a real Newznab
// source, runs its caps Test and query through the configured owner, and that a
// distinct actor without the right learns nothing.
func TestM06IndexerHTTP(t *testing.T) {
	provider, capsCalls, searchCalls, queries := m06Provider(t)
	ts, _ := m06HTTPServer(t, auth.RightProvidersManage, auth.RightLibraryManage)

	create := IndexerInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	create.BaseURL = provider.URL
	createBody, err := json.Marshal(create)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/api/v1/indexers", "application/json", strings.NewReader(string(createBody)))
	if err != nil {
		t.Fatal(err)
	}
	createdBody := m06Body(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, createdBody)
	}
	if strings.Contains(createdBody, "secret-key") {
		t.Fatalf("create response leaked the key: %s", createdBody)
	}
	var created Indexer
	if err := jsonDecode(createdBody, &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == 0 || created.Masked != "••••-key" || created.ConfigRevision != 1 {
		t.Fatalf("created = %+v", created)
	}
	_ = create

	testResp, err := http.Post(fmt.Sprintf("%s/api/v1/indexers/%d/test", ts.URL, created.ID), "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	testBody := m06Body(t, testResp)
	if testResp.StatusCode != http.StatusOK {
		t.Fatalf("test = %d %s", testResp.StatusCode, testBody)
	}
	var tested IndexerTest
	if err := jsonDecode(testBody, &tested); err != nil {
		t.Fatal(err)
	}
	if tested.Capabilities.Version != "0.1" || tested.Capabilities.PageLimit == nil || *tested.Capabilities.PageLimit != 60 ||
		tested.Capabilities.PageDefault == nil || *tested.Capabilities.PageDefault != 25 {
		t.Fatalf("capabilities = %+v", tested.Capabilities)
	}
	if len(tested.Capabilities.Categories) != 2 || tested.Capabilities.Categories[1] != 5070 {
		t.Fatalf("categories = %v", tested.Capabilities.Categories)
	}
	if len(tested.Capabilities.SearchModes) != 2 || tested.Capabilities.SearchModes[0] != "text" || tested.Capabilities.SearchModes[1] != "movie" {
		t.Fatalf("modes = %v", tested.Capabilities.SearchModes)
	}
	if capsCalls.Load() != 1 {
		t.Fatalf("caps calls = %d", capsCalls.Load())
	}
	if strings.Contains(testBody, "secret-key") {
		t.Fatalf("test response leaked the key: %s", testBody)
	}

	enable := fmt.Sprintf(`{"key":"news","name":"News","kind":"newznab","baseUrl":"%s","apiPath":"/api",
		"enabled":true,"apiLimit":10,"apiWindowSeconds":60,"grabLimit":5,"grabWindowSeconds":60,"expectedRevision":1}`, provider.URL)
	patch, err := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/api/v1/indexers/%d", ts.URL, created.ID), strings.NewReader(enable))
	if err != nil {
		t.Fatal(err)
	}
	patch.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patch)
	if err != nil {
		t.Fatal(err)
	}
	if body := m06Body(t, patchResp); patchResp.StatusCode != http.StatusOK || strings.Contains(body, "secret-key") {
		t.Fatalf("enable = %d %s", patchResp.StatusCode, body)
	}

	search, err := http.Post(ts.URL+"/api/v1/releases/search", "application/json",
		strings.NewReader(fmt.Sprintf(`{"indexerId":%d,"query":"movie"}`, created.ID)))
	if err != nil {
		t.Fatal(err)
	}
	searchBody := m06Body(t, search)
	if search.StatusCode != http.StatusOK {
		t.Fatalf("search = %d %s", search.StatusCode, searchBody)
	}
	if !strings.Contains(searchBody, "M06.Movie.2024.1080p") || strings.Contains(searchBody, "secret-key") {
		t.Fatalf("search body = %s", searchBody)
	}
	if searchCalls.Load() != 1 {
		t.Fatalf("search calls = %d", searchCalls.Load())
	}
	query := queries.last()
	for name, want := range map[string]string{"t": "search", "q": "movie", "extended": "1", "apikey": "secret-key"} {
		if values, ok := query[name]; !ok || len(values) == 0 || values[0] != want {
			t.Fatalf("provider query %q = %v, want %q (all %v)", name, values, want, query)
		}
	}
	if values, ok := query["limit"]; ok {
		t.Fatalf("search carried limit = %v", values)
	}

	// The same rows are live to a permitted actor and absent to a denied one.
	listResp, err := http.Get(ts.URL + "/api/v1/indexers")
	if err != nil {
		t.Fatal(err)
	}
	listBody := m06Body(t, listResp)
	if listResp.StatusCode != http.StatusOK || !strings.Contains(listBody, `"key":"news"`) || strings.Contains(listBody, "secret-key") {
		t.Fatalf("list = %d %s", listResp.StatusCode, listBody)
	}

	denied, _ := m06HTTPServer(t, auth.RightLibraryRead)
	deniedList, err := http.Get(denied.URL + "/api/v1/indexers")
	if err != nil {
		t.Fatal(err)
	}
	deniedBody := m06Body(t, deniedList)
	if deniedList.StatusCode != http.StatusForbidden || strings.Contains(deniedBody, "News") {
		t.Fatalf("denied list = %d %s", deniedList.StatusCode, deniedBody)
	}
	testDenied, err := http.Post(denied.URL+fmt.Sprintf("/api/v1/indexers/%d/test", created.ID), "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	if body := m06Body(t, testDenied); testDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("denied test = %d %s", testDenied.StatusCode, body)
	}
}

// TestM06IndexerSettingsHTTP proves the generated settings schema is rendered
// from the backend inventory and the RSS compare-and-swap refuses a stale edit.
func TestM06IndexerSettingsHTTP(t *testing.T) {
	ts, _ := m06HTTPServer(t, auth.RightProvidersManage)
	resp, err := http.Get(ts.URL + "/api/v1/settings/indexers")
	if err != nil {
		t.Fatal(err)
	}
	body := m06Body(t, resp)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("settings = %d %s", resp.StatusCode, body)
	}
	var settings IndexerSettings
	if err := jsonDecode(body, &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Fields) != 15 {
		t.Fatalf("fields = %+v", settings.Fields)
	}
	names := make(map[string]IndexerField, len(settings.Fields))
	for _, field := range settings.Fields {
		names[field.Name] = field
	}
	if names["apiKey"].Kind != "secret" || names["baseUrl"].Kind != "text" || names["apiLimit"].Kind != "number" {
		t.Fatalf("field inventory = %+v", settings.Fields)
	}
	if len(names["kind"].Options) != 7 || names["kind"].Options[0] != "newznab" || names["kind"].Options[1] != "torznab" || names["kind"].Options[2] != "btn" || names["kind"].Options[3] != "filelist" || names["kind"].Options[4] != "hdbit" || names["kind"].Options[5] != "ptp" || names["kind"].Options[6] != "torrentpotato" {
		t.Fatalf("kind options = %+v", names["kind"].Options)
	}
	if names["username"].Kind != "secret" || names["passkey"].Kind != "secret" {
		t.Fatalf("filelist credential fields = %+v", settings.Fields)
	}
	if len(names["sizeUnit"].Options) != 1 || names["sizeUnit"].Options[0] != "binary_mebibytes" || names["sourceContractDigest"].Kind != "text" {
		t.Fatalf("torrentpotato profile fields = %+v", settings.Fields)
	}
	if settings.RSS.Minutes != 30 || settings.RSS.Clamped != 30 || !settings.RSS.Enabled || settings.RSS.Revision != 1 {
		t.Fatalf("rss = %+v", settings.RSS)
	}

	save := func(minutes, revision int) (*http.Response, string) {
		request, err := http.NewRequest(http.MethodPatch, ts.URL+"/api/v1/settings/indexers",
			strings.NewReader(fmt.Sprintf(`{"rssMinutes":%d,"expectedRevision":%d}`, minutes, revision)))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		return response, m06Body(t, response)
	}
	saved, savedBody := save(5, 1)
	if saved.StatusCode != http.StatusOK || !strings.Contains(savedBody, `"clamped":10`) {
		t.Fatalf("save = %d %s", saved.StatusCode, savedBody)
	}
	stale, staleBody := save(6, 1)
	if stale.StatusCode != http.StatusConflict || !strings.Contains(staleBody, "revision_conflict") {
		t.Fatalf("stale save = %d %s", stale.StatusCode, staleBody)
	}
	denied, _ := m06HTTPServer(t, auth.RightLibraryRead)
	deniedResp, err := http.Get(denied.URL + "/api/v1/settings/indexers")
	if err != nil {
		t.Fatal(err)
	}
	if got := m06Body(t, deniedResp); deniedResp.StatusCode != http.StatusForbidden {
		t.Fatalf("denied settings = %d %s", deniedResp.StatusCode, got)
	}
}

func jsonDecode(body string, target any) error {
	return json.Unmarshal([]byte(body), target)
}

const m06TorznabCaps = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="2.0" title="Neutral Torznab"/>
  <limits max="100" default="50"/>
  <searching><search available="yes" supportedParams="q"/><movie-search available="no"/></searching>
  <categories><category id="2000" name="Movies"/><category id="5070" name="TV/Anime"/></categories>
</caps>`

const m06TorznabFeed = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>
<title>Neutral Torznab</title>
<item><title>M06.Torrent.2024.1080p</title><link>https://peer.test/get/10.torrent</link><guid>m06-10</guid>
<enclosure url="https://peer.test/get/10.torrent" length="1183105773" type="application/x-bittorrent"/>
<torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/>
<torznab:attr name="seeders" value="7"/><torznab:attr name="peers" value="7"/>
<torznab:attr name="category" value="5070"/><torznab:attr name="minimumratio" value="1.5"/>
<torznab:attr name="minimumseedtime" value="3600"/></item>
<item><title>M06.Torrent.Unknown</title><link>https://peer.test/get/11.torrent</link><guid>m06-11</guid>
<enclosure url="https://peer.test/get/11.torrent" length="1000" type="application/x-bittorrent"/></item>
</channel></rss>`

// TestM06TorznabHTTP proves the mounted settings and query route carry the
// same Torznab caps and torrent release facts the source recorded: advertised
// anime category, mode parameters, hash, exact ratio and wire seconds, with a
// missing item staying unknown.
func TestM06TorznabHTTP(t *testing.T) {
	queries := &m06Queries{}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.record(r)
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, m06TorznabCaps)
			return
		}
		_, _ = fmt.Fprint(w, m06TorznabFeed)
	}))
	defer provider.Close()
	ts, _ := m06HTTPServer(t, auth.RightProvidersManage, auth.RightLibraryManage)

	create := IndexerInput{
		Key: "torrents", Name: "Torrents", Kind: "torznab", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	createdBody, err := json.Marshal(create)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Post(ts.URL+"/api/v1/indexers", "application/json", strings.NewReader(string(createdBody)))
	if err != nil {
		t.Fatal(err)
	}
	body := m06Body(t, resp)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %s", resp.StatusCode, body)
	}
	var created Indexer
	if err := jsonDecode(body, &created); err != nil {
		t.Fatal(err)
	}

	testResp, err := http.Post(fmt.Sprintf("%s/api/v1/indexers/%d/test", ts.URL, created.ID), "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	testBody := m06Body(t, testResp)
	if testResp.StatusCode != http.StatusOK {
		t.Fatalf("test = %d %s", testResp.StatusCode, testBody)
	}
	var tested IndexerTest
	if err := jsonDecode(testBody, &tested); err != nil {
		t.Fatal(err)
	}
	if tested.Capabilities.Protocol != "torrent" || tested.Capabilities.Representation != "torznab" {
		t.Fatalf("capabilities = %+v", tested.Capabilities)
	}
	if len(tested.Capabilities.AnimeCategories) != 1 || tested.Capabilities.AnimeCategories[0] != 5070 {
		t.Fatalf("anime categories = %+v", tested.Capabilities)
	}
	if len(tested.Capabilities.ModeParams["text"]) != 1 || tested.Capabilities.ModeParams["text"][0] != "q" {
		t.Fatalf("mode params = %+v", tested.Capabilities.ModeParams)
	}
	if len(tested.Capabilities.CategoryNames) != 2 || tested.Capabilities.CategoryNames[1] != "TV/Anime" {
		t.Fatalf("category names = %+v", tested.Capabilities.CategoryNames)
	}

	enable := fmt.Sprintf(`{"key":"torrents","name":"Torrents","kind":"torznab","baseUrl":"%s","apiPath":"/api",
		"enabled":true,"apiLimit":10,"apiWindowSeconds":60,"grabLimit":5,"grabWindowSeconds":60,"expectedRevision":1}`, provider.URL)
	patch, err := http.NewRequest(http.MethodPatch, fmt.Sprintf("%s/api/v1/indexers/%d", ts.URL, created.ID), strings.NewReader(enable))
	if err != nil {
		t.Fatal(err)
	}
	patch.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patch)
	if err != nil {
		t.Fatal(err)
	}
	if body := m06Body(t, patchResp); patchResp.StatusCode != http.StatusOK {
		t.Fatalf("enable = %d %s", patchResp.StatusCode, body)
	}

	search, err := http.Post(ts.URL+"/api/v1/releases/search", "application/json",
		strings.NewReader(fmt.Sprintf(`{"indexerId":%d,"query":"torrent"}`, created.ID)))
	if err != nil {
		t.Fatal(err)
	}
	searchBody := m06Body(t, search)
	if search.StatusCode != http.StatusOK {
		t.Fatalf("search = %d %s", search.StatusCode, searchBody)
	}
	for _, want := range []string{
		`"protocol":"torrent"`,
		`"hash":{"state":"known","value":"0123456789abcdef0123456789abcdef01234567"`,
		`"minimumRatioMilli":{"state":"known","value":1500`,
		`"minimumSeedTimeSeconds":{"state":"known","value":3600`,
		`"seeders":{"state":"known","value":7`,
		`"categories":[5070]`,
	} {
		if !strings.Contains(searchBody, want) {
			t.Fatalf("search body lacks %s: %s", want, searchBody)
		}
	}
	if strings.Contains(searchBody, `"usenet"`) {
		t.Fatalf("torrent result inherited usenet semantics: %s", searchBody)
	}
	var result struct {
		Releases []indexer.Release `json:"releases"`
	}
	if err := jsonDecode(searchBody, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Releases) != 2 || result.Releases[1].Torrent == nil ||
		result.Releases[1].Torrent.Hash.State != indexer.FactUnknown ||
		result.Releases[1].Seeders.State != indexer.FactUnknown {
		t.Fatalf("unknown release = %+v", result.Releases)
	}
	if got := queries.last()["t"]; len(got) == 0 || got[0] != "search" {
		t.Fatalf("provider query = %v, want t=search", queries.last())
	}
}

// m06PullManager is a neutral recorded manager answer the test may mutate
// between a reviewed preview and its apply.
type m06PullManager struct {
	mu    sync.Mutex
	rows  []map[string]any
	calls atomic.Int64
}

func (m *m06PullManager) set(rows []map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows = rows
}

func (m *m06PullManager) serve(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/indexer" || r.Header.Get("X-Api-Key") != "manager-key" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		m.calls.Add(1)
		m.mu.Lock()
		defer m.mu.Unlock()
		_ = json.NewEncoder(w).Encode(m.rows)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func m06PullRow(name, implementation, baseURL, apiPath, apiKey string) map[string]any {
	return map[string]any{
		"name": name, "implementation": implementation,
		"fields": []map[string]any{
			{"name": "baseUrl", "value": baseURL},
			{"name": "apiPath", "value": apiPath},
			{"name": "apiKey", "value": apiKey},
		},
	}
}

// TestM06PullHTTP proves the authorized HTTP surface previews a real manager
// answer, applies that same reviewed request through the configured writer,
// converges a replay, and reports a changed manager answer as a conflict.
func TestM06PullHTTP(t *testing.T) {
	manager := &m06PullManager{}
	manager.set([]map[string]any{
		m06PullRow("Neutral A", "Newznab", "http://a.test", "/api/v2", "manager-key-2"),
		m06PullRow("Neutral New", "Torznab", "http://new.test", "/api", "new-secret-9"),
	})
	srv := manager.serve(t)
	ts, _ := m06HTTPServer(t, auth.RightProvidersManage)

	create := IndexerInput{
		Key: "neutral-a", Name: "Neutral A", Kind: "newznab", BaseURL: "http://a.test",
		APIPath: "/api", APIKey: "original-key", APILimit: 10, APIWindowSeconds: 60,
		GrabLimit: 7, GrabWindowSeconds: 120,
	}
	var existing Indexer
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers", create, &existing); code != http.StatusCreated || existing.ID == 0 {
		t.Fatalf("create = %d %+v", code, existing)
	}

	var preview IndexerPullPreview
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull", IndexerPull{
		BaseURL: srv.URL, APIKey: "manager-key",
	}, &preview); code != http.StatusOK {
		t.Fatalf("preview = %d %+v", code, preview)
	}
	if calls := manager.calls.Load(); calls != 1 {
		t.Fatalf("preview manager GETs = %d, want 1", calls)
	}
	if preview.ID == "" || preview.ID != preview.Digest || preview.Total != len(preview.Changes) || preview.Total == 0 || preview.Actionable == 0 {
		t.Fatalf("preview = %+v", preview)
	}
	body := fmt.Sprintf("%+v", preview)
	for _, secret := range []string{"original-key", "manager-key", "manager-key-2", "new-secret-9"} {
		if strings.Contains(body, secret) {
			t.Fatalf("preview leaked %q: %s", secret, body)
		}
	}
	var sawPath, sawNew bool
	for _, change := range preview.Changes {
		switch {
		case change.SourceName == "Neutral A" && change.Field == "apiPath" && change.Action == "set":
			sawPath = true
		case change.SourceName == "Neutral New" && change.Field == "apiKey" && change.Action == "add":
			sawNew = true
		}
	}
	if !sawPath || !sawNew {
		t.Fatalf("preview changes = %+v", preview.Changes)
	}

	apply := IndexerPullApply{
		BaseURL: srv.URL, APIKey: "manager-key", PreviewID: preview.ID, Digest: preview.Digest,
		ManagerRevision: preview.ManagerRevision, LocalRevision: preview.LocalRevision,
		SchemaRevision: preview.SchemaRevision, TargetCount: preview.TargetCount,
		TargetRevision: preview.TargetRevision,
	}
	var applied IndexerPullApplyResult
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull/apply", apply, &applied); code != http.StatusOK {
		t.Fatalf("apply = %d %+v", code, applied)
	}
	if applied.Applied != 2 || applied.Unchanged != 0 || len(applied.Sources) != 2 {
		t.Fatalf("apply = %+v", applied)
	}
	if calls := manager.calls.Load(); calls != 2 {
		t.Fatalf("apply manager GETs = %d, want exactly one more", calls)
	}
	var list []Indexer
	if code := doJSON(t, http.MethodGet, ts.URL+"/api/v1/indexers", nil, &list); code != http.StatusOK || len(list) != 2 {
		t.Fatalf("list = %d %+v", code, list)
	}
	for _, item := range list {
		switch item.Name {
		case "Neutral A":
			if item.APIPath != "/api/v2" || item.APILimit != 10 || item.GrabWindowSeconds != 120 {
				t.Fatalf("updated A = %+v", item)
			}
		case "Neutral New":
			if item.Kind != "torznab" || item.Enabled {
				t.Fatalf("created New = %+v", item)
			}
		}
	}
	if body := fmt.Sprintf("%+v", list); strings.Contains(body, "manager-key") || strings.Contains(body, "new-secret-9") {
		t.Fatalf("list leaked a secret: %s", body)
	}

	// The exact reviewed request after a lost response converges without a write.
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull/apply", apply, &applied); code != http.StatusOK {
		t.Fatalf("converged apply = %d %+v", code, applied)
	}
	if applied.Applied != 0 || applied.Unchanged != 2 {
		t.Fatalf("converged apply = %+v", applied)
	}
	if calls := manager.calls.Load(); calls != 3 {
		t.Fatalf("converged apply manager GETs = %d, want exactly one more", calls)
	}
	var settled IndexerPullPreview
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull", IndexerPull{
		BaseURL: srv.URL, APIKey: "manager-key",
	}, &settled); code != http.StatusOK {
		t.Fatalf("settled preview = %d %+v", code, settled)
	}
	if settled.Total == 0 || settled.Actionable != 0 {
		t.Fatalf("settled preview = total %d actionable %d, want retained rows and nothing to apply", settled.Total, settled.Actionable)
	}

	// A manager answer that changed after review is a visible conflict; the
	// caller previews again instead of a corrective push.
	manager.set([]map[string]any{
		m06PullRow("Neutral A", "Newznab", "http://a.test", "/api/v3", "manager-key-2"),
		m06PullRow("Neutral New", "Torznab", "http://new.test", "/api", "new-secret-9"),
	})
	var conflict Problem
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull/apply", apply, &conflict); code != http.StatusConflict || conflict.Code != "pull_conflict" {
		t.Fatalf("changed manager apply = %d %+v", code, conflict)
	}
	if calls := manager.calls.Load(); calls != 5 {
		t.Fatalf("conflict apply manager GETs = %d, want exactly one more", calls)
	}

	// A malformed reviewed identity is refused before any manager read.
	mismatch := apply
	mismatch.PreviewID = strings.Repeat("d", 64)
	var invalid Problem
	if code := doJSON(t, http.MethodPost, ts.URL+"/api/v1/indexers/pull/apply", mismatch, &invalid); code != http.StatusBadRequest || invalid.Code != "body_invalid" {
		t.Fatalf("mismatched preview identity = %d %+v", code, invalid)
	}
	if calls := manager.calls.Load(); calls != 5 {
		t.Fatalf("mismatched identity manager GETs = %d, want no read", calls)
	}

	// A distinct actor without providers:manage reads no manager surface.
	denied, _ := m06HTTPServer(t, auth.RightLibraryRead)
	var deniedProblem Problem
	if code := doJSON(t, http.MethodPost, denied.URL+"/api/v1/indexers/pull", IndexerPull{
		BaseURL: srv.URL, APIKey: "manager-key",
	}, &deniedProblem); code != http.StatusForbidden {
		t.Fatalf("denied preview = %d %+v", code, deniedProblem)
	}
	if code := doJSON(t, http.MethodPost, denied.URL+"/api/v1/indexers/pull/apply", apply, &deniedProblem); code != http.StatusForbidden {
		t.Fatalf("denied apply = %d %+v", code, deniedProblem)
	}
	if calls := manager.calls.Load(); calls != 5 {
		t.Fatalf("denied requests reached the manager: %d GETs", calls)
	}
}

// TestAcquisitionContract proves the SABnzbd arm reaches the HTTP contract:
// its schema inventory (masked apiKey, category, nullable removal flags) is
// served for kind=sabnzbd and a create saves that kind without echoing the
// credential.
func TestAcquisitionContract(t *testing.T) {
	t.Run("sabnzbd", func(t *testing.T) {
		digest := strings.Repeat("a", 64)
		svc := &clientFake{
			schema: ClientSchema{ID: "sabnzbd.sabnzbd", Revision: 1, Digest: digest, Implementation: "sabnzbd", Version: "4.4.1", APIVersion: "2",
				Fields: []ClientField{
					{Field: "apiKey", Type: "text", Required: true, Masked: true},
					{Field: "category", Type: "text"},
					{Field: "removeCompletedDownloads", Type: "boolean", Nullable: true},
					{Field: "removeFailedDownloads", Type: "boolean", Nullable: true},
				}},
			view: ClientView{
				ID: "usenet", Revision: 1, Kind: "sabnzbd", Name: "Usenet", Enabled: true,
				Protocol: "usenet", Priority: 5, Implementation: "sabnzbd", Version: "4.4.1", APIVersion: "2",
				OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 8080, Category: "tv",
				Credentials: []string{"apiKey"},
			},
		}
		mux := http.NewServeMux()
		New(mux, svc)
		manage := []string{auth.RightProvidersManage}

		w := settingsRequest(t, mux, "GET", "/settings/clients/schema?kind=sabnzbd", "", manage, "cookie")
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, `"id":"sabnzbd.sabnzbd"`) ||
			!strings.Contains(body, `"field":"apiKey"`) || !strings.Contains(body, `"masked":true`) ||
			!strings.Contains(body, `"field":"category"`) {
			t.Fatalf("sabnzbd schema = %d %s", w.Code, body)
		}

		const key = "sab-secret-key"
		create := `{"clientId":"usenet","requestId":"` + strings.Repeat("d", 32) + `","kind":"sabnzbd","implementation":"sabnzbd","version":"4.4.1","apiVersion":"2","schemaRevision":1,"schemaDigest":"` + digest + `","fields":["name","originScheme","originHost","originPort","category"],"values":{"name":"Usenet","originScheme":"https","originHost":"127.0.0.1","originPort":8080,"category":"tv"},"secrets":[{"field":"apiKey","action":"replace","value":"` + key + `"}]}`
		w = settingsRequest(t, mux, "POST", "/settings/clients", create, manage, "cookie")
		if w.Code != http.StatusCreated {
			t.Fatalf("sabnzbd create = %d %s", w.Code, w.Body.String())
		}
		if svc.save.Kind != client.ClientSABnzbd || svc.save.Implementation != "sabnzbd" || svc.save.Version != "4.4.1" {
			t.Fatalf("saved kind = %s/%s/%s, want sabnzbd arm", svc.save.Kind, svc.save.Implementation, svc.save.Version)
		}
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("sabnzbd create echoed the api key")
		}
	})

	t.Run("decypharr-sab", func(t *testing.T) {
		digest := strings.Repeat("e", 64)
		svc := &clientFake{
			schema: ClientSchema{ID: "sabnzbd.decypharr_sab", Revision: 1, Digest: digest, Implementation: "decypharr_sab", Version: "2.7", APIVersion: "4.5.0",
				Fields: []ClientField{
					{Field: "apiKey", Type: "text", Required: true, Masked: true},
					{Field: "category", Type: "text"},
				}},
			view: ClientView{
				ID: "bridge-sab", Revision: 1, Kind: "sabnzbd", Name: "Bridge SAB", Enabled: true,
				Protocol: "usenet", Priority: 5, Implementation: "decypharr_sab", Version: "2.7", APIVersion: "4.5.0",
				OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 8080, Category: "tv",
				Credentials: []string{"apiKey"},
			},
		}
		mux := http.NewServeMux()
		New(mux, svc)
		manage := []string{auth.RightProvidersManage}

		w := settingsRequest(t, mux, "GET", "/settings/clients/schema?kind=sabnzbd&implementation=decypharr_sab&version=2.7&apiVersion=4.5.0", "", manage, "cookie")
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, `"id":"sabnzbd.decypharr_sab"`) ||
			!strings.Contains(body, `"field":"apiKey"`) || !strings.Contains(body, `"masked":true`) ||
			strings.Contains(body, "removeCompletedDownloads") || strings.Contains(body, "removeFailedDownloads") {
			t.Fatalf("decypharr-sab schema = %d %s", w.Code, body)
		}

		const key = "bridge-secret-key"
		create := `{"clientId":"bridge-sab","requestId":"` + strings.Repeat("f", 32) + `","kind":"sabnzbd","implementation":"decypharr_sab","version":"2.7","apiVersion":"4.5.0","schemaRevision":1,"schemaDigest":"` + digest + `","fields":["name","originScheme","originHost","originPort","category"],"values":{"name":"Bridge SAB","originScheme":"https","originHost":"127.0.0.1","originPort":8080,"category":"tv"},"secrets":[{"field":"apiKey","action":"replace","value":"` + key + `"}]}`
		w = settingsRequest(t, mux, "POST", "/settings/clients", create, manage, "cookie")
		if w.Code != http.StatusCreated {
			t.Fatalf("decypharr-sab create = %d %s", w.Code, w.Body.String())
		}
		if svc.save.Kind != client.ClientSABnzbd || svc.save.Implementation != "decypharr_sab" || svc.save.Version != "2.7" || svc.save.APIVersion != "4.5.0" {
			t.Fatalf("saved kind = %s/%s/%s/%s, want decypharr_sab profile", svc.save.Kind, svc.save.Implementation, svc.save.Version, svc.save.APIVersion)
		}
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("decypharr-sab create echoed the api key")
		}
	})
	t.Run("rdt-qbit", func(t *testing.T) {
		digest := strings.Repeat("a", 64)
		svc := &clientFake{
			schema: ClientSchema{ID: "qbittorrent.rdt_qbit", Revision: 1, Digest: digest, Implementation: "rdt_qbit", Version: "2.0.142", APIVersion: "2.7",
				Fields: []ClientField{
					{Field: "username", Type: "text", Required: true, Masked: true},
					{Field: "password", Type: "text", Required: true, Masked: true},
					{Field: "category", Type: "text"},
				}},
			view: ClientView{
				ID: "rdt", Revision: 1, Kind: "qbittorrent", Name: "Rdt", Enabled: true,
				Protocol: "torrent", Priority: 5, Implementation: "rdt_qbit", Version: "2.0.142", APIVersion: "2.7",
				OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 8080, Category: "movies",
				Credentials: []string{"username", "password"},
			},
		}
		mux := http.NewServeMux()
		New(mux, svc)
		manage := []string{auth.RightProvidersManage}

		w := settingsRequest(t, mux, "GET", "/settings/clients/schema?kind=qbittorrent&implementation=rdt_qbit&version=2.0.142&apiVersion=2.7", "", manage, "cookie")
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, `"id":"qbittorrent.rdt_qbit"`) ||
			!strings.Contains(body, `"field":"password"`) || !strings.Contains(body, `"masked":true`) ||
			strings.Contains(body, "startPaused") || strings.Contains(body, "removeCompletedDownloads") || strings.Contains(body, "removeFailedDownloads") {
			t.Fatalf("rdt-qbit schema = %d %s", w.Code, body)
		}

		const key = "rdt-secret"
		create := `{"clientId":"rdt","requestId":"` + strings.Repeat("d", 32) + `","kind":"qbittorrent","implementation":"rdt_qbit","version":"2.0.142","apiVersion":"2.7","schemaRevision":1,"schemaDigest":"` + digest + `","fields":["name","originScheme","originHost","originPort","category"],"values":{"name":"Rdt","originScheme":"https","originHost":"127.0.0.1","originPort":8080,"category":"movies"},"secrets":[{"field":"username","action":"replace","value":"admin"},{"field":"password","action":"replace","value":"` + key + `"}]}`
		w = settingsRequest(t, mux, "POST", "/settings/clients", create, manage, "cookie")
		if w.Code != http.StatusCreated {
			t.Fatalf("rdt-qbit create = %d %s", w.Code, w.Body.String())
		}
		if svc.save.Kind != client.ClientQBittorrent || svc.save.Implementation != "rdt_qbit" || svc.save.Version != "2.0.142" || svc.save.APIVersion != "2.7" {
			t.Fatalf("saved kind = %s/%s/%s/%s, want rdt_qbit profile", svc.save.Kind, svc.save.Implementation, svc.save.Version, svc.save.APIVersion)
		}
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("rdt-qbit create echoed the password")
		}
	})
	t.Run("rdt-sab", func(t *testing.T) {
		digest := strings.Repeat("b", 64)
		svc := &clientFake{
			schema: ClientSchema{ID: "sabnzbd.rdt_sab", Revision: 1, Digest: digest, Implementation: "rdt_sab", Version: "2.0.142", APIVersion: "4.4.0",
				Fields: []ClientField{
					{Field: "apiKey", Type: "text", Required: true, Masked: true},
					{Field: "category", Type: "text"},
				}},
			view: ClientView{
				ID: "rdt-sab", Revision: 1, Kind: "sabnzbd", Name: "Rdt SAB", Enabled: true,
				Protocol: "usenet", Priority: 5, Implementation: "rdt_sab", Version: "2.0.142", APIVersion: "4.4.0",
				OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 8080, Category: "tv",
				Credentials: []string{"apiKey"},
			},
		}
		mux := http.NewServeMux()
		New(mux, svc)
		manage := []string{auth.RightProvidersManage}

		w := settingsRequest(t, mux, "GET", "/settings/clients/schema?kind=sabnzbd&implementation=rdt_sab&version=2.0.142&apiVersion=4.4.0", "", manage, "cookie")
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, `"id":"sabnzbd.rdt_sab"`) ||
			!strings.Contains(body, `"field":"apiKey"`) || !strings.Contains(body, `"masked":true`) ||
			strings.Contains(body, "removeCompletedDownloads") || strings.Contains(body, "removeFailedDownloads") {
			t.Fatalf("rdt-sab schema = %d %s", w.Code, body)
		}

		const key = "rdt-sab-secret-key"
		create := `{"clientId":"rdt-sab","requestId":"` + strings.Repeat("c", 32) + `","kind":"sabnzbd","implementation":"rdt_sab","version":"2.0.142","apiVersion":"4.4.0","schemaRevision":1,"schemaDigest":"` + digest + `","fields":["name","originScheme","originHost","originPort","category"],"values":{"name":"Rdt SAB","originScheme":"https","originHost":"127.0.0.1","originPort":8080,"category":"tv"},"secrets":[{"field":"apiKey","action":"replace","value":"` + key + `"}]}`
		w = settingsRequest(t, mux, "POST", "/settings/clients", create, manage, "cookie")
		if w.Code != http.StatusCreated {
			t.Fatalf("rdt-sab create = %d %s", w.Code, w.Body.String())
		}
		if svc.save.Kind != client.ClientSABnzbd || svc.save.Implementation != "rdt_sab" || svc.save.Version != "2.0.142" || svc.save.APIVersion != "4.4.0" {
			t.Fatalf("saved kind = %s/%s/%s/%s, want rdt_sab profile", svc.save.Kind, svc.save.Implementation, svc.save.Version, svc.save.APIVersion)
		}
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("rdt-sab create echoed the api key")
		}
	})
}
