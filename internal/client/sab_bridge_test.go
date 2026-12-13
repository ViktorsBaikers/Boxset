package client

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// sabBridgeState is one recorded Decypharr SAB-emulation server. It answers
// version/queue/history/addfile from fixed bodies and counts every exchange
// so a refused control can prove it sent nothing.
type sabBridgeState struct {
	mu          sync.Mutex
	modes       []string
	names       []string
	addBodies   []string
	version     string
	versionBody string
	queue       string
	history     string
	add         []string
	dropAdd     bool
}

func (s *sabBridgeState) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		q := r.URL.Query()
		s.mu.Lock()
		s.modes = append(s.modes, q.Get("mode"))
		s.names = append(s.names, q.Get("name"))
		switch q.Get("mode") {
		case "version":
			body := s.versionBody
			version := s.version
			s.mu.Unlock()
			if body != "" {
				_, _ = io.WriteString(w, body)
			} else {
				_, _ = io.WriteString(w, `{"status":true,"version":"`+version+`"}`)
			}
		case "queue":
			if q.Get("name") == "delete" {
				s.mu.Unlock()
				_, _ = io.WriteString(w, `{"status":true,"nzo_ids":["`+q.Get("value")+`"]}`)
				return
			}
			queue := s.queue
			s.mu.Unlock()
			_, _ = io.WriteString(w, queue)
		case "history":
			history := s.history
			s.mu.Unlock()
			_, _ = io.WriteString(w, history)
		case "addfile":
			s.addBodies = append(s.addBodies, string(body))
			drop := s.dropAdd
			var reply string
			if len(s.add) > 0 {
				reply = s.add[0]
				s.add = s.add[1:]
			}
			s.mu.Unlock()
			if drop {
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			_, _ = io.WriteString(w, reply)
		default:
			s.mu.Unlock()
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (s *sabBridgeState) counts() (exchanges, adds int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.modes), len(s.addBodies)
}

func (s *sabBridgeState) recordedModes() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.modes...)
}

