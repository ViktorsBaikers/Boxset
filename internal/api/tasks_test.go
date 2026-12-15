package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

type fakeTaskService struct {
	items []TaskKind
	job   Job
	err   error
}

func (f fakeTaskService) ListTaskKinds(context.Context) ([]TaskKind, error) {
	return f.items, f.err
}
func (f fakeTaskService) RunTask(_ context.Context, kind string) (Job, error) {
	if f.err != nil {
		return Job{}, f.err
	}
	job := f.job
	job.Kind = kind
	return job, nil
}

type taskFakeService struct {
	fakeService
	tasks TaskService
}

func (f taskFakeService) ListTaskKinds(ctx context.Context) ([]TaskKind, error) {
	return f.tasks.ListTaskKinds(ctx)
}
func (f taskFakeService) RunTask(ctx context.Context, kind string) (Job, error) {
	return f.tasks.RunTask(ctx, kind)
}

func taskMux(svc Service) *http.ServeMux {
	mux := http.NewServeMux()
	New(mux, svc)
	return mux
}

func taskServe(h http.Handler, method, path, body string, rights []string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, Prefix+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if rights != nil {
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: rights}))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestTaskKindsWire(t *testing.T) {
	due := time.Unix(1_800_000_000, 0).UTC()
	local := "04:00"
	zone := "UTC"
	svc := taskFakeService{tasks: fakeTaskService{
		items: []TaskKind{{
			Kind: "jobs.prune", Class: "optional", Lane: "background", RunNow: true, MaxAttempts: 3,
			Schedule: &TaskSchedule{Name: "jobs.prune", Rule: "daily", LocalTime: &local, Zone: &zone, NextDueAt: due, Revision: 2},
		}},
		job: Job{ID: 7, Kind: "jobs.prune", Class: "optional", Lane: "interactive", State: "queued", MaxAttempts: 3, DueAt: due, CreatedAt: due, UpdatedAt: due, Revision: 1},
	}}
	mux := taskMux(svc)

	w := taskServe(mux, http.MethodGet, "/system/tasks", "", []string{auth.RightStatusRead})
	if w.Code != http.StatusOK {
		t.Fatalf("GET tasks = %d %s", w.Code, w.Body.String())
	}
	var list TaskList
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 || list.Items[0].Kind != "jobs.prune" || list.Items[0].Schedule == nil ||
		!list.Items[0].Schedule.NextDueAt.Equal(due) || list.Items[0].LastJob != nil {
		t.Fatalf("list = %+v, want one prune kind with schedule and no last job", list)
	}

	w = taskServe(mux, http.MethodPost, "/system/tasks/run", `{"kind":"jobs.prune"}`, []string{auth.RightProvidersManage})
	if w.Code != http.StatusAccepted {
		t.Fatalf("POST run = %d %s, want 202", w.Code, w.Body.String())
	}
	var job Job
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil || job.ID != 7 || job.State != "queued" {
		t.Fatalf("job = %+v err=%v, want queued job 7", job, err)
	}

	if w := taskServe(mux, http.MethodGet, "/system/tasks", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no principal GET = %d, want 401", w.Code)
	}
	if w := taskServe(mux, http.MethodPost, "/system/tasks/run", `{"kind":"jobs.prune"}`, []string{auth.RightStatusRead}); w.Code != http.StatusForbidden {
		t.Fatalf("read-only POST = %d, want 403", w.Code)
	}

	bare := taskMux(fakeService{})
	if w := taskServe(bare, http.MethodGet, "/system/tasks", "", []string{auth.RightStatusRead}); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("no task service GET = %d, want 503", w.Code)
	}

	refusing := taskMux(taskFakeService{tasks: fakeTaskService{err: ErrTaskNotRunnable}})
	if w := taskServe(refusing, http.MethodPost, "/system/tasks/run", `{"kind":"test.scheduled"}`, []string{auth.RightProvidersManage}); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("not runnable POST = %d, want 422", w.Code)
	}
}
