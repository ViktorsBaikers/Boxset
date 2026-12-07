package indexer

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// attemptSource is testSource with a clock that completes waits at once, so a
// retry proof never sleeps.
func attemptSource(t *testing.T) (*Source, *store.DB) {
	t.Helper()
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		After: func(time.Duration) <-chan time.Time {
			ready := make(chan time.Time, 1)
			ready <- time.Unix(1000, 0)
			return ready
		},
		Now: func() time.Time { return time.Unix(1000, 0) },
	})
	return New(db, client, secret.New(db, t.TempDir()), Config{Now: func() time.Time { return time.Unix(1000, 0) }}), db
}

// TestM06SearchAttempts proves every physical exchange of one finite search is
// reserved before it is sent, and the recorded per-query ceiling bounds a source
// that keeps failing.
func TestM06SearchAttempts(t *testing.T) {
	source, db := attemptSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n < 3 {
			http.Error(w, "transient", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	result, err := source.Search(t.Context(), saved.ID, "movie")
	if err != nil {
		t.Fatalf("search with two transient failures: %v", err)
	}
	if len(result.Releases) != 2 {
		t.Fatalf("releases = %+v", result.Releases)
	}
	if calls.Load() != 3 {
		t.Fatalf("physical calls = %d, want the recorded three", calls.Load())
	}
	var reserved, succeeded, failed int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&reserved); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt WHERE state = 'succeeded'`).Scan(&succeeded); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt WHERE state = 'failed'`).Scan(&failed)
	}); err != nil {
		t.Fatal(err)
	}
	if reserved != 3 || succeeded != 1 || failed != 2 {
		t.Fatalf("attempts reserved=%d succeeded=%d failed=%d, want 3/1/2", reserved, succeeded, failed)
	}
}

// TestSearchAttempt proves a source that never succeeds ends as unavailable and
// leaves its spent reservations, never a completed no-result.
func TestSearchAttempt(t *testing.T) {
	source, db := attemptSource(t)
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.Search(t.Context(), saved.ID, "movie"); err == nil {
		t.Fatal("an exhausted search completed")
	}
	if calls.Load() > 3 {
		t.Fatalf("physical calls = %d above the recorded ceiling", calls.Load())
	}
	var state string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_search ORDER BY id DESC LIMIT 1`).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "unavailable" {
		t.Fatalf("search state = %q, want unavailable", state)
	}
}

// TestFirstSendHonorsConfiguredAPILimit proves a stored 1-per-window API
// allowance is charged on the very first Test and the second send waits for it.
func TestFirstSendHonorsConfiguredAPILimit(t *testing.T) {
	db, err := store.Open(t.Context(), t.TempDir()+"/store.db", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var waits []time.Duration
	now := time.Unix(1000, 0)
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		Now:     func() time.Time { return now },
		After: func(d time.Duration) <-chan time.Time {
			waits = append(waits, d)
			now = now.Add(d)
			ready := make(chan time.Time, 1)
			ready <- now
			return ready
		},
	})
	source := New(db, client, secret.New(db, t.TempDir()), Config{Now: func() time.Time { return now }})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, capsXML)
	}))
	defer srv.Close()
	saved, err := source.Save(t.Context(), SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: srv.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 1, APIWindowSeconds: 60, GrabLimit: 1, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := source.Test(t.Context(), saved.ID); err != nil {
		t.Fatalf("first test: %v", err)
	}
	if len(waits) != 0 {
		t.Fatalf("first test waited %v, want the configured burst", waits)
	}
	if _, _, err := source.Test(t.Context(), saved.ID); err != nil {
		// A wait longer than the call's budget is a refusal from the same retained
		// limiter, so the second send still never reaches the peer early.
		if !strings.Contains(err.Error(), "budget_exhausted") || !strings.Contains(err.Error(), "1m0s") {
			t.Fatalf("second test = %v, want the retained 60s allowance to refuse it", err)
		}
	} else if len(waits) != 1 || waits[0] < 60*time.Second {
		t.Fatalf("second test waits = %v, want the retained 60s allowance", waits)
	}
}

// TestRefusedSendDoesNotFinishPhysical proves the three reserved exchanges count
// as closed attempts while the refused fourth reserves nothing and adds none.
func TestRefusedSendDoesNotFinishPhysical(t *testing.T) {
	source, db := attemptSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	row, err := source.Get(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	searchID, queryID, err := source.openSearch(t.Context(), storedConfig(t, source, saved.ID), "rss", "rss")
	if err != nil {
		t.Fatal(err)
	}
	secretID, secretVersion := source.secretVersion(t.Context(), row.Key)
	l := &ledger{source: source, searchID: searchID, queryID: queryID, sourceID: saved.ID,
		key: row.Key, configRevision: row.ConfigRevision, secretID: secretID, secretVersion: secretVersion}
	for range maxPhysicalPerQuery {
		if err := l.beforeSend(t.Context()); err != nil {
			t.Fatalf("reservation: %v", err)
		}
	}
	if err := l.beforeSend(t.Context()); err == nil {
		t.Fatal("a send above the recorded ceiling was admitted")
	}
	if err := l.finish(t.Context(), outbound.Response{Body: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	var finished int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT physical_finished FROM indexer_search WHERE id = ?`, int64(searchID)).Scan(&finished)
	}); err != nil {
		t.Fatal(err)
	}
	if finished != maxPhysicalPerQuery {
		t.Fatalf("physical_finished = %d, want the %d reserved exchanges and none for the refused send", finished, maxPhysicalPerQuery)
	}
}

