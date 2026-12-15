package server

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// The profiles cohort registers into the shared TestOpsObservability seam
// owned by metrics_test.go instead of declaring a second observability test.
func init() {
	opsObservabilityCohorts = append(opsObservabilityCohorts, struct {
		name string
		fn   func(t *testing.T)
	}{name: "profiles", fn: testOpsProfiles})
}

// decodeProfileStrings gunzips a runtime/pprof binary profile and returns its
// sample-type names joined from the string table, proving the body is a real
// decoded profile rather than arbitrary bytes.
func decodeProfileStrings(t *testing.T, body []byte) []string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatalf("profile is not gzip: %v", err)
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("profile gunzip = %v", err)
	}
	var table []string
	var typeIdx []uint64
	for len(raw) > 0 {
		field, wire, n := profileTag(raw)
		raw = raw[n:]
		switch wire {
		case 0:
			_, n := readProfileVarint(raw)
			raw = raw[n:]
		case 2:
			length, n := readProfileVarint(raw)
			raw = raw[n:]
			if int(length) > len(raw) {
				t.Fatal("truncated profile field")
			}
			payload := raw[:length]
			raw = raw[length:]
			switch field {
			case 1:
				for len(payload) > 0 {
					f, w2, m := profileTag(payload)
					payload = payload[m:]
					if w2 != 0 {
						t.Fatalf("bad sample_type wire %d", w2)
					}
					v, m2 := readProfileVarint(payload)
					payload = payload[m2:]
					if f == 1 {
						typeIdx = append(typeIdx, v)
					}
				}
			case 6:
				table = append(table, string(payload))
			}
		default:
			t.Fatalf("bad profile wire type %d", wire)
		}
	}
	var names []string
	for _, idx := range typeIdx {
		if int(idx) < len(table) {
			names = append(names, table[idx])
		}
	}
	if len(names) == 0 {
		t.Fatalf("decoded profile has no sample types; strings=%v", table)
	}
	return names
}

func readProfileVarint(b []byte) (uint64, int) {
	var v uint64
	for i, c := range b {
		v |= uint64(c&0x7f) << (7 * i)
		if c < 0x80 {
			return v, i + 1
		}
	}
	return v, len(b)
}

// profileTag reads one protobuf tag field/wire pair.
func profileTag(b []byte) (field, wire uint64, n int) {
	v, n := readProfileVarint(b)
	return v >> 3, v & 7, n
}

