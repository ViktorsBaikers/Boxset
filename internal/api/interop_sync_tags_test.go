package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

type tagsFakeSvc struct {
	fakeService
	err error
}

func (f tagsFakeSvc) InteropPreviewTagsSync(_ context.Context, _ auth.Actor, _ interop.TagsPreviewInput) (interop.TagsPreview, error) {
	if f.err != nil {
		return interop.TagsPreview{}, f.err
	}
	return interop.TagsPreview{ID: "7", Revision: "3", InstanceID: "x", Mode: "pull", Complete: true}, nil
}

func (f tagsFakeSvc) InteropExecuteTagsSync(_ context.Context, _ auth.Actor, _ interop.TagsExecuteInput) (interop.TagsOperation, error) {
	if f.err != nil {
		return interop.TagsOperation{}, f.err
	}
	return interop.TagsOperation{ID: "7", Revision: "4", State: "complete"}, nil
}

func tagsRequest(t *testing.T, svc Service, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

func TestInteropSyncTagsRoutes(t *testing.T) {
	svc := tagsFakeSvc{}
	w := tagsRequest(t, svc, "/api/v1/interop/sync/tags/preview", `{"instanceId":"x","mode":"pull"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"id":"7"`) {
		t.Fatalf("tags preview = %d %s, want 200 with id 7", w.Code, w.Body.String())
	}
	w = tagsRequest(t, svc, "/api/v1/interop/sync/tags", `{"requestId":"`+strings.Repeat("a", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"pull"}`)
	if w.Code != 202 || !strings.Contains(w.Body.String(), `"state":"complete"`) {
		t.Fatalf("tags execute = %d %s, want 202 complete", w.Code, w.Body.String())
	}
	// A conflict from the domain maps to the documented 409 problem.
	w = tagsRequest(t, tagsFakeSvc{err: interop.ErrConflict}, "/api/v1/interop/sync/tags", `{"requestId":"`+strings.Repeat("b", 32)+`","previewId":"7","expectedPreviewRevision":"3","mode":"pull"}`)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "revision_conflict") {
		t.Fatalf("tags conflict = %d %s, want 409 revision_conflict", w.Code, w.Body.String())
	}
	// Without the capability the routes answer 503 recovering.
	w = tagsRequest(t, fakeService{}, "/api/v1/interop/sync/tags/preview", `{"instanceId":"x","mode":"pull"}`)
	if w.Code != 503 {
		t.Fatalf("tags preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
}
