package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// addUser inserts one account with a synthetic verifier.
func addUser(t *testing.T, db *store.DB, name, role string) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := storedb.New(tx).CreateUser(t.Context(), storedb.CreateUserParams{
			Username:    name,
			UsernameKey: name,
			PasswordPhc: "$argon2id$v=19$m=65536,t=3,p=4$c3ludGhldGlj$c3ludGhldGlj",
			Role:        role,
			CreatedAt:   1,
		})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// installFixture is a migrated data directory with two admins.
func installFixture(t *testing.T) Layout {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), Layout{Dir: dir}.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	addUser(t, db, "admin-a", "admin")
	addUser(t, db, "admin-b", "admin")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return Layout{Dir: dir}
}

// TestSeriesRestoreHeadroom proves staging admits only when the snapshot, the
// current file, published copies and the recovery copy fit together. A refusal
// creates no staged file and no journal; a later capacity loss still refuses.
func TestSeriesRestoreHeadroom(t *testing.T) {
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	none := osRestoreFS
	none.available = func(string) (int64, error) { return 0, nil }
	_, err := Restore(t.Context(), l, snapshot, RestoreOptions{Reconcile: (&recorder{}).reconcile, fs: none})
	if !errors.Is(err, ErrCapacityInsufficient) {
		t.Fatalf("Restore with no headroom = %v, want ErrCapacityInsufficient", err)
	}
	if _, err := os.Stat(l.RestoreStaged()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged file exists after refusal (%v)", err)
	}
	if _, err := os.Stat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal exists after refusal (%v)", err)
	}

	roomy := osRestoreFS
	roomy.available = func(string) (int64, error) { return 1 << 50, nil }
	if err := checkCapacity(l.Dir, roomy.available, fileSizeBytes(l.DB()), fileSizeBytes(snapshot), 0); err != nil {
		t.Fatalf("sufficient headroom refused: %v", err)
	}
	tight := osRestoreFS
	tight.available = func(string) (int64, error) { return fileSizeBytes(l.DB()) + fileSizeBytes(snapshot) + 1, nil }
	if err := checkCapacity(l.Dir, tight.available, fileSizeBytes(l.DB()), fileSizeBytes(snapshot), 0); !errors.Is(err, ErrCapacityInsufficient) {
		t.Fatalf("capacity loss = %v, want ErrCapacityInsufficient", err)
	}
}

// snapshotOf copies the database of l as a published snapshot would hold it.
func snapshotOf(t *testing.T, l Layout) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "snapshot.db")
	db, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(t.Context(), "VACUUM INTO ?", path); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(conn.Close(), db.Close()); err != nil {
		t.Fatal(err)
	}
	return path
}

// migrationsDir is this repository's immutable migration set.
func migrationsDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "store", "migrations")
}

