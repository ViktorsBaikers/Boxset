package metadata

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	seriesT0 int64 = 1700000000
	seriesT1 int64 = 1700000060
	seriesT2 int64 = 1700000120
	seriesT3 int64 = 1700000180
	seriesT4 int64 = 1700000240
	seriesT5 int64 = 1700000300
	seriesT6 int64 = 1700000360
	seriesT7 int64 = 1700000420

	seriesFixtureRef = "tmdb_season_fixture"

	seriesBody = `{"id":401,"season_number":2,"episodes":[{"id":201,"show_id":101,"season_number":2,"episode_number":3,"air_date":"2026-11-07"}]}`
	// seriesBodySHA256 is the independently stated digest of seriesBody.
	seriesBodySHA256 = "aae54e307e93631bb20df6cdd4e582b4af5f28b4a39545f0965dead0073ce8f8"
)

// seriesClient builds the real metadata client over one loopback handler and a
// clock the test advances.
func seriesClient(t *testing.T, handler http.Handler, now *atomic.Int64) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	transport := testTransport(t, nil)
	return NewClient(db, transport, secret.New(db, dir), Config{
		EnvKey: testKey, BaseURL: srv.URL,
		Now: func() time.Time { return time.Unix(now.Load(), 0) },
	})
}

func seriesRequest() SeriesPageRequest {
	return SeriesPageRequest{
		Provider: "tmdb", ProviderID: "101", Order: "tmdb_default", Season: 2,
		Language: "en", Representation: "season_details", ConfigRevision: 7,
		SourceRef: seriesFixtureRef,
	}
}

