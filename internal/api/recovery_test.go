package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeScopedRecoveryService struct {
	recovery ScopedRecovery
	err      error
}

func (f fakeScopedRecoveryService) ScopedRecovery(context.Context) (ScopedRecovery, error) {
	return f.recovery, f.err
}

type scopedRecoveryFakeService struct {
	fakeService
	recovery ScopedRecoveryService
}

func (f scopedRecoveryFakeService) ScopedRecovery(ctx context.Context) (ScopedRecovery, error) {
	return f.recovery.ScopedRecovery(ctx)
}

func TestScopedRecoveryOperation(t *testing.T) {
	t.Run("admin_detail_serves_grouped_recovery_private_no_cache", func(t *testing.T) {
		svc := scopedRecoveryFakeService{recovery: fakeScopedRecoveryService{recovery: ScopedRecovery{
			State: "ready", ReadReady: true, OverallReady: false, ReviewRequired: true,
			Groups: []RecoveryGroup{{BlockerKind: "root", State: "unknown", NextAction: "reconciling", Count: 2}},
		}}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/recovery", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got ScopedRecovery
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.State != "ready" || !got.ReadReady || got.OverallReady || !got.ReviewRequired ||
			len(got.Groups) != 1 || got.Groups[0].BlockerKind != "root" || got.Groups[0].Count != 2 {
			t.Fatalf("recovery = %+v, want grouped unresolved divergence without overall ready", got)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("Cache-Control=%q, want private no-cache", cc)
		}
	})

	t.Run("no_service_answers_recovering_never_fabricated_ready", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/recovery", nil))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
			t.Fatalf("status=%d body=%s, want 503 recovering", w.Code, w.Body.String())
		}
	})
}
