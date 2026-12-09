package indexer

// The Torznab arm tests: a neutral recorded caps/feed pair, the exact wire units
// it carries, and the honest unknown/conflict/unsupported answers. No live
// provider is contacted.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const torznabCapsVector = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="2.0" title="Neutral Torznab"/>
  <limits max="100" default="50"/>
  <searching>
    <search available="yes" supportedParams="q"/>
    <tv-search available="yes" supportedParams="q,tvdbid,season,ep"/>
    <movie-search available="no" supportedParams="q,imdbid"/>
  </searching>
  <categories>
    <category id="2000" name="Movies"/>
    <category id="5000" name="TV"/>
    <category id="5070" name="TV/Anime"/>
  </categories>
</caps>`

const torznabFeedVector = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:torznab="http://torznab.com/schemas/2015/feed">
<channel>
<title>Neutral Torznab</title>
<item>
  <title>Torrent.Episode.2024.1080p</title>
  <link>https://peer.test/get/7.torrent</link>
  <guid>torrent-7</guid>
  <pubDate>Mon, 01 Jan 2024 00:00:00 +0000</pubDate>
  <enclosure url="https://peer.test/get/7.torrent" length="4294967296" type="application/x-bittorrent"/>
  <torznab:attr name="size" value="4294967296"/>
  <torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/>
  <torznab:attr name="seeders" value="7"/>
  <torznab:attr name="peers" value="7"/>
  <torznab:attr name="category" value="5070"/>
  <torznab:attr name="minimumratio" value="1.5"/>
  <torznab:attr name="minimumseedtime" value="3600"/>
</item>
<item>
  <title>Torrent.Unknown.2024.720p</title>
  <link>https://peer.test/get/8.torrent</link>
  <guid>torrent-8</guid>
  <enclosure url="https://peer.test/get/8.torrent" length="1000" type="application/x-bittorrent"/>
  <torznab:attr name="minimumratio" value="2.0"/>
  <torznab:attr name="minimumratio" value="2.5"/>
</item>
<item>
  <title>Torrent.Magnet.2024.2160p</title>
  <link>https://peer.test/get/9.torrent</link>
  <guid>torrent-9</guid>
  <torznab:attr name="magneturl" value="magnet:?xt=urn:btih:fedcba9876543210fedcba9876543210fedcba98"/>
</item>
</channel>
</rss>`

type torznabProvider struct {
	mu    sync.Mutex
	caps  string
	feed  string
	query map[string][]string
}

func (p *torznabProvider) lastQuery() map[string][]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.query
}

func newTorznabProvider(t *testing.T, caps, feed string) (*httptest.Server, *torznabProvider) {
	t.Helper()
	provider := &torznabProvider{caps: caps, feed: feed}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		provider.mu.Lock()
		provider.query = r.URL.Query()
		provider.mu.Unlock()
		if r.URL.Query().Get("apikey") != "secret-key" {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return
		}
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, provider.caps)
			return
		}
		_, _ = fmt.Fprint(w, provider.feed)
	}))
	t.Cleanup(srv.Close)
	return srv, provider
}