func TestSeriesNormalizationContract(t *testing.T) {
	digest := sha256.Sum256([]byte(seriesBody))
	if got := hex.EncodeToString(digest[:]); got != seriesBodySHA256 {
		t.Fatalf("fixture body digest = %q, want the stated independent digest", got)
	}
	now := new(atomic.Int64)
	now.Store(seriesT0)
	var sends atomic.Int64
	var fail atomic.Bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := sends.Add(1)
		if fail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if n == 2 {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", "rev-7")
		_, _ = w.Write([]byte(seriesBody))
	})
	client := seriesClient(t, handler, now)
	cache := NewSeriesCache()
	request := seriesRequest()

	// Network acquisition at T0 records the body time and never a provider
	// revision: no admitted source binding exists, so the ETag is not one.
	now.Store(seriesT0)
	network, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("network read: %v", err)
	}
	if network.Request != request || network.APIVersion != "3" || network.SourceRef != seriesFixtureRef {
		t.Fatalf("network scope = %+v/%q/%q", network.Request, network.APIVersion, network.SourceRef)
	}
	if string(network.Body) != seriesBody || network.Evidence.ObservedAt != seriesT0 || network.Evidence.SourceRevision != "" {
		t.Fatalf("network evidence = %+v", network.Evidence)
	}
	if network.Evidence.CacheState != CacheNetwork || network.Evidence.RevalidatedAt != 0 {
		t.Fatalf("network cache state = %+v", network.Evidence)
	}
	if network.Evidence.Provenance.SourceID != "series:101:season:2" ||
		network.Evidence.Provenance.InputSHA256 != seriesBodySHA256 || network.Evidence.Provenance.Owner != "provider" {
		t.Fatalf("network provenance = %+v", network.Evidence.Provenance)
	}
	if got := sends.Load(); got != 1 {
		t.Fatalf("network sends = %d, want 1", got)
	}

	// A fresh scoped hit at T1 keeps the T0 body evidence and sends nothing.
	now.Store(seriesT1)
	hit, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("hit: %v", err)
	}
	if hit.Evidence.CacheState != CacheHit || hit.Evidence.ObservedAt != seriesT0 || sends.Load() != 1 {
		t.Fatalf("hit = %+v, sends %d", hit.Evidence, sends.Load())
	}

	// The entry is expired at T2. The shared outbound client classifies a 304 as
	// a rejected read, so the answer cannot confirm the retained body; the body
	// survives as stale evidence and no acquisition or revalidation time moves.
	now.Store(seriesT2)
	revalidated, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("revalidated: %v", err)
	}
	if revalidated.Evidence.CacheState != CacheStale || revalidated.Evidence.ObservedAt != seriesT0 ||
		revalidated.Evidence.RevalidatedAt != 0 || string(revalidated.Body) != seriesBody {
		t.Fatalf("revalidated = %+v", revalidated.Evidence)
	}
	if sends.Load() != 2 {
		t.Fatalf("revalidated sends = %d, want 2", sends.Load())
	}

	// The next read at T3 is still expired and refreshes normally; the retained
	// stale body never becomes the new acquisition evidence.
	now.Store(seriesT3)
	after, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("post revalidation read: %v", err)
	}
	if after.Evidence.CacheState != CacheNetwork || after.Evidence.ObservedAt != seriesT3 ||
		after.Evidence.RevalidatedAt != 0 {
		t.Fatalf("post revalidation read = %+v", after.Evidence)
	}

	// A fresh hit at T4 sends nothing and keeps the T3 acquisition.
	now.Store(seriesT4)
	fresh, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("fresh read: %v", err)
	}
	if fresh.Evidence.CacheState != CacheHit || fresh.Evidence.ObservedAt != seriesT3 {
		t.Fatalf("fresh read = %+v", fresh.Evidence)
	}

	// A failed refresh at T5 retains the accepted body with stale evidence and
	// no success timestamp at T5.
	fail.Store(true)
	before := sends.Load()
	now.Store(seriesT5)
	stale, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("stale: %v", err)
	}
	if stale.Evidence.CacheState != CacheStale || stale.Evidence.ObservedAt != seriesT3 ||
		stale.Evidence.RevalidatedAt != 0 || string(stale.Body) != seriesBody {
		t.Fatalf("stale = %+v", stale.Evidence)
	}
	if attempts := sends.Load() - before; attempts > 3 {
		t.Fatalf("stale refresh took %d physical attempts, over the bounded three", attempts)
	}

	// A normal miss after invalidation acquires byte-identical bytes again; the
	// acquisition time is T6 and no digest dedupe reuses T3.
	fail.Store(false)
	cache.mu.Lock()
	if entry, ok := cache.entries[seriesCacheScope(request)]; ok {
		cache.bytes -= len(entry.body)
		delete(cache.entries, seriesCacheScope(request))
	}
	cache.mu.Unlock()
	now.Store(seriesT6)
	reacquired, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("reacquired: %v", err)
	}
	if reacquired.Evidence.CacheState != CacheNetwork || reacquired.Evidence.ObservedAt != seriesT6 ||
		reacquired.Evidence.Provenance.InputSHA256 != seriesBodySHA256 || reacquired.Evidence.SourceRevision != "" {
		t.Fatalf("reacquired = %+v", reacquired.Evidence)
	}

	// A later hit never turns the ETag into a provider revision.
	now.Store(seriesT7)
	late, err := client.ReadSeriesPage(t.Context(), cache, request)
	if err != nil {
		t.Fatalf("late hit: %v", err)
	}
	if late.Evidence.CacheState != CacheHit || late.Evidence.ObservedAt != seriesT6 || late.Evidence.SourceRevision != "" {
		t.Fatalf("late hit = %+v", late.Evidence)
	}

	t.Run("independently changed scope misses", func(t *testing.T) {
		warm := NewSeriesCache()
		now.Store(seriesT0)
		if _, err := client.ReadSeriesPage(t.Context(), warm, request); err != nil {
			t.Fatal(err)
		}
		changed := request
		changed.Language = "fr"
		before := sends.Load()
		result, err := client.ReadSeriesPage(t.Context(), warm, changed)
		if err != nil {
			t.Fatal(err)
		}
		if result.Evidence.CacheState != CacheNetwork || result.Evidence.Language != "fr" || sends.Load() != before+1 {
			t.Fatalf("changed language reused a foreign entry: %+v", result.Evidence)
		}
		changed = request
		changed.Representation = "season_details_alt"
		if result, err = client.ReadSeriesPage(t.Context(), warm, changed); err != nil || result.Evidence.CacheState != CacheNetwork {
			t.Fatalf("changed representation reused a foreign entry: %+v, %v", result.Evidence, err)
		}
		changed = request
		changed.ConfigRevision++
		if result, err = client.ReadSeriesPage(t.Context(), warm, changed); err != nil || result.Evidence.CacheState != CacheNetwork {
			t.Fatalf("changed configuration reused a foreign entry: %+v, %v", result.Evidence, err)
		}
	})

	t.Run("request refusals send nothing", func(t *testing.T) {
		before := sends.Load()
		for _, bad := range []SeriesPageRequest{
			{Provider: "tvdb", ProviderID: "101", Order: "tvdb_aired", Season: 2, Language: "en", Representation: "season_details", ConfigRevision: 7},
			{Provider: "tmdb", ProviderID: "0101", Order: "tmdb_default", Season: 2, Language: "en", Representation: "season_details", ConfigRevision: 7},
			{Provider: "tmdb", ProviderID: "101", Order: "tmdb_default", Season: -1, Language: "en", Representation: "season_details", ConfigRevision: 7},
			{Provider: "tmdb", ProviderID: "101", Order: "tmdb_default", Season: 2, Language: "", Representation: "season_details", ConfigRevision: 7},
		} {
			if _, err := client.ReadSeriesPage(t.Context(), NewSeriesCache(), bad); !errors.Is(err, ErrProvider) {
				t.Fatalf("request %+v error = %v, want provider refusal", bad, err)
			}
		}
		if sends.Load() != before {
			t.Fatalf("invalid requests sent %d bytes' worth of calls", sends.Load()-before)
		}
	})
}

