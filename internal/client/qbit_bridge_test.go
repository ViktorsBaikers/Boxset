package client

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

type bridgeOptions struct {
	version    string
	webapi     string
	addBody    string
	addCode    int
	infoBody   string
	infoBodies []string
	blockAdd   bool
}

func newBridgeServer(t *testing.T, opts bridgeOptions) (*httptest.Server, *[]qbitExchange, *sync.Mutex) {
	t.Helper()
	if opts.version == "" {
		opts.version = "v4.3.2"
	}
	if opts.webapi == "" {
		opts.webapi = "2.7"
	}
	if opts.addCode == 0 {
		opts.addCode = http.StatusOK
	}
	var mu sync.Mutex
	var exchanges []qbitExchange
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		exchanges = append(exchanges, qbitExchange{method: r.Method, host: r.Host, path: r.URL.Path, body: body, header: r.Header.Clone()})
		mu.Unlock()
		switch r.URL.Path {
		case "/api/v2/auth/login":
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "session"})
			_, _ = io.WriteString(w, "Ok.")
		case "/api/v2/app/version":
			_, _ = io.WriteString(w, opts.version)
		case "/api/v2/app/webapiVersion":
			_, _ = io.WriteString(w, opts.webapi)
		case "/api/v2/torrents/info":
			mu.Lock()
			body := opts.infoBody
			if len(opts.infoBodies) > 0 {
				body = opts.infoBodies[0]
				if len(opts.infoBodies) > 1 {
					opts.infoBodies = opts.infoBodies[1:]
				}
			}
			mu.Unlock()
			_, _ = io.WriteString(w, body)
		case "/api/v2/torrents/add":
			if opts.blockAdd {
				select {
				case <-r.Context().Done():
				case <-time.After(5 * time.Second):
				}
				return
			}
			w.WriteHeader(opts.addCode)
			_, _ = io.WriteString(w, opts.addBody)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, &exchanges, &mu
}

