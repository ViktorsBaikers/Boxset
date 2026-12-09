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

	"github.com/pressly/goose/v3"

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
}
