package metadata

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const testKey = "0123456789abcdef0123456789abcdef"

// noopSlot admits every physical send; these proofs are not measuring the
// runtime's ceiling.
func noopSlot(context.Context) (func(), error) { return func() {}, nil }

// testTransport builds the real shared outbound client over a loopback service.
func testTransport(t *testing.T, wrap func(http.RoundTripper) http.RoundTripper) *outbound.Client {
	t.Helper()
	if wrap == nil {
		wrap = func(rt http.RoundTripper) http.RoundTripper { return rt }
	}
	client := outbound.New(outbound.Config{
		Slot:      noopSlot,
		Transport: wrap,
		Now:       func() time.Time { return time.Unix(10, 0) },
		After: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			ch <- time.Unix(10, 0)
			return ch
		},
		Version: "test",
	})
	t.Cleanup(func() { _ = client.Close(context.Background()) })
	return client
}

func testClient(t *testing.T, status int, payload string, env string) (*Client, *store.DB) {
	t.Helper()
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("api_key") == "" {
			t.Error("request carried no api_key")
		}
		if got := r.Header.Get("User-Agent"); !strings.HasPrefix(got, "Boxset/test ") {
			t.Errorf("User-Agent = %q, want the shared Boxset agent", got)
		}
		if status == http.StatusUnauthorized {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewClient(db, testTransport(t, nil), secret.New(db, dir), Config{EnvKey: env, BaseURL: srv.URL, Now: func() time.Time { return time.Unix(10, 0) }}), db
}

func TestMetadataClientConstruction(t *testing.T) {
	var calls atomic.Int64
	noIO := NewClient(nil, testTransport(t, func(http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) {
			calls.Add(1)
			return nil, errors.New("must not run")
		})
	}), secret.New(nil, t.TempDir()), Config{EnvKey: testKey})
	if calls.Load() != 0 {
		t.Fatal("construction performed provider I/O")
	}
	if got, want := Mask(testKey), "••••"+testKey[len(testKey)-4:]; got != want {
		t.Fatalf("Mask = %q, want %q", got, want)
	}
	_ = noIO
	c, _ := testClient(t, http.StatusOK, `{}`, testKey)
	st, err := c.Status(t.Context())
	if err != nil || !st.Configured || st.Source != "env" || strings.Contains(st.Masked, testKey) {
		t.Fatalf("env Status = %+v, %v", st, err)
	}
}

// TestMetadataUsesSharedOutbound proves the provider call travels the shared
// client: the Boxset user agent and the key as its scoped query credential.
func TestMetadataUsesSharedOutbound(t *testing.T) {
	c, _ := testClient(t, http.StatusOK, `{"id":603,"title":"The Matrix"}`, testKey)
	if _, err := c.GetMovie(t.Context(), 603); err != nil {
		t.Fatal(err)
	}
}

func TestTMDBKey(t *testing.T) {
	c, db := testClient(t, http.StatusOK, `{"images":{"base_url":"https://image.tmdb.org/t/p/"}}`, "")
	st, err := c.SaveKey(t.Context(), testKey)
	if err != nil || !st.Configured || st.Masked == testKey {
		t.Fatalf("SaveKey = %+v, %v", st, err)
	}
	key, err := c.ReadKey(t.Context())
	if err != nil || key != testKey {
		t.Fatalf("ReadKey = %q, %v", key, err)
	}
	var ciphertext []byte
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT ciphertext FROM secret WHERE purpose = ? AND is_current = 1`, PurposeTMDB).Scan(&ciphertext)
	}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ciphertext), testKey) {
		t.Fatal("stored ciphertext contains the plaintext key")
	}
}

func TestTMDBKeyInvalidNeverStores(t *testing.T) {
	c, db := testClient(t, http.StatusUnauthorized, "", "")
	if _, err := c.SaveKey(t.Context(), testKey); !errors.Is(err, ErrKeyInvalid) {
		t.Fatalf("SaveKey error = %v, want key_invalid", err)
	}
	var rows int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM secret`).Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if rows != 0 {
		t.Fatalf("invalid key stored %d rows", rows)
	}
}

