package indexer

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/decode"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func testSource(t *testing.T) (*Source, *store.DB) {
	t.Helper()
	return testSourceWith(t, nil)
}

func testSourceWith(t *testing.T, wrap func(http.RoundTripper) http.RoundTripper) (*Source, *store.DB) {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot:      func(context.Context) (func(), error) { return func() {}, nil },
		Version:   "test",
		Transport: wrap,
	})
	return New(db, client, secret.New(db, t.TempDir()), Config{Now: func() time.Time { return time.Unix(1000, 0) }}), db
}

type grabRoundTrip func(*http.Request) (*http.Response, error)

func (f grabRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func saveSource(t *testing.T, source *Source, baseURL string, enabled bool) Indexer {
	t.Helper()
	in := SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: baseURL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60,
		GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := source.Save(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if !enabled {
		return saved
	}
	// A source becomes usable only after a successful Test at its current
	// configuration revision; these transport tests seed that health directly.
	if err := source.db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
	saved, err = source.Save(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

const capsXML = `<caps><server version="1.0"/><limits max="100"/><categories><category id="2000" name="Movies"/></categories></caps>`

const feedXML = `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<title>News Indexer</title>
<item><title>Good.Movie.2024.1080p</title><link>https://peer/1</link><guid>g-1</guid><pubDate>Mon, 01 Jan 2024 00:00:00 +0000</pubDate>
<enclosure url="https://peer/1" length="1000" type="application/x-nzb"/>
<newznab:attr name="size" value="1000"/><newznab:attr name="seeders" value="4"/><newznab:attr name="peers" value="9"/><newznab:attr name="age" value="7"/><newznab:attr name="tmdbid" value="603"/><newznab:attr name="imdbid" value="tt0133093"/><newznab:attr name="tvdbid" value="77"/><newznab:attr name="languages" value="en,fr"/><newznab:attr name="indexerflags" value="freeleech"/></item>
<item><title>Bad Item</title></item>
<item><title>Second.Movie.2024.720p</title><link>https://peer/2</link><guid>g-2</guid></item>
</channel></rss>`

// TestIndexer proves Save/List/Test persist the configured source, its sealed
// key and the admitted capability, and that a failed Test never enables.
func TestIndexer(t *testing.T) {
	source, _ := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Query().Get("apikey") != "secret-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, capsXML)
	}))
	defer srv.Close()

	saved := saveSource(t, source, srv.URL, false)
	if saved.Key != "news" || saved.Masked != "••••-key" || !strings.HasPrefix(saved.Masked, "••••") {
		t.Fatalf("saved = %+v", saved)
	}
	list, err := source.List(t.Context())
	if err != nil || len(list) != 1 || list[0].ID != saved.ID {
		t.Fatalf("list = %+v, %v", list, err)
	}
	caps, status, err := source.Test(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if caps.Protocol != "usenet" || caps.Representation != "newznab" || caps.PageLimit == nil || *caps.PageLimit != 100 {
		t.Fatalf("caps = %+v", caps)
	}
	if status.State != "ok" || status.CapabilityRevision != 1 {
		t.Fatalf("status = %+v", status)
	}
	if calls.Load() != 1 {
		t.Fatalf("caps calls = %d", calls.Load())
	}

	// A failed test records failed and an enable request refuses.
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusInternalServerError)
	}))
	defer failSrv.Close()
	failed := saveSourceKey(t, source, "bad", "Bad", failSrv.URL)
	if _, _, err := source.Test(t.Context(), failed.ID); err == nil {
		t.Fatal("a 500 caps answer tested ok")
	}
	status, err = source.Status(t.Context(), failed.ID)
	if err != nil || status.State != "failed" {
		t.Fatalf("failed status = %+v, %v", status, err)
	}
	got, err := source.Get(t.Context(), failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Save(t.Context(), SaveInput{
		ID: got.ID, Key: got.Key, Name: got.Name, Kind: got.Kind, BaseURL: got.BaseURL, APIPath: got.APIPath,
		Enabled: true, APILimit: got.APILimit, APIWindowSeconds: got.APIWindowSeconds,
		GrabLimit: got.GrabLimit, GrabWindowSeconds: got.GrabWindowSeconds, ExpectedRevision: got.ConfigRevision,
	}); err == nil {
		t.Fatal("a failed Test enabled the source")
	}
}

