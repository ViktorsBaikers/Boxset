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
	"sync"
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

const followIndexerFeed = `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<title>Follow Indexer</title>
<item><title>Follow.Show.S01E01.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<enclosure url="https://peer/1" length="1000" type="application/x-nzb"/></item>
</channel></rss>`

// TestSeriesFollow proves the finite Follow handoff accepts one search once,
// resumes the same ledger after restart, distinguishes outage from no_result
// and refuses to refill an exhausted occurrence.
func TestSeriesFollow(t *testing.T) {
	source, db := testSource(t)
	var mode, calls atomic.Int64 // 0 feed, 1 malformed, 2 empty, 3 failure
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch mode.Load() {
		case 1:
			_, _ = fmt.Fprint(w, "not a feed")
		case 2:
			_, _ = fmt.Fprint(w, `<rss><channel><title>Follow Indexer</title></channel></rss>`)
		case 3:
			http.Error(w, "outage", http.StatusInternalServerError)
		default:
			_, _ = fmt.Fprint(w, followIndexerFeed)
		}
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	scopeID := int64(5)
	workID := seedIndexerFollow(t, db, scopeID, strings.Repeat("a", 32))

	var searchID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		searchID, err = source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatalf("AcceptFollow: %v", err)
	}
	if searchID <= 0 {
		t.Fatalf("search id = %d", searchID)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		again, err := source.AcceptFollow(t.Context(), tx, workID, 2)
		if err != nil {
			return err
		}
		if again != searchID {
			t.Fatalf("duplicate AcceptFollow = %d, want %d", again, searchID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	staleID := seedIndexerFollow(t, db, 60, strings.Repeat("c", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, staleID, 2)
		return err
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale AcceptFollow = %v, want revision conflict", err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID+99, 1)
		return err
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("wrong work = %v, want invalid input", err)
	}

	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if err != nil {
		t.Fatalf("RunFollow: %v", err)
	}
	if result.State != "complete" || len(result.Releases) != 1 {
		t.Fatalf("follow result = %+v", result)
	}
	before := calls.Load()
	again, err := source.RunFollow(t.Context(), workID, allowFollow)
	if err != nil || again.State != "complete" {
		t.Fatalf("terminal replay RunFollow = %+v, %v", again, err)
	}
	if calls.Load() != before {
		t.Fatalf("restart sent again: calls %d -> %d", before, calls.Load())
	}
	var attempts, state string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var count int64
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&count); err != nil {
			return err
		}
		attempts = strconv.FormatInt(count, 10)
		return tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, searchID).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != "1" || state != "complete" {
		t.Fatalf("ledger = %s/%s, want 1/complete", attempts, state)
	}

	// Outage (malformed document) is unavailable, never no_result. A later
	// empty valid feed completes with zero releases.
	mode.Store(1)
	outageID := seedIndexerFollow(t, db, 6, strings.Repeat("b", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, outageID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := source.RunFollow(t.Context(), outageID, allowFollow); err == nil || result.State != "unavailable" {
		t.Fatalf("outage RunFollow = %+v, %v", result, err)
	}
	mode.Store(2)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_status SET state = 'ok'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := source.RunFollow(t.Context(), outageID, allowFollow); err != nil || result.State != "complete" || len(result.Releases) != 0 {
		t.Fatalf("no-result RunFollow = %+v, %v", result, err)
	}

	// Physical exhaustion keeps the same occurrence and stops at three sends.
	mode.Store(3)
	exhaustedID := seedIndexerFollow(t, db, 7, strings.Repeat("d", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, exhaustedID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		_, _ = source.RunFollow(t.Context(), exhaustedID, allowFollow)
	}
	state = ""
	var exhaustedSearch, exhaustedAttempts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var linked sql.NullInt64
		if err := tx.QueryRowContext(t.Context(), `SELECT search_id FROM series_follow_work WHERE id = ?`, exhaustedID).Scan(&linked); err != nil {
			return err
		}
		exhaustedSearch = linked.Int64
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt a JOIN indexer_query q ON q.id = a.query_id WHERE q.search_id = ?`, exhaustedSearch).Scan(&exhaustedAttempts); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, exhaustedSearch).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "exhausted" || exhaustedAttempts != 3 {
		t.Fatalf("exhausted search = %s/%d, want exhausted/3", state, exhaustedAttempts)
	}
	stop := calls.Load()
	if result, err := source.RunFollow(t.Context(), exhaustedID, allowFollow); err != nil || result.State != "exhausted" {
		t.Fatalf("terminal RunFollow = %+v, %v", result, err)
	}
	if calls.Load() != stop {
		t.Fatal("an exhausted occurrence sent a fourth request")
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		again, err := source.AcceptFollow(t.Context(), tx, exhaustedID, 2)
		if err != nil {
			return err
		}
		if again != exhaustedSearch {
			t.Fatalf("exhausted AcceptFollow = %d, want %d", again, exhaustedSearch)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != stop {
		t.Fatal("an exhausted occurrence was refilled")
	}
}

func TestSeriesFollowMissingSecret(t *testing.T) {
	source, db := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM secret WHERE purpose = ?`, Purpose(saved.Key))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Search(t.Context(), saved.ID, "Follow Show"); err == nil {
		t.Fatal("a source without a decryptable key sent")
	}
	var searches int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if searches != 0 {
		t.Fatalf("accepted searches after credential failure = %d, want 0", searches)
	}
}

func TestSeriesFollowSourceGates(t *testing.T) {
	source, db := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `DELETE FROM slot_indexer WHERE slot_id = 10`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); !errors.Is(err, ErrSourceDisabled) {
		t.Fatalf("unlinked slot source = %v, want source disabled", err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot_indexer (slot_id, indexer_key) VALUES (10, ?)`, saved.Key); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO indexer_capability
			(source_id, revision, config_revision, protocol, representation, payload, tested_at)
			VALUES (?, 1, ?, 'usenet', 'newznab', '{"searchModes":[{"mode":"movie","state":"unsupported"}]}', 1)`,
			int64(saved.ID), saved.ConfigRevision)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("unsupported capability = %v, want capability unsupported", err)
	}
	var searches int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if searches != 0 {
		t.Fatalf("accepted searches through refused sources = %d, want 0", searches)
	}
}

// TestSeriesFollowBTNKindSwapRefused proves a retained follow accepted on a
// feed source never sends once the source kind becomes btn: RunFollow refuses
// before any credential use or transport, and a fresh acceptance refuses too.
func TestSeriesFollowBTNKindSwapRefused(t *testing.T) {
	source, db := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	var searchID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		searchID, err = source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET kind = ? WHERE id = ?`, btnKind, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("kind-swapped RunFollow = %+v, %v, want capability unsupported", result, err)
	}
	if result.State != "unavailable" || result.SearchID != SearchID(searchID) {
		t.Fatalf("kind-swapped RunFollow result = %+v, want unavailable on the retained search", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("kind-swapped RunFollow sent %d requests, want 0", calls.Load())
	}
	var workState, searchState string
	var attempts, searches int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM series_follow_work WHERE id = ?`, workID).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, searchID).Scan(&searchState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if workState != "accepted" || searchState != "accepted" || attempts != 0 {
		t.Fatalf("kind-swapped refusal advanced state: work=%s search=%s attempts=%d, want accepted/accepted/0", workState, searchState, attempts)
	}
	secondID := seedIndexerFollow(t, db, 6, strings.Repeat("b", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, secondID, 1)
		return err
	}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("btn AcceptFollow = %v, want capability unsupported", err)
	}
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if searches != 1 {
		t.Fatalf("searches after btn refusal = %d, want only the retained one", searches)
	}
}

