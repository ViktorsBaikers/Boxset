package server

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
)

// TestEventIndexerConfigPostCommit proves an indexers frame is published only
// after the source save commits: a created source arrives as one created
// frame and is already listed when the frame is read, while a save that
// fails (a duplicate key) publishes nothing — the next frame on the stream
// is the system sentinel published after the failure, not a source change.
func TestEventIndexerConfigPostCommit(t *testing.T) {
	_, cookie, ts, hub := eventWorld(t, []string{auth.RightStatusRead, auth.RightProvidersManage})
	stream := openEventStream(t, ts, cookie, "")
	if _, event, _ := stream.next(t); event != "hello" {
		t.Fatalf("first frame = %q, want hello", event)
	}

	createIndexer(t, ts, cookie, "news", "News")
	_, event, data := stream.next(t)
	if event != events.NameIndexers || !strings.Contains(data, `"indexerId":1`) || !strings.Contains(data, `"change":"created"`) {
		t.Fatalf("live frame = %q %s, want the created source", event, data)
	}

	// The frame follows the commit: the created source is already readable.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, ts.URL+"/api/v1/indexers", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"key":"news"`) {
		t.Fatalf("list after frame = %d %s, want the committed source", resp.StatusCode, body)
	}

	// A duplicate-key save fails before any publish: no indexers frame is
	// queued ahead of the system sentinel published afterwards.
	failBody := `{"key":"news","name":"Again","kind":"newznab","baseUrl":"http://indexer.test","apiPath":"/api","apiKey":"secret-key","enabled":false,"apiLimit":10,"apiWindowSeconds":60,"grabLimit":5,"grabWindowSeconds":60}`
	freq, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ts.URL+"/api/v1/indexers", strings.NewReader(failBody))
	if err != nil {
		t.Fatal(err)
	}
	freq.Header.Set("Content-Type", "application/json")
	freq.Header.Set("Cookie", cookie.Name+"="+cookie.Value)
	fresp, err := (&http.Client{Timeout: 10 * time.Second}).Do(freq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, fresp.Body)
	_ = fresp.Body.Close()
	if fresp.StatusCode == http.StatusCreated {
		t.Fatalf("duplicate save status = %d, want a refusal", fresp.StatusCode)
	}
	hub.Publish(events.Event{Name: events.NameSystem, Payload: api.EventSystem{State: "draining"}})
	_, event, data = stream.next(t)
	if event != events.NameSystem || strings.Contains(data, "indexer") {
		t.Fatalf("frame after failed save = %q %s, want the system sentinel and no source change", event, data)
	}
}