func saveTorznab(t *testing.T, source *Source, baseURL string) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "torrents", Name: "Torrents", Kind: "torznab", BaseURL: baseURL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// TestM06Torznab proves a real Torznab caps/query exchange records torrent
// modes, advertised categories including the provider's own anime label, and
// per-release hash/seed/ratio/seed-time evidence. Missing evidence stays
// unknown and a repeated attribute that disagrees is a conflict.
func TestM06Torznab(t *testing.T) {
	source, db := testSource(t)
	srv, provider := newTorznabProvider(t, torznabCapsVector, torznabFeedVector)
	saved := saveTorznab(t, source, srv.URL)
	caps, _, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("caps: %v", err)
	}
	if caps.Protocol != "torrent" || caps.Representation != "torznab" {
		t.Fatalf("protocol/representation = %q/%q", caps.Protocol, caps.Representation)
	}
	if modeState(caps, "text") != "supported" || modeState(caps, "tv") != "supported" || modeState(caps, "movie") != "unsupported" {
		t.Fatalf("modes = %+v", caps.SearchModes)
	}
	for _, mode := range caps.SearchModes {
		if mode.Mode == "text" && (len(mode.Params) != 1 || mode.Params[0] != "q") {
			t.Fatalf("text params = %v", mode.Params)
		}
	}
	if len(caps.AnimeCategories) != 1 || caps.AnimeCategories[0] != 5070 {
		t.Fatalf("anime categories = %v", caps.AnimeCategories)
	}
	if len(caps.CategoryNames) != len(caps.Categories) || caps.CategoryNames[2] != "TV/Anime" {
		t.Fatalf("category names = %v for %v", caps.CategoryNames, caps.Categories)
	}

	enableSource(t, source, saved)
	result, err := source.Search(t.Context(), saved.ID, "torrent episode")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 3 {
		t.Fatalf("search = %+v", result)
	}
	known := result.Releases[0]
	if known.Protocol != "torrent" || known.Torrent == nil {
		t.Fatalf("torrent evidence = %+v", known)
	}
	if known.Seeders.State != FactKnown || known.Seeders.Value != 7 || known.Peers.State != FactKnown || known.Peers.Value != 7 {
		t.Fatalf("seed counts = %+v %+v", known.Seeders, known.Peers)
	}
	if known.Torrent.Hash.State != FactKnown || known.Torrent.Hash.Value != "0123456789abcdef0123456789abcdef01234567" || known.Torrent.Hash.Source != "torznab" {
		t.Fatalf("hash = %+v", known.Torrent.Hash)
	}
	if known.Torrent.Category.State != FactKnown || known.Torrent.Category.Value != 5070 {
		t.Fatalf("category = %+v", known.Torrent.Category)
	}
	if known.Torrent.MinimumRatio.State != FactKnown || known.Torrent.MinimumRatio.Value != 1500 {
		t.Fatalf("ratio = %+v, want 1500 milli", known.Torrent.MinimumRatio)
	}
	// The wire attribute is seconds. A configured minute value would have made
	// this 3600, not 60; the retained fact keeps the wire unit.
	if known.Torrent.MinimumSeedTime.State != FactKnown || known.Torrent.MinimumSeedTime.Value != 3600 {
		t.Fatalf("seed time = %+v, want 3600 seconds", known.Torrent.MinimumSeedTime)
	}

	var stored string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetReleaseBySourceKey(t.Context(), storedb.GetReleaseBySourceKeyParams{
			SourceID: int64(saved.ID), Key: known.Key,
		})
		stored = row.Body
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var reloaded Release
	if err := json.Unmarshal([]byte(stored), &reloaded); err != nil {
		t.Fatal(err)
	}
	if reloaded.Torrent == nil || reloaded.Torrent.MinimumRatio.Value != 1500 || reloaded.Torrent.MinimumSeedTime.Value != 3600 {
		t.Fatalf("reloaded torrent facts = %+v", reloaded.Torrent)
	}

	unknown := result.Releases[1]
	if unknown.Torrent == nil || unknown.Seeders.State != FactUnknown || unknown.Peers.State != FactUnknown ||
		unknown.Torrent.Hash.State != FactUnknown || unknown.Torrent.Category.State != FactUnknown ||
		unknown.Torrent.MinimumSeedTime.State != FactUnknown {
		t.Fatalf("missing evidence became known: %+v", unknown)
	}
	if unknown.Torrent.MinimumRatio.State != FactConflict {
		t.Fatalf("repeated disagreeing ratio = %+v, want conflict", unknown.Torrent.MinimumRatio)
	}

	magnet := result.Releases[2]
	if magnet.Artifact == nil || magnet.Artifact.Kind != "magnet" {
		t.Fatalf("magnet artifact = %+v", magnet.Artifact)
	}
	query := provider.lastQuery()
	if firstValue(query, "t") != "search" || firstValue(query, "q") != "torrent episode" {
		t.Fatalf("query = %v, want a torrent text search", query)
	}
}

func firstValue(query map[string][]string, name string) string {
	if values := query[name]; len(values) > 0 {
		return values[0]
	}
	return ""
}

