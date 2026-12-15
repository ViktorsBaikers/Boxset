package install

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestOpsBackupPins proves the holder lifecycle over real backup files and a
// real SQLite store: a held pin protects its scheduled copy from retention
// while a second held pin keeps protecting its own, a replayed claim adds
// nothing, a different principal conflicts, a barrier refusal deletes
// nothing, and only the holder's own digest releases — after which retention
// may finally remove the formerly pinned copy.
func TestOpsBackupPins(t *testing.T) {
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
		when := base.Add(time.Duration(i) * time.Hour)
		path := filepath.Join(l.Backups(), rec.Token+".db")
		if err := os.Chtimes(path, when, when); err != nil {
			t.Fatalf("age backup copy: %v", err)
		}
		scheduled = append(scheduled, rec) // oldest first
	}
	pin := func(rec BackupRecord, principal string) BackupTestPin {
		return BackupTestPin{Token: rec.Token, SHA256: rec.SHA256, PrincipalRef: principal, AcquiredAt: base}
	}

	// Two real holders, on two different copies.
	digestOldest, created, err := AcquireBackupTestPin(l, pin(scheduled[0], "holder-a"))
	if err != nil || !created {
		t.Fatalf("acquire oldest = digest %q created %v err %v, want created", digestOldest, created, err)
	}
	if info, err := os.Stat(BackupTestPinPath(l, scheduled[0].Token)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("pin file mode = %v, %v; want 0600", info.Mode(), err)
	}
	digestSecond, created, err := AcquireBackupTestPin(l, pin(scheduled[1], "holder-b"))
	if err != nil || !created {
		t.Fatalf("acquire second = digest %q created %v err %v, want created", digestSecond, created, err)
	}

	// Same-holder replay returns the held pin without a second pin; a
	// different principal on the same copy conflicts and changes nothing.
	replayed, created, err := AcquireBackupTestPin(l, pin(scheduled[0], "holder-a"))
	if err != nil || created || replayed != digestOldest {
		t.Fatalf("replay = digest %q created %v err %v, want held digest, not created", replayed, created, err)
	}
	if _, _, err := AcquireBackupTestPin(l, pin(scheduled[0], "holder-intruder")); !errors.Is(err, ErrBackupTestPinConflict) {
		t.Fatalf("foreign acquire = %v, want ErrBackupTestPinConflict", err)
	}
	held, heldDigest, heldOK, err := ReadBackupTestPin(l, scheduled[0].Token)
	if err != nil || !heldOK || heldDigest != digestOldest || held.PrincipalRef != "holder-a" || held.SHA256 != scheduled[0].SHA256 {
		t.Fatalf("held pin = %+v digest %q ok %v err %v", held, heldDigest, heldOK, err)
	}

	// A failed namespace barrier refuses before any removal.
	barrierFS := osRetentionFS
	barrierFS.namespaceBarrier = func() error { return syscall.EIO }
	if _, err := retainScheduledBackups(ctx, barrierFS, l, 1, map[string]bool{scheduled[0].Token: true}); !errors.Is(err, syscall.EIO) {
		t.Fatalf("retention over failed barrier = %v, want EIO", err)
	}
	for _, rec := range scheduled {
		if _, err := os.Stat(filepath.Join(l.Backups(), rec.Token+".db")); err != nil {
			t.Fatalf("copy %s removed after barrier refusal: %v", rec.Token, err)
		}
	}

	// Retention reads the held pins as its protected set: keep the newest
	// unprotected copy, preserve both pinned copies, delete only the third.
	protected, err := PinnedBackupTokens(l)
	if err != nil || len(protected) != 2 || !protected[scheduled[0].Token] || !protected[scheduled[1].Token] {
		t.Fatalf("pinned tokens = %v, %v; want the two held copies", protected, err)
	}
	result, err := RetainScheduledBackups(ctx, l, 1, protected)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(result.Kept, []string{scheduled[3].Token}) ||
		!slices.Equal(result.Deleted, []string{scheduled[2].Token}) ||
		!slices.Contains(result.Preserved, scheduled[0].Token) || !slices.Contains(result.Preserved, scheduled[1].Token) {
		t.Fatalf("retention = %+v, want kept newest, deleted third, preserved both pinned", result)
	}

	// Only the holder's own digest releases. A wrong digest changes nothing;
	// the correct release leaves the second holder still protecting its copy.
	if err := ReleaseBackupTestPin(l, scheduled[0].Token, digestSecond); !errors.Is(err, ErrBackupTestPinConflict) {
		t.Fatalf("release with a foreign digest = %v, want ErrBackupTestPinConflict", err)
	}
	if protected, err = PinnedBackupTokens(l); err != nil || !protected[scheduled[0].Token] {
		t.Fatalf("pin released by a foreign digest: %v, %v", protected, err)
	}
	if err := ReleaseBackupTestPin(l, scheduled[0].Token, digestOldest); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseBackupTestPin(l, scheduled[0].Token, digestOldest); !errors.Is(err, ErrBackupTestPinNotHeld) {
		t.Fatalf("second release = %v, want ErrBackupTestPinNotHeld", err)
	}
	protected, err = PinnedBackupTokens(l)
	if err != nil || protected[scheduled[0].Token] || !protected[scheduled[1].Token] {
		t.Fatalf("pinned after one release = %v, %v; want only the second holder", protected, err)
	}

	// Now unpinned, the oldest copy is eligible excess; the second holder's
	// copy still survives retention.
	result, err = RetainScheduledBackups(ctx, l, 1, protected)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(result.Deleted, scheduled[0].Token) || !slices.Contains(result.Preserved, scheduled[1].Token) {
		t.Fatalf("retention after release = %+v, want oldest deleted, second still preserved", result)
	}
	if _, err := os.Stat(filepath.Join(l.Backups(), scheduled[0].Token+".db")); !os.IsNotExist(err) {
		t.Fatalf("released copy still present, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(l.Backups(), scheduled[1].Token+".db")); err != nil {
		t.Fatalf("still-held copy missing: %v", err)
	}
	if err := ReleaseBackupTestPin(l, scheduled[1].Token, digestSecond); err != nil {
		t.Fatalf("release second holder: %v", err)
	}
}