// TestCorruptStoredKeyNeverFallsBack proves a stored record that cannot open is
// refused even when a development environment key is set: Status reports it as
// configured and unreadable, ReadKey returns ErrKeyUnreadable, and Search never
// reaches the provider with the environment key.
func TestCorruptStoredKeyNeverFallsBack(t *testing.T) {
	c, db := testClient(t, http.StatusOK, `{"images":{"base_url":"x"}}`, testKey)
	if _, err := c.SaveKey(t.Context(), testKey); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE secret SET ciphertext = ? WHERE purpose = ? AND is_current = 1`,
			[]byte("corrupt-ciphertext"), PurposeTMDB)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	status, err := c.Status(t.Context())
	if err != nil || !status.Configured || !status.Unreadable || status.Masked != "" || status.Source != "stored" {
		t.Fatalf("Status = %+v, %v; want configured and unreadable", status, err)
	}
	if _, err := c.ReadKey(t.Context()); !errors.Is(err, ErrKeyUnreadable) {
		t.Fatalf("ReadKey = %v, want key_unreadable", err)
	}
	if _, err := c.Search(t.Context(), "matrix"); !errors.Is(err, ErrKeyUnreadable) {
		t.Fatalf("Search = %v, want key_unreadable, never the environment key", err)
	}
}

func TestMovieFacts(t *testing.T) {
	c, _ := testClient(t, http.StatusOK, `{"id":603,"title":"The Matrix","overview":"A hacker.","poster_path":"/p.jpg","backdrop_path":"/b.jpg","release_date":"1999-03-30","runtime":136}`, testKey)
	facts, err := c.GetMovie(t.Context(), 603)
	if err != nil {
		t.Fatal(err)
	}
	if facts.TMDBID != 603 || facts.Title != "The Matrix" || facts.Year == nil || *facts.Year != 1999 || facts.RuntimeMinutes != 136 || facts.BackdropPath != "/b.jpg" {
		t.Fatalf("facts = %+v", facts)
	}
}

func TestMovieDescription(t *testing.T) {
	c, db := testClient(t, http.StatusOK, `{"id":603,"title":"The Matrix","overview":"A hacker.","poster_path":"/p.jpg","backdrop_path":"/b.jpg","release_date":"1999-03-30"}`, testKey)
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	facts, err := c.GetMovie(t.Context(), 603)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return ApplyMovieFacts(t.Context(), tx, titleID, facts)
	}); err != nil {
		t.Fatal(err)
	}
	var read MovieFacts
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		read, err = ReadMovieFacts(t.Context(), tx, titleID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if read.Title != "The Matrix" || read.Year == nil || *read.Year != 1999 || read.Overview != "A hacker." {
		t.Fatalf("read facts = %+v", read)
	}
	if read.BackdropPath != "/b.jpg" {
		t.Fatalf("stored backdrop fact = %q, want /b.jpg", read.BackdropPath)
	}
}

func TestDescriptionCache(t *testing.T) {
	c, db := testClient(t, http.StatusOK, `{"id":603,"title":"The Matrix","overview":"A hacker.","poster_path":"/p.jpg","release_date":"1999-03-30"}`, testKey)
	var titleID int64
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := c.Refresh(t.Context(), titleID); err != nil {
		t.Fatal(err)
	}
	if err := c.Refresh(t.Context(), titleID); err != nil {
		t.Fatal(err)
	}
	broken := NewClient(db, testTransport(t, func(http.RoundTripper) http.RoundTripper {
		return roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("offline") })
	}), secret.New(db, t.TempDir()), Config{EnvKey: testKey, BaseURL: "http://127.0.0.1:1", Now: func() time.Time { return time.Unix(10, 0) }})
	if err := broken.Refresh(t.Context(), titleID); !errors.Is(err, ErrProvider) {
		t.Fatalf("outage refresh = %v, want provider_error", err)
	}
	var state, name string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT metadata_state, name FROM title WHERE id = ?`, titleID).Scan(&state, &name)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "stale" || name != "The Matrix" {
		t.Fatalf("after outage state=%q name=%q, want stale and preserved name", state, name)
	}
}

