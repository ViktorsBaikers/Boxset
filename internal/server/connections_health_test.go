package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

// surface under a real outage: one destination's hook is down
// (listener closed, dial refused) while a sibling's committed test
// delivery succeeds. The health read then labels the failed
// destination failed, the sibling available and local inventory
// usable — independent work advances, and foreground reads
// (connections list, health) keep working — and the health read
// itself delivers nothing anywhere.
func TestConnectionsOutageJourney(t *testing.T) {
	var goodHits, badHits atomic.Int64
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		goodHits.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		badHits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	badURL := bad.URL
	bad.Close() // the outage: nothing listens there any more

	in, cookie := signedIn(t, "")
	backend := *in.s.backend.Load()
	backend.Connections = connections.New(in.db, secret.New(in.db, filepath.Dir(in.path)), outbound.New(outbound.Config{
		Slot: noSlot, Version: "test",
	}), nil)
	in.s.backend.Store(&backend)

	header := cookie.Name + "=" + cookie.Value
	const sentinel = "s3cr3t-sentinel-value"
	for _, dest := range []struct{ name, url string }{
		{"front desk", good.URL + "/notify"},
		{"cellar hook", badURL + "/notify"},
	} {
		body := fmt.Sprintf(`{"name":%q,"url":%q,"private":true,"secret":%q}`, dest.name, dest.url, sentinel)
		w := request(in.h, "POST", "/api/v1/connections", body, "Cookie", header)
		if w.Code != http.StatusCreated {
			t.Fatalf("create %s = %d %s", dest.name, w.Code, w.Body.String())
		}
	}
	// Real committed producers: one delivered, one failed.
	w := request(in.h, "POST", "/api/v1/connections/1/test", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("good test = %d %s", w.Code, w.Body.String())
	}
	_ = request(in.h, "POST", "/api/v1/connections/2/test", "", "Cookie", header)
	if goodHits.Load() != 1 || badHits.Load() != 0 {
		t.Fatalf("hook hits good=%d bad=%d, want 1/0", goodHits.Load(), badHits.Load())
	}
	w = request(in.h, "GET", "/api/v1/connections", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("list under outage = %d %s", w.Code, w.Body.String())
	}

	w = request(in.h, "GET", "/api/v1/connections/health", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("health = %d %s", w.Code, w.Body.String())
	}
	if goodHits.Load() != 1 || badHits.Load() != 0 {
		t.Fatalf("health read acted: good=%d bad=%d", goodHits.Load(), badHits.Load())
	}
	if strings.Contains(w.Body.String(), sentinel) || strings.Contains(w.Body.String(), good.URL) || strings.Contains(w.Body.String(), bad.URL) {
		t.Fatalf("health leaks secret or destination URL: %s", w.Body.String())
	}
	var snap struct {
		Overall                 string `json:"overall"`
		LocalInventoryUsable    bool   `json:"localInventoryUsable"`
		IndependentWorkAdvances bool   `json:"independentWorkAdvances"`
		FailedDestinations      int    `json:"failedDestinations"`
		Dependencies            []struct {
			Key   string `json:"key"`
			State string `json:"state"`
		} `json:"dependencies"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Overall != "degraded" || !snap.LocalInventoryUsable || !snap.IndependentWorkAdvances || snap.FailedDestinations != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	states := map[string]string{}
	for _, dep := range snap.Dependencies {
		states[dep.Key] = dep.State
	}
	if states["destination:1"] != "available" || states["destination:2"] != "failed" || states["local-inventory"] != "available" {
		t.Fatalf("dependency states = %v", states)
	}
	if strings.Contains(in.logs.String(), sentinel) {
		t.Fatal("a log line carries the secret")
	}
}