func saveSourceKey(t *testing.T, source *Source, key, name, baseURL string) Indexer {
	t.Helper()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: key, Name: name, Kind: "newznab", BaseURL: baseURL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

// TestHostileFeed proves a malformed item is skipped while good items are
// retained, and a malformed document fails only the source.
func TestHostileFeed(t *testing.T) {
	source, _ := testSource(t)
	body := feedXML
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	result, err := source.RSS(t.Context(), saved.ID, 30, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Releases) != 2 {
		t.Fatalf("releases = %+v, want the two good items", result.Releases)
	}
	first := result.Releases[0]
	if first.Title != "Good.Movie.2024.1080p" || first.ProviderIdentities.Movie == nil || first.ProviderIdentities.Movie.Value != 603 {
		t.Fatalf("first = %+v", first)
	}
	if first.RetainedIndexerName() != "News Indexer" {
		t.Fatalf("retained name = %q", first.RetainedIndexerName())
	}
	if first.SizeBytes != 1000 || first.Ref.ID == 0 || first.Ref.SourceID != saved.ID {
		t.Fatalf("first ref/size = %+v", first)
	}

	body = `<rss><channel><item><title>unclosed`
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err == nil {
		t.Fatal("a malformed document completed")
	}

	// A disabled campaign sends nothing.
	if _, err := source.RSS(t.Context(), saved.ID, 0, nil); err == nil {
		t.Fatal("a zero RSS setting sent")
	}
}

// TestRSSFeedPageIndependentOfInterval proves the RSS request keeps the fixed
// feed page size while the saved sync interval changes.
func TestRSSFeedPageIndependentOfInterval(t *testing.T) {
	source, _ := testSource(t)
	var limits []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limits = append(limits, r.URL.Query().Get("limit"))
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	for _, minutes := range []int{5, 30} {
		if _, err := source.RSS(t.Context(), saved.ID, minutes, nil); err != nil {
			t.Fatalf("interval %d: %v", minutes, err)
		}
	}
	if len(limits) != 2 || limits[0] != strconv.Itoa(rssFeedPage) || limits[1] != strconv.Itoa(rssFeedPage) {
		t.Fatalf("feed page sizes = %v, want the fixed %d", limits, rssFeedPage)
	}
}

// TestRSS proves a replay adds no duplicate release and the attempt ledger keeps
// the reserved physical exchange.
func TestRSS(t *testing.T) {
	source, db := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err != nil {
		t.Fatal(err)
	}
	var releases int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM release_cache`).Scan(&releases)
	}); err != nil {
		t.Fatal(err)
	}
	if releases != 2 {
		t.Fatalf("release rows = %d, want two distinct releases", releases)
	}
	var firstSearch, firstQuery, firstRevision, firstArtifact, artifacts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT search_id, query_id, revision, artifact_id FROM release_cache ORDER BY id LIMIT 1`).
			Scan(&firstSearch, &firstQuery, &firstRevision, &firstArtifact); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM release_artifact`).Scan(&artifacts)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err != nil {
		t.Fatal(err)
	}
	var search, query, revision, artifact int64
	var body string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT search_id, query_id, revision, artifact_id, body FROM release_cache ORDER BY id LIMIT 1`).
			Scan(&search, &query, &revision, &artifact, &body); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM release_artifact`).Scan(&artifacts)
	}); err != nil {
		t.Fatal(err)
	}
	if search != firstSearch || query != firstQuery || revision != firstRevision || artifact != firstArtifact {
		t.Fatalf("replay rewrote the retained binding: %d/%d/%d/%d, want %d/%d/%d/%d", search, query, revision, artifact, firstSearch, firstQuery, firstRevision, firstArtifact)
	}
	if artifacts != 2 {
		t.Fatalf("release artifacts = %d after replay, want the two retained", artifacts)
	}
	var retained Release
	if err := json.Unmarshal([]byte(body), &retained); err != nil {
		t.Fatal(err)
	}
	if retained.Ref.SearchID != SearchID(firstSearch) || retained.Ref.QueryID != QueryID(firstQuery) || retained.Ref.Revision != firstRevision || retained.Ref.ID == 0 {
		t.Fatalf("retained body ref = %+v, want the immutable stored ref", retained.Ref)
	}
	var attempts int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 {
		t.Fatalf("physical attempts = %d, want one reserved per passive send", attempts)
	}
}

// TestProwlarrPull proves a pull creates sources and a replay adds none.
func TestProwlarrPull(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "prowlarr-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `[{"name":"Imported","implementation":"Newznab","fields":[
			{"name":"baseUrl","value":"http://indexer.test"},
			{"name":"apiPath","value":"/api"},
			{"name":"apiKey","value":"imported-key"}]}]`)
	}))
	defer srv.Close()
	pulled, err := source.Pull(t.Context(), PullRequest{BaseURL: srv.URL, APIKey: "prowlarr-key"})
	if err != nil {
		t.Fatal(err)
	}
	if pulled.Added != 1 || len(pulled.Sources) != 1 || pulled.Sources[0].Name != "Imported" {
		t.Fatalf("pull = %+v", pulled)
	}
	again, err := source.Pull(t.Context(), PullRequest{BaseURL: srv.URL, APIKey: "prowlarr-key"})
	if err != nil {
		t.Fatal(err)
	}
	if again.Added != 0 || again.Skipped != 1 {
		t.Fatalf("replayed pull = %+v, want no duplicate", again)
	}
}

// TestSkippedItemKeepsReason proves one oversized item neither fails the batch nor
// disappears without a structured reason.
func TestSkippedItemKeepsReason(t *testing.T) {
	source, db := testSource(t)
	long := strings.Repeat("A", maxItemTitleBytes+1)
	body := `<rss><channel>
