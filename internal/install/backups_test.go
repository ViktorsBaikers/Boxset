package install

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func openBackupTestDB(t *testing.T, l Layout) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func backupFileSHA256(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestManualBackupPublication(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	db := openBackupTestDB(t, l)
	ctx := t.Context()

	record, err := CreateManualBackup(ctx, db, l)
	if err != nil {
		t.Fatal(err)
	}
	if !manualBackupName.MatchString(record.Token + ".db") {
		t.Fatalf("token %q is not a 32-hex manual token", record.Token)
	}
	if record.Class != BackupManual || record.Validation != BackupValid {
		t.Fatalf("record = %+v, want manual/valid", record)
	}
	if record.SchemaVersion < 1 || record.SizeBytes < 1 {
		t.Fatalf("record = %+v, want schema and size from the copy itself", record)
	}
	path := filepath.Join(l.Backups(), record.Token+".db")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("published mode = %o, want 0600", perm)
	}
	if record.SHA256 != backupFileSHA256(t, path) || record.SizeBytes != info.Size() {
		t.Fatalf("record digest/size = %s/%d, file has %s/%d",
			record.SHA256, record.SizeBytes, backupFileSHA256(t, path), info.Size())
	}
	// The published copy verifies on its own, through the same barrier.
	if err := verify(ctx, path); err != nil {
		t.Fatalf("published copy does not verify: %v", err)
	}

	second, err := CreateManualBackup(ctx, db, l)
	if err != nil {
		t.Fatal(err)
	}
	if second.Token == record.Token {
		t.Fatal("second manual backup reused the first token")
	}
	// No temporary residue survives a publication.
	entries, err := os.ReadDir(l.Backups())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".tmp-") {
			t.Fatalf("temporary file %q survived publication", e.Name())
		}
	}
}

func TestManualBackupFaults(t *testing.T) {
	t.Run("flush_failure_publishes_nothing", func(t *testing.T) {
		l := Layout{Dir: t.TempDir()}
		db := openBackupTestDB(t, l)
		fsys := osBackupFS
		fsys.syncFile = func(string) error { return syscall.EIO }
		_, err := createManualBackup(t.Context(), fsys, db, l)
		if !errors.Is(err, syscall.EIO) || !strings.Contains(err.Error(), "backup_flush") {
			t.Fatalf("err = %v, want backup_flush wrapping EIO", err)
		}
		assertNoBackupResidue(t, l)
	})

	t.Run("collision_never_replaces", func(t *testing.T) {
		l := Layout{Dir: t.TempDir()}
		db := openBackupTestDB(t, l)
		token := strings.Repeat("ab", 16)
		if err := os.MkdirAll(l.Backups(), 0o700); err != nil {
			t.Fatal(err)
		}
		final := filepath.Join(l.Backups(), token+".db")
		sentinel := []byte("already published")
		if err := os.WriteFile(final, sentinel, 0o600); err != nil {
			t.Fatal(err)
		}
		fsys := osBackupFS
		fsys.newToken = func() (string, error) { return token, nil }
		_, err := createManualBackup(t.Context(), fsys, db, l)
		if err == nil || !strings.Contains(err.Error(), "backup_publish") {
			t.Fatalf("err = %v, want backup_publish refusal", err)
		}
		b, err := os.ReadFile(final)
		if err != nil || string(b) != string(sentinel) {
			t.Fatalf("existing copy changed: %q (%v)", b, err)
		}
		entries, err := os.ReadDir(l.Backups())
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".tmp-") {
				t.Fatalf("temporary file %q survived the refusal", e.Name())
			}
		}
	})
}

func assertNoBackupResidue(t *testing.T, l Layout) {
	t.Helper()
	entries, err := os.ReadDir(l.Backups())
	if err != nil {
		if os.IsNotExist(err) {
			return
		}
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Fatalf("unpublished residue %q survived the failure", e.Name())
	}
}

func TestListBackupsTruth(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	db := openBackupTestDB(t, l)
	ctx := t.Context()
	valid, err := CreateManualBackup(ctx, db, l)
	if err != nil {
		t.Fatal(err)
	}
	junkToken := strings.Repeat("cd", 16)
	junk := []byte("not a database")
	if err := os.WriteFile(filepath.Join(l.Backups(), junkToken+".db"), junk, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.Backups(), "notes.txt"), []byte("foreign"), 0o600); err != nil {
		t.Fatal(err)
	}

	items, more, err := ListBackups(ctx, l, BackupManual, "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if more || len(items) != 2 {
		t.Fatalf("items=%d more=%v, want the two owned copies only", len(items), more)
	}
	byToken := map[string]BackupRecord{}
	for _, item := range items {
		byToken[item.Token] = item
	}
	if got := byToken[valid.Token]; got.Validation != BackupValid || got.SHA256 != valid.SHA256 {
		t.Fatalf("valid copy listed as %+v", got)
	}
	junkDigest := sha256.Sum256(junk)
	if got := byToken[junkToken]; got.Validation != BackupInvalid || got.SHA256 != hex.EncodeToString(junkDigest[:]) {
		t.Fatalf("junk copy listed as %+v, want invalid with its own digest", got)
	}

	// Paging walks the same order without overlap or loss.
	first, more, err := ListBackups(ctx, l, BackupManual, "", 1)
	if err != nil || !more || len(first) != 1 {
		t.Fatalf("first page = %v more=%v err=%v", first, more, err)
	}
	second, more, err := ListBackups(ctx, l, BackupManual, first[0].Token, 1)
	if err != nil || more || len(second) != 1 || second[0].Token == first[0].Token {
		t.Fatalf("second page = %v more=%v err=%v", second, more, err)
	}
}

func TestInspectBackup(t *testing.T) {
	l := Layout{Dir: t.TempDir()}
	db := openBackupTestDB(t, l)
	ctx := t.Context()
	record, err := CreateManualBackup(ctx, db, l)
	if err != nil {
		t.Fatal(err)
	}
	got, err := InspectBackup(ctx, l, record.Token)
	if err != nil || got.Token != record.Token || got.SHA256 != record.SHA256 {
		t.Fatalf("inspect = %+v err=%v", got, err)
	}
	for _, bad := range []string{"../boxset", "..%2fboxset", strings.Repeat("zz", 16), record.Token + ".db", ""} {
		if _, err := InspectBackup(ctx, l, bad); !errors.Is(err, ErrBackupNotFound) {
			t.Fatalf("token %q err = %v, want ErrBackupNotFound", bad, err)
		}
	}
	if _, err := InspectBackup(ctx, l, strings.Repeat("ef", 16)); !errors.Is(err, ErrBackupNotFound) {
		t.Fatalf("absent token err = %v, want ErrBackupNotFound", err)
	}
}
