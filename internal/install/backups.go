package install

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Backup classes: what produced a published database copy. Manual copies
// come from an operator request, scheduled copies from the persisted
// backup schedule firing the same backup.create work, and pre-migration
// copies from the migration hook. The class is in the published name, so
// retention can tell scheduled copies from protected manual ones.
const (
	BackupManual        = "manual"
	BackupScheduled     = "scheduled"
	BackupPreMigration  = "pre_migration"
	BackupValid         = "valid"
	BackupInvalid       = "invalid"
	backupExamineLimit  = 500
	backupTokenHexChars = 32
)

// ErrBackupNotFound: no owned backup carries this token.
var ErrBackupNotFound = errors.New("install: backup_not_found")

// scheduledBackupName matches exactly the files CreateScheduledBackup
// publishes; the scheduled- stem keeps them apart from manual copies.
var scheduledBackupName = regexp.MustCompile(`^scheduled-([0-9a-f]{32})\.db$`)

// manualBackupName matches exactly the files CreateManualBackup publishes:
// a 32-hex token in the backups directory, never a caller-chosen path.
var manualBackupName = regexp.MustCompile(`^([0-9a-f]{32})\.db$`)

// backupTokenPattern admits the owned file stems a caller may name: a
// manual token, a scheduled token or a published pre-migration stem.
var backupTokenPattern = regexp.MustCompile(`^(?:[0-9a-f]{32}|scheduled-[0-9a-f]{32}|pre-migration-[0-9]+-[0-9]{8}T[0-9]{6}\.[0-9]{9}Z)$`)

// BackupRecord is the filesystem truth of one published copy: its identity,
// class, digest, size, schema and validation outcome. Validation is earned
// by an integrity and foreign-key check of the file itself, never carried
// over from another copy's result.
type BackupRecord struct {
	Token         string
	Class         string
	CreatedAt     time.Time
	SchemaVersion int64
	SHA256        string
	SizeBytes     int64
	Validation    string
}

// backupFS is the filesystem seam of manual publication, with the same
// fault-injection role snapshotFS has for the pre-migration hook.
type backupFS struct {
	namespaceBarrier func() error
	mkdirAll         func(path string, perm os.FileMode) error
	syncFile         func(path string) error
	syncDir          func(path string) error
	link             func(oldpath, newpath string) error
	available        func(dir string) (int64, error)
	newToken         func() (string, error)
}

var osBackupFS = backupFS{
	namespaceBarrier: namespaceBarrier,
	mkdirAll:         os.MkdirAll,
	syncFile:         syncFile,
	syncDir:          syncDir,
	link:             os.Link,
	available:        availableDiskBytes,
	newToken:         newBackupToken,
}

func newBackupToken() (string, error) {
	var b [backupTokenHexChars / 2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// CreateManualBackup publishes one database-only manual backup: a committed
// snapshot in a same-directory temporary file, integrity and foreign-key
// validation, owner-only mode and file flush, no-replacement link into the
// backups directory, then the directory flush. A failure before the link
// leaves nothing published; a failure of the directory flush after it
// removes the just-linked file, so no partial copy is ever listed as ready.
// Manual copies are never pruned here: retention belongs to the scheduled
// owner and the newest-three rule stays with pre-migration snapshots.
func CreateManualBackup(ctx context.Context, db *store.DB, l Layout) (BackupRecord, error) {
	return createBackup(ctx, osBackupFS, db, l, BackupManual)
}

// CreateScheduledBackup publishes one database-only scheduled backup, the
// same validated publication under a scheduled- stem so scheduled
// retention can own exactly these copies and no others.
func CreateScheduledBackup(ctx context.Context, db *store.DB, l Layout) (BackupRecord, error) {
	return createBackup(ctx, osBackupFS, db, l, BackupScheduled)
}

func createManualBackup(ctx context.Context, fsys backupFS, db *store.DB, l Layout) (BackupRecord, error) {
	return createBackup(ctx, fsys, db, l, BackupManual)
}

func createBackup(ctx context.Context, fsys backupFS, db *store.DB, l Layout, class string) (record BackupRecord, err error) {
	if err := fsys.namespaceBarrier(); err != nil {
		return BackupRecord{}, err
	}
	dir := l.Backups()
	publishedBytes, err := directoryBytes(dir)
	if err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_create: %w", err)
	}
	current := fileSizeBytes(l.DB())
	if err := checkCapacity(l.Dir, fsys.available, current, current, publishedBytes); err != nil {
		return BackupRecord{}, err
	}
	if err := fsys.mkdirAll(dir, 0o700); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_create: %w", err)
	}
	if err := fsys.syncDir(l.Dir); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_create: %w", err)
	}
	token, err := fsys.newToken()
	if err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_create: %w", err)
	}
	stem := token
	if class == BackupScheduled {
		stem = "scheduled-" + token
	}
	tmp := filepath.Join(dir, ".tmp-"+class+"-"+token)
	final := filepath.Join(dir, stem+".db")
	linked := false
	defer func() {
		if err == nil {
			return
		}
		if linked {
			err = errors.Join(err, removeIfPresent(final))
		}
		err = errors.Join(err, removeIfPresent(tmp))
	}()

	if err := db.SnapshotInto(ctx, tmp); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_create: %w", err)
	}
	if err := verify(ctx, tmp); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_verify: %w", err)
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_flush: %w", err)
	}
	if err := fsys.syncFile(tmp); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_flush: %w", err)
	}
	// Link, never rename: a name that appeared since any earlier look stays
	// untouched and this publication fails instead of replacing it.
	if err := fsys.link(tmp, final); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_publish: %w", err)
	}
	linked = true
	if err := fsys.syncDir(dir); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_publish: %w", err)
	}
	if err := removeIfPresent(tmp); err != nil {
		return BackupRecord{}, fmt.Errorf("install: backup_publish: %w", err)
	}
	linked = false // published and durable through both flushes
	return inspectBackupFile(ctx, final, stem, class)
}

