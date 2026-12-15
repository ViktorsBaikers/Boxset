package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

type fakeBackupService struct {
	page       BackupPage
	job        jobs.Job
	err        error
	seenTestID *string
}

func (f fakeBackupService) ListBackups(context.Context, BackupQuery) (BackupPage, error) {
	return f.page, f.err
}

func (f fakeBackupService) CreateBackup(context.Context) (jobs.Job, error) {
	return f.job, f.err
}

func (f fakeBackupService) TestBackup(_ context.Context, id string) (jobs.Job, error) {
	if f.seenTestID != nil {
		*f.seenTestID = id
	}
	return f.job, f.err
}

type backupFakeService struct {
	fakeService
	backups BackupService
}

func (f backupFakeService) ListBackups(ctx context.Context, query BackupQuery) (BackupPage, error) {
	return f.backups.ListBackups(ctx, query)
}
func (f backupFakeService) TestBackup(ctx context.Context, id string) (jobs.Job, error) {
	return f.backups.TestBackup(ctx, id)
}

func (f backupFakeService) CreateBackup(ctx context.Context) (jobs.Job, error) {
	return f.backups.CreateBackup(ctx)
}

func validBackupRecord() BackupRecord {
	return BackupRecord{
		ID:               strings.Repeat("a", 32),
		Class:            "manual",
		State:            "ready",
		Validation:       "valid",
		KeyState:         "unknown",
		Presence:         "present",
		RestoreTest:      "never",
		DatabaseIncluded: true,
	}
}

func TestBackupOperations(t *testing.T) {
	t.Run("list_shows_contents_class_key_validation_test_truth", func(t *testing.T) {
		svc := backupFakeService{backups: fakeBackupService{page: BackupPage{Items: []BackupRecord{validBackupRecord()}}}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/backups", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var page BackupPage
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("items=%d, want 1", len(page.Items))
		}
		got := page.Items[0]
		if !got.DatabaseIncluded || got.MediaIncluded || got.KeyIncluded {
			t.Fatalf("contents = db=%v media=%v key=%v, want database only", got.DatabaseIncluded, got.MediaIncluded, got.KeyIncluded)
		}
		if got.KeyState != "unknown" || got.RestoreTest != "never" || got.Validation != "valid" || got.State != "ready" {
			t.Fatalf("record truth = %+v", got)
		}
		if cc := w.Header().Get("Cache-Control"); cc != "private, no-cache" {
			t.Fatalf("Cache-Control=%q, want private no-cache", cc)
		}
	})

	t.Run("create_returns_the_admitted_job", func(t *testing.T) {
		svc := backupFakeService{backups: fakeBackupService{job: jobs.Job{ID: 9, Kind: "backup.create", Class: "required", Lane: "interactive", State: "queued", MaxAttempts: 3, Revision: 1}}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/system/backups", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var job Job
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.ID != 9 || job.Kind != "backup.create" || job.State != "queued" {
			t.Fatalf("job = %+v", job)
		}
	})

	t.Run("no_service_answers_recovering_never_empty_success", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		for _, tc := range []struct{ method, path string }{
			{http.MethodGet, "/api/v1/system/backups"},
			{http.MethodPost, "/api/v1/system/backups"},
			{http.MethodPost, "/api/v1/system/backups/" + strings.Repeat("a", 32) + "/test"},
		} {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(tc.method, tc.path, nil)
			mux.ServeHTTP(w, r)
			if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
				t.Fatalf("%s %s status=%d body=%s", tc.method, tc.path, w.Code, w.Body.String())
			}
		}
	})

	t.Run("refusals_map_to_documented_codes", func(t *testing.T) {
		cases := []struct {
			err  error
			code int
			word string
		}{
			{ErrBackupForbidden, http.StatusForbidden, "forbidden"},
			{ErrBackupBusy, http.StatusTooManyRequests, "backup_busy"},
			{ErrBackupCursor, http.StatusBadRequest, "cursor_invalid"},
			{ErrBackupNoService, http.StatusServiceUnavailable, "recovering"},
		}
		for _, tc := range cases {
			svc := backupFakeService{backups: fakeBackupService{err: tc.err}}
			mux := http.NewServeMux()
			New(mux, svc)
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/system/backups", nil)
			mux.ServeHTTP(w, r)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), `"code":"`+tc.word+`"`) {
				t.Fatalf("err=%v status=%d body=%s, want %d %s", tc.err, w.Code, w.Body.String(), tc.code, tc.word)
			}
		}
	})

	t.Run("test_returns_the_admitted_job_for_the_named_copy", func(t *testing.T) {
		var seen string
		svc := backupFakeService{backups: fakeBackupService{
			job:        jobs.Job{ID: 11, Kind: "backup.test", Class: "required", Lane: "interactive", State: "queued", MaxAttempts: 3, Revision: 1},
			seenTestID: &seen,
		}}
		mux := http.NewServeMux()
		New(mux, svc)
		id := strings.Repeat("a", 32)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/system/backups/"+id+"/test", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var job Job
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.ID != 11 || job.Kind != "backup.test" || job.Class != "required" {
			t.Fatalf("job = %+v", job)
		}
		if seen != id {
			t.Fatalf("service saw id %q, want %q", seen, id)
		}
	})

	t.Run("test_refusals_map_to_documented_codes", func(t *testing.T) {
		cases := []struct {
			err  error
			code int
			word string
		}{
			{ErrBackupTestNotFound, http.StatusNotFound, "backup_not_found"},
			{ErrBackupTestRefused, http.StatusUnprocessableEntity, "backup_test_refused"},
			{ErrBackupTestConflict, http.StatusConflict, "backup_test_conflict"},
		}
		for _, tc := range cases {
			svc := backupFakeService{backups: fakeBackupService{err: tc.err}}
			mux := http.NewServeMux()
			New(mux, svc)
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/api/v1/system/backups/"+strings.Repeat("a", 32)+"/test", nil)
			mux.ServeHTTP(w, r)
			if w.Code != tc.code || !strings.Contains(w.Body.String(), `"code":"`+tc.word+`"`) {
				t.Fatalf("err=%v status=%d body=%s, want %d %s", tc.err, w.Code, w.Body.String(), tc.code, tc.word)
			}
		}
	})
}