// olderSnapshot writes a store that stands at migration 6 with one admin, the
// shape a binary older than this one left behind.
func olderSnapshot(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "older.db")
	migrations := migrationsDir(t)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	for _, stmt := range []string{"PRAGMA auto_vacuum=INCREMENTAL", "PRAGMA journal_mode=wal"} {
		if _, err := raw.ExecContext(t.Context(), stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw, os.DirFS(migrations), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 6); err != nil {
		t.Fatal(err)
	}
	for version := 1; version <= 6; version++ {
		body, err := os.ReadFile(filepath.Join(migrations, fmt.Sprintf("%05d", version)+"_"+migrationName(t, migrations, version)))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		if _, err := raw.ExecContext(t.Context(), "INSERT INTO boxset_schema_hash (version, sha256) VALUES (?, ?)", version, hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.ExecContext(t.Context(), "INSERT INTO user (username, username_key, password_phc, role, created_at) VALUES ('older-admin', 'older-admin', 'synthetic-verifier', 'admin', 1)"); err != nil {
		t.Fatal(err)
	}
	if err := provider.Close(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

// migrationName is the file name part of one embedded migration.
func migrationName(t *testing.T, dir string, version int) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		var got int
		if _, err := fmt.Sscanf(name, "%05d", &got); err == nil && got == version {
			return name[len("00000_"):]
		}
	}
	t.Fatalf("no migration %d in %s", version, dir)
	return ""
}

// newerSnapshot is a valid snapshot that records a migration this binary does not
// have, which is what a newer Boxset leaves behind.
func newerSnapshot(t *testing.T, l Layout) string {
	t.Helper()
	path := snapshotOf(t, l)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if _, err := raw.ExecContext(t.Context(), "INSERT INTO goose_db_version (version_id, is_applied) VALUES (99, 1)"); err != nil {
		t.Fatal(err)
	}
	return path
}

// treeDigest is the SHA-256 of every path and byte below dir.
func treeDigest(t *testing.T, dir string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == "." || d.Name() == "boxset.lock" {
			// The directory's own size moves with every entry created and removed,
			// and every stopped command creates the lock file: neither is state.
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(h, "%s %v %d\n", rel, info.Mode(), info.Size())
		if !d.IsDir() {
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			h.Write(body)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// treeNames lists every entry of a data directory with its size, for a failing
// comparison that names what changed.
func treeNames(t *testing.T, dir string) []string {
	t.Helper()
	var names []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		names = append(names, fmt.Sprintf("%s %v %d", rel, info.Mode(), info.Size()))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return names
}

// recorder is a reconciliation that records how often it ran.
type recorder struct {
	calls   int
	current Authority
	epoch   int64
	fail    error
}

func (r *recorder) reconcile(context.Context, *store.DB, Authority, Recovery) error {
	r.calls++
	if r.fail != nil {
		return r.fail
	}
	return nil
}

func (r *recorder) options() RestoreOptions {
	return RestoreOptions{
		Reconcile: func(ctx context.Context, db *store.DB, current Authority, rec Recovery) error {
			r.current, r.epoch = current, rec.Epoch
			return r.reconcile(ctx, db, current, rec)
		},
	}
}

// users returns the account names of a database file.
func users(t *testing.T, path string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.QueryContext(t.Context(), "SELECT username FROM user ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return names
}

// refusedRestore requires a refusal that carries this operation's own reason and
// not the platform barrier's: ErrSnapshotUnsupported is translated into the restore
// vocabulary, and a refusal that still matched it would mean the translation never
// ran.
func refusedRestore(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrRestoreUnsupported) {
		t.Fatalf("%s: %v", what, err)
	}
	if errors.Is(err, ErrSnapshotUnsupported) {
		t.Fatalf("%s reported the snapshot barrier instead of the restore refusal: %v", what, err)
	}
}

// TestRestoreUnsupported: where the platform has no namespace barrier every
// restore, same-schema and older-schema alike, is refused before the lock, the
// snapshot file or any journal, and a journal is never resumed or discarded; the
// control shows the same fixtures restore and resume once the barrier is there.
func TestRestoreUnsupported(t *testing.T) {
	// The barrier returns what the platform really returns, so every case below
	// exercises the translation into ErrRestoreUnsupported.
	unavailable := func(RestoreOptions) RestoreOptions {
		opts := osRestoreFS
		opts.namespaceBarrier = func() error { return ErrSnapshotUnsupported }
		return RestoreOptions{Reconcile: (&recorder{}).reconcile, fs: opts}
	}
	for _, c := range []struct {
		name     string
		snapshot func(*testing.T, Layout) string
	}{
		{"same schema", func(t *testing.T, l Layout) string { return snapshotOf(t, l) }},
		{"older schema", func(t *testing.T, l Layout) string { return olderSnapshot(t) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := installFixture(t)
			snapshot := c.snapshot(t, l)
			before := treeDigest(t, l.Dir)
			rec := &recorder{}
			opts := unavailable(RestoreOptions{})
			opts.Reconcile = rec.reconcile
			_, err := Restore(t.Context(), l, snapshot, opts)
			refusedRestore(t, "restore", err)
			if got := treeDigest(t, l.Dir); got != before {
				t.Fatal("a refused restore changed the data directory")
			}
			if rec.calls != 0 {
				t.Fatal("a refused restore reconciled")
			}

			// A journal from either side of the replacement is refused too, and
			// every byte of it stays as it was.
			for _, phase := range []Phase{PhaseBeforeReplace, PhaseReconcile} {
				journal := []byte(`{"phase":"` + string(phase) + `","snapshot_sha256":"` + before + `","recovery_path":"` + filepath.Join(l.RecoveryDir(), "r.db") + `","recovery_sha256":"` + before + `","epoch":7}` + "\n")
				if err := os.WriteFile(l.Journal(), journal, 0o600); err != nil {
					t.Fatal(err)
				}
				frozen := treeDigest(t, l.Dir)
				resume := unavailable(RestoreOptions{})
				resume.Reconcile = rec.reconcile
				_, err := Resume(t.Context(), l, resume)
				refusedRestore(t, string(phase)+" journal", err)
				if got := treeDigest(t, l.Dir); got != frozen {
					t.Fatalf("%s journal resume changed the data directory", phase)
				}
				if after, err := os.ReadFile(l.Journal()); err != nil || !bytes.Equal(after, journal) {
					t.Fatalf("%s journal was resumed or discarded", phase)
				}
			}
			if rec.calls != 0 {
				t.Fatal("a refused journal resumed a reconciliation")
			}
			if err := os.Remove(l.Journal()); err != nil {
				t.Fatal(err)
			}

			// The barrier is checked before the lock: a held lock is not the
			// reason reported, and the holder keeps its lock.
			held, err := Acquire(l.Dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = held.Release() }()
			beforeHeld := treeDigest(t, l.Dir)
			_, err = Restore(t.Context(), l, snapshot, opts)
			refusedRestore(t, "restore under a held lock", err)
			if _, err := Acquire(l.Dir); !errors.Is(err, ErrLockHeld) {
				t.Fatalf("the holder's lock was released: %v", err)
			}
			if got := treeDigest(t, l.Dir); got != beforeHeld {
				t.Fatal("a refused restore changed the data directory")
			}

			// Control: with the barrier available the same fixture restores, and
			// the lock is then the reason a restore is refused.
			if _, err := Restore(t.Context(), l, snapshot, RestoreOptions{Reconcile: rec.reconcile}); !errors.Is(err, ErrLockHeld) {
				t.Fatalf("restore beside a holder: %v", err)
			}
			if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("a lock-refused restore left a journal: %v", err)
			}
		})
	}
}

// TestNewerSchemaRefused: a snapshot a newer binary wrote is refused with the
// current database and the data directory unchanged.
func TestNewerSchemaRefused(t *testing.T) {
	l := installFixture(t)
	snapshot := newerSnapshot(t, l)
	before := treeDigest(t, l.Dir)
	rec := &recorder{}
	if _, err := Restore(t.Context(), l, snapshot, rec.options()); !errors.Is(err, ErrSnapshotNewer) {
		t.Fatalf("restore of a newer snapshot: %v", err)
	}
	if got := treeDigest(t, l.Dir); got != before {
		t.Fatalf("a refused snapshot changed the data directory: %v", treeNames(t, l.Dir))
	}
	if rec.calls != 0 {
		t.Fatal("a refused snapshot was reconciled")
	}
}

// TestStaleWALCannotMix: a row that exists only in the replaced file's log is in
// the recovery copy, never in the restored file, and the log and shared-memory
// files of the replaced file are gone. The log is planted, because SQLite
// checkpoints and unlinks its own when the last connection to the file closes.
func TestStaleWALCannotMix(t *testing.T) {
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	// The install gets a later admin, then a record committed without a
	// checkpoint, so it lives in the replaced file's log.
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	addUser(t, db, "later-admin", "admin")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	conn, err := raw.Conn(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{"PRAGMA journal_mode=wal", "PRAGMA wal_autocheckpoint=0", "INSERT INTO user (username, username_key, password_phc, role, created_at) VALUES ('log-only', 'log-only', 'synthetic', 'admin', 1)"} {
		if _, err := conn.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	// Take the log while the connection still holds it: closing it checkpoints the
	// frames into the database and removes the log, which is why a fixture that
	// only closes a connection plants nothing.
	stale, err := os.ReadFile(l.DB() + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if len(stale) == 0 {
		t.Fatal("the fixture left no log to plant")
	}
	if err := errors.Join(conn.Close(), raw.Close()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(l.DB() + "-wal"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the fixture's log outlived its last close: %v", err)
	}
	if err := os.WriteFile(l.DB()+"-wal", stale, 0o600); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	opts := rec.options()
	opts.fs = osRestoreFS
	// Plant the same log again just before the replacement: the restore's own
	// reads closed their connections and checkpointed the first plant away, and
	// this is the log a stopped write can leave beside the file being replaced.
	opts.fs.beforeReplacement = func() error { return os.WriteFile(l.DB()+"-wal", stale, 0o600) }
	recovery, err := Restore(t.Context(), l, snapshot, opts)
	if err != nil {
		t.Fatal(err)
	}
	restored := users(t, l.DB())
	if contains(restored, "log-only") || contains(restored, "later-admin") || len(restored) != 2 {
		t.Fatalf("restored accounts %v", restored)
	}
	// The planted log was live, so the recovery copy taken through the log holds
	// the row only it had: the refusal is the replacement's, not a log SQLite
	// ignored.
	if !contains(users(t, recovery.RecoveryPath), "log-only") {
		t.Fatalf("the recovery copy missed the replaced file's log: %v", users(t, recovery.RecoveryPath))
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(l.DB() + suffix); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s survived the replacement: %v", suffix, err)
		}
	}
}

func contains(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// TestRestoredFileWAL: the restored file is in WAL mode before any pool uses it.
func TestRestoredFileWAL(t *testing.T) {
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	rec := &recorder{}
	if _, err := Restore(t.Context(), l, snapshot, rec.options()); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var mode string
	if err := db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatal(err)
	}
	if mode != "wal" {
		t.Fatalf("restored journal_mode %q", mode)
	}
	if rec.calls != 1 {
		t.Fatalf("reconciliations: %d", rec.calls)
	}
}

// TestRestoreInterruptBeforeRename: an interruption before the replacement
// resumes by discarding the staged copy and the journal, with the printed
// database still in place and the recovery copy retained.
func TestRestoreInterruptBeforeRename(t *testing.T) {
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	addUser(t, db, "retained-admin", "admin")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	before := users(t, l.DB())
	stop := errors.New("synthetic interruption before the replacement")
	rec := &recorder{}
	opts := rec.options()
	opts.fs = osRestoreFS
	opts.fs.beforeReplacement = func() error { return stop }
	journal, err := Restore(t.Context(), l, snapshot, opts)
	if !errors.Is(err, stop) {
		t.Fatalf("interrupted restore: %v", err)
	}
	if journal.Phase != PhaseBeforeReplace || journal.RecoverySHA256 == "" {
		t.Fatalf("journal %+v", journal)
	}
	if got := users(t, l.DB()); len(got) != len(before) {
		t.Fatalf("an interrupted restore replaced the database: %v", got)
	}
	recovery, err := Resume(t.Context(), l, rec.options())
	if err != nil {
		t.Fatal(err)
	}
	if recovery.Phase != PhaseBeforeReplace {
		t.Fatalf("resumed %+v", recovery)
	}
	if rec.calls != 0 {
		t.Fatal("discarding a journal reconciled")
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the journal survived: %v", err)
	}
	if _, err := os.Lstat(l.RestoreStaged()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the staged copy survived: %v", err)
	}
	if sum, err := fileSum(journal.RecoveryPath); err != nil || sum != journal.RecoverySHA256 {
		t.Fatalf("the recovery copy was not retained: %v", err)
	}
	if got := users(t, l.DB()); len(got) != len(before) {
		t.Fatalf("discarding a journal changed the database: %v", got)
	}
}

// TestRestoreRefusesPendingJournal: a second restore over the journal an
// interrupted one left is refused with its own reason, and neither the staged
// copy nor any other byte of the data directory moves.
func TestRestoreRefusesPendingJournal(t *testing.T) {
	for _, c := range []struct {
		name  string
		phase Phase
		seam  func(*restoreFS)
	}{
		{"before the replacement", PhaseBeforeReplace, func(f *restoreFS) { f.beforeReplacement = func() error { return errPending } }},
		{"at the reconciliation", PhaseReconcile, func(f *restoreFS) { f.afterReplacement = func() error { return errPending } }},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := installFixture(t)
			snapshot := snapshotOf(t, l)
			opts := (&recorder{}).options()
			opts.fs = osRestoreFS
			c.seam(&opts.fs)
			if _, err := Restore(t.Context(), l, snapshot, opts); !errors.Is(err, errPending) {
				t.Fatalf("interrupted restore: %v", err)
			}
			before := treeDigest(t, l.Dir)
			_, err := Restore(t.Context(), l, snapshot, (&recorder{}).options())
			if !errors.Is(err, ErrRestoreInProgress) {
				t.Fatalf("a second restore over a pending journal: %v", err)
			}
			if !bytes.Contains([]byte(err.Error()), []byte("restore_in_progress")) {
				t.Fatalf("the refusal did not name its reason: %v", err)
			}
			if after := treeDigest(t, l.Dir); after != before {
				t.Fatalf("a refused restore changed the data directory: %s, want %s", after, before)
			}
		})
	}
}

// errPending stands in for a crash that leaves the journal behind.
var errPending = errors.New("synthetic interruption")

// TestRestoreInterruptAfterRename: an interruption after the replacement resumes
// the reconciliation from the journal, so the epoch advances and the journal is
// removed only once the write committed.
func TestRestoreInterruptAfterRename(t *testing.T) {
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	addUser(t, db, "retained-admin", "admin")
	epochBefore := 0
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		installation, err := storedb.New(tx).GetInstallation(t.Context())
		epochBefore = int(installation.RestoreEpoch)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("synthetic interruption after the replacement")
	rec := &recorder{}
	opts := rec.options()
	opts.fs = osRestoreFS
	opts.fs.afterReplacement = func() error { return stop }
	journal, err := Restore(t.Context(), l, snapshot, opts)
	if !errors.Is(err, stop) {
		t.Fatalf("interrupted restore: %v", err)
	}
	if journal.Phase != PhaseReconcile {
		t.Fatalf("journal phase %q", journal.Phase)
	}
	if rec.calls != 0 {
		t.Fatal("the interrupted restore reconciled")
	}
	// Nothing is applied before the journal says the replacement is committed.
	if got := users(t, l.DB()); contains(got, "retained-admin") {
		t.Fatalf("the replaced file kept an account the snapshot never had: %v", got)
	}
	if journal.Epoch <= int64(epochBefore) {
		t.Fatalf("the journal epoch %d did not advance past %d", journal.Epoch, epochBefore)
	}
	if _, err := Resume(t.Context(), l, rec.options()); err != nil {
		t.Fatal(err)
	}
	if rec.calls != 1 || rec.epoch != journal.Epoch {
		t.Fatalf("resume reconciled %d times at epoch %d, want 1 at %d", rec.calls, rec.epoch, journal.Epoch)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the journal survived the resume: %v", err)
	}
}

func TestJournalCodec(t *testing.T) {
	legacy := Recovery{Phase: PhaseBeforeReplace, SnapshotSHA256: strings.Repeat("a", 64), Epoch: 1}
	body, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeJournal(body)
	if err != nil || got.KindOf() != JournalKindLegacy || got.Phase != PhaseBeforeReplace {
		t.Fatalf("legacy codec = %+v, %v", got, err)
	}
	arm := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-1", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
	}}
	body, err = json.Marshal(arm)
	if err != nil {
		t.Fatal(err)
	}
	got, err = decodeJournal(body)
	if err != nil || got.KindOf() != JournalKindSourceCopy || got.SourceCopy.OperationID != "op-1" {
		t.Fatalf("source-copy codec = %+v, %v", got, err)
	}
	// Unknown fields, a mismatched arm and an over-bound record are refused.
	if _, err := decodeJournal([]byte(`{"phase":"before-replacement","unknown":true}`)); !errors.Is(err, ErrJournalInvalid) {
		t.Fatalf("unknown field error = %v", err)
	}
	if _, err := decodeJournal([]byte(`{"kind":"source-copy","phase":"before-replacement","snapshot_sha256":"x"}`)); !errors.Is(err, ErrJournalInvalid) {
		t.Fatalf("source-copy with legacy fields error = %v", err)
	}
	if _, err := decodeJournal([]byte(`{"kind":"legacy","phase":"before-replacement","source_copy":{"operation_id":"x"}}`)); !errors.Is(err, ErrJournalKind) {
		t.Fatalf("legacy with arm error = %v", err)
	}
	if _, err := decodeJournal([]byte(strings.Repeat("x", MaxJournalBytes+1))); !errors.Is(err, ErrJournalInvalid) {
		t.Fatalf("over-bound error = %v", err)
	}
}

func TestJournalDispatch(t *testing.T) {
	if kind, err := Dispatch(Recovery{Phase: PhaseReconcile}); err != nil || kind != JournalKindLegacy {
		t.Fatalf("legacy dispatch = %q, %v", kind, err)
	}
	if kind, err := Dispatch(Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op", Phase: SourceCopyPhaseValidate, BoundaryID: "b",
	}}); err != nil || kind != JournalKindSourceCopy {
		t.Fatalf("source-copy dispatch = %q, %v", kind, err)
	}
	if _, err := Dispatch(Recovery{Kind: "other"}); !errors.Is(err, ErrJournalKind) {
		t.Fatalf("unknown kind error = %v", err)
	}
	if _, err := Dispatch(Recovery{Kind: JournalKindSourceCopy}); !errors.Is(err, ErrJournalInvalid) {
		t.Fatalf("missing arm error = %v", err)
	}
}

func TestSourceCopyJournalPhaseMachine(t *testing.T) {
	for _, phase := range []string{SourceCopyPhaseClassify, SourceCopyPhaseProject, SourceCopyPhaseValidate, SourceCopyPhasePublish, SourceCopyPhaseRetire} {
		arm := SourceCopyRecovery{OperationID: "op", Phase: phase, BoundaryID: "movie001.source_copy." + phase, Reason: "none"}
		if err := arm.Validate(); err != nil {
			t.Fatalf("phase %q: %v", phase, err)
		}
	}
	for _, bad := range []string{"", "done", "BEFORE-REPLACEMENT"} {
		if err := (SourceCopyRecovery{OperationID: "op", Phase: bad, BoundaryID: "b"}).Validate(); !errors.Is(err, ErrJournalInvalid) {
			t.Fatalf("phase %q error = %v", bad, err)
		}
	}
}

func TestSourceCopyJournalRecovery(t *testing.T) {
	dir := t.TempDir()
	l := Layout{Dir: dir}
	record := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-recover", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
		OldDigest: strings.Repeat("a", 64), NewDigest: strings.Repeat("b", 64), Holders: []string{"holder-1"},
	}}
	if err := writeJournal(osRestoreFS, l, record); err != nil {
		t.Fatal(err)
	}
	read, ok, err := readJournal(osRestoreFS, l)
	if err != nil || !ok || read.KindOf() != JournalKindSourceCopy || read.SourceCopy.OperationID != "op-recover" {
		t.Fatalf("read source-copy journal = %+v %v %v", read, ok, err)
	}
	// A legacy journal still resumes through the legacy path unchanged.
	legacy := Recovery{Phase: PhaseBeforeReplace, SnapshotSHA256: strings.Repeat("c", 64), RecoveryPath: "x", Epoch: 2}
	if err := writeJournal(osRestoreFS, l, legacy); err != nil {
		t.Fatal(err)
	}
	read, ok, err = readJournal(osRestoreFS, l)
	if err != nil || !ok || read.KindOf() != JournalKindLegacy {
		t.Fatalf("read legacy journal = %+v %v %v", read, ok, err)
	}
}

func TestSourceCopyJournalConsumer(t *testing.T) {
	dir := t.TempDir()
	l := Layout{Dir: dir}
	if err := writeJournal(osRestoreFS, l, Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-consumer", Phase: SourceCopyPhasePublish, BoundaryID: "movie001.source_copy.publish",
	}}); err != nil {
		t.Fatal(err)
	}
	read, ok, err := readJournal(osRestoreFS, l)
	if err != nil || !ok {
		t.Fatalf("consumer read = %v %v", ok, err)
	}
	kind, err := Dispatch(read)
	if err != nil || kind != JournalKindSourceCopy {
		t.Fatalf("consumer dispatch = %q, %v", kind, err)
	}
	if read.Phase != "" || read.SnapshotSHA256 != "" || read.RecoveryPath != "" {
		t.Fatal("a source-copy record supplied legacy replacement fields")
	}
}

// TestAbsentKindSourceCopyArmRefused proves an absent journal kind is legacy
// only: the presence of a source-copy arm is refused instead of guessed at.
func TestAbsentKindSourceCopyArmRefused(t *testing.T) {
	arm := &SourceCopyRecovery{OperationID: "op", Phase: SourceCopyPhaseProject, BoundaryID: "b"}
	if _, err := Dispatch(Recovery{SourceCopy: arm}); !errors.Is(err, ErrJournalKind) {
		t.Fatalf("absent kind with arm = %v, want kind misdispatch", err)
	}
	if kind, err := Dispatch(Recovery{Phase: PhaseReconcile, SnapshotSHA256: "x"}); err != nil || kind != JournalKindLegacy {
		t.Fatalf("absent kind legacy = %q, %v", kind, err)
	}
}

