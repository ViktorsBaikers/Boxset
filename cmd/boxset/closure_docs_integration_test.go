//go:build integration && unix

package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

const exampleFence = "```sh closure-example"

// docExamples returns every command line in a closure-example block of path.
func docExamples(t *testing.T, path string) []string {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var examples []string
	in := false
	for _, line := range strings.Split(string(body), "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case !in && trimmed == exampleFence:
			in = true
		case in && trimmed == "```":
			in = false
		case in && trimmed != "":
			examples = append(examples, trimmed)
		}
	}
	if in {
		t.Fatalf("%s: unterminated %s block", path, exampleFence)
	}
	if len(examples) == 0 {
		t.Fatalf("%s: no %s block", path, exampleFence)
	}
	return examples
}

// exampleArgs turns one documented `boxset ...` line into argv, resolving the
// documented environment placeholders from vars. The program name is the built
// binary; every other token is the documented token.
func exampleArgs(t *testing.T, examples []string, want string, vars map[string]string) []string {
	t.Helper()
	found := false
	for _, example := range examples {
		if example == want {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("documented example %q is missing", want)
	}
	fields := strings.Fields(want)
	if len(fields) < 2 || fields[0] != "boxset" {
		t.Fatalf("documented example %q does not start with boxset", want)
	}
	args := make([]string, 0, len(fields)-1)
	for _, field := range fields[1:] {
		field = strings.Trim(field, `"`)
		if strings.HasPrefix(field, "$") {
			value, ok := vars[field]
			if !ok {
				t.Fatalf("documented example %q uses %s without a value", want, field)
			}
			field = value
		}
		args = append(args, field)
	}
	return args
}

// runDoc runs one documented command in the installation and returns its merged
// output and exit status.
func runDoc(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := execCommand(ctx, args...)
	cmd.Env = []string{"BOXSET_DATA_DIR=" + dir, "PATH=/usr/bin:/bin"}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err := cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("boxset %s timed out: %s", strings.Join(args, " "), output.String())
	}
	return output.String(), exitCodeOf(t, err)
}

// runDocPTY runs one documented command with a terminal attached, which
// setup-token requires. It follows the key CLI's process-group and bounded-output
// patterns. The arguments are fixed tokens, never shell syntax.
func runDocPTY(t *testing.T, dir string, args ...string) string {
	t.Helper()
	for _, arg := range args {
		if arg == "" || strings.HasPrefix(arg, "~") || strings.ContainsAny(arg, " \t\n'\"\\$;&|<>()*?[]{}`#") {
			t.Fatalf("PTY argument %q is not a fixed token", arg)
		}
	}
	utility, err := exec.LookPath("script")
	if err != nil {
		t.Fatal("the image's script utility is required for TTY proof")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, utility, "-q", "-e", "-c", binary+" "+strings.Join(args, " "), "/dev/null")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = []string{"BOXSET_DATA_DIR=" + dir, "PATH=/usr/bin:/bin", "SHELL=/bin/sh", "TERM=dumb"}
	var output keyOutput
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Run(); err != nil {
		t.Fatalf("boxset %s with a terminal: %v: %s", strings.Join(args, " "), err, output.String())
	}
	return output.String()
}

