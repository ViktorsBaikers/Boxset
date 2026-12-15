package server

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

func backupTestPost(t *testing.T, in *installation, cookieHeader, target string) (api.Job, int) {
	t.Helper()
	w := request(in.h, http.MethodPost, target, "", "Cookie", cookieHeader)
	var job api.Job
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil {
			t.Fatal(err)
		}
	}
	return job, w.Code
}

func waitForRestoreState(t *testing.T, in *installation, cookieHeader, id, want string) api.BackupRecord {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		page, code := backupGET(t, in, cookieHeader, "/api/v1/system/backups")
		if code != http.StatusOK {
			t.Fatalf("GET backups = %d", code)
		}
		for _, item := range page.Items {
			if item.ID == id && item.RestoreTest == want {
				return item
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("restore test of %s never read %q", id, want)
	return api.BackupRecord{}
}

// TestOpsBackupRestoreTest runs one actual isolated Restore/Resume of a
// published copy in a temporary fixture and proves the digest-bound
// receipt, the one pin release and the absence of live effects.
func TestOpsBackupRestoreTest(t *testing.T) {
	in, cookie := backupsWorld(t)
	dir := filepath.Dir(in.path)
	layout := install.Layout{Dir: dir}

	w := request(in.h, http.MethodPost, "/api/v1/system/backups", "", "Cookie", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("POST backup = %d %s", w.Code, w.Body.String())
	}
	page := waitForBackups(t, in, cookie, 1)
	record := page.Items[0]
	if record.RestoreTest != "never" {
		t.Fatalf("fresh copy restore test = %q, want never (validation is not a test)", record.RestoreTest)
	}
	liveBefore, err := install.ReadAuthority(t.Context(), in.path)
	if err != nil {
		t.Fatal(err)
	}

	// Two posts back to back admit one job: the replay answers the open row.
	first, code := backupTestPost(t, in, cookie, "/api/v1/system/backups/"+record.ID+"/test")
	if code != http.StatusOK || first.Kind != backupTestKind || first.Class != "required" {
		t.Fatalf("POST test = %d job=%+v", code, first)
	}
	second, code := backupTestPost(t, in, cookie, "/api/v1/system/backups/"+record.ID+"/test")
	if code != http.StatusOK || second.ID != first.ID {
		t.Fatalf("replay POST = %d job=%+v, want the open job %d", code, second, first.ID)
	}

	got := waitForRestoreState(t, in, cookie, record.ID, install.BackupTestPassed)
	if got.RestoreTestedAt == nil {
		t.Fatalf("passed copy carries no tested-at: %+v", got)
	}
	if got.SHA256 != record.SHA256 {
		t.Fatalf("tested copy digest changed: %q != %q", got.SHA256, record.SHA256)
	}
	// The pin was released exactly once by the completing handler.
	if _, err := os.Lstat(install.BackupTestPinPath(layout, record.ID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("pin after completion err = %v, want released", err)
	}
	status := install.ReadBackupTestStatus(layout, record.ID, record.SHA256, recordSchemaVersion(t, got))
	if status.State != install.BackupTestPassed {
		t.Fatalf("receipt status = %+v, want passed bound to the copy", status)
	}
	// No live effects: no journal beside the live database, authority intact.
	if _, err := os.Lstat(layout.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("live journal err = %v, want none (isolated fixture only)", err)
	}
	liveAfter, err := install.ReadAuthority(t.Context(), in.path)
	if err != nil {
		t.Fatal(err)
	}
	if liveAfter.InstallID != liveBefore.InstallID || liveAfter.Epoch != liveBefore.Epoch {
		t.Fatalf("live authority moved: %+v -> %+v", liveBefore, liveAfter)
	}

	// Changed copy bytes invalidate the receipt at read time: never again.
	w = request(in.h, http.MethodPost, "/api/v1/system/backups", "", "Cookie", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("POST second backup = %d", w.Code)
	}
	page = waitForBackups(t, in, cookie, 2)
	var other api.BackupRecord
	for _, item := range page.Items {
		if item.ID != record.ID {
			other = item
		}
	}
	body, err := os.ReadFile(filepath.Join(dir, "backups", other.ID+".db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "backups", record.ID+".db"), body, 0o600); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		page, _ = backupGET(t, in, cookie, "/api/v1/system/backups")
		var found *api.BackupRecord
		for i := range page.Items {
			if page.Items[i].ID == record.ID {
				found = &page.Items[i]
			}
		}
		if found != nil && found.RestoreTest == install.BackupTestNever {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("digest-changed copy still reads %+v, want never", found)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func recordSchemaVersion(t *testing.T, record api.BackupRecord) int64 {
	t.Helper()
	version, err := strconv.ParseInt(record.SchemaVersion, 10, 64)
	if err != nil {
		t.Fatalf("schema version %q: %v", record.SchemaVersion, err)
	}
	return version
}

func TestOpsBackupRestoreTestRefusals(t *testing.T) {
	in, cookie := backupsWorld(t)
	dir := filepath.Dir(in.path)

	// Unknown copy: 404, nothing admitted.
	if _, code := backupTestPost(t, in, cookie, "/api/v1/system/backups/"+strings.Repeat("0", 32)+"/test"); code != http.StatusNotFound {
		t.Fatalf("unknown copy POST = %d, want 404", code)
	}
	// Anonymous: 401 before any admission.
	w := request(in.h, http.MethodPost, "/api/v1/system/backups/"+strings.Repeat("0", 32)+"/test", "")
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous POST = %d, want 401", w.Code)
	}

	// A corrupted copy refuses admission instead of running a test.
	w = request(in.h, http.MethodPost, "/api/v1/system/backups", "", "Cookie", cookie)
	if w.Code != http.StatusOK {
		t.Fatalf("POST backup = %d", w.Code)
	}
	page := waitForBackups(t, in, cookie, 1)
	path := filepath.Join(dir, "backups", page.Items[0].ID+".db")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 4096)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, code := backupTestPost(t, in, cookie, "/api/v1/system/backups/"+page.Items[0].ID+"/test"); code != http.StatusUnprocessableEntity {
		t.Fatalf("corrupt copy POST = %d, want 422", code)
	}

	// A handler attempt without the admitted pin never runs unpinned.
	handler := backupTestHandler(in.db, dir)
	out := handler.Run(context.Background(), &jobs.Attempt{
		JobID:  99,
		Params: map[string]string{"backup": page.Items[0].ID, "sha256": strings.Repeat("a", 64), "pin": strings.Repeat("b", 64)},
	})
	if out.Result != jobs.Failed || out.Reason != "backup_test_pin_missing" {
		t.Fatalf("unpinned attempt = %+v, want failed backup_test_pin_missing", out)
	}
}
