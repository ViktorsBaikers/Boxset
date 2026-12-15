//go:build e2e && unix

package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// m06Caps and m06Feed are one neutral recorded Newznab pair. No live provider
// is contacted and no credential appears in either body.
const m06Caps = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="0.1" title="Neutral Newznab"/>
  <limits max="60" default="25"/>
  <searching><search available="yes" supportedParams="q"/><movie-search available="yes" supportedParams="q,imdbid"/></searching>
  <categories><category id="2000" name="Movies"/></categories>
</caps>`

const m06Feed = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<title>Neutral Newznab</title>
<item><title>M06.Reach.2024.1080p</title><link>https://peer.test/get/11</link><guid>m06-11</guid>
<enclosure url="https://peer.test/get/11" length="1183105773" type="application/x-nzb"/>
<newznab:attr name="size" value="1183105773"/><newznab:attr name="tmdbid" value="603"/></item>
</channel></rss>`

// TestM06SourceReach drives the real configured source through the actual
// Server: save, caps Test, authorized query, then a reopened installation that
// still holds the accepted configuration and credential. The query result is
// the Source's own retained release, not an eligibility or grab claim.
func TestM06SourceReach(t *testing.T) {
	dir := t.TempDir()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The reopened configuration must still present the sealed credential;
		// an empty or wrong key is refused here rather than served.
		if r.URL.Query().Get("apikey") != "secret-key" {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, m06Caps)
			return
		}
		_, _ = fmt.Fprint(w, m06Feed)
	}))
	defer provider.Close()

	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-key") || !strings.HasPrefix(saved.Masked, "••••") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	if caps.Version != "0.1" || caps.PageDefault == nil || *caps.PageDefault != 25 || len(caps.SearchModes) == 0 {
		t.Fatalf("caps = %+v", caps)
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	// The enable edit keeps the tested values; the API key is omitted so the
	// sealed credential stays in place.
	input.APIKey = ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 || result.Releases[0].SizeBytes != 1183105773 {
		t.Fatalf("search = %+v", result)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Key != "news" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-key") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	if afterRestart.Releases[0].Ref.SourceID != indexer.SourceID(list[0].ID) {
		t.Fatalf("reopened release source = %+v", afterRestart.Releases[0].Ref)
	}
}