<item><title>` + long + `</title><link>https://peer/long</link></item>
<item><title>Good.Movie.2024.1080p</title><link>https://peer/1</link><guid>g-1</guid></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, body)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	result, err := source.RSS(t.Context(), saved.ID, 30, nil)
	if err != nil || len(result.Releases) != 1 {
		t.Fatalf("rss = %+v, %v, want the one good item", result, err)
	}
	var reason string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT reason FROM indexer_query ORDER BY id DESC LIMIT 1`).Scan(&reason)
	}); err != nil {
		t.Fatal(err)
	}
	if reason != "item_title_too_long" {
		t.Fatalf("skip reason = %q", reason)
	}
}

// TestBeforeSendRefusesEditedSource proves a configuration edit or disable between
// the accepted snapshot and the physical send sends nothing.
func TestBeforeSendRefusesEditedSource(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var source *Source
	edit := false
	var saved Indexer
	in := SaveInput{Key: "news", Name: "News", Kind: "newznab", APIPath: "/api",
		APIKey: "secret-key", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60}
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		Now:     func() time.Time { return time.Unix(1000, 0) },
		After: func(time.Duration) <-chan time.Time {
			if edit {
				in.Name = "News edited"
				in.Enabled = false
				in.ID, in.ExpectedRevision, in.APIKey = saved.ID, saved.ConfigRevision, ""
				_, _ = source.Save(t.Context(), in)
			}
			ready := make(chan time.Time, 1)
			ready <- time.Unix(1000, 0)
			return ready
		},
	})
	source = New(db, client, secret.New(db, t.TempDir()), Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	in.BaseURL = srv.URL
	saved, err = source.Save(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	in.ID, in.ExpectedRevision, in.APIKey, in.Enabled = saved.ID, saved.ConfigRevision, "", true
	if saved, err = source.Save(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err != nil {
		t.Fatal(err)
	}
	edit = true
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err == nil {
		t.Fatal("an edited source still sent")
	}
}

// TestHostileFeedEntitiesAndEncoding proves a hostile item cannot hide the good
// ones: HTML entities and an ISO-8859-1 body are decoded, a raw control character
// and a malformed item are skipped, and every skip reason is retained.
func TestHostileFeedEntitiesAndEncoding(t *testing.T) {
	source, db := testSource(t)
	body := "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>" +
		"<rss xmlns:newznab=\"http://www.newznab.com/DTD/2010/feeds/attributes/\"><channel><title>Caf\xe9 Indexer</title>" +
		"<item><title>A &amp; B 2024</title><link>https://peer/amp</link><guid>g-amp</guid></item>" +
		"<item><title>Emoji &#x1F600; 2024</title><link>https://peer/emoji</link><guid>g-emoji</guid></item>" +
		"<item><title>Am\xe9lie 2024</title><link>https://peer/latin</link><guid>g-latin</guid></item>" +
		"<item><title>No Link</title></item>" +
		"<item><title>Broken</title><link>https://peer/broken</link><b></item>" +
		"<item><title>Ctrl\x01Title</title><link>https://peer/ctrl</link></item>" +
		"</channel></rss>"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	result, err := source.RSS(t.Context(), saved.ID, 30, nil)
	if err != nil {
		t.Fatalf("hostile feed: %v", err)
	}
	if len(result.Releases) != 3 {
		t.Fatalf("releases = %+v, want the three good items", result.Releases)
	}
	titles := map[string]bool{}
	for _, release := range result.Releases {
		titles[release.Title] = true
	}
	for _, want := range []string{"A & B 2024", "Emoji \U0001F600 2024", "Amélie 2024"} {
		if !titles[want] {
			t.Fatalf("releases = %v, want %q", titles, want)
		}
	}
	var reason string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT reason FROM indexer_query ORDER BY id DESC LIMIT 1`).Scan(&reason)
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"item_incomplete", "item_malformed"} {
		if !strings.Contains(reason, want) {
			t.Fatalf("skip reason = %q, want it to retain %q", reason, want)
		}
	}
}

