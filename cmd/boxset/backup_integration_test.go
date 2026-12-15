package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func runBackupCreate(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	var outBuf, errBuf bytes.Buffer
	code = run(append([]string{"backup", "create"}, args...), &outBuf, &errBuf)
	return outBuf.String(), errBuf.String(), code
}

func TestBackupCreateStoppedCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("BOXSET_DATA_DIR", dir)
	ctx := context.Background()

	db, lock, code, ok := stoppedStore(ctx, io.Discard, dir)
	if !ok {
		t.Fatalf("stoppedStore code = %d", code)
	}
	keys := secret.New(db, dir)
	keyID, key, err := keys.MintKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return storedb.New(tx).SetInstallationKey(ctx, keyID)
	}); err != nil {
		t.Fatal(err)
	}
	releaseStopped(io.Discard, db, lock)

	parent := t.TempDir()
	keyHex := hex.EncodeToString(key)

	// Explicit include-key: stopped bundle carries the validated key file.
	bundle := filepath.Join(parent, "protected")
	stdout, stderr, code := runBackupCreate(t, "--output-dir", bundle, "--include-key")
	if code != 0 {
		t.Fatalf("include-key backup code = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "keyIncluded=true") {
		t.Fatalf("stdout = %q, want keyIncluded=true", stdout)
	}
	if strings.Contains(stdout+stderr, keyHex) {
		t.Fatal("key bytes reached stdout or stderr")
	}
	copied, err := os.ReadFile(filepath.Join(bundle, keyID+".key"))
	if err != nil || !bytes.Equal(copied, key) {
		t.Fatalf("bundled key mismatch: %v", err)
	}

	// No opt-in: database-only bundle, no key file, never claims the key.
	dbOnly := filepath.Join(parent, "db-only")
	stdout, stderr, code = runBackupCreate(t, "--output-dir", dbOnly)
	if code != 0 {
		t.Fatalf("db-only backup code = %d stderr=%s", code, stderr)
	}
	if !strings.Contains(stdout, "keyIncluded=false") {
		t.Fatalf("stdout = %q, want keyIncluded=false", stdout)
	}
	if _, err := os.Stat(filepath.Join(dbOnly, keyID+".key")); !os.IsNotExist(err) {
		t.Fatalf("db-only bundle carries the key: %v", err)
	}

	// Missing key file: include-key refuses, publishes nothing, and the
	// guidance names the protected import without touching ciphertext.
	if err := os.Remove(keys.KeyPath(keyID)); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(parent, "missing")
	_, stderr, code = runBackupCreate(t, "--output-dir", missing, "--include-key")
	if code != exitUsage || !strings.Contains(stderr, "key_missing") || !strings.Contains(stderr, "boxset key import") {
		t.Fatalf("missing-key code = %d stderr=%q", code, stderr)
	}
	if strings.Contains(stderr, keyHex) {
		t.Fatal("key bytes reached stderr on refusal")
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Fatalf("missing-key attempt published output: %v", err)
	}
}