// TestSeriesFollowFileListKindSwapRefused proves a retained follow accepted
// on a feed source never sends once the source kind becomes filelist:
// RunFollow refuses before any credential use or transport, and a fresh
// acceptance refuses too.
func TestSeriesFollowFileListKindSwapRefused(t *testing.T) {
	source, db := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	var searchID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		searchID, err = source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET kind = ? WHERE id = ?`, filelistKind, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("kind-swapped RunFollow = %+v, %v, want capability unsupported", result, err)
	}
	if result.State != "unavailable" || result.SearchID != SearchID(searchID) {
		t.Fatalf("kind-swapped RunFollow result = %+v, want unavailable on the retained search", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("kind-swapped RunFollow sent %d requests, want 0", calls.Load())
	}
	var workState, searchState string
	var attempts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM series_follow_work WHERE id = ?`, workID).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, searchID).Scan(&searchState); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if workState != "accepted" || searchState != "accepted" || attempts != 0 {
		t.Fatalf("kind-swapped refusal advanced state: work=%s search=%s attempts=%d, want accepted/accepted/0", workState, searchState, attempts)
	}
	secondID := seedIndexerFollow(t, db, 6, strings.Repeat("b", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, secondID, 1)
		return err
	}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("filelist AcceptFollow = %v, want capability unsupported", err)
	}
}