// TestM06TorznabSourceReach drives the real torznab configured source through
// the actual Server: save, torznab Test, authorized query, then a reopened
// installation that still holds the accepted configuration, credential and
// the SAME torrent facts. A missing seed count stays an unknown fact, never
// zero, and no release inherits Usenet semantics.
func TestM06TorznabSourceReach(t *testing.T) {
	dir := t.TempDir()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "secret-key" {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><caps><server version="2.0" title="Neutral Torznab"/><limits max="100" default="50"/><searching><search available="yes" supportedParams="q"/><movie-search available="no" supportedParams="q,imdbid"/></searching><categories><category id="2000" name="Movies"/><category id="5070" name="TV/Anime"/></categories></caps>`)
			return
		}
		_, _ = fmt.Fprint(w, `<?xml version="1.0" encoding="UTF-8"?><rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Neutral Torznab</title><item><title>M06.Torrent.2024.1080p</title><link>https://peer.test/get/7.torrent</link><guid>m06-torrent-7</guid><enclosure url="https://peer.test/get/7.torrent" length="4294967296" type="application/x-bittorrent"/><torznab:attr name="size" value="4294967296"/><torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/><torznab:attr name="seeders" value="7"/><torznab:attr name="peers" value="7"/><torznab:attr name="category" value="5070"/><torznab:attr name="minimumratio" value="1.5"/><torznab:attr name="minimumseedtime" value="3600"/></item><item><title>M06.Torrent.Unknown.2024.720p</title><link>https://peer.test/get/8.torrent</link><guid>m06-torrent-8</guid><enclosure url="https://peer.test/get/8.torrent" length="1000" type="application/x-bittorrent"/></item></channel></rss>`)
	}))
	defer provider.Close()

	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "torrents", Name: "Torrents", Kind: "torznab", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-key") || !strings.HasPrefix(saved.Masked, "••••") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Protocol != "torrent" || caps.Representation != "torznab" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	if len(caps.AnimeCategories) != 1 || caps.AnimeCategories[0] != 5070 {
		t.Fatalf("anime categories = %v, want [5070] from the provider label", caps.AnimeCategories)
	}
	if fmt.Sprint(caps.SearchModes) != "[text]" || fmt.Sprint(caps.UnsupportedModes) != "[movie]" {
		t.Fatalf("modes = supported %v unsupported %v, want text supported and movie explicitly unsupported", caps.SearchModes, caps.UnsupportedModes)
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	input.APIKey = ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 2 {
		t.Fatalf("search = %+v", result)
	}
	first := result.Releases[0]
	if first.Protocol != "torrent" || first.Torrent == nil ||
		first.Torrent.Hash.State != indexer.FactKnown || first.Torrent.Hash.Value != "0123456789abcdef0123456789abcdef01234567" ||
		first.Seeders.State != indexer.FactKnown || first.Seeders.Value != 7 ||
		first.Peers.State != indexer.FactKnown || first.Peers.Value != 7 ||
		first.Torrent.MinimumRatio.State != indexer.FactKnown || first.Torrent.MinimumRatio.Value != 1500 ||
		first.Torrent.MinimumSeedTime.State != indexer.FactKnown || first.Torrent.MinimumSeedTime.Value != 3600 ||
		len(first.Torrent.Categories) != 1 || first.Torrent.Categories[0] != 5070 {
		t.Fatalf("torrent release = %+v torrent=%+v seeders=%+v peers=%+v", first, first.Torrent, first.Seeders, first.Peers)
	}
	if second := result.Releases[1]; second.Torrent == nil || second.Torrent.Hash.State != indexer.FactUnknown ||
		second.Seeders.State != indexer.FactUnknown || second.Peers.State != indexer.FactUnknown {
		t.Fatalf("unknown release = %+v torrent=%+v seeders=%+v peers=%+v", second, second.Torrent, second.Seeders, second.Peers)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Kind != "torznab" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-key") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 2 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	reloaded := afterRestart.Releases[0]
	if reloaded.Torrent == nil || reloaded.Torrent.Hash != first.Torrent.Hash ||
		reloaded.Seeders != first.Seeders || reloaded.Torrent.MinimumRatio != first.Torrent.MinimumRatio ||
		reloaded.Torrent.MinimumSeedTime != first.Torrent.MinimumSeedTime {
		t.Fatalf("reloaded torrent facts = %+v torrent=%+v seeders=%+v, want the SAME emitted evidence", reloaded, reloaded.Torrent, reloaded.Seeders)
	}
}

// TestM06PullSourceReach drives the real manager pull through the actual
// Server: reviewed preview, apply through the same configured writer,
// unmanaged fields retained, exact replay converged, a changed manager
// answer reported as a bounded conflict, and the applied state still held
// after the installation is reopened. No manager secret is ever shown.
func TestM06PullSourceReach(t *testing.T) {
	var mu sync.Mutex
	body := `[{"name":"Neutral A","implementation":"Newznab","fields":[{"name":"baseUrl","value":"http://a.test"},{"name":"apiPath","value":"/api/v2"},{"name":"apiKey","value":"manager-key-2"}]},{"name":"Neutral New","implementation":"Torznab","fields":[{"name":"baseUrl","value":"http://new.test"},{"name":"apiPath","value":"/api"},{"name":"apiKey","value":"new-secret-9"}]}]`
	manager := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/indexer" || r.Header.Get("X-Api-Key") != "manager-key" {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		_, _ = fmt.Fprint(w, body)
	}))
	defer manager.Close()

	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	existing, err := srv.SaveIndexer(t.Context(), api.IndexerInput{
		Key: "neutral-a", Name: "Neutral A", Kind: "newznab", BaseURL: "http://a.test",
		APIPath: "/api", APIKey: "original-key", APILimit: 10, APIWindowSeconds: 60,
		GrabLimit: 7, GrabWindowSeconds: 120,
	}, 0)
	if err != nil {
		t.Fatalf("save existing: %v", err)
	}
	if existing.Key != "neutral-a" || existing.APIPath != "/api" {
		t.Fatalf("existing = %+v", existing)
	}
	preview, err := srv.PreviewIndexerPull(t.Context(), api.IndexerPull{BaseURL: manager.URL, APIKey: "manager-key"})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if preview.ID == "" || preview.ID != preview.Digest || preview.Total == 0 || preview.Actionable == 0 {
		t.Fatalf("preview = %+v", preview)
	}
	if shown := fmt.Sprintf("%+v", preview); strings.Contains(shown, "original-key") || strings.Contains(shown, "manager-key") || strings.Contains(shown, "new-secret-9") {
		t.Fatalf("preview leaked a secret: %s", shown)
	}
	apply := api.IndexerPullApply{
		BaseURL: manager.URL, APIKey: "manager-key", PreviewID: preview.ID, Digest: preview.Digest,
		ManagerRevision: preview.ManagerRevision, LocalRevision: preview.LocalRevision,
		SchemaRevision: preview.SchemaRevision, TargetCount: preview.TargetCount,
		TargetRevision: preview.TargetRevision,
	}
	applied, err := srv.ApplyIndexerPull(t.Context(), apply)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if applied.Applied != 2 || applied.Unchanged != 0 {
		t.Fatalf("apply = %+v", applied)
	}
	list, err := srv.ListIndexers(t.Context())
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v %v", list, err)
	}
	for _, item := range list {
		switch item.Name {
		case "Neutral A":
			if item.APIPath != "/api/v2" || item.APILimit != 10 || item.GrabWindowSeconds != 120 {
				t.Fatalf("updated A lost its unmanaged fields: %+v", item)
			}
		case "Neutral New":
			if item.Kind != "torznab" || item.Enabled {
				t.Fatalf("created New = %+v", item)
			}
		default:
			t.Fatalf("unexpected source %+v", item)
		}
	}
	if shown := fmt.Sprintf("%+v", list); strings.Contains(shown, "original-key") || strings.Contains(shown, "manager-key-2") || strings.Contains(shown, "new-secret-9") {
		t.Fatalf("list leaked a secret: %s", shown)
	}

	// The exact reviewed request after a lost response converges, no write.
	replayed, err := srv.ApplyIndexerPull(t.Context(), apply)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if replayed.Applied != 0 || replayed.Unchanged != 2 {
		t.Fatalf("replay = %+v", replayed)
	}

	// A manager answer that changed after review is one bounded conflict;
	// the caller previews again instead of a corrective push loop.
	mu.Lock()
	body = strings.Replace(body, "/api/v2", "/api/v3", 1)
	mu.Unlock()
	if _, err := srv.ApplyIndexerPull(t.Context(), apply); !errors.Is(err, indexer.ErrPullConflict) {
		t.Fatalf("changed manager apply err = %v, want pull conflict", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	afterRestart, err := restarted.ListIndexers(t.Context())
	if err != nil || len(afterRestart) != 2 {
		t.Fatalf("reopened list = %+v %v", afterRestart, err)
	}
	for _, item := range afterRestart {
		if item.Name == "Neutral A" && (item.APIPath != "/api/v2" || item.APILimit != 10 || item.GrabWindowSeconds != 120) {
			t.Fatalf("reopened A = %+v", item)
		}
	}
}

// TestM06BTNSourceReach drives the real btn configured source through the
// actual Server: save, btn Test, authorized text query over JSON-RPC, then a
// reopened installation that still holds the configuration and credential
// and emits the SAME torrent facts. The key travels in the request body
// params only; provider Origin provenance never becomes a flag.
func TestM06BTNSourceReach(t *testing.T) {
	var mu sync.Mutex
	var lastMethod, lastQuery, lastBody string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastMethod, lastQuery, lastBody = r.Method, r.URL.RawQuery, string(body)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if !strings.Contains(string(body), `"key":"secret-key"`) {
			_, _ = fmt.Fprint(w, `{"id":1,"result":null,"error":{"code":-32001,"message":"Invalid API Key"}}`)
			return
		}
		if strings.Contains(string(body), `"search":"reach"`) {
			_, _ = fmt.Fprint(w, `{"id":1,"result":{"results":"1","torrents":{"100":{"GroupName":"Neutral Series","GroupID":"55","TorrentID":"100","SeriesID":"66","Series":"Neutral Show","Category":"Episode","Snatched":"0","Seeders":"7","Leechers":"3","Source":"Internal","Container":"MKV","Codec":"x264","Resolution":"1080p","Origin":"Internal","ReleaseName":"Neutral.Show.S01E01.1080p","Size":"505099926","Time":"1704153600","TvdbID":"274835","TvrageID":null,"ImdbID":"tt0000100","InfoHash":"0123456789abcdef0123456789abcdef01234567","Tags":[],"Genres":[],"DownloadURL":"https://peer.test/dl/100"}}}}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"id":1,"result":{"results":"0"}}`)
	}))
	defer provider.Close()

	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "btn", Name: "BTN Tracker", Kind: "btn", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-key") || !strings.HasPrefix(saved.Masked, "••••") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Representation != "btn" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	input.APIKey = ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("search = %+v", result)
	}
	first := result.Releases[0]
	if !strings.HasSuffix(first.Key, "100") || first.SizeBytes != 505099926 || first.Published != 1704153600 {
		t.Fatalf("release = %+v", first)
	}
	if first.Protocol != "torrent" || first.Seeders.State != indexer.FactKnown || first.Seeders.Value != 7 ||
		first.Peers.State != indexer.FactKnown || first.Peers.Value != 3 || len(first.IndexerFlags) != 0 {
		t.Fatalf("counts/flags = %+v flags=%v", first, first.IndexerFlags)
	}
	if first.ProviderIdentities.TVDB == nil || first.ProviderIdentities.TVDB.Value != 274835 ||
		first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" {
		t.Fatalf("identities = %+v", first.ProviderIdentities)
	}
	if first.Torrent == nil || first.Torrent.Hash.State != indexer.FactKnown ||
		first.Torrent.Hash.Value != "0123456789abcdef0123456789abcdef01234567" {
		t.Fatalf("hash fact = %+v", first.Torrent)
	}
	mu.Lock()
	method, query, sentBody := lastMethod, lastQuery, lastBody
	mu.Unlock()
	if method != "POST" || strings.Contains(query, "secret-key") || strings.Contains(query, "apikey") {
		t.Fatalf("wire = %s query %q, want POST with no credential in the URL", method, query)
	}
	if !strings.Contains(sentBody, `"key":"secret-key"`) || !strings.Contains(sentBody, `"method":"getTorrents"`) || strings.Contains(sentBody, "jsonrpc") {
		t.Fatalf("body = %s", sentBody)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Kind != "btn" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-key") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	reloaded := afterRestart.Releases[0]
	if reloaded.Key != first.Key || reloaded.Seeders != first.Seeders || reloaded.Peers != first.Peers ||
		reloaded.Torrent == nil || first.Torrent == nil || reloaded.Torrent.Hash != first.Torrent.Hash {
		t.Fatalf("reloaded release = %+v torrent=%+v, want the SAME emitted facts", reloaded, reloaded.Torrent)
	}
}