func newBridgeDriver(t *testing.T, server *httptest.Server) *DecypharrQBit {
	t.Helper()
	pin := pinOf(server.Certificate())
	cfg := ClientConfig{
		ID: "bridge", Kind: ClientQBittorrent, Name: "Bridge", Enabled: true, Protocol: ProtocolTorrent, Priority: 5,
		Implementation: DecypharrQBitImplementation, Version: DecypharrQBitVersion, APIVersion: DecypharrQBitAPIVersion,
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "movies", ScopeRevision: 1, Settings: map[string]string{},
	}
	driver, err := NewDecypharrQBit(cfg, newUploadClient(t, pin), map[string][]byte{
		"username": []byte("admin"), "password": []byte("s3cret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

func bridgeDoc() ([]byte, string) {
	info := "d6:lengthi1e4:name4:test12:piece lengthi16384e6:pieces20:01234567890123456789e"
	sum := sha1.Sum([]byte(info))
	return []byte("d4:info" + info + "e"), hex.EncodeToString(sum[:])
}

func countPath(exchanges *[]qbitExchange, mu *sync.Mutex, path string) (int, *qbitExchange) {
	mu.Lock()
	defer mu.Unlock()
	n := 0
	var found *qbitExchange
	for i := range *exchanges {
		if (*exchanges)[i].path == path {
			n++
			found = &(*exchanges)[i]
		}
	}
	return n, found
}

func exchangeCount(exchanges *[]qbitExchange, mu *sync.Mutex) int {
	mu.Lock()
	defer mu.Unlock()
	return len(*exchanges)
}

// TestDecypharrQBitContract proves the bridge profile discriminates from
// native qBittorrent, accepts an empty add only on exact corroboration,
// keeps an uncorroborated add unknown with the hash retained, and refuses
// every control the bridge cannot actually perform.
func TestDecypharrQBitContract(t *testing.T) {
	doc, wantHash := bridgeDoc()
	submission := Submission{ClientID: "bridge", Title: "Release", Protocol: ProtocolTorrent}
	infoRow := `[{"hash":"` + wantHash + `","name":"Release","size":10,"state":"downloading"}]`

	t.Run("profile discrimination is exact", func(t *testing.T) {
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		pin := pinOf(server.Certificate())
		base := ClientConfig{
			ID: "bridge", Kind: ClientQBittorrent, Protocol: ProtocolTorrent,
			OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 443, TLSPinSPKI: pin,
		}
		creds := map[string][]byte{"username": []byte("a"), "password": []byte("b")}
		// Bridge constructor refuses the native profile and version drift.
		native := base
		native.Implementation, native.Version, native.APIVersion = "qbittorrent", "5.0.0", "2"
		if _, err := NewDecypharrQBit(native, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("bridge over native profile = %v, want ErrConfigField", err)
		}
		drift := base
		drift.Implementation, drift.Version, drift.APIVersion = DecypharrQBitImplementation, "2.6", DecypharrQBitAPIVersion
		if _, err := NewDecypharrQBit(drift, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("bridge over drifted version = %v, want ErrConfigField", err)
		}
		// Native constructor refuses the bridge profile: no fallback either way.
		bridge := base
		bridge.Implementation, bridge.Version, bridge.APIVersion = DecypharrQBitImplementation, DecypharrQBitVersion, DecypharrQBitAPIVersion
		if _, err := NewQBittorrent(bridge, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("native over bridge profile = %v, want ErrConfigField", err)
		}
	})

	t.Run("schema admits only the supported subset", func(t *testing.T) {
		schema, err := defaultSchema(ClientQBittorrent, DecypharrQBitImplementation, DecypharrQBitVersion, DecypharrQBitAPIVersion)
		if err != nil {
			t.Fatalf("bridge schema: %v", err)
		}
		var fields []string
		for _, f := range schema.Fields {
			fields = append(fields, f.Field)
			if f.Field == "startPaused" || f.Field == "removeCompletedDownloads" || f.Field == "removeFailedDownloads" {
				t.Fatalf("bridge schema offers unsupported field %q in %v", f.Field, fields)
			}
		}
		if strings.Join(fields, ",") != "username,password,category" {
			t.Fatalf("bridge schema fields = %v, want username,password,category", fields)
		}
		if _, err := defaultSchema(ClientQBittorrent, DecypharrQBitImplementation, "2.6", DecypharrQBitAPIVersion); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("drifted bridge schema = %v, want ErrConfigSchema", err)
		}
		native, err := defaultSchema(ClientQBittorrent, "qbittorrent", "5.0.0", "2")
		if err != nil {
			t.Fatalf("native schema: %v", err)
		}
		if len(native.Fields) != 6 {
			t.Fatalf("native schema changed alongside bridge: %d fields", len(native.Fields))
		}
	})

	t.Run("test requires the exact emulated versions", func(t *testing.T) {
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		if err := newBridgeDriver(t, server).Test(t.Context()); err != nil {
			t.Fatalf("bridge test: %v", err)
		}
		native, _, _ := newBridgeServer(t, bridgeOptions{version: "v5.0.0", webapi: "2.11.2", infoBody: infoRow})
		if err := newBridgeDriver(t, native).Test(t.Context()); !errors.Is(err, ErrClientRejected) {
			t.Fatalf("bridge test against native qBit = %v, want ErrClientRejected", err)
		}
	})

	t.Run("empty add success needs exact corroboration", func(t *testing.T) {
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		driver := newBridgeDriver(t, server)
		ref, err := driver.Add(t.Context(), submission, torrentArtifact(doc))
		if err != nil {
			t.Fatalf("add: %v", err)
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want %q", ref, wantHash)
		}
		adds, add := countPath(exchanges, mu, "/api/v2/torrents/add")
		if adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1", adds)
		}
		if add != nil && strings.Contains(string(add.body), "paused") {
			t.Fatalf("bridge add sent the ignored paused field: %q", add.body)
		}
		infos, _ := countPath(exchanges, mu, "/api/v2/torrents/info")
		if infos == 0 {
			t.Fatal("bridge add never corroborated against torrents/info")
		}
	})

	t.Run("uncorroborated empty add stays unknown with the hash", func(t *testing.T) {
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{infoBody: `[]`})
		driver := newBridgeDriver(t, server)
		ref, err := driver.Add(t.Context(), submission, torrentArtifact(doc))
		if !errors.Is(err, ErrAddUncorroborated) {
			t.Fatalf("add = %v, want ErrAddUncorroborated", err)
		}
		var refusal *outbound.Error
		if !errors.As(err, &refusal) || !refusal.Unknown {
			t.Fatalf("add error %v is not an unknown outcome the grab retains", err)
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want hash %q retained for reconciliation", ref, wantHash)
		}
		if adds, _ := countPath(exchanges, mu, "/api/v2/torrents/add"); adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1 (no blind resend)", adds)
		}
	})

	t.Run("definite refusal invents no item", func(t *testing.T) {
		server, _, _ := newBridgeServer(t, bridgeOptions{addBody: "Fails.", infoBody: infoRow})
		ref, err := newBridgeDriver(t, server).Add(t.Context(), submission, torrentArtifact(doc))
		if !errors.Is(err, ErrClientRejected) {
			t.Fatalf("add = %v, want ErrClientRejected", err)
		}
		if ref.ItemID != "" {
			t.Fatalf("ref = %+v, want no item on a definite refusal", ref)
		}
	})

	t.Run("magnet add corroborates by btih hash", func(t *testing.T) {
		magnet := "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567"
		hash := "0123456789abcdef0123456789abcdef01234567"
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: `[{"hash":"` + hash + `","name":"M","size":1,"state":"downloading"}]`})
		ref, err := newBridgeDriver(t, server).AddMagnet(t.Context(), submission, magnet)
		if err != nil {
			t.Fatalf("add magnet: %v", err)
		}
		if ref.ItemID != hash {
			t.Fatalf("ref = %+v, want %q", ref, hash)
		}
		server2, _, _ := newBridgeServer(t, bridgeOptions{infoBody: `[]`})
		ref, err = newBridgeDriver(t, server2).AddMagnet(t.Context(), submission, magnet)
		if !errors.Is(err, ErrAddUncorroborated) || ref.ItemID != hash {
			t.Fatalf("uncorroborated magnet = %+v, %v, want hash retained unknown", ref, err)
		}
	})

	t.Run("unsupported controls refuse with zero wire calls", func(t *testing.T) {
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		driver := newBridgeDriver(t, server)
		ref := ItemRef{ClientID: "bridge", ItemID: wantHash}
		before := exchangeCount(exchanges, mu)
		if err := driver.Remove(t.Context(), ref); !errors.Is(err, ErrUnsupportedControl) {
			t.Fatalf("remove = %v, want ErrUnsupportedControl", err)
		}
		if err := driver.Pause(t.Context(), ref); !errors.Is(err, ErrUnsupportedControl) {
			t.Fatalf("pause = %v, want ErrUnsupportedControl", err)
		}
		if err := driver.Resume(t.Context(), ref); !errors.Is(err, ErrUnsupportedControl) {
			t.Fatalf("resume = %v, want ErrUnsupportedControl", err)
		}
		if err := driver.Recheck(t.Context(), ref); !errors.Is(err, ErrUnsupportedControl) {
			t.Fatalf("recheck = %v, want ErrUnsupportedControl", err)
		}
		if after := exchangeCount(exchanges, mu); after != before {
			t.Fatalf("unsupported controls made %d wire calls, want 0", after-before)
		}
	})

	t.Run("synthetic seed fields never complete an item", func(t *testing.T) {
		info := `[{"hash":"` + wantHash + `","name":"Release","size":10,"state":"downloading","progress":0,"priority":1,"ratio":1,"ratio_limit":1,"seeding_time":1,"share_ratio":100}]`
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: info})
		obs, err := newBridgeDriver(t, server).Observe(t.Context())
		if err != nil {
			t.Fatalf("observe: %v", err)
		}
		if len(obs) != 1 || obs[0].State != ItemDownloading {
			t.Fatalf("observe = %+v, want one downloading item despite synthetic seed fields", obs)
		}
	})
}

