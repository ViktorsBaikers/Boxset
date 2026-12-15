package server

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// backupsWorld is the signed-in installation with a jobs runtime carrying
// the backup.create handler over this installation's own data directory.
func backupsWorld(t *testing.T) (*installation, string) {
	t.Helper()
	in, cookie := signedIn(t, "")
	dir := filepath.Dir(in.path)
	runtime, err := jobs.New(in.db, jobs.Config{
		Boot:            "boot-backups",
		BackgroundSlots: 1,
		Log:             func(string, ...any) {},
	}, []jobs.Handler{backupCreateHandler(in.db, dir), backupTestHandler(in.db, dir)})
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Stop(context.Background()) })
	b := *in.s.backend.Load()
	b.DataDir = dir
	b.Jobs = runtime
	in.s.Attach(b)
	return in, cookie.Name + "=" + cookie.Value
}

func backupGET(t *testing.T, in *installation, cookieHeader, target string) (api.BackupPage, int) {
	t.Helper()
	w := request(in.h, http.MethodGet, target, "", "Cookie", cookieHeader)
	var page api.BackupPage
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
	}
	return page, w.Code
}

func waitForBackups(t *testing.T, in *installation, cookieHeader string, want int) api.BackupPage {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		page, code := backupGET(t, in, cookieHeader, "/api/v1/system/backups")
		if code != http.StatusOK {
			t.Fatalf("GET backups = %d", code)
		}
		if len(page.Items) >= want {
			return page
		}
		if time.Now().After(deadline) {
			t.Fatalf("backups = %d items after deadline, want %d", len(page.Items), want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestOpsManualBackup(t *testing.T) {
	t.Run("post_admits_one_job_and_publishes_a_validated_copy", func(t *testing.T) {
		in, cookie := backupsWorld(t)

		// An unaccepted POST cannot fabricate a copy: the list stays empty
		// until a job publishes one.
		page, code := backupGET(t, in, cookie, "/api/v1/system/backups")
		if code != http.StatusOK || len(page.Items) != 0 {
			t.Fatalf("initial GET = %d items=%d", code, len(page.Items))
		}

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

		page = waitForBackups(t, in, cookie, 1)
		got := page.Items[0]
		if got.Class != "manual" || got.State != "ready" || got.Validation != "valid" {
			t.Fatalf("published copy = %+v, want manual/ready/valid", got)
		}
		if !got.DatabaseIncluded || got.MediaIncluded || got.KeyIncluded {
			t.Fatalf("contents = %+v, want database only", got)
		}
		if got.KeyState != "unknown" || got.RestoreTest != "never" {
			t.Fatalf("key/restore truth = %+v, want unknown/never (validation is not a restore test)", got)
		}
		if got.SHA256 == "" || got.SizeBytes == "" || got.SchemaVersion == "" {
			t.Fatalf("published copy missing digest/size/schema: %+v", got)
		}
	})

	t.Run("unauthenticated_and_bad_cursor_are_refused", func(t *testing.T) {
		in, cookie := backupsWorld(t)
		if _, code := backupGET(t, in, "", "/api/v1/system/backups"); code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET = %d, want 401", code)
		}
		if _, code := backupGET(t, in, cookie, "/api/v1/system/backups?cursor=..%2Fboxset.db"); code != http.StatusBadRequest {
			t.Fatalf("path cursor GET = %d, want 400", code)
		}
		w := request(in.h, http.MethodPost, "/api/v1/system/backups", "")
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("anonymous POST = %d, want 401", w.Code)
		}
	})
}

func TestOpsScheduledBackupPublishesScheduledClass(t *testing.T) {
	in, cookie := backupsWorld(t)
	handler := backupCreateHandler(in.db, filepath.Dir(in.path))

	// A schedule occurrence carries the schedule param; its copy publishes
	// under the scheduled class, never as a manual copy.
	out := handler.Run(t.Context(), &jobs.Attempt{Params: map[string]string{"schedule": backupCreateKind}})
	if out.Result != jobs.Succeeded {
		t.Fatalf("scheduled run = %+v, want succeeded", out)
	}
	page, code := backupGET(t, in, cookie, "/api/v1/system/backups?class=scheduled")
	if code != http.StatusOK || len(page.Items) != 1 {
		t.Fatalf("scheduled list = %d items=%d", code, len(page.Items))
	}
	if page.Items[0].Class != "scheduled" || page.Items[0].State != "ready" {
		t.Fatalf("scheduled copy = %+v, want scheduled/ready", page.Items[0])
	}
	manual, code := backupGET(t, in, cookie, "/api/v1/system/backups?class=manual")
	if code != http.StatusOK || len(manual.Items) != 0 {
		t.Fatalf("manual list = %d items=%d, want the scheduled copy absent", code, len(manual.Items))
	}

	// An on-demand attempt without the schedule param stays manual.
	out = handler.Run(t.Context(), &jobs.Attempt{})
	if out.Result != jobs.Succeeded || out.Params["backup"] == page.Items[0].ID {
		t.Fatalf("manual run = %+v, want a distinct succeeded copy", out)
	}
}