// TestM06FileListSourceReach drives the real filelist configured source
// through the actual Server: save with the username:passkey pair, filelist
// Test, authorized text query, then a reopened installation that still holds
// the configuration and credential and emits the SAME facts. The Basic pair
// travels only as an Authorization header to the configured origin, never in
// the URL; peers are the admitted seeders+leechers sum.
func TestM06FileListSourceReach(t *testing.T) {
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("filelist-user:secret-pass"))
	var mu sync.Mutex
	var lastMethod, lastPath, lastRaw, lastAuth string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		mu.Lock()
		lastMethod, lastPath, lastRaw, lastAuth = r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Get("Authorization")
		mu.Unlock()
		if r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("action") == "latest-torrents" {
			_, _ = fmt.Fprint(w, `[]`)
			return
		}
		_, _ = fmt.Fprint(w, `[{"id":1234,"name":"Neutral.Show.S01E01.1234.1080p","size":830512414,"seeders":12,"leechers":2,"imdb":"tt0000100","upload_date":"2024-01-02 03:04:05","freeleech":1,"internal":0}]`)
	}))
	defer provider.Close()

	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "filelist", Name: "FileList Tracker", Kind: "filelist", BaseURL: provider.URL, APIPath: "/api",
		Username: "filelist-user", Passkey: "secret-pass", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-pass") || strings.Contains(saved.Masked, "filelist-user") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Representation != "filelist" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	input.Username, input.Passkey = "", ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("search = %+v", result)
	}
	first := result.Releases[0]
	if !strings.HasSuffix(first.Key, "1234") || first.SizeBytes != 830512414 {
		t.Fatalf("release = %+v", first)
	}
	if first.Seeders.State != indexer.FactKnown || first.Seeders.Value != 12 ||
		first.Peers.State != indexer.FactKnown || first.Peers.Value != 14 {
		t.Fatalf("counts = %+v peers %+v, want seeders 12 and summed peers 14", first.Seeders, first.Peers)
	}
	if first.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
		t.Fatalf("published = %d, want the naive upload_date read as UTC", first.Published)
	}
	if first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" {
		t.Fatalf("imdb = %+v", first.ProviderIdentities.IMDB)
	}
	if fmt.Sprint(first.IndexerFlags) != "[freeleech]" {
		t.Fatalf("flags = %v, want numeric-1 freeleech only", first.IndexerFlags)
	}
	mu.Lock()
	method, path, raw, auth := lastMethod, lastPath, lastRaw, lastAuth
	mu.Unlock()
	if method != "GET" || path != "/api.php" || auth != wantAuth {
		t.Fatalf("wire = %s %s auth %q", method, path, auth)
	}
	if strings.Contains(raw, "secret-pass") || strings.Contains(raw, "filelist-user") || strings.Contains(raw, "apikey") {
		t.Fatalf("credential travelled in the URL query %q", raw)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Kind != "filelist" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-pass") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	reloaded := afterRestart.Releases[0]
	if reloaded.Key != first.Key || reloaded.Seeders != first.Seeders || reloaded.Peers != first.Peers ||
		fmt.Sprint(reloaded.IndexerFlags) != fmt.Sprint(first.IndexerFlags) {
		t.Fatalf("reloaded release = %+v, want the SAME emitted facts", reloaded)
	}
}

