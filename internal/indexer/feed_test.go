package indexer

import (
	"context"
	"errors"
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
)

func feedConsumer(id int64) FeedConsumer {
	return FeedConsumer{Kind: "movie", Namespace: "consumer-ns", ID: id, Revision: 1,
		TargetSetID: 1, TargetSetRevision: 1, TargetDigest: strings.Repeat("a", 64)}
}

// TestM06FeedDelivery proves one physical fetch is captured once and retained
// for two independent same-kind consumers, ack lands only after durable
// handling, and a stale ack refuses without disturbing the sibling.
func TestM06FeedDelivery(t *testing.T) {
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
	var feedHits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("t") == "caps" {
			_, _ = fmt.Fprint(w, schemaCapsVector)
			return
		}
		feedHits.Add(1)
		_, _ = fmt.Fprint(w, schemaFeedVector)
	}))
	defer srv.Close()
	saved := enableSource(t, source, saveSourceKey(t, source, "feed", "Feed Indexer", srv.URL))
	if _, _, err := source.Test(t.Context(), saved.ID); err != nil {
		t.Fatal(err)
	}

	// Incomplete or consumer-less captures refuse before any durable row.
	if _, err := source.CaptureFeed(t.Context(), saved.ID, RSSResult{State: "partial"}, []FeedConsumer{feedConsumer(1)}); !errors.Is(err, ErrFeedNotComplete) {
		t.Fatalf("partial capture err = %v", err)
	}
	if _, err := source.CaptureFeed(t.Context(), saved.ID, RSSResult{State: "complete"}, nil); !errors.Is(err, ErrFeedNoConsumers) {
		t.Fatalf("no-consumer capture err = %v", err)
	}
	dup := feedConsumer(1)
	if _, err := source.CaptureFeed(t.Context(), saved.ID, RSSResult{State: "complete"}, []FeedConsumer{dup, dup}); !errors.Is(err, ErrFeedBadConsumer) {
		t.Fatalf("duplicate consumer err = %v", err)
	}

	c1, c2 := feedConsumer(1), feedConsumer(2)
	cap1, result, err := source.RSSDeliver(t.Context(), saved.ID, 30, nil, []FeedConsumer{c1, c2})
	if err != nil {
		t.Fatalf("rss deliver: %v", err)
	}
	if feedHits.Load() != 1 {
		t.Fatalf("physical fetches = %d, want 1 shared fetch", feedHits.Load())
	}
	if len(result.Releases) != 1 || cap1.Deliveries != 2 || cap1.State != "initial" || cap1.RunID <= 0 {
		t.Fatalf("capture = %+v releases=%d", cap1, len(result.Releases))
	}
	rel := result.Releases[0]

	pending, err := source.PendingFeedDeliveries(t.Context(), "consumer-ns", 10)
	if err != nil || len(pending) != 2 {
		t.Fatalf("pending = %d, %v want both consumers retained", len(pending), err)
	}

	// Ack consumer 1 after its durable handling; sibling stays pending.
	if err := source.AcknowledgeFeedDelivery(t.Context(), c1, cap1.RunID, int64(rel.Ref.ID), 1, 7, 1, "handler-ns"); err != nil {
		t.Fatalf("ack c1: %v", err)
	}
	if err := source.AcknowledgeFeedDelivery(t.Context(), c1, cap1.RunID, int64(rel.Ref.ID), 1, 7, 1, "handler-ns"); !errors.Is(err, ErrFeedAckStale) {
		t.Fatalf("replay ack err = %v, want stale refusal", err)
	}
	pending, err = source.PendingFeedDeliveries(t.Context(), "consumer-ns", 10)
	if err != nil || len(pending) != 1 || pending[0].ConsumerID != 2 {
		t.Fatalf("pending after ack = %+v, %v want only consumer 2", pending, err)
	}

	// Second capture reuses the checkpoint (CAS on its current revision).
	cap2, err := source.CaptureFeed(t.Context(), saved.ID, result, []FeedConsumer{c1})
	if err != nil || cap2.CheckpointID != cap1.CheckpointID || cap2.RunID == cap1.RunID || cap2.State != "covered" {
		t.Fatalf("second capture = %+v, %v", cap2, err)
	}

	// A page that never reaches the previous marker proves a gap, not coverage;
	// its deliveries still land for their consumer.
	gapCap, err := source.CaptureFeed(t.Context(), saved.ID, RSSResult{State: "complete", Releases: []Release{{Key: "unrelated-newest", Ref: ReleaseRef{ID: 999001, QueryID: 1}}}}, []FeedConsumer{c1})
	if err != nil || gapCap.State != "gap" || gapCap.Deliveries != 1 {
		t.Fatalf("gap capture = %+v, %v", gapCap, err)
	}
}
