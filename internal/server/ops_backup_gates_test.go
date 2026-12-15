//go:build e2e

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// TestOpsScheduledBackups proves the three cohorts against the real handlers
// over one signed-in installation: a manual POST admits one backup.create job
// and publishes a validated database-only copy, a persisted schedule fires
// the same work under the scheduled class, and scheduled retention keeps the
// newest unprotected copy, preserves a pinned copy and every manual copy,
// then removes the pinned copy only after its holder releases it.
func TestOpsScheduledBackups(t *testing.T) {
	t.Run("manual_cohort_publishes_a_validated_copy", func(t *testing.T) {
		in, cookie := backupsWorld(t)
		w := request(in.h, http.MethodPost, "/api/v1/system/backups", "", "Cookie", cookie)
		if w.Code != http.StatusOK {
			t.Fatalf("POST backups = %d %s", w.Code, w.Body.String())
		}
		var job api.Job
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
		if job.Kind != backupCreateKind || job.Class != "required" {
			t.Fatalf("admitted job = %+v", job)
		}
		page := waitForBackups(t, in, cookie, 1)
		got := page.Items[0]
		if got.Class != "manual" || got.State != "ready" || got.Validation != "valid" || got.RestoreTest != "never" {
			t.Fatalf("manual copy = %+v, want manual/ready/valid with restore never", got)
		}
	})

	t.Run("schedule_cohort_fires_the_real_backup_create", func(t *testing.T) {
		in, cookie := backupsWorld(t)
		dir := backupDataDir(t, in)
		scaled := func(d time.Duration) <-chan time.Time { return time.After(d / 300) }
		if err := in.s.backend.Load().Jobs.Stop(context.Background()); err != nil {
			t.Fatalf("stop world runtime: %v", err)
		}
		rt, err := jobs.New(in.db, jobs.Config{
			Now: time.Now, After: scaled, Boot: "ops-gate-boot",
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

		if _, code := backupScheduleRequest(t, in, cookie, http.MethodPut,
			`{"expectedRevision":0,"enabled":true,"rule":"interval","intervalSeconds":60}`); code != http.StatusOK {
			t.Fatalf("PUT enabled schedule = %d, want 200", code)
		}
		setBackupScheduleDue(t, in, time.Now().Add(-time.Minute).Unix())
		rt.Wake()
		page := waitForBackups(t, in, cookie, 1)
		// The list is newest-first across classes; the scheduled copy is the
		// one this cohort publishes.
		found := false
		for _, item := range page.Items {
			if item.Class == "scheduled" && item.State == "ready" && item.Validation == "valid" {
				found = true
			}
		}
		if !found {
			t.Fatalf("backups after the due schedule = %+v, want one ready/valid scheduled copy", page.Items)
		}
		scheduled, code := backupGET(t, in, cookie, "/api/v1/system/backups?class=scheduled")
		if code != http.StatusOK || len(scheduled.Items) != 1 {
			t.Fatalf("scheduled list = %d items=%d, want the one fired copy", code, len(scheduled.Items))
		}
	})

	t.Run("retention_cohort_preserves_pinned_and_manual", func(t *testing.T) {
		in, cookie := backupsWorld(t)
		dir := backupDataDir(t, in)
		layout := install.Layout{Dir: dir}
		handler := backupCreateHandler(in.db, dir)
		run := func(params map[string]string) jobs.Outcome {
			out := handler.Run(t.Context(), &jobs.Attempt{Params: params})
			if out.Result != jobs.Succeeded {
				t.Fatalf("backup run params %v = %+v, want succeeded", params, out)
			}
			return out
		}
		base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		var scheduled []jobs.Outcome
		for i := range 3 {
			out := run(map[string]string{"schedule": backupCreateKind})
			when := base.Add(time.Duration(i) * time.Hour)
			if err := os.Chtimes(filepath.Join(layout.Backups(), out.Params["backup"]+".db"), when, when); err != nil {
				t.Fatal(err)
			}
			scheduled = append(scheduled, out) // oldest first
		}
		manual := run(nil)
		if manual.Params["backup"] == scheduled[2].Params["backup"] {
			t.Fatal("manual run reused a scheduled token")
		}

		// The oldest scheduled copy is held by a restore-test pin: retention
		// must keep the newest instead of consuming its slot.
		pinDigest, created, err := install.AcquireBackupTestPin(layout, install.BackupTestPin{
			Token: scheduled[0].Params["backup"], SHA256: scheduled[0].Params["sha256"],
			PrincipalRef: "ops-gate", AcquiredAt: base,
		})
		if err != nil || !created {
			t.Fatalf("acquire pin = digest %q created %v err %v", pinDigest, created, err)
		}
		protected, err := install.PinnedBackupTokens(layout)
		if err != nil {
			t.Fatal(err)
		}
		result, err := install.RetainScheduledBackups(t.Context(), layout, 1, protected)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(result.Kept, []string{scheduled[2].Params["backup"]}) ||
			!slices.Equal(result.Deleted, []string{scheduled[1].Params["backup"]}) ||
			!slices.Contains(result.Preserved, scheduled[0].Params["backup"]) {
			t.Fatalf("retention = %+v, want newest kept, middle deleted, pinned preserved", result)
		}
		for _, survivor := range []string{scheduled[0].Params["backup"], manual.Params["backup"]} {
			if _, err := os.Stat(filepath.Join(layout.Backups(), survivor+".db")); err != nil {
				t.Fatalf("survivor %s missing: %v", survivor, err)
			}
		}

		// After the holder releases, the same retention removes it; the
		// manual copy is never a retention candidate.
		if err := install.ReleaseBackupTestPin(layout, scheduled[0].Params["backup"], pinDigest); err != nil {
			t.Fatal(err)
		}
		protected, err = install.PinnedBackupTokens(layout)
		if err != nil {
			t.Fatal(err)
		}
		result, err = install.RetainScheduledBackups(t.Context(), layout, 1, protected)
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(result.Deleted, scheduled[0].Params["backup"]) {
			t.Fatalf("retention after release = %+v, want the released copy deleted", result)
		}
		if _, err := os.Stat(filepath.Join(layout.Backups(), manual.Params["backup"]+".db")); err != nil {
			t.Fatalf("manual copy missing after retention: %v", err)
		}
		page, code := backupGET(t, in, cookie, "/api/v1/system/backups?class=scheduled")
		if code != http.StatusOK || len(page.Items) != 1 || page.Items[0].ID != scheduled[2].Params["backup"] {
			t.Fatalf("scheduled list after retention = %d %+v, want only the newest scheduled copy", code, page.Items)
		}
	})
}
