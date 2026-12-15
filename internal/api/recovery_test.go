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

type fakeHorizonService struct {
	fakeService
	horizon Horizon
	err     error
}

func (f fakeHorizonService) HistoricalHorizon(context.Context, int64) (Horizon, error) {
	return f.horizon, f.err
}

func TestHistoricalHorizonOperation(t *testing.T) {
	t.Run("dated_partition_retains_unknown_private_no_cache", func(t *testing.T) {
		svc := fakeHorizonService{horizon: Horizon{
			RestoreEpoch: 2, Mode: "historical", CheckedAt: 1767225600,
			Checked:  []RecoveryItem{{ID: 7, Bucket: "checked"}},
			Excluded: []RecoveryItem{},
			Unknown:  []RecoveryItem{{ID: 9, Bucket: "unknown"}},
		}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/recovery/horizon", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got Horizon
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Mode != "historical" || got.RestoreEpoch != 2 || got.CheckedAt != 1767225600 ||
			len(got.Checked) != 1 || len(got.Unknown) != 1 || got.Unknown[0].ID != 9 {
			t.Fatalf("horizon = %+v, want dated partition retaining unknown 9", got)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("Cache-Control=%q, want private no-cache", cc)
		}
	})

	t.Run("no_service_answers_recovering_never_fabricated_partition", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/recovery/horizon", nil))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
			t.Fatalf("status=%d body=%s, want 503 recovering", w.Code, w.Body.String())
		}
	})
}
