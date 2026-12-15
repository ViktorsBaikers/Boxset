package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeRestorePreviewService struct {
	preview RestorePreview
	err     error
}

func (f fakeRestorePreviewService) RestorePreview(context.Context, string) (RestorePreview, error) {
	return f.preview, f.err
}

type restorePreviewFakeService struct {
	fakeService
	preview RestorePreviewService
}

func (f restorePreviewFakeService) RestorePreview(ctx context.Context, token string) (RestorePreview, error) {
	return f.preview.RestorePreview(ctx, token)
}

func TestRestorePreviewOperation(t *testing.T) {
	t.Run("valid_preview_carries_copy_identity_only", func(t *testing.T) {
		svc := restorePreviewFakeService{preview: fakeRestorePreviewService{preview: RestorePreview{
			State: "valid", ID: "0123456789abcdef0123456789abcdef", Class: "manual",
			SHA256: strings.Repeat("a", 64), Validation: "valid",
		}}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/restore-preview?backup=0123456789abcdef0123456789abcdef", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got RestorePreview
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.State != "valid" || got.ID == "" || got.Class != "manual" {
			t.Fatalf("preview = %+v, want valid manual copy identity", got)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("Cache-Control=%q, want private no-cache", cc)
		}
	})

	t.Run("no_service_answers_recovering_never_fabricated_verdict", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/restore-preview", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
			t.Fatalf("status=%d body=%s, want 503 recovering", w.Code, w.Body.String())
		}
	})

	t.Run("forbidden_maps_to_documented_code", func(t *testing.T) {
		svc := restorePreviewFakeService{preview: fakeRestorePreviewService{err: ErrBackupForbidden}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/restore-preview", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"forbidden"`) {
			t.Fatalf("status=%d body=%s, want 403 forbidden", w.Code, w.Body.String())
		}
	})
}