// storedConfig loads the configuration row an open search was accepted under.
func storedConfig(t *testing.T, source *Source, id SourceID) storedb.IndexerConfig {
	t.Helper()
	var row storedb.IndexerConfig
	if err := source.db.Read(t.Context(), func(tx *sql.Tx) error {
		loaded, err := storedb.New(tx).GetIndexer(t.Context(), int64(id))
		row = loaded
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return row
}

// TestFiniteSearch proves an empty query is refused before any search row or
// send, and a completed search retains its results once.
func TestFiniteSearch(t *testing.T) {
	source, db := attemptSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") != "the matrix" {
			http.Error(w, "bad query", http.StatusBadRequest)
			return
		}
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.Search(t.Context(), saved.ID, "  "); err == nil {
		t.Fatal("an empty query was admitted")
	}
	var searches int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if searches != 0 {
		t.Fatalf("search rows after an empty query = %d", searches)
	}
	result, err := source.Search(t.Context(), saved.ID, "the matrix")
	if err != nil || len(result.Releases) != 2 {
		t.Fatalf("search = %+v, %v", result, err)
	}
	var resultCount int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT result_count FROM indexer_query ORDER BY id DESC LIMIT 1`).Scan(&resultCount)
	}); err != nil {
		t.Fatal(err)
	}
	if resultCount != 2 {
		t.Fatalf("query result_count = %d, want the two retained releases", resultCount)
	}
}

// TestPhysicalFinishedCountsEveryAttempt proves a retried query counts every
// closed physical exchange, not only its last attempt.
func TestPhysicalFinishedCountsEveryAttempt(t *testing.T) {
	source, db := attemptSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.Search(t.Context(), saved.ID, "movie"); err == nil {
		t.Fatal("an exhausted search completed")
	}
	var finished, attempts int64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT physical_finished FROM indexer_search ORDER BY id DESC LIMIT 1`).Scan(&finished); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM indexer_physical_attempt`).Scan(&attempts)
	}); err != nil {
		t.Fatal(err)
	}
	if finished != attempts || finished != maxPhysicalPerQuery {
		t.Fatalf("physical_finished=%d attempts=%d, want every one of %d", finished, attempts, maxPhysicalPerQuery)
	}
}

// TestSearchCampaignState proves an interactive search keeps its campaign row
// running while it works and complete when it finishes.
func TestSearchCampaignState(t *testing.T) {
	source, db := attemptSource(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, feedXML)
	}))
	defer srv.Close()
	saved := saveSource(t, source, srv.URL, true)
	if _, err := source.Search(t.Context(), saved.ID, "movie"); err != nil {
		t.Fatal(err)
	}
	var state string
	var campaignID sql.NullInt64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM indexer_campaign WHERE source_id = ? AND kind = 'search'`, int64(saved.ID)).Scan(&state); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT campaign_id FROM indexer_query ORDER BY id DESC LIMIT 1`).Scan(&campaignID)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "complete" || !campaignID.Valid {
		t.Fatalf("campaign state=%q query campaign=%v, want complete and bound", state, campaignID)
	}
}
