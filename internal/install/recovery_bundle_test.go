package install

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func recoveryTestKey(t *testing.T, l Layout, seed byte) RecoveryBundleKey {
	t.Helper()
	key := bytes.Repeat([]byte{seed}, 32)
	sum := sha256.Sum256(key)
	id := hex.EncodeToString(sum[:])
	dir := filepath.Join(l.Dir, "keys")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteSecretFile(filepath.Join(dir, id+".key"), key); err != nil {
		t.Fatal(err)
	}
	return RecoveryBundleKey{ID: id, Bytes: key}
}

func TestOpsRecoveryBundle(t *testing.T) {
	ctx := t.Context()
	l := Layout{Dir: t.TempDir()}
	db := openBackupTestDB(t, l)
	key := recoveryTestKey(t, l, 0x5a)
	parent := t.TempDir()

	// Explicit include-key: fixed entries, owner-only modes, safe manifest.
	out := filepath.Join(parent, "bundle")
	record, err := CreateRecoveryBundle(ctx, db, l, out, true, []RecoveryBundleKey{key})
	if err != nil {
		t.Fatal(err)
	}
	if !record.KeyIncluded || record.DatabaseSHA256 == "" || record.SchemaVersion < 1 {
		t.Fatalf("record = %+v, want key-included validated bundle", record)
	}
	wantEntries := []string{"database.db", key.ID + ".key", "manifest.json"}
	if strings.Join(record.Entries, ",") != strings.Join(wantEntries, ",") {
		t.Fatalf("entries = %v, want %v", record.Entries, wantEntries)
	}
	dirInfo, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if perm := dirInfo.Mode().Perm(); perm != 0o700 {
		t.Fatalf("bundle dir mode = %o, want 0700", perm)
	}
	for _, name := range wantEntries {
		info, err := os.Stat(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("%s mode = %o, want 0600", name, perm)
		}
	}
	if got := backupFileSHA256(t, filepath.Join(out, "database.db")); got != record.DatabaseSHA256 {
		t.Fatalf("database digest = %s, record says %s", got, record.DatabaseSHA256)
	}
	if err := verify(ctx, filepath.Join(out, "database.db")); err != nil {
		t.Fatalf("bundle database does not verify: %v", err)
	}
	bundledKey, err := os.ReadFile(filepath.Join(out, key.ID+".key"))
	if err != nil || !bytes.Equal(bundledKey, key.Bytes) {
		t.Fatalf("bundled key mismatch: %v", err)
	}
	manifestBytes, err := os.ReadFile(filepath.Join(out, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(manifestBytes, key.Bytes) || strings.Contains(string(manifestBytes), hex.EncodeToString(key.Bytes)) {
		t.Fatal("manifest carries raw key bytes")
	}
	var manifest map[string]any
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest["keyIncluded"] != true || manifest["mediaIncluded"] != false {
		t.Fatalf("manifest = %v, want keyIncluded=true mediaIncluded=false", manifest)
	}
	// No staging residue beside the published bundle.
	entries, err := os.ReadDir(parent)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".boxset-recovery-") {
			t.Fatalf("staging residue %q survived publication", e.Name())
		}
	}

	// Opt-out: DB-only never carries the key, even when keys were supplied.
	dbOnlyOut := filepath.Join(parent, "db-only")
	dbOnly, err := CreateRecoveryBundle(ctx, db, l, dbOnlyOut, false, []RecoveryBundleKey{key})
	if err != nil {
		t.Fatal(err)
	}
	if dbOnly.KeyIncluded {
		t.Fatalf("db-only record claims key inclusion: %+v", dbOnly)
	}
	if _, err := os.Stat(filepath.Join(dbOnlyOut, key.ID+".key")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("db-only bundle carries a key file: %v", err)
	}
	dbOnlyManifest, err := os.ReadFile(filepath.Join(dbOnlyOut, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var dbOnlyDoc map[string]any
	if err := json.Unmarshal(dbOnlyManifest, &dbOnlyDoc); err != nil {
		t.Fatal(err)
	}
	if dbOnlyDoc["keyIncluded"] != false {
		t.Fatalf("db-only manifest = %v, want keyIncluded=false", dbOnlyDoc)
	}

	// Missing key with explicit opt-in: refused, nothing published, live DB intact.
	missingOut := filepath.Join(parent, "missing")
	if _, err := CreateRecoveryBundle(ctx, db, l, missingOut, true, nil); !errors.Is(err, ErrRecoveryKeyMissing) {
		t.Fatalf("missing-key error = %v, want ErrRecoveryKeyMissing", err)
	}
	if _, err := os.Stat(missingOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing-key attempt published output: %v", err)
	}
	if err := verify(ctx, l.DB()); err != nil {
		t.Fatalf("live database changed by a refused bundle: %v", err)
	}

	// Mismatched key (fingerprint names other bytes): refused, nothing published.
	bad := RecoveryBundleKey{ID: key.ID, Bytes: bytes.Repeat([]byte{0x11}, 32)}
	mismatchOut := filepath.Join(parent, "mismatch")
	if _, err := CreateRecoveryBundle(ctx, db, l, mismatchOut, true, []RecoveryBundleKey{bad}); !errors.Is(err, ErrRecoveryKeyMismatch) {
		t.Fatalf("mismatch error = %v, want ErrRecoveryKeyMismatch", err)
	}
	if _, err := os.Stat(mismatchOut); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("mismatch attempt published output: %v", err)
	}

	// Fresh output only: an existing directory is never replaced.
	if _, err := CreateRecoveryBundle(ctx, db, l, out, false, nil); !errors.Is(err, ErrRecoveryOutputUnsafe) {
		t.Fatalf("existing-output error = %v, want ErrRecoveryOutputUnsafe", err)
	}
	// Output inside the managed data directory is refused.
	if _, err := CreateRecoveryBundle(ctx, db, l, filepath.Join(l.Dir, "bundle"), false, nil); !errors.Is(err, ErrRecoveryOutputUnsafe) {
		t.Fatalf("managed-root error = %v, want ErrRecoveryOutputUnsafe", err)
	}
	// A symlinked parent component is refused.
	linkParent := filepath.Join(parent, "link")
	if err := os.Symlink(parent, linkParent); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateRecoveryBundle(ctx, db, l, filepath.Join(linkParent, "via-link"), false, nil); !errors.Is(err, ErrRecoveryOutputUnsafe) {
		t.Fatalf("symlink error = %v, want ErrRecoveryOutputUnsafe", err)
	}
}