// InspectBackup reads one owned copy by token without writing it. A missing
// or foreign name is ErrBackupNotFound, never an empty record.
func InspectBackup(ctx context.Context, l Layout, token string) (BackupRecord, error) {
	if !backupTokenPattern.MatchString(token) {
		return BackupRecord{}, fmt.Errorf("%w: %s", ErrBackupNotFound, token)
	}
	class := BackupManual
	switch {
	case strings.HasPrefix(token, "pre-migration-"):
		class = BackupPreMigration
	case strings.HasPrefix(token, "scheduled-"):
		class = BackupScheduled
	}
	path := filepath.Join(l.Backups(), token+".db")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return BackupRecord{}, fmt.Errorf("%w: %s", ErrBackupNotFound, token)
	}
	return inspectBackupFile(ctx, path, token, class)
}

// ListBackups returns one bounded page of owned copies, newest first. At
// most backupExamineLimit owned names are examined per call; foreign files
// in the directory are neither counted nor shown. after is the token of the
// last record of the previous page ("" for the first). Validation, digest
// and schema are read from each returned file itself, so an invalid copy is
// listed as invalid rather than silently dropped.
func ListBackups(ctx context.Context, l Layout, class, after string, limit int) (items []BackupRecord, more bool, err error) {
	if limit < 1 {
		limit = 50
	}
	if limit > backupExamineLimit {
		limit = backupExamineLimit
	}
	dir := l.Backups()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	type candidate struct {
		token   string
		class   string
		name    string
		modTime time.Time
	}
	var candidates []candidate
	examined := 0
	for _, e := range entries {
		if examined >= backupExamineLimit {
			break
		}
		name := e.Name()
		var token, kind string
		switch {
		case manualBackupName.MatchString(name):
			token, kind = manualBackupName.FindStringSubmatch(name)[1], BackupManual
		case scheduledBackupName.MatchString(name):
			token, kind = strings.TrimSuffix(name, ".db"), BackupScheduled
		case snapshotName.MatchString(name):
			token, kind = strings.TrimSuffix(name, ".db"), BackupPreMigration
		default:
			continue
		}
		if class != "" && kind != class {
			continue
		}
		if !e.Type().IsRegular() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		examined++
		candidates = append(candidates, candidate{token: token, class: kind, name: name, modTime: info.ModTime()})
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if c := b.modTime.Compare(a.modTime); c != 0 {
			return c
		}
		return strings.Compare(b.name, a.name)
	})
	start := 0
	if after != "" {
		found := false
		for i, c := range candidates {
			if c.token == after {
				start = i + 1
				found = true
				break
			}
		}
		if !found {
			start = len(candidates)
		}
	}
	page := candidates[start:]
	more = len(page) > limit
	if more {
		page = page[:limit]
	}
	items = make([]BackupRecord, 0, len(page))
	for _, c := range page {
		record, err := inspectBackupFile(ctx, filepath.Join(dir, c.name), c.token, c.class)
		if err != nil {
			continue
		}
		items = append(items, record)
	}
	return items, more, nil
}

// inspectBackupFile derives one record from the file as it stands: size and
// digest streamed from its bytes, validation from a fresh integrity and
// foreign-key check, schema version from its own migration record.
func inspectBackupFile(ctx context.Context, path, token, class string) (BackupRecord, error) {
	info, err := os.Stat(path)
	if err != nil {
		return BackupRecord{}, err
	}
	digest, err := backupSHA256(path)
	if err != nil {
		return BackupRecord{}, err
	}
	validation := BackupValid
	if err := verify(ctx, path); err != nil {
		validation = BackupInvalid
	}
	return BackupRecord{
		Token:         token,
		Class:         class,
		CreatedAt:     info.ModTime().UTC(),
		SchemaVersion: backupSchemaVersion(ctx, path),
		SHA256:        digest,
		SizeBytes:     info.Size(),
		Validation:    validation,
	}, nil
}

func backupSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// backupSchemaVersion reads the highest applied migration the copy itself
// records. A copy with no migration record reports 0, never the live
// database's version borrowed as its own.
func backupSchemaVersion(ctx context.Context, path string) (version int64) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return 0
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "PRAGMA query_only = 1"); err != nil {
		return 0
	}
	var applied sql.NullInt64
	if err := conn.QueryRowContext(ctx,
		"SELECT MAX(version_id) FROM goose_db_version WHERE is_applied = 1").Scan(&applied); err != nil {
		return 0
	}
	if !applied.Valid || applied.Int64 < 0 {
		return 0
	}
	return applied.Int64
}