func testOpsProfiles(t *testing.T) {
	in, cookie := signedIn(t, "")
	cookieHeader := cookie.Name + "=" + cookie.Value
	sentinel := "sentinel-profile-secret-value"

	// No credential is 401 before any collection.
	if w := request(in.h, "GET", "/api/v1/system/profiles/heap", ""); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated profile = %d, want 401", w.Code)
	}
	// A Member holds no accounts right: the guard refuses before the handler.
	if _, err := auth.CreateUser(t.Context(), in.db, auth.NewHasher(), "member1", password, auth.RoleMember); err != nil {
		t.Fatal(err)
	}
	w := request(in.h, "POST", "/api/v1/session", credentials("member1"))
	if w.Code != http.StatusCreated {
		t.Fatalf("member login = %d", w.Code)
	}
	memberCookie := w.Result().Cookies()[0]
	if w := request(in.h, "GET", "/api/v1/system/profiles/heap", "", "Cookie", memberCookie.Name+"="+memberCookie.Value); w.Code != http.StatusForbidden {
		t.Fatalf("member profile = %d, want 403", w.Code)
	}
	// A read key never profiles, however current.
	_, readKey := keyFor(t, in, "read")
	if w := request(in.h, "GET", "/api/v1/system/profiles/heap", "", "X-Api-Key", readKey); w.Code != http.StatusForbidden {
		t.Fatalf("read-key profile = %d, want 403", w.Code)
	}

	// Every fixed snapshot name collects one real decoded profile.
	wantTypes := map[string]string{
		"heap": "inuse_space", "allocs": "alloc_space", "goroutine": "goroutine",
		"block": "delay", "mutex": "contentions",
	}
	for name, want := range wantTypes {
		w = request(in.h, "GET", "/api/v1/system/profiles/"+name, "", "Cookie", cookieHeader, "X-Sentinel", sentinel)
		if w.Code != http.StatusOK {
			t.Fatalf("%s profile = %d %s", name, w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct != "application/octet-stream" {
			t.Fatalf("%s content type = %q, want octet-stream", name, ct)
		}
		if w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s cache control = %q, want no-store", name, w.Header().Get("Cache-Control"))
		}
		names := decodeProfileStrings(t, w.Body.Bytes())
		found := false
		for _, candidate := range names {
			if candidate == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s sample types = %v, want %q among them", name, names, want)
		}
		for _, leak := range []string{sentinel, cookie.Value, readKey, "owner"} {
			if strings.Contains(w.Body.String(), leak) {
				t.Fatalf("%s profile leaked %q", name, leak)
			}
		}
		if len(w.Body.Bytes()) > profileMaxBytes {
			t.Fatalf("%s profile body = %d bytes, over the 16MiB cap", name, w.Body.Len())
		}
	}

	// CPU: exactly one canonical seconds in 1..30.
	for _, target := range []string{
		"/api/v1/system/profiles/profile",
		"/api/v1/system/profiles/profile?seconds=0",
		"/api/v1/system/profiles/profile?seconds=31",
		"/api/v1/system/profiles/profile?seconds=01",
		"/api/v1/system/profiles/profile?seconds=abc",
		"/api/v1/system/profiles/profile?seconds=1&seconds=1",
		"/api/v1/system/profiles/profile?seconds=1&debug=1",
		"/api/v1/system/profiles/profile?debug=1&seconds=1",
		"/api/v1/system/profiles/heap?seconds=1",
		"/api/v1/system/profiles/heap?debug=1",
	} {
		if w := request(in.h, "GET", target, "", "Cookie", cookieHeader); w.Code != http.StatusBadRequest {
			t.Fatalf("query matrix %s = %d, want 400", target, w.Code)
		}
	}
	started := time.Now()
	w = request(in.h, "GET", "/api/v1/system/profiles/profile?seconds=1", "", "Cookie", cookieHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("cpu profile = %d %s", w.Code, w.Body.String())
	}
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond {
		t.Fatalf("cpu profile returned after %v for a 1s collection", elapsed)
	}
	if names := decodeProfileStrings(t, w.Body.Bytes()); !strings.Contains(strings.Join(names, ","), "samples") && !strings.Contains(strings.Join(names, ","), "cpu") {
		t.Fatalf("cpu sample types = %v, want samples/cpu", names)
	}

	// Closed route matrix: no index, cmdline, trace, symbol, debug or
	// DefaultServeMux pprof surface answers a profile.
	for _, target := range []string{
		"/api/v1/system/profiles/cmdline",
		"/api/v1/system/profiles/trace",
		"/api/v1/system/profiles/symbol",
		"/api/v1/system/profiles/debug",
		"/api/v1/system/profiles/",
		"/api/v1/system/profiles/cpu",
	} {
		w = request(in.h, "GET", target, "", "Cookie", cookieHeader)
		if w.Code == http.StatusOK && w.Header().Get("Content-Type") == "application/octet-stream" {
			t.Fatalf("closed route %s answered a profile", target)
		}
		if w.Code != http.StatusNotFound {
			t.Fatalf("closed route %s = %d, want 404", target, w.Code)
		}
	}
	if w := request(in.h, "GET", "/debug/pprof/heap", "", "Cookie", cookieHeader); w.Header().Get("Content-Type") == "application/octet-stream" {
		t.Fatal("DefaultServeMux pprof route answered a profile")
	}
	// HEAD and POST never collect.
	if w := request(in.h, "HEAD", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader); w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("HEAD profile = %d, want 405", w.Code)
	}
	if w := request(in.h, "POST", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader); w.Code != http.StatusMethodNotAllowed && w.Code != http.StatusNotFound {
		t.Fatalf("POST profile = %d, want refusal without collection", w.Code)
	}
	// Sampling rates are untouched by collection.
	if w := request(in.h, "GET", "/api/v1/system/profiles/mutex", "", "Cookie", cookieHeader); w.Code != http.StatusOK {
		t.Fatalf("mutex after controls = %d", w.Code)
	}

	testOpsProfileBusy(t, in, cookieHeader)
	testOpsProfileRevoke(t, in, cookieHeader)
	testOpsProfileDrainAndRestart(t, in, cookieHeader)
}

