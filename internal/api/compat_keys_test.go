package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
)

func compatKeyRequest(t *testing.T, svc Service, method, path, body string, rights ...string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	New(mux, svc)
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}))
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, r)
	return w
}

// The key-administration handlers gate on keys:manage, return the
// raw key exactly once on creation, and map issuance refusal to a
// recorded validation problem without echoing the request.
func TestCompatKeyAdminHandlers(t *testing.T) {
	w := compatKeyRequest(t, fakeService{}, "POST", "/api/v1/compat-keys", `{"username":"owner","scope":"read"}`, auth.RightKeysManage)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"key":"0123456789abcdef0123456789abcdef"`) {
		t.Fatalf("create = %d %q", w.Code, w.Body.String())
	}
	w = compatKeyRequest(t, fakeService{}, "POST", "/api/v1/compat-keys", `{"username":"owner","scope":"read"}`)
	if w.Code != http.StatusForbidden {
		t.Fatalf("create without keys:manage = %d %q, want 403", w.Code, w.Body.String())
	}
	w = compatKeyRequest(t, fakeService{err: compat.ErrCompatKeyInput}, "POST", "/api/v1/compat-keys", `{"username":"owner","scope":"read"}`, auth.RightKeysManage)
	if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), `"code":"validation_failed"`) {
		t.Fatalf("create refused user = %d %q, want 422 validation_failed", w.Code, w.Body.String())
	}
	w = compatKeyRequest(t, fakeService{}, "DELETE", "/api/v1/compat-keys/1", "", auth.RightKeysManage)
	if w.Code != http.StatusNoContent {
		t.Fatalf("revoke = %d %q, want 204", w.Code, w.Body.String())
	}
	w = compatKeyRequest(t, fakeService{}, "DELETE", "/api/v1/compat-keys/1", "")
	if w.Code != http.StatusForbidden {
		t.Fatalf("revoke without keys:manage = %d %q, want 403", w.Code, w.Body.String())
	}
}