// roundTripFunc is one scripted transport.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// TestSaveKeyRechecksAuthority proves the credential write runs the
// composition's use-time check inside its own transaction: a refused check
// stores nothing.
func TestSaveKeyRechecksAuthority(t *testing.T) {
	dir := t.TempDir()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"images":{"base_url":"x"}}`))
	}))
	t.Cleanup(srv.Close)
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	sentinel := errors.New("revoked")
	c := NewClient(db, testTransport(t, nil), secret.New(db, dir), Config{
		BaseURL: srv.URL,
		Authorize: func(context.Context, *sql.Tx) error {
			return sentinel
		},
	})
	if _, err := c.SaveKey(t.Context(), testKey); !errors.Is(err, sentinel) {
		t.Fatalf("SaveKey under a refused check = %v", err)
	}
	var rows int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM secret`).Scan(&rows)
	}); err != nil || rows != 0 {
		t.Fatalf("secret rows after a refused check = %d, %v", rows, err)
	}
}

func TestArtworkBackdropTier(t *testing.T) {
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		_, _ = w.Write([]byte("jpeg"))
	}))
	t.Cleanup(srv.Close)
	client := NewClient(nil, testTransport(t, nil), nil, Config{EnvKey: testKey, ImageBaseURL: srv.URL})
	if _, err := client.ArtworkBackdrop(t.Context(), "/backdrop.jpg"); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 1 || paths[0] != "/w1280/backdrop.jpg" {
		t.Fatalf("backdrop paths = %v, want /w1280/backdrop.jpg", paths)
	}
	if _, err := client.Artwork(t.Context(), "/poster.jpg", 1280); !errors.Is(err, ErrArtworkSize) {
		t.Fatalf("poster tier 1280 = %v, want ErrArtworkSize (poster tiers stay 342/500)", err)
	}
	if _, err := client.ArtworkBackdrop(t.Context(), "/original/backdrop.jpg"); err == nil {
		t.Fatal("sized backdrop path admitted")
	}
}

func TestMetadataPersonSearch(t *testing.T) {
	payload := `{"page":1,"total_results":2,"total_pages":1,"results":[
		{"id":31,"name":"Ada Person","known_for":[{"title":"Known Film"},{"name":"Known Series"}]},
		{"id":32,"name":"Ada Person","known_for":[]}]}`
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	c := NewClient(db, testTransport(t, nil), secret.New(db, dir), Config{EnvKey: testKey, BaseURL: srv.URL, Now: func() time.Time { return time.Unix(10, 0) }})
	page, err := c.PersonSearch(t.Context(), "ada", "en-US", 1)
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/search/person" {
		t.Fatalf("path = %s, want /search/person", gotPath)
	}
	for _, want := range []string{"query=ada", "include_adult=false", "language=en-US", "page=1"} {
		if !strings.Contains(gotQuery, want) {
			t.Fatalf("query %q missing %s", gotQuery, want)
		}
	}
	if len(page.People) != 2 || page.People[0].ID != 31 || page.People[0].Name != "Ada Person" ||
		len(page.People[0].KnownFor) != 2 || page.People[0].KnownFor[1] != "Known Series" {
		t.Fatalf("page = %+v", page)
	}
	if page.TotalResults != 2 {
		t.Fatalf("total = %d, want 2", page.TotalResults)
	}
}

func TestDecodePersonSearchStrict(t *testing.T) {
	bad := []string{
		`{"page":1,"total_results":1,"total_pages":1,"results":[{"id":null,"name":"X"}]}`,
		`{"page":1,"total_results":1,"total_pages":1,"results":[{"name":"X"}]}`,
		`{"page":1,"total_results":1,"total_pages":1,"results":[{"id":0,"name":"X"}]}`,
		`{"page":1,"total_results":1,"total_pages":1,"results":[{"id":9223372036854775808,"name":"X"}]}`,
		`{"page":1,"total_results":1,"total_pages":1,"results":[{"id":7,"name":""}]}`,
		`{"page":1,"total_results":1,"total_pages":1,"results":[{"id":7}]}`,
	}
	for _, body := range bad {
		if _, err := DecodePersonSearch([]byte(body)); !errors.Is(err, ErrProvider) {
			t.Fatalf("body %s err = %v, want ErrProvider", body, err)
		}
	}
	good, err := DecodePersonSearch([]byte(`{"page":2,"total_results":21,"total_pages":2,"results":[{"id":7,"name":"X"}]}`))
	if err != nil || good.Page != 2 || len(good.People) != 1 {
		t.Fatalf("good page = %+v, %v", good, err)
	}
}
