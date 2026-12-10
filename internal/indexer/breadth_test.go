package indexer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// schemaCapsVector is one neutral caps answer with a page default and a movie
// taxonomy, so the provider schema test reads the same admitted shape a real
// Newznab source produces.
const schemaCapsVector = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="0.1" title="Neutral Newznab"/>
  <limits max="60" default="25"/>
  <searching>
    <search available="yes" supportedParams="q"/>
    <tv-search available="yes" supportedParams="q,rid,season,ep"/>
    <movie-search available="yes" supportedParams="q,imdbid"/>
  </searching>
  <categories><category id="2000" name="Movies"/><category id="5070" name="Anime"/></categories>
</caps>`

// schemaFeedVector is one neutral release answer that carries every retained
// field, including an identifier above 2^53 that must not be truncated.
const schemaFeedVector = `<?xml version="1.0" encoding="UTF-8"?>
<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/">
<channel>
<title>Schema Indexer</title>
<item>
  <title>Schema.Movie.2024.2160p</title>
  <link>https://peer.test/get/2</link>
  <guid>schema-2</guid>
  <pubDate>Tue, 02 Jan 2024 03:04:05 +0000</pubDate>
  <enclosure url="https://peer.test/get/2" length="987654321" type="application/x-nzb"/>
  <newznab:attr name="size" value="987654321"/>
  <newznab:attr name="tmdbid" value="9007199254740993"/>
  <newznab:attr name="imdbid" value="tt0000002"/>
  <newznab:attr name="languages" value="en,fr"/>
  <newznab:attr name="indexerflags" value="freeleech"/>
