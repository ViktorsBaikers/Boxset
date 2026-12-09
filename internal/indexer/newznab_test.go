package indexer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// newznabCapsVector is one neutral recorded Newznab caps answer: version 0.1,
// a 60-page limit with a 25-item default and the movie/TV/anime taxonomy. It is
// authored here so no live provider is involved.
const newznabCapsVector = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="0.1" title="Neutral Newznab"/>
  <limits max="60" default="25"/>
  <registration available="no" open="no"/>
  <searching>
    <search available="yes" supportedParams="q"/>
    <tv-search available="yes" supportedParams="q,rid,season,ep"/>
    <movie-search available="yes" supportedParams="q,imdbid"/>
    <audio-search available="no"/>
    <book-search available="no"/>
  </searching>
  <categories>
    <category id="2000" name="Movies">
      <subcat id="2040" name="HD"/>
      <subcat id="2045" name="UHD"/>
    </category>
    <category id="5000" name="TV"/>
    <category id="5070" name="Anime"/>
  </categories>
</caps>`

// newznabFeedVector is one neutral recorded Newznab search answer with one
// complete movie release.
const newznabFeedVector = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
<channel>
<title>Neutral Newznab</title>
<item>
  <title>The.Matrix.1999.1080p.BluRay</title>
  <link>https://peer.test/get/1</link>
  <guid>neutral-1</guid>
  <pubDate>Mon, 01 Jan 2024 00:00:00 +0000</pubDate>
  <enclosure url="https://peer.test/get/1" length="1183105773" type="application/x-nzb"/>
  <newznab:attr name="size" value="1183105773"/>
  <newznab:attr name="age" value="7"/>
  <newznab:attr name="tmdbid" value="603"/>
  <newznab:attr name="imdbid" value="tt0133093"/>
  <newznab:attr name="languages" value="en,fr"/>
  <newznab:attr name="indexerflags" value="freeleech"/>
</item>
</channel>
</rss>`

func newznabServer(caps, feed string) (*httptest.Server, *atomic.Value) {
	var lastKey atomic.Value
	lastKey.Store("")
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Query().Get("apikey")
		lastKey.Store(key)
		if key != "secret-key" {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, caps)
			return
		}
		_, _ = fmt.Fprint(w, feed)
	})), &lastKey
}

// enableSource runs the real Test and then the enable save, so a search below
// runs under the admitted configuration revision rather than a seeded status.
func enableSource(t *testing.T, source *Source, saved Indexer) Indexer {
	t.Helper()
	if _, _, err := source.Test(t.Context(), saved.ID); err != nil {
		t.Fatalf("test: %v", err)
	}
	got, err := source.Get(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(t.Context(), SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL,
		APIPath: got.APIPath, Enabled: true,
		APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds,
		ExpectedRevision: got.ConfigRevision,
	})
	if err != nil {
		t.Fatalf("enable: %v", err)
	}
	return enabled
}

// requireQuery fails when the captured provider request lacks a parameter or
// carries a different value than the protocol requires.
func requireQuery(t *testing.T, query map[string][]string, name, want string) {
	t.Helper()
	values, ok := query[name]
	if !ok || len(values) == 0 {
		t.Fatalf("provider query lacks %q: %v", name, query)
	}
	if values[0] != want {
		t.Fatalf("provider query %q = %q, want %q", name, values[0], want)
	}
}

func requireNoQuery(t *testing.T, query map[string][]string, name string) {
	t.Helper()
	if values, ok := query[name]; ok {
		t.Fatalf("provider query carries %q = %v", name, values)
	}
}

// TestM06Newznab proves the configured Newznab arm admits an actual caps answer
// and query without fabricating an unadvertised capability, and that every
// provider refusal keeps its own explicit state.
func TestM06Newznab(t *testing.T) {
	t.Run("caps, search and RSS", newznabCapsAndSearch)
	t.Run("TestM06NewznabRefusals", newznabRefusals)
	t.Run("TestM06NewznabSemanticErrorBody", newznabSemanticErrorBody)
	t.Run("TestM06NewznabRestartConfigReuse", newznabRestartConfigReuse)
}

