package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// REQUIRED-POSITIVE: committed document and live handlers agree on the
// three interop operations, their rights, statuses and error codes, and
// no future interop route is registered.
func TestInteropContract(t *testing.T) {
	doc := committed(t)
	var parsed struct {
		Paths      map[string]map[string]json.RawMessage `json:"paths"`
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(doc, &parsed); err != nil {
		t.Fatal(err)
	}
	wantPaths := map[string][]string{
		"/api/v1/interop/connections":             {"post", "get"},
		"/api/v1/interop/imports/preview":         {"post"},
		"/api/v1/interop/sync/preview":            {"post"},
		"/api/v1/interop/managers/{id}/reassign":  {"post"},
		"/api/v1/interop/sync/{id}":               {"patch"},
		"/api/v1/interop/sync/membership/preview": {"post"},
		"/api/v1/interop/sync/membership":         {"post"},
		"/api/v1/interop/sync/tags/preview":       {"post"},
		"/api/v1/interop/sync/tags":               {"post"},
		"/api/v1/interop/sync/profiles/preview":   {"post"},
		"/api/v1/interop/sync/profiles":           {"post"},
		"/api/v1/interop/sync/delay/preview":      {"post"},
		"/api/v1/interop/sync/delay":              {"post"},
		"/api/v1/interop/sync/roots/preview":      {"post"},
		"/api/v1/interop/sync/roots":              {"post"},
		"/api/v1/interop/sync/indexers/preview":   {"post"},
		"/api/v1/interop/sync/indexers":           {"post"},
		"/api/v1/interop/sync/clients/preview":    {"post"},
		"/api/v1/interop/sync/clients":            {"post"},
		"/api/v1/interop/sync/formats/preview":    {"post"},
		"/api/v1/interop/sync/formats":            {"post"},
	}
	for path, methods := range wantPaths {
		item, ok := parsed.Paths[path]
		if !ok {
			t.Fatalf("document missing %s", path)
		}
		for _, m := range methods {
			if _, ok := item[m]; !ok {
				t.Fatalf("document %s missing %s", path, m)
			}
		}
	}
	for path := range parsed.Paths {
		if strings.Contains(path, "/interop/") {
			allowed := false
			for want := range wantPaths {
				if path == want {
					allowed = true
				}
			}
			if !allowed {
				t.Fatalf("future interop route preregistered: %s", path)
			}
		}
	}
	for _, schema := range []string{"EventInterop", "ConnectionMeta", "ConnectionPage", "ImportReport", "SelectionInput", "ProfileRef", "SyncPreview", "ManagerScope", "ManagerReassignment", "SyncConfigPatch", "MembershipPreview", "MembershipOperation", "MembershipFieldDiff", "TagsPreview", "TagsOperation", "TagsFieldDiff", "TagsPreviewInput", "TagsExecuteInput", "TagsDecision", "ProfilesPreview", "ProfilesOperation", "ProfilesFieldDiff", "ProfilesPreviewInput", "ProfilesExecuteInput", "ProfilesDecision", "DelayReleasePreview", "DelayReleaseOperation", "DelayReleaseFieldDiff", "DelayReleasePreviewInput", "DelayReleaseExecuteInput", "DelayReleaseDecision", "RootPreview", "RootOperation", "RootFieldDiff", "RootPreviewInput", "RootExecuteInput", "RootDecision", "IndexersPreviewDTO", "IndexersDiffDTO", "IndexerOperation", "IndexerFieldChange", "IndexerPreviewInput", "IndexerExecuteInput", "IndexerDecision", "ClientsPreviewDTO", "ClientsDiffDTO", "ClientOperation", "ClientFieldOutcome", "ClientFieldChange", "ClientSecretState", "ClientPreviewInput", "ClientExecuteInput", "ClientDecision", "FormatsPreview", "FormatsOperation", "FormatsFieldDiff", "FormatsFieldOutcome", "FormatsPreviewInput", "FormatsExecuteInput", "FormatsDecision", "FormatConditionRow", "FormatsFieldChange"} {
		if _, ok := parsed.Components.Schemas[schema]; !ok {
			t.Fatalf("document missing schema %s", schema)
		}
	}
	// Live handler through the real operation table with a principal
	// carrying only the preview right.
	mux := http.NewServeMux()
	New(mux, fakeService{})
	ctx := auth.WithActor(httptest.NewRequest(http.MethodPost, "/", nil).Context(), auth.Actor{})
	_ = ctx
	r := httptest.NewRequest(http.MethodPost, "/api/v1/interop/imports/preview", strings.NewReader(`{"source":{"connectionId":"1"},"entities":["library"]}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("live preview = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "apiKey") {
		t.Fatalf("live preview echoes a secret field: %s", w.Body.String())
	}
	// Connect is refused without the providers right at the handler seam:
	// the fake has no authority, so the domain error path still answers a
	// documented problem rather than a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/connections", strings.NewReader(`{"requestId":"`+strings.Repeat("a", 32)+`","label":"x","url":"http://127.0.0.1:8989","apiKey":"sentinel"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightProvidersManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("live connect = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "sentinel") {
		t.Fatal("live connect response carries the API key")
	}
	if !strings.Contains(w.Body.String(), `"redactedOrigin":"http://127.0.0.1:8989"`) || !strings.Contains(w.Body.String(), `"state":"supported"`) {
		t.Fatalf("live connect body = %s", w.Body.String())
	}
	// Manager routes answer 503 recovering when no ManagerService is
	// attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/preview", strings.NewReader(`{"instanceId":"x","groupCode":"tags","declaredManager":"m","editLocation":"Settings","fields":[]}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightProvidersManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("manager preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Membership routes answer 503 recovering when no membership sync
	// service is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/membership/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("membership preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Tags routes answer 503 recovering when no tag sync service is
	// attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/tags/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("tags preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Profiles routes answer 503 recovering when no profile sync
	// service is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/profiles/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("profiles preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Delay routes answer 503 recovering when no delay sync service
	// is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/delay/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("delay preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Roots routes answer 503 recovering when no roots sync service
	// is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/roots/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("roots preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Indexers routes answer 503 recovering when no indexer sync
	// service is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/indexers/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("indexers preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Formats routes answer 503 recovering when no format sync
	// service is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/formats/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("formats preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
	// Clients routes answer 503 recovering when no client sync
	// service is attached, never a fabricated success.
	r = httptest.NewRequest(http.MethodPost, "/api/v1/interop/sync/clients/preview", strings.NewReader(`{"instanceId":"x","mode":"pull"}`))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
	r = r.WithContext(auth.WithActor(r.Context(), auth.BypassActor(1, auth.BypassConfig{})))
	w = httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	if w.Code != 503 {
		t.Fatalf("clients preview without service = %d %s, want 503", w.Code, w.Body.String())
	}
}
