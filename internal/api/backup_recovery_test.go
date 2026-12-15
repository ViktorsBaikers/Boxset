package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeBackupRecoveryService struct {
	recovery BackupRecovery
	err      error
}

func (f fakeBackupRecoveryService) BackupRecovery(context.Context) (BackupRecovery, error) {
	return f.recovery, f.err
}

type backupRecoveryFakeService struct {
	fakeService
	recovery BackupRecoveryService
}

func (f backupRecoveryFakeService) BackupRecovery(ctx context.Context) (BackupRecovery, error) {
	return f.recovery.BackupRecovery(ctx)
}

func TestBackupRecoveryOperation(t *testing.T) {
	t.Run("missing_key_guidance_never_carries_key_material", func(t *testing.T) {
		svc := backupRecoveryFakeService{recovery: fakeBackupRecoveryService{recovery: BackupRecovery{
			KeyState:         "missing",
			Guidance:         "key_import",
			ReasonCode:       "key_missing",
			DatabaseIncluded: true,
		}}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/backup-recovery", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got BackupRecovery
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.KeyState != "missing" || got.Guidance != "key_import" || got.KeyIncluded || got.MediaIncluded || !got.DatabaseIncluded {
			t.Fatalf("recovery = %+v, want missing/key_import guidance with no key over HTTP", got)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("Cache-Control=%q, want private no-cache", cc)
		}
	})

	t.Run("no_service_answers_recovering_never_fabricated_state", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/backup-recovery", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
			t.Fatalf("status=%d body=%s, want 503 recovering", w.Code, w.Body.String())
		}
	})

	t.Run("forbidden_maps_to_documented_code", func(t *testing.T) {
		svc := backupRecoveryFakeService{recovery: fakeBackupRecoveryService{err: ErrBackupForbidden}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/backup-recovery", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), `"code":"forbidden"`) {
			t.Fatalf("status=%d body=%s, want 403 forbidden", w.Code, w.Body.String())
		}
	})
}