func newRdtDriver(t *testing.T, server *httptest.Server) *RdtQBit {
	t.Helper()
	pin := pinOf(server.Certificate())
	cfg := ClientConfig{
		ID: "bridge", Kind: ClientQBittorrent, Name: "Bridge", Enabled: true, Protocol: ProtocolTorrent, Priority: 5,
		Implementation: RdtQBitImplementation, Version: RdtQBitVersion, APIVersion: RdtQBitAPIVersion,
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "movies", ScopeRevision: 1, Settings: map[string]string{},
	}
	driver, err := NewRdtQBit(cfg, newUploadClient(t, pin), map[string][]byte{
		"username": []byte("admin"), "password": []byte("s3cret"),
	})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

// TestRdtQBitContract proves the rdt-client profile discriminates by its
// exact configured triple, accepts an empty add only on bounded
// observation, keeps a deadline-timed-out add unknown with one send and
// the hash retained, and never lets provider progress or FinishedAction
// removal stand in for host completion or disposal.
func TestRdtQBitContract(t *testing.T) {
	doc, wantHash := bridgeDoc()
	submission := Submission{ClientID: "bridge", Title: "Release", Protocol: ProtocolTorrent}
	infoRow := `[{"hash":"` + wantHash + `","name":"Release","size":10,"state":"downloading"}]`

	t.Run("inventory", func(t *testing.T) {
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		pin := pinOf(server.Certificate())
		base := ClientConfig{
			ID: "bridge", Kind: ClientQBittorrent, Protocol: ProtocolTorrent,
			OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 443, TLSPinSPKI: pin,
		}
		creds := map[string][]byte{"username": []byte("a"), "password": []byte("b")}
		for _, impl := range []string{"qbittorrent", DecypharrQBitImplementation} {
			cfg := base
			cfg.Implementation, cfg.Version, cfg.APIVersion = impl, RdtQBitVersion, RdtQBitAPIVersion
			if _, err := NewRdtQBit(cfg, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
				t.Fatalf("rdt over %s profile = %v, want ErrConfigField", impl, err)
			}
		}
		drift := base
		drift.Implementation, drift.Version, drift.APIVersion = RdtQBitImplementation, "2.0.141", RdtQBitAPIVersion
		if _, err := NewRdtQBit(drift, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("rdt over drifted version = %v, want ErrConfigField", err)
		}
		rdt := base
		rdt.Implementation, rdt.Version, rdt.APIVersion = RdtQBitImplementation, RdtQBitVersion, RdtQBitAPIVersion
		if _, err := NewQBittorrent(rdt, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("native over rdt profile = %v, want ErrConfigField", err)
		}
		if _, err := NewDecypharrQBit(rdt, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("decypharr over rdt profile = %v, want ErrConfigField", err)
		}
		schema, err := defaultSchema(ClientQBittorrent, RdtQBitImplementation, RdtQBitVersion, RdtQBitAPIVersion)
		if err != nil {
			t.Fatalf("rdt schema: %v", err)
		}
		var fields []string
		for _, f := range schema.Fields {
			fields = append(fields, f.Field)
		}
		if strings.Join(fields, ",") != "username,password,category" {
			t.Fatalf("rdt schema fields = %v, want username,password,category", fields)
		}
		if _, err := defaultSchema(ClientQBittorrent, RdtQBitImplementation, RdtQBitVersion, "2.11"); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("drifted rdt schema = %v, want ErrConfigSchema", err)
		}
		cfg := rdt
		cfg.Settings = map[string]string{"startPaused": "true"}
		if err := validateConfig(cfg, schema); !errors.Is(err, ErrConfigField) {
			t.Fatalf("rdt config with startPaused = %v, want ErrConfigField", err)
		}
	})

	t.Run("test requires the exact emulated versions", func(t *testing.T) {
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		if err := newRdtDriver(t, server).Test(t.Context()); err != nil {
			t.Fatalf("rdt test: %v", err)
		}
		other, _, _ := newBridgeServer(t, bridgeOptions{version: "v5.0.0", infoBody: infoRow})
		if err := newRdtDriver(t, other).Test(t.Context()); !errors.Is(err, ErrClientRejected) {
			t.Fatalf("rdt test against native qBit = %v, want ErrClientRejected", err)
		}
	})

	t.Run("empty add reconciles within the finite budget without resend", func(t *testing.T) {
		// The row appears only on the third observation: bounded
		// reconciliation accepts it, still with exactly one add.
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{
			infoBodies: []string{`[]`, `[]`, infoRow},
		})
		ref, err := newRdtDriver(t, server).Add(t.Context(), submission, torrentArtifact(doc))
		if err != nil {
			t.Fatalf("add: %v", err)
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want %q", ref, wantHash)
		}
		if adds, add := countPath(exchanges, mu, "/api/v2/torrents/add"); adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1", adds)
		} else if strings.Contains(string(add.body), "paused") {
			t.Fatalf("rdt add sent the ignored paused field: %q", add.body)
		}
		if infos, _ := countPath(exchanges, mu, "/api/v2/torrents/info"); infos != rdtReconcileAttempts {
			t.Fatalf("reconcile observations = %d, want finite budget %d", infos, rdtReconcileAttempts)
		}
	})

	t.Run("unobserved empty add stays unknown after the finite budget", func(t *testing.T) {
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{infoBody: `[]`})
		ref, err := newRdtDriver(t, server).Add(t.Context(), submission, torrentArtifact(doc))
		if !errors.Is(err, ErrAddUncorroborated) {
			t.Fatalf("add = %v, want ErrAddUncorroborated", err)
		}
		var refusal *outbound.Error
		if !errors.As(err, &refusal) || !refusal.Unknown || refusal.Params["profile"] != RdtQBitImplementation {
			t.Fatalf("add error %v is not a retained rdt unknown outcome", err)
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want hash %q retained", ref, wantHash)
		}
		if adds, _ := countPath(exchanges, mu, "/api/v2/torrents/add"); adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1 (no blind resend)", adds)
		}
		if infos, _ := countPath(exchanges, mu, "/api/v2/torrents/info"); infos != rdtReconcileAttempts {
			t.Fatalf("reconcile observations = %d, want finite budget %d", infos, rdtReconcileAttempts)
		}
	})

	t.Run("deadline during add retains one unknown send and reconciles by observation after restart", func(t *testing.T) {
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{blockAdd: true, infoBody: infoRow})
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		ref, err := newRdtDriver(t, server).Add(ctx, submission, torrentArtifact(doc))
		if err == nil {
			t.Fatal("timed-out add returned nil error, want unknown retained intent")
		}
		if elapsed := time.Since(start); elapsed > 3*time.Second {
			t.Fatalf("add ignored the caller deadline: %v", elapsed)
		}
		if ref.ItemID != wantHash {
			t.Fatalf("ref = %+v, want hash %q retained through the timeout", ref, wantHash)
		}
		if adds, _ := countPath(exchanges, mu, "/api/v2/torrents/add"); adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1 (no resend after timeout)", adds)
		}
		// A fresh driver (restart) reconciles the retained hash by
		// observation alone; still no second add.
		restarted := newRdtDriver(t, server)
		member, err := restarted.Locate(t.Context(), ref)
		if err != nil {
			t.Fatalf("restart locate of retained hash: %v", err)
		}
		if !strings.EqualFold(member.ItemID, wantHash) {
			t.Fatalf("located = %+v, want %q", member, wantHash)
		}
		if adds, _ := countPath(exchanges, mu, "/api/v2/torrents/add"); adds != 1 {
			t.Fatalf("physical adds after restart = %d, want still exactly 1", adds)
		}
	})

	t.Run("definite refusal and magnet reuse", func(t *testing.T) {
		server, _, _ := newBridgeServer(t, bridgeOptions{addBody: "Fails.", infoBody: infoRow})
		ref, err := newRdtDriver(t, server).Add(t.Context(), submission, torrentArtifact(doc))
		if !errors.Is(err, ErrClientRejected) || ref.ItemID != "" {
			t.Fatalf("refused add = %+v, %v, want ErrClientRejected and no item", ref, err)
		}
		// Same-hash reuse: the row already exists when the empty Ok
		// returns, so observation accepts it with one add.
		magnet := "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567"
		hash := "0123456789abcdef0123456789abcdef01234567"
		server2, exchanges, mu := newBridgeServer(t, bridgeOptions{
			infoBody: `[{"hash":"` + hash + `","name":"M","size":1,"state":"downloading"}]`,
		})
		ref, err = newRdtDriver(t, server2).AddMagnet(t.Context(), submission, magnet)
		if err != nil || ref.ItemID != hash {
			t.Fatalf("magnet reuse = %+v, %v, want %q", ref, err, hash)
		}
		if adds, _ := countPath(exchanges, mu, "/api/v2/torrents/add"); adds != 1 {
			t.Fatalf("physical adds = %d, want exactly 1", adds)
		}
	})

	t.Run("provider progress and null legacy fields never prove host completion", func(t *testing.T) {
		// progress 1 with a downloading state is an early provider
		// finish only; null legacy fields parse as empty.
		info := `[{"hash":"` + wantHash + `","name":null,"size":10,"state":"downloading","progress":1,"content_path":null}]`
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: info})
		obs, err := newRdtDriver(t, server).Observe(t.Context())
		if err != nil {
			t.Fatalf("observe: %v", err)
		}
		if len(obs) != 1 || obs[0].State != ItemDownloading || obs[0].Name != "" || obs[0].ContentPath != "" {
			t.Fatalf("observe = %+v, want one downloading item with empty null fields", obs)
		}
		// Even a completed-state row is not host-ready: readiness still
		// needs the rooted manifest, which a missing content path lacks.
		done := `[{"hash":"` + wantHash + `","name":"Release","size":10,"state":"uploading","progress":1}]`
		server2, _, _ := newBridgeServer(t, bridgeOptions{infoBody: done})
		obs, err = newRdtDriver(t, server2).Observe(t.Context())
		if err != nil {
			t.Fatalf("observe done: %v", err)
		}
		if len(obs) != 1 || obs[0].State != ItemCompleted {
			t.Fatalf("observe done = %+v, want one completed-state item", obs)
		}
		verdict := AssessReadiness(ReadinessInput{
			State: obs[0].State, ContentPath: obs[0].ContentPath, ManifestComplete: true,
			Entries: []ManifestEntry{{Path: "Release.mkv", SizeBytes: 1}},
		})
		if verdict.Readiness == ReadinessReady {
			t.Fatalf("readiness = %+v, want host-not-ready without proved content path", verdict)
		}
	})

	t.Run("finished action row removal fabricates no completion", func(t *testing.T) {
		// FinishedAction removed the local row: the snapshot is empty,
		// so no completed or disposed item may be invented from it.
		server, _, _ := newBridgeServer(t, bridgeOptions{infoBody: `[]`})
		obs, err := newRdtDriver(t, server).Observe(t.Context())
		if err != nil {
			t.Fatalf("observe: %v", err)
		}
		if len(obs) != 0 {
			t.Fatalf("observe = %+v, want no rows after local-row removal", obs)
		}
	})

	t.Run("unsupported controls refuse with zero wire calls", func(t *testing.T) {
		server, exchanges, mu := newBridgeServer(t, bridgeOptions{infoBody: infoRow})
		driver := newRdtDriver(t, server)
		ref := ItemRef{ClientID: "bridge", ItemID: wantHash}
		before := exchangeCount(exchanges, mu)
		for name, call := range map[string]func(context.Context, ItemRef) error{
			"remove":  driver.Remove,
			"pause":   driver.Pause,
			"resume":  driver.Resume,
			"recheck": driver.Recheck,
		} {
			if err := call(t.Context(), ref); !errors.Is(err, ErrUnsupportedControl) {
				t.Fatalf("%s = %v, want ErrUnsupportedControl", name, err)
			}
		}
		if after := exchangeCount(exchanges, mu); after != before {
			t.Fatalf("unsupported controls made %d wire calls, want 0", after-before)
		}
	})
}
