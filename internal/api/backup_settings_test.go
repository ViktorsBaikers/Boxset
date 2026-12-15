package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeBackupScheduleService struct {
	got BackupScheduleSettings
	err error
}

func (f fakeBackupScheduleService) GetBackupSchedule(context.Context) (BackupScheduleSettings, error) {
	return f.got, f.err
}

func (f fakeBackupScheduleService) SaveBackupSchedule(context.Context, BackupScheduleSave) (BackupScheduleSettings, error) {
	return f.got, f.err
}

type backupScheduleFakeService struct {
	fakeService
	schedule BackupScheduleService
}

func (f backupScheduleFakeService) GetBackupSchedule(ctx context.Context) (BackupScheduleSettings, error) {
	return f.schedule.GetBackupSchedule(ctx)
}

func (f backupScheduleFakeService) SaveBackupSchedule(ctx context.Context, save BackupScheduleSave) (BackupScheduleSettings, error) {
	return f.schedule.SaveBackupSchedule(ctx, save)
}

func scheduleMux(svc Service) *http.ServeMux {
	mux := http.NewServeMux()
	New(mux, svc)
	return mux
}
func TestBackupScheduleOperations(t *testing.T) {

	t.Run("get_shows_the_saved_union", func(t *testing.T) {
		due := time.Date(2026, 12, 16, 4, 0, 0, 0, time.UTC)
		want := BackupScheduleSettings{
			Revision: 2, Enabled: true, State: "enabled", Rule: "daily",
			LocalTime: new("04:00"), Zone: new("Europe/London"), NextDueAt: &due,
		}
		mux := scheduleMux(backupScheduleFakeService{schedule: fakeBackupScheduleService{got: want}})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/backup-schedule", nil))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got BackupScheduleSettings
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Revision != 2 || !got.Enabled || got.State != "enabled" || got.Rule != "daily" ||
			got.LocalTime == nil || *got.LocalTime != "04:00" || got.Zone == nil || *got.Zone != "Europe/London" ||
			got.NextDueAt == nil || !got.NextDueAt.Equal(due) {
			t.Fatalf("settings = %+v", got)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("Cache-Control=%q, want private no-cache", cc)
		}
	})

	t.Run("save_returns_the_saved_union", func(t *testing.T) {
		want := BackupScheduleSettings{Revision: 1, Enabled: true, State: "enabled", Rule: "interval", IntervalSeconds: new(int64(3600))}
		mux := scheduleMux(backupScheduleFakeService{schedule: fakeBackupScheduleService{got: want}})
		body := `{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":3600}`
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/system/backup-schedule", strings.NewReader(body)))
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var got BackupScheduleSettings
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.Revision != 1 || got.IntervalSeconds == nil || *got.IntervalSeconds != 3600 {
			t.Fatalf("settings = %+v", got)
		}
	})

	t.Run("refusals_map_to_documented_codes", func(t *testing.T) {
		cases := []struct {
			err  error
			code int
			word string
		}{
			{ErrBackupScheduleInvalid, http.StatusUnprocessableEntity, "validation_failed"},
			{ErrBackupScheduleConflict, http.StatusConflict, "revision_conflict"},
			{ErrBackupForbidden, http.StatusForbidden, "forbidden"},
			{ErrBackupNoService, http.StatusServiceUnavailable, "recovering"},
		}
		for _, tc := range cases {
			mux := scheduleMux(backupScheduleFakeService{schedule: fakeBackupScheduleService{err: tc.err}})
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/backup-schedule", nil))
			if w.Code != tc.code || !strings.Contains(w.Body.String(), `"code":"`+tc.word+`"`) {
				t.Fatalf("err=%v status=%d body=%s, want %d %s", tc.err, w.Code, w.Body.String(), tc.code, tc.word)
			}
		}
	})

	t.Run("no_service_answers_recovering_never_a_fabricated_schedule", func(t *testing.T) {
		mux := scheduleMux(fakeService{})
		for _, tc := range []struct{ method, path, body string }{
			{http.MethodGet, "/api/v1/system/backup-schedule", ""},
			{http.MethodPut, "/api/v1/system/backup-schedule", `{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":3600}`},
		} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			mux.ServeHTTP(w, req)
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
				t.Fatalf("%s status=%d body=%s", tc.method, w.Code, w.Body.String())
			}
		}
	})
}