// TestJournalOverBoundRefusedBeforeDecode proves the journal is bounded through
// the read seam, so an oversized file never reaches the decoder whole.
func TestJournalOverBoundRefusedBeforeDecode(t *testing.T) {
	dir := t.TempDir()
	l := Layout{Dir: dir}
	if err := os.WriteFile(l.Journal(), bytes.Repeat([]byte("x"), MaxJournalBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	var seen int64 = -1
	fsys := osRestoreFS
	fsys.readFile = func(path string, max int64) ([]byte, error) {
		seen = max
		return readBoundedFile(path, max)
	}
	if _, _, err := readJournal(fsys, l); !errors.Is(err, ErrJournalInvalid) {
		t.Fatalf("over-bound journal = %v, want invalid record", err)
	}
	if seen != MaxJournalBytes {
		t.Fatalf("read bound = %d, want %d", seen, MaxJournalBytes)
	}
}

// TestSourceCopyResumeDispatchesHandler proves Resume sends a typed source-copy
// record to its handler, keeps it out of the legacy machine and clears it only
// after the handler finished.
func TestSourceCopyResumeDispatchesHandler(t *testing.T) {
	dir := t.TempDir()
	l := Layout{Dir: dir}
	record := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-resume", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
	}}
	if err := writeJournal(osRestoreFS, l, record); err != nil {
		t.Fatal(err)
	}
	var handled Recovery
	opts := RestoreOptions{
		Reconcile: (&recorder{}).reconcile,
		SourceCopy: func(_ context.Context, _ Layout, r Recovery) error {
			handled = r
			if _, err := os.Lstat(l.Journal()); err != nil {
				t.Fatalf("journal removed before the handler ran: %v", err)
			}
			return nil
		},
	}
	out, err := Resume(t.Context(), l, opts)
	if err != nil {
		t.Fatal(err)
	}
	if out.KindOf() != JournalKindSourceCopy || handled.SourceCopy == nil || handled.SourceCopy.OperationID != "op-resume" {
		t.Fatalf("resume = %+v handled = %+v", out, handled)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal after resume = %v, want removed", err)
	}
}

// TestSourceCopyResumeRefusesWithoutHandler proves a composed installation never
// discards a source-copy record it cannot finish.
func TestSourceCopyResumeRefusesWithoutHandler(t *testing.T) {
	dir := t.TempDir()
	l := Layout{Dir: dir}
	if err := writeJournal(osRestoreFS, l, Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-refuse", Phase: SourceCopyPhaseValidate, BoundaryID: "b",
	}}); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(t.Context(), l, RestoreOptions{Reconcile: (&recorder{}).reconcile}); !errors.Is(err, ErrSourceCopyUnavailable) {
		t.Fatalf("resume without a handler = %v", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("a refused resume removed the journal: %v", err)
	}
}

// TestPublishSourceCopyWritesAndClearsJournal proves the production writer
// records the operation before the projection, advances it to retire, and
// clears it only after the residue-refusing publication succeeded.
func TestPublishSourceCopyWritesAndClearsJournal(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	l := Layout{Dir: dir}
	working := l.SourceCopyWorking()
	final := l.SourceCopyFinal()
	db, err := sql.Open("sqlite", working)
	if err != nil {
		t.Fatal(err)
	}
	const marker = "publish-classified-source"
	for _, q := range []string{
		`CREATE TABLE source_row (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
		`CREATE TABLE independent (id INTEGER PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO source_row (body) VALUES ('` + marker + `')`,
		`INSERT INTO independent (value) VALUES ('keep')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	record := Recovery{SourceCopy: &SourceCopyRecovery{
		OperationID: "op-publish", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
	}}
	if err := PublishSourceCopy(ctx, l, []string{marker}, record, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM source_row`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The writer publishes to the layout's final path, never an arbitrary one.
	if _, err := os.Lstat(final); err != nil {
		t.Fatalf("final at the layout path: %v", err)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal after publication = %v, want removed", err)
	}
	if err := ScanSourceResidue(RetainedSourceCopyArtifacts(final), marker); err != nil {
		t.Fatalf("final residue = %v", err)
	}
	// The working copy and every sidecar it owns are retired after the final is
	// durable; leaving the source-bearing staging copy is not a completed retire.
	if got, err := os.ReadFile(working); err == nil && strings.Contains(string(got), marker) {
		t.Fatal("the working copy still holds the classified marker")
	}
	for _, artifact := range RetainedSourceCopyArtifacts(working) {
		if _, err := os.Lstat(artifact); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("working artifact %s survived publication", filepath.Base(artifact))
		}
	}
	// The writer and the resume handler agree on l.SourceCopyFinal(): a retire
	// record naming the digest of that path finishes on the published file.
	digest, err := fileSum(final)
	if err != nil {
		t.Fatal(err)
	}
	retire := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-agree", Phase: SourceCopyPhaseRetire, BoundaryID: "movie001.source_copy.retire", NewDigest: digest,
	}}
	if err := FinishSourceCopy(ctx, l, retire); err != nil {
		t.Fatalf("finish on the layout final: %v", err)
	}
	if _, err := os.Lstat(final); err != nil {
		t.Fatalf("the layout final was removed: %v", err)
	}
	// An empty or blank marker set would publish unscanned bytes: the writer
	// refuses before it records the journal or writes the final.
	t.Run("empty_markers", func(t *testing.T) {
		for _, markers := range [][]string{nil, {""}, {"ok", ""}} {
			dir := t.TempDir()
			l := Layout{Dir: dir}
			record := Recovery{SourceCopy: &SourceCopyRecovery{
				OperationID: "op-empty", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
			}}
			if err := PublishSourceCopy(ctx, l, markers, record, nil); !errors.Is(err, ErrSourceCopyMismatch) {
				t.Fatalf("markers %q = %v, want ErrSourceCopyMismatch", markers, err)
			}
			for _, path := range []string{l.Journal(), l.SourceCopyFinal()} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("markers %q wrote %s", markers, filepath.Base(path))
				}
			}
		}
	})
	// A project callback that fails after the journal write leaves the operation
	// unknown: the journal names the project phase, the final was never published
	// and the working copy is kept for recovery.
	t.Run("project_failure_retains_journal", func(t *testing.T) {
		dir := t.TempDir()
		l := Layout{Dir: dir}
		working := l.SourceCopyWorking()
		db, err := sql.Open("sqlite", working)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`CREATE TABLE source_row (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
			`INSERT INTO source_row (body) VALUES ('` + marker + `')`,
		} {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		record := Recovery{SourceCopy: &SourceCopyRecovery{
			OperationID: "op-project-failure", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
		}}
		sentinel := errors.New("project refused")
		if err := PublishSourceCopy(ctx, l, []string{marker}, record, func(*sql.Tx) error {
			return sentinel
		}); !errors.Is(err, sentinel) {
			t.Fatalf("failed project = %v, want %v", err, sentinel)
		}
		if _, err := os.Lstat(l.SourceCopyFinal()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a failed project published %s", filepath.Base(l.SourceCopyFinal()))
		}
		got, ok, err := readJournal(osRestoreFS, l)
		if err != nil || !ok {
			t.Fatalf("journal after failed project = %v, %v; want retained", ok, err)
		}
		if got.Kind != JournalKindSourceCopy || got.SourceCopy == nil || got.SourceCopy.UnknownOf != SourceCopyPhaseProject {
			t.Fatalf("retained journal = %+v, want source-copy unknown_of=%s", got, SourceCopyPhaseProject)
		}
		if info, err := os.Lstat(working); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("a failed project removed the working copy: %v", err)
		}
	})
}

// TestPublishSourceCopyPreflight proves the writer refuses before the journal
// when the working copy is missing or the final already exists, so a retry after
// a successful publication cannot record a fresh unknown_of=project journal.
func TestPublishSourceCopyPreflight(t *testing.T) {
	ctx := t.Context()
	const marker = "preflight-classified-source"
	newRecord := func() Recovery {
		return Recovery{SourceCopy: &SourceCopyRecovery{
			OperationID: "op-preflight", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
		}}
	}
	seedWorking := func(t *testing.T, working string) {
		t.Helper()
		db, err := sql.Open("sqlite", working)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		for _, q := range []string{
			`CREATE TABLE source_row (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
			`INSERT INTO source_row (body) VALUES ('` + marker + `')`,
		} {
			if _, err := db.ExecContext(ctx, q); err != nil {
				t.Fatal(err)
			}
		}
	}
	project := func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM source_row`)
		return err
	}

	t.Run("missing_working", func(t *testing.T) {
		dir := t.TempDir()
		l := Layout{Dir: dir}
		if err := PublishSourceCopy(ctx, l, []string{marker}, newRecord(), project); !errors.Is(err, ErrSourceCopyPreflight) {
			t.Fatalf("missing working copy = %v, want ErrSourceCopyPreflight", err)
		}
		for _, path := range []string{l.Journal(), l.SourceCopyFinal(), l.SourceCopyWorking()} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a refused preflight wrote %s", filepath.Base(path))
			}
		}
	})

	t.Run("retry_after_publication", func(t *testing.T) {
		dir := t.TempDir()
		l := Layout{Dir: dir}
		seedWorking(t, l.SourceCopyWorking())
		if err := PublishSourceCopy(ctx, l, []string{marker}, newRecord(), project); err != nil {
			t.Fatal(err)
		}
		before, err := fileSum(l.SourceCopyFinal())
		if err != nil {
			t.Fatal(err)
		}
		// Isolate the final-exists branch: the second call sees a ready working
		// copy, so only the existing replacement can refuse it.
		seedWorking(t, l.SourceCopyWorking())
		workingBefore, err := fileSum(l.SourceCopyWorking())
		if err != nil {
			t.Fatal(err)
		}
		if err := PublishSourceCopy(ctx, l, []string{marker}, newRecord(), project); !errors.Is(err, ErrSourceCopyPreflight) {
			t.Fatalf("retry after publication = %v, want ErrSourceCopyPreflight", err)
		}
		if _, err := os.Lstat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused retry wrote a journal: %v", err)
		}
		workingAfter, err := fileSum(l.SourceCopyWorking())
		if err != nil {
			t.Fatalf("a refused retry removed the working copy: %v", err)
		}
		if workingAfter != workingBefore {
			t.Fatalf("a refused retry changed the working copy: %s, want %s", workingAfter, workingBefore)
		}
		after, err := fileSum(l.SourceCopyFinal())
		if err != nil {
			t.Fatal(err)
		}
		if after != before {
			t.Fatalf("a refused retry changed the final: %s, want %s", after, before)
		}
	})

	t.Run("non_regular", func(t *testing.T) {
		dir := t.TempDir()
		l := Layout{Dir: dir}
		if err := os.Mkdir(l.SourceCopyWorking(), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := PublishSourceCopy(ctx, l, []string{marker}, newRecord(), project); !errors.Is(err, ErrSourceCopyPreflight) {
			t.Fatalf("non-regular working copy = %v, want ErrSourceCopyPreflight", err)
		}
		for _, path := range []string{l.Journal(), l.SourceCopyFinal()} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("a refused preflight wrote %s", filepath.Base(path))
			}
		}
		if info, err := os.Lstat(l.SourceCopyWorking()); err != nil || !info.IsDir() {
			t.Fatalf("a refused preflight changed the working artifact: %v", err)
		}
	})
}

