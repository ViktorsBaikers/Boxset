package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// rehearseSum is the lowercase hex SHA-256 of a file.
func rehearseSum(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(body)
	return hex.EncodeToString(digest[:])
}

// rehearseAdmin creates one enabled admin in a stopped temp installation.
func rehearseAdmin(t *testing.T, dir string) {
	t.Helper()
	db, err := store.Open(t.Context(), install.Layout{Dir: dir}.DB(), store.Options{
		BeforeMigrate: func(context.Context, store.Pending) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "admin", "synthetic-rehearsal-password", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestOpsHistoricalCLI rehearses an older backup against an explicit
// current inventory in isolation: the current file never changes, the
// dated horizon is durable before the work directory is cleaned up, and
// unknown newer work is retained rather than checked.
func TestOpsHistoricalCLI(t *testing.T) {
	dir := t.TempDir()
	rehearseAdmin(t, dir)
	layout := install.Layout{Dir: dir}
	current := layout.DB()
	older := filepath.Join(dir, "older.db")
	body, err := os.ReadFile(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(older, body, 0o600); err != nil {
		t.Fatal(err)
	}
	currentBefore := rehearseSum(t, current)

	backupAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	inventory := map[string]any{
		"backupTakenAt": backupAt.Format(time.RFC3339),
		"items": []map[string]any{
			{"id": "old", "kind": "download", "firstSeenAt": backupAt.Add(-time.Hour).Format(time.RFC3339), "observedAt": backupAt.Format(time.RFC3339)},
			{"id": "newer", "kind": "download", "firstSeenAt": backupAt.Add(time.Hour).Format(time.RFC3339), "observedAt": backupAt.Add(2 * time.Hour).Format(time.RFC3339)},
			{"id": "gone", "kind": "retired", "firstSeenAt": backupAt.Add(-time.Hour).Format(time.RFC3339), "observedAt": backupAt.Format(time.RFC3339)},
			{"id": "endpoint", "kind": "omitted_endpoint", "firstSeenAt": backupAt.Add(-time.Hour).Format(time.RFC3339), "observedAt": backupAt.Format(time.RFC3339)},
		},
	}
	invPath := filepath.Join(dir, "inventory.json")
	raw, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(invPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	reportPath := filepath.Join(dir, "outer-report.json")
	workDir := filepath.Join(dir, "work")

	runRehearse := func(extra ...string) (string, string, int) {
		t.Helper()
		var outBuf, errBuf bytes.Buffer
		args := append([]string{"rehearse", "--from", older, "--current", current,
			"--inventory", invPath, "--report", reportPath, "--work-dir", workDir}, extra...)
		code := run(args, &outBuf, &errBuf)
		return outBuf.String(), errBuf.String(), code
	}

	stdout, stderr, code := runRehearse()
	if code != 0 {
		t.Fatalf("rehearse code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	if _, err := os.Stat(workDir); !os.IsNotExist(err) {
		t.Fatalf("work dir survived cleanup: %v", err)
	}
	if got := rehearseSum(t, current); got != currentBefore {
		t.Fatal("current file changed during rehearsal")
	}
	if _, err := os.Lstat(layout.Journal()); !os.IsNotExist(err) {
		t.Fatalf("live journal present after rehearsal: %v", err)
	}
	reportRaw, err := os.ReadFile(reportPath)
	if err != nil {
		t.Fatal(err)
	}
	var report rehearseReport
	if err := json.Unmarshal(reportRaw, &report); err != nil {
		t.Fatal(err)
	}
	if report.Outcome != "rehearsed" || report.LiveEffects != 0 || report.Horizon == nil {
		t.Fatalf("report = %+v, want rehearsed zero live effects with horizon", report)
	}
	if len(report.Horizon.Checked) != 1 || len(report.Horizon.Excluded) != 1 || len(report.Horizon.Unknown) != 2 {
		t.Fatalf("horizon buckets checked=%d excluded=%d unknown=%d, want 1/1/2",
			len(report.Horizon.Checked), len(report.Horizon.Excluded), len(report.Horizon.Unknown))
	}
	if strings.Contains(string(reportRaw), dir) {
		t.Fatal("report discloses a filesystem path")
	}

	// A second run never overwrites the durable report.
	_, _, code = runRehearse()
	if code == 0 {
		t.Fatal("second rehearse onto existing report succeeded")
	}
	again, err := os.ReadFile(reportPath)
	if err != nil || !bytes.Equal(again, reportRaw) {
		t.Fatalf("report changed on refused overwrite: %v", err)
	}

	// A symlinked inventory is not an explicit regular file.
	linkPath := filepath.Join(dir, "inventory-link.json")
	if err := os.Symlink(invPath, linkPath); err != nil {
		t.Fatal(err)
	}
	var outBuf, errBuf bytes.Buffer
	code = run([]string{"rehearse", "--from", older, "--current", current,
		"--inventory", linkPath, "--report", filepath.Join(dir, "link-report.json")}, &outBuf, &errBuf)
	if code == 0 {
		t.Fatal("symlinked inventory rehearsed")
	}
}
