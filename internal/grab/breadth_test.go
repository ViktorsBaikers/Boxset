package grab

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// TestClientConsumers proves each landed client family reaches the real
// grab consumer. The sabnzbd subtest drives the native SABnzbd driver
// (addfile framing, category, nzo_id) through Service.Grab: durable intent
// commits before the single physical send, and a replayed grab adopts the
// same intent with no second send.
func TestClientConsumers(t *testing.T) {
	t.Run("sabnzbd", func(t *testing.T) {
		var mu sync.Mutex
		hits := 0
		var addBody []byte
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			if r.URL.Query().Get("mode") == "addfile" {
				hits++
				addBody = body
			}
			mu.Unlock()
			_, _ = io.WriteString(w, `{"status":true,"nzo_ids":["nzo-9"]}`)
		}))
		defer server.Close()

		cfg := client.ClientConfig{
			ID: "cinema", Kind: client.ClientSABnzbd, Name: "Cinema", Enabled: true,
			Protocol: client.ProtocolUsenet, Priority: 5, Implementation: "sabnzbd",
			Version: "4.4.1", APIVersion: "2", OriginScheme: "http", OriginHost: "127.0.0.1",
			OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, Category: "tv", ScopeRevision: 1,
			Settings: map[string]string{},
		}
		driver, err := client.NewSABnzbd(cfg, outbound.New(outbound.Config{
			Slot:    func(context.Context) (func(), error) { return func() {}, nil },
			Version: "test",
		}), map[string][]byte{"apiKey": []byte("secret-key")})
		if err != nil {
			t.Fatal(err)
		}
		fx := newGrabFixture(t)
		svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, DriverFunc(func(context.Context, string) (client.Driver, error) {
			return driver, nil
		}))

		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" || receipt.ItemID != "nzo-9" {
			t.Fatalf("grab = %+v, %v, want submitted nzo-9", receipt, err)
		}
		mu.Lock()
		gotHits, gotBody := hits, string(addBody)
		mu.Unlock()
		if gotHits != 1 {
			t.Fatalf("addfile hits = %d, want exactly 1", gotHits)
		}
		if !strings.Contains(gotBody, `name="cat"`) || !strings.Contains(gotBody, "tv") {
			t.Fatalf("addfile body missing configured category:\n%s", gotBody)
		}

		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.ItemID != "nzo-9" || replay.IntentID != receipt.IntentID {
			t.Fatalf("replay = %+v, %v, want adopted intent", replay, err)
		}
		mu.Lock()
		gotHits = hits
		mu.Unlock()
		if gotHits != 1 {
			t.Fatalf("addfile hits after replay = %d, want still 1 (no blind resend)", gotHits)
		}
	})
}
