package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"syscall"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// backupCreate runs `boxset backup create --output-dir DIR [--include-key]`
// with the server stopped (stoppedStore takes the lifetime lock). Without
// --include-key the bundle is database-only and never claims key recovery;
// with it, every key a record names is resolved through the secret owner
// and copied into the bundle's own owner-only key file. Key bytes never
// reach argv, stdout, stderr or the manifest. A missing or mismatched key
// refuses before anything is published, so ciphertext is preserved.
func backupCreate(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("backup create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var outDir string
	var includeKey bool
	flags.StringVar(&outDir, "output-dir", "", "")
	flags.BoolVar(&includeKey, "include-key", false, "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || outDir == "" {
		say(stderr, "usage: boxset backup create --output-dir DIR [--include-key]\n")
		return exitUsage
	}
	dir, err := dataDir()
	if err != nil {
		return refuse(stderr, "data_dir_invalid", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, lock, code, ok := stoppedStore(ctx, stderr, dir)
	if !ok {
		return code
	}
	defer releaseStopped(stderr, db, lock)

	var keys []install.RecoveryBundleKey
	if includeKey {
		keys, code = recoveryKeys(ctx, db, dir, stderr)
		if keys == nil {
			return code
		}
		defer func() {
			for i := range keys {
				clearBytes(keys[i].Bytes)
			}
		}()
	}
	record, err := install.CreateRecoveryBundle(ctx, db, install.Layout{Dir: dir}, outDir, includeKey, keys)
	if err != nil {
		return backupRefusal(stderr, err)
	}
	say(stdout, "backup_created dir=%s databaseSha256=%s schemaVersion=%d keyIncluded=%t\n",
		record.Dir, record.DatabaseSHA256, record.SchemaVersion, record.KeyIncluded)
	return 0
}

// recoveryKeys resolves every key a record or the installation names
// through the secret owner. A key whose file is gone is missing; a file
// that fails the owner-only or fingerprint barrier is a mismatch. Both
// refuse the bundle before publication and keep the ciphertext untouched.
func recoveryKeys(ctx context.Context, db *store.DB, dir string, stderr io.Writer) ([]install.RecoveryBundleKey, int) {
	keys := secret.New(db, dir)
	ids, err := keys.RecordedKeyIDs(ctx)
	if err != nil {
		return nil, refuse(stderr, "backup_failed", err)
	}
	if len(ids) == 0 {
		return nil, refuseCode(stderr, exitUsage, "key_missing", errors.New("no key is recorded for this installation; import the matching key while stopped with: boxset key import FILE"))
	}
	out := make([]install.RecoveryBundleKey, 0, len(ids))
	for _, id := range ids {
		key, err := keys.ReadKey(id)
		if err != nil {
			for i := range out {
				clearBytes(out[i].Bytes)
			}
			if errors.Is(err, fs.ErrNotExist) {
				return nil, refuseCode(stderr, exitUsage, "key_missing", fmt.Errorf("the file for key %s is missing; import the matching key while stopped with: boxset key import FILE", id))
			}
			return nil, refuseCode(stderr, exitUsage, "key_mismatch", fmt.Errorf("the file for key %s does not match it; import the matching key or re-enter the affected credential while stopped; a new key cannot decrypt old records", id))
		}
		out = append(out, install.RecoveryBundleKey{ID: id, Bytes: key})
	}
	return out, 0
}

func backupRefusal(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, install.ErrRecoveryKeyMissing):
		return refuseCode(stderr, exitUsage, "key_missing", fmt.Errorf("%s; import the matching key while stopped with: boxset key import FILE", err))
	case errors.Is(err, install.ErrRecoveryKeyMismatch):
		return refuseCode(stderr, exitUsage, "key_mismatch", fmt.Errorf("%s; the key file does not match the key its name claims, so nothing was copied. Import the matching key or re-enter the affected credential while stopped; a new key cannot decrypt old records", err))
	case errors.Is(err, install.ErrRecoveryOutputUnsafe):
		return refuseCode(stderr, exitUsage, "output_unsafe", err)
	case errors.Is(err, install.ErrSnapshotUnsupported):
		return refuse(stderr, "snapshot_unsupported", err)
	}
	return refuse(stderr, "backup_failed", err)
}
