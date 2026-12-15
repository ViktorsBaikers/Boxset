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

type fakeLogService struct {
	page   LogPage
	err    error
	filter LogFilter
}

func (f *fakeLogService) ReadLogs(_ context.Context, filter LogFilter) (LogPage, error) {
	f.filter = filter
	return f.page, f.err
}

type logFakeService struct {
	fakeService
	logs *fakeLogService
}

func (f logFakeService) ReadLogs(ctx context.Context, filter LogFilter) (LogPage, error) {
	return f.logs.ReadLogs(ctx, filter)
}

func TestLogsRead(t *testing.T) {
	t.Run("page", func(t *testing.T) {
		fake := &fakeLogService{page: LogPage{
			Boot: "0123abcd", Watermark: 2,
			Entries: []LogEntry{
				{Seq: 1, Time: time.Unix(0, 0).UTC(), Level: "info", Message: "one"},
				{Seq: 2, Time: time.Unix(1, 0).UTC(), Level: "error", Message: "two", Attrs: map[string]string{"reason": "boom"}},
			},
		}}
		mux := http.NewServeMux()
		New(mux, logFakeService{logs: fake})
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/system/logs?level=warn&q=bo&limit=5", nil)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
		}
		var page LogPage
		if err := json.NewDecoder(w.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		if page.Watermark != 2 || len(page.Entries) != 2 || page.Entries[1].Message != "two" {
			t.Fatalf("page = %+v", page)
		}
		if fake.filter.MinLevel != "warn" || fake.filter.Query != "bo" || fake.filter.Limit != 5 {
			t.Fatalf("filter = %+v, want the query filter server-side", fake.filter)
		}
	})

	t.Run("no_service_recovering", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, fakeService{})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/logs", nil))
		if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"code":"recovering"`) {
			t.Fatalf("status=%d body=%s, want 503 recovering, never an empty page", w.Code, w.Body.String())
		}
	})

	t.Run("forbidden", func(t *testing.T) {
		mux := http.NewServeMux()
		New(mux, logFakeService{logs: &fakeLogService{err: ErrLogForbidden}})
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/system/logs", nil))
		if w.Code != http.StatusForbidden {
			t.Fatalf("status=%d body=%s, want 403", w.Code, w.Body.String())
		}
	})
}