// TestRSSFailureRecordsStatus proves a malformed document records the source's
// own failed status instead of a silent unavailable search.
func TestRSSFailureRecordsStatus(t *testing.T) {
	source, _ := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<rss><channel><item><title>unclosed`)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err == nil {
		t.Fatal("a malformed document completed")
	}
	status, err := source.Status(t.Context(), saved.ID)
	if err != nil || status.State != "failed" || status.Reason != "feed_malformed" {
		t.Fatalf("status = %+v, %v, want failed feed_malformed", status, err)
	}
}

// TestDuplicateGuidFeedKeepsOne proves one feed whose items share a retained key
// keeps one release with the refreshed body instead of failing the pass.
func TestDuplicateGuidFeedKeepsOne(t *testing.T) {
	source, db := testSource(t)
	feed := `<rss><channel>
<item><title>First.Movie.2024.1080p</title><link>https://peer/1</link><guid>same-guid</guid></item>
<item><title>Refreshed.Movie.2024.1080p</title><link>https://peer/2</link><guid>same-guid</guid></item>
</channel></rss>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	result, err := source.RSS(t.Context(), saved.ID, 30, nil)
	if err != nil {
		t.Fatalf("duplicate guid pass: %v", err)
	}
	if len(result.Releases) != 1 || result.Releases[0].Title != "Refreshed.Movie.2024.1080p" {
		t.Fatalf("releases = %+v, want the refreshed body once", result.Releases)
	}
	var releases, results int
	var resultCount int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM release_cache`).Scan(&releases); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM release_search_result`).Scan(&results); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT result_count FROM indexer_query ORDER BY id DESC LIMIT 1`).Scan(&resultCount)
	}); err != nil {
		t.Fatal(err)
	}
	if releases != 1 || results != 1 {
		t.Fatalf("release rows=%d result rows=%d, want one of each", releases, results)
	}
	if resultCount != 1 {
		t.Fatalf("query result_count = %d, want the one retained release", resultCount)
	}
}

const grabNZB = `<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb">
<file poster="x" date="1" subject="Dune"><groups><group>alt.binaries</group></groups>
<segments><segment bytes="10" number="1">abc@example</segment></segments></file></nzb>`

func seedGrabArtifact(t *testing.T, source *Source, sourceID int64, kind, locator string) ReleaseID {
	t.Helper()
	var releaseID int64
	if err := source.db.Write(t.Context(), func(tx *sql.Tx) error {
		artifactID, err := storedb.New(tx).InsertReleaseArtifact(t.Context(), storedb.InsertReleaseArtifactParams{
			Kind: kind, Staging: "unknown", Locator: locator, CreatedAt: 1,
		})
		if err != nil {
			return err
		}
		releaseID, err = storedb.New(tx).InsertRelease(t.Context(), storedb.InsertReleaseParams{
			SourceID: sourceID, Key: "rel-1", Revision: 1, Protocol: "usenet", Name: "Dune 2021 1080p",
			ArtifactID: sql.NullInt64{Int64: artifactID, Valid: true}, Body: `{}`, CreatedAt: 1,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return ReleaseID(releaseID)
}

func nzbSink(t *testing.T, want []byte) *outbound.BodySink {
	t.Helper()
	return &outbound.BodySink{MaxDecodedBytes: decode.MaxNZBBytes, Consume: func(_ context.Context, r io.Reader) error {
		body, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		if !bytes.Equal(body, want) {
			t.Fatalf("streamed %d bytes, want %d", len(body), len(want))
		}
		_, err = decode.NZB(bytes.NewReader(body), decode.MaxNZBBytes)
		return err
	}}
}

func TestGrabStream(t *testing.T) {
	t.Run("a same-origin artifact streams with the stored key", func(t *testing.T) {
		source, _ := testSource(t)
		var calls int
		var key string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls++
			key = r.URL.Query().Get("apikey")
			_, _ = fmt.Fprint(w, grabNZB)
		}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", srv.URL+"/get/1")
		result, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, []byte(grabNZB)))
		if err != nil || result.Magnet != "" {
			t.Fatalf("fetch = %+v, %v", result, err)
		}
		if calls != 1 || key != "secret-key" {
			t.Fatalf("calls/key = %d/%q", calls, key)
		}
	})
	t.Run("a magnet redirect is returned without a second request", func(t *testing.T) {
		source, _ := testSource(t)
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", magnet)
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", srv.URL+"/get/1")
		result, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, nil))
		if err != nil || result.Magnet != magnet {
			t.Fatalf("fetch = %+v, %v", result, err)
		}
	})
	t.Run("a non-magnet redirect never reaches the next origin", func(t *testing.T) {
		source, _ := testSource(t)
		var next int
		nextSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next++
		}))
		defer nextSrv.Close()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", nextSrv.URL+"/elsewhere")
			w.WriteHeader(http.StatusFound)
		}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", srv.URL+"/get/1")
		if _, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, nil)); !errors.Is(err, ErrArtifactRedirect) {
			t.Fatalf("redirect = %v, want ErrArtifactRedirect", err)
		}
		if next != 0 {
			t.Fatalf("the redirect origin was contacted %d times", next)
		}
	})
	t.Run("a foreign locator receives no credential", func(t *testing.T) {
		var key string
		source, _ := testSourceWith(t, func(http.RoundTripper) http.RoundTripper {
			return grabRoundTrip(func(r *http.Request) (*http.Response, error) {
				key = r.URL.Query().Get("apikey")
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(grabNZB)), Request: r}, nil
			})
		})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", "http://peer.example:8080/get/1")
		if _, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, []byte(grabNZB))); err != nil {
			t.Fatal(err)
		}
		if key != "" {
			t.Fatalf("a foreign origin received apikey=%q", key)
		}
	})
	t.Run("a refused decode is returned and no artifact is accepted", func(t *testing.T) {
		source, _ := testSource(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = fmt.Fprint(w, "<nzb></nzb>")
		}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", srv.URL+"/get/1")
		if _, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, []byte("<nzb></nzb>"))); err == nil {
			t.Fatal("an invalid NZB was accepted")
		}
	})
	t.Run("the retained locator never keeps a query credential", func(t *testing.T) {
		got := artifactLocator("https://indexer.test/get/1?apikey=secret&id=7")
		if strings.Contains(got, "secret") || !strings.Contains(got, "id=7") {
			t.Fatalf("locator = %q", got)
		}
		if got := artifactLocator("magnet:?xt=urn:btih:abc"); got != "magnet:?xt=urn:btih:abc" {
			t.Fatalf("magnet locator = %q", got)
		}
		if got := artifactLocator("https://user:pass@indexer.test/get/1?apikey=secret&id=7"); strings.Contains(got, "user") || strings.Contains(got, "pass") || !strings.Contains(got, "id=7") {
			t.Fatalf("userinfo locator = %q", got)
		}
		got = artifactLocator("https://indexer.test/get/1?access_token=secret&refresh_token=other&id=7")
		if strings.Contains(got, "secret") || strings.Contains(got, "other") || !strings.Contains(got, "id=7") {
			t.Fatalf("access token locator = %q", got)
		}
	})
}

// TestGrabSearch proves a feed locator is retained without its credential or
// userinfo, and a private feed origin never becomes a fetch destination.
func TestGrabSearch(t *testing.T) {
	t.Run("a feed enclosure persists a locator without its credential", func(t *testing.T) {
		source, db := testSource(t)
		feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Dune 2021 1080p</title><guid>g-credential</guid><link>http://user:pass@peer.test/get/1?apikey=secret&amp;id=7</link>
<enclosure url="http://user:pass@peer.test/get/1?apikey=secret&amp;id=7" length="10" type="application/x-nzb"/>
<newznab:attr name="size" value="10"/></item></channel></rss>`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, feed)
		}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		if _, err := source.RSS(t.Context(), saved.ID, 30, nil); err != nil {
			t.Fatal(err)
		}
		var locator string
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT locator FROM release_artifact ORDER BY id LIMIT 1`).Scan(&locator)
		}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(locator, "id=7") || strings.Contains(locator, "secret") ||
			strings.Contains(locator, "pass@") || strings.Contains(locator, "user:") {
			t.Fatalf("retained locator = %q", locator)
		}
	})
	t.Run("a private feed locator is refused before any fetch", func(t *testing.T) {
		source, _ := testSource(t)
		var hits atomic.Int64
		peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			_, _ = fmt.Fprint(w, grabNZB)
		}))
		defer peer.Close()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
		defer srv.Close()
		saved := saveSource(t, source, srv.URL, true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", peer.URL+"/get/1")
		if _, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, nil)); !errors.Is(err, ErrArtifactInvalid) {
			t.Fatalf("private locator = %v, want ErrArtifactInvalid", err)
		}
		if hits.Load() != 0 {
			t.Fatalf("a private locator was fetched %d times", hits.Load())
		}
	})
	t.Run("the configured source address class decides admission", func(t *testing.T) {
		cases := map[string]bool{
			"localhost": true, "lanhost": true,
			"127.0.0.1": true, "::1": true,
			"10.1.2.3": true, "172.16.0.1": true, "192.168.1.10": true,
			"fd00::1": true, "fe80::1": true, "169.254.1.1": true,
			"100.64.0.1": true, "100.127.255.254": true,
			"8.8.8.8": false, "2606:4700::1111": false, "indexer.example": false,
		}
		for host, want := range cases {
			if got := privateHost(host); got != want {
				t.Fatalf("privateHost(%q) = %v, want %v", host, got, want)
			}
		}
	})
	t.Run("a configured RFC1918 source fetches its same-origin artifact", func(t *testing.T) {
		var calls int
		source, _ := testSourceWith(t, func(http.RoundTripper) http.RoundTripper {
			return grabRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(grabNZB)), Request: r}, nil
			})
		})
		saved := saveSource(t, source, "http://192.168.1.20:8080", true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", "http://192.168.1.20:8080/get/1")
		if _, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, []byte(grabNZB))); err != nil {
			t.Fatalf("configured LAN fetch = %v", err)
		}
		if calls != 1 {
			t.Fatalf("configured LAN source made %d requests, want 1", calls)
		}
	})
	t.Run("a foreign CGNAT locator is refused before any fetch", func(t *testing.T) {
		var calls int
		source, _ := testSourceWith(t, func(http.RoundTripper) http.RoundTripper {
			return grabRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(grabNZB)), Request: r}, nil
			})
		})
		saved := saveSource(t, source, "https://indexer.test", true)
		release := seedGrabArtifact(t, source, int64(saved.ID), "nzb", "http://100.64.1.1/get/1")
		if _, err := source.FetchArtifact(t.Context(), release, 1, nzbSink(t, nil)); !errors.Is(err, ErrArtifactInvalid) {
			t.Fatalf("foreign CGNAT locator = %v, want ErrArtifactInvalid", err)
		}
		if calls != 0 {
			t.Fatalf("a foreign CGNAT locator was fetched %d times", calls)
		}
	})
}
