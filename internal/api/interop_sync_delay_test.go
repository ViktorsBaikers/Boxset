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

type delayFakeService struct{ fakeService }

func (delayFakeService) InteropPreviewDelayReleaseSync(_ context.Context, _ auth.Actor, in interop.DelayReleasePreviewInput) (interop.DelayReleasePreview, error) {
	return interop.DelayReleasePreview{
		ID: "7", Revision: "3", InstanceID: in.InstanceID, Mode: in.Mode,
		Diffs: []interop.DelayReleaseFieldDiff{{SourceID: "delay:1", Kind: "delay", Name: "Longer", Change: "remote_only", Action: "pull"}},
	}, nil
}

// Execute stops truthfully: no canonical delay/release writer is
// bound, so the outcome is stopped/no_local_writer with nothing applied.
func (delayFakeService) InteropExecuteDelayReleaseSync(_ context.Context, _ auth.Actor, _ interop.DelayReleaseExecuteInput) (interop.DelayReleaseOperation, error) {
	return interop.DelayReleaseOperation{
		ID: "9", Revision: "4", State: "review", Applied: 0, Total: 1,
		Outcomes: []interop.DelayReleaseFieldOutcome{{SourceID: "delay:1", Kind: "delay", Name: "Longer", Action: "pull", Outcome: "stopped", Reason: "no_local_writer"}},
	}, nil
}

func delayRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	return r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
}

// TestInteropSyncDelayRoutes proves the delay/release operations
// through the real router over a DelaySyncService, and that a service
// without the capability answers 503 recovering, never a success.
func TestInteropSyncDelayRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, delayFakeService{})

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, delayRequest(http.MethodPost, "/api/v1/interop/sync/delay/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("delay preview = %d %s", w.Code, w.Body.String())
	}
	var preview interop.DelayReleasePreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || preview.ID != "7" || preview.InstanceID != "inst-1" || len(preview.Diffs) != 1 {
		t.Fatalf("delay preview body = %s (%v)", w.Body.String(), err)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, delayRequest(http.MethodPost, "/api/v1/interop/sync/delay", `{"requestId":"`+strings.Repeat("a", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"pull"}`))
	if w.Code != http.StatusAccepted {
		t.Fatalf("delay execute = %d %s", w.Code, w.Body.String())
	}
	var op interop.DelayReleaseOperation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Applied != 0 || len(op.Outcomes) != 1 || op.Outcomes[0].Outcome != "stopped" || op.Outcomes[0].Reason != "no_local_writer" {
		t.Fatalf("delay execute body = %s (%v), want stopped/no_local_writer with nothing applied", w.Body.String(), err)
	}

	bareMux := http.NewServeMux()
	New(bareMux, fakeService{})
	w = httptest.NewRecorder()
	bareMux.ServeHTTP(w, delayRequest(http.MethodPost, "/api/v1/interop/sync/delay/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
		t.Fatalf("delay preview without service = %d %s, want 503 recovering", w.Code, w.Body.String())
	}
}