// mintRecoveryFixture leaves one encrypted record and its 32-byte key file copy,
// then removes the published key as a lost-key installation would.
func mintRecoveryFixture(t *testing.T, dir string) (keyFile, keyID, secretFile string) {
	t.Helper()
	db, err := store.Open(t.Context(), install.Layout{Dir: dir}.DB(), store.Options{
		BeforeMigrate: func(context.Context, store.Pending) error { return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	keys := secret.New(db, dir)
	keyID, key, err := keys.MintKey()
	if err != nil {
		t.Fatal(err)
	}
	nonce, ciphertext, err := secret.Seal(key, 1, 1, "indexer", []byte("synthetic-original-credential"))
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if err := q.InsertSecretVersion(t.Context(), storedb.InsertSecretVersionParams{
			ID: 1, Version: 1, Purpose: "indexer", KeyID: keyID, Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: 1,
		}); err != nil {
			return err
		}
		return q.SetInstallationKey(t.Context(), keyID)
	}); err != nil {
		t.Fatalf("write the recovery fixture: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	keyFile = filepath.Join(t.TempDir(), keyID+".key")
	if err := install.WriteSecretFile(keyFile, key); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(secret.KeyPath(dir, keyID)); err != nil {
		t.Fatal(err)
	}
	secretFile = writeInput(t, t.TempDir(), "synthetic-reentered-credential")
	return keyFile, keyID, secretFile
}

// TestClosureUserExamples runs the exact commands published in
// docs/user/first-access-recovery.md against one synthetic installation: the
// first-admin flow, a status check, a restore, a lost-key import and a secret
// re-entry. The assertions use current authority after the restore: every
// pre-restore credential is denied, and the account the installation added after
// the snapshot survives.
func TestClosureUserExamples(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "user", "first-access-recovery.md")
	examples := docExamples(t, path)
	want := []string{
		"boxset setup-token",
		"boxset serve",
		"boxset healthcheck",
		`boxset restore --from "$BOXSET_SNAPSHOT"`,
		`boxset key import "$BOXSET_KEY_FILE"`,
		`boxset secret reenter --id "$BOXSET_SECRET_ID" --from "$BOXSET_SECRET_FILE"`,
	}
	for _, example := range examples {
		if !slices.Contains(want, example) {
			t.Fatalf("undocumented example %q in %s", example, path)
		}
	}
	for _, example := range want {
		if !slices.Contains(examples, example) {
			t.Fatalf("documented example %q is missing from %s", example, path)
		}
	}

	dir := t.TempDir()
	if args := exampleArgs(t, examples, "boxset serve", nil); len(args) != 1 || args[0] != "serve" {
		t.Fatalf("documented serve command = %v", args)
	}
	s := start(t, dir)
	s.waitReady(t)

	// First access: the token needs a terminal, then the setup route creates the
	// first administrator and the status command reports a usable service.
	token := runDocPTY(t, dir, exampleArgs(t, examples, "boxset setup-token", nil)...)
	stored, err := os.ReadFile(filepath.Join(dir, auth.TokenFileName))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(bytes.TrimSpace([]byte(token)), stored) {
		t.Fatal("the documented setup-token command did not print the installation's token")
	}
	stale := setupAdmin(t, s, "user-a")
	if out, code := runDoc(t, dir, exampleArgs(t, examples, "boxset healthcheck", nil)...); code != 0 || strings.TrimSpace(out) != "ready" {
		t.Fatalf("documented healthcheck: %d %q", code, out)
	}
	if _, status := signIn(t, s.port, "user-a"); status != 201 {
		t.Fatalf("sign-in after first access: %d", status)
	}
	terminate(t, s)

	keyFile, keyID, secretFile := mintRecoveryFixture(t, dir)
	snapshot := publishFixture(t, dir)
	snapshotSum := sum(t, snapshot)
	addAdmin(t, dir, "user-w")

	restoreArgs := exampleArgs(t, examples, `boxset restore --from "$BOXSET_SNAPSHOT"`, map[string]string{
		"$BOXSET_SNAPSHOT": snapshot,
	})
	out, code := runDoc(t, dir, restoreArgs...)
	if code != 0 {
		t.Fatalf("documented restore: %d %s", code, out)
	}
	match := regexp.MustCompile(`(?m)^restored epoch=(\d+) recovery=(\S+)$`).FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("documented restore output: %q", out)
	}
	if match[1] == "0" || match[1] == "1" {
		t.Fatalf("documented restore epoch: %q", match[1])
	}
	if _, err := os.Stat(match[2]); err != nil {
		t.Fatalf("restore recovery path: %v", err)
	}
	if sum(t, snapshot) != snapshotSum {
		t.Fatal("the restore changed the snapshot")
	}

	keyArgs := exampleArgs(t, examples, `boxset key import "$BOXSET_KEY_FILE"`, map[string]string{
		"$BOXSET_KEY_FILE": keyFile,
	})
	out, code = runDoc(t, dir, keyArgs...)
	if code != 0 || !strings.Contains(out, "imported key="+keyID) {
		t.Fatalf("documented key import: %d %s", code, out)
	}

	secretArgs := exampleArgs(t, examples, `boxset secret reenter --id "$BOXSET_SECRET_ID" --from "$BOXSET_SECRET_FILE"`, map[string]string{
		"$BOXSET_SECRET_ID":   "1",
		"$BOXSET_SECRET_FILE": secretFile,
	})
	out, code = runDoc(t, dir, secretArgs...)
	if code != 0 || !strings.Contains(out, "reentered id=1 version=2") {
		t.Fatalf("documented secret reenter: %d %s", code, out)
	}
	if strings.Contains(out, "synthetic-reentered-credential") {
		t.Fatal("the re-entered plaintext reached the command output")
	}
	if version, _, _, _ := secretRow(t, dir); version != 2 {
		t.Fatalf("re-entered version = %d, want 2", version)
	}

	// The recovered installation starts ready: the imported key satisfies the
	// record, and current authority is the reconciled policy.
	s = start(t, dir)
	s.waitReady(t)
	if status, _ := get(t, stale, s.port, "/api/v1/system/status", ""); status != 401 {
		t.Fatalf("pre-restore session: %d after the restore", status)
	}
	fresh, status := signIn(t, s.port, "user-a")
	if status != 201 {
		t.Fatalf("fresh sign-in after the restore: %d", status)
	}
	if status, body := get(t, fresh, s.port, "/api/v1/system/status", ""); status != 200 {
		t.Fatalf("current status: %d %s", status, body)
	}
	if _, status := signIn(t, s.port, "user-w"); status != 201 {
		t.Fatalf("the account added after the snapshot was lost: %d", status)
	}
	terminate(t, s)
	t.Logf("USER-EXAMPLES-PASS commands=%d restore=current-authority key=imported secret=version-2", len(examples))
}