// TestSourceCopyResumeRefusesRetainedResidue proves a resume never finishes a
// final that still has an owned sidecar: the publication outcome stays unknown
// and the journal is retained.
func TestSourceCopyResumeRefusesRetainedResidue(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	l := Layout{Dir: dir}
	const marker = "retained-final-sidecar-source"
	working := l.SourceCopyWorking()
	final := l.SourceCopyFinal()
	db, err := sql.Open("sqlite", working)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE source_row (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
		`INSERT INTO source_row (body) VALUES ('` + marker + `')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ProjectSourceCopy(ctx, working, final, []string{marker}, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM source_row`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	digest, err := fileSum(final)
	if err != nil {
		t.Fatal(err)
	}
	retire := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-retained-residue", Phase: SourceCopyPhaseRetire, BoundaryID: "movie001.source_copy.retire", NewDigest: digest,
	}}
	if err := writeJournal(osRestoreFS, l, retire); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(final+"-journal", []byte(marker), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := FinishSourceCopy(ctx, l, retire); !errors.Is(err, ErrSourceCopyUnknown) {
		t.Fatalf("finish over retained residue = %v, want ErrSourceCopyUnknown", err)
	}
	opts := RestoreOptions{Reconcile: (&recorder{}).reconcile, SourceCopy: FinishSourceCopy}
	if _, err := Resume(ctx, l, opts); !errors.Is(err, ErrSourceCopyUnknown) {
		t.Fatalf("resume over retained residue = %v, want ErrSourceCopyUnknown", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("a refused resume removed the journal: %v", err)
	}
}

// TestSourceCopyCrashBoundary proves the durable retire record and its unknown
// predecessor: a retire record whose final matches the recorded digest retires
// the working copy, while a record that stopped before the retire write is
// retained as an explicit unknown outcome.
func TestSourceCopyCrashBoundary(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	l := Layout{Dir: dir}
	const marker = "crash-boundary-source"

	working := l.SourceCopyWorking()
	final := l.SourceCopyFinal()
	db, err := sql.Open("sqlite", working)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`CREATE TABLE source_row (id INTEGER PRIMARY KEY, body TEXT NOT NULL)`,
		`CREATE TABLE independent (id INTEGER PRIMARY KEY, value TEXT NOT NULL)`,
		`INSERT INTO source_row (body) VALUES ('` + marker + `')`,
		`INSERT INTO independent (value) VALUES ('keep')`,
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if err := ProjectSourceCopy(ctx, working, final, []string{marker}, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM source_row`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	digest, err := fileSum(final)
	if err != nil {
		t.Fatal(err)
	}
	retire := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-retire", Phase: SourceCopyPhaseRetire, BoundaryID: "movie001.source_copy.retire", NewDigest: digest,
	}}
	if err := writeJournal(osRestoreFS, l, retire); err != nil {
		t.Fatal(err)
	}
	if err := FinishSourceCopy(ctx, l, retire); err != nil {
		t.Fatalf("finish a retire record: %v", err)
	}
	for _, artifact := range RetainedSourceCopyArtifacts(working) {
		if _, err := os.Lstat(artifact); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("working artifact %s survived the retire", filepath.Base(artifact))
		}
	}
	if _, err := os.Lstat(final); err != nil {
		t.Fatalf("the final replacement was removed: %v", err)
	}

	// A crash after the projection but before the retire write leaves the
	// operation's outcome unknown: the journal, final and working copy are kept.
	unknown := Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
		OperationID: "op-unknown", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
		UnknownOf: SourceCopyPhaseProject, NewDigest: digest,
	}}
	if err := writeJournal(osRestoreFS, l, unknown); err != nil {
		t.Fatal(err)
	}
	if err := FinishSourceCopy(ctx, l, unknown); !errors.Is(err, ErrSourceCopyUnknown) {
		t.Fatalf("unknown publication outcome = %v, want ErrSourceCopyUnknown", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("the unknown journal was removed: %v", err)
	}
	if _, err := os.Lstat(final); err != nil {
		t.Fatalf("the unknown final was removed: %v", err)
	}
}

// TestDispatchRestoreKind proves a new restore writer may name its kind
// explicitly while an absent kind stays the legacy restore.
func TestDispatchRestoreKind(t *testing.T) {
	r := Recovery{Kind: JournalKindRestore, Phase: PhaseReconcile, SnapshotSHA256: strings.Repeat("a", 64)}
	if kind, err := Dispatch(r); err != nil || kind != JournalKindRestore {
		t.Fatalf("kind restore dispatch = %q, %v", kind, err)
	}
	if _, err := Dispatch(Recovery{Kind: JournalKindRestore, Phase: PhaseReconcile, SourceCopy: &SourceCopyRecovery{OperationID: "op", Phase: SourceCopyPhaseProject, BoundaryID: "b"}}); !errors.Is(err, ErrJournalKind) {
		t.Fatalf("kind restore with source arm = %v, want kind misdispatch", err)
	}
	if kind, err := Dispatch(Recovery{Phase: PhaseReconcile, SnapshotSHA256: "x"}); err != nil || kind != JournalKindLegacy {
		t.Fatalf("absent kind legacy = %q, %v", kind, err)
	}
}

// TestRestoreClientConfigReceiptKeys proves a restored installation exposes its
// retained client.config receipt key inventory, and refuses a restored file whose
// expected receipt no longer decodes.
func TestRestoreClientConfigReceiptKeys(t *testing.T) {
	l := installFixture(t)
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var installation string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	scope := storedb.ClientConfigRequestScope{
		InstallationID:           installation,
		SubjectKey:               strings.Repeat("a", 64),
		SubjectKind:              "local_bypass",
		SubjectBypassScopeDigest: sql.NullString{String: strings.Repeat("b", 64), Valid: true},
		Mode:                     "create",
		ClientID:                 "cinema",
		RequestID:                strings.Repeat("c", 32),
	}
	scopeDigest, dedupe, err := storedb.ClientConfigRequestDigests(scope)
	if err != nil {
		t.Fatal(err)
	}
	params, err := storedb.EncodeClientConfigReceiptParams(storedb.ClientConfigReceiptParams{
		Scope: scope, ConfigRevision: 1, SchemaID: "qbittorrent.qbittorrent", SchemaRevision: 1,
		SchemaDigest: strings.Repeat("d", 64), RequestScopeDigest: scopeDigest,
		PayloadDigest: strings.Repeat("e", 64), DigestKeyID: strings.Repeat("f", 64),
		ConfigDigest: strings.Repeat("1", 64), SecretBindingsDigest: strings.Repeat("2", 64), CommittedAt: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, _, err := store.EnqueueJob(t.Context(), tx, store.JobIntent{
			Kind: storedb.ClientConfigKind, Class: store.JobRequired, Lane: store.JobBackground,
			DedupeKey: dedupe, ConcurrencyKey: "client.config:" + strings.Repeat("3", 64),
			Params: params, MaxAttempts: 1, DueAt: 1,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	snapshot := snapshotOf(t, l)
	rec := &recorder{}
	if _, err := Restore(t.Context(), l, snapshot, rec.options()); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	keys, err := ClientConfigReceiptKeyIDs(t.Context(), restored)
	if err != nil || !slices.Equal(keys, []string{strings.Repeat("f", 64)}) {
		t.Fatalf("restored receipt keys = %v, %v", keys, err)
	}
	if err := restored.Close(); err != nil {
		t.Fatal(err)
	}

	raw, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(), `UPDATE job SET params = '{}' WHERE kind = 'client.config'`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	corrupt := snapshotOf(t, l)
	rec = &recorder{}
	if _, err := Restore(t.Context(), l, corrupt, rec.options()); err == nil || !strings.Contains(err.Error(), "client.config receipt") {
		t.Fatalf("restore of a malformed receipt = %v, want its damaged-inventory refusal", err)
	}
}

// TestRestoreImportedHistory proves a loaded restore keeps the complete imported
// history row, its plural mappings and the native arm instead of rebuilding or
// dropping the activity population.
func TestRestoreImportedHistory(t *testing.T) {
	l := installFixture(t)
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		res, err := tx.ExecContext(t.Context(), `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO download_history
			(kind, title_id, native_operation_id, event_key, event_time, observed_at, detail, created_at)
			VALUES ('native_operation', ?, 1, 'native:1', 10, 10, '{}', 10)`, titleID); err != nil {
			return err
		}
		res, err = tx.ExecContext(t.Context(), `INSERT INTO download_history
			(kind, title_id, imported_identity, imported_material, event_key, event_time, observed_at,
			 indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at)
			VALUES ('imported_source', ?, 'event-1', 'material-1', 'imported:event-1', 20, 20,
			'News', '{"id":"hd-1080p","revision":2,"family":"movie","representation":"canonical","contractDigest":"`+strings.Repeat("a", 64)+`","provenance":{"owner":"local","source":"manual","sourceId":"p-1"}}',
			'standard', '["slotId"]',
			'{"origin":{"source":"manual","sourceId":"event-1","sourceRevision":"7"},"release":{"title":"The Matrix","year":1999,"quality":"Bluray-1080p","protocol":"torrent","indexerName":"News"},"download":{"client":"cinema","clientItemId":"item-1","contentPath":"/downloads/matrix"},"mappings":[{"filePath":"matrix.mkv","evidence":"source"}],"outcome":"imported","retentionRoute":"standard","retainedNulls":["slotId"]}', 20)`, titleID)
		if err != nil {
			return err
		}
		historyID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO download_history_mapping
			(history_id, ordinal, episode_id, required_part_id, file_path, evidence)
			VALUES (?, 0, NULL, NULL, 'matrix.mkv', 'source')`, historyID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, l)
	rec := &recorder{}
	if _, err := Restore(t.Context(), l, snapshot, rec.options()); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if err := restored.Read(t.Context(), func(tx *sql.Tx) error {
		var native, imported, mappings int
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM download_history WHERE kind = 'native_operation'`).Scan(&native); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM download_history WHERE kind = 'imported_source' AND imported_material = 'material-1'`).Scan(&imported); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM download_history_mapping`).Scan(&mappings); err != nil {
			return err
		}
		if native != 1 || imported != 1 || mappings != 1 {
			t.Fatalf("restored history = native %d imported %d mappings %d", native, imported, mappings)
		}
		// The complete imported body survives, not just its identity columns.
		var detail string
		var indexer, profile, route, nulls string
		if err := tx.QueryRowContext(t.Context(), `SELECT detail, indexer_name, source_profile_binding, retention_route, retained_nulls
			FROM download_history WHERE imported_identity = 'event-1'`).
			Scan(&detail, &indexer, &profile, &route, &nulls); err != nil {
			return err
		}
		if indexer != "News" || route != "standard" || !strings.Contains(nulls, "slotId") {
			t.Fatalf("restored retained columns = %q/%q/%q", indexer, route, nulls)
		}
		if !strings.Contains(profile, `"id":"hd-1080p"`) || !strings.Contains(profile, `"revision":2`) {
			t.Fatalf("restored profile binding = %s", profile)
		}
		for _, want := range []string{
			`"sourceRevision":"7"`, `"quality":"Bluray-1080p"`, `"indexerName":"News"`,
			`"clientItemId":"item-1"`, `"contentPath":"/downloads/matrix"`, `"outcome":"imported"`,
		} {
			if !strings.Contains(detail, want) {
				t.Fatalf("restored detail lacks %s: %s", want, detail)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("SeriesPluralRestore", func(t *testing.T) {
		var seriesTitle, episodeA, episodeB, partA, partB int64
		if err := restored.Write(t.Context(), func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(t.Context(), `INSERT INTO title (metadata_id, kind, name)
				VALUES ('tvdb:9501','series','Restored Show') RETURNING id`).Scan(&seriesTitle); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `INSERT INTO episode (title_id, ord, season, number, air_precision)
				VALUES (?, 1, 1, 1, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeA); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `INSERT INTO episode (title_id, ord, season, number, air_precision)
				VALUES (?, 2, 1, 2, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeB); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `INSERT INTO episode_required_part
				(id, title_id, episode_id, revision, label, evidence) VALUES (5, ?, ?, 1, 'main', '{}') RETURNING id`,
				seriesTitle, episodeA).Scan(&partA); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `INSERT INTO episode_required_part
				(id, title_id, episode_id, revision, label, evidence) VALUES (6, ?, ?, 1, 'main', '{}') RETURNING id`,
				seriesTitle, episodeB).Scan(&partB); err != nil {
				return err
			}
			res, err := tx.ExecContext(t.Context(), `INSERT INTO download_history
				(kind, title_id, imported_identity, imported_material, event_key, event_time, observed_at, detail, created_at)
				VALUES ('imported_source', ?, 'restored-plural', 'material-r', 'restored-plural', 600, 600, '{}', 600)`, seriesTitle)
			if err != nil {
				return err
			}
			historyID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			for ordinal, pair := range [][2]int64{{episodeA, partA}, {episodeB, partB}} {
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO download_history_mapping
					(history_id, ordinal, title_id, episode_id, required_part_id, file_path, evidence)
					VALUES (?, ?, ?, ?, ?, 'show.mkv', 'source')`, historyID, ordinal, seriesTitle, pair[0], pair[1]); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := restored.Close(); err != nil {
			t.Fatal(err)
		}
		againSnapshot := snapshotOf(t, l)
		if _, err := Restore(t.Context(), l, againSnapshot, (&recorder{}).options()); err != nil {
			t.Fatalf("restore plural series: %v", err)
		}
		reopened, err := store.Open(t.Context(), l.DB(), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.Close() })
		if err := reopened.Read(t.Context(), func(tx *sql.Tx) error {
			var rows, titled int
			if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM download_history_mapping WHERE episode_id IN (?, ?)`,
				episodeA, episodeB).Scan(&rows); err != nil {
				return err
			}
			if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM download_history_mapping
				WHERE title_id = ? AND episode_id IN (?, ?) AND required_part_id IN (?, ?)`,
				seriesTitle, episodeA, episodeB, partA, partB).Scan(&titled); err != nil {
				return err
			}
			if rows != 2 || titled != 2 {
				t.Fatalf("restored plural mappings rows=%d titled=%d, want 2/2", rows, titled)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

// removalOptions is the real imported-removal participant over the auth-neutral
// recorder, so the install proof exercises the production capture and
// reconciliation without importing a domain owner.
func removalOptions(rec *recorder, seam restoreFS) RestoreOptions {
	opts := rec.options()
	opts.ImportedRemovals = OriginalImportedRemovalRecovery{}
	opts.fs = seam
	return opts
}

// insertImportedRemoval writes one owner-shaped removed imported row and its
// oversized fragment body into the current installation.
func insertImportedRemoval(t *testing.T, l Layout) {
	t.Helper()
	db, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(t.Context(), `INSERT INTO blocklist
		(title_id, release_key, title, protocol, indexer, infohash, reason, origin, state,
		 imported_identity, imported_material, imported_result, imported_relationship, source_header,
		 sealed_at, created_at, removed_at)
		VALUES (NULL, 'imported:old:1', 'The Matrix', 'usenet', '', '', 'imported_rejection', 'imported', 'removed',
		 'old:1', 'material-bytes', 'accepted-result', 'relationship-bytes', '{"profile":"dictionary-1"}',
		 NULL, 20, 30)`); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRowContext(t.Context(), `SELECT id FROM blocklist WHERE imported_identity = 'old:1'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for ordinal := range 20 {
		payload := bytes.Repeat([]byte{byte(ordinal)}, 65536)
		if _, err := db.ExecContext(t.Context(), `INSERT INTO blocklist_imported_chunk (blocklist_id, ordinal, payload)
			VALUES (?, ?, ?)`, id, ordinal, payload); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE blocklist SET sealed_at = 30 WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
}

// TestRestoreImportedRemovals proves a loaded restore carries forward the
// generation-bound current-policy removal overlay from the pinned current copy:
// the older snapshot's active control survives, the later removed imported row is
// restored with its exact material, result, relationship, header and every
// fragment, and no second capture is taken from the replacement.
func TestRestoreImportedRemovals(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	db, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(release_key, title, protocol, indexer, reason, origin, state, created_at)
			VALUES ('native-control', 'Unrelated', 'torrent', '5', 'wrong_movie', 'native', 'active', 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)

	rec := &recorder{}
	if _, err := Restore(ctx, l, snapshot, removalOptions(rec, osRestoreFS)); err != nil {
		t.Fatalf("restore: %v", err)
	}
	restored, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if err := restored.Read(ctx, func(tx *sql.Tx) error {
		var (
			state, material, result, relationship, header string
			sealedAt, removedAt, chunks                   int64
		)
		if err := tx.QueryRowContext(ctx, `SELECT state, imported_material, imported_result,
			imported_relationship, source_header, sealed_at, removed_at FROM blocklist WHERE imported_identity = 'old:1'`).
			Scan(&state, &material, &result, &relationship, &header, &sealedAt, &removedAt); err != nil {
			return err
		}
		if state != "removed" || material != "material-bytes" || result != "accepted-result" ||
			relationship != "relationship-bytes" || header != `{"profile":"dictionary-1"}` ||
			sealedAt != 30 || removedAt != 30 {
			t.Fatalf("restored removal = %q %q %q %q %q %d %d", state, material, result, relationship, header, sealedAt, removedAt)
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist_imported_chunk`).Scan(&chunks); err != nil {
			return err
		}
		if chunks != 20 {
			t.Fatalf("restored chunks = %d", chunks)
		}
		rows, err := tx.QueryContext(ctx, `SELECT ordinal, payload FROM blocklist_imported_chunk ORDER BY ordinal`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var ordinal int
			var payload []byte
			if err := rows.Scan(&ordinal, &payload); err != nil {
				return err
			}
			if !bytes.Equal(payload, bytes.Repeat([]byte{byte(ordinal)}, 65536)) {
				t.Fatalf("fragment %d changed", ordinal)
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		var active, native int
		if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM blocklist WHERE imported_identity = 'old:1' AND state = 'active'),
			(SELECT COUNT(*) FROM blocklist WHERE release_key = 'native-control' AND state = 'active')`).
			Scan(&active, &native); err != nil {
			return err
		}
		if active != 0 || native != 1 {
			t.Fatalf("lifecycle control = active removed %d, active native %d", active, native)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestRecoveryImportedRemovalsResume kills the restore after the replacement and
// before reconciliation, then resumes from the same pinned capture.
func TestRecoveryImportedRemovalsResume(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)

	crash := errors.New("killed after replacement")
	seam := osRestoreFS
	seam.afterReplacement = func() error { return crash }
	rec := &recorder{}
	if _, err := Restore(ctx, l, snapshot, removalOptions(rec, seam)); !errors.Is(err, crash) {
		t.Fatalf("restore = %v, want the injected kill", err)
	}
	// The journal and pinned copy are the fence; the removed row is not yet in
	// the replaced file and an ordinary start must resume, not expose.
	if _, err := Resume(ctx, l, removalOptions(&recorder{}, osRestoreFS)); err != nil {
		t.Fatalf("resume: %v", err)
	}
	restored, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = restored.Close() })
	if err := restored.Read(ctx, func(tx *sql.Tx) error {
		var rows, chunks int
		if err := tx.QueryRowContext(ctx, `SELECT
			(SELECT COUNT(*) FROM blocklist WHERE imported_identity = 'old:1' AND state = 'removed'),
			(SELECT COUNT(*) FROM blocklist_imported_chunk)`).Scan(&rows, &chunks); err != nil {
			return err
		}
		if rows != 1 || chunks != 20 {
			t.Fatalf("resumed rows = %d chunks = %d", rows, chunks)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after resume = %v", err)
	}
}

// TestRestoreImportedRemovalsNeedsParticipant proves a current-policy removal
// overlay without a composed participant refuses before replacement.
func TestRestoreImportedRemovalsNeedsParticipant(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	rec := &recorder{}
	if _, err := Restore(ctx, l, snapshot, rec.options()); !errors.Is(err, ErrImportedRemovalMissing) {
		t.Fatalf("restore without participant = %v", err)
	}
	// A refusal before the replacement leaves the current database authoritative;
	// a before-replace journal is discarded by the next start, never resumed.
	if _, err := os.Lstat(l.Journal()); err == nil {
		raw, err := sql.Open("sqlite", l.DB())
		if err != nil {
			t.Fatal(err)
		}
		var rows int
		if err := raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE imported_identity = 'old:1'`).Scan(&rows); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
		_ = raw.Close()
		if rows != 1 {
			t.Fatalf("a refused restore changed the current rows to %d", rows)
		}
	}
	// The current database still owns the removed row.
	raw, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var rows int
	if err := raw.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE imported_identity = 'old:1'`).Scan(&rows); err != nil {
		t.Fatal(err)
	}
	if rows != 1 {
		t.Fatalf("current rows = %d", rows)
	}
}

// TestRestoreImportedRemovalsRefusesIdentityConflict proves a target row that
// already owns different accepted evidence under the same imported identity is
// refused as its own conflict, never overwritten or reported as a generic stop.
func TestRestoreImportedRemovalsRefusesIdentityConflict(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	raw, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO blocklist
		(release_key, title, protocol, indexer, reason, origin, state,
		 imported_identity, imported_material, imported_result, imported_relationship, source_header,
		 sealed_at, created_at, removed_at)
		VALUES ('imported:old:1', 'Snapshot Title', 'usenet', '', 'imported_rejection', 'imported', 'active',
		 'old:1', 'snapshot-material', 'accepted-result', 'relationship-bytes', '{"profile":"dictionary-1"}',
		 NULL, 20, NULL)`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrImportedRemovalIdentityConflict) {
		t.Fatalf("conflicting target row = %v, want ErrImportedRemovalIdentityConflict", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("a refused identity conflict removed its journal: %v", err)
	}
}

// TestRestoreImportedRemovalsRefusesIncompleteReconcile proves a reconcile that
// cannot write the captured evidence stops with reconcile_incomplete and keeps
// the journal and pinned copy as its fence.
func TestRestoreImportedRemovalsRefusesIncompleteReconcile(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	raw, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TRIGGER synthetic_reconcile_refusal
		BEFORE INSERT ON blocklist_imported_chunk
		BEGIN SELECT RAISE(ABORT, 'synthetic reconcile refusal'); END`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrImportedRemovalIncomplete) {
		t.Fatalf("refused reconcile = %v, want ErrImportedRemovalIncomplete", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("an incomplete reconcile removed its journal: %v", err)
	}
}

// TestRestoreImportedRemovalsWithoutBlocklistTables proves a pinned copy that
// predates the blocklist tables captures an empty manifest and skips the
// reconcile pass instead of re-probing a table the copy never had.
func TestRestoreImportedRemovalsWithoutBlocklistTables(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	raw, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{`DROP TABLE blocklist_imported_chunk`, `DROP TABLE blocklist`} {
		if _, err := raw.ExecContext(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, l)
	rec := &recorder{}
	if _, err := Restore(ctx, l, snapshot, removalOptions(rec, osRestoreFS)); err != nil {
		t.Fatalf("restore from a pre-blocklist copy: %v", err)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after an empty capture = %v", err)
	}
}

// TestRestoreImportedRemovalsResumesAfterCancel proves a cancelled reconcile
// keeps the journal and pinned copy, and the real resume finishes the same
// capture without a second source.
func TestRestoreImportedRemovalsResumesAfterCancel(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	seam := osRestoreFS
	seam.afterReplacement = func() error { return context.Canceled }
	rec := &recorder{}
	if _, err := Restore(ctx, l, snapshot, removalOptions(rec, seam)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled restore = %v", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("cancelled restore removed its journal: %v", err)
	}
	journal, ok, err := readJournal(osRestoreFS, l)
	if err != nil || !ok || journal.ImportedRemovals == nil || journal.ImportedRemovals.RowCount != 1 {
		t.Fatalf("journal capture = %+v, %v", journal.ImportedRemovals, err)
	}
	if _, err := Resume(ctx, l, removalOptions(&recorder{}, osRestoreFS)); err != nil {
		t.Fatalf("resume after cancel: %v", err)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after resume = %v", err)
	}
}

// TestRestoreImportedRemovalsRefusesChangedMiddleFragment corrupts one middle
// fragment of the pinned capture after it was journaled. The manifest no longer
// verifies, so the collision is refused and the journal stays as the fence.
func TestRestoreImportedRemovalsRefusesChangedMiddleFragment(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	seam := osRestoreFS
	seam.afterReplacement = func() error {
		journal, ok, err := readJournal(osRestoreFS, l)
		if err != nil || !ok {
			return err
		}
		raw, err := sql.Open("sqlite", journal.RecoveryPath)
		if err != nil {
			return err
		}
		defer func() { _ = raw.Close() }()
		_, err = raw.ExecContext(ctx, `UPDATE blocklist_imported_chunk SET payload = x'00' WHERE ordinal = 10`)
		return err
	}
	rec := &recorder{}
	if _, err := Restore(ctx, l, snapshot, removalOptions(rec, seam)); !errors.Is(err, ErrImportedRemovalInvalid) {
		t.Fatalf("changed middle fragment = %v", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("refused fragment collision removed its journal: %v", err)
	}
	journal, ok, err := readJournal(osRestoreFS, l)
	if err != nil || !ok {
		t.Fatal(err)
	}
	if _, err := os.Lstat(journal.RecoveryPath); err != nil {
		t.Fatalf("pinned copy after a fragment collision: %v", err)
	}
}

// TestRestoreImportedRemovalsSealsExistingRow proves the existing-row branch
// restores the pinned seal onto a row the snapshot left active and unsealed,
// then accepts an equal seal on a later restore.
func TestRestoreImportedRemovalsSealsExistingRow(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	db, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(release_key, title, protocol, indexer, reason, origin, state,
			 imported_identity, imported_material, imported_result, imported_relationship, source_header,
			 sealed_at, created_at, removed_at)
			VALUES ('imported:old:1', 'The Matrix', 'usenet', '', 'imported_rejection', 'imported', 'active',
			 'old:1', 'material-bytes', 'accepted-result', 'relationship-bytes', '{"profile":"dictionary-1"}',
			 NULL, 20, NULL)`)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// The backup holds the row active and unsealed.
	snapshot := snapshotOf(t, l)

	// The current installation sealed then removed it.
	db, err = store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE blocklist SET sealed_at = 30 WHERE id = ?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE blocklist SET state = 'removed', removed_at = 40
			WHERE id = ? AND state = 'active'`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, osRestoreFS)); err != nil {
		t.Fatalf("restore over an active backup row: %v", err)
	}
	assertRemovalSealed(t, l, id, 30)

	// A second restore over the already removed, sealed result must agree.
	sealedSnapshot := snapshotOf(t, l)
	if _, err := Restore(ctx, l, sealedSnapshot, removalOptions(&recorder{}, osRestoreFS)); err != nil {
		t.Fatalf("restore over an equal removed row: %v", err)
	}
	assertRemovalSealed(t, l, id, 30)
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after the equal-restore pass = %v", err)
	}
}

func assertRemovalSealed(t *testing.T, l Layout, id, want int64) {
	t.Helper()
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var state string
		var sealed, removed sql.NullInt64
		if err := tx.QueryRowContext(t.Context(), `SELECT state, sealed_at, removed_at FROM blocklist WHERE id = ?`, id).
			Scan(&state, &sealed, &removed); err != nil {
			return err
		}
		if state != "removed" || !sealed.Valid || sealed.Int64 != want || !removed.Valid {
			t.Fatalf("existing-row removal = %s sealed=%v removed=%v", state, sealed, removed)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestRestoreLeafFaultsKeepDurablePrefix injects each filesystem leaf the
// restore journal crosses. A fault leaves either a complete journal naming the
// durable prefix or no journal, never a fabricated acknowledgement.
func TestRestoreLeafFaultsKeepDurablePrefix(t *testing.T) {
	ctx := t.Context()
	injected := errors.New("injected restore leaf fault")
	cases := []struct {
		name        string
		wantJournal bool
		inject      func(l Layout, seam *restoreFS)
	}{
		{"copy file sync", true, func(l Layout, seam *restoreFS) {
			base := seam.syncFile
			seam.syncFile = func(path string) error {
				if strings.HasPrefix(path, l.RecoveryDir()) {
					return injected
				}
				return base(path)
			}
		}},
		{"copy dir sync", true, func(l Layout, seam *restoreFS) {
			base := seam.syncDir
			seam.syncDir = func(path string) error {
				if path == l.RecoveryDir() {
					return injected
				}
				return base(path)
			}
		}},
		{"journal file sync", false, func(l Layout, seam *restoreFS) {
			base := seam.syncFile
			seam.syncFile = func(path string) error {
				if path == l.Journal()+".tmp" {
					return injected
				}
				return base(path)
			}
		}},
		{"journal write before recovery", false, func(l Layout, seam *restoreFS) {
			base := seam.writeFile
			seam.writeFile = func(name string, data []byte, perm fs.FileMode) error {
				if name == l.Journal()+".tmp" {
					return injected
				}
				return base(name, data, perm)
			}
		}},
		{"journal write after recovery", true, func(l Layout, seam *restoreFS) {
			base := seam.writeFile
			writes := 0
			seam.writeFile = func(name string, data []byte, perm fs.FileMode) error {
				if name == l.Journal()+".tmp" {
					writes++
					if writes == 2 {
						return injected
					}
				}
				return base(name, data, perm)
			}
		}},
		{"journal rename", false, func(l Layout, seam *restoreFS) {
			base := seam.rename
			seam.rename = func(oldpath, newpath string) error {
				if oldpath == l.Journal()+".tmp" {
					return injected
				}
				return base(oldpath, newpath)
			}
		}},
		{"journal dir sync", true, func(l Layout, seam *restoreFS) {
			base := seam.syncDir
			fired := false
			seam.syncDir = func(path string) error {
				if path == l.Dir && !fired {
					fired = true
					return injected
				}
				return base(path)
			}
		}},
		{"replacement rename", true, func(l Layout, seam *restoreFS) {
			base := seam.rename
			seam.rename = func(oldpath, newpath string) error {
				if oldpath == l.RestoreStaged() && newpath == l.DB() {
					return injected
				}
				return base(oldpath, newpath)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := installFixture(t)
			snapshot := snapshotOf(t, l)
			seam := osRestoreFS
			tc.inject(l, &seam)
			opts := (&recorder{}).options()
			opts.fs = seam
			if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, injected) {
				t.Fatalf("restore = %v, want the injected fault", err)
			}
			if _, ok, err := readJournal(osRestoreFS, l); err != nil || ok != tc.wantJournal {
				t.Fatalf("journal after %s = %v, %v", tc.name, ok, err)
			}
			// The current installation is still the authority after a fault.
			if names := users(t, l.DB()); len(names) != 2 {
				t.Fatalf("current accounts after %s = %v", tc.name, names)
			}
			if _, err := Resume(ctx, l, (&recorder{}).options()); err != nil {
				t.Fatalf("resume after %s: %v", tc.name, err)
			}
			if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("journal after resuming %s = %v", tc.name, err)
			}
		})
	}
}

// overBoundRemovals publishes one manifest past the recorded capture limits so
// the install gate can refuse it before any production row is captured.
type overBoundRemovals struct {
	manifest ImportedRemovalManifest
}

func (o overBoundRemovals) Capture(context.Context, *sql.DB, Recovery) (ImportedRemovalManifest, error) {
	return o.manifest, nil
}

func (o overBoundRemovals) Verify(context.Context, *sql.DB, Recovery, ImportedRemovalManifest) error {
	return nil
}

func (o overBoundRemovals) Reconcile(context.Context, *sql.DB, *store.DB, Recovery, ImportedRemovalManifest, ImportedRemovalProgress) (ImportedRemovalProgress, bool, error) {
	return ImportedRemovalProgress{}, true, nil
}

// TestRestoreImportedRemovalsRefusesOverBoundCapture injects a manifest past
// the row, fragment or byte limit. Each refusal happens before the replacement,
// leaving the current database authoritative and a resumable before-replace
// journal that the next start discards.
func TestRestoreImportedRemovalsRefusesOverBoundCapture(t *testing.T) {
	ctx := t.Context()
	cases := []struct {
		name     string
		manifest ImportedRemovalManifest
	}{
		{"rows", ImportedRemovalManifest{
			Version: "imported_removal_1", Epoch: 1, RowCount: int64(maxImportedRemovalRows) + 1,
		}},
		{"fragments", ImportedRemovalManifest{
			Version: "imported_removal_1", Epoch: 1, RowCount: 1,
			Chunks: int64(maxImportedRemovalRows)*int64(maxImportedRemovalChunks) + 1,
		}},
		{"bytes", ImportedRemovalManifest{
			Version: "imported_removal_1", Epoch: 1, RowCount: 1,
			EncodedBytes: int64(maxImportedRemovalBytes) + 1,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l := installFixture(t)
			snapshot := snapshotOf(t, l)
			rec := &recorder{}
			opts := rec.options()
			opts.ImportedRemovals = overBoundRemovals{manifest: tc.manifest}
			if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, ErrImportedRemovalInvalid) {
				t.Fatalf("over-bound capture = %v, want ErrImportedRemovalInvalid", err)
			}
			if names := users(t, l.DB()); len(names) != 2 {
				t.Fatalf("current accounts after an over-bound capture = %v", names)
			}
			if _, err := Resume(ctx, l, rec.options()); err != nil {
				t.Fatalf("resume after an over-bound capture: %v", err)
			}
			if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("journal after resuming an over-bound capture = %v", err)
			}
		})
	}
}

// TestImportedRemovalCaptureRefusesOverBoundFragments proves the production
// capture refuses one row whose fragment count passes the bound instead of
// reconciling a truncated record.
func TestImportedRemovalCaptureRefusesOverBoundFragments(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	raw, err := sql.Open("sqlite", l.DB())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `INSERT INTO blocklist
		(release_key, title, protocol, indexer, reason, origin, state,
		 imported_identity, imported_material, imported_result, imported_relationship, source_header,
		 created_at, removed_at)
		VALUES ('imported:over-bound', 'Over Bound', 'usenet', '', 'imported_rejection', 'imported', 'removed',
		 'over-bound', 'material', 'result', 'relationship', '', 20, 30)`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	var id int64
	if err := raw.QueryRowContext(ctx, `SELECT id FROM blocklist WHERE imported_identity = 'over-bound'`).Scan(&id); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	tx, err := raw.BeginTx(ctx, nil)
	if err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	for ordinal := 0; ordinal <= maxImportedRemovalChunks; ordinal++ {
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist_imported_chunk (blocklist_id, ordinal, payload)
			VALUES (?, ?, x'00')`, id, ordinal); err != nil {
			_ = tx.Rollback()
			_ = raw.Close()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	src, err := openPinned(ctx, l.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Close() }()
	if _, err := (OriginalImportedRemovalRecovery{}).Capture(ctx, src, Recovery{Epoch: 1}); !errors.Is(err, ErrImportedRemovalInvalid) {
		t.Fatalf("over-bound fragment capture = %v, want ErrImportedRemovalInvalid", err)
	}
}

// interruptedRemoval restores until after the replacement, so the reconcile
// journal and pinned current copy are the durable fence a resume reads.
func interruptedRemoval(t *testing.T) (Layout, Recovery) {
	t.Helper()
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	crash := errors.New("killed after replacement")
	seam := osRestoreFS
	seam.afterReplacement = func() error { return crash }
	if _, err := Restore(t.Context(), l, snapshot, removalOptions(&recorder{}, seam)); !errors.Is(err, crash) {
		t.Fatalf("restore = %v, want the injected kill", err)
	}
	journal, ok, err := readJournal(osRestoreFS, l)
	if err != nil || !ok || journal.Phase != PhaseReconcile {
		t.Fatalf("journal after the kill = %+v, %v, %v", journal, ok, err)
	}
	return l, journal
}

// TestResumeRefusesTamperedPinnedCapture proves a resume refuses a pinned copy
// whose bytes no longer match the journal, and a journal whose capture
// generation was altered, keeping both as the fence.
func TestResumeRefusesTamperedPinnedCapture(t *testing.T) {
	ctx := t.Context()
	t.Run("pinned copy hash", func(t *testing.T) {
		l, journal := interruptedRemoval(t)
		file, err := os.OpenFile(journal.RecoveryPath, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write([]byte{0}); err != nil {
			_ = file.Close()
			t.Fatal(err)
		}
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Resume(ctx, l, removalOptions(&recorder{}, osRestoreFS)); err == nil {
			t.Fatal("resume accepted a tampered pinned copy")
		}
		if _, err := os.Lstat(l.Journal()); err != nil {
			t.Fatalf("journal after a refused pinned copy: %v", err)
		}
	})
	t.Run("capture generation", func(t *testing.T) {
		l, journal := interruptedRemoval(t)
		journal.ImportedRemovals.Epoch++
		if err := writeJournal(osRestoreFS, l, journal); err != nil {
			t.Fatal(err)
		}
		if _, err := Resume(ctx, l, removalOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrImportedRemovalInvalid) {
			t.Fatalf("resume with an altered generation = %v, want ErrImportedRemovalInvalid", err)
		}
		if _, err := os.Lstat(l.Journal()); err != nil {
			t.Fatalf("journal after a refused generation: %v", err)
		}
	})
}

// TestRestoreRefusesSourceHeaderWriterFault makes the restored file refuse the
// header column write. The reconcile stops with its own incomplete refusal and
// keeps the journal and pinned copy instead of exposing a partial overlay.
func TestRestoreRefusesSourceHeaderWriterFault(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	insertImportedRemoval(t, l)
	raw, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(ctx, `CREATE TRIGGER refuse_imported_header
		BEFORE INSERT ON blocklist
		WHEN NEW.origin = 'imported' AND NEW.source_header <> ''
		BEGIN SELECT RAISE(ABORT, 'source header writer fault'); END`); err != nil {
		_ = raw.Close()
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrImportedRemovalIncomplete) {
		t.Fatalf("header writer fault = %v, want ErrImportedRemovalIncomplete", err)
	}
	if _, err := os.Lstat(l.Journal()); err != nil {
		t.Fatalf("header writer fault removed its journal: %v", err)
	}
}

// TestRestoreRefusesRemovalIdentityAliases proves two alias shapes are refused:
// a source id and identity that name different target rows, and a sealed target
// row that lacks a captured fragment.
func TestRestoreRefusesRemovalIdentityAliases(t *testing.T) {
	ctx := t.Context()
	t.Run("two-row id and identity", func(t *testing.T) {
		l := installFixture(t)
		db, err := store.Open(ctx, l.DB(), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO blocklist
				(release_key, title, protocol, indexer, reason, origin, state, created_at)
				VALUES ('native-control', 'Unrelated', 'torrent', '', 'wrong_movie', 'native', 'active', 1)`)
			return err
		}); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		snapshot := snapshotOf(t, l)
		insertImportedRemoval(t, l)
		raw, err := sql.Open("sqlite", snapshot)
		if err != nil {
			t.Fatal(err)
		}
		for _, statement := range []string{
			`INSERT INTO blocklist
				(id, release_key, title, protocol, indexer, reason, origin, state,
				 imported_identity, imported_material, imported_result, imported_relationship, source_header, created_at, removed_at)
				VALUES (2, 'imported:snapshot-alias', 'Snapshot Alias', 'usenet', '', 'imported_rejection', 'imported', 'removed',
				 'snapshot-alias', 'material', 'result', 'relationship', '', 20, 30)`,
			`INSERT INTO blocklist
				(id, release_key, title, protocol, indexer, reason, origin, state,
				 imported_identity, imported_material, imported_result, imported_relationship, source_header, created_at, removed_at)
				VALUES (3, 'imported:old-alias', 'Old Alias', 'usenet', '', 'imported_rejection', 'imported', 'removed',
				 'old:1', 'material', 'result', 'relationship', '', 20, 30)`,
		} {
			if _, err := raw.ExecContext(ctx, statement); err != nil {
				_ = raw.Close()
				t.Fatal(err)
			}
		}
		if err := raw.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrImportedRemovalIdentityConflict) {
			t.Fatalf("two-row alias = %v, want ErrImportedRemovalIdentityConflict", err)
		}
		if _, err := os.Lstat(l.Journal()); err != nil {
			t.Fatalf("two-row alias removed its journal: %v", err)
		}
	})
	t.Run("sealed row lacks fragment", func(t *testing.T) {
		l := installFixture(t)
		db, err := store.Open(ctx, l.DB(), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO blocklist
				(release_key, title, protocol, indexer, reason, origin, state, created_at)
				VALUES ('native-control', 'Unrelated', 'torrent', '', 'wrong_movie', 'native', 'active', 1)`)
			return err
		}); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		snapshot := snapshotOf(t, l)
		insertImportedRemoval(t, l)
		raw, err := sql.Open("sqlite", snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := raw.ExecContext(ctx, `INSERT INTO blocklist
			(id, release_key, title, protocol, indexer, infohash, reason, origin, state,
			 imported_identity, imported_material, imported_result, imported_relationship, source_header,
			 sealed_at, created_at, removed_at)
			VALUES (2, 'imported:old:1', 'The Matrix', 'usenet', '', '', 'imported_rejection', 'imported', 'removed',
			 'old:1', 'material-bytes', 'accepted-result', 'relationship-bytes', '{"profile":"dictionary-1"}',
			 30, 20, 30)`); err != nil {
			_ = raw.Close()
			t.Fatal(err)
		}
		if err := raw.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, osRestoreFS)); !errors.Is(err, ErrImportedRemovalIdentityConflict) {
			t.Fatalf("sealed row without its fragment = %v, want ErrImportedRemovalIdentityConflict", err)
		}
		if _, err := os.Lstat(l.Journal()); err != nil {
			t.Fatalf("sealed fragment collision removed its journal: %v", err)
		}
	})
}