// testOpsProfileBusy proves one slot across a snapshot timeout: the slow
// worker keeps the slot after the waiting handler has answered busy, a
// second request is refused, and the slot frees only when the worker joins.
func testOpsProfileBusy(t *testing.T, in *installation, cookieHeader string) {
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	var once atomic.Bool
	realSnapshot := in.s.profiles.snapshot
	in.s.profiles.snapshot = func(name string) ([]byte, error) {
		if once.CompareAndSwap(false, true) {
			entered <- struct{}{}
		}
		<-release
		return realSnapshot(name)
	}
	t.Cleanup(func() { in.s.profiles.snapshot = realSnapshot })

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- request(in.h, "GET", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("slow collector never started")
	}
	// A concurrent request is refused busy before the first answers.
	if w := request(in.h, "GET", "/api/v1/system/profiles/goroutine", "", "Cookie", cookieHeader); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("concurrent profile = %d, want 503 busy", w.Code)
	}
	// The first request hits the 2s snapshot deadline and answers busy…
	select {
	case w := <-done:
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("timed-out snapshot = %d, want 503 busy", w.Code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("snapshot deadline never answered")
	}
	// …but the slot is still the worker's until it actually joins.
	if !in.s.profiles.inUse() {
		t.Fatal("collector slot freed before the worker joined")
	}
	if w := request(in.h, "GET", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("profile after handler timeout = %d, want 503 busy", w.Code)
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for in.s.profiles.inUse() {
		if time.Now().After(deadline) {
			t.Fatal("collector slot never freed after the worker joined")
		}
		time.Sleep(10 * time.Millisecond)
	}
	in.s.profiles.snapshot = realSnapshot
	if w := request(in.h, "GET", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader); w.Code != http.StatusOK {
		t.Fatalf("profile after join = %d %s, want 200", w.Code, w.Body.String())
	}
}

// testOpsProfileRevoke proves a demotion during a CPU collection withholds
// the whole profile: revalidation inside the collection stops delivery and
// no profile byte is answered.
func testOpsProfileRevoke(t *testing.T, in *installation, _ string) {
	if _, err := auth.CreateUser(t.Context(), in.db, auth.NewHasher(), "admin2", password, auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	w := request(in.h, "POST", "/api/v1/session", credentials("admin2"))
	if w.Code != http.StatusCreated {
		t.Fatalf("admin2 login = %d", w.Code)
	}
	adminCookie := w.Result().Cookies()[0]
	header := adminCookie.Name + "=" + adminCookie.Value

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- request(in.h, "GET", "/api/v1/system/profiles/profile?seconds=30", "", "Cookie", header)
	}()
	time.Sleep(300 * time.Millisecond)
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), "UPDATE \"user\" SET role='member' WHERE username='admin2'")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case w := <-done:
		if w.Code != http.StatusForbidden {
			t.Fatalf("revoked cpu profile = %d %s, want 403", w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), "profile_forbidden") != true {
			t.Fatalf("revoked cpu body = %q, want fixed profile_forbidden reason", w.Body.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("revoked cpu collection never stopped")
	}
}

// testOpsProfileDrainAndRestart proves draining refuses before collection
// and a restarted Server (fresh composition over the same store) collects.
func testOpsProfileDrainAndRestart(t *testing.T, in *installation, cookieHeader string) {
	in.s.SetState(Draining)
	defer in.s.SetState(Ready)
	if w := request(in.h, "GET", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("draining profile = %d, want 503", w.Code)
	}
	in.s.SetState(Ready)

	restarted, err := newServer(fakeDist(t), "")
	if err != nil {
		t.Fatal(err)
	}
	b := *in.s.backend.Load()
	restarted.Attach(b)
	restarted.SetState(Ready)
	w := request(restarted.http.Handler, "GET", "/api/v1/system/profiles/heap", "", "Cookie", cookieHeader)
	if w.Code != http.StatusOK {
		t.Fatalf("restarted profile = %d %s, want 200", w.Code, w.Body.String())
	}
	decodeProfileStrings(t, w.Body.Bytes())
}
