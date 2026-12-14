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

// TestNotificationSurfaceJourney proves the mounted history surface:
// one test delivery becomes an inspectable delivered row, a GET of the
// history and of one deep-linked row performs no further delivery, no
// secret or destination URL appears, and correlation honestly reads
// unknown for attempt rows.
func TestNotificationSurfaceJourney(t *testing.T) {
	var hits atomic.Int64
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	defer hook.Close()

	in, cookie := signedIn(t, "")
	backend := *in.s.backend.Load()
	backend.Connections = connections.New(in.db, secret.New(in.db, filepath.Dir(in.path)), outbound.New(outbound.Config{
		Slot: noSlot, Version: "test",
	}), nil)
	in.s.backend.Store(&backend)

	header := cookie.Name + "=" + cookie.Value
	const sentinel = "s3cr3t-sentinel-value"
	create := fmt.Sprintf(`{"name":"front desk","url":%q,"private":true,"secret":%q}`, hook.URL+"/notify", sentinel)
	w := request(in.h, "POST", "/api/v1/connections", create, "Cookie", header)
	if w.Code != http.StatusCreated {
		t.Fatalf("create = %d %s", w.Code, w.Body.String())
	}
	w = request(in.h, "POST", "/api/v1/connections/1/test", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("test = %d %s", w.Code, w.Body.String())
	}
	if hits.Load() != 1 {
		t.Fatalf("destination hits = %d, want 1", hits.Load())
	}

	w = request(in.h, "GET", "/api/v1/connections/outcomes", "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("list outcomes = %d %s", w.Code, w.Body.String())
	}
	if hits.Load() != 1 {
		t.Fatalf("history GET delivered: hits = %d", hits.Load())
	}
	if strings.Contains(w.Body.String(), sentinel) || strings.Contains(w.Body.String(), hook.URL) {
		t.Fatalf("history leaks secret or destination URL: %s", w.Body.String())
	}
	var rows []struct {
		ID               int64  `json:"id"`
		State            string `json:"state"`
		CorrelationKnown bool   `json:"correlationKnown"`
		DeepLink         string `json:"deepLink"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].State != "delivered" || rows[0].CorrelationKnown {
		t.Fatalf("rows = %+v, want one delivered row, correlation unknown", rows)
	}
	if !strings.HasPrefix(rows[0].DeepLink, "/notifications?outcome=connection-attempt%3A") {
		t.Fatalf("deepLink = %q", rows[0].DeepLink)
	}

	w = request(in.h, "GET", fmt.Sprintf("/api/v1/connections/outcomes/%d", rows[0].ID), "", "Cookie", header)
	if w.Code != http.StatusOK {
		t.Fatalf("get outcome = %d %s", w.Code, w.Body.String())
	}
	if hits.Load() != 1 {
		t.Fatalf("deep-link GET acted: hits = %d", hits.Load())
	}
	if strings.Contains(in.logs.String(), sentinel) {
		t.Fatal("a log line carries the secret")
	}
}
