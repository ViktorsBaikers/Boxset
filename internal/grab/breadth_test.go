package grab

import (
	"context"
	"database/sql"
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

	t.Run("decypharr-sab", func(t *testing.T) {
		var mu sync.Mutex
		hits := 0
		var modes []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			modes = append(modes, r.URL.Query().Get("mode"))
			if r.URL.Query().Get("mode") == "addfile" {
				hits++
			}
			mu.Unlock()
			_, _ = io.WriteString(w, `{"status":true,"error":"","nzo_ids":["33333333-3333-4333-8333-333333333333"]}`)
		}))
		defer server.Close()

		cfg := client.ClientConfig{
			ID: "cinema", Kind: client.ClientSABnzbd, Name: "Bridge SAB", Enabled: true,
			Protocol: client.ProtocolUsenet, Priority: 5, Implementation: client.DecypharrSABImplementation,
			Version: client.DecypharrSABVersion, APIVersion: client.DecypharrSABAPIVersion, OriginScheme: "http", OriginHost: "127.0.0.1",
			OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, Category: "tv", ScopeRevision: 1,
			Settings: map[string]string{},
		}
		driver, err := client.NewDecypharrSAB(cfg, outbound.New(outbound.Config{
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
		if err != nil || receipt.State != "submitted" || receipt.ItemID != "33333333-3333-4333-8333-333333333333" {
			t.Fatalf("grab = %+v, %v, want submitted allocated uuid", receipt, err)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.ItemID != receipt.ItemID || replay.IntentID != receipt.IntentID {
			t.Fatalf("replay = %+v, %v, want adopted intent", replay, err)
		}
		mu.Lock()
		gotHits, gotModes := hits, append([]string(nil), modes...)
		mu.Unlock()
		if gotHits != 1 {
			t.Fatalf("addfile hits = %d, want exactly 1 (no blind resend)", gotHits)
		}
		for _, mode := range gotModes {
			if mode == "delete" {
				t.Fatalf("grab sent a destructive top-level delete: modes = %v", gotModes)
			}
		}
	})
	t.Run("rdt-qbit", func(t *testing.T) {
		magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567&dn=Dune"
		hash := "0123456789abcdef0123456789abcdef01234567"
		var mu sync.Mutex
		adds := 0
		server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v2/auth/login":
				http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
				_, _ = io.WriteString(w, "Ok.")
			case "/api/v2/torrents/add":
				_, _ = io.ReadAll(r.Body)
				mu.Lock()
				adds++
				mu.Unlock()
				// Empty Ok: acceptance needs bounded observation.
			case "/api/v2/torrents/info":
				_, _ = io.WriteString(w, `[{"hash":"`+hash+`","name":"Dune","size":1,"state":"downloading","progress":1}]`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()
		pin := pinnedCertificate(t, server.Certificate())
		cfg := client.ClientConfig{
			ID: "cinema", Kind: client.ClientQBittorrent, Name: "Cinema", Enabled: true,
			Protocol: client.ProtocolTorrent, Priority: 5, Implementation: client.RdtQBitImplementation,
			Version: client.RdtQBitVersion, APIVersion: client.RdtQBitAPIVersion, OriginScheme: "https", OriginHost: "127.0.0.1",
			OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, TLSPinSPKI: pin, ScopeRevision: 1,
			Settings: map[string]string{},
		}
		driver, err := client.NewRdtQBit(cfg, outbound.New(outbound.Config{
			Slot:      func(context.Context) (func(), error) { return func() {}, nil },
			Version:   "test",
			Transport: client.PinnedTransport(pin),
		}), map[string][]byte{"username": []byte("admin"), "password": []byte("s3cret")})
		if err != nil {
			t.Fatal(err)
		}
		fx := newGrabFixture(t)
		fx.setArtifactKind(t, "magnet")
		fx.release.Protocol = client.ProtocolTorrent
		if err := fx.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE release_cache SET protocol = 'torrent' WHERE id = ?`, fx.release.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		fx.authorize(t)
		svc := fx.service(t, &fakeFetcher{magnet: magnet}, DriverFunc(func(context.Context, string) (client.Driver, error) {
			return driver, nil
		}))
		receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || receipt.State != "submitted" || receipt.ItemID != hash {
			t.Fatalf("rdt grab = %+v, %v, want submitted %s", receipt, err, hash)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.ItemID != hash || replay.IntentID != receipt.IntentID {
			t.Fatalf("rdt replay = %+v, %v, want adopted intent", replay, err)
		}
		mu.Lock()
		gotAdds := adds
		mu.Unlock()
		if gotAdds != 1 {
			t.Fatalf("rdt physical adds = %d, want exactly 1 across grab and replay", gotAdds)
		}
	})
	t.Run("rdt-sab", func(t *testing.T) {
		var mu sync.Mutex
		hits := 0
		var modes []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.ReadAll(r.Body)
			mu.Lock()
			modes = append(modes, r.URL.Query().Get("mode"))
			if r.URL.Query().Get("mode") == "addfile" {
				hits++
			}
			mu.Unlock()
			_, _ = io.WriteString(w, `{"status":true,"error":"","nzo_ids":["0123456789abcdef0123456789abcdef"]}`)
		}))
		defer server.Close()

		cfg := client.ClientConfig{
			ID: "cinema", Kind: client.ClientSABnzbd, Name: "Rdt SAB", Enabled: true,
			Protocol: client.ProtocolUsenet, Priority: 5, Implementation: client.RdtSABImplementation,
			Version: client.RdtSABVersion, APIVersion: client.RdtSABAPIVersion, OriginScheme: "http", OriginHost: "127.0.0.1",
			OriginPort: server.Listener.Addr().(*net.TCPAddr).Port, Category: "tv", ScopeRevision: 1,
			Settings: map[string]string{},
		}
		driver, err := client.NewRdtSAB(cfg, outbound.New(outbound.Config{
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
		if err != nil || receipt.State != "submitted" || receipt.ItemID != "0123456789abcdef0123456789abcdef" {
			t.Fatalf("grab = %+v, %v, want submitted local admission identity", receipt, err)
		}
		replay, err := svc.Grab(t.Context(), fx.actor, fx.request())
		if err != nil || !replay.Replayed || replay.ItemID != receipt.ItemID || replay.IntentID != receipt.IntentID {
			t.Fatalf("replay = %+v, %v, want adopted intent", replay, err)
		}
		mu.Lock()
		gotHits, gotModes := hits, append([]string(nil), modes...)
		mu.Unlock()
		if gotHits != 1 {
			t.Fatalf("addfile hits = %d, want exactly 1 (no blind resend)", gotHits)
		}
		for _, mode := range gotModes {
			if mode == "delete" {
				t.Fatalf("grab sent a destructive top-level delete: modes = %v", gotModes)
			}
		}
	})
}
