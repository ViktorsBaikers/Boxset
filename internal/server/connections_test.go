package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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

// TestConnectionWebhookRoundTrip proves the mounted registry end to end:
// an owner saves a loopback webhook destination with a sealed secret over
// the real HTTP surface, lists it without the secret, test-delivers
// through the one outbound client (the destination sees the bearer
// credential and the test payload, and nothing else is sent), a GET
// performs no delivery, disabling refuses the next test locally, and
// deleting removes the destination. No response or log line carries the
// secret.
func TestConnectionWebhookRoundTrip(t *testing.T) {
	var hits atomic.Int64
	var gotAuth, gotBody atomic.Value
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		gotAuth.Store(r.Header.Get("Authorization"))
		body, _ := io.ReadAll(r.Body)
		gotBody.Store(string(body))
		w.WriteHeader(http.StatusAccepted)
	}))
	defer hook.Close()

	in, cookie := signedIn(t, "")
	// The fixture server attaches no key store, so the test composition
	// supplies the registry over the same store and data directory.
	backend := *in.s.backend.Load()
	backend.Connections = connections.New(in.db, secret.New(in.db, filepath.Dir(in.path)), outbound.New(outbound.Config{
		Slot:    noSlot,
		Version: "test",
	}), nil)
	in.s.backend.Store(&backend)

	header := cookie.Name + "=" + cookie.Value
	const sentinel = "s3cr3t-sentinel-value"
	create := fmt.Sprintf(`{"name":"front desk","url":%q,"private":true,"secret":%q}`, hook.URL+"/notify", sentinel)
	w := request(in.h, "POST", "/api/v1/connections", create, "Cookie", header)
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), sentinel) {
		t.Fatal("create response carries the secret")
	}
	var created struct {
		ID            int64  `json:"id"`
		URL           string `json:"url"`
		CredentialSet bool   `json:"credentialSet"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID != 1 || !created.CredentialSet {
		t.Fatalf("created = %+v", created)
	}

	// A GET lists but never delivers.
	w = request(in.h, "GET", "/api/v1/connections", "", "Cookie", header)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), sentinel) {
		t.Fatalf("list = %d %s", w.Code, w.Body.String())
	}
	if hits.Load() != 0 {
		t.Fatalf("GET delivered %d times, want no action on GET", hits.Load())
	}

	w = request(in.h, "POST", fmt.Sprintf("/api/v1/connections/%d/test", created.ID), "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("test = %d %s", w.Code, w.Body.String())
	}
	var delivered struct {
		Status     string `json:"status"`
		StatusCode int    `json:"statusCode"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &delivered); err != nil {
		t.Fatal(err)
	}
	if delivered.Status != "delivered" || delivered.StatusCode != http.StatusAccepted {
		t.Fatalf("delivered = %+v", delivered)
	}
	if hits.Load() != 1 {
		t.Fatalf("destination hits = %d, want 1", hits.Load())
	}
	if gotAuth.Load() != "Bearer "+sentinel {
		t.Fatalf("destination Authorization = %v, want the sealed secret as bearer", gotAuth.Load())
	}
	if !strings.Contains(gotBody.Load().(string), `"event":"connection.test"`) {
		t.Fatalf("destination body = %v", gotBody.Load())
	}

	// Disable, then a test refuses locally with nothing sent.
	w = request(in.h, "PATCH", fmt.Sprintf("/api/v1/connections/%d", created.ID),
		`{"expectedRevision":1,"enabled":false}`, "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("disable = %d %s", w.Code, w.Body.String())
	}
	w = request(in.h, "POST", fmt.Sprintf("/api/v1/connections/%d/test", created.ID), "", "Cookie", header)
	if w.Code != http.StatusUnprocessableEntity || code(t, w) != "connection_disabled" {
		t.Fatalf("disabled test = %d %s", w.Code, w.Body.String())
	}
	if hits.Load() != 1 {
		t.Fatalf("disabled test sent anyway: hits = %d", hits.Load())
	}

	// Delete, and the destination is gone.
	w = request(in.h, "DELETE", fmt.Sprintf("/api/v1/connections/%d", created.ID), "", "Cookie", header)
	if w.Code != http.StatusNoContent {
		t.Fatalf("delete = %d %s", w.Code, w.Body.String())
	}
	w = request(in.h, "GET", "/api/v1/connections", "", "Cookie", header)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "[]") {
		t.Fatalf("list after delete = %d %s", w.Code, w.Body.String())
	}

	if strings.Contains(in.logs.String(), sentinel) {
		t.Fatal("a log line carries the secret")
	}
}

// noSlot is an unbounded shared-slot stand-in for a composition without
// a jobs runtime: one test delivery spends it and returns it at once.
func noSlot(ctx context.Context) (func(), error) { return func() {}, nil }