func seriesCacheScope(request SeriesPageRequest) seriesPageKey {
	digest := sha256.Sum256([]byte(testKey))
	return seriesPageKey{
		provider: request.Provider, providerID: request.ProviderID, order: request.Order,
		season: request.Season, language: request.Language, representation: request.Representation,
		configRevision: request.ConfigRevision, credential: hex.EncodeToString(digest[:]),
	}
}

func TestSeriesPageRefusals(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		body    string
		env     string
		wantErr error
	}{
		{"unauthorized", http.StatusUnauthorized, "", testKey, ErrKeyInvalid},
		{"not found", http.StatusNotFound, "", testKey, ErrNotFound},
		{"malformed utf8", http.StatusOK, string([]byte{0xff, 0xfe}), testKey, ErrProvider},
		{"truncated", http.StatusOK, `{"id":401`, testKey, ErrProvider},
		{"oversized", http.StatusOK, strings.Repeat(" ", ingest.MaxJSONBytes+1), testKey, ErrProvider},
		{"revalidated without a retained body", http.StatusNotModified, "", testKey, ErrProvider},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			now := new(atomic.Int64)
			now.Store(seriesT0)
			client := seriesClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}), now)
			_, err := client.ReadSeriesPage(t.Context(), NewSeriesCache(), seriesRequest())
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestSeriesCacheBounds(t *testing.T) {
	cache := NewSeriesCache()
	for i := range maxSeriesCacheEntries + 64 {
		key := seriesPageKey{provider: "tmdb", providerID: "101", order: "tmdb_default", season: i + 1, language: "en", representation: "season_details", configRevision: 7, credential: "c"}
		cache.store(&seriesPageEntry{key: key, body: []byte(`{}`), observedAt: seriesT0 + int64(i)})
	}
	if len(cache.entries) != maxSeriesCacheEntries {
		t.Fatalf("cache holds %d entries, want the %d bound", len(cache.entries), maxSeriesCacheEntries)
	}
	if cache.bytes > maxSeriesCacheBytes {
		t.Fatalf("cache holds %d bytes, over the %d bound", cache.bytes, maxSeriesCacheBytes)
	}
	big := make([]byte, maxSeriesCacheBytes/4)
	for i := range 8 {
		key := seriesPageKey{provider: "tmdb", providerID: "202", order: "tmdb_default", season: i + 1, language: "en", representation: "season_details", configRevision: 7, credential: "c"}
		cache.store(&seriesPageEntry{key: key, body: big, observedAt: seriesT0})
	}
	if cache.bytes > maxSeriesCacheBytes {
		t.Fatalf("cache holds %d bytes after large bodies, over the bound", cache.bytes)
	}
}