// TestOpsBackupPublication proves publication over real files: a validated
// copy is earned by the copy itself, pre-migration publication keeps exactly
// the newest three without touching foreign entries, and an interrupted or
// unflushed publication leaves every prior copy byte-identical and the
// migration unstarted.
func TestOpsBackupPublication(t *testing.T) {
	t.Run("validated_publication_keeps_newest_three", func(t *testing.T) {
		l := existingInstallation(t)
		before := seedBackups(t, l, append(slices.Clone(earlier), "notes.txt")...)

		clock := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
		fsys := osFS
		fsys.now = func() time.Time { clock = clock.Add(time.Second); return clock }
		db, err := store.Open(t.Context(), l.DB(), store.Options{BeforeMigrate: func(ctx context.Context, p store.Pending) error {
			for range 2 {
				if err := publish(ctx, fsys, l, p); err != nil {
					return err
				}
			}
			return nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()

		after := backupHashes(t, l)
		want := []string{"notes.txt", earlier[2],
			"pre-migration-1-20261022T000001.000000000Z.db",
			"pre-migration-1-20261022T000002.000000000Z.db"}
		if got := names(after); !slices.Equal(got, want) {
			t.Fatalf("backups = %v, want newest three snapshots plus the untouched foreign entry %v", got, want)
		}
		for _, survivor := range []string{earlier[2], "notes.txt"} {
			if after[survivor] != before[survivor] {
				t.Fatalf("%s changed bytes across publication", survivor)
			}
		}
		for _, fresh := range want[2:] {
			path := filepath.Join(l.Backups(), fresh)
			if err := verify(t.Context(), path); err != nil {
				t.Fatalf("%s does not verify on its own: %v", fresh, err)
			}
			if got := rawString(t, path, "SELECT count(*) FROM title"); got != "1" {
				t.Fatalf("%s holds %s titles, want the 1 the pre-migration file held", fresh, got)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("%s mode = %v, %v; want 0600", fresh, info.Mode(), err)
			}
		}

		// The manual publication arm earns the same validation from its own
		// file: digest, size and schema all read back off the copy.
		manualLayout := Layout{Dir: t.TempDir()}
		manualDB := openBackupTestDB(t, manualLayout)
		record, err := CreateManualBackup(t.Context(), manualDB, manualLayout)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(manualLayout.Backups(), record.Token+".db")
		if record.Validation != BackupValid || record.SHA256 != backupFileSHA256(t, path) || record.SchemaVersion < 1 {
			t.Fatalf("manual record = %+v, want valid with its own digest and schema", record)
		}
	})

	t.Run("interrupted_publication_preserves_prior_copies", func(t *testing.T) {
		l := existingInstallation(t)
		before := seedBackups(t, l, earlier...)
		fsys := osFS
		fsys.syncFile = func(string) error { return syscall.EIO }
		if db, err := openWith(t, l, fsys, nil); err == nil || db != nil || !errors.Is(err, syscall.EIO) {
			t.Fatalf("Open = %v, %v; want the migration aborted at the file flush", db, err)
		}
		requireNotMigrated(t, l)
		if after := backupHashes(t, l); !slices.Equal(names(after), names(before)) {
			t.Fatalf("backups after interrupted publication = %v, want the prior %v untouched", names(after), names(before))
		}
		for name, hash := range before {
			if got := backupHashes(t, l)[name]; got != hash {
				t.Fatalf("prior copy %s changed bytes across the interrupted publication", name)
			}
		}
	})

	t.Run("unflushed_publication_unpublishes_and_preserves_prior", func(t *testing.T) {
		l := existingInstallation(t)
		before := seedBackups(t, l, earlier...)
		if db, err := openWith(t, l, failOnly(l.Backups(), osFS), nil); err == nil || db != nil || !errors.Is(err, syscall.EIO) {
			t.Fatalf("Open = %v, %v; want the migration aborted at the directory flush", db, err)
		}
		requireNotMigrated(t, l)
		after := backupHashes(t, l)
		if !slices.Equal(names(after), names(before)) {
			t.Fatalf("backups = %v, want the prior %v with nothing new published", names(after), names(before))
		}
		for name, hash := range before {
			if after[name] != hash {
				t.Fatalf("prior copy %s changed bytes across the unflushed publication", name)
			}
		}
		if err := verify(t.Context(), filepath.Join(l.Backups(), earlier[2])); err != nil {
			t.Logf("seeded prior %s is not a database (expected for seeded bytes): %v", earlier[2], err)
		}
	})
}

// TestOpsSourceCopyJournalConsumer proves the SAME typed source-copy journal
// record is consumed through Resume by its own handler only: a complete
// retire record finishes without ever reaching the legacy auth reconcile, a
// legacy record resumes unchanged through the legacy path, and a nil handler,
// a mismatched record and malformed bytes all refuse while retaining the
// journal bytes exactly.
func TestOpsSourceCopyJournalConsumer(t *testing.T) {
	t.Run("material_record_consumed_never_reaches_auth_reconcile", func(t *testing.T) {
		ctx := t.Context()
		l := Layout{Dir: t.TempDir()}
		working, final := l.SourceCopyWorking(), l.SourceCopyFinal()
		const marker = "ops-gate-classified-source"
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
		if err := writeJournal(osRestoreFS, l, Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
			OperationID: "op-gate", Phase: SourceCopyPhaseRetire, BoundaryID: "movie001.source_copy.retire", NewDigest: digest,
		}}); err != nil {
			t.Fatal(err)
		}

		rec := &recorder{}
		out, err := Resume(ctx, l, RestoreOptions{Reconcile: rec.reconcile, SourceCopy: FinishSourceCopy})
		if err != nil {
			t.Fatal(err)
		}
		if out.KindOf() != JournalKindSourceCopy || rec.calls != 0 {
			t.Fatalf("resume = %+v reconcile calls %d, want source-copy consumed with the auth callback untouched", out, rec.calls)
		}
		if _, err := os.Lstat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("journal after consumption = %v, want removed", err)
		}
		if _, err := os.Lstat(working); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("working copy after retire = %v, want retired", err)
		}
		if after, err := fileSum(final); err != nil || after != digest {
			t.Fatalf("final digest after consumption = %q, %v; want %q untouched", after, err, digest)
		}
	})

	t.Run("legacy_record_resumes_unchanged", func(t *testing.T) {
		l := Layout{Dir: t.TempDir()}
		if err := writeJournal(osRestoreFS, l, Recovery{
			Phase: PhaseBeforeReplace, SnapshotSHA256: "a", RecoveryPath: filepath.Join(l.Dir, "restore-1.db"), Epoch: 2,
		}); err != nil {
			t.Fatal(err)
		}
		rec := &recorder{}
		sourceCopyCalled := false
		out, err := Resume(t.Context(), l, RestoreOptions{
			Reconcile: rec.reconcile,
			SourceCopy: func(context.Context, Layout, Recovery) error {
				sourceCopyCalled = true
				return nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if out.KindOf() != JournalKindLegacy || sourceCopyCalled || rec.calls != 0 {
			t.Fatalf("legacy resume kind %q sourceCopy %v reconcile %d, want the legacy path only", out.KindOf(), sourceCopyCalled, rec.calls)
		}
		if _, err := os.Lstat(l.Journal()); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("legacy journal after resume = %v, want removed by the legacy path", err)
		}
	})

	t.Run("nil_handler_mismatch_and_malformed_retain_journal", func(t *testing.T) {
		ctx := t.Context()
		l := Layout{Dir: t.TempDir()}
		if err := writeJournal(osRestoreFS, l, Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
			OperationID: "op-gate-refused", Phase: SourceCopyPhaseProject, BoundaryID: "movie001.source_copy.project",
		}}); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(l.Journal())
		if err != nil {
			t.Fatal(err)
		}
		rec := &recorder{}
		if _, err := Resume(ctx, l, RestoreOptions{Reconcile: rec.reconcile}); !errors.Is(err, ErrSourceCopyUnavailable) {
			t.Fatalf("resume without a source-copy handler = %v, want ErrSourceCopyUnavailable", err)
		}
		if after, err := os.ReadFile(l.Journal()); err != nil || string(after) != string(before) {
			t.Fatalf("refused journal changed: %q, %v", after, err)
		}
		if rec.calls != 0 {
			t.Fatalf("auth reconcile ran %d times on a source-copy record, want never", rec.calls)
		}

		// A legacy record handed to the source-copy finisher is a mismatch,
		// and a retire record naming a digest no final carries is unknown.
		if err := FinishSourceCopy(ctx, l, Recovery{Phase: PhaseBeforeReplace}); !errors.Is(err, ErrSourceCopyMismatch) {
			t.Fatalf("finish a legacy record = %v, want ErrSourceCopyMismatch", err)
		}
		if err := FinishSourceCopy(ctx, l, Recovery{Kind: JournalKindSourceCopy, SourceCopy: &SourceCopyRecovery{
			OperationID: "op-gate-refused", Phase: SourceCopyPhaseRetire, BoundaryID: "b", NewDigest: digestOfZeros(),
		}}); !errors.Is(err, ErrSourceCopyUnknown) {
			t.Fatalf("finish with no matching final = %v, want ErrSourceCopyUnknown", err)
		}

		// Malformed journal bytes refuse at Resume and stay byte-identical.
		malformed := Layout{Dir: t.TempDir()}
		if err := os.MkdirAll(malformed.Dir, 0o700); err != nil {
			t.Fatal(err)
		}
		body := []byte("{not a journal\n")
		if err := os.WriteFile(malformed.Journal(), body, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Resume(ctx, malformed, RestoreOptions{Reconcile: rec.reconcile, SourceCopy: FinishSourceCopy}); !errors.Is(err, ErrJournalInvalid) {
			t.Fatalf("malformed journal resume = %v, want ErrJournalInvalid", err)
		}
		if after, err := os.ReadFile(malformed.Journal()); err != nil || string(after) != string(body) {
			t.Fatalf("malformed journal changed: %q, %v", after, err)
		}

		// A source-copy kind with no arm is refused by dispatch, retained.
		armless := Layout{Dir: t.TempDir()}
		raw, err := json.Marshal(Recovery{Kind: JournalKindSourceCopy})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(armless.Journal(), append(raw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Resume(ctx, armless, RestoreOptions{Reconcile: rec.reconcile, SourceCopy: FinishSourceCopy}); !errors.Is(err, ErrJournalInvalid) {
			t.Fatalf("arm-less source-copy resume = %v, want ErrJournalInvalid", err)
		}
		if _, err := os.Lstat(armless.Journal()); err != nil {
			t.Fatalf("arm-less journal removed on refusal: %v", err)
		}
		if rec.calls != 0 {
			t.Fatalf("auth reconcile ran %d times across refusals, want never", rec.calls)
		}
	})
}

func digestOfZeros() string {
	b := make([]byte, 32)
	for i := range b {
		b[i] = '0'
	}
	return string(b)
}
