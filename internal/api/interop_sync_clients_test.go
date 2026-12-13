package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

type clientsFakeService struct{ fakeService }

// Preview refuses ErrUnsupported truthfully: no canonical remote
// client reader is bound in production (SLICE-014 absent), so the
// route answers 422 source_unsupported instead of inventing a wire.
func (clientsFakeService) InteropPreviewClientsSync(_ context.Context, _ auth.Actor, _ interop.ClientPreviewInput) (interop.ClientPreview, error) {
	return interop.ClientPreview{}, interop.ErrUnsupported
}

// Execute stops truthfully: no remote client sender is bound, so
// nothing is sent and nothing is spent.
func (clientsFakeService) InteropExecuteClientsSync(_ context.Context, _ auth.Actor, _ interop.ClientExecuteInput) (interop.ClientOperation, error) {
	return interop.ClientOperation{
		ID: "9", Revision: "4", State: "review", Applied: 0, Total: 1,
		Outcomes: []interop.ClientFieldOutcome{{SourceID: "cl-1", Name: "Example", ClientKey: "client:cl-1", Action: "push", Outcome: "stopped", Reason: "no_remote_sender"}},
	}, nil
}

func clientsRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	return r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
}

// TestInteropSyncClientsRoutes proves the client operations through
// the real router over a ClientsSyncService, that a preview without
// a bound canonical reader refuses truthfully, that an execute stops
// truthfully with no send and no account mutation, that a supplied
// secret never echoes, and that a service without the capability
// answers 503 recovering.
func TestInteropSyncClientsRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, clientsFakeService{})

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, clientsRequest(http.MethodPost, "/api/v1/interop/sync/clients/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"code":"source_unsupported"`) {
		t.Fatalf("clients preview = %d %s, want 422 source_unsupported", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, clientsRequest(http.MethodPost, "/api/v1/interop/sync/clients", `{"requestId":"`+strings.Repeat("a", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"push","decisions":[{"sourceId":"cl-1","choice":"keep_remote","secrets":{"apiKey":"sentinel-secret-value"}}]}`))
	if w.Code != http.StatusAccepted {
		t.Fatalf("clients execute = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sentinel-secret-value") {
		t.Fatalf("clients execute body carries the supplied secret: %s", w.Body.String())
	}
	var op interop.ClientOperation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Applied != 0 || len(op.Outcomes) != 1 || op.Outcomes[0].Outcome != "stopped" || op.Outcomes[0].Reason != "no_remote_sender" {
		t.Fatalf("clients execute body = %s (%v), want stopped/no_remote_sender with nothing applied", w.Body.String(), err)
	}

	bareMux := http.NewServeMux()
	New(bareMux, fakeService{})
	w = httptest.NewRecorder()
	bareMux.ServeHTTP(w, clientsRequest(http.MethodPost, "/api/v1/interop/sync/clients/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
		t.Fatalf("clients preview without service = %d %s, want 503 recovering", w.Code, w.Body.String())
	}
}