</item>
</channel>
</rss>`

// TestM06ProviderSchema proves the canonical provider value survives Test,
// search, persistence and reload with every typed field and its provenance.
// A missing seeder/peer count stays unknown; it never becomes zero.
func TestM06ProviderSchema(t *testing.T) {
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
	source := New(db, client, secret.New(db, dir), Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, schemaCapsVector)
			return
		}
		_, _ = fmt.Fprint(w, schemaFeedVector)
	}))
	defer srv.Close()
	saved := enableSource(t, source, saveSourceKey(t, source, "schema", "Schema Indexer", srv.URL))
	caps, _, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatalf("caps: %v", err)
	}
	result, err := source.Search(t.Context(), saved.ID, "schema movie")
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("search = %+v, %v", result, err)
	}
	release := result.Releases[0]
	if release.Protocol != "usenet" || caps.Representation != "newznab" || release.Protocol == caps.Representation {
		t.Fatalf("protocol %q versus representation %q", release.Protocol, caps.Representation)
	}
	if release.Torrent != nil {
		t.Fatalf("a Newznab release carried torrent facts: %+v", release.Torrent)
	}
	if release.ProviderIdentities.Movie == nil || release.ProviderIdentities.Movie.Value != 9007199254740993 {
		t.Fatalf("a provider id above 2^53 was truncated: %+v", release.ProviderIdentities.Movie)
	}
	if release.ProviderIdentities.Movie.State != FactKnown || release.ProviderIdentities.Movie.Source != "newznab" {
		t.Fatalf("movie provenance = %+v", release.ProviderIdentities.Movie)
	}
	if release.ProviderIdentities.IMDB == nil || release.ProviderIdentities.IMDB.Value != "tt0000002" {
		t.Fatalf("imdb identity = %+v", release.ProviderIdentities.IMDB)
	}
	if release.Seeders.State != FactUnknown || release.Peers.State != FactUnknown {
		t.Fatalf("missing counts became known: %+v %+v", release.Seeders, release.Peers)
	}
	if len(release.Languages) != 2 || release.Languages[0] != "en" || len(release.IndexerFlags) != 1 || release.IndexerFlags[0] != "freeleech" {
		t.Fatalf("flags/languages = %v %v", release.IndexerFlags, release.Languages)
	}
	if release.SizeBytes != 987654321 || release.Published == 0 || release.AgeDays <= 0 {
		t.Fatalf("size/date/age = %d %d %d", release.SizeBytes, release.Published, release.AgeDays)
	}
	if release.RetainedIndexerName() != "Schema Indexer" || !release.Binding.Valid() || release.Binding.IndexerID != "schema" {
		t.Fatalf("binding = %+v name %q", release.Binding, release.RetainedIndexerName())
	}

	var stored storedb.ReleaseCache
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetReleaseBySourceKey(t.Context(), storedb.GetReleaseBySourceKeyParams{
			SourceID: int64(saved.ID), Key: release.Key,
		})
		stored = row
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var reloaded Release
	if err := json.Unmarshal([]byte(stored.Body), &reloaded); err != nil {
		t.Fatal(err)
	}
	if reloaded.ProviderIdentities.Movie == nil || reloaded.ProviderIdentities.Movie.Value != 9007199254740993 {
		t.Fatalf("reloaded identities = %+v", reloaded.ProviderIdentities)
	}
	if reloaded.SizeBytes != release.SizeBytes || reloaded.Protocol != release.Protocol || reloaded.Seeders.State != FactUnknown {
		t.Fatalf("reloaded release = %+v", reloaded)
	}
	var capability storedb.IndexerCapability
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
		capability = row
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var storedCaps Capabilities
	if err := json.Unmarshal([]byte(capability.Payload), &storedCaps); err != nil {
		t.Fatal(err)
	}
	if storedCaps.Version != "0.1" || storedCaps.PageDefault == nil || *storedCaps.PageDefault != 25 {
		t.Fatalf("stored caps = %+v", storedCaps)
	}
	if len(storedCaps.Categories) != 2 || storedCaps.Categories[1] != 5070 {
		t.Fatalf("stored categories = %v", storedCaps.Categories)
	}
	if len(storedCaps.CategoryNames) != 0 || len(storedCaps.AnimeCategories) != 0 {
		t.Fatalf("a Newznab caps answer gained torrent category labels: %+v", storedCaps)
	}
	if storedCaps.Representation != capability.Representation || storedCaps.Protocol != capability.Protocol {
		t.Fatalf("capability row disagrees with payload: %+v", capability)
	}

	t.Run("btn representation dispatch and stored capability", func(t *testing.T) {
		captured := &btnCaptured{}
		sends := 0
		srv := btnServer(t, captured, func(id int64, offset int) string {
			sends++
			return fmt.Sprintf(`{"id":%d,"result":{"results":"0"}}`, id)
		})
		defer srv.Close()
		source, db := btnTestSource(t)
		saved := saveBTN(t, source, srv.URL)
		caps, _, err := source.Test(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		enabled := enableBTN(t, source, saved)
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || result.State != "complete" {
			t.Fatalf("dispatched btn search = %+v err %v, want a complete BTN answer", result, err)
		}
		if sends != 3 {
			t.Fatalf("sends = %d, want the two BTN Tests plus the dispatched search", sends)
		}
		if captured.method != "POST" || strings.Contains(captured.query, "apikey") || strings.Contains(captured.query, "secret-key") {
			t.Fatalf("btn search reached the feed path: method %s query %q", captured.method, captured.query)
		}
		if string(captured.search) != `"neutral"` {
			t.Fatalf("btn search form = %s", captured.search)
		}
		var capability storedb.IndexerCapability
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
			capability = row
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var storedCaps Capabilities
		if err := json.Unmarshal([]byte(capability.Payload), &storedCaps); err != nil {
			t.Fatal(err)
		}
		if storedCaps.Representation != "btn" || caps.Representation != "btn" || capability.Representation != "btn" {
			t.Fatalf("representation = %q %q", storedCaps.Representation, capability.Representation)
		}
		if storedCaps.Protocol != "torrent" || storedCaps.Version != "1.1.1" {
			t.Fatalf("stored caps = %+v", storedCaps)
		}
		untested, _ := btnTestSource(t)
		raw := saveBTN(t, untested, srv.URL)
		before := sends
		if _, err := untested.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested btn search err = %v, want ErrSourceDisabled", err)
		}
		if sends != before {
			t.Fatal("untested btn search was sent")
		}
	})

	t.Run("filelist representation dispatch and stored capability", func(t *testing.T) {
		captured := &filelistCaptured{}
		srv := filelistServer(t, captured, func(q url.Values) (int, string) { return 0, `[]` })
		defer srv.Close()
		source, db := filelistTestSource(t)
		saved := saveFileList(t, source, srv.URL)
		caps, _, err := source.Test(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		enabled := enableFileList(t, source, saved)
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || result.State != "complete" {
			t.Fatalf("dispatched filelist search = %+v err %v, want a complete FileList answer", result, err)
		}
		if captured.path != "/api.php" || captured.query.Get("action") != "search-torrents" {
			t.Fatalf("filelist search reached the feed path: %s %s", captured.path, captured.raw)
		}
		if captured.auth != fileListWantAuth || strings.Contains(captured.raw, "apikey") {
			t.Fatalf("filelist search credential placement wrong: auth %q query %q", captured.auth, captured.raw)
		}
		var capability storedb.IndexerCapability
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
			capability = row
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var storedCaps Capabilities
		if err := json.Unmarshal([]byte(capability.Payload), &storedCaps); err != nil {
			t.Fatal(err)
		}
		if storedCaps.Representation != "filelist" || caps.Representation != "filelist" || capability.Representation != "filelist" {
			t.Fatalf("representation = %q %q", storedCaps.Representation, capability.Representation)
		}
		if storedCaps.Protocol != "torrent" {
			t.Fatalf("stored caps = %+v", storedCaps)
		}
		rawSource, _ := filelistTestSource(t)
		raw := saveFileList(t, rawSource, srv.URL)
		before := captured.count
		if _, err := rawSource.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested filelist search err = %v, want ErrSourceDisabled", err)
		}
		if captured.count != before {
			t.Fatal("untested filelist search was sent")
		}
	})

	t.Run("hdbit representation dispatch and stored capability", func(t *testing.T) {
		captured := &hdbitCaptured{}
		srv := hdbitServer(t, captured, func(body string) (int, string) { return 0, hdbitEnvelope() })
		defer srv.Close()
		source, db := hdbitTestSource(t)
		saved := saveHDBits(t, source, srv.URL)
		caps, _, err := source.Test(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		enabled := enableHDBits(t, source, saved)
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || result.State != "complete" {
			t.Fatalf("dispatched hdbit search = %+v err %v, want a complete HDBits answer", result, err)
		}
		if captured.method != "POST" || captured.path != "/api/torrents" {
			t.Fatalf("hdbit search reached the feed path: %s %s", captured.method, captured.path)
		}
		if captured.auth != hdbitWantAuth || strings.Contains(captured.raw, "apikey") || strings.Contains(captured.body, hdbitPass) {
			t.Fatalf("hdbit search credential placement wrong: auth %q query %q body %q", captured.auth, captured.raw, captured.body)
		}
		var capability storedb.IndexerCapability
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
			capability = row
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var storedCaps Capabilities
		if err := json.Unmarshal([]byte(capability.Payload), &storedCaps); err != nil {
			t.Fatal(err)
		}
		if storedCaps.Representation != "hdbit" || caps.Representation != "hdbit" || capability.Representation != "hdbit" {
			t.Fatalf("representation = %q %q", storedCaps.Representation, capability.Representation)
		}
		if storedCaps.Protocol != "torrent" {
			t.Fatalf("stored caps = %+v", storedCaps)
		}
		rawSource, _ := hdbitTestSource(t)
		raw := saveHDBits(t, rawSource, srv.URL)
		before := captured.count
		if _, err := rawSource.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested hdbit search err = %v, want ErrSourceDisabled", err)
		}
		if captured.count != before {
			t.Fatal("untested hdbit search was sent")
		}
	})

	t.Run("ptp representation dispatch and stored capability", func(t *testing.T) {
		captured := &ptpCaptured{}
		srv := ptpServer(t, captured, func(q url.Values) (int, string) { return 0, ptpEnvelope(0) })
		defer srv.Close()
		source, db := ptpTestSource(t)
		saved := savePTP(t, source, srv.URL)
		caps, _, err := source.Test(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		enabled := enablePTP(t, source, saved)
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || result.State != "complete" {
			t.Fatalf("dispatched ptp search = %+v err %v, want a complete PassThePopcorn answer", result, err)
		}
		if captured.method != "GET" || captured.path != "/torrents.php" || captured.query.Get("action") != "advanced" {
			t.Fatalf("ptp search reached the feed path: %s %s %s", captured.method, captured.path, captured.raw)
		}
		if captured.auth != ptpWantAuth || strings.Contains(captured.raw, "apikey") || strings.Contains(captured.raw, ptpPass) {
			t.Fatalf("ptp search credential placement wrong: auth %q query %q", captured.auth, captured.raw)
		}
		var capability storedb.IndexerCapability
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
			capability = row
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var storedCaps Capabilities
		if err := json.Unmarshal([]byte(capability.Payload), &storedCaps); err != nil {
			t.Fatal(err)
		}
		if storedCaps.Representation != "ptp" || caps.Representation != "ptp" || capability.Representation != "ptp" {
			t.Fatalf("representation = %q %q", storedCaps.Representation, capability.Representation)
		}
		if storedCaps.Protocol != "torrent" {
			t.Fatalf("stored caps = %+v", storedCaps)
		}
		rawSource, _ := ptpTestSource(t)
		raw := savePTP(t, rawSource, srv.URL)
		before := captured.count
		if _, err := rawSource.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested ptp search err = %v, want ErrSourceDisabled", err)
		}
		if captured.count != before {
			t.Fatal("untested ptp search was sent")
		}
	})

	t.Run("torrentpotato representation dispatch and stored capability", func(t *testing.T) {
		captured := &potatoCaptured{}
		srv := potatoServer(t, captured, func(q url.Values) (int, string) { return 0, potatoEnvelope(potatoEntry(int64(9), nil)) })
		defer srv.Close()
		source, db := potatoTestSource(t)
		saved := savePotato(t, source, srv.URL)
		caps, _, err := source.Test(t.Context(), saved.ID)
		if err != nil {
			t.Fatal(err)
		}
		enabled := enablePotato(t, source, saved)
		result, err := source.Search(t.Context(), enabled.ID, "neutral")
		if err != nil || result.State != "complete" {
			t.Fatalf("dispatched torrentpotato search = %+v err %v, want a complete TorrentPotato answer", result, err)
		}
		if captured.method != "GET" || captured.path != "/" || captured.query.Get("search") != "neutral" {
			t.Fatalf("torrentpotato search reached the feed path: %s %s %s", captured.method, captured.path, captured.raw)
		}
		if captured.auth != potatoWantAuth || strings.Contains(captured.raw, "apikey") || strings.Contains(captured.raw, potatoPass) {
			t.Fatalf("torrentpotato search credential placement wrong: auth %q query %q", captured.auth, captured.raw)
		}
		if len(result.Releases) != 1 || result.Releases[0].SizeBytes != 2097152 {
			t.Fatalf("dispatched releases = %+v, want one exact binary-converted row", result.Releases)
		}
		var capability storedb.IndexerCapability
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			row, err := storedb.New(tx).GetIndexerCapability(t.Context(), int64(saved.ID))
			capability = row
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var storedCaps Capabilities
		if err := json.Unmarshal([]byte(capability.Payload), &storedCaps); err != nil {
			t.Fatal(err)
		}
		if storedCaps.Representation != "torrentpotato" || caps.Representation != "torrentpotato" || capability.Representation != "torrentpotato" {
			t.Fatalf("representation = %q %q", storedCaps.Representation, capability.Representation)
		}
		if storedCaps.Protocol != "torrent" || storedCaps.SizeUnit != potatoBinaryProfile.SizeUnit || storedCaps.SourceContractDigest != potatoBinaryProfile.SourceContractDigest {
			t.Fatalf("stored caps = %+v", storedCaps)
		}
		rawSource, _ := potatoTestSource(t)
		raw := savePotato(t, rawSource, srv.URL)
		before := captured.count
		if _, err := rawSource.Search(t.Context(), raw.ID, "neutral"); !errors.Is(err, ErrSourceDisabled) {
			t.Fatalf("untested torrentpotato search err = %v, want ErrSourceDisabled", err)
		}
		if captured.count != before {
			t.Fatal("untested torrentpotato search was sent")
		}
	})
}