func newznabCapsAndSearch(t *testing.T) {
	source, _ := testSource(t)
	var capsCalls atomic.Int64
	var mu sync.Mutex
	var lastQuery map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastQuery = r.URL.Query()
		mu.Unlock()
		if r.URL.Query().Get("t") == "caps" {
			capsCalls.Add(1)
			_, _ = fmt.Fprint(w, newznabCapsVector)
			return
		}
		_, _ = fmt.Fprint(w, newznabFeedVector)
	}))
	defer srv.Close()
	captured := func() map[string][]string {
		mu.Lock()
		defer mu.Unlock()
		return lastQuery
	}
	saved := saveSourceKey(t, source, "news", "News", srv.URL)

	caps, status, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("caps: %v", err)
	}
	requireQuery(t, captured(), "t", "caps")
	requireQuery(t, captured(), "apikey", "secret-key")
	if caps.Protocol != "usenet" || caps.Representation != "newznab" || caps.Version != "0.1" {
		t.Fatalf("caps identity = %+v", caps)
	}
	if caps.PageLimit == nil || *caps.PageLimit != 60 || caps.PageDefault == nil || *caps.PageDefault != 25 {
		t.Fatalf("caps limits = %+v", caps)
	}
	if len(caps.Categories) != 5 || caps.Categories[0] != 2000 || caps.Categories[1] != 2040 || caps.Categories[4] != 5070 {
		t.Fatalf("caps categories = %v, want parents and subcategories", caps.Categories)
	}
	if modeState(caps, "movie") != "supported" || modeState(caps, "tv") != "supported" || modeState(caps, "text") != "supported" {
		t.Fatalf("caps modes = %+v", caps.SearchModes)
	}
	if modeState(caps, "audio") != "unsupported" || modeState(caps, "book") != "unsupported" {
		t.Fatalf("unadvertised mode inherited support: %+v", caps.SearchModes)
	}
	if status.State != "ok" || status.CapabilityRevision != 1 {
		t.Fatalf("status = %+v", status)
	}
	if capsCalls.Load() != 1 {
		t.Fatalf("caps physical calls = %d, want 1", capsCalls.Load())
	}

	enabled := enableSource(t, source, saved)
	if !enabled.Enabled || strings.Contains(enabled.Masked, "secret-key") || !strings.HasPrefix(enabled.Masked, "••••") {
		t.Fatalf("enabled view = %+v", enabled)
	}
	result, err := source.Search(t.Context(), enabled.ID, "the matrix")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("search result = %+v", result)
	}
	searchQuery := captured()
	requireQuery(t, searchQuery, "t", "search")
	requireQuery(t, searchQuery, "q", "the matrix")
	requireQuery(t, searchQuery, "extended", "1")
	requireQuery(t, searchQuery, "apikey", "secret-key")
	requireNoQuery(t, searchQuery, "limit")
	release := result.Releases[0]
	if release.Title != "The.Matrix.1999.1080p.BluRay" || release.SizeBytes != 1183105773 {
		t.Fatalf("release = %+v", release)
	}
	if release.ProviderIdentities.Movie == nil || release.ProviderIdentities.Movie.Value != 603 {
		t.Fatalf("identities = %+v", release.ProviderIdentities)
	}
	if release.Ref.SourceID != enabled.ID || release.Binding.Revision != enabled.ConfigRevision {
		t.Fatalf("binding = %+v", release)
	}
	if strings.Contains(enabled.Masked, "secret") || len([]rune(enabled.Masked)) != 8 {
		t.Fatalf("masked value = %q", enabled.Masked)
	}

	rss, err := source.RSS(t.Context(), enabled.ID, 30, nil)
	if err != nil {
		t.Fatalf("rss: %v", err)
	}
	if rss.State != "complete" || len(rss.Releases) != 1 {
		t.Fatalf("rss result = %+v", rss)
	}
	rssQuery := captured()
	requireQuery(t, rssQuery, "t", "search")
	requireQuery(t, rssQuery, "extended", "1")
	requireQuery(t, rssQuery, "limit", "100")
	requireQuery(t, rssQuery, "apikey", "secret-key")
	requireNoQuery(t, rssQuery, "q")
}

// TestM06UnsupportedSearchMode proves the finite search asks the stored caps
// about its own mode: a declared-unsupported movie mode is refused before any
// provider send, while the same answer's supported text and TV modes stay.
func TestM06UnsupportedSearchMode(t *testing.T) {
	var searches atomic.Int64
	capsBody := strings.Replace(newznabCapsVector, `<movie-search available="yes"`, `<movie-search available="no"`, 1)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, capsBody)
			return
		}
		searches.Add(1)
		_, _ = fmt.Fprint(w, newznabFeedVector)
	}))
	defer provider.Close()
	source, _ := testSource(t)
	saved := saveSourceKey(t, source, "news", "News", provider.URL)
	caps, _, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("caps: %v", err)
	}
	if modeState(caps, "movie") != "unsupported" || modeState(caps, "text") != "supported" || modeState(caps, "tv") != "supported" ||
		modeState(caps, "audio") != "unsupported" || modeState(caps, "book") != "unsupported" {
		t.Fatalf("caps modes = %+v", caps.SearchModes)
	}
	enabled := enableSource(t, source, saved)
	result, err := source.Search(t.Context(), enabled.ID, "the matrix")
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("search = %+v %v, want ErrCapabilityUnsupported", result, err)
	}
	if result.State == "complete" || len(result.Releases) != 0 {
		t.Fatalf("unsupported mode fabricated %+v", result)
	}
	if searches.Load() != 0 {
		t.Fatalf("provider got %d search calls, want none", searches.Load())
	}
}

