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

type fakeScopeService struct {
	fakeService
	job    jobs.Job
	err    error
	got    RecoveryScopeChoice
	called bool
}

func (f *fakeScopeService) ChooseRecoveryScope(_ context.Context, choice RecoveryScopeChoice) (jobs.Job, error) {
	f.called = true
	f.got = choice
	return f.job, f.err
}

func scopeChoiceBody() string {
	return `{"requestId":"0123456789abcdef0123456789abcdef","restoreEpoch":"2","checkedAt":1767225600,"checkedIds":[7]}`
}

func TestChooseRecoveryScopeOperation(t *testing.T) {
	t.Run("accepted_answers_legacy_job_202", func(t *testing.T) {
		svc := &fakeScopeService{job: jobs.Job{ID: 41, Kind: "recovery.scope", Class: "required", Lane: "background", State: "queued", MaxAttempts: 1, Revision: 1}}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/system/recovery/scope", strings.NewReader(scopeChoiceBody()))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusAccepted {
			t.Fatalf("status=%d body=%s, want 202", w.Code, w.Body.String())
		}
		var got Job
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.ID != 41 || got.Kind != "recovery.scope" || got.State != "queued" {
			t.Fatalf("job = %+v, want the admitted legacy job", got)
		}
		if !svc.called || svc.got.RestoreEpoch != "2" || len(svc.got.CheckedIDs) != 1 || svc.got.CheckedIDs[0] != 7 {
			t.Fatalf("choice forwarded = %+v called=%v", svc.got, svc.called)
		}
	})

	t.Run("refusals_map_to_named_problems", func(t *testing.T) {
		cases := map[error]struct {
			code int
			word string
		}{
			ErrRecoveryScopeStale:     {http.StatusConflict, "horizon_stale"},
			ErrRecoveryScopeChanged:   {http.StatusConflict, "scope_changed"},
			ErrRecoveryScopeUnchecked: {http.StatusUnprocessableEntity, "scope_unchecked"},
			ErrRecoveryScopeForbidden: {http.StatusForbidden, "forbidden"},
			ErrRecoveryScopeBusy:      {http.StatusTooManyRequests, "recovery_scope_busy"},
			ErrRecoveryScopeNoService: {http.StatusServiceUnavailable, "recovering"},
		}
		for err, want := range cases {
			svc := &fakeScopeService{err: err}
			mux := http.NewServeMux()
			New(mux, svc)
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, "/api/v1/system/recovery/scope", strings.NewReader(scopeChoiceBody()))
			req.Header.Set("Content-Type", "application/json")
			mux.ServeHTTP(w, req)
			if w.Code != want.code || !strings.Contains(w.Body.String(), `"code":"`+want.word+`"`) {
				t.Fatalf("err %v: status=%d body=%s, want %d %s", err, w.Code, w.Body.String(), want.code, want.word)
			}
		}
	})

	t.Run("empty_checked_set_refused_before_service", func(t *testing.T) {
		svc := &fakeScopeService{}
		mux := http.NewServeMux()
		New(mux, svc)
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/system/recovery/scope",
			strings.NewReader(`{"requestId":"0123456789abcdef0123456789abcdef","restoreEpoch":"1","checkedAt":1767225600,"checkedIds":[]}`))
		req.Header.Set("Content-Type", "application/json")
		mux.ServeHTTP(w, req)
		if w.Code != http.StatusUnprocessableEntity || svc.called {
			t.Fatalf("status=%d called=%v body=%s, want 422 without service call", w.Code, svc.called, w.Body.String())
		}
	})
}