// TestRestoreReconcileDeadlineRetainsJournal proves a deadline after the real
// replacement keeps the pinned fence, and the next start finishes the same
// restore instead of exposing a half-reconciled installation.
func TestRestoreReconcileDeadlineRetainsJournal(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	snapshot := snapshotOf(t, l)
	seam := osRestoreFS
	seam.afterReplacement = func() error { return context.DeadlineExceeded }
	opts := (&recorder{}).options()
	opts.fs = seam
	if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("restore = %v, want the deadline", err)
	}
	journal, ok, err := readJournal(osRestoreFS, l)
	if err != nil || !ok || journal.Phase != PhaseReconcile {
		t.Fatalf("journal after the deadline = %+v, %v, %v", journal, ok, err)
	}
	if _, err := Resume(ctx, l, (&recorder{}).options()); err != nil {
		t.Fatalf("resume after the deadline: %v", err)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after resuming the deadline = %v", err)
	}
}

// TestRestoreAdoptsRestoredBinThroughFinish composes the production adoption
// hook, proves the row lands during finish, and proves a resume after the
// reconcile seam converges on the same adopted row.
func TestRestoreAdoptsRestoredBinThroughFinish(t *testing.T) {
	l := installFixture(t)
	ctx := t.Context()
	now := time.Unix(5_000_000, 0)
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, fileplace.BinDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, fileplace.BinDirectory, "restored.mkv"), []byte("bin bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, root)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, l)

	adopt := func(ctx context.Context, db *store.DB) error {
		_, err := fileplace.AdoptRestoredBins(ctx, db, now)
		return err
	}
	seam := osRestoreFS
	crash := errors.New("stopped after reconcile")
	seam.afterReconcile = func() error { return crash }
	opts := (&recorder{}).options()
	opts.fs = seam
	opts.RestoredFiles = adopt
	if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, crash) {
		t.Fatalf("restore = %v, want the reconcile stop", err)
	}
	assertAdoptedBin(t, l, now.Unix())

	// The next start re-runs finish over the same restored database.
	resumeOpts := (&recorder{}).options()
	resumeOpts.RestoredFiles = adopt
	if _, err := Resume(ctx, l, resumeOpts); err != nil {
		t.Fatalf("resume: %v", err)
	}
	assertAdoptedBin(t, l, now.Unix())
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after adoption resume = %v", err)
	}
	// A second resume has nothing left to finish and never duplicates the row.
	if _, err := Resume(ctx, l, resumeOpts); err != nil {
		t.Fatalf("second resume: %v", err)
	}
	assertAdoptedBin(t, l, now.Unix())
}