// TestM06NewznabRefusals proves a provider auth, body, partial and unsupported
// answer each stays an explicit failure instead of a successful empty result.
func newznabRefusals(t *testing.T) {
	cases := []struct {
		name       string
		caps       string
		code       int
		wantTest   error
		wantReason string
	}{
		{name: "body credential refusal", caps: `<error code="100" description="bad key"/>`, code: 200, wantTest: ErrProviderAuth, wantReason: "provider_auth"},
		{name: "suspended account", caps: `<error code="102" description="suspended"/>`, code: 200, wantTest: ErrProviderAuth, wantReason: "provider_auth"},
		{name: "semantic body error", caps: `<error code="900" description="failed"/>`, code: 200, wantTest: ErrProviderBody, wantReason: "provider_body"},
		{name: "malformed document", caps: `<caps`, code: 200, wantTest: ErrProviderBody, wantReason: "provider_body"},
		{name: "partial caps", caps: `<caps><server version="0.1"/></caps>`, code: 200, wantTest: ErrProviderPartial, wantReason: "provider_partial"},
		{name: "foreign root", caps: `<rss><channel/></rss>`, code: 200, wantTest: ErrProviderBody, wantReason: "provider_body"},
		{name: "version over the bound", caps: `<caps><server version="` + strings.Repeat("v", maxProviderVersionBytes+1) + `"/><limits max="10"/></caps>`, code: 200, wantTest: ErrProviderBody, wantReason: "provider_body"},
		{name: "caps body over the bound", caps: strings.Repeat("x", maxCapsBodyBytes+1), code: 200, wantTest: ErrProviderBody, wantReason: "provider_body"},
		{name: "http unauthorized", caps: `nope`, code: 401},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			source, _ := testSource(t)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.code != http.StatusOK {
					http.Error(w, tc.caps, tc.code)
					return
				}
				_, _ = fmt.Fprint(w, tc.caps)
			}))
			defer srv.Close()
			saved := saveSourceKey(t, source, "news", "News", srv.URL)
			_, _, err := source.Test(t.Context(), saved.ID)
			if err == nil {
				t.Fatal("the refusal tested ok")
			}
			if tc.wantTest != nil && !errors.Is(err, tc.wantTest) {
				t.Fatalf("refusal = %v, want %v", err, tc.wantTest)
			}
			status, statusErr := source.Status(t.Context(), saved.ID)
			if statusErr != nil || status.State != "failed" || status.Reason == "" {
				t.Fatalf("failed status = %+v, %v", status, statusErr)
			}
			if tc.wantReason != "" && status.Reason != tc.wantReason {
				t.Fatalf("failed reason = %q, want %q", status.Reason, tc.wantReason)
			}
		})
	}
	// A caps answer that omits the searching element advertises no mode; the
	// answer is not turned into a fabricated supported set.
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<caps><server version="0.1"/><limits max="10"/></caps>`)
	}))
	defer srv.Close()
	saved := saveSourceKey(t, source, "news", "News", srv.URL)
	caps, _, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(caps.SearchModes) != 0 {
		t.Fatalf("absent searching fabricates modes: %+v", caps.SearchModes)
	}
}

// TestM06NewznabSemanticErrorBody proves an HTTP 200 provider body error or an
// HTML answer never becomes a completed empty search or RSS pass.
func newznabSemanticErrorBody(t *testing.T) {
	cases := []struct {
		body     string
		wantTest error
	}{
		{body: `<?xml version="1.0"?><error code="100" description="bad key"/>`, wantTest: ErrProviderAuth},
		{body: `<html><body>maintenance</body></html>`, wantTest: ErrProviderBody},
		{body: ``, wantTest: ErrProviderBody},
	}
	for _, tc := range cases {
		for _, mode := range []string{"search", "rss"} {
			t.Run(mode+" "+strings.TrimSpace(tc.body), func(t *testing.T) {
				source, _ := testSource(t)
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Query().Get("t") == "caps" {
						_, _ = fmt.Fprint(w, newznabCapsVector)
						return
					}
					_, _ = fmt.Fprint(w, tc.body)
				}))
				defer srv.Close()
				saved := enableSource(t, source, saveSourceKey(t, source, "news", "News", srv.URL))
				var result RSSResult
				var err error
				if mode == "search" {
					result, err = source.Search(t.Context(), saved.ID, "the matrix")
				} else {
					result, err = source.RSS(t.Context(), saved.ID, 30, nil)
				}
				if err == nil || !errors.Is(err, tc.wantTest) {
					t.Fatalf("body %q error = %v, want %v", tc.body, err, tc.wantTest)
				}
				if result.State == "complete" || len(result.Releases) != 0 {
					t.Fatalf("body %q fabricated %+v", tc.body, result)
				}
			})
		}
	}
}

// TestM06NewznabRestartConfigReuse proves a sealed credential and the admitted
// caps survive a reopen and drive the next real Test and query.
func newznabRestartConfigReuse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "store.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	client := outbound.New(outbound.Config{
		Slot:    func(ctx context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
	})
	srv, lastKey := newznabServer(newznabCapsVector, newznabFeedVector)
	defer srv.Close()
	source := New(db, client, secret.New(db, dir), Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	saved := enableSource(t, source, saveSourceKey(t, source, "news", "News", srv.URL))
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := New(reopened, client, secret.New(reopened, dir), Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	got, err := restarted.Get(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Key != "news" || !got.Enabled || got.Unreadable || got.Masked == "" {
		t.Fatalf("reopened source = %+v", got)
	}
	caps, status, err := restarted.Test(t.Context(), saved.ID)
	if err != nil || status.State != "ok" || caps.Version != "0.1" {
		t.Fatalf("reopened test = %+v %+v %v", caps, status, err)
	}
	if status.CapabilityRevision != 2 {
		t.Fatalf("caps revision = %d, want the next admitted revision", status.CapabilityRevision)
	}
	// Re-testing leaves the accepted configuration usable at its unchanged
	// revision, so the next query still runs.
	result, err := restarted.Search(t.Context(), saved.ID, "the matrix")
	if err != nil || result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("reopened search = %+v %v", result, err)
	}
	if key, _ := lastKey.Load().(string); key != "secret-key" {
		t.Fatalf("reopened provider request carried apikey %q, want the sealed key", key)
	}
}

// TestM06SecretQueryOrigins proves the query credential travels only to the
// configured origin: the caps and search requests there carry it, a redirect
// hop and a retained locator never do, and a refusal names no secret.
func TestM06SecretQueryOrigins(t *testing.T) {
	const secret = "secret-key"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, newznabCapsVector)
			return
		}
		http.Redirect(w, r, "https://feed.test/feed", http.StatusFound)
	}))
	defer provider.Close()
	providerURL, err := url.Parse(provider.URL)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []*url.URL
	wrap := func(next http.RoundTripper) http.RoundTripper {
		return grabRoundTrip(func(r *http.Request) (*http.Response, error) {
			mu.Lock()
			seen = append(seen, r.URL)
			mu.Unlock()
			// The hop is the other origin's: its formed request is observed here
			// without a dial, so the test never needs a second listener.
			if r.URL.Host != providerURL.Host {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"application/xml"}},
					Body:       io.NopCloser(strings.NewReader(newznabFeedVector)),
					Request:    r,
				}, nil
			}
			return next.RoundTrip(r)
		})
	}

	source, _ := testSourceWith(t, wrap)
	enabled := enableSource(t, source, saveSourceKey(t, source, "news", "News", provider.URL))
	if _, err := source.Search(t.Context(), enabled.ID, "the matrix"); err != nil {
		t.Fatalf("search: %v", err)
	}

	mu.Lock()
	captured := append([]*url.URL(nil), seen...)
	mu.Unlock()
	var foreign int
	for _, request := range captured {
		if request.Host == providerURL.Host {
			if key := request.Query().Get("apikey"); key != secret {
				t.Fatalf("%s carried apikey %q, want the sealed key", request.Path, key)
			}
			continue
		}
		foreign++
		if key := request.Query().Get("apikey"); key != "" {
			t.Fatalf("foreign request %s carried apikey %q", request.Host, key)
		}
	}
	if foreign == 0 {
		t.Fatal("the redirect hop was not observed")
	}
	if got := artifactLocator("https://peer.test/get/1?apikey=" + secret); strings.Contains(got, secret) {
		t.Fatalf("retained locator carried the secret: %q", got)
	}

	t.Run("refusal names no secret", func(t *testing.T) {
		source, _ := testSource(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, `<error code="100" description="bad key"/>`)
		}))
		defer srv.Close()
		saved := saveSourceKey(t, source, "news", "News", srv.URL)
		_, _, err := source.Test(t.Context(), saved.ID)
		if err == nil {
			t.Fatal("the refusal tested ok")
		}
		if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "apikey") {
			t.Fatalf("refusal rendered the secret: %v", err)
		}
	})
}

// modeState returns the recorded state of one mode, or "" when the answer did
// not mention it.
func modeState(caps Capabilities, mode string) string {
	for _, candidate := range caps.SearchModes {
		if candidate.Mode == mode {
			return candidate.State
		}
	}
	return ""
}
