package install

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type retentionFixture struct {
	Foreign []string `json:"foreign"`
	Planted []struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
	} `json:"planted"`
}

func loadRetentionFixture(t *testing.T) retentionFixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "ops-retention.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx retentionFixture
	if err := json.Unmarshal(b, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

// plantRetentionWorld publishes four valid scheduled copies (oldest first in
// the returned slice), one valid manual copy, and the fixture's pre-migration,
// invalid-scheduled, symlinked-scheduled and foreign entries. Stamps are
// staggered so newest-first order is deterministic.
func plantRetentionWorld(t *testing.T) (Layout, *store.DB, []BackupRecord, BackupRecord, retentionFixture) {
	t.Helper()
	l := Layout{Dir: t.TempDir()}
	db := openBackupTestDB(t, l)
	ctx := t.Context()
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var scheduled []BackupRecord
	for i := range 4 {
		rec, err := CreateScheduledBackup(ctx, db, l)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Class != BackupScheduled || !strings.HasPrefix(rec.Token, "scheduled-") {
			t.Fatalf("scheduled record = %+v, want scheduled- stem", rec)
		}
		path := filepath.Join(l.Backups(), rec.Token+".db")
		when := base.Add(time.Duration(i) * time.Hour)
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatal(err)
		}
		scheduled = append(scheduled, rec)
	}
	manual, err := CreateManualBackup(ctx, db, l)
	if err != nil {
		t.Fatal(err)
	}
	fx := loadRetentionFixture(t)
	for _, name := range fx.Foreign {
		if err := os.WriteFile(filepath.Join(l.Backups(), name), []byte("foreign"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range fx.Planted {
		path := filepath.Join(l.Backups(), p.Name)
		switch p.Kind {
		case "scheduled_symlink":
			if err := os.Symlink(filepath.Join(l.Backups(), manual.Token+".db"), path); err != nil {
				t.Fatal(err)
			}
		default:
			if err := os.WriteFile(path, []byte("not a database"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	// The invalid scheduled copy is the newest entry of all: it must survive
	// without consuming a keep slot.
	newest := base.Add(24 * time.Hour)
	for _, p := range fx.Planted {
		if p.Kind == "scheduled_invalid" {
			if err := os.Chtimes(filepath.Join(l.Backups(), p.Name), newest, newest); err != nil {
				t.Fatal(err)
			}
		}
	}
	return l, db, scheduled, manual, fx
}

func TestRetainScheduledBackups(t *testing.T) {
	l, _, scheduled, manual, fx := plantRetentionWorld(t)
	oldest, second, third, newestValid := scheduled[0], scheduled[1], scheduled[2], scheduled[3]

	// Keep 2, with the oldest protected by a live holder.
	result, err := RetainScheduledBackups(t.Context(), l, 2, map[string]bool{oldest.Token: true})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Kept, []string{newestValid.Token, third.Token}) {
		t.Fatalf("kept = %v, want newest two valid", result.Kept)
	}
	if !slices.Equal(result.Deleted, []string{second.Token}) {
		t.Fatalf("deleted = %v, want only the unprotected excess", result.Deleted)
	}
	invalidToken := strings.TrimSuffix(fx.Planted[1].Name, ".db")
	if !slices.Contains(result.Preserved, oldest.Token) || !slices.Contains(result.Preserved, invalidToken) {
		t.Fatalf("preserved = %v, want protected oldest and invalid scheduled", result.Preserved)
	}
	if _, err := os.Stat(filepath.Join(l.Backups(), second.Token+".db")); !os.IsNotExist(err) {
		t.Fatalf("eligible excess still present, stat err = %v", err)
	}
	for _, survivor := range []string{
		oldest.Token + ".db", third.Token + ".db", newestValid.Token + ".db",
		manual.Token + ".db", fx.Planted[0].Name, fx.Planted[1].Name, fx.Planted[2].Name,
	} {
		if _, err := os.Lstat(filepath.Join(l.Backups(), survivor)); err != nil {
			t.Fatalf("protected/foreign copy %s missing: %v", survivor, err)
		}
	}
	for _, name := range fx.Foreign {
		if _, err := os.Stat(filepath.Join(l.Backups(), name)); err != nil {
			t.Fatalf("foreign file %s missing: %v", name, err)
		}
	}
	// The scheduled copies list under their own class; the manual copy does
	// not appear there.
	items, _, err := ListBackups(t.Context(), l, BackupScheduled, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Token == manual.Token || item.Class != BackupScheduled {
			t.Fatalf("scheduled list carries %+v", item)
		}
	}
	got, err := InspectBackup(t.Context(), l, newestValid.Token)
	if err != nil || got.Class != BackupScheduled || got.SHA256 != newestValid.SHA256 {
		t.Fatalf("inspect scheduled = %+v err=%v", got, err)
	}
}

func TestRetainRefusesWithoutKeepOrBarrier(t *testing.T) {
	l, _, scheduled, _, _ := plantRetentionWorld(t)
	ctx := t.Context()
	for _, keep := range []int{0, -1} {
		if _, err := RetainScheduledBackups(ctx, l, keep, nil); !errors.Is(err, ErrRetainInvalid) {
			t.Fatalf("keep %d err = %v, want ErrRetainInvalid", keep, err)
		}
	}
	fsys := osRetentionFS
	fsys.namespaceBarrier = func() error { return syscall.EIO }
	if _, err := retainScheduledBackups(ctx, fsys, l, 1, nil); !errors.Is(err, syscall.EIO) {
		t.Fatalf("barrier err = %v, want EIO before any removal", err)
	}
	for _, rec := range scheduled {
		if _, err := os.Stat(filepath.Join(l.Backups(), rec.Token+".db")); err != nil {
			t.Fatalf("copy removed after refusal: %v", err)
		}
	}
}

func TestRetainSyncFailureIsReconciling(t *testing.T) {
	l, _, scheduled, _, _ := plantRetentionWorld(t)
	fsys := osRetentionFS
	fsys.syncDir = func(string) error { return syscall.EIO }
	result, err := retainScheduledBackups(t.Context(), fsys, l, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Deleted) != 0 {
		t.Fatalf("deleted = %v, want none counted while the directory sync is unconfirmed", result.Deleted)
	}
	if len(result.Reconciling) == 0 {
		t.Fatalf("reconciling = %v, want the unconfirmed removals listed", result.Reconciling)
	}
	_ = scheduled
}

func TestRetainChangedCopyIsPreserved(t *testing.T) {
	l, _, scheduled, _, _ := plantRetentionWorld(t)
	target := scheduled[0] // oldest: eligible excess at keep 1
	path := filepath.Join(l.Backups(), target.Token+".db")
	calls := 0
	fsys := osRetentionFS
	real := osRetentionFS.lstat
	fsys.lstat = func(p string) (os.FileInfo, error) {
		info, err := real(p)
		if p == path && err == nil {
			calls++
			if calls == 2 {
				// The copy changes between verification and removal.
				f, ferr := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
				if ferr == nil {
					_, _ = f.WriteString("changed")
					_ = f.Close()
				}
				return real(p)
			}
		}
		return info, err
	}
	result, err := retainScheduledBackups(t.Context(), fsys, l, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(result.Preserved, target.Token) {
		t.Fatalf("preserved = %v, want changed copy preserved", result.Preserved)
	}
	if slices.Contains(result.Deleted, target.Token) {
		t.Fatalf("deleted = %v, changed copy must not be deleted", result.Deleted)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("changed copy missing: %v", err)
	}
}
