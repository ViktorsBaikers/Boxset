package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

func backupScheduleRequest(t *testing.T, in *installation, cookieHeader, method, body string) (api.BackupScheduleSettings, int) {
	t.Helper()
	w := request(in.h, method, "/api/v1/system/backup-schedule", body, "Cookie", cookieHeader)
	var got api.BackupScheduleSettings
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
	}
	return got, w.Code
}

func setBackupScheduleDue(t *testing.T, in *installation, due int64) {
	t.Helper()
	err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE schedule SET next_due_at = ? WHERE name = ?`, due, jobs.BackupScheduleName)
		return err
	})
	if err != nil {
		t.Fatalf("set backup schedule due: %v", err)
	}
}

func TestOpsBackupSchedule(t *testing.T) {
	t.Run("save_get_and_conflict_over_the_persisted_schedule", func(t *testing.T) {
		in, cookie := backupsWorld(t)

		got, code := backupScheduleRequest(t, in, cookie, http.MethodGet, "")
		if code != http.StatusOK || got.State != "unconfigured" || got.Revision != 0 || got.Enabled {
			t.Fatalf("initial GET = %d %+v, want unconfigured revision 0", code, got)
		}

		saved, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":3600}`)
		if code != http.StatusOK {
			t.Fatalf("PUT interval = %d, want 200", code)
		}
		if saved.Revision != 1 || !saved.Enabled || saved.State != "enabled" || saved.Rule != "interval" ||
			saved.IntervalSeconds == nil || *saved.IntervalSeconds != 3600 || saved.NextDueAt == nil {
			t.Fatalf("saved = %+v, want enabled interval revision 1 with a next due", saved)
		}
		if until := time.Until(*saved.NextDueAt); until < 59*time.Minute || until > time.Hour {
			t.Fatalf("next due in %s, want about one hour", until)
		}

		// A stale expected revision conflicts and writes nothing.
		if _, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":60}`); code != http.StatusConflict {
			t.Fatalf("stale PUT = %d, want 409", code)
		}
		again, code := backupScheduleRequest(t, in, cookie, http.MethodGet, "")
		if code != http.StatusOK || again.Revision != 1 || again.IntervalSeconds == nil || *again.IntervalSeconds != 3600 {
			t.Fatalf("after conflict GET = %d %+v, want the untouched revision 1", code, again)
		}

		// A mixed union and an unloadable zone refuse before any write.
		if _, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":1,"enabled":true,"rule":"daily","intervalSeconds":3600,"localTime":"04:00","zone":"UTC"}`); code != http.StatusUnprocessableEntity {
			t.Fatalf("mixed PUT = %d, want 422", code)
		}
		if _, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":1,"enabled":true,"rule":"daily","localTime":"04:00","zone":"Mars/Olympus"}`); code != http.StatusUnprocessableEntity {
			t.Fatalf("bad-zone PUT = %d, want 422", code)
		}

		// Disabling preserves the saved rule and revision increments once.
		disabled, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":1,"enabled":false,"rule":"interval","intervalSeconds":3600}`)
		if code != http.StatusOK || disabled.State != "disabled" || disabled.Enabled || disabled.NextDueAt != nil ||
			disabled.Rule != "interval" || disabled.Revision != 2 {
			t.Fatalf("disabled save = %d %+v, want disabled revision 2 with rule preserved", code, disabled)
		}
	})

	t.Run("anonymous_save_and_read_are_refused", func(t *testing.T) {
		in, _ := backupsWorld(t)
		if _, code := backupScheduleRequest(t, in, "", http.MethodGet, ""); code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET = %d, want 401", code)
		}
		if _, code := backupScheduleRequest(t, in, "", http.MethodPut,
			`{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":3600}`); code != http.StatusUnauthorized {
			t.Fatalf("anonymous PUT = %d, want 401", code)
		}
	})

	t.Run("due_schedule_runs_the_real_backup_create_and_disable_stops_the_next", func(t *testing.T) {
		in, cookie := backupsWorld(t)
		dir := backupDataDir(t, in)
		// The sweeper's fallback period is 30s of runtime time; scale the
		// runtime clock so the test observes sweeps without slowing the suite.
		scaled := func(d time.Duration) <-chan time.Time { return time.After(d / 300) }
		startRuntime := func(boot string) *jobs.Runtime {
			rt, err := jobs.New(in.db, jobs.Config{
				Now: time.Now, After: scaled, Boot: boot,
				Log: func(string, ...any) {},
			}, []jobs.Handler{backupCreateHandler(in.db, dir)})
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
			return rt
		}
		if err := in.s.backend.Load().Jobs.Stop(context.Background()); err != nil {
			t.Fatalf("stop world runtime: %v", err)
		}
		first := startRuntime("first-test-boot")

		if _, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":60}`); code != http.StatusOK {
			t.Fatalf("PUT enabled = %d, want 200", code)
		}
		setBackupScheduleDue(t, in, time.Now().Add(-time.Minute).Unix())
		first.Wake()

		page := waitForBackups(t, in, cookie, 1)
		if got := page.Items[0]; got.State != "ready" || got.Validation != "valid" || !got.DatabaseIncluded {
			t.Fatalf("scheduled copy = %+v, want a real validated database copy", got)
		}

		// Restart-shaped proof: a fresh runtime over the same store, the
		// schedule row still persisted, fires the next occurrence once.
		if err := first.Stop(context.Background()); err != nil {
			t.Fatalf("stop first runtime: %v", err)
		}
		fresh := startRuntime("restart-test-boot")

		setBackupScheduleDue(t, in, time.Now().Add(-time.Minute).Unix())
		fresh.Wake()
		page = waitForBackups(t, in, cookie, 2)
		if len(page.Items) != 2 {
			t.Fatalf("copies after restart = %d, want 2", len(page.Items))
		}

		// Disable: the parked row must not produce a third copy.
		current, code := backupScheduleRequest(t, in, cookie, http.MethodGet, "")
		if code != http.StatusOK {
			t.Fatalf("GET after restart fires = %d", code)
		}
		body, err := json.Marshal(map[string]any{
			"expectedRevision": current.Revision, "enabled": false,
			"rule": "interval", "intervalSeconds": 60,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, code := backupScheduleRequest(t, in, cookie, http.MethodPut, string(body)); code != http.StatusOK {
			t.Fatalf("PUT disable = %d, want 200", code)
		}
		fresh.Wake()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			page, _ = backupGET(t, in, cookie, "/api/v1/system/backups")
			if len(page.Items) != 2 {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if len(page.Items) != 2 {
			t.Fatalf("copies after disable = %d, want still 2", len(page.Items))
		}
	})
}

func backupDataDir(t *testing.T, in *installation) string {
	t.Helper()
	b := in.s.backend.Load()
	if b == nil || b.DataDir == "" {
		t.Fatal("backend without a data directory")
	}
	return b.DataDir
}