func assertAdoptedBin(t *testing.T, l Layout, adoptedAt int64) {
	t.Helper()
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var count int
		var rootID, relative, origin, state string
		var storedAt int64
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fileplace_bin_entry`).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("adopted rows = %d", count)
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT root_id, relative_path, origin, state, adopted_at
			FROM fileplace_bin_entry`).Scan(&rootID, &relative, &origin, &state, &storedAt); err != nil {
			return err
		}
		if rootID != "media" || relative != fileplace.BinDirectory+"/restored.mkv" ||
			origin != "adopted" || state != "adopted" || storedAt != adoptedAt {
			t.Fatalf("adopted row = %s %s %s %s %d", rootID, relative, origin, state, storedAt)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestOpsRestorePreviewClassification proves the read-only preview tells the
// truth about one candidate copy: valid, invalid, missing, key-required,
// recovery-required and platform-unsupported, and a refused preview mutates
// nothing (no journal, no staging, backup bytes unchanged).
func TestOpsRestorePreviewClassification(t *testing.T) {
	l := installFixture(t)
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	record, err := CreateManualBackup(t.Context(), db, l)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	backupPath := filepath.Join(l.Backups(), record.Token+".db")
	always := func(string) bool { return true }
	never := func(string) bool { return false }

	got, err := PreviewRestore(t.Context(), l, record.Token, always)
	if err != nil || got.State != RestorePreviewValid || got.SHA256 != record.SHA256 || got.Token != record.Token {
		t.Fatalf("valid preview = %+v, %v", got, err)
	}
	for token, want := range map[string]string{
		"":                                 RestorePreviewMissing,
		"00000000000000000000000000000000": RestorePreviewMissing,
		"../boxset":                        RestorePreviewInvalid,
	} {
		got, err := PreviewRestore(t.Context(), l, token, always)
		if err != nil || got.State != want {
			t.Fatalf("preview(%q) = %+v, %v; want state %s", token, got, err, want)
		}
	}
	// A garbage copy validates as itself: invalid, never silently dropped.
	garbage := "11111111111111111111111111111111"
	if err := os.MkdirAll(l.Backups(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.Backups(), garbage+".db"), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = PreviewRestore(t.Context(), l, garbage, always)
	if err != nil || got.State != RestorePreviewInvalid {
		t.Fatalf("garbage preview = %+v, %v; want invalid", got, err)
	}
	// A recorded key the installation cannot present is key-required, and
	// the same copy is valid once the key is present.
	raw, err := sql.Open("sqlite", backupPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExecContext(t.Context(),
		`INSERT INTO secret (id, version, purpose, key_id, nonce, ciphertext, is_current, updated_at)
		 VALUES (1, 1, 'test', 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa', x'000000000000000000000000', x'00000000000000000000000000000000', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
	got, err = PreviewRestore(t.Context(), l, record.Token, never)
	if err != nil || got.State != RestorePreviewKeyRequired || got.ReasonCode != "key_missing" {
		t.Fatalf("key preview = %+v, %v; want key_required/key_missing", got, err)
	}
	// A journal in place means recovery first, whatever the candidate.
	if err := os.WriteFile(l.Journal(), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = PreviewRestore(t.Context(), l, record.Token, always)
	if err != nil || got.State != RestorePreviewRecoveryRequired {
		t.Fatalf("journal preview = %+v, %v; want recovery_required", got, err)
	}
	if err := os.Remove(l.Journal()); err != nil {
		t.Fatal(err)
	}
	// Unsupported platform refuses before inspection or mutation.
	afterKeys, err := fileSum(backupPath)
	if err != nil {
		t.Fatal(err)
	}
	got, err = previewRestore(t.Context(), l, record.Token, func() error { return ErrSnapshotUnsupported }, always)
	if err != nil || got.State != RestorePreviewPlatformUnsupported {
		t.Fatalf("unsupported preview = %+v, %v; want platform_unsupported", got, err)
	}
	if sum, _ := fileSum(backupPath); sum != afterKeys {
		t.Fatalf("unsupported preview changed the backup digest")
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preview left a journal behind: %v", err)
	}
	if _, err := os.Lstat(l.RestoreStaged()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("preview left a staged copy behind: %v", err)
	}
}

// TestOpsClosedRestore proves the stopped protocol end to end on temp dirs:
// the store is closed, the current copy is pinned, the replacement drops
// any old WAL/SHM, reconciliation sees the pinned current authority, and
// the journal clears. A second Restore over the journal refuses instead of
// replacing again.
func TestOpsClosedRestore(t *testing.T) {
	l := installFixture(t)
	snapshot := snapshotOf(t, l)
	db, err := store.Open(t.Context(), l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	addUser(t, db, "later-admin", "admin")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	opts := rec.options()
	opts.fs = osRestoreFS
	opts.fs.beforeReplacement = func() error {
		if err := os.WriteFile(l.DB()+"-wal", []byte("stale"), 0o600); err != nil {
			return err
		}
		return os.WriteFile(l.DB()+"-shm", []byte("stale"), 0o600)
	}
	recovery, err := Restore(t.Context(), l, snapshot, opts)
	if err != nil {
		t.Fatal(err)
	}
	if rec.calls != 1 {
		t.Fatalf("reconciliations: %d", rec.calls)
	}
	if len(rec.current.Users) != 3 {
		t.Fatalf("pinned current authority users = %d, want the 3 current accounts", len(rec.current.Users))
	}
	restored := users(t, l.DB())
	if contains(restored, "later-admin") || len(restored) != 2 {
		t.Fatalf("restored accounts %v, want only the snapshot's two", restored)
	}
	if _, err := os.Lstat(recovery.RecoveryPath); err != nil {
		t.Fatalf("recovery copy missing: %v", err)
	}
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(l.DB() + suffix); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s survived the replacement: %v", suffix, err)
		}
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal survived a completed restore: %v", err)
	}
}

// leafSecret is the hostile marker no leaf fault may print.
const leafSecret = "HOSTILE-SECRET-MARKER-9f3c"

// faultyParticipant wraps the production participant with one method fault per
// leaf, so capture, limit and verify inject independently.
type faultyParticipant struct {
	captureErr error
	verifyErr  error
	overBound  bool
	hostileSHA bool
}

func (p faultyParticipant) Capture(ctx context.Context, src *sql.DB, r Recovery) (ImportedRemovalManifest, error) {
	if p.captureErr != nil {
		return ImportedRemovalManifest{}, p.captureErr
	}
	if p.overBound {
		sha := "00"
		if p.hostileSHA {
			sha = leafSecret
		}
		return ImportedRemovalManifest{Version: "imported_removal_1", Epoch: r.Epoch,
			RowCount: int64(maxImportedRemovalRows) + 1, SHA256: sha}, nil
	}
	return (OriginalImportedRemovalRecovery{}).Capture(ctx, src, r)
}

func (p faultyParticipant) Verify(ctx context.Context, src *sql.DB, r Recovery, m ImportedRemovalManifest) error {
	if p.verifyErr != nil {
		return p.verifyErr
	}
	return (OriginalImportedRemovalRecovery{}).Verify(ctx, src, r, m)
}

func (p faultyParticipant) Reconcile(ctx context.Context, src *sql.DB, dest *store.DB, r Recovery, m ImportedRemovalManifest, pr ImportedRemovalProgress) (ImportedRemovalProgress, bool, error) {
	return (OriginalImportedRemovalRecovery{}).Reconcile(ctx, src, dest, r, m, pr)
}

// leafExistingFixture leaves the snapshot holding the removed row active and
// unsealed while the current copy seals and removes it, so the existing-row
// field_verify, seal and overlay writers are the ones reconciliation emits.
func leafExistingFixture(t *testing.T) (Layout, string) {
	t.Helper()
	l := installFixture(t)
	ctx := t.Context()
	db, err := store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO blocklist
			(release_key, title, protocol, indexer, infohash, reason, origin, state,
			 imported_identity, imported_material, imported_result, imported_relationship, source_header,
			 sealed_at, created_at, removed_at)
			VALUES ('imported:old:1', 'The Matrix', 'usenet', '', '', 'imported_rejection', 'imported', 'active',
			 'old:1', 'material-bytes', 'accepted-result', 'relationship-bytes', '{"profile":"dictionary-1"}',
			 NULL, 20, NULL)`)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotOf(t, l)
	db, err = store.Open(ctx, l.DB(), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE blocklist SET sealed_at = 30 WHERE id = ?`, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE blocklist SET state = 'removed', removed_at = 40 WHERE id = ?`, id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return l, snapshot
}

func leafRemovedCount(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var n int
	if err := db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM blocklist WHERE imported_identity = 'old:1' AND state = 'removed'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func leafOpts(fixture string) RestoreOptions {
	switch fixture {
	case "new", "existing":
		return removalOptions(&recorder{}, osRestoreFS)
	default:
		opts := (&recorder{}).options()
		opts.fs = osRestoreFS
		return opts
	}
}

func leafFixture(t *testing.T, fixture string) (Layout, string) {
	t.Helper()
	switch fixture {
	case "new":
		l := installFixture(t)
		snapshot := snapshotOf(t, l)
		insertImportedRemoval(t, l)
		return l, snapshot
	case "existing":
		return leafExistingFixture(t)
	default:
		l := installFixture(t)
		return l, snapshotOf(t, l)
	}
}

// TestRestoreRemovalLeaves injects every restore.removal leaf independently.
// Pre-replacement leaves (participant, capture, limit, verify, copy and
// journal) must leave the same durable primary untouched; post-replacement
// leaves (header, fragment, field_verify, seal, overlay, complete) and
// resume_pin must retain the reconcile journal and pinned copy, and a clean
// exact-owned cleanup (Resume) then rereads the same primary to completion.
func TestRestoreRemovalLeaves(t *testing.T) {
	ctx := t.Context()
	known := errors.New("injected leaf fault")
	type variant struct {
		name string
		err  error
	}
	all := []variant{{"known", known}, {"cancel", context.Canceled},
		{"deadline", context.DeadlineExceeded}, {"hostile", errors.New(leafSecret)}}
	hook := func(set func(*OriginalImportedRemovalRecovery, error)) func(*RestoreOptions, error) {
		return func(opts *RestoreOptions, err error) {
			p := OriginalImportedRemovalRecovery{}
			set(&p, err)
			opts.ImportedRemovals = p
		}
	}
	type leafCase struct {
		id       string
		fixture  string
		phase    string // pre, post, resume
		journal  bool   // journal expected after the fault (pre phase)
		variants []variant
		inject   func(*RestoreOptions, error)
		want     func(error, error) bool
	}
	is := func(err, target error) bool { return errors.Is(err, target) }
	cases := []leafCase{
		{leafParticipant, "new", "pre", true, all[:1], func(o *RestoreOptions, _ error) { o.ImportedRemovals = nil },
			func(err, _ error) bool { return is(err, ErrImportedRemovalMissing) }},
		{leafCapture, "new", "pre", true, all, func(o *RestoreOptions, err error) {
			o.ImportedRemovals = faultyParticipant{captureErr: err}
		}, func(err, v error) bool { return is(err, ErrImportedRemovalInvalid) && is(err, v) }},
		{leafLimit, "new", "pre", true, []variant{all[0], all[3]}, func(o *RestoreOptions, err error) {
			o.ImportedRemovals = faultyParticipant{overBound: true, hostileSHA: err.Error() == leafSecret}
		}, func(err, _ error) bool { return is(err, ErrImportedRemovalInvalid) }},
		{leafVerify, "new", "pre", true, all, func(o *RestoreOptions, err error) {
			o.ImportedRemovals = faultyParticipant{verifyErr: err}
		}, func(err, v error) bool { return is(err, ErrImportedRemovalInvalid) && is(err, v) }},
		{leafCopyFileSync, "plain", "pre", true, all, func(o *RestoreOptions, err error) {
			o.fs.copyFileSync = func(string) error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafCopyDirSync, "plain", "pre", true, all, func(o *RestoreOptions, err error) {
			o.fs.copyDirSync = func(string) error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafJournalWrite, "plain", "pre", false, all, func(o *RestoreOptions, err error) {
			o.fs.journalWrite = func(string, []byte, fs.FileMode) error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafJournalFileSync, "plain", "pre", false, all, func(o *RestoreOptions, err error) {
			o.fs.journalFileSync = func(string) error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafJournalRename, "plain", "pre", false, all, func(o *RestoreOptions, err error) {
			o.fs.journalRename = func(string, string) error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafJournalDirSync, "plain", "pre", true, all, func(o *RestoreOptions, err error) {
			o.fs.journalDirSync = func(string) error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafResumePin, "new", "resume", true, all, func(o *RestoreOptions, err error) {
			o.fs.resumePin = func() error { return err }
		}, func(err, v error) bool { return is(err, v) }},
		{leafHeader, "new", "post", true, all, hook(func(p *OriginalImportedRemovalRecovery, err error) {
			p.headerHook = func() error { return err }
		}), func(err, v error) bool { return is(err, ErrImportedRemovalIncomplete) && is(err, v) }},
		{leafFragment, "new", "post", true, all, hook(func(p *OriginalImportedRemovalRecovery, err error) {
			p.fragmentHook = func() error { return err }
		}), func(err, v error) bool { return is(err, ErrImportedRemovalIncomplete) && is(err, v) }},
		{leafFieldVerify, "existing", "post", true, all, hook(func(p *OriginalImportedRemovalRecovery, err error) {
			p.fieldVerifyHook = func() error { return err }
		}), func(err, v error) bool { return is(err, ErrImportedRemovalIdentityConflict) && is(err, v) }},
		{leafSeal, "existing", "post", true, all, hook(func(p *OriginalImportedRemovalRecovery, err error) {
			p.sealHook = func() error { return err }
		}), func(err, v error) bool { return is(err, ErrImportedRemovalIncomplete) && is(err, v) }},
		{leafOverlay, "existing", "post", true, all, hook(func(p *OriginalImportedRemovalRecovery, err error) {
			p.overlayHook = func() error { return err }
		}), func(err, v error) bool { return is(err, ErrImportedRemovalIncomplete) && is(err, v) }},
		{leafComplete, "new", "post", true, all, func(o *RestoreOptions, err error) {
			o.fs.completeVerify = func() error { return err }
		}, func(err, v error) bool { return is(err, v) }},
	}
	for _, tc := range cases {
		for _, v := range tc.variants {
			t.Run(tc.id+"/"+v.name, func(t *testing.T) {
				l, snapshot := leafFixture(t, tc.fixture)
				clean := leafOpts(tc.fixture)
				var err error
				before := 0
				if tc.fixture != "plain" {
					before = leafRemovedCount(t, l.DB())
				}
				if tc.phase == "resume" {
					crash := errors.New("killed after replacement")
					seam := osRestoreFS
					seam.afterReplacement = func() error { return crash }
					if _, err := Restore(ctx, l, snapshot, removalOptions(&recorder{}, seam)); !errors.Is(err, crash) {
						t.Fatalf("setup restore = %v, want the kill", err)
					}
					opts := leafOpts(tc.fixture)
					tc.inject(&opts, v.err)
					_, err = Resume(ctx, l, opts)
				} else {
					opts := leafOpts(tc.fixture)
					tc.inject(&opts, v.err)
					_, err = Restore(ctx, l, snapshot, opts)
				}
				if err == nil {
					t.Fatal("faulted restore succeeded")
				}
				if !strings.Contains(err.Error(), tc.id) {
					t.Fatalf("fault = %q, want boundary %s", err.Error(), tc.id)
				}
				if strings.Contains(err.Error(), leafSecret) {
					t.Fatalf("fault leaked hostile input: %q", err.Error())
				}
				if !tc.want(err, v.err) {
					t.Fatalf("fault = %v (variant %s), wrong decision class", err, v.name)
				}
				journal, ok, jerr := readJournal(osRestoreFS, l)
				if jerr != nil {
					t.Fatal(jerr)
				}
				switch tc.phase {
				case "pre":
					if ok != tc.journal {
						t.Fatalf("journal present = %v, want %v", ok, tc.journal)
					}
					if ok && journal.Phase != PhaseBeforeReplace {
						t.Fatalf("journal phase = %s, want before-replacement durable prefix", journal.Phase)
					}
					if tc.fixture != "plain" && leafRemovedCount(t, l.DB()) != before {
						t.Fatal("pre-replacement fault changed the durable primary")
					}
					if names := users(t, l.DB()); len(names) != 2 {
						t.Fatalf("primary accounts after fault = %v", names)
					}
				case "post", "resume":
					if !ok || journal.Phase != PhaseReconcile {
						t.Fatalf("journal = %+v ok=%v, want retained reconcile fence", journal, ok)
					}
					if got := leafRemovedCount(t, journal.RecoveryPath); got != 1 {
						t.Fatalf("pinned copy removed rows = %d, want retained 1", got)
					}
				}
				// Exact-owned cleanup: a clean Resume finishes or discards.
				if _, err := Resume(ctx, l, clean); err != nil {
					t.Fatalf("cleanup resume: %v", err)
				}
				if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("journal after cleanup = %v", err)
				}
				if tc.phase == "pre" {
					if tc.fixture != "plain" && leafRemovedCount(t, l.DB()) != before {
						t.Fatal("cleanup changed the durable primary")
					}
				} else if got := leafRemovedCount(t, l.DB()); got != 1 {
					t.Fatalf("primary removed rows after cleanup = %d, want 1", got)
				}
			})
		}
	}
	// Success variant per fixture shape: no seam fires, restore completes.
	for _, fixture := range []string{"new", "existing", "plain"} {
		t.Run("success/"+fixture, func(t *testing.T) {
			l, snapshot := leafFixture(t, fixture)
			if _, err := Restore(ctx, l, snapshot, leafOpts(fixture)); err != nil {
				t.Fatalf("clean restore: %v", err)
			}
			if fixture != "plain" && leafRemovedCount(t, l.DB()) != 1 {
				t.Fatal("clean restore lost the removed row")
			}
			if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("journal after clean restore = %v", err)
			}
		})
	}
}

// TestRestoreRemovalJournalDurablePrefix proves the four journal leaves never
// fabricate a final-sync acknowledgement: a write fault on the second journal
// keeps the first durable record, and a rename fault leaves no journal at all.
func TestRestoreRemovalJournalDurablePrefix(t *testing.T) {
	ctx := t.Context()
	injected := errors.New("injected journal fault")
	t.Run("second write keeps first record", func(t *testing.T) {
		l := installFixture(t)
		snapshot := snapshotOf(t, l)
		opts := (&recorder{}).options()
		opts.fs = osRestoreFS
		writes := 0
		opts.fs.journalWrite = func(name string, data []byte, perm fs.FileMode) error {
			writes++
			if writes == 2 {
				return injected
			}
			return osRestoreFS.writeFile(name, data, perm)
		}
		if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, injected) {
			t.Fatalf("restore = %v, want the injected fault", err)
		}
		journal, ok, err := readJournal(osRestoreFS, l)
		if err != nil || !ok || journal.Phase != PhaseBeforeReplace {
			t.Fatalf("journal = %+v ok=%v err=%v, want first durable record", journal, ok, err)
		}
		if _, err := Resume(ctx, l, (&recorder{}).options()); err != nil {
			t.Fatalf("cleanup resume: %v", err)
		}
	})
	t.Run("rename fault leaves no journal", func(t *testing.T) {
		l := installFixture(t)
		snapshot := snapshotOf(t, l)
		opts := (&recorder{}).options()
		opts.fs = osRestoreFS
		opts.fs.journalRename = func(string, string) error { return injected }
		if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, injected) {
			t.Fatalf("restore = %v, want the injected fault", err)
		}
		if _, ok, err := readJournal(osRestoreFS, l); err != nil || ok {
			t.Fatalf("journal ok=%v err=%v, want none", ok, err)
		}
		if _, err := os.Lstat(l.Journal() + ".tmp"); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("tmp journal after rename fault = %v", err)
		}
	})
}

// TestRestoreRemovalLeafCleanupFailureSeparate proves a cleanup failure stays
// a separate fault from the primary leaf fault that stopped the restore.
func TestRestoreRemovalLeafCleanupFailureSeparate(t *testing.T) {
	ctx := t.Context()
	l, snapshot := leafFixture(t, "new")
	opts := leafOpts("new")
	opts.ImportedRemovals = nil
	if _, err := Restore(ctx, l, snapshot, opts); !errors.Is(err, ErrImportedRemovalMissing) {
		t.Fatalf("restore = %v, want the participant fault", err)
	}
	cleanupFault := errors.New("injected cleanup fault")
	seam := osRestoreFS
	seam.syncDir = func(path string) error {
		if path == l.Dir {
			return cleanupFault
		}
		return osRestoreFS.syncDir(path)
	}
	clean := leafOpts("new")
	clean.fs = seam
	if _, err := Resume(ctx, l, clean); !errors.Is(err, cleanupFault) || errors.Is(err, ErrImportedRemovalMissing) {
		t.Fatalf("cleanup resume = %v, want the separate cleanup fault only", err)
	}
	if got := leafRemovedCount(t, l.DB()); got != 1 {
		t.Fatalf("primary removed rows after failed cleanup = %d, want 1", got)
	}
	if _, err := Resume(ctx, l, leafOpts("new")); err != nil {
		t.Fatalf("second cleanup resume: %v", err)
	}
	if _, err := os.Lstat(l.Journal()); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("journal after cleanup = %v", err)
	}
}

// TestRestoreRemovalLeafIDsDistinct rejects the collision mutant that aliases
// the fragment boundary to the seal boundary: all seventeen ids are distinct
// and the two writer faults carry their own boundary text.
func TestRestoreRemovalLeafIDsDistinct(t *testing.T) {
	ids := []string{leafParticipant, leafCapture, leafLimit, leafVerify,
		leafCopyFileSync, leafCopyDirSync, leafJournalWrite, leafJournalFileSync,
		leafJournalRename, leafJournalDirSync, leafResumePin, leafHeader,
		leafFragment, leafFieldVerify, leafSeal, leafOverlay, leafComplete}
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate leaf id %s", id)
		}
		seen[id] = true
	}
	if len(seen) != 17 {
		t.Fatalf("leaf ids = %d, want 17", len(seen))
	}
	// Mutant: fragment aliased to seal must collide and be rejected.
	mutant := append([]string{}, ids...)
	for i, id := range mutant {
		if id == leafFragment {
			mutant[i] = leafSeal
		}
	}
	mutantSeen := map[string]bool{}
	collides := false
	for _, id := range mutant {
		if mutantSeen[id] {
			collides = true
		}
		mutantSeen[id] = true
	}
	if !collides {
		t.Fatal("fragment-to-seal alias mutant was not detected")
	}
	frag := wrapLeaf(leafFragment, errors.New(leafSecret)).Error()
	seal := wrapLeaf(leafSeal, errors.New(leafSecret)).Error()
	if frag == seal || !strings.Contains(frag, leafFragment) || !strings.Contains(seal, leafSeal) {
		t.Fatalf("fragment fault %q aliases seal fault %q", frag, seal)
	}
	if strings.Contains(frag, leafSecret) || strings.Contains(seal, leafSecret) {
		t.Fatal("leaf fault printed its hostile cause")
	}
}