func newDecypharrSABDriver(t *testing.T, server *httptest.Server) *DecypharrSAB {
	t.Helper()
	pin := pinOf(server.Certificate())
	cfg := ClientConfig{
		ID: "bridge-sab", Kind: ClientSABnzbd, Name: "Bridge SAB", Enabled: true, Protocol: ProtocolUsenet, Priority: 5,
		Implementation: DecypharrSABImplementation, Version: DecypharrSABVersion, APIVersion: DecypharrSABAPIVersion,
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "tv", ScopeRevision: 1, Settings: map[string]string{},
	}
	driver, err := NewDecypharrSAB(cfg, newUploadClient(t, pin), map[string][]byte{"apiKey": []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

// TestDecypharrSABContract proves the partial SAB profile discriminates from
// native SABnzbd, accepts only status+id with an empty error, allocates a
// fresh identity per request, never upgrades transport output to
// finalization, and refuses removal before any wire call: the bridge's
// queue/history delete forces payload deletion, so a record-only removal
// sent through it would destroy the payload it must preserve.
func TestDecypharrSABContract(t *testing.T) {
	ctx := t.Context()
	data := []byte("3d3d3d")
	submit := Submission{ClientID: "bridge-sab", Title: "Release", Protocol: ProtocolUsenet}

	t.Run("inventory", func(t *testing.T) {
		schema, err := defaultSchema(ClientSABnzbd, DecypharrSABImplementation, DecypharrSABVersion, DecypharrSABAPIVersion)
		if err != nil {
			t.Fatalf("bridge schema: %v", err)
		}
		var fields []string
		for _, f := range schema.Fields {
			fields = append(fields, f.Field)
			if f.Field == "removeCompletedDownloads" || f.Field == "removeFailedDownloads" {
				t.Fatalf("bridge schema offers unsupported removal field %q in %v", f.Field, fields)
			}
		}
		if strings.Join(fields, ",") != "apiKey,category" {
			t.Fatalf("bridge schema fields = %v, want apiKey,category", fields)
		}
		if _, err := defaultSchema(ClientSABnzbd, DecypharrSABImplementation, "2.6", DecypharrSABAPIVersion); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("drifted version schema = %v, want ErrConfigSchema", err)
		}
		if _, err := defaultSchema(ClientSABnzbd, DecypharrSABImplementation, DecypharrSABVersion, "4.4.1"); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("drifted apiVersion schema = %v, want ErrConfigSchema", err)
		}
		native, err := defaultSchema(ClientSABnzbd, "sabnzbd", "4.4.1", "2")
		if err != nil || len(native.Fields) != 4 {
			t.Fatalf("native schema changed alongside bridge: %+v, %v", native, err)
		}
	})

	t.Run("profile discrimination is exact", func(t *testing.T) {
		st := &sabBridgeState{version: DecypharrSABAPIVersion, queue: `{"queue":{"slots":[]}}`}
		server := st.server(t)
		pin := pinOf(server.Certificate())
		base := ClientConfig{
			ID: "bridge-sab", Kind: ClientSABnzbd, Protocol: ProtocolUsenet,
			OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 443, TLSPinSPKI: pin,
		}
		creds := map[string][]byte{"apiKey": []byte("key")}
		native := base
		native.Implementation, native.Version, native.APIVersion = "sabnzbd", "4.4.1", "2"
		if _, err := NewDecypharrSAB(native, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("bridge over native profile = %v, want ErrConfigField", err)
		}
		drift := base
		drift.Implementation, drift.Version, drift.APIVersion = DecypharrSABImplementation, DecypharrSABVersion, "4.4.1"
		if _, err := NewDecypharrSAB(drift, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("bridge over drifted apiVersion = %v, want ErrConfigField", err)
		}
		bridge := base
		bridge.Implementation, bridge.Version, bridge.APIVersion = DecypharrSABImplementation, DecypharrSABVersion, DecypharrSABAPIVersion
		if _, err := NewSABnzbd(bridge, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("native over bridge profile = %v, want ErrConfigField", err)
		}
	})

	t.Run("test requires the exact emulated version", func(t *testing.T) {
		st := &sabBridgeState{version: DecypharrSABAPIVersion, queue: `{"queue":{"slots":[]}}`}
		if err := newDecypharrSABDriver(t, st.server(t)).Test(ctx); err != nil {
			t.Fatalf("bridge test: %v", err)
		}
		native := &sabBridgeState{version: "4.4.1", queue: `{"queue":{"slots":[]}}`}
		if err := newDecypharrSABDriver(t, native.server(t)).Test(ctx); !errors.Is(err, ErrSABRefused) {
			t.Fatalf("bridge test against native SAB = %v, want ErrSABRefused", err)
		}
	})

	t.Run("add accepts status and id with an empty error", func(t *testing.T) {
		st := &sabBridgeState{
			version: DecypharrSABAPIVersion, queue: `{"queue":{"slots":[]}}`,
			add: []string{
				`{"status":true,"error":"","nzo_ids":["11111111-1111-4111-8111-111111111111"]}`,
				`{"status":true,"nzo_ids":["22222222-2222-4222-8222-222222222222"]}`,
			},
		}
		driver := newDecypharrSABDriver(t, st.server(t))
		ref, err := driver.Add(ctx, submit, nzbArtifact(data))
		if err != nil || ref.ItemID != "11111111-1111-4111-8111-111111111111" {
			t.Fatalf("add = %+v, %v", ref, err)
		}
		st.mu.Lock()
		body := ""
		if len(st.addBodies) > 0 {
			body = st.addBodies[0]
		}
		st.mu.Unlock()
		if !strings.Contains(body, `name="cat"`) || !strings.Contains(body, "tv") {
			t.Fatalf("bridge add body missing configured category:\n%s", body)
		}
		// A fresh UUID per request: the same artifact submitted again is a
		// second physical send with a second identity, never content dedupe.
		second, err := driver.Add(ctx, submit, nzbArtifact(data))
		if err != nil || second.ItemID != "22222222-2222-4222-8222-222222222222" || second.ItemID == ref.ItemID {
			t.Fatalf("second add = %+v, %v, want a distinct allocated identity", second, err)
		}
		if _, adds := st.counts(); adds != 2 {
			t.Fatalf("physical adds = %d, want exactly 2 (one per submission)", adds)
		}
	})

	t.Run("add refusal discriminates on error and missing id", func(t *testing.T) {
		for _, tc := range []struct{ name, body string }{
			{"nonempty error with id", `{"status":true,"error":"backend refused","nzo_ids":["nzo-1"]}`},
			{"status false", `{"status":false,"nzo_ids":["nzo-1"]}`},
			{"status true without ids", `{"status":true,"error":""}`},
			{"status true with empty id", `{"status":true,"nzo_ids":[""]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := &sabBridgeState{version: DecypharrSABAPIVersion, queue: `{"queue":{"slots":[]}}`, add: []string{tc.body}}
				driver := newDecypharrSABDriver(t, st.server(t))
				ref, err := driver.Add(ctx, submit, nzbArtifact(data))
				if !errors.Is(err, ErrSABRefused) {
					t.Fatalf("add = %v, want ErrSABRefused", err)
				}
				if ref.ItemID != "" {
					t.Fatalf("ref = %+v, want no item on a definite refusal", ref)
				}
			})
		}
	})

	t.Run("dropped add is one send with no resend", func(t *testing.T) {
		st := &sabBridgeState{version: DecypharrSABAPIVersion, queue: `{"queue":{"slots":[]}}`, dropAdd: true}
		driver := newDecypharrSABDriver(t, st.server(t))
		if _, err := driver.Add(ctx, submit, nzbArtifact(data)); err == nil {
			t.Fatal("add over dropped connection = nil, want error")
		}
		if _, adds := st.counts(); adds != 1 {
			t.Fatalf("addfile hits = %d, want exactly 1 (no blind resend)", adds)
		}
	})

	t.Run("remove refuses before send with zero destructive calls", func(t *testing.T) {
		st := &sabBridgeState{version: DecypharrSABAPIVersion, queue: `{"queue":{"slots":[]}}`}
		driver := newDecypharrSABDriver(t, st.server(t))
		before, _ := st.counts()
		for _, ref := range []ItemRef{
			{ClientID: "bridge-sab", ItemID: "11111111-1111-4111-8111-111111111111"},
			{ClientID: "bridge-sab", ItemID: ""},
			{ClientID: "other", ItemID: "nzo-1"},
		} {
			if err := driver.Remove(ctx, ref); !errors.Is(err, ErrUnsupportedControl) {
				t.Fatalf("remove %+v = %v, want ErrUnsupportedControl", ref, err)
			}
		}
		if after, _ := st.counts(); after != before {
			t.Fatalf("remove made %d wire calls, want 0", after-before)
		}
		for _, mode := range st.recordedModes() {
			if mode == "delete" {
				t.Fatalf("remove sent top-level mode=delete")
			}
		}
		st.mu.Lock()
		names := append([]string(nil), st.names...)
		st.mu.Unlock()
		for _, name := range names {
			if name == "delete" {
				t.Fatalf("remove sent a queue/history delete")
			}
		}
	})

	t.Run("observe never upgrades transport output to finalization", func(t *testing.T) {
		st := &sabBridgeState{
			version: DecypharrSABAPIVersion,
			queue:   `{"queue":{"slots":[{"nzo_id":"nzo-q","filename":"Queued","mb":"1.0","status":"Downloading"}]}}`,
			history: `{"history":{"slots":[` +
				`{"nzo_id":"nzo-pp","name":"PP","status":"Extracting","storage":"","bytes":10},` +
				`{"nzo_id":"nzo-done","name":"Done","status":"Completed","storage":"/srv/complete/Done","bytes":20},` +
				`{"nzo_id":"nzo-nostore","name":"NoStore","status":"Completed","storage":"","bytes":30},` +
				`{"nzo_id":"nzo-fail","name":"Fail","status":"Failed","storage":"","bytes":40}]}}`,
		}
		driver := newDecypharrSABDriver(t, st.server(t))
		obs, err := driver.Observe(ctx)
		if err != nil || len(obs) != 5 {
			t.Fatalf("observe = %+v, %v", obs, err)
		}
		if obs[0].State != ItemDownloading {
			t.Fatalf("queued obs = %+v, want downloading", obs[0])
		}
		if obs[1].State != ItemDownloading || obs[1].Reason != "postprocessing" || obs[1].ContentPath != "" {
			t.Fatalf("extracting obs = %+v, want downloading/postprocessing, no path", obs[1])
		}
		if obs[2].State != ItemCompleted || obs[2].ContentPath != "/srv/complete/Done" {
			t.Fatalf("completed obs = %+v, want completed with storage path", obs[2])
		}
		if obs[3].State != ItemDownloading || obs[3].Reason != "postprocessing" {
			t.Fatalf("completed-without-storage obs = %+v, want not completed", obs[3])
		}
		if obs[4].State != ItemFailed || obs[4].Reason != "client_failed" || obs[4].ContentPath != "" {
			t.Fatalf("failed obs = %+v, want failed/client_failed, no path", obs[4])
		}
		for _, mode := range st.recordedModes() {
			if mode == "get_files" || mode == "delete" || mode == "pause" || mode == "resume" {
				t.Fatalf("observe modes = %v, transport/no-op modes must never be consulted", st.recordedModes())
			}
		}
	})
}

func newRdtSABDriver(t *testing.T, server *httptest.Server) *RdtSAB {
	t.Helper()
	pin := pinOf(server.Certificate())
	cfg := ClientConfig{
		ID: "rdt-sab", Kind: ClientSABnzbd, Name: "Rdt SAB", Enabled: true, Protocol: ProtocolUsenet, Priority: 5,
		Implementation: RdtSABImplementation, Version: RdtSABVersion, APIVersion: RdtSABAPIVersion,
		OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: server.Listener.Addr().(*net.TCPAddr).Port,
		TLSPinSPKI: pin, Category: "tv", ScopeRevision: 1, Settings: map[string]string{},
	}
	driver, err := NewRdtSAB(cfg, newUploadClient(t, pin), map[string][]byte{"apiKey": []byte("key")})
	if err != nil {
		t.Fatal(err)
	}
	return driver
}

// TestRdtSABContract proves the rdt-client partial SAB profile keeps local
// admission, backend acceptance, host finalization and removal as separate
// facts: a present status true with the file-domain MD5 identity is local
// admission only, a nullable envelope stays unknown, an early local
// Completed proves neither selection nor readiness, and removal refuses
// before any wire call because FinishedAction=None can mean no effect.
func TestRdtSABContract(t *testing.T) {
	ctx := t.Context()
	data := []byte("3d3d3d")
	submit := Submission{ClientID: "rdt-sab", Title: "Release", Protocol: ProtocolUsenet}
	fileMD5 := hex.EncodeToString(func() []byte { sum := md5.Sum(data); return sum[:] }())
	urlMD5 := hex.EncodeToString(func() []byte { sum := md5.Sum([]byte("https://example.invalid/release.nzb")); return sum[:] }())

	t.Run("inventory", func(t *testing.T) {
		schema, err := defaultSchema(ClientSABnzbd, RdtSABImplementation, RdtSABVersion, RdtSABAPIVersion)
		if err != nil {
			t.Fatalf("rdt schema: %v", err)
		}
		var fields []string
		for _, f := range schema.Fields {
			fields = append(fields, f.Field)
			if f.Field == "removeCompletedDownloads" || f.Field == "removeFailedDownloads" {
				t.Fatalf("rdt schema offers unsupported removal field %q in %v", f.Field, fields)
			}
		}
		if strings.Join(fields, ",") != "apiKey,category" {
			t.Fatalf("rdt schema fields = %v, want apiKey,category", fields)
		}
		if _, err := defaultSchema(ClientSABnzbd, RdtSABImplementation, "2.0.141", RdtSABAPIVersion); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("drifted version schema = %v, want ErrConfigSchema", err)
		}
		if _, err := defaultSchema(ClientSABnzbd, RdtSABImplementation, RdtSABVersion, "4.4.1"); !errors.Is(err, ErrConfigSchema) {
			t.Fatalf("drifted apiVersion schema = %v, want ErrConfigSchema", err)
		}
		native, err := defaultSchema(ClientSABnzbd, "sabnzbd", "4.4.1", "2")
		if err != nil || len(native.Fields) != 4 {
			t.Fatalf("native schema changed alongside rdt: %+v, %v", native, err)
		}
	})

	t.Run("profile discrimination is exact", func(t *testing.T) {
		st := &sabBridgeState{version: RdtSABAPIVersion, queue: `{"queue":{"slots":[]}}`}
		server := st.server(t)
		pin := pinOf(server.Certificate())
		base := ClientConfig{
			ID: "rdt-sab", Kind: ClientSABnzbd, Protocol: ProtocolUsenet,
			OriginScheme: "https", OriginHost: "127.0.0.1", OriginPort: 443, TLSPinSPKI: pin,
		}
		creds := map[string][]byte{"apiKey": []byte("key")}
		native := base
		native.Implementation, native.Version, native.APIVersion = "sabnzbd", "4.4.1", "2"
		if _, err := NewRdtSAB(native, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("rdt over native profile = %v, want ErrConfigField", err)
		}
		drift := base
		drift.Implementation, drift.Version, drift.APIVersion = RdtSABImplementation, RdtSABVersion, "4.4.1"
		if _, err := NewRdtSAB(drift, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("rdt over drifted apiVersion = %v, want ErrConfigField", err)
		}
		rdt := base
		rdt.Implementation, rdt.Version, rdt.APIVersion = RdtSABImplementation, RdtSABVersion, RdtSABAPIVersion
		if _, err := NewSABnzbd(rdt, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("native over rdt profile = %v, want ErrConfigField", err)
		}
		if _, err := NewDecypharrSAB(rdt, newUploadClient(t, pin), creds); !errors.Is(err, ErrConfigField) {
			t.Fatalf("decypharr over rdt profile = %v, want ErrConfigField", err)
		}
	})

	t.Run("test requires exact version and present status", func(t *testing.T) {
		st := &sabBridgeState{version: RdtSABAPIVersion, queue: `{"queue":{"slots":[]}}`}
		if err := newRdtSABDriver(t, st.server(t)).Test(ctx); err != nil {
			t.Fatalf("rdt test: %v", err)
		}
		native := &sabBridgeState{version: "4.4.1", queue: `{"queue":{"slots":[]}}`}
		if err := newRdtSABDriver(t, native.server(t)).Test(ctx); !errors.Is(err, ErrSABRefused) {
			t.Fatalf("rdt test against native SAB = %v, want ErrSABRefused", err)
		}
		nullStatus := &sabBridgeState{versionBody: `{"status":null,"version":"` + RdtSABAPIVersion + `"}`, queue: `{"queue":{"slots":[]}}`}
		if err := newRdtSABDriver(t, nullStatus.server(t)).Test(ctx); !errors.Is(err, ErrSABRefused) {
			t.Fatalf("rdt test with null status = %v, want ErrSABRefused (nullable stays unknown)", err)
		}
	})

	t.Run("add is local admission with the file-domain MD5 identity", func(t *testing.T) {
		if fileMD5 == urlMD5 {
			t.Fatal("test vectors collide: file-byte and URL-string MD5 must differ")
		}
		st := &sabBridgeState{
			version: RdtSABAPIVersion, queue: `{"queue":{"slots":[]}}`,
			add: []string{
				`{"status":true,"error":"","nzo_ids":["` + fileMD5 + `"]}`,
				`{"status":true,"nzo_ids":["` + fileMD5 + `"]}`,
			},
		}
		driver := newRdtSABDriver(t, st.server(t))
		ref, err := driver.Add(ctx, submit, nzbArtifact(data))
		if err != nil || ref.ItemID != fileMD5 {
			t.Fatalf("add = %+v, %v, want the file-domain MD5 identity %s", ref, err, fileMD5)
		}
		// The same file bytes converge on the same file-domain identity;
		// the URL-string MD5 is a different domain and is never adopted.
		second, err := driver.Add(ctx, submit, nzbArtifact(data))
		if err != nil || second.ItemID != fileMD5 || second.ItemID == urlMD5 {
			t.Fatalf("second add = %+v, %v, want same file-domain identity, never the URL domain", second, err)
		}
	})

	t.Run("add refusal discriminates on nullable status, error and missing id", func(t *testing.T) {
		for _, tc := range []struct{ name, body string }{
			{"null status with id", `{"status":null,"nzo_ids":["` + fileMD5 + `"]}`},
			{"status false", `{"status":false,"nzo_ids":["` + fileMD5 + `"]}`},
			{"nonempty error with id", `{"status":true,"error":"backend refused","nzo_ids":["` + fileMD5 + `"]}`},
			{"status true without ids", `{"status":true,"error":""}`},
			{"status true with empty id", `{"status":true,"nzo_ids":[""]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				st := &sabBridgeState{version: RdtSABAPIVersion, queue: `{"queue":{"slots":[]}}`, add: []string{tc.body}}
				driver := newRdtSABDriver(t, st.server(t))
				ref, err := driver.Add(ctx, submit, nzbArtifact(data))
				if !errors.Is(err, ErrSABRefused) {
					t.Fatalf("add = %v, want ErrSABRefused", err)
				}
				if ref.ItemID != "" {
					t.Fatalf("ref = %+v, want no item on a definite refusal", ref)
				}
			})
		}
	})

	t.Run("dropped add is one send with no resend", func(t *testing.T) {
		st := &sabBridgeState{version: RdtSABAPIVersion, queue: `{"queue":{"slots":[]}}`, dropAdd: true}
		driver := newRdtSABDriver(t, st.server(t))
		if _, err := driver.Add(ctx, submit, nzbArtifact(data)); err == nil {
			t.Fatal("add over dropped connection = nil, want error")
		}
		if _, adds := st.counts(); adds != 1 {
			t.Fatalf("addfile hits = %d, want exactly 1 (no blind resend)", adds)
		}
	})

	t.Run("remove refuses before send with zero wire calls", func(t *testing.T) {
		st := &sabBridgeState{version: RdtSABAPIVersion, queue: `{"queue":{"slots":[]}}`}
		driver := newRdtSABDriver(t, st.server(t))
		before, _ := st.counts()
		for _, ref := range []ItemRef{
			{ClientID: "rdt-sab", ItemID: fileMD5},
			{ClientID: "rdt-sab", ItemID: ""},
			{ClientID: "other", ItemID: urlMD5},
		} {
			if err := driver.Remove(ctx, ref); !errors.Is(err, ErrUnsupportedControl) {
				t.Fatalf("remove %+v = %v, want ErrUnsupportedControl", ref, err)
			}
		}
		if after, _ := st.counts(); after != before {
			t.Fatalf("remove made %d wire calls, want 0", after-before)
		}
	})

	t.Run("observe discriminates nullable envelopes and early completed", func(t *testing.T) {
		nulls := &sabBridgeState{version: RdtSABAPIVersion, queue: `{"queue":null}`, history: `{"history":null}`}
		obs, err := newRdtSABDriver(t, nulls.server(t)).Observe(ctx)
		if err != nil || len(obs) != 0 {
			t.Fatalf("nullable observe = %+v, %v, want empty snapshot, no fabricated success", obs, err)
		}
		st := &sabBridgeState{
			version: RdtSABAPIVersion,
			queue:   `{"queue":{"slots":[{"nzo_id":"` + fileMD5 + `","filename":"Queued","mb":"1.0","status":"Downloading"}]}}`,
			history: `{"history":{"slots":[` +
				`{"nzo_id":"` + urlMD5 + `","name":"Early","status":"Completed","storage":"/srv/complete/Early","bytes":20}]}}`,
		}
		driver := newRdtSABDriver(t, st.server(t))
		obs, err = driver.Observe(ctx)
		if err != nil || len(obs) != 2 {
			t.Fatalf("observe = %+v, %v", obs, err)
		}
		if obs[0].State != ItemDownloading {
			t.Fatalf("queued obs = %+v, want downloading", obs[0])
		}
		if obs[1].State != ItemDownloading || obs[1].Reason != "postprocessing" || obs[1].ContentPath != "" {
			t.Fatalf("early completed obs = %+v, want not completed, no path credited", obs[1])
		}
		for _, mode := range st.recordedModes() {
			if mode == "get_files" || mode == "delete" {
				t.Fatalf("observe modes = %v, absent get_files must never be consulted", st.recordedModes())
			}
		}
	})
}
