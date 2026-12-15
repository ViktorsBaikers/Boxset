package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func tasksWorld(t *testing.T, makeHandlers func(*store.DB) []jobs.Handler) (*installation, string) {
	t.Helper()
	in, cookie := signedIn(t, "")
	rt, err := jobs.New(in.db, jobs.Config{
		Now:   time.Now,
		After: func(d time.Duration) <-chan time.Time { return time.After(d / 300) },
		Boot:  "tasks-test-boot",
		Log:   func(string, ...any) {},
	}, makeHandlers(in.db))
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rt.Stop(context.Background()) })
	b := *in.s.backend.Load()
	b.Jobs = rt
	in.s.Attach(b)
	return in, cookie.Name + "=" + cookie.Value
}

func taskRequest(t *testing.T, in *installation, cookieHeader, method, body string) (api.TaskList, api.Job, int) {
	t.Helper()
	path := "/api/v1/system/tasks"
	if method == http.MethodPost {
		path += "/run"
	}
	w := request(in.h, method, path, body, "Cookie", cookieHeader)
	var list api.TaskList
	var job api.Job
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
			t.Fatal(err)
		}
	}
	if w.Code == http.StatusAccepted {
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
	}
	return list, job, w.Code
}

func waitTaskState(t *testing.T, in *installation, cookie, kind, state string) api.TaskKind {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		list, _, code := taskRequest(t, in, cookie, http.MethodGet, "")
		if code != http.StatusOK {
			t.Fatalf("GET tasks = %d", code)
		}
		for _, item := range list.Items {
			if item.Kind == kind && item.LastJob != nil && item.LastJob.State == state {
				return item
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("kind %s never reached state %s", kind, state)
	return api.TaskKind{}
}

func TestOpsTasks(t *testing.T) {
	t.Run("run_once", func(t *testing.T) {
		var effects atomic.Int64
		release := make(chan struct{})
		in, cookie := tasksWorld(t, func(*store.DB) []jobs.Handler {
			return []jobs.Handler{
				{
					Kind: "test.work", Class: jobs.ClassOptional, Lane: jobs.LaneBackground,
					RunNow: true, MaxAttempts: 1, Deadline: time.Minute,
					Run: func(ctx context.Context, _ *jobs.Attempt) jobs.Outcome {
						<-release
						effects.Add(1)
						return jobs.Outcome{Result: jobs.Succeeded, Reason: "test_done"}
					},
				},
				{
					Kind: "test.scheduled", Class: jobs.ClassOptional, Lane: jobs.LaneBackground,
					RunNow: false, MaxAttempts: 1, Deadline: time.Minute,
					Run: func(context.Context, *jobs.Attempt) jobs.Outcome { return jobs.Outcome{Result: jobs.Succeeded} },
				},
			}
		})

		if _, _, code := taskRequest(t, in, "", http.MethodGet, ""); code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET = %d, want 401", code)
		}
		if _, _, code := taskRequest(t, in, "", http.MethodPost, `{"kind":"test.work"}`); code != http.StatusUnauthorized {
			t.Fatalf("anonymous POST = %d, want 401", code)
		}

		list, _, code := taskRequest(t, in, cookie, http.MethodGet, "")
		if code != http.StatusOK {
			t.Fatalf("GET tasks = %d, want 200", code)
		}
		var work *api.TaskKind
		for i := range list.Items {
			if list.Items[i].Kind == "test.work" {
				work = &list.Items[i]
			}
		}
		if work == nil || !work.RunNow || work.Schedule != nil || work.LastJob != nil {
			t.Fatalf("initial test.work = %+v, want runnable with no schedule and no job", work)
		}

		_, job, code := taskRequest(t, in, cookie, http.MethodPost, `{"kind":"test.work"}`)
		if code != http.StatusAccepted || job.ID < 1 || job.State != "queued" {
			t.Fatalf("POST run = %d %+v, want 202 queued job", code, job)
		}
		// Same open run answers with the same row: one effect, not two.
		_, dup, code := taskRequest(t, in, cookie, http.MethodPost, `{"kind":"test.work"}`)
		if code != http.StatusAccepted || dup.ID != job.ID {
			t.Fatalf("duplicate POST = %d %+v, want same job %d", code, dup, job.ID)
		}
		if _, _, code := taskRequest(t, in, cookie, http.MethodPost, `{"kind":"test.scheduled"}`); code != http.StatusUnprocessableEntity {
			t.Fatalf("scheduled-only POST = %d, want 422", code)
		}
		if _, _, code := taskRequest(t, in, cookie, http.MethodPost, `{"kind":"test.unknown"}`); code != http.StatusUnprocessableEntity {
			t.Fatalf("unknown POST = %d, want 422", code)
		}

		close(release)
		done := waitTaskState(t, in, cookie, "test.work", "succeeded")
		if done.LastJob == nil || done.LastJob.ID != job.ID || done.LastJob.ReasonCode != "test_done" {
			t.Fatalf("last job = %+v, want succeeded test_done on job %d", done.LastJob, job.ID)
		}
		if got := effects.Load(); got != 1 {
			t.Fatalf("handler effects = %d, want exactly 1", got)
		}
	})

	t.Run("history_retained", func(t *testing.T) {
		in, cookie := tasksWorld(t, func(db *store.DB) []jobs.Handler {
			return []jobs.Handler{
				{
					Kind: "test.work", Class: jobs.ClassOptional, Lane: jobs.LaneBackground,
					RunNow: true, MaxAttempts: 1, Deadline: time.Minute,
					Run: func(context.Context, *jobs.Attempt) jobs.Outcome { return jobs.Outcome{Result: jobs.Succeeded} },
				},
				jobs.PruneHandler(db),
			}
		})

		old := time.Now().Add(-30 * 24 * time.Hour).Unix()
		recent := time.Now().Unix()
		seed := func(class, state, reason string, at int64, dedupe string) {
			t.Helper()
			err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `INSERT INTO job
					(kind, class, lane, dedupe_key, concurrency_key, params, state, reason_code, attempts, max_attempts, due_at, created_at, updated_at, revision)
					VALUES ('test.work', ?, 'background', ?, 'test.work', '{}', ?, ?, 1, 1, ?, ?, ?, 1)`,
					class, dedupe, state, reason, at, at, at)
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		seed("required", "failed", "boom", old, "hist-required")
		seed("optional", "succeeded", "done", old, "hist-old-optional")
		seed("optional", "review", "needs_review", old, "hist-review")
		seed("optional", "succeeded", "done", recent, "hist-recent")
		nextDue := time.Now().Add(time.Hour).Unix()
		if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO schedule (name, kind, rule, local_time, zone, next_due_at, revision)
				VALUES ('test.work', 'test.work', 'daily', '04:00', 'UTC', ?, 2)`, nextDue)
			return err
		}); err != nil {
			t.Fatal(err)
		}

		// One real prune run through the same admission the tasks surface uses.
		if _, _, code := taskRequest(t, in, cookie, http.MethodPost, `{"kind":"jobs.prune"}`); code != http.StatusAccepted {
			t.Fatalf("POST prune = %d, want 202", code)
		}
		waitTaskState(t, in, cookie, jobs.KindJobsPrune, "succeeded")

		count := func(dedupe string) int {
			t.Helper()
			var n int
			err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM job WHERE dedupe_key = ?`, dedupe).Scan(&n)
			})
			if err != nil {
				t.Fatal(err)
			}
			return n
		}
		if count("hist-required") != 1 || count("hist-review") != 1 || count("hist-recent") != 1 {
			t.Fatal("required/review/recent history was pruned, want all retained")
		}
		if count("hist-old-optional") != 0 {
			t.Fatal("old terminal optional row survived prune, want pruned")
		}

		item := waitTaskState(t, in, cookie, "test.work", "succeeded")
		if item.Schedule == nil || item.Schedule.NextDueAt.Unix() != nextDue || item.Schedule.Revision != 2 {
			t.Fatalf("schedule = %+v, want seeded next due %d revision 2", item.Schedule, nextDue)
		}
		if item.LastJob == nil || item.LastJob.ReasonCode != "done" || item.LastJob.CreatedAt.Unix() != recent {
			t.Fatalf("last job = %+v, want newest succeeded row", item.LastJob)
		}
	})
}
