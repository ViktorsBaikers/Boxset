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
    <category id="2000" name="Movies"><subcat id="2040" name="Movies/HD"/></category>
    <category id="5000" name="TV"/>
    <category id="5070" name="TV/Anime"><subcat id="5071" name="TV/Anime/Sub"/></category>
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
  <torznab:attr name="category" value="2000"/>
  <torznab:attr name="category" value="2040"/>
  <torznab:attr name="category" value="2000"/>
  <torznab:attr name="minimumratio" value="1.5"/>
  <torznab:attr name="minimumseedtime" value="3600"/>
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
<item>
  <title>Torrent.MagnetOnly.2024.2160p</title>
  <torznab:attr name="magneturl" value="magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"/>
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
	if len(caps.AnimeCategories) != 2 || caps.AnimeCategories[0] != 5070 || caps.AnimeCategories[1] != 5071 {
		t.Fatalf("anime categories = %v", caps.AnimeCategories)
	}
	if len(caps.CategoryNames) != len(caps.Categories) || caps.CategoryNames[3] != "TV/Anime" || caps.CategoryNames[4] != "TV/Anime/Sub" {
		t.Fatalf("category names = %v for %v", caps.CategoryNames, caps.Categories)
	}
	if len(caps.Categories) != 5 || caps.Categories[1] != 2040 {
		t.Fatalf("categories = %v, want flattened subcategories", caps.Categories)
	}

	enableSource(t, source, saved)
	result, err := source.Search(t.Context(), saved.ID, "torrent episode")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 4 {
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
	if len(known.Torrent.Categories) != 2 || known.Torrent.Categories[0] != 2000 || known.Torrent.Categories[1] != 2040 {
		t.Fatalf("categories = %v, want the distinct repeated list", known.Torrent.Categories)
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
		unknown.Torrent.Hash.State != FactUnknown || len(unknown.Torrent.Categories) != 0 ||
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
	const validMagnet = "magnet:?xt=urn:btih:fedcba9876543210fedcba9876543210fedcba98"
	var magnetArtifact storedb.ReleaseArtifact
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetReleaseArtifactForRelease(t.Context(), int64(magnet.Ref.ID))
		magnetArtifact = row
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if magnetArtifact.Locator != validMagnet {
		t.Fatalf("magnet locator = %q, want %q", magnetArtifact.Locator, validMagnet)
	}
	magnetOnly := result.Releases[3]
	if !strings.HasPrefix(magnetOnly.Key, "magnet:") || magnetOnly.Artifact == nil || magnetOnly.Artifact.Kind != "magnet" {
		t.Fatalf("magnet-only release = %+v", magnetOnly)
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

// TestM06TorznabNegativeSeedCounts proves a negative seeders/peers wire
// value is not evidence: it stays unknown, never a known negative count
// that reaches the query consumer as a real zero-or-worse tally.
func TestM06TorznabNegativeSeedCounts(t *testing.T) {
	feed := strings.Replace(torznabFeedVector, `<torznab:attr name="seeders" value="7"/>`, `<torznab:attr name="seeders" value="-1"/>`, 1)
	feed = strings.Replace(feed, `<torznab:attr name="peers" value="7"/>`, `<torznab:attr name="peers" value="-5"/>`, 1)
	source, _ := testSource(t)
	srv, _ := newTorznabProvider(t, torznabCapsVector, feed)
	saved := enableSource(t, source, saveTorznab(t, source, srv.URL))
	result, err := source.Search(t.Context(), saved.ID, "torrent episode")
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if len(result.Releases) == 0 {
		t.Fatalf("search = %+v", result)
	}
	first := result.Releases[0]
	if first.Seeders.State != FactUnknown || first.Peers.State != FactUnknown {
		t.Fatalf("negative seed counts became known: %+v %+v", first.Seeders, first.Peers)
	}
}

// TestTorznabCapsNameBudget proves a hostile caps answer cannot overflow the
// stored capability payload: long names become empty aligned placeholders and
// the whole answer stays a successful Test.
func TestTorznabCapsNameBudget(t *testing.T) {
	var caps strings.Builder
	caps.WriteString(`<?xml version="1.0"?><caps><server version="2.0"/><limits max="100" default="50"/>`)
	caps.WriteString(`<searching><search available="yes" supportedParams="q"/></searching><categories>`)
	for i := range maxCapabilityCategories {
		name := strings.Repeat("n", 120)
		switch i {
		case 0:
			name = strings.Repeat("x", maxCategoryNameBytes+1)
		case 1:
			name = strings.Repeat("y", maxCategoryNameBytes)
		}
		fmt.Fprintf(&caps, `<category id="%d" name="%s"/>`, i+1, name)
	}
	caps.WriteString(`</categories></caps>`)

	source, _ := testSource(t)
	srv, _ := newTorznabProvider(t, caps.String(), torznabFeedVector)
	parsed, _, err := source.Test(t.Context(), saveTorznab(t, source, srv.URL).ID)
	if err != nil {
		t.Fatalf("caps with long names failed: %v", err)
	}
	if len(parsed.Categories) != maxCapabilityCategories || len(parsed.CategoryNames) != len(parsed.Categories) {
		t.Fatalf("categories/names = %d/%d", len(parsed.Categories), len(parsed.CategoryNames))
	}
	if parsed.CategoryNames[0] != "" {
		t.Fatalf("an over-bound name survived: %d bytes", len(parsed.CategoryNames[0]))
	}
	if len(parsed.CategoryNames[1]) != maxCategoryNameBytes {
		t.Fatalf("a boundary name was dropped: %d bytes", len(parsed.CategoryNames[1]))
	}
	if used := categoryNameBytes(parsed.CategoryNames); used > maxCategoryNameBudget {
		t.Fatalf("name budget = %d, want <= %d", used, maxCategoryNameBudget)
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		t.Fatal(err)
	}
	if len(encoded) >= 64<<10 {
		t.Fatalf("capability payload = %d bytes, want below 64 KiB", len(encoded))
	}
}

// TestTorznabCapsPayloadBound proves JSON escaping cannot overflow the stored
// capability payload: labels are dropped and the Test still succeeds below the
// 64 KiB bound, never a store error.
func TestTorznabCapsPayloadBound(t *testing.T) {
	var params strings.Builder
	for i := range 64 {
		if i > 0 {
			params.WriteByte(',')
		}
		fmt.Fprintf(&params, "%064d", i)
	}
	var caps strings.Builder
	caps.WriteString(`<?xml version="1.0"?><caps><server version="2.0"/><limits max="100" default="50"/>`)
	fmt.Fprintf(&caps, `<searching><search available="yes" supportedParams="%s"/></searching><categories>`, params.String())
	for i := range maxCapabilityCategories {
		fmt.Fprintf(&caps, `<category id="%d" name="%s"/>`, i+1, strings.Repeat("&lt;", maxCategoryNameBytes))
	}
	caps.WriteString(`</categories></caps>`)

	source, db := testSource(t)
	srv, _ := newTorznabProvider(t, caps.String(), torznabFeedVector)
	saved := saveTorznab(t, source, srv.URL)
	parsed, _, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("escaped caps names failed: %v", err)
	}
	if len(parsed.CategoryNames) != 0 || len(parsed.AnimeCategories) != 0 {
		t.Fatalf("oversized labels survived: %d names", len(parsed.CategoryNames))
	}
	if len(parsed.Categories) != maxCapabilityCategories {
		t.Fatalf("categories dropped with labels: %d", len(parsed.Categories))
	}
	textParams := 0
	for _, mode := range parsed.SearchModes {
		if mode.Mode == "text" {
			textParams = len(mode.Params)
		}
	}
	if textParams != 64 {
		t.Fatalf("supported params = %d, want the admitted 64", textParams)
	}
	var payload string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
		payload = row.Payload
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(payload) >= maxCapabilityPayloadBytes {
		t.Fatalf("stored capability payload = %d bytes", len(payload))
	}
}

// TestTorznabCategoryBound proves one item cannot retain thousands of distinct
// categories: the list stops at the release-body bound and still persists.
func TestTorznabCategoryBound(t *testing.T) {
	var feed strings.Builder
	feed.WriteString(`<?xml version="1.0"?><rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>`)
	feed.WriteString(`<item><title>Many.Categories</title><link>https://peer.test/get/40.torrent</link><guid>many-40</guid>`)
	feed.WriteString(`<enclosure url="https://peer.test/get/40.torrent" length="10" type="application/x-bittorrent"/>`)
	for i := range 200 {
		fmt.Fprintf(&feed, `<torznab:attr name="category" value="%d"/>`, 1000+i)
	}
	feed.WriteString(`</item></channel></rss>`)

	source, db := testSource(t)
	srv, _ := newTorznabProvider(t, torznabCapsVector, feed.String())
	saved := enableSource(t, source, saveTorznab(t, source, srv.URL))
	result, err := source.Search(t.Context(), saved.ID, "many")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("search = %+v, %v", result, err)
	}
	release := result.Releases[0]
	if release.Torrent == nil || len(release.Torrent.Categories) != maxTorrentCategories {
		t.Fatalf("categories = %+v, want %d", release.Torrent, maxTorrentCategories)
	}
	if release.Torrent.Categories[0] != 1000 || release.Torrent.Categories[maxTorrentCategories-1] != 1063 {
		t.Fatalf("category order = %v, want 1000..1063", release.Torrent.Categories)
	}
	var body string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetReleaseBySourceKey(t.Context(), storedb.GetReleaseBySourceKeyParams{
			SourceID: int64(saved.ID), Key: release.Key,
		})
		body = row.Body
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(body) >= 64<<10 {
		t.Fatalf("release body = %d bytes", len(body))
	}
}

// TestTorznabMagnetValidity proves a malformed or oversized magnet never
// replaces a valid torrent link: the release stays grabbable from that link.
func TestTorznabMagnetValidity(t *testing.T) {
	longMagnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567" + strings.Repeat("&tr=x", 200)
	feed := `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel>
<title>Neutral Torznab</title>
<item><title>Bad.Magnet</title><link>https://peer.test/get/30.torrent</link><guid>bad-30</guid>
<enclosure url="https://peer.test/get/30.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:not-a-hash"/></item>
<item><title>Long.Magnet</title><link>https://peer.test/get/31.torrent</link><guid>bad-31</guid>
<enclosure url="https://peer.test/get/31.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="` + strings.ReplaceAll(longMagnet, "&", "&amp;") + `"/></item>
<item><title>Bad.V2.Magnet</title><link>https://peer.test/get/32.torrent</link><guid>bad-32</guid>
<enclosure url="https://peer.test/get/32.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="magnet:?xt=urn:btmh:zzz"/></item>
<item><title>Not.A.Magnet</title><link>https://peer.test/get/33.torrent</link><guid>bad-33</guid>
<enclosure url="https://peer.test/get/33.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="https://peer.test/not-a-magnet"/></item>
<item><title>Valid.V2.Magnet</title><link>https://peer.test/get/34.torrent</link><guid>bad-34</guid>
<enclosure url="https://peer.test/get/34.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="magnet:?xt=urn:btmh:1220` + strings.Repeat("ab", 32) + `"/></item>
<item><title>Short.V2.Magnet</title><link>https://peer.test/get/35.torrent</link><guid>bad-35</guid>
<enclosure url="https://peer.test/get/35.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="magnet:?xt=urn:btmh:1220` + strings.Repeat("cd", 20) + `"/></item>
<item><title>Base32.Magnet</title><link>https://peer.test/get/36.torrent</link><guid>bad-36</guid>
<enclosure url="https://peer.test/get/36.torrent" length="10" type="application/x-bittorrent"/>
<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:abcdefghijklmnopqrstuvwxyz234567"/></item>
</channel></rss>`
	source, db := testSource(t)
	srv, _ := newTorznabProvider(t, torznabCapsVector, feed)
	saved := enableSource(t, source, saveTorznab(t, source, srv.URL))
	result, err := source.Search(t.Context(), saved.ID, "bad magnet")
	if err != nil || len(result.Releases) != 7 {
		t.Fatalf("search = %+v, %v", result, err)
	}
	validV2 := "magnet:?xt=urn:btmh:1220" + strings.Repeat("ab", 32)
	const base32Magnet = "magnet:?xt=urn:btih:abcdefghijklmnopqrstuvwxyz234567"
	for i, release := range result.Releases {
		wantKind := "torrent"
		wantLocator := fmt.Sprintf("https://peer.test/get/%d.torrent", 30+i)
		switch i {
		case 4:
			wantKind, wantLocator = "magnet", validV2
		case 6:
			wantKind, wantLocator = "magnet", base32Magnet
		}
		var artifact storedb.ReleaseArtifact
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetReleaseArtifactForRelease(t.Context(), int64(release.Ref.ID))
			artifact = row
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if artifact.Kind != wantKind || artifact.Locator != wantLocator {
			t.Fatalf("release %d artifact = %+v, want %s %q", i, artifact, wantKind, wantLocator)
		}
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
		if got, ok := infoHash(hash); !ok || got != strings.ToLower(hash) {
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
		Categories:      []int{2000, 2040},
		MinimumRatio:    KnownFact[int64](1500, "torznab"),
		MinimumSeedTime: UnknownFact[int64](),
	}.withSource("torznab")
	if facts.Hash.Source != "torznab" || facts.MinimumRatio.Source != "torznab" {
		t.Fatalf("attribution = %+v", facts)
	}
	if facts.MinimumSeedTime.State != FactUnknown || facts.MinimumSeedTime.Source != "" {
		t.Fatalf("unknown seed time = %+v", facts.MinimumSeedTime)
	}
	// A known zero is a real observation, not an absent one.
	encoded, err := json.Marshal(KnownFact[int64](0, "torznab"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"value":0`) {
		t.Fatalf("known zero dropped its value: %s", encoded)
	}
	encoded, err = json.Marshal(UnknownFact[int64]())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"value"`) {
		t.Fatalf("unknown fact gained a value: %s", encoded)
	}
}