// TestM06HDBitsSourceReach drives the real hdbit configured source through
// the actual Server: save with the username:passkey pair, hdbit Test,
// authorized text query, then a reopened installation that still holds the
// configuration and credential and emits the SAME direct-count facts. The
// Basic pair travels only as an Authorization header; an HTTP 200 whose body
// status is a failure is a refusal in the source suite, never empty success.
func TestM06HDBitsSourceReach(t *testing.T) {
	wantAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("hdbit-user:secret-pass"))
	var mu sync.Mutex
	var lastMethod, lastPath, lastRaw, lastBody, lastAuth string
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		lastMethod, lastPath, lastRaw, lastBody, lastAuth = r.Method, r.URL.Path, r.URL.RawQuery, string(raw), r.Header.Get("Authorization")
		mu.Unlock()
		if r.Header.Get("Authorization") != wantAuth {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(string(raw), `"text":"reach"`) {
			_, _ = fmt.Fprint(w, `{"status":0,"data":[{"id":"1234","name":"Neutral.Show.1234.1080p","size":830512414,"seeders":12,"leechers":2,"imdb":100,"tvdb":"700100","uploaded":"2024-01-02 03:04:05","freeleech":"yes"}]}`)
			return
		}
		_, _ = fmt.Fprint(w, `{"status":0,"data":[]}`)
	}))
	defer provider.Close()

	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "hdbit", Name: "HDBits Tracker", Kind: "hdbit", BaseURL: provider.URL, APIPath: "/api",
		Username: "hdbit-user", Passkey: "secret-pass", APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 10, GrabWindowSeconds: 3600,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-pass") || strings.Contains(saved.Masked, "hdbit-user") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Representation != "hdbit" || caps.Protocol != "torrent" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	if fmt.Sprint(caps.SearchModes) != "[text]" {
		t.Fatalf("supported modes = %v, want text only", caps.SearchModes)
	}
	for _, unsupported := range []string{"anime-episode", "special", "movie"} {
		found := false
		for _, mode := range caps.UnsupportedModes {
			found = found || mode == unsupported
		}
		if !found {
			t.Fatalf("unsupported modes = %v, want explicit %s", caps.UnsupportedModes, unsupported)
		}
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	input.Username, input.Passkey = "", ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("search = %+v", result)
	}
	first := result.Releases[0]
	if !strings.HasSuffix(first.Key, "1234") || first.SizeBytes != 830512414 {
		t.Fatalf("release = %+v", first)
	}
	if first.Seeders.State != indexer.FactKnown || first.Seeders.Value != 12 ||
		first.Peers.State != indexer.FactKnown || first.Peers.Value != 2 {
		t.Fatalf("counts = %+v peers %+v, want direct counts 12/2 (never summed)", first.Seeders, first.Peers)
	}
	if first.Published != time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC).Unix() {
		t.Fatalf("published = %d, want the naive uploaded read as UTC", first.Published)
	}
	if first.ProviderIdentities.IMDB == nil || first.ProviderIdentities.IMDB.Value != "tt0000100" ||
		first.ProviderIdentities.TVDB == nil || first.ProviderIdentities.TVDB.Value != 700100 {
		t.Fatalf("identities = %+v", first.ProviderIdentities)
	}
	if fmt.Sprint(first.IndexerFlags) != "[freeleech]" {
		t.Fatalf("flags = %v, want freeleech yes only", first.IndexerFlags)
	}
	mu.Lock()
	method, path, rawQuery, sentBody, auth := lastMethod, lastPath, lastRaw, lastBody, lastAuth
	mu.Unlock()
	if method != "POST" || path != "/api/torrents" || auth != wantAuth {
		t.Fatalf("wire = %s %s auth %q", method, path, auth)
	}
	if strings.Contains(rawQuery, "secret-pass") || strings.Contains(rawQuery, "hdbit-user") || strings.Contains(rawQuery, "apikey") ||
		strings.Contains(sentBody, "secret-pass") || strings.Contains(sentBody, "hdbit-user") {
		t.Fatalf("credential travelled outside the Authorization header: query %q body %q", rawQuery, sentBody)
	}
	if !strings.Contains(sentBody, `"text":"reach"`) {
		t.Fatalf("body = %s, want the literal text key", sentBody)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Kind != "hdbit" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-pass") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	reloaded := afterRestart.Releases[0]
	if reloaded.Key != first.Key || reloaded.Seeders != first.Seeders || reloaded.Peers != first.Peers ||
		fmt.Sprint(reloaded.IndexerFlags) != fmt.Sprint(first.IndexerFlags) {
		t.Fatalf("reloaded release = %+v, want the SAME emitted facts", reloaded)
	}
}

