package media

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
)

type posterFixture struct {
	mu    sync.Mutex
	calls []PosterSize
	data  []byte
	err   error
}

func (f *posterFixture) Poster(_ context.Context, _ string, size PosterSize) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, size)
	return f.data, f.err
}

func (f *posterFixture) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type rightsFixture struct {
	eligible   bool
	reason     string
	posterPath string
}

func (r rightsFixture) ObservePoster(context.Context, int64) (PosterObservation, error) {
	return PosterObservation{Eligible: r.eligible, Reason: r.reason, PosterPath: r.posterPath}, nil
}

// blockingSource holds its answer until released, so an invalidation can land
// while the fetch is in flight.
type blockingSource struct {
	data    []byte
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	calls   atomic.Int64
}

func (s *blockingSource) Poster(context.Context, string, PosterSize) ([]byte, error) {
	if s.calls.Add(1) == 1 {
		s.once.Do(func() { close(s.entered) })
		<-s.release
	}
	return s.data, nil
}

func testJPEG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 200, A: 255})
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, nil); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestPoster(t *testing.T) {
	t.Run("repeat_view_serves_cached_bytes_as_is", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<20, MaxPosterBytes)
		first, err := cache.Get(t.Context(), 7, PosterGrid)
		if err != nil {
			t.Fatal(err)
		}
		second, err := cache.Get(t.Context(), 7, PosterGrid)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(first.Bytes, data) || !bytes.Equal(second.Bytes, data) {
			t.Fatal("served bytes differ from the provider JPEG")
		}
		if first.ETag == "" || first.ETag != second.ETag {
			t.Fatalf("ETag = %q then %q", first.ETag, second.ETag)
		}
		if source.callCount() != 1 {
			t.Fatalf("source calls = %d, want 1 cache miss", source.callCount())
		}
		if _, err := cache.Get(t.Context(), 7, PosterDetail); err != nil {
			t.Fatal(err)
		}
		if source.callCount() != 2 {
			t.Fatalf("detail tier calls = %d, want its own miss", source.callCount())
		}
		t.Logf("POSTER-PASS repeat tier=%d bytes=%d etag=%s", PosterGrid, len(first.Bytes), first.ETag)
	})

	t.Run("corrupt_bytes_reason", func(t *testing.T) {
		cache := NewPosterCache(&posterFixture{data: []byte("not a jpeg")}, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<20, MaxPosterBytes)
		_, err := cache.Get(t.Context(), 8, PosterGrid)
		var refused *PosterError
		if !errors.As(err, &refused) || refused.Reason != ReasonPosterCorrupt {
			t.Fatalf("corrupt poster = %v, want %s", err, ReasonPosterCorrupt)
		}
	})

	t.Run("oversize_cap_plus_one_reason", func(t *testing.T) {
		cache := NewPosterCache(&posterFixture{data: make([]byte, MaxPosterBytes+1)}, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<30, MaxPosterBytes)
		_, err := cache.Get(t.Context(), 9, PosterGrid)
		var refused *PosterError
		if !errors.As(err, &refused) || refused.Reason != ReasonPosterOversize {
			t.Fatalf("oversize poster = %v, want %s", err, ReasonPosterOversize)
		}
		if refused.Params["bytes"] != strconv.Itoa(MaxPosterBytes+1) {
			t.Fatalf("oversize params = %v", refused.Params)
		}
	})

	t.Run("byte_cap_evicts_insertion_order_not_access_order", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 2*len(data)+1, MaxPosterBytes)
		for id := int64(1); id <= 2; id++ {
			if _, err := cache.Get(t.Context(), id, PosterGrid); err != nil {
				t.Fatal(err)
			}
		}
		// Touching the first entry does not protect it from insertion-order eviction.
		if _, err := cache.Get(t.Context(), 1, PosterGrid); err != nil {
			t.Fatal(err)
		}
		if source.callCount() != 2 {
			t.Fatalf("source calls = %d, want 2", source.callCount())
		}
		if _, err := cache.Get(t.Context(), 3, PosterGrid); err != nil {
			t.Fatal(err)
		}
		if _, err := cache.Get(t.Context(), 1, PosterGrid); err != nil {
			t.Fatal(err)
		}
		if source.callCount() != 4 {
			t.Fatalf("evicted entry calls = %d, want the oldest refetched", source.callCount())
		}
	})

	t.Run("rights_checked_before_cache_bytes", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		rights := rightsFixture{eligible: true, posterPath: "/poster.jpg"}
		cache := NewPosterCache(source, rights, 1<<20, MaxPosterBytes)
		if _, err := cache.Get(t.Context(), 11, PosterGrid); err != nil {
			t.Fatal(err)
		}
		rights = rightsFixture{eligible: false, reason: "rights_unavailable"}
		cache.rights = rights
		_, err := cache.Get(t.Context(), 11, PosterGrid)
		var refused *PosterError
		if !errors.As(err, &refused) || refused.Reason != ReasonPosterRights {
			t.Fatalf("expired poster = %v, want %s", err, ReasonPosterRights)
		}
		if source.callCount() != 1 {
			t.Fatalf("expired cache read fetched %d times", source.callCount())
		}
	})

	t.Run("restart_reopen_cannot_revive_expired_bytes", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<20, MaxPosterBytes)
		if _, err := cache.Get(t.Context(), 12, PosterGrid); err != nil {
			t.Fatal(err)
		}
		restarted := NewPosterCache(source, rightsFixture{eligible: false, reason: "rights_unavailable"}, 1<<20, MaxPosterBytes)
		_, err := restarted.Get(t.Context(), 12, PosterGrid)
		var refused *PosterError
		if !errors.As(err, &refused) || refused.Reason != ReasonPosterRights {
			t.Fatalf("restarted expired poster = %v", err)
		}
		if source.callCount() != 1 {
			t.Fatalf("restart refetched expired bytes: calls=%d", source.callCount())
		}
	})

	t.Run("truncated_body_is_refused", func(t *testing.T) {
		data := testJPEG(t)
		cache := NewPosterCache(&posterFixture{data: data[:len(data)-2]}, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<20, MaxPosterBytes)
		_, err := cache.Get(t.Context(), 13, PosterGrid)
		var refused *PosterError
		if !errors.As(err, &refused) || refused.Reason != ReasonPosterCorrupt {
			t.Fatalf("truncated poster = %v, want %s", err, ReasonPosterCorrupt)
		}
	})

	t.Run("rights_refusal_drops_cached_bytes", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		rights := rightsFixture{eligible: true, posterPath: "/poster.jpg"}
		cache := NewPosterCache(source, rights, 1<<20, MaxPosterBytes)
		if _, err := cache.Get(t.Context(), 14, PosterGrid); err != nil {
			t.Fatal(err)
		}
		cache.rights = rightsFixture{eligible: false, reason: "rights_unavailable"}
		if _, err := cache.Get(t.Context(), 14, PosterGrid); err == nil {
			t.Fatal("expired poster was served")
		}
		cache.rights = rightsFixture{eligible: true, posterPath: "/poster.jpg"}
		if _, err := cache.Get(t.Context(), 14, PosterGrid); err != nil {
			t.Fatal(err)
		}
		if source.callCount() != 2 {
			t.Fatalf("refused entry survived the drop: calls=%d", source.callCount())
		}
	})

	t.Run("changed_representation_forces_a_new_read", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/old.jpg"}, 1<<20, MaxPosterBytes)
		if _, err := cache.Get(t.Context(), 17, PosterGrid); err != nil {
			t.Fatal(err)
		}
		cache.rights = rightsFixture{eligible: true, posterPath: "/new.jpg"}
		if _, err := cache.Get(t.Context(), 17, PosterGrid); err != nil {
			t.Fatal(err)
		}
		if source.callCount() != 2 {
			t.Fatalf("changed representation reused the old key: calls=%d", source.callCount())
		}
	})

	t.Run("replacement_does_not_duplicate_insertion_order", func(t *testing.T) {
		data := testJPEG(t)
		source := &posterFixture{data: data}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 2*len(data), MaxPosterBytes)
		key := posterKey{titleID: 18, posterPath: "/poster.jpg", size: PosterGrid}
		cache.mu.Lock()
		cache.store(key, Poster{Bytes: data, Size: PosterGrid})
		cache.store(key, Poster{Bytes: data, Size: PosterGrid})
		order := len(cache.order)
		cache.mu.Unlock()
		if order != 1 {
			t.Fatalf("insertion order = %d entries, want 1 after replacement", order)
		}
	})

	t.Run("in_flight_fetch_retries_once_after_invalidate", func(t *testing.T) {
		source := &blockingSource{data: testJPEG(t), entered: make(chan struct{}), release: make(chan struct{})}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<20, MaxPosterBytes)
		done := make(chan error, 1)
		go func() {
			_, err := cache.Get(t.Context(), 16, PosterGrid)
			done <- err
		}()
		<-source.entered
		cache.Invalidate(16)
		close(source.release)
		if err := <-done; err != nil {
			t.Fatalf("fetch after invalidation = %v, want one retry", err)
		}
		if source.calls.Load() != 2 {
			t.Fatalf("invalidated generation was not retried: calls=%d", source.calls.Load())
		}
		if _, err := cache.Get(t.Context(), 16, PosterGrid); err != nil {
			t.Fatal(err)
		}
		if source.calls.Load() != 2 {
			t.Fatalf("retried bytes were cached: calls=%d", source.calls.Load())
		}
	})

	t.Run("invalid_tier_is_refused_before_source", func(t *testing.T) {
		source := &posterFixture{data: testJPEG(t)}
		cache := NewPosterCache(source, rightsFixture{eligible: true, posterPath: "/poster.jpg"}, 1<<20, MaxPosterBytes)
		if _, err := cache.Get(t.Context(), 1, PosterSize(780)); err == nil {
			t.Fatal("unadmitted poster tier was served")
		}
		if source.callCount() != 0 {
			t.Fatal("invalid tier reached the source")
		}
	})
}
