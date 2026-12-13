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

type rootsFakeService struct{ fakeService }

func (rootsFakeService) InteropPreviewRootSync(_ context.Context, _ auth.Actor, in interop.RootPreviewInput) (interop.RootPreview, error) {
	return interop.RootPreview{
		ID: "7", Revision: "3", InstanceID: in.InstanceID, Mode: in.Mode,
		Diffs: []interop.RootFieldDiff{{SourceID: "root:1", Name: "Movies", PolicyKey: "policy:root:1", Change: "unmapped", Action: "blocked_unmapped"}},
	}, nil
}

// Execute stops truthfully: no rooted configuration writer is bound
// (and unmapped roots block pull), so the outcome is
// stopped/no_local_writer with nothing applied.
func (rootsFakeService) InteropExecuteRootSync(_ context.Context, _ auth.Actor, _ interop.RootExecuteInput) (interop.RootOperation, error) {
	return interop.RootOperation{
		ID: "9", Revision: "4", State: "review", Applied: 0, Total: 1,
		Outcomes: []interop.RootFieldOutcome{{SourceID: "root:1", Name: "Movies", PolicyKey: "policy:root:1", Action: "blocked_unmapped", Outcome: "stopped", Reason: "no_local_writer"}},
	}, nil
}

func rootsRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	return r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
}

// TestInteropSyncRootsRoutes proves the root-configuration operations
// through the real router over a RootsSyncService, and that a service
// without the capability answers 503 recovering, never a success.
func TestInteropSyncRootsRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, rootsFakeService{})

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, rootsRequest(http.MethodPost, "/api/v1/interop/sync/roots/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("roots preview = %d %s", w.Code, w.Body.String())
	}
	var preview interop.RootPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || preview.ID != "7" || preview.InstanceID != "inst-1" || len(preview.Diffs) != 1 || preview.Diffs[0].Action != "blocked_unmapped" {
		t.Fatalf("roots preview body = %s (%v)", w.Body.String(), err)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, rootsRequest(http.MethodPost, "/api/v1/interop/sync/roots", `{"requestId":"`+strings.Repeat("a", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"pull"}`))
	if w.Code != http.StatusAccepted {
		t.Fatalf("roots execute = %d %s", w.Code, w.Body.String())
	}
	var op interop.RootOperation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Applied != 0 || len(op.Outcomes) != 1 || op.Outcomes[0].Outcome != "stopped" || op.Outcomes[0].Reason != "no_local_writer" {
		t.Fatalf("roots execute body = %s (%v), want stopped/no_local_writer with nothing applied", w.Body.String(), err)
	}

	bareMux := http.NewServeMux()
	New(bareMux, fakeService{})
	w = httptest.NewRecorder()
	bareMux.ServeHTTP(w, rootsRequest(http.MethodPost, "/api/v1/interop/sync/roots/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
		t.Fatalf("roots preview without service = %d %s, want 503 recovering", w.Code, w.Body.String())
	}
}
