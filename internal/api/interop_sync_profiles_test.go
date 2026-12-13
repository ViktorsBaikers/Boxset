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

type profilesFakeService struct{ fakeService }

func (profilesFakeService) InteropPreviewProfilesSync(_ context.Context, _ auth.Actor, in interop.ProfilesPreviewInput) (interop.ProfilesPreview, error) {
	return interop.ProfilesPreview{
		ID: "7", Revision: "3", InstanceID: in.InstanceID, Mode: in.Mode,
		Diffs: []interop.ProfilesFieldDiff{{SourceID: "1", Name: "HD-1080p", Change: "remote_only", Action: "pull"}},
	}, nil
}

func (profilesFakeService) InteropExecuteProfilesSync(_ context.Context, _ auth.Actor, _ interop.ProfilesExecuteInput) (interop.ProfilesOperation, error) {
	return interop.ProfilesOperation{
		ID: "9", Revision: "4", State: "complete", Applied: 1, Total: 1,
		Outcomes: []interop.ProfilesFieldOutcome{{SourceID: "1", Name: "HD-1080p", Action: "pull", Outcome: "applied"}},
	}, nil
}

func profilesRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	return r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
}

// TestInteropSyncProfilesRoutes proves the profiles operations through
// the real router over a ProfilesSyncService, and that a service
// without the capability answers 503 recovering, never a success.
func TestInteropSyncProfilesRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, profilesFakeService{})

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, profilesRequest(http.MethodPost, "/api/v1/interop/sync/profiles/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("profiles preview = %d %s", w.Code, w.Body.String())
	}
	var preview interop.ProfilesPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || preview.ID != "7" || preview.InstanceID != "inst-1" || len(preview.Diffs) != 1 {
		t.Fatalf("profiles preview body = %s (%v)", w.Body.String(), err)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, profilesRequest(http.MethodPost, "/api/v1/interop/sync/profiles", `{"requestId":"`+strings.Repeat("a", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"pull"}`))
	if w.Code != http.StatusAccepted {
		t.Fatalf("profiles execute = %d %s", w.Code, w.Body.String())
	}
	var op interop.ProfilesOperation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.State != "complete" || op.Applied != 1 {
		t.Fatalf("profiles execute body = %s (%v)", w.Body.String(), err)
	}

	bareMux := http.NewServeMux()
	New(bareMux, fakeService{})
	w = httptest.NewRecorder()
	bareMux.ServeHTTP(w, profilesRequest(http.MethodPost, "/api/v1/interop/sync/profiles/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
		t.Fatalf("profiles preview without service = %d %s, want 503 recovering", w.Code, w.Body.String())
	}
}