// TestM06PTPSourceReach drives the real ptp configured source through the
// actual Server: save, ptp Test, authorized query, then a reopened
// installation that still holds the accepted configuration, credential and
// the SAME emitted flag facts. The flag state is computed over the reloaded
// release's own IndexerFlags, never a numeric comparison.
func TestM06PTPSourceReach(t *testing.T) {
	dir := t.TempDir()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/torrents.php" || r.Header.Get("Authorization") == "" {
			http.Error(w, "wrong credential", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"TotalResults":1,"Movies":[{"imdb":"tt0000100","Torrents":[{"id":11,"name":"M06.Reach.2024.1080p","size":1183105773,"seeders":7,"uploaded":"2024-01-02 03:04:05","golden":1,"approved":true,"freeleech":1,"scene":0}]}]}`)
	}))
	defer provider.Close()

	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "ptp", Name: "PassThePopcorn", Kind: "ptp", BaseURL: provider.URL, APIPath: "/api",
		Username: "ptp-user", Passkey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-key") || !strings.HasPrefix(saved.Masked, "••••") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Representation != "ptp" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	input.Username, input.Passkey = "", ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("search = %+v", result)
	}
	flags := result.Releases[0].IndexerFlags
	if fmt.Sprint(flags) != "[golden approved freeleech]" {
		t.Fatalf("flags = %v, want golden/approved/freeleech", flags)
	}
	if rel := result.Releases[0]; rel.ProviderIdentities.IMDB == nil || rel.ProviderIdentities.IMDB.State != indexer.FactKnown || rel.ProviderIdentities.IMDB.Value != "tt0000100" {
		t.Fatalf("imdb identity = %+v, want known tt0000100", rel.ProviderIdentities.IMDB)
	}
	if got := indexer.PTPRequiredFlagState([]string{"golden"}, flags); got != "satisfied" {
		t.Fatalf("golden over emitted flags = %s, want satisfied", got)
	}
	if got := indexer.PTPRequiredFlagState([]string{"scene"}, flags); got != "unsatisfied" {
		t.Fatalf("scene over emitted flags = %s, want unsatisfied", got)
	}
	if got := indexer.PTPRequiredFlagState([]string{"internal"}, flags); got != "unknown" {
		t.Fatalf("internal over emitted flags = %s, want unknown held", got)
	}
	// A configured required flag outside the admitted vocabulary refuses at
	// save; it is never persisted as a guessed bit policy.
	for _, bad := range [][]string{{"bogus"}, make([]string, 33)} {
		if _, err := source.Save(t.Context(), indexer.SaveInput{
			Key: "ptpbad", Name: "PTP Bad", Kind: "ptp", BaseURL: provider.URL, APIPath: "/api",
			Username: "ptp-user", Passkey: "secret-key", RequiredFlags: bad,
			APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
		}); !errors.Is(err, indexer.ErrInvalidInput) {
			t.Fatalf("save requiredFlags %v err = %v, want invalid", bad, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Kind != "ptp" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-key") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	if fmt.Sprint(afterRestart.Releases[0].IndexerFlags) != fmt.Sprint(flags) {
		t.Fatalf("reloaded flags = %v, want the SAME emitted %v", afterRestart.Releases[0].IndexerFlags, flags)
	}
	if fmt.Sprint(afterRestart.Releases[0].Languages) != fmt.Sprint(result.Releases[0].Languages) {
		t.Fatalf("reloaded languages = %v, want the SAME emitted %v", afterRestart.Releases[0].Languages, result.Releases[0].Languages)
	}
	if got := indexer.PTPRequiredFlagState([]string{"golden"}, afterRestart.Releases[0].IndexerFlags); got != "satisfied" {
		t.Fatalf("golden over reloaded flags = %s, want satisfied", got)
	}
	if got := indexer.PTPRequiredFlagState([]string{"internal"}, afterRestart.Releases[0].IndexerFlags); got != "unknown" {
		t.Fatalf("internal over reloaded flags = %s, want unknown held", got)
	}
}

// TestM06TorrentPotatoSourceReach drives the real torrentpotato configured
// source through the actual Server: save with the producer profile, Test,
// authorized query, then a reopened installation that still holds the
// accepted configuration, credential and the SAME converted bytes.
// Wire size 1183 in producer binary mebibytes is 1240465408 bytes, never a
// float rounding and never the decimal consumer reading. The producer
// truncates sub-MiB remainders, so the wire value, not the untruncated
// source size, is what converts.
func TestM06TorrentPotatoSourceReach(t *testing.T) {
	dir := t.TempDir()
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" || r.Header.Get("Authorization") == "" || strings.Contains(r.URL.RawQuery, "secret-key") {
			http.Error(w, "wrong credential", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"results":[{"release_name":"M06.Reach.2024.1080p","download_url":"magnet:?xt=urn:btih:ABCDEF0123","details_url":"https://peer.test/details/11","size":1183,"publish_date":"2024-01-02 03:04:05","seeders":7,"leechers":2}]}`)
	}))
	defer provider.Close()

	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})

	input := api.IndexerInput{
		Key: "torrentpotato", Name: "TorrentPotato", Kind: "torrentpotato", BaseURL: provider.URL, APIPath: "/api",
		Username: "potato-user", Passkey: "secret-key",
		SizeUnit: "binary_mebibytes", SourceContractDigest: "4c02087e22a490117ef9862b1a8342e87b7c9978",
		APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := srv.SaveIndexer(t.Context(), input, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if strings.Contains(saved.Masked, "secret-key") || !strings.HasPrefix(saved.Masked, "••••") {
		t.Fatalf("masked = %q", saved.Masked)
	}
	if saved.SizeUnit != "binary_mebibytes" || saved.SourceContractDigest != "4c02087e22a490117ef9862b1a8342e87b7c9978" {
		t.Fatalf("saved profile = %q %q, want the configured digest-bound pair", saved.SizeUnit, saved.SourceContractDigest)
	}
	caps, status, err := srv.TestIndexer(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Representation != "torrentpotato" {
		t.Fatalf("test = %+v %+v %v", caps, status, err)
	}
	if caps.SizeUnit != "binary_mebibytes" || caps.SourceContractDigest != "4c02087e22a490117ef9862b1a8342e87b7c9978" {
		t.Fatalf("caps profile = %q %q", caps.SizeUnit, caps.SourceContractDigest)
	}
	input.Key, input.ExpectedRevision, input.Enabled = saved.Key, saved.ConfigRevision, true
	input.Username, input.Passkey = "", ""
	enabled, err := srv.SaveIndexer(t.Context(), input, saved.ID)
	if err != nil || !enabled.Enabled {
		t.Fatalf("enable = %+v %v", enabled, err)
	}
	result, err := srv.SearchIndexer(t.Context(), saved.ID, "reach")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("search = %+v", result)
	}
	size := result.Releases[0].SizeBytes
	if size != 1240465408 {
		t.Fatalf("converted size = %d, want 1183 producer binary mebibytes", size)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	reopenedSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	restarted.Attach(Backend{DB: reopened, Indexer: reopenedSource, SchemaVersion: 4, Version: "test"})
	list, err := restarted.ListIndexers(t.Context())
	if err != nil || len(list) != 1 || list[0].Kind != "torrentpotato" || !list[0].Enabled || strings.Contains(list[0].Masked, "secret-key") {
		t.Fatalf("reopened list = %+v %v", list, err)
	}
	if list[0].SizeUnit != "binary_mebibytes" || list[0].SourceContractDigest != "4c02087e22a490117ef9862b1a8342e87b7c9978" {
		t.Fatalf("reopened profile = %q %q, want the retained digest-bound pair", list[0].SizeUnit, list[0].SourceContractDigest)
	}
	afterRestart, err := restarted.SearchIndexer(t.Context(), list[0].ID, "reach")
	if err != nil || afterRestart.State != "complete" || len(afterRestart.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", afterRestart, err)
	}
	if afterRestart.Releases[0].SizeBytes != size {
		t.Fatalf("reloaded size = %d, want the SAME exact %d", afterRestart.Releases[0].SizeBytes, size)
	}
}

// TestM06FeedReach drives the real configured source through the actual
// Server: one shared RSS fetch is captured for two same-kind consumers and
// both deliveries survive a reopen without a new fetch.
func TestM06FeedReach(t *testing.T) {
	dir := t.TempDir()
	var mu sync.Mutex
	feedHits := 0
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("apikey") != "secret-key" {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, m06Caps)
			return
		}
		mu.Lock()
		feedHits++
		mu.Unlock()
		_, _ = fmt.Fprint(w, m06Feed)
	}))
	defer provider.Close()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	source := indexer.New(db, client, secret.New(db, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv.Attach(Backend{DB: db, Indexer: source, SchemaVersion: 4, Version: "test"})
	saved, err := srv.SaveIndexer(t.Context(), api.IndexerInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}, 0)
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if _, status, err := srv.TestIndexer(t.Context(), saved.ID); err != nil || status.State != "ok" {
		t.Fatalf("test: %+v %v", status, err)
	}
	enable := api.IndexerInput{
		Key: saved.Key, Name: "News", Kind: "newznab", BaseURL: provider.URL, APIPath: "/api",
		APIKey: "", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
		Enabled: true, ExpectedRevision: saved.ConfigRevision,
	}
	if _, err := srv.SaveIndexer(t.Context(), enable, saved.ID); err != nil {
		t.Fatalf("enable: %v", err)
	}
	digest := strings.Repeat("b", 64)
	consumer := func(id int64) indexer.FeedConsumer {
		return indexer.FeedConsumer{Kind: "movie", Namespace: "reach-ns", ID: id, Revision: 1, TargetSetID: 1, TargetSetRevision: 1, TargetDigest: digest}
	}
	capture, result, err := source.RSSDeliver(t.Context(), indexer.SourceID(saved.ID), 30, nil, []indexer.FeedConsumer{consumer(1), consumer(2)})
	if err != nil || capture.Deliveries != 2 || len(result.Releases) != 1 {
		t.Fatalf("deliver = %+v releases=%d %v", capture, len(result.Releases), err)
	}
	mu.Lock()
	hits := feedHits
	mu.Unlock()
	if hits != 1 {
		t.Fatalf("physical feed fetches = %d, want 1 shared", hits)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopened.Close() }()
	reSource := indexer.New(reopened, client, secret.New(reopened, dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	pending, err := reSource.PendingFeedDeliveries(t.Context(), "reach-ns", 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending after reopen = %d, %v want both retained", len(pending), err)
	}
}

func m06Blocked(t *testing.T, reason string) {
	t.Helper()
	t.Fatalf("BLOCKED: %s", reason)
}

// TestM06Acceptance is the assembled whole-M06 consumer: one subtest per
// retained proof P01-P18 (test-plan.md), each over real bodies in this
// package. A leg whose producer is absent fails with an explicit BLOCKED
// reason instead of a fabricated pass; G-M06 stays red until every leg lands.
func TestM06Acceptance(t *testing.T) {
	t.Run("P01", func(t *testing.T) {
		TestM06SourceReach(t)
		TestM06TorznabSourceReach(t)
		TestM06BTNSourceReach(t)
		TestM06FileListSourceReach(t)
		TestM06HDBitsSourceReach(t)
		TestM06PTPSourceReach(t)
		TestM06TorrentPotatoSourceReach(t)
	})
	t.Run("P02", func(t *testing.T) {
		TestM06FeedReach(t)
		TestM06PullSourceReach(t)
	})
	t.Run("P03", func(t *testing.T) {
		m06Blocked(t, "no assembled finite multilingual/provider-ID/completed-season search ledger with outage-is-not-a-sweep proof at HEAD; source reaches prove single authorized queries only")
	})
	t.Run("P04", func(t *testing.T) {
		m06Blocked(t, "no assembled U020 charged-budget consumer proof (Movie002 P002-BUDGET owner not consumed here);reach tests use a test budget slot only")
	})
	t.Run("P05", func(t *testing.T) {
		m06Blocked(t, "no six-native/four-bridge exact-admission profile producer assembled at HEAD in this harness")
	})
	t.Run("P06", func(t *testing.T) {
		m06Blocked(t, "no mapping/root/headroom suggestion-preview producer assembled at HEAD in this harness")
	})
	t.Run("P07", func(t *testing.T) {
		m06Blocked(t, "no hostile bounded-artifact (NZB/torrent size cap) acceptance producer assembled at HEAD in this harness")
	})
	t.Run("P08", func(t *testing.T) {
		m06Blocked(t, "no actual grab/transfer producer assembled at HEAD in this harness")
	})
	t.Run("P09", func(t *testing.T) {
		m06Blocked(t, "no causal-strike producer (deliberate waits proven not release failures) assembled at HEAD in this harness")
	})
	t.Run("P10", func(t *testing.T) {
		m06Blocked(t, "no changed-evidence affected-wait-retry producer assembled at HEAD in this harness")
	})
	t.Run("P11", func(t *testing.T) {
		m06Blocked(t, "no P11 ledger producer assembled at HEAD in this harness")
	})
	t.Run("P12", func(t *testing.T) {
		m06Blocked(t, "no separate completion/seeding/cleanup producer chain assembled at HEAD in this harness")
	})
	t.Run("P13", func(t *testing.T) {
		m06Blocked(t, "no real different-hash crossseed/hardlink producer assembled at HEAD in this harness")
	})
	t.Run("P14", func(t *testing.T) {
		m06Blocked(t, "no original schedule/DST/disable/coalescing acceptance producer assembled at HEAD in this harness (baseline schedule test lives outside this package)")
	})
	t.Run("P15", func(t *testing.T) {
		m06Blocked(t, "no browser/UI producer in this handler-level e2e harness; independent browser proof retained under G-UI")
	})
	t.Run("P16", func(t *testing.T) {
		m06Blocked(t, "no atomic required-intent/canonical-slot/correlation-survival acceptance producer assembled at HEAD in this harness")
	})
	t.Run("P17", func(t *testing.T) {
		m06Blocked(t, "no eligible physical usable-work producer (observation to verified publication under outage/reference) assembled at HEAD; P002-BUDGET owner not consumed here")
	})
	t.Run("P18", func(t *testing.T) {
		m06Blocked(t, "complete source/profile/input/state/path/removal finite-cell ledger cannot pass while P03-P17 legs above are BLOCKED; no synthetic cell pass claimed")
	})
}
