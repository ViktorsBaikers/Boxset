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

type formatsFakeService struct{ fakeService }

func (formatsFakeService) InteropPreviewFormatsSync(_ context.Context, _ auth.Actor, in interop.FormatsPreviewInput) (interop.FormatsPreview, error) {
	return interop.FormatsPreview{
		ID: "7", Revision: "3", InstanceID: in.InstanceID, Mode: in.Mode, Complete: true,
		Diffs: []interop.FormatsFieldDiff{{
			SourceID: "1", Name: "HD 1080p", FormatKey: in.InstanceID + "|format|1",
			Change: "remote_only", Action: "blocked_unsupported",
			Unsupported: []string{"unsupported_condition_kind:Edition"},
			Conditions:  []interop.FormatConditionRow{{Name: "Edition", Kind: "Edition", Required: true, Pattern: "Directors Cut"}},
		}},
	}, nil
}

// Execute stops truthfully: no canonical format writer is bound, so
// the outcome is stopped/no_local_writer with nothing applied.
func (formatsFakeService) InteropExecuteFormatsSync(_ context.Context, _ auth.Actor, _ interop.FormatsExecuteInput) (interop.FormatsOperation, error) {
	return interop.FormatsOperation{
		ID: "9", Revision: "4", State: "review", Applied: 0, Total: 1,
		Outcomes: []interop.FormatsFieldOutcome{{SourceID: "1", Name: "HD 1080p", FormatKey: "inst-1|format|1", Action: "pull", Outcome: "stopped", Reason: "no_local_writer"}},
	}, nil
}

func formatsRequest(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	return r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
}

// TestInteropSyncFormatsRoutes proves the custom-format operations
// through the real router over a FormatsSyncService: preview answers
// 200 with the honest blocked_unsupported diff, execute stops
// truthfully with nothing applied, and a service without the
// capability answers 503 recovering, never a success.
func TestInteropSyncFormatsRoutes(t *testing.T) {
	mux := http.NewServeMux()
	New(mux, formatsFakeService{})

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, formatsRequest(http.MethodPost, "/api/v1/interop/sync/formats/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("formats preview = %d %s", w.Code, w.Body.String())
	}
	var preview interop.FormatsPreview
	if err := json.Unmarshal(w.Body.Bytes(), &preview); err != nil || preview.ID != "7" || preview.InstanceID != "inst-1" || len(preview.Diffs) != 1 ||
		preview.Diffs[0].Action != "blocked_unsupported" || len(preview.Diffs[0].Unsupported) != 1 || len(preview.Diffs[0].Conditions) != 1 {
		t.Fatalf("formats preview body = %s (%v), want one blocked_unsupported diff with its condition kept", w.Body.String(), err)
	}

	w = httptest.NewRecorder()
	mux.ServeHTTP(w, formatsRequest(http.MethodPost, "/api/v1/interop/sync/formats", `{"requestId":"`+strings.Repeat("a", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"pull"}`))
	if w.Code != http.StatusAccepted {
		t.Fatalf("formats execute = %d %s", w.Code, w.Body.String())
	}
	var op interop.FormatsOperation
	if err := json.Unmarshal(w.Body.Bytes(), &op); err != nil || op.Applied != 0 || len(op.Outcomes) != 1 || op.Outcomes[0].Outcome != "stopped" || op.Outcomes[0].Reason != "no_local_writer" {
		t.Fatalf("formats execute body = %s (%v), want stopped/no_local_writer with nothing applied", w.Body.String(), err)
	}

	bareMux := http.NewServeMux()
	New(bareMux, fakeService{})
	w = httptest.NewRecorder()
	bareMux.ServeHTTP(w, formatsRequest(http.MethodPost, "/api/v1/interop/sync/formats/preview", `{"instanceId":"inst-1","mode":"pull"}`))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
		t.Fatalf("formats preview without service = %d %s, want 503 recovering", w.Code, w.Body.String())
	}
}