// TestM06TorznabUnsupported proves a Torznab text search is gated by its own
// advertised text mode: a provider that offers only movie search refuses the
// query instead of inheriting Usenet semantics or returning empty success.
func TestM06TorznabUnsupported(t *testing.T) {
	caps := strings.Replace(torznabCapsVector, `<search available="yes"`, `<search available="no"`, 1)
	source, _ := testSource(t)
	srv, provider := newTorznabProvider(t, caps, torznabFeedVector)
	saved := enableSource(t, source, saveTorznab(t, source, srv.URL))
	if _, err := source.Search(t.Context(), saved.ID, "episode"); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("search = %v, want ErrCapabilityUnsupported", err)
	}
	if got := firstValue(provider.lastQuery(), "t"); got == "search" {
		t.Fatalf("an unsupported query was sent (t=%q)", got)
	}
}

// TestM06TorznabBodyRefusal proves a credential error inside HTTP 200 stays an
// explicit refusal, never an accepted empty capability.
func TestM06TorznabBodyRefusal(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<?xml version="1.0"?><error code="100" description="Incorrect user credentials"/>`)
	}))
	defer srv.Close()
	_, _, err := source.Test(t.Context(), saveTorznab(t, source, srv.URL).ID)
	if !errors.Is(err, ErrProviderAuth) {
		t.Fatalf("caps refusal = %v, want ErrProviderAuth", err)
	}
}

// TestTorznabRatioMilli freezes the exact unit conversion: three fraction
// digits or an exact trailing zero are representable, anything else is unknown.
func TestTorznabRatioMilli(t *testing.T) {
	for _, c := range []struct {
		raw   string
		want  int64
		valid bool
	}{
		{"1.5", 1500, true},
		{"1.234", 1234, true},
		{"1.0000", 1000, true},
		{"2", 2000, true},
		{"0", 0, true},
		{".5", 500, true},
		{"1.2345", 0, false},
		{"-1", 0, false},
		{"+1", 0, false},
		{".", 0, false},
		{"", 0, false},
		{"1.2.3", 0, false},
	} {
		got, ok := ratioMilli(c.raw)
		if ok != c.valid || (ok && got != c.want) {
			t.Fatalf("ratioMilli(%q) = %d,%v want %d,%v", c.raw, got, ok, c.want, c.valid)
		}
	}
}

// TestTorznabInfoHash proves only a real v1/v2 hash is accepted; other provider
// text stays unknown.
func TestTorznabInfoHash(t *testing.T) {
	valid := []string{
		"0123456789abcdef0123456789abcdef01234567",
		strings.Repeat("a", 64),
		strings.Repeat("A", 40),
	}
	for _, hash := range valid {
		if got, ok := infoHash(hash); !ok || got != hash {
			t.Fatalf("infoHash(%q) = %q,%v", hash, got, ok)
		}
	}
	for _, hash := range []string{"", "deadbeef", strings.Repeat("g", 40), strings.Repeat("a", 41)} {
		if _, ok := infoHash(hash); ok {
			t.Fatalf("infoHash(%q) admitted", hash)
		}
	}
}

// TestTorrentFactsSourceAttributes proves every observed fact names the
// representation that carried it and the unknown ones name nothing.
func TestTorrentFactsSourceAttributes(t *testing.T) {
	facts := TorrentFacts{
		Hash:            KnownFact("0123456789abcdef0123456789abcdef01234567", "torznab"),
		Category:        Fact[int]{State: FactConflict},
		MinimumRatio:    KnownFact[int64](1500, "torznab"),
		MinimumSeedTime: UnknownFact[int64](),
	}.withSource("torznab")
	if facts.Hash.Source != "torznab" || facts.MinimumRatio.Source != "torznab" || facts.Category.Source != "torznab" {
		t.Fatalf("attribution = %+v", facts)
	}
	if facts.MinimumSeedTime.State != FactUnknown || facts.MinimumSeedTime.Source != "" {
		t.Fatalf("unknown seed time = %+v", facts.MinimumSeedTime)
	}
}
