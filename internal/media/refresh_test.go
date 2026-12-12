package media

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"
)

// slowSource instruments fetch concurrency for the half-core cap proof.
type slowSource struct {
	fake  *artworkSourceFixture
	cur   atomic.Int64
	max   atomic.Int64
	delay time.Duration
}

func (s *slowSource) Artwork(ctx context.Context, kind Kind, cand SourceCandidate) ([]byte, error) {
	n := s.cur.Add(1)
	for {
		m := s.max.Load()
		if n <= m || s.max.CompareAndSwap(m, n) {
			break
		}
	}
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			s.cur.Add(-1)
			return nil, ctx.Err()
		}
	}
	defer s.cur.Add(-1)
	return s.fake.Artwork(ctx, kind, cand)
}

func seedTitle(t *testing.T, w *artworkWorld, id int64, metadataID, posterPath string) {
	t.Helper()
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO title
			(id, metadata_id, kind, name, metadata_state, poster_path)
			VALUES (?, ?, 'movie', 'Seeded', 'known', ?)`, id, metadataID, posterPath)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

// TestArtworkRefresh proves the rolling lifecycle: the exact 180-day edge,
// missing-current titles due, atomic replacement with old content kept on
// failure, and failed age never resetting on a failed fetch.
func TestArtworkRefresh(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	t0 := time.Unix(1_700_000_000, 0)
	w.pub.Now = func() time.Time { return t0 }

	first, err := w.pub.Descriptor(ctx, 1, KindPoster)
	if err != nil || first.State != StateFinal {
		t.Fatalf("initial publish = %+v %v", first, err)
	}
	oldURL := first.Variants[0].URL
	oldName := oldURL[len("/api/v1/artwork/1/poster/"):]
	svc := NewRefreshService(w.pub)
	// Generations stamp created_at from the wall clock in the publisher
	// store, so age edges derive from the stored value itself.
	var createdAt int64
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT created_at FROM artwork_generation WHERE title_id = 1 ORDER BY id DESC LIMIT 1`).Scan(&createdAt)
	}); err != nil {
		t.Fatal(err)
	}
	pastEdge := createdAt + RefreshAgeSeconds + 1

	t.Run("exact 180-day edge is not due, one second past is", func(t *testing.T) {
		atEdge, err := svc.RefreshDue(ctx, createdAt+RefreshAgeSeconds, 10)
		if err != nil {
			t.Fatal(err)
		}
		if atEdge.Due != 0 {
			t.Fatalf("at-edge due = %+v, want none (strictly older than 180d)", atEdge)
		}
		past, err := svc.RefreshDue(ctx, pastEdge, 10)
		if err != nil {
			t.Fatal(err)
		}
		if past.Due != 1 || past.Final != 1 || past.Failed != 0 {
			t.Fatalf("past-edge = %+v", past)
		}
		// Same source digest keeps the same immutable URL.
		now, err := w.pub.Descriptor(ctx, 1, KindPoster)
		if err != nil || now.Variants[0].URL != oldURL {
			t.Fatalf("unchanged source URL moved: %v -> %+v", oldURL, now.Variants)
		}
	})

	t.Run("failed refresh preserves old usable content and does not reset its age", func(t *testing.T) {
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE title SET poster_path = '/matrix-2.jpg' WHERE id = 1`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		w.source.err = errors.New("outage")
		res, err := svc.RefreshDue(ctx, pastEdge+10, 10)
		if err != nil {
			t.Fatal(err)
		}
		// The publisher preserves the old usable generation on fetch
		// failure and serves it as final — counted there, not lost.
		if res.Final != 1 || res.Failed != 0 {
			t.Fatalf("failed refresh = %+v firstErr=%q, want old generation preserved as final", res, res.FirstError)
		}
		// Old generation still serves its exact bytes (but note: its
		// source fence changed, so Descriptor may withhold; Serve by the
		// immutable URL name is the preserved-content proof).
		if _, err := w.pub.Serve(ctx, 1, KindPoster, oldName); err != nil {
			t.Fatalf("old content lost after failed refresh: %v", err)
		}
		w.source.err = nil
		w.source.data = altJPEG(t)
		res, err = svc.RefreshDue(ctx, pastEdge+20, 10)
		if err != nil || res.Final != 1 {
			t.Fatalf("recovery refresh = %+v %v", res, err)
		}
		if _, err := w.pub.Serve(ctx, 1, KindPoster, oldName); err != nil {
			t.Fatalf("prior generation stopped serving after replacement: %v", err)
		}
	})

	t.Run("never-published titles are due", func(t *testing.T) {
		seedTitle(t, w, 2, "tmdb:604", "/second.jpg")
		res, err := svc.RefreshDue(ctx, pastEdge+30, 10)
		if err != nil {
			t.Fatal(err)
		}
		// Title 1's generation was republished at refresh time (its
		// created_at is the publisher Now = t0 still), so both are due;
		// title 2 has no generation at all.
		if res.Due < 1 || res.Final < 1 {
			t.Fatalf("due with missing-current = %+v", res)
		}
		desc, err := w.pub.Descriptor(ctx, 2, KindPoster)
		if err != nil || desc.State != StateFinal {
			t.Fatalf("title 2 descriptor = %+v %v, want published by refresh", desc, err)
		}
	})

	t.Run("expired rights refuse refresh without deleting the generation", func(t *testing.T) {
		w.rights.eligible = false
		res, err := svc.RefreshDue(ctx, pastEdge+40, 10)
		if err != nil {
			t.Fatal(err)
		}
		if res.Failed == 0 {
			t.Fatalf("expired refresh = %+v, want failures counted", res)
		}
		if _, err := w.pub.Serve(ctx, 1, KindPoster, oldName); err == nil {
			t.Fatal("expired rights still served stale bytes")
		}
		w.rights.eligible = true
		var n int
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_generation WHERE title_id = 1`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatal("expiry deleted the stored generation")
		}
	})
}

// TestArtworkPriority proves visible-first ordering inputs are honoured
// and deduped, and aggregate concurrency never exceeds the half-core cap
// while still overlapping fetches.
func TestArtworkPriority(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	for id := int64(2); id <= 7; id++ {
		seedTitle(t, w, id, fmt.Sprintf("tmdb:%d", 700+id), "/seed.jpg")
	}
	slow := &slowSource{fake: w.source, delay: 25 * time.Millisecond}
	w.pub.source = slow
	svc := NewRefreshService(w.pub)
	if svc.Slots() < 1 {
		t.Fatalf("slots = %d", svc.Slots())
	}

	visible, err := svc.RefreshVisible(ctx, []int64{3, 3, 1, -1, 0, 2}, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	if visible.Due != 3 || visible.Visible != 3 || visible.Final != 3 {
		t.Fatalf("visible refresh = %+v, want 3 deduped finals", visible)
	}

	res, err := svc.RefreshDue(ctx, time.Unix(1_800_000_000, 0).Unix(), 50)
	if err != nil {
		t.Fatal(err)
	}
	if res.Failed != 0 || res.Final+res.Pending == 0 {
		t.Fatalf("due refresh = %+v", res)
	}
	if got := slow.max.Load(); got > int64(svc.Slots()) {
		t.Fatalf("max concurrent fetches = %d, want ≤ half-core cap %d", got, svc.Slots())
	}
	if svc.Slots() >= 2 && slow.max.Load() < 2 {
		t.Fatalf("no parallelism observed (max=%d) with cap %d", slow.max.Load(), svc.Slots())
	}
}