// TestSeriesFollowHDBitsKindSwapRefused proves a retained follow accepted
// on a feed source never sends once the source kind becomes hdbit:
// RunFollow refuses before any credential use or transport, and a fresh
// acceptance refuses too.
func TestSeriesFollowHDBitsKindSwapRefused(t *testing.T) {
	source, db := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	var searchID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		searchID, err = source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET kind = ? WHERE id = ?`, hdbitKind, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("kind-swapped RunFollow = %+v, %v, want capability unsupported", result, err)
	}
	if result.State != "unavailable" || result.SearchID != SearchID(searchID) {
		t.Fatalf("kind-swapped RunFollow result = %+v, want unavailable on the retained search", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("kind-swapped RunFollow sent %d requests, want 0", calls.Load())
	}
	secondID := seedIndexerFollow(t, db, 6, strings.Repeat("b", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, secondID, 1)
		return err
	}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("hdbit AcceptFollow = %v, want capability unsupported", err)
	}
}

// TestSeriesFollowPTPKindSwapRefused proves a retained follow accepted on a
// feed source never sends once the source kind becomes ptp: RunFollow refuses
// before any credential use or transport, and a fresh acceptance refuses too.
func TestSeriesFollowPTPKindSwapRefused(t *testing.T) {
	source, db := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	var searchID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		searchID, err = source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET kind = ? WHERE id = ?`, ptpKind, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("kind-swapped RunFollow = %+v, %v, want capability unsupported", result, err)
	}
	if result.State != "unavailable" || result.SearchID != SearchID(searchID) {
		t.Fatalf("kind-swapped RunFollow result = %+v, want unavailable on the retained search", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("kind-swapped RunFollow sent %d requests, want 0", calls.Load())
	}
	var workState, searchState string
	var attempts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM series_follow_work WHERE id = ?`, workID).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, searchID).Scan(&searchState); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if workState != "accepted" || searchState != "accepted" || attempts != 0 {
		t.Fatalf("kind-swapped refusal advanced state: work=%s search=%s attempts=%d, want accepted/accepted/0", workState, searchState, attempts)
	}
	secondID := seedIndexerFollow(t, db, 6, strings.Repeat("b", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, secondID, 1)
		return err
	}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("ptp AcceptFollow = %v, want capability unsupported", err)
	}
}

// TestSeriesFollowTorrentPotatoKindSwapRefused proves a retained follow
// accepted on a feed source never sends once the source kind becomes
// torrentpotato: RunFollow refuses before any credential use or transport,
// and a fresh acceptance refuses too.
func TestSeriesFollowTorrentPotatoKindSwapRefused(t *testing.T) {
	source, db := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	var searchID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		searchID, err = source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET kind = ? WHERE id = ?`, torrentpotatoKind, int64(saved.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("kind-swapped RunFollow = %+v, %v, want capability unsupported", result, err)
	}
	if result.State != "unavailable" || result.SearchID != SearchID(searchID) {
		t.Fatalf("kind-swapped RunFollow result = %+v, want unavailable on the retained search", result)
	}
	if calls.Load() != 0 {
		t.Fatalf("kind-swapped RunFollow sent %d requests, want 0", calls.Load())
	}
	var workState, searchState string
	var attempts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM series_follow_work WHERE id = ?`, workID).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search WHERE id = ?`, searchID).Scan(&searchState); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if workState != "accepted" || searchState != "accepted" || attempts != 0 {
		t.Fatalf("kind-swapped refusal advanced state: work=%s search=%s attempts=%d, want accepted/accepted/0", workState, searchState, attempts)
	}
	secondID := seedIndexerFollow(t, db, 6, strings.Repeat("b", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, secondID, 1)
		return err
	}); !errors.Is(err, ErrCapabilityUnsupported) {
		t.Fatalf("torrentpotato AcceptFollow = %v, want capability unsupported", err)
	}
}

func TestSeriesFollowConcurrentRun(t *testing.T) {
	source, db := testSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		time.Sleep(80 * time.Millisecond)
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	results := make([]RSSResult, 2)
	errs := make([]error, 2)
	start := make(chan struct{})
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i], errs[i] = source.RunFollow(t.Context(), workID, allowFollow)
		}(i)
	}
	close(start)
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("concurrent Follow sends = %d, want 1", calls.Load())
	}
	var completed int
	for i := range 2 {
		if errs[i] == nil && results[i].State == "complete" {
			completed++
		} else if errs[i] != nil && !errors.Is(errs[i], ErrRevisionConflict) {
			t.Fatalf("concurrent run %d = %+v, %v", i, results[i], errs[i])
		}
	}
	if completed == 0 {
		t.Fatalf("concurrent runs = %+v / %v, want one completion", results, errs)
	}
	var attempts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("concurrent physical attempts = %d, want 1", attempts)
	}
}

type brokenOnceTransport struct {
	base http.RoundTripper
	once *atomic.Bool
}

func (b brokenOnceTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := b.base.RoundTrip(r)
	if err != nil || !b.once.CompareAndSwap(false, true) {
		return response, err
	}
	response.Body = io.NopCloser(io.MultiReader(response.Body, brokenBody{}))
	return response, nil
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestSeriesFollowLostAck(t *testing.T) {
	once := &atomic.Bool{}
	source, db := testSourceWith(t, func(base http.RoundTripper) http.RoundTripper {
		return brokenOnceTransport{base: base, once: once}
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if result, err := source.RunFollow(t.Context(), workID, allowFollow); err == nil || result.State != "unavailable" {
		t.Fatalf("broken acknowledgement = %+v, %v", result, err)
	}
	result, err := source.RunFollow(t.Context(), workID, allowFollow)
	if err != nil || result.State != "complete" {
		t.Fatalf("retained occurrence after lost ack = %+v, %v", result, err)
	}
	var searches int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if searches != 1 {
		t.Fatalf("searches after lost ack = %d, want 1", searches)
	}
}

func TestSeriesFollowGuardDenial(t *testing.T) {
	source, db := testSource(t)
	mode := atomic.Int64{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode.Load() == 1 {
			_, _ = fmt.Fprint(w, "not a feed")
			return
		}
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	mode.Store(1)
	if result, err := source.RunFollow(t.Context(), workID, allowFollow); err == nil || result.State != "unavailable" {
		t.Fatalf("first attempt = %+v, %v", result, err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_status SET state = 'ok'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var beforeState, beforeOutcome string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state, outcome FROM indexer_physical_attempt ORDER BY id DESC LIMIT 1`).
			Scan(&beforeState, &beforeOutcome)
	}); err != nil {
		t.Fatal(err)
	}
	result, err := source.RunFollow(t.Context(), workID, func(context.Context) error {
		return errors.New("authority stopped")
	})
	if err == nil || result.State != "cancelled" {
		t.Fatalf("guard denial = %+v, %v", result, err)
	}
	var attempts int64
	var afterState, afterOutcome, searchState string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT state, outcome FROM indexer_physical_attempt ORDER BY id DESC LIMIT 1`).
			Scan(&afterState, &afterOutcome); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search ORDER BY id DESC LIMIT 1`).Scan(&searchState)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || beforeState != afterState || beforeOutcome != afterOutcome {
		t.Fatalf("guard denial changed prior attempts: count=%d %s/%s -> %s/%s",
			attempts, beforeState, beforeOutcome, afterState, afterOutcome)
	}
	if searchState != "cancelled" {
		t.Fatalf("search state after guard denial = %q, want cancelled", searchState)
	}
}

// allowFollow is the real allow guard every RunFollow caller must pass; a nil
// guard is refused before any claim or send.
func allowFollow(context.Context) error { return nil }

// TestSeriesFollowBudgetClassification proves only the physical-attempts
// limit terminates a Follow occurrence; a rate/slot budget refusal stays
// resumable (unavailable), never exhausted.
func TestSeriesFollowBudgetClassification(t *testing.T) {
	physical := &outbound.Error{Reason: outbound.ReasonBudgetExhausted, Params: map[string]string{"limit": "physical_attempts"}}
	if !budgetExhausted(physical) {
		t.Fatal("physical_attempts budget refusal must exhaust the occurrence")
	}
	for _, limit := range []string{"budget_keys", "queue", "rate"} {
		rate := &outbound.Error{Reason: outbound.ReasonBudgetExhausted, Params: map[string]string{"limit": limit}}
		if budgetExhausted(rate) {
			t.Fatalf("limit %q budget refusal classified as physical exhaustion", limit)
		}
	}
	if budgetExhausted(errors.New("boom")) {
		t.Fatal("a non-budget error classified as physical exhaustion")
	}
}

func TestSeriesFollowNilGuardRefused(t *testing.T) {
	source, db := testSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, followIndexerFeed)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	seedFollowIndexer(t, db, saved.Key)
	workID := seedIndexerFollow(t, db, 5, strings.Repeat("a", 32))
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := source.AcceptFollow(t.Context(), tx, workID, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.RunFollow(t.Context(), workID, nil); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("nil guard RunFollow = %v, want invalid input", err)
	}
	var state string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state FROM series_follow_work WHERE id = ?`, workID).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "accepted" {
		t.Fatalf("work state after nil-guard refusal = %q, want accepted (unclaimed)", state)
	}
}

func seedFollowIndexer(t *testing.T, db *store.DB, key string) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:101', 'series', 'Follow Show')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode (id, title_id, ord, season, number, air_precision)
			VALUES (1, 1, 1, 1, 1, 'date')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO slot_indexer (slot_id, indexer_key) VALUES (10, ?)`, key)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func seedIndexerFollow(t *testing.T, db *store.DB, scopeID int64, occurrence string) int64 {
	t.Helper()
	var workID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO scope_operation
			(id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed)
			VALUES (?, 1, 1, 10, '{}', 1, ?, 0)`, scopeID, strings.Repeat("e", 64)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO scope_operation_item
			(operation_id, operation_revision, title_id, slot_id, ordinal, episode_id) VALUES (?, 1, 1, 10, 0, 1)`, scopeID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `UPDATE scope_operation SET sealed = 1 WHERE id = ?`, scopeID); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `INSERT INTO series_follow_work
			(revision, scope_id, scope_revision, title_id, slot_id, mapping_revision, occurrence, search_id, state, reason, next_due_at)
			VALUES (1, ?, 1, 1, 10, 1, ?, NULL, 'due', NULL, NULL) RETURNING id`, scopeID, occurrence).Scan(&workID)
	}); err != nil {
		t.Fatal(err)
	}
	return workID
}

// TestSearchCheckpoint proves an accepted automatic plan retains its pending
// checkpoint before any send, and the checkpoint turns complete only after
// the accepted query ran on its own ledger.
func TestSearchCheckpoint(t *testing.T) {
	source, db := attemptSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	var accepted SearchCheckpoint
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		accepted, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
			RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic",
			Queries: []QueryStep{{SourceID: saved.ID, Mode: "movie", Query: "The Matrix"}},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if accepted.ID <= 0 || accepted.State != "accepted" || accepted.TotalQueries != 1 || accepted.CompletedQueries != 0 {
		t.Fatalf("accepted checkpoint = %+v", accepted)
	}
	if len(accepted.Queries) != 1 || accepted.Queries[0].State != "pending" || accepted.Queries[0].SourceID != saved.ID {
		t.Fatalf("accepted queries = %+v", accepted.Queries)
	}
	result, err := source.SearchAccepted(t.Context(), accepted.ID, accepted.Queries[0].QueryID)
	if err != nil || len(result.Releases) != 2 {
		t.Fatalf("accepted search run = %+v, %v", result, err)
	}
	done, err := source.Checkpoint(t.Context(), accepted.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != "complete" || done.Outcome != "results" || done.CompletedQueries != 1 || done.Queries[0].ResultCount != 2 {
		t.Fatalf("finished checkpoint = %+v", done)
	}
	page, err := source.SearchResults(t.Context(), []SearchID{accepted.ID}, 0, 500)
	if err != nil || page.Total != 2 || len(page.Items) != 2 || page.NextCursor != nil {
		t.Fatalf("result page = total %d items %d next %v, %v", page.Total, len(page.Items), page.NextCursor, err)
	}
}

// TestAutomaticSearch proves the frozen multi-source plan keeps per-source
// truth: a complete source with results beside an unavailable one aggregates
// to partial, never no_result, and an empty complete source alone is
// no_result while an outage alone is unavailable.
func TestAutomaticSearch(t *testing.T) {
	run := func(t *testing.T, goodBody string, badStatus int) SearchCheckpoint {
		t.Helper()
		source, db := attemptSource(t)
		good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, goodBody)
		}))
		defer good.Close()
		saved := saveSource(t, source, good.URL, true)
		queries := []QueryStep{{SourceID: saved.ID, Mode: "movie", Query: "The Matrix"}}
		if badStatus != 0 {
			bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "down", badStatus)
			}))
			defer bad.Close()
			second := saveSourceKey(t, source, "badnews", "Bad News", bad.URL)
			if err := db.Write(t.Context(), func(tx *sql.Tx) error {
				return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
					SourceID: int64(second.ID), State: "ok", ConfigRevision: second.ConfigRevision,
				})
			}); err != nil {
				t.Fatal(err)
			}
			in := SaveInput{ID: second.ID, Key: second.Key, Name: second.Name, Kind: second.Kind,
				BaseURL: second.BaseURL, APIPath: second.APIPath, Enabled: true,
				APILimit: second.APILimit, APIWindowSeconds: second.APIWindowSeconds,
				GrabLimit: second.GrabLimit, GrabWindowSeconds: second.GrabWindowSeconds,
				ExpectedRevision: second.ConfigRevision}
			if _, err := source.Save(t.Context(), in); err != nil {
				t.Fatal(err)
			}
			queries = append(queries, QueryStep{SourceID: second.ID, Mode: "movie", Query: "The Matrix"})
		}
		var accepted SearchCheckpoint
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			accepted, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
				RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic", Queries: queries,
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var parts []SearchCheckpoint
		for _, id := range accepted.Searches {
			probe, err := source.Checkpoint(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = source.SearchAccepted(t.Context(), id, probe.Queries[0].QueryID)
			finished, err := source.Checkpoint(t.Context(), id)
			if err != nil {
				t.Fatal(err)
			}
			parts = append(parts, finished)
		}
		return AggregateCheckpoint(parts)
	}
	emptyFeed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel></channel></rss>`
	t.Run("partial beside outage", func(t *testing.T) {
		got := run(t, feedXML, http.StatusServiceUnavailable)
		if got.State != "partial" || got.Outcome != "partial" {
			t.Fatalf("aggregate = %+v, want partial/partial", got)
		}
		if len(got.Queries) != 2 || got.Queries[0].State != "complete" || got.Queries[1].State != "unavailable" {
			t.Fatalf("per-source states = %+v, want complete beside exact unavailable", got.Queries)
		}
	})
	t.Run("empty complete is no_result", func(t *testing.T) {
		got := run(t, emptyFeed, 0)
		if got.State != "complete" || got.Outcome != "no_result" {
			t.Fatalf("aggregate = %+v, want complete/no_result", got)
		}
	})
	t.Run("empty complete beside outage is partial", func(t *testing.T) {
		got := run(t, emptyFeed, http.StatusServiceUnavailable)
		if got.State != "partial" || got.Outcome != "partial" || got.Outcome == "no_result" {
			t.Fatalf("aggregate = %+v, want partial/partial, never no_result", got)
		}
		if len(got.Queries) != 2 || got.Queries[1].State != "unavailable" {
			t.Fatalf("per-source states = %+v, want exact unavailable peer", got.Queries)
		}
	})
}

// TestSearchAcceptedGuardRefusal proves a source disabled after acceptance
// and a denying guard both refuse typed with zero sends for the later query.
func TestSearchAcceptedGuardRefusal(t *testing.T) {
	source, db := attemptSource(t)
	var calls1, calls2 atomic.Int64
	peer1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls1.Add(1)
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer peer1.Close()
	peer2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls2.Add(1)
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer peer2.Close()
	first := saveSource(t, source, peer1.URL, true)
	second := saveSourceKey(t, source, "second", "Second", peer2.URL)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(second.ID), State: "ok", ConfigRevision: second.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Save(t.Context(), SaveInput{ID: second.ID, Key: second.Key, Name: second.Name, Kind: second.Kind,
		BaseURL: second.BaseURL, APIPath: second.APIPath, Enabled: true,
		APILimit: second.APILimit, APIWindowSeconds: second.APIWindowSeconds,
		GrabLimit: second.GrabLimit, GrabWindowSeconds: second.GrabWindowSeconds,
		ExpectedRevision: second.ConfigRevision}); err != nil {
		t.Fatal(err)
	}
	var accepted SearchCheckpoint
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		accepted, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
			RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic",
			Queries: []QueryStep{
				{SourceID: first.ID, Mode: "movie", Query: "The Matrix"},
				{SourceID: second.ID, Mode: "movie", Query: "The Matrix"},
			},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.SearchAccepted(t.Context(), accepted.Queries[0].SearchID, accepted.Queries[0].QueryID); err != nil {
		t.Fatal(err)
	}
	if calls1.Load() != 1 {
		t.Fatalf("first peer sends = %d, want 1", calls1.Load())
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE indexer_config SET enabled = 0 WHERE id = ?`, int64(second.ID))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.SearchAcceptedGuard(t.Context(), accepted.Queries[1].SearchID, accepted.Queries[1].QueryID, nil); !errors.Is(err, ErrSourceUnhealthy) {
		t.Fatalf("disabled source run err = %v, want ErrSourceUnhealthy", err)
	}
	if calls2.Load() != 0 {
		t.Fatalf("disabled source sends = %d, want 0", calls2.Load())
	}
	// A denying guard sends nothing on a fresh pending query.
	var again SearchCheckpoint
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		again, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
			RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic",
			Queries: []QueryStep{{SourceID: first.ID, Mode: "movie", Query: "The Matrix"}},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	denied := errors.New("authority denied")
	if _, err := source.SearchAcceptedGuard(t.Context(), again.Queries[0].SearchID, again.Queries[0].QueryID, func(context.Context) error { return denied }); err == nil {
		t.Fatal("denying guard run succeeded, want refusal")
	}
	if calls1.Load() != 1 {
		t.Fatalf("guard-denied sends = %d, want still 1", calls1.Load())
	}
	done, err := source.Checkpoint(t.Context(), again.Queries[0].SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if len(done.Queries) != 1 || done.Queries[0].State != "cancelled" {
		t.Fatalf("guard-denied checkpoint = %+v, want cancelled query", done.Queries)
	}
}

// TestSearchResultsMultiSearchPaging proves the total spans every search
// before paging: a page filled by the first search still reports the exact
// total and reaches the second search through the cursor.
func TestSearchResultsMultiSearchPaging(t *testing.T) {
	source, db := attemptSource(t)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer peer.Close()
	first := saveSource(t, source, peer.URL, true)
	second := saveSourceKey(t, source, "second", "Second", peer.URL)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(second.ID), State: "ok", ConfigRevision: second.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := source.Save(t.Context(), SaveInput{ID: second.ID, Key: second.Key, Name: second.Name, Kind: second.Kind,
		BaseURL: second.BaseURL, APIPath: second.APIPath, Enabled: true,
		APILimit: second.APILimit, APIWindowSeconds: second.APIWindowSeconds,
		GrabLimit: second.GrabLimit, GrabWindowSeconds: second.GrabWindowSeconds,
		ExpectedRevision: second.ConfigRevision}); err != nil {
		t.Fatal(err)
	}
	var accepted SearchCheckpoint
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		accepted, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
			RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic",
			Queries: []QueryStep{
				{SourceID: first.ID, Mode: "movie", Query: "The Matrix"},
				{SourceID: second.ID, Mode: "movie", Query: "The Matrix"},
			},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	for _, query := range accepted.Queries {
		if _, err := source.SearchAccepted(t.Context(), query.SearchID, query.QueryID); err != nil {
			t.Fatal(err)
		}
	}
	page, err := source.SearchResults(t.Context(), accepted.Searches, 0, 3)
	if err != nil || page.Total != 4 || len(page.Items) != 3 || page.NextCursor == nil || *page.NextCursor != 3 {
		t.Fatalf("first page = total %d items %d next %v, %v, want total 4 items 3 next 3", page.Total, len(page.Items), page.NextCursor, err)
	}
	rest, err := source.SearchResults(t.Context(), accepted.Searches, 3, 3)
	if err != nil || rest.Total != 4 || len(rest.Items) != 1 || rest.NextCursor != nil {
		t.Fatalf("second page = total %d items %d next %v, %v, want total 4 items 1 no next", rest.Total, len(rest.Items), rest.NextCursor, err)
	}
}

// TestAutomaticQueriesSkipsUnsupported proves a source that declared the
// movie mode unsupported is filtered from the frozen plan, not frozen in.
func TestAutomaticQueriesSkipsUnsupported(t *testing.T) {
	source, db := attemptSource(t)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer peer.Close()
	first := saveSource(t, source, peer.URL, true)
	second := saveSourceKey(t, source, "second", "Second", peer.URL)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(second.ID), State: "ok", ConfigRevision: second.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	enabled, err := source.Save(t.Context(), SaveInput{ID: second.ID, Key: second.Key, Name: second.Name, Kind: second.Kind,
		BaseURL: second.BaseURL, APIPath: second.APIPath, Enabled: true,
		APILimit: second.APILimit, APIWindowSeconds: second.APIWindowSeconds,
		GrabLimit: second.GrabLimit, GrabWindowSeconds: second.GrabWindowSeconds,
		ExpectedRevision: second.ConfigRevision})
	if err != nil {
		t.Fatal(err)
	}
	payload := `{"searchModes":[{"mode":"movie","state":"unsupported"}]}`
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO indexer_capability (source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
			VALUES (?, 1, ?, 'usenet', 'newznab', 100, ?, 0)`, int64(enabled.ID), enabled.ConfigRevision, payload)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	steps, err := source.AutomaticQueries(t.Context(), "The Matrix")
	if err != nil {
		t.Fatal(err)
	}
	if len(steps) != 1 || steps[0].SourceID != first.ID {
		t.Fatalf("steps = %+v, want only the supported source %d", steps, first.ID)
	}
}

// TestAutomaticSearchOutageAloneExact proves a single-source outage reads
// exact unavailable/unavailable, never no_result.
func TestAutomaticSearchOutageAloneExact(t *testing.T) {
	source, db := attemptSource(t)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer bad.Close()
	saved := saveSource(t, source, bad.URL, true)
	var accepted SearchCheckpoint
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		var err error
		accepted, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
			RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic",
			Queries: []QueryStep{{SourceID: saved.ID, Mode: "movie", Query: "The Matrix"}},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = source.SearchAccepted(t.Context(), accepted.Queries[0].SearchID, accepted.Queries[0].QueryID)
	done, err := source.Checkpoint(t.Context(), accepted.ID)
	if err != nil {
		t.Fatal(err)
	}
	if done.State != "unavailable" || done.Outcome != "unavailable" {
		t.Fatalf("outage checkpoint = %+v, want exact unavailable/unavailable", done)
	}
	if len(done.Queries) != 1 || done.Queries[0].State != "unavailable" {
		t.Fatalf("outage queries = %+v, want exact unavailable", done.Queries)
	}
}

// TestGuardedFlightsNeverMerge proves two actors racing the same source+URL
// never share one flight: the follower's guard is revoked while the leader
// is in flight, so the follower sends nothing and retains nothing while the
// leader completes.
func TestGuardedFlightsNeverMerge(t *testing.T) {
	source, db := attemptSource(t)
	var calls atomic.Int64
	entered := make(chan struct{})
	release := make(chan struct{})
	var enterOnce sync.Once
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		enterOnce.Do(func() { close(entered) })
		<-release
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer peer.Close()
	saved := saveSource(t, source, peer.URL, true)
	accept := func() SearchCheckpoint {
		t.Helper()
		var accepted SearchCheckpoint
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			accepted, err = source.AcceptSearch(t.Context(), tx, SearchPlan{
				RequestID: "0123456789abcdef0123456789abcdef", Mode: "automatic",
				Queries: []QueryStep{{SourceID: saved.ID, Mode: "movie", Query: "The Matrix"}},
			})
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return accepted
	}
	leader := accept()
	follower := accept()
	allow := func(context.Context) error { return nil }
	revoked := errors.New("authority revoked")
	followerChecked := make(chan struct{})
	revokeNow := make(chan struct{})
	var checkOnce sync.Once
	followerGuard := func(context.Context) error {
		checkOnce.Do(func() { close(followerChecked) })
		<-revokeNow
		return revoked
	}
	type outcome struct {
		result RSSResult
		err    error
	}
	leaderDone := make(chan outcome, 1)
	go func() {
		result, err := source.SearchAcceptedGuard(context.Background(), leader.Queries[0].SearchID, leader.Queries[0].QueryID, allow)
		leaderDone <- outcome{result, err}
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("leader never reached the peer")
	}
	followerDone := make(chan outcome, 1)
	go func() {
		result, err := source.SearchAcceptedGuard(context.Background(), follower.Queries[0].SearchID, follower.Queries[0].QueryID, followerGuard)
		followerDone <- outcome{result, err}
	}()
	select {
	case <-followerChecked:
	case <-time.After(10 * time.Second):
		t.Fatal("follower guard never ran: its flight merged into the leader's")
	}
	close(revokeNow)
	select {
	case got := <-followerDone:
		if got.err == nil {
			t.Fatalf("revoked follower succeeded with %+v, want refusal", got.result)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("revoked follower never returned")
	}
	close(release)
	select {
	case got := <-leaderDone:
		if got.err != nil || got.result.State != "complete" || len(got.result.Releases) == 0 {
			t.Fatalf("leader = %+v, %v, want complete with releases", got.result, got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("leader never returned")
	}
	if calls.Load() != 1 {
		t.Fatalf("peer sends = %d, want exactly 1 (leader only)", calls.Load())
	}
	var attempts int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt WHERE query_id = ?`, int64(follower.Queries[0].QueryID)).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if attempts != 0 {
		t.Fatalf("follower physical attempts = %d, want 0", attempts)
	}
	released, err := source.retainedReleases(t.Context(), follower.Queries[0].SearchID)
	if err != nil {
		t.Fatal(err)
	}
	if len(released) != 0 {
		t.Fatalf("follower retained releases = %d, want 0", len(released))
	}
}
