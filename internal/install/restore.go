package install

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
	_ "modernc.org/sqlite" // the driver ReadAuthority and the recovery copy open the files with
)

var (
	// ErrRestoreUnsupported: this platform has no proven namespace-durability
	// barrier for the restore journal, the recovery copy and the replacement, so
	// every restore and every journal continuation is refused before anything is
	// created or changed.
	ErrRestoreUnsupported = errors.New("install: restore_unsupported: restore is not supported on Windows yet; nothing was changed")
	// ErrRestoreInProgress: a restore journal exists, so the installation is
	// still recovering. Start the server to finish it.
	ErrRestoreInProgress = errors.New("install: restore_in_progress: a restore journal is present; start the server to finish it")
	// ErrAuthorizationStateUnavailable: the current database does not hold the
	// identity and access rows a restore must preserve, so there is nothing to
	// restore over.
	ErrAuthorizationStateUnavailable = errors.New("install: authorization_state_unavailable: the current database has no identity and user state to restore over")
	// ErrInstallationMismatch: the snapshot names no installation or another one
	// than the current database does.
	ErrInstallationMismatch = errors.New("install: installation_mismatch: the snapshot does not belong to this installation")
	// ErrSnapshotInvalid: the snapshot is not a database this binary can restore.
	ErrSnapshotInvalid = errors.New("install: snapshot_invalid: the file is not a restorable Boxset database")
	// ErrSnapshotNewer: the snapshot was written by a newer Boxset.
	ErrSnapshotNewer = errors.New("install: snapshot_newer: the snapshot was written by a newer Boxset than this binary")
	// ErrFileNotAuthority: the file cannot be read as an installation database.
	ErrFileNotAuthority = errors.New("install: the file is not a readable installation database")
	// ErrSecretFileUnsafe: the file that holds a key is not an owner-only regular
	// file of the bytes its name promises.
	ErrSecretFileUnsafe = errors.New("install: key_unsafe: the key file is not an owner-only regular file of the named bytes")
	// ErrSecretInput: the file a credential is read from is not an owner-only
	// regular file within the byte bound.
	ErrSecretInput = errors.New("install: input_invalid: the file is not an owner-only regular file of 1 byte to the bound")
	// errProbePending stops the store's migration inspection at the first pending
	// migration, so a probe never changes the file it reads.
	errProbePending = errors.New("install: probe stopped at a pending migration")

	// ErrImportedRemovalMissing: the pinned current copy retains removed imported
	// blocklist evidence but no participant is composed, so the restore must not
	// replace the database.
	ErrImportedRemovalMissing = errors.New("install: imported_removal_capture_missing: the current policy needs its imported removal participant")
	// ErrImportedRemovalInvalid: the pinned capture does not match its manifest.
	ErrImportedRemovalInvalid = errors.New("install: imported_removal_capture_invalid: the pinned imported removal capture is unusable")
	// ErrImportedRemovalIncomplete: reconciliation stopped before every captured
	// record was proven; the journal and pinned copy stay as the fence.
	ErrImportedRemovalIncomplete = errors.New("install: imported_removal_reconcile_incomplete: the imported removal capture is not fully reconciled")
	// ErrImportedRemovalIdentityConflict: the target row under the same identity
	// retains different accepted evidence, so neither input may overwrite it.
	ErrImportedRemovalIdentityConflict = errors.New("install: imported_removal_identity_conflict: the target row retains different accepted evidence")

	// Capture bounds: one pinned current copy never accumulates unbounded rows,
	// fragments or bytes before it is refused.
	maxImportedRemovalRows   = 1000000
	maxImportedRemovalChunks = 4096
	maxImportedRemovalBytes  = 268435456
)

// Restore-removal boundary ids. Each id names ONE emit statement on the
// restore path; a fault at that statement carries only this fixed text, never
// the wrapped error's own words (which may carry records, paths or secrets).
const (
	leafParticipant     = "movie008.restore.removal.participant"
	leafCapture         = "movie008.restore.removal.capture"
	leafLimit           = "movie008.restore.removal.limit"
	leafVerify          = "movie008.restore.removal.verify"
	leafCopyFileSync    = "movie008.restore.removal.copy_file_sync"
	leafCopyDirSync     = "movie008.restore.removal.copy_dir_sync"
	leafJournalWrite    = "movie008.restore.removal.journal_write"
	leafJournalFileSync = "movie008.restore.removal.journal_file_sync"
	leafJournalRename   = "movie008.restore.removal.journal_rename"
	leafJournalDirSync  = "movie008.restore.removal.journal_dir_sync"
	leafResumePin       = "movie008.restore.removal.resume_pin"
	leafHeader          = "movie008.restore.removal.header"
	leafFragment        = "movie008.restore.removal.fragment"
	leafFieldVerify     = "movie008.restore.removal.field_verify"
	leafSeal            = "movie008.restore.removal.seal"
	leafOverlay         = "movie008.restore.removal.overlay"
	leafComplete        = "movie008.restore.removal.complete"
)

// leafFault is the fixed-text fault of one restore-removal boundary. Its
// Error() names only the boundary; the cause stays reachable via Unwrap for
// errors.Is checks but is never printed, so a hostile cause cannot leak a
// record, path, key or credential into a log line.
type leafFault struct {
	id  string
	err error
}

func (e leafFault) Error() string { return "install: restore_removal_failed boundary=" + e.id }
func (e leafFault) Unwrap() error { return e.err }

func wrapLeaf(id string, err error) error {
	if err == nil {
		return nil
	}
	return leafFault{id: id, err: err}
}

// SecretSyncError: a key file's platform barrier did not complete. Stage names
// which one (file or dir on unix, metadata on Windows) so the operator knows what
// to fix before retrying.
type SecretSyncError struct {
	Stage string
	Err   error
}

func (e *SecretSyncError) Error() string {
	return "install: key_sync_failed stage=" + e.Stage + ": " + e.Err.Error()
}

func (e *SecretSyncError) Unwrap() error { return e.Err }

// Phase is where a restore journal stands.
type Phase string

const (
	// PhaseBeforeReplace: the recovery copy is being made; the replacement has
	// not been committed. A journal found in this phase is discarded.
	PhaseBeforeReplace Phase = "before-replacement"
	// PhaseReconcile: the replacement is committed to happen. A journal found in
	// this phase is completed: the staged snapshot is put in place, migrated and
	// reconciled before access resumes.
	PhaseReconcile Phase = "reconcile"
)

// recoverystamp is the UTC layout of a recovery copy's name.
const recoverystamp = snapshotStamp

// Recovery is the durable record of one restore, written before the recovery
// copy exists and kept until reconciliation committed. Kind is empty for the
// unchanged legacy restore journal; "source-copy" selects the typed source-copy
// arm and is never passed to the legacy restore or auth callback. The imported
// removal fields bind the generation-fenced current-policy capture that must be
// reconciled from the pinned current copy, never recaptured from the replacement.
type Recovery struct {
	Phase          Phase               `json:"phase"`
	SnapshotSHA256 string              `json:"snapshot_sha256"`
	RecoveryPath   string              `json:"recovery_path"`
	RecoverySHA256 string              `json:"recovery_sha256"`
	Epoch          int64               `json:"epoch"`
	Kind           string              `json:"kind,omitempty"`
	SourceCopy     *SourceCopyRecovery `json:"source_copy,omitempty"`

	ImportedRemovals *ImportedRemovalManifest `json:"imported_removals,omitempty"`
	ImportedProgress *ImportedRemovalProgress `json:"imported_progress,omitempty"`

	Everyday         *EverydayManifest `json:"everyday,omitempty"`
	EverydayProgress *EverydayProgress `json:"everyday_progress,omitempty"`
}

// ImportedRemovalManifest is the bounded generation-fenced capture description.
// It carries identities, counts and digests; the complete accepted rows stay in
// the pinned current-policy copy and are never recaptured from the replacement.
type ImportedRemovalManifest struct {
	Version        string `json:"version"`
	InstallationID string `json:"installationId"`
	Epoch          int64  `json:"epoch"`
	RowCount       int64  `json:"rowCount"`
	EncodedBytes   int64  `json:"encodedBytes"`
	Chunks         int64  `json:"chunks"`
	SHA256         string `json:"sha256"`
}

// ImportedRemovalProgress is one bounded reconciliation cursor. AfterID is the
// last committed record; Done is only true after the whole manifest verified.
type ImportedRemovalProgress struct {
	ManifestSHA256 string `json:"manifestSha256"`
	Epoch          int64  `json:"epoch"`
	AfterID        int64  `json:"afterId"`
	Done           bool   `json:"done"`
}

// ImportedRemovalParticipant restores the current-policy removed imported
// blocklist evidence. Source is the install-opened read-only pinned current
// copy; destination is the restored store so reconciliation uses its admitted
// writer. The concrete implementation lives in the queue owner.
type ImportedRemovalParticipant interface {
	Capture(ctx context.Context, src *sql.DB, r Recovery) (ImportedRemovalManifest, error)
	Verify(ctx context.Context, src *sql.DB, r Recovery, m ImportedRemovalManifest) error
	Reconcile(ctx context.Context, src *sql.DB, dest *store.DB, r Recovery, m ImportedRemovalManifest, p ImportedRemovalProgress) (ImportedRemovalProgress, bool, error)
}

// Journal record kinds. The zero value is the unchanged legacy restore.
const (
	JournalKindLegacy     = ""
	JournalKindRestore    = "restore"
	JournalKindSourceCopy = "source-copy"
	// MaxJournalBytes bounds one decoded journal record. The source-copy arm is
	// at most 64 KiB; the legacy record stays far below it.
	MaxJournalBytes = 64 << 10
)

// Source-copy journal phases. They are distinct from the legacy restore phases:
// a source-copy record never enters the legacy replacement machine.
const (
	SourceCopyPhaseClassify = "classify"
	SourceCopyPhaseProject  = "project"
	SourceCopyPhaseValidate = "validate"
	SourceCopyPhasePublish  = "publish"
	SourceCopyPhaseRetire   = "retire"
)

var (
	// ErrJournalInvalid: the journal bytes do not decode as one complete record.
	ErrJournalInvalid = errors.New("install: restore journal: invalid record")
	// ErrJournalKind: the record names a kind this path does not handle.
	ErrJournalKind = errors.New("install: restore journal: kind misdispatch")
	// ErrSourceCopyUnavailable: a source-copy journal is present but no handler
	// that owns its paths is composed, so nothing is discarded or guessed at.
	ErrSourceCopyUnavailable = errors.New("install: source_copy_unavailable: no source-copy handler is composed")
	// ErrSourceCopyMismatch: the record does not belong to the source-copy path.
	ErrSourceCopyMismatch = errors.New("install: source_copy_mismatch: the journal is not a source-copy record")
	// ErrSourceCopyUnknown: a source-copy operation stopped before its durable
	// retire record, so the publication outcome is unknown. The journal and every
	// owned artifact are retained; nothing is guessed or re-run blindly.
	ErrSourceCopyUnknown = errors.New("install: source_copy_unknown: the source-copy publication outcome is unknown")
	// ErrSourceCopyPreflight: the layout does not hold a regular working copy, or
	// the final replacement already exists, so this publication must not start.
	// Nothing is journaled or written.
	ErrSourceCopyPreflight = errors.New("install: source_copy_preflight: the source-copy paths are not ready for publication")
)

// SourceCopyRecovery is the typed source-copy arm. It records only bounded
// non-secret operation identity and classified state; it never carries source
// payload, a raw path, a title, a URL, a key or a credential.
type SourceCopyRecovery struct {
	OperationID string `json:"operation_id"`
	Phase       string `json:"phase"`
	BoundaryID  string `json:"boundary_id"`
	Reason      string `json:"reason,omitempty"`
	// UnknownOf names the phase whose durable outcome is unknown. A record that
	// carries it is retained and refused by the resume handler, never replayed
	// as if its publication had completed.
	UnknownOf string   `json:"unknown_of,omitempty"`
	OldDigest string   `json:"old_digest,omitempty"`
	NewDigest string   `json:"new_digest,omitempty"`
	Holders   []string `json:"holders,omitempty"`
}

// Validate accepts one source-copy phase and its required non-secret fields.
func (s SourceCopyRecovery) Validate() error {
	if len(s.OperationID) < 1 || len(s.OperationID) > 128 || len(s.BoundaryID) < 1 || len(s.BoundaryID) > 128 {
		return fmt.Errorf("%w: source-copy operation or boundary missing", ErrJournalInvalid)
	}
	switch s.Phase {
	case SourceCopyPhaseClassify, SourceCopyPhaseProject, SourceCopyPhaseValidate, SourceCopyPhasePublish, SourceCopyPhaseRetire:
	default:
		return fmt.Errorf("%w: source-copy phase %q", ErrJournalInvalid, s.Phase)
	}
	if len(s.OldDigest) > 64 || len(s.NewDigest) > 64 || len(s.Holders) > 64 {
		return fmt.Errorf("%w: source-copy arm overbound", ErrJournalInvalid)
	}
	if s.UnknownOf != "" {
		valid := false
		for _, phase := range []string{SourceCopyPhaseClassify, SourceCopyPhaseProject, SourceCopyPhaseValidate, SourceCopyPhasePublish, SourceCopyPhaseRetire} {
			if s.UnknownOf == phase {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("%w: source-copy unknown phase %q", ErrJournalInvalid, s.UnknownOf)
		}
	}
	return nil
}

// KindOf is the record's declared journal kind. The zero value is the legacy
// restore; a source-copy record always names its kind and is never inferred
// from the arm it carries.
func (r Recovery) KindOf() string { return r.Kind }

// Dispatch validates the record and returns the path it belongs to. A
// source-copy record must carry its arm and no legacy replacement fields; a
// legacy record must carry no source-copy arm, so an absent kind plus an arm
// is refused instead of being guessed at.
func Dispatch(r Recovery) (string, error) {
	switch r.Kind {
	case JournalKindLegacy, JournalKindRestore:
		if r.SourceCopy != nil {
			return "", fmt.Errorf("%w: absent kind carries a source-copy arm", ErrJournalKind)
		}
		if r.Phase != PhaseBeforeReplace && r.Phase != PhaseReconcile {
			return "", fmt.Errorf("%w: legacy phase %q", ErrJournalInvalid, r.Phase)
		}
		return r.Kind, nil
	case JournalKindSourceCopy:
		if r.SourceCopy == nil {
			return "", fmt.Errorf("%w: source-copy record has no arm", ErrJournalInvalid)
		}
		if r.Phase != "" || r.SnapshotSHA256 != "" || r.RecoveryPath != "" || r.RecoverySHA256 != "" {
			return "", fmt.Errorf("%w: source-copy record carries legacy fields", ErrJournalKind)
		}
		if err := r.SourceCopy.Validate(); err != nil {
			return "", err
		}
		return JournalKindSourceCopy, nil
	}
	return "", fmt.Errorf("%w: unknown kind %q", ErrJournalKind, r.Kind)
}

// Journal is the restore journal of the data directory.
func (l Layout) Journal() string { return filepath.Join(l.Dir, "restore.journal") }

// SourceCopyWorking is the owned staging copy a source-copy operation projects
// from; SourceCopyFinal is the validated replacement it publishes separately.
func (l Layout) SourceCopyWorking() string { return filepath.Join(l.Dir, ".source-copy-working.db") }
func (l Layout) SourceCopyFinal() string   { return filepath.Join(l.Dir, ".source-copy-final.db") }

// Restore preview states. A preview only classifies; it never stages,
// replaces, pins or resumes anything.
const (
	RestorePreviewValid               = "valid"
	RestorePreviewInvalid             = "invalid"
	RestorePreviewMissing             = "missing"
	RestorePreviewKeyRequired         = "key_required"
	RestorePreviewPlatformUnsupported = "platform_unsupported"
	RestorePreviewRecoveryRequired    = "recovery_required"
)

// RestorePreview is the read-only classification of one candidate copy for
// the stopped restore. Identity fields stay empty until the copy itself was
// inspected, so a missing or refused candidate never borrows the live
// database's facts.
type RestorePreview struct {
	State         string
	Token         string
	Class         string
	SHA256        string
	SizeBytes     int64
	SchemaVersion int64
	Validation    string
	ReasonCode    string
}

// PreviewRestore classifies token for a stopped restore without writing:
// no pin, no staging, no journal change. keyAvailable reports whether a
// recorded key id is present and matching in this installation; nil skips
// the key check. The platform barrier runs first, exactly as Restore does,
// so an unsupported platform is refused before anything is inspected.
func PreviewRestore(ctx context.Context, l Layout, token string, keyAvailable func(string) bool) (RestorePreview, error) {
	return previewRestore(ctx, l, token, namespaceBarrier, keyAvailable)
}

func previewRestore(ctx context.Context, l Layout, token string, barrier func() error, keyAvailable func(string) bool) (RestorePreview, error) {
	if err := barrier(); err != nil {
		if errors.Is(err, ErrSnapshotUnsupported) {
			return RestorePreview{State: RestorePreviewPlatformUnsupported, ReasonCode: "restore_unsupported"}, nil
		}
		return RestorePreview{}, err
	}
	if _, err := os.Lstat(l.Journal()); err == nil {
		return RestorePreview{State: RestorePreviewRecoveryRequired, ReasonCode: "restore_in_progress"}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return RestorePreview{}, err
	}
	if token == "" {
		return RestorePreview{State: RestorePreviewMissing, ReasonCode: "backup_missing"}, nil
	}
	if !backupTokenPattern.MatchString(token) {
		return RestorePreview{State: RestorePreviewInvalid, ReasonCode: "backup_invalid"}, nil
	}
	record, err := InspectBackup(ctx, l, token)
	if errors.Is(err, ErrBackupNotFound) {
		return RestorePreview{State: RestorePreviewMissing, ReasonCode: "backup_missing"}, nil
	}
	if err != nil {
		return RestorePreview{}, err
	}
	out := RestorePreview{
		Token: record.Token, Class: record.Class, SHA256: record.SHA256,
		SizeBytes: record.SizeBytes, SchemaVersion: record.SchemaVersion, Validation: record.Validation,
	}
	if record.Validation != BackupValid {
		out.State = RestorePreviewInvalid
		out.ReasonCode = "backup_invalid"
		return out, nil
	}
	if keyAvailable != nil {
		ids, err := recordedKeyIDsInFile(ctx, filepath.Join(l.Backups(), token+".db"))
		if err != nil {
			out.State = RestorePreviewInvalid
			out.ReasonCode = "backup_invalid"
			return out, nil
		}
		for _, id := range ids {
			if !keyAvailable(id) {
				out.State = RestorePreviewKeyRequired
				out.ReasonCode = "key_missing"
				return out, nil
			}
		}
	}
	out.State = RestorePreviewValid
	return out, nil
}

// recordedKeyIDsInFile reads the key ids a database file itself records,
// through a read-only connection. A file without the secret tables records
// none; Restore's own probe refuses such a copy later if it is unusable.
func recordedKeyIDsInFile(ctx context.Context, path string) ([]string, error) {
	db, err := openPinned(ctx, path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	var tables int
	if err := db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('secret', 'installation_key')`).Scan(&tables); err != nil {
		return nil, err
	}
	if tables == 0 {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx,
		`SELECT DISTINCT key_id FROM secret UNION SELECT key_id FROM installation_key ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// ErrCapacityInsufficient: the target volume cannot hold the staged snapshot,
// the pinned recovery copy and the new publication at the same time. Nothing
// is created or replaced when admission refuses.
var ErrCapacityInsufficient = errors.New("install: capacity_insufficient: the volume cannot hold the restore and publication copies")

// directoryBytes sums the regular files directly under dir. Absence is zero.
func directoryBytes(dir string) (int64, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var total int64
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return 0, err
		}
		if info.Mode().IsRegular() && info.Size() > 0 && info.Size() <= 1<<62-total {
			total += info.Size()
		}
	}
	return total, nil
}

// fileSizeBytes is the size of one regular file; absence is zero.
func fileSizeBytes(path string) int64 {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return info.Size()
}

// checkCapacity admits one phase only when the volume can hold every copy the
// phase keeps at once: the current file, published snapshots, the staged copy,
// the recovery copy and one publication/restore growth allowance.
func checkCapacity(dir string, probe func(string) (int64, error), current, staged, snapshots int64) error {
	const growth = 64 << 20
	available, err := probe(dir)
	if err != nil {
		return fmt.Errorf("install: capacity_probe: %w", err)
	}
	var need int64
	for _, part := range []int64{current, staged, snapshots} {
		if part < 0 || part > 1<<62-need {
			return ErrCapacityInsufficient
		}
		need += part
	}
	if need > 1<<62-growth {
		return ErrCapacityInsufficient
	}
	need += growth
	if available < need {
		return fmt.Errorf("%w: need=%d available=%d", ErrCapacityInsufficient, need, available)
	}
	return nil
}

// RestoreStaged is where the snapshot is staged before it replaces the database.
func (l Layout) RestoreStaged() string { return filepath.Join(l.Dir, ".restore.db") }

// RecoveryDir holds the recovery copies a restore retained.
func (l Layout) RecoveryDir() string { return filepath.Join(l.Dir, "recovery") }

// AuthorityUser is one account as a database file holds it.
type AuthorityUser struct {
	ID          int64
	Username    string
	UsernameKey string
	PasswordPHC string
	Role        string
	Disabled    int64
	Revision    int64
	CreatedAt   int64
}

// AuthoritySetup is the one-time first-admin credential as a file holds it.
// ConsumedAt is 0 while setup is open.
type AuthoritySetup struct {
	TokenSHA256 string
	ConsumedAt  int64
}

// AuthorityBinding is one explicit identity binding as a file holds it. A
// restore preserves the pinned copy's enablement and revisions, never the
// snapshot's: an unlink committed after the snapshot cannot resurrect.
type AuthorityBinding struct {
	ID                     int64
	Revision               int64
	UserID                 int64
	SourceKind             string
	ProviderID             sql.NullInt64
	ProviderConfigRevision sql.NullInt64
	ForwardConfigID        sql.NullInt64
	ForwardConfigRevision  sql.NullInt64
	Issuer                 string
	Subject                string
	Enabled                int64
	CreatedAt              int64
}

// AuthorityProvider is the fencing-relevant slice of one provider row: its
// enablement, revision and group-map revision. Provider configuration
// content stays with the restored file's own rows.
type AuthorityProvider struct {
	ID               int64
	Revision         int64
	Enabled          int64
	Issuer           string
	GroupMapRevision int64
}

// Authority is the identity and access state of one database file: what a
// restore must preserve from the current installation and never take from the
// snapshot.
type Authority struct {
	InstallID string
	Epoch     int64
	Users     []AuthorityUser
	Setup     *AuthoritySetup
	// Bindings and Providers are the pinned identity rows (empty when the
	// file predates the identity tables; IdentityCapable says whether the
	// tables exist at all, so a capable file is never read as an empty one).
	Bindings        []AuthorityBinding
	Providers       []AuthorityProvider
	IdentityCapable bool
}

// HasAuthority reports whether a file already holds access state: any account,
// a consumed setup credential, or any identity binding or provider. A file
// without it is never authority for another file's snapshot.
func (a Authority) HasAuthority() bool {
	return len(a.Users) > 0 || (a.Setup != nil && a.Setup.ConsumedAt > 0) || len(a.Bindings) > 0 || len(a.Providers) > 0
}

// ReadAuthority reads the identity and access rows of an existing database file.
// It creates nothing, changes nothing and refuses a file that is not a readable
// installation database.
func ReadAuthority(ctx context.Context, path string) (a Authority, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return a, fmt.Errorf("%w: %s is not a non-empty regular file", ErrFileNotAuthority, path)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	defer func() { err = errors.Join(err, conn.Close()) }()
	if _, err := conn.ExecContext(ctx, "PRAGMA query_only = 1"); err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	var verdict []string
	rows, err := conn.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return a, errors.Join(fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err), rows.Close())
		}
		verdict = append(verdict, line)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	if len(verdict) != 1 || verdict[0] != "ok" {
		return a, fmt.Errorf("%w: %s: integrity_check %s", ErrFileNotAuthority, path, strings.Join(verdict, "; "))
	}
	switch err := conn.QueryRowContext(ctx, "SELECT install_id, restore_epoch FROM installation WHERE id = 1").Scan(&a.InstallID, &a.Epoch); {
	case errors.Is(err, sql.ErrNoRows):
		a.InstallID, a.Epoch = "", 0
	case err != nil:
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	var setup AuthoritySetup
	switch err := conn.QueryRowContext(ctx, "SELECT token_sha256, coalesce(consumed_at, 0) FROM setup WHERE id = 1").Scan(&setup.TokenSHA256, &setup.ConsumedAt); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	default:
		a.Setup = &setup
	}
	rows, err = conn.QueryContext(ctx, "SELECT id, username, username_key, password_phc, role, disabled, revision, created_at FROM user ORDER BY id")
	if err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	for rows.Next() {
		var u AuthorityUser
		if err := rows.Scan(&u.ID, &u.Username, &u.UsernameKey, &u.PasswordPHC, &u.Role, &u.Disabled, &u.Revision, &u.CreatedAt); err != nil {
			return a, errors.Join(fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err), rows.Close())
		}
		a.Users = append(a.Users, u)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	// Identity section: a file whose schema predates the identity tables
	// reads as not capable (empty is then truthful); a capable file with
	// only one of the two tables is corrupt, never an empty default.
	var identityTables int
	if err := conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('identity_binding', 'identity_provider')").Scan(&identityTables); err != nil {
		return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
	}
	switch identityTables {
	case 0:
	case 2:
		a.IdentityCapable = true
		brows, err := conn.QueryContext(ctx, "SELECT id, revision, user_id, source_kind, provider_id, provider_config_revision, forward_config_id, forward_config_revision, issuer, subject, enabled, created_at FROM identity_binding ORDER BY id")
		if err != nil {
			return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
		}
		for brows.Next() {
			var b AuthorityBinding
			if err := brows.Scan(&b.ID, &b.Revision, &b.UserID, &b.SourceKind, &b.ProviderID, &b.ProviderConfigRevision, &b.ForwardConfigID, &b.ForwardConfigRevision, &b.Issuer, &b.Subject, &b.Enabled, &b.CreatedAt); err != nil {
				return a, errors.Join(fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err), brows.Close())
			}
			a.Bindings = append(a.Bindings, b)
		}
		if err := errors.Join(brows.Err(), brows.Close()); err != nil {
			return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
		}
		prows, err := conn.QueryContext(ctx, "SELECT id, revision, enabled, issuer, group_map_revision FROM identity_provider ORDER BY id")
		if err != nil {
			return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
		}
		for prows.Next() {
			var p AuthorityProvider
			if err := prows.Scan(&p.ID, &p.Revision, &p.Enabled, &p.Issuer, &p.GroupMapRevision); err != nil {
				return a, errors.Join(fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err), prows.Close())
			}
			a.Providers = append(a.Providers, p)
		}
		if err := errors.Join(prows.Err(), prows.Close()); err != nil {
			return a, fmt.Errorf("%w: %s: %w", ErrFileNotAuthority, path, err)
		}
	default:
		return a, fmt.Errorf("%w: %s: identity section is incomplete", ErrFileNotAuthority, path)
	}
	return a, nil
}

// ClientConfigReceiptKeyIDs returns the digest key every retained client.config
// receipt names, in every job state. Each row must decode as one complete
// config.1 record; a malformed row is an error, never a silently omitted key.
// It is read-only and opens no writer.
func ClientConfigReceiptKeyIDs(ctx context.Context, db *store.DB) (ids []string, err error) {
	err = db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := storedb.New(tx).ListClientConfigReceiptRecords(ctx)
		if err != nil {
			return err
		}
		for _, row := range rows {
			params, err := storedb.DecodeClientConfigReceiptParams(row.Params)
			if err != nil {
				return fmt.Errorf("%w: client.config receipt %d: %w", ErrFileNotAuthority, row.ID, err)
			}
			ids = append(ids, params.DigestKeyID)
		}
		return nil
	})
	return ids, err
}

// RestoreOptions carries what a restore needs from its caller.
type RestoreOptions struct {
	// Reconcile applies the pinned pre-replacement authority to the restored file
	// in one Write before the installation is ready. Required.
	Reconcile func(ctx context.Context, db *store.DB, current Authority, r Recovery) error
	// Snapshot publishes the pre-migration snapshot a restored file needs before
	// it is migrated. Nil refuses such a migration with store.ErrBackupRequired.
	Snapshot func(ctx context.Context, l Layout, p store.Pending) error
	// SourceCopy finishes one interrupted source-copy journal record. Nil is the
	// mapped refusal ErrSourceCopyUnavailable: a source-copy record is never
	// handed to the legacy replacement machine.
	SourceCopy func(ctx context.Context, l Layout, r Recovery) error
	// ImportedRemovals captures and reconciles the current-policy removed
	// imported blocklist evidence from the pinned current copy. Nil is allowed
	// only for a proven empty capture; retained removed rows refuse the restore.
	ImportedRemovals ImportedRemovalParticipant
	// Everyday captures and reconciles the current everyday rows
	// (preferences, shortcuts, replay requests, calendar feeds and their
	// children) from the pinned current copy. Nil is allowed only for a
	// proven empty capture; retained everyday rows refuse the restore.
	Everyday EverydayParticipant
	// RestoredFiles adopts unknown bin entries from the restored roots. Nil
	// leaves the roots untouched; a composed installation supplies the fileplace
	// owner so recovery never invents a second inventory.
	RestoredFiles func(ctx context.Context, db *store.DB) error
	// Log receives the fixed restore observations; it must be a redacting logger.
	Log *slog.Logger

	fs restoreFS // platform seam; the tests fail a step on demand
}

// requireNamespace runs the platform barrier. It is the same barrier a snapshot
// takes, and its own error says only that the platform cannot make a namespace
// change durable; a restore reports its own reason, so `boxset restore` and a
// start over a journal refuse with one vocabulary.
func (f restoreFS) requireNamespace() error {
	if err := f.namespaceBarrier(); err != nil {
		if errors.Is(err, ErrSnapshotUnsupported) {
			return ErrRestoreUnsupported
		}
		return err
	}
	return nil
}

// restoreFS is the filesystem seam of a restore: the steps a proof needs to stop
// inside (an interrupted replacement) and the platform barrier.
type restoreFS struct {
	namespaceBarrier  func() error
	syncFile          func(path string) error
	syncDir           func(path string) error
	rename            func(oldpath, newpath string) error
	lstat             func(path string) (os.FileInfo, error)
	readFile          func(path string, max int64) ([]byte, error)
	writeFile         func(name string, data []byte, perm fs.FileMode) error
	now               func() time.Time
	available         func(dir string) (int64, error)
	beforeReplacement func() error                                           // test seam: after the recovery copy, before the committed replacement
	afterReplacement  func() error                                           // test seam: after the replacement, before the pre-ready Write
	afterReconcile    func() error                                           // test seam: after the pre-ready Write, before the journal is removed
	copyFileSync      func(path string) error                                // leaf seam: recovery-copy file sync only
	copyDirSync       func(path string) error                                // leaf seam: recovery-copy directory sync only
	journalWrite      func(name string, data []byte, perm fs.FileMode) error // leaf seam: journal tmp write only
	journalFileSync   func(path string) error                                // leaf seam: journal tmp file sync only
	journalRename     func(oldpath, newpath string) error                    // leaf seam: journal rename only
	journalDirSync    func(path string) error                                // leaf seam: journal directory sync only
	resumePin         func() error                                           // leaf seam: resume pinned-copy validation return only
	completeVerify    func() error                                           // leaf seam: final verification return in finish only
}

var osRestoreFS = restoreFS{
	namespaceBarrier: namespaceBarrier,
	syncFile:         syncFile,
	syncDir:          syncDir,
	rename:           os.Rename,
	lstat:            os.Lstat,
	readFile:         readBoundedFile,
	writeFile:        os.WriteFile,
	now:              time.Now,
}

func (o RestoreOptions) withDefaults() RestoreOptions {
	if o.fs.namespaceBarrier == nil {
		o.fs = osRestoreFS
	}
	if o.fs.available == nil {
		o.fs.available = availableDiskBytes
	}
	return o
}

// Restore replaces the database of the stopped installation l with snapshot,
// keeping a recovery copy of the current state and applying the current
// authority to the restored file before access resumes. It calls the platform
// namespace barrier first, then takes the lifetime lock without waiting, so a
// running server is refused and every later step runs under the lock.
//
// Nothing about the current installation is taken from the snapshot: the
// installation identity must match, the current file must already hold the
// access state, and the pinned recovery copy is the only revocation authority
// the reconciliation applies.
func Restore(ctx context.Context, l Layout, snapshot string, opts RestoreOptions) (out Recovery, err error) {
	opts = opts.withDefaults()
	if opts.Reconcile == nil {
		return out, errors.New("install: restore needs the reconciliation step")
	}
	// Windows refuses here, before the lock, the snapshot file or any journal.
	if err := opts.fs.requireNamespace(); err != nil {
		return out, err
	}
	lock, err := Acquire(l.Dir)
	if err != nil {
		return out, err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	if _, err := opts.fs.lstat(l.Journal()); err == nil {
		return out, ErrRestoreInProgress
	} else if !errors.Is(err, fs.ErrNotExist) {
		return out, fmt.Errorf("install: restore: %w", err)
	}

	// Stage the snapshot and validate its schema before anything is journaled: a
	// newer snapshot, a broken hash record or a file that is not a store is
	// refused with the current database untouched and no journal left behind.
	staged := l.RestoreStaged()
	// A staged copy and the log a previous attempt left are this installation's
	// own leftovers: a stale log would otherwise be replayed into the file this
	// attempt stages.
	if err := removeStaged(staged); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	published, err := directoryBytes(l.Backups())
	if err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if err := checkCapacity(l.Dir, opts.fs.available, fileSizeBytes(l.DB())+published, fileSizeBytes(snapshot), fileSizeBytes(snapshot)); err != nil {
		return out, err
	}
	if err := copyFile(snapshot, staged); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	discardStaged := true
	defer func() {
		if discardStaged {
			err = errors.Join(err, removeStaged(staged))
		}
	}()
	if err := opts.fs.syncFile(staged); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	// VACUUM INTO and any plain copy write the file in rollback-journal mode; the
	// staged file must already be the WAL file the pools and the restored
	// installation assume, and its log must be empty before it is renamed.
	if err := requireWAL(ctx, staged); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if _, err := probeSnapshot(ctx, staged); err != nil {
		return out, err
	}
	if err := checkpointAndDropLog(ctx, staged); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	snapSum, err := fileSum(snapshot)
	if err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	snap, err := ReadAuthority(ctx, staged)
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrSnapshotInvalid, err)
	}
	if snap.InstallID == "" {
		return out, ErrInstallationMismatch
	}

	current, err := ReadAuthority(ctx, l.DB())
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrAuthorizationStateUnavailable, err)
	}
	if current.InstallID == "" {
		return out, fmt.Errorf("%w: the current database names no installation", ErrAuthorizationStateUnavailable)
	}
	if current.InstallID != snap.InstallID {
		return out, ErrInstallationMismatch
	}
	if snap.HasAuthority() && !current.HasAuthority() {
		return out, fmt.Errorf("%w: the snapshot holds access state the current installation does not", ErrAuthorizationStateUnavailable)
	}

	out = Recovery{
		Phase:          PhaseBeforeReplace,
		SnapshotSHA256: snapSum,
		RecoveryPath:   filepath.Join(l.RecoveryDir(), "restore-"+opts.fs.now().UTC().Format(recoverystamp)+".db"),
		Epoch:          max(current.Epoch, snap.Epoch) + 1,
	}
	if err := writeJournal(opts.fs, l, out); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	// The recovery copy is the current state, WAL frames included: a main-file
	// copy would miss every committed frame still in the log.
	if err := os.MkdirAll(l.RecoveryDir(), 0o700); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if err := vacuumInto(ctx, l.DB(), out.RecoveryPath); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if err := requireWAL(ctx, out.RecoveryPath); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if err := checkpointAndDropLog(ctx, out.RecoveryPath); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	copySyncFile := opts.fs.copyFileSync
	if copySyncFile == nil {
		copySyncFile = opts.fs.syncFile
	}
	if err := copySyncFile(out.RecoveryPath); err != nil {
		return out, fmt.Errorf("install: restore: %w", wrapLeaf(leafCopyFileSync, err))
	}
	copySyncDir := opts.fs.copyDirSync
	if copySyncDir == nil {
		copySyncDir = opts.fs.syncDir
	}
	if err := copySyncDir(l.RecoveryDir()); err != nil {
		return out, fmt.Errorf("install: restore: %w", wrapLeaf(leafCopyDirSync, err))
	}
	if out.RecoverySHA256, err = fileSum(out.RecoveryPath); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if err := writeJournal(opts.fs, l, out); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	// The copy must read back as the installation's own current authority; a copy
	// that does not is never authority for the replacement.
	pinned, err := ReadAuthority(ctx, out.RecoveryPath)
	if err != nil {
		return out, fmt.Errorf("%w: %w", ErrAuthorizationStateUnavailable, err)
	}
	if pinned.InstallID != current.InstallID {
		return out, ErrInstallationMismatch
	}
	if _, err := probeSnapshot(ctx, out.RecoveryPath); err != nil {
		return out, err
	}
	// The current-policy removal overlay is captured from the pinned current copy
	// and durably published with the reconcile-phase journal before replacement.
	// A refused or incomplete capture leaves the current database authoritative.
	if err := captureImportedRemovals(ctx, opts, &out); err != nil {
		return out, err
	}
	// The everyday set is captured from the same pinned copy and published
	// with the same journal before replacement; a refusal here likewise
	// leaves the current database authoritative.
	if err := captureEveryday(ctx, opts, &out); err != nil {
		return out, err
	}

	if opts.fs.beforeReplacement != nil {
		if err := opts.fs.beforeReplacement(); err != nil {
			return out, err
		}
	}
	// The replacement is committed to happen from here: the journal names the
	// reconcile phase before the database file changes, so a crash on either side
	// of the rename resumes rather than discards.
	out.Phase = PhaseReconcile
	if err := writeJournal(opts.fs, l, out); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	// The journal now names the staged copy, so a replacement that fails here
	// leaves it for the resume that finishes what the journal committed to.
	discardStaged = false
	if err := replace(ctx, opts.fs, l, staged); err != nil {
		return out, fmt.Errorf("install: restore: %w", err)
	}
	if opts.fs.afterReplacement != nil {
		if err := opts.fs.afterReplacement(); err != nil {
			return out, err
		}
	}
	if err := finish(ctx, l, out, pinned, opts); err != nil {
		return out, err
	}
	return out, nil
}

// PublishSourceCopy is the production writer of one source-copy operation. It
// records the operation before the projection starts, advances the record to
// retire after the residue-refusing publication, retires the owned working copy
// and clears the journal once the operation committed. A crash at any point
// leaves the record Resume dispatches to its handler.
//
// shortcut: no production flow produces a source copy yet, so this writer is
// verified by TestPublishSourceCopyWritesAndClearsJournal but trigger-deferred;
// the first producer is later ingestion/refresh (008/011/M15), and it must call
// this writer rather than invent a second publication path.
func PublishSourceCopy(ctx context.Context, l Layout, markers []string, record Recovery, project func(*sql.Tx) error) error {
	workingPath := l.SourceCopyWorking()
	destPath := l.SourceCopyFinal()
	record.Kind = JournalKindSourceCopy
	if record.SourceCopy == nil {
		return fmt.Errorf("%w: a source-copy publication needs its arm", ErrSourceCopyMismatch)
	}
	if len(markers) == 0 {
		return fmt.Errorf("%w: a source-copy publication needs at least one marker", ErrSourceCopyMismatch)
	}
	for _, marker := range markers {
		if strings.TrimSpace(marker) == "" {
			return fmt.Errorf("%w: a source-copy publication needs non-blank markers", ErrSourceCopyMismatch)
		}
	}
	record.SourceCopy.UnknownOf = SourceCopyPhaseProject
	if kind, err := Dispatch(record); err != nil || kind != JournalKindSourceCopy {
		return errors.Join(ErrSourceCopyMismatch, err)
	}
	if err := osRestoreFS.requireNamespace(); err != nil {
		return err
	}
	if _, err := osRestoreFS.lstat(destPath); err == nil {
		return fmt.Errorf("%w: the final replacement already exists", ErrSourceCopyPreflight)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %v", ErrSourceCopyPreflight, err)
	}
	if info, err := osRestoreFS.lstat(workingPath); err != nil {
		return fmt.Errorf("%w: the working copy: %v", ErrSourceCopyPreflight, err)
	} else if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: the working copy is not a regular file", ErrSourceCopyPreflight)
	}
	if err := writeJournal(osRestoreFS, l, record); err != nil {
		return err
	}
	if err := ProjectSourceCopy(ctx, workingPath, destPath, markers, project); err != nil {
		return err
	}
	// The final replacement must be durable before the working copy is retired:
	// file bytes, then the directory entry.
	if err := osRestoreFS.syncFile(destPath); err != nil {
		return err
	}
	if err := osRestoreFS.syncDir(filepath.Dir(destPath)); err != nil {
		return err
	}
	digest, err := fileSum(destPath)
	if err != nil {
		return err
	}
	record.SourceCopy.UnknownOf = ""
	record.SourceCopy.NewDigest = digest
	record.SourceCopy.Phase = SourceCopyPhaseRetire
	if err := writeJournal(osRestoreFS, l, record); err != nil {
		return err
	}
	if err := RetireSourceCopyWorking(workingPath, markers...); err != nil {
		return err
	}
	if err := osRestoreFS.syncDir(filepath.Dir(workingPath)); err != nil {
		return err
	}
	return clearJournal(osRestoreFS, l)
}

// FinishSourceCopy is the production resume handler of a source-copy journal.
// A retire record names a fully validated final replacement: the final must still
// hash to the recorded digest, then the owned working copy is retired. A record
// that stopped earlier has an unknown publication outcome; it is retained with
// ErrSourceCopyUnknown and no artifact is guessed at or re-run.
func FinishSourceCopy(ctx context.Context, l Layout, r Recovery) error {
	if r.KindOf() != JournalKindSourceCopy || r.SourceCopy == nil {
		return ErrSourceCopyMismatch
	}
	arm := r.SourceCopy
	if arm.UnknownOf != "" {
		return fmt.Errorf("%w: stopped in %s", ErrSourceCopyUnknown, arm.UnknownOf)
	}
	if arm.Phase != SourceCopyPhaseRetire {
		return fmt.Errorf("%w: phase %s", ErrSourceCopyUnknown, arm.Phase)
	}
	if arm.NewDigest == "" {
		return fmt.Errorf("%w: no final digest", ErrSourceCopyUnknown)
	}
	final := l.SourceCopyFinal()
	if _, err := os.Lstat(final); err != nil {
		return fmt.Errorf("%w: %v", ErrSourceCopyUnknown, err)
	}
	for _, sidecar := range RetainedSourceCopyArtifacts(final)[1:] {
		switch _, err := os.Lstat(sidecar); {
		case err == nil:
			return fmt.Errorf("%w: retained final sidecar %s", ErrSourceCopyUnknown, filepath.Base(sidecar))
		case !errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("%w: %v", ErrSourceCopyUnknown, err)
		}
	}
	digest, err := fileSum(final)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSourceCopyUnknown, err)
	}
	if digest != arm.NewDigest {
		return fmt.Errorf("%w: final digest does not match", ErrSourceCopyUnknown)
	}
	if err := verify(ctx, final); err != nil {
		return fmt.Errorf("%w: %v", ErrSourceCopyUnknown, err)
	}
	if err := RetireSourceCopyWorking(l.SourceCopyWorking()); err != nil {
		return fmt.Errorf("%w: retire: %w", ErrSourceCopyUnknown, err)
	}
	if err := osRestoreFS.syncDir(l.Dir); err != nil {
		return fmt.Errorf("%w: sync: %w", ErrSourceCopyUnknown, err)
	}
	return nil
}

// openPinned opens the journal-pinned current copy read-only. The copy is
// complete and checkpointed before it is pinned; nothing opens a writer.
func openPinned(ctx context.Context, path string) (*sql.DB, error) {
	if _, err := os.Lstat(path); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	u := url.URL{Scheme: "file", Path: path}
	db, err := sql.Open("sqlite", u.String()+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	if err := db.PingContext(ctx); err != nil {
		return nil, errors.Join(fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err), db.Close())
	}
	return db, nil
}

// verifyEmptyImportedRemovals proves a source without the imported removal
// tables, or with them but no retained removed row, needs no participant.
func verifyEmptyImportedRemovals(ctx context.Context, src *sql.DB) error {
	var tables int
	if err := src.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'blocklist'`).Scan(&tables); err != nil {
		return fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	if tables == 0 {
		return nil
	}
	var removed int
	if err := src.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM blocklist WHERE origin = 'imported' AND state = 'removed'`).Scan(&removed); err != nil {
		return fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	if removed > 0 {
		return ErrImportedRemovalMissing
	}
	return nil
}

// validateImportedRemovalManifest bounds the capture one participant publishes.
// The same limits apply before replacement and on resume, so an over-bound
// manifest is refused instead of being reconciled in part.
func validateImportedRemovalManifest(m ImportedRemovalManifest) error {
	if m.Version != "imported_removal_1" {
		return fmt.Errorf("%w: manifest version", ErrImportedRemovalInvalid)
	}
	if m.RowCount < 0 || m.RowCount > int64(maxImportedRemovalRows) {
		return fmt.Errorf("%w: capture row bound", ErrImportedRemovalInvalid)
	}
	if m.Chunks < 0 || m.Chunks > int64(maxImportedRemovalRows)*int64(maxImportedRemovalChunks) {
		return fmt.Errorf("%w: capture fragment bound", ErrImportedRemovalInvalid)
	}
	if m.EncodedBytes < 0 || m.EncodedBytes > int64(maxImportedRemovalBytes) {
		return fmt.Errorf("%w: capture byte bound", ErrImportedRemovalInvalid)
	}
	return nil
}

// captureImportedRemovals reads the pinned current copy before replacement and
// publishes its bounded manifest in the reconcile journal.
func captureImportedRemovals(ctx context.Context, opts RestoreOptions, r *Recovery) error {
	src, err := openPinned(ctx, r.RecoveryPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if opts.ImportedRemovals == nil {
		if err := verifyEmptyImportedRemovals(ctx, src); err != nil {
			return fmt.Errorf("%w: %w", err, wrapLeaf(leafParticipant, err))
		}
		return nil
	}
	manifest, err := opts.ImportedRemovals.Capture(ctx, src, *r)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrImportedRemovalInvalid, wrapLeaf(leafCapture, err))
	}
	if err := validateImportedRemovalManifest(manifest); err != nil {
		return fmt.Errorf("%w: %w", err, wrapLeaf(leafLimit, err))
	}
	if manifest.Epoch != r.Epoch {
		return fmt.Errorf("%w: manifest generation", ErrImportedRemovalInvalid)
	}
	if err := opts.ImportedRemovals.Verify(ctx, src, *r, manifest); err != nil {
		return fmt.Errorf("%w: %w", ErrImportedRemovalInvalid, wrapLeaf(leafVerify, err))
	}
	r.ImportedRemovals = &manifest
	r.ImportedProgress = &ImportedRemovalProgress{ManifestSHA256: manifest.SHA256, Epoch: manifest.Epoch}
	return nil
}

// finishImportedRemovals reconciles the captured overlay from the same pinned
// copy after replacement. It never reads the replacement as current deletion
// authority; a source without a captured manifest must prove itself empty.
func finishImportedRemovals(ctx context.Context, opts RestoreOptions, r Recovery, dest *store.DB) error {
	src, err := openPinned(ctx, r.RecoveryPath)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if r.ImportedRemovals == nil {
		return verifyEmptyImportedRemovals(ctx, src)
	}
	if opts.ImportedRemovals == nil {
		return ErrImportedRemovalMissing
	}
	manifest := *r.ImportedRemovals
	if err := validateImportedRemovalManifest(manifest); err != nil {
		return err
	}
	if manifest.Epoch != r.Epoch {
		return fmt.Errorf("%w: manifest generation", ErrImportedRemovalInvalid)
	}
	if err := opts.ImportedRemovals.Verify(ctx, src, r, manifest); err != nil {
		return fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	// An empty capture names no removed row, so the pinned copy needs no overlay
	// and a source that predates the blocklist tables is resumed unchanged.
	if manifest.RowCount == 0 {
		return nil
	}
	progress := ImportedRemovalProgress{ManifestSHA256: manifest.SHA256, Epoch: manifest.Epoch}
	if r.ImportedProgress != nil {
		progress = *r.ImportedProgress
	}
	for attempt := int64(0); attempt <= manifest.RowCount; attempt++ {
		next, done, err := opts.ImportedRemovals.Reconcile(ctx, src, dest, r, manifest, progress)
		if err != nil {
			// A target row that already owns different accepted evidence is its
			// own refusal: the command names the conflict, not a generic stop.
			if errors.Is(err, ErrImportedRemovalIdentityConflict) {
				return err
			}
			return fmt.Errorf("%w: %w", ErrImportedRemovalIncomplete, err)
		}
		if done {
			return nil
		}
		if next.AfterID <= progress.AfterID {
			return fmt.Errorf("%w: reconciliation made no progress after %d", ErrImportedRemovalIncomplete, progress.AfterID)
		}
		progress = next
	}
	return fmt.Errorf("%w: reconciliation exceeded its record bound", ErrImportedRemovalIncomplete)
}

// OriginalImportedRemovalRecovery is the production scalar participant over the
// existing 00014 rows. It reads the original explicit columns and fragments; it
// imports no domain or server code and never recaptures from the replacement.
type OriginalImportedRemovalRecovery struct {
	headerHook      func() error // leaf seam: new-row header claim writer only
	fragmentHook    func() error // leaf seam: fragment insert writer only
	fieldVerifyHook func() error // leaf seam: existing-row complete-field equality only
	sealHook        func() error // leaf seam: existing-row seal writer only
	overlayHook     func() error // leaf seam: existing-row removal overlay writer only
}

type importedRemovalRecord struct {
	ID                   int64    `json:"id"`
	TitleID              *int64   `json:"titleId,omitempty"`
	ReleaseKey           string   `json:"releaseKey"`
	Title                string   `json:"title"`
	Protocol             string   `json:"protocol"`
	Indexer              string   `json:"indexer"`
	Infohash             string   `json:"infohash"`
	Reason               string   `json:"reason"`
	Origin               string   `json:"origin"`
	State                string   `json:"state"`
	ImportedIdentity     string   `json:"importedIdentity"`
	ImportedMaterial     string   `json:"importedMaterial"`
	ImportedResult       string   `json:"importedResult"`
	ImportedRelationship string   `json:"importedRelationship"`
	SourceHeader         string   `json:"sourceHeader"`
	SealedAt             *int64   `json:"sealedAt,omitempty"`
	CreatedAt            int64    `json:"createdAt"`
	RemovedAt            *int64   `json:"removedAt,omitempty"`
	Chunks               []string `json:"chunks"`
}

const removalColumns = `id, title_id, release_key, title, protocol, indexer, infohash, reason, origin, state,
	imported_identity, imported_material, imported_result, imported_relationship, source_header,
	sealed_at, created_at, removed_at`

func readInstallRemoval(ctx context.Context, src *sql.DB, id int64) (importedRemovalRecord, [][]byte, error) {
	var (
		record        importedRemovalRecord
		title, sealed sql.NullInt64
		removed       sql.NullInt64
	)
	err := src.QueryRowContext(ctx, `SELECT `+removalColumns+` FROM blocklist
		WHERE id = ? AND origin = 'imported' AND state = 'removed'`, id).Scan(
		&record.ID, &title, &record.ReleaseKey, &record.Title, &record.Protocol, &record.Indexer,
		&record.Infohash, &record.Reason, &record.Origin, &record.State, &record.ImportedIdentity,
		&record.ImportedMaterial, &record.ImportedResult, &record.ImportedRelationship,
		&record.SourceHeader, &sealed, &record.CreatedAt, &removed)
	if err != nil {
		return record, nil, err
	}
	if title.Valid {
		value := title.Int64
		record.TitleID = &value
	}
	if sealed.Valid {
		value := sealed.Int64
		record.SealedAt = &value
	}
	if removed.Valid {
		value := removed.Int64
		record.RemovedAt = &value
	}
	rows, err := src.QueryContext(ctx, `SELECT payload FROM blocklist_imported_chunk
		WHERE blocklist_id = ? ORDER BY ordinal`, id)
	if err != nil {
		return record, nil, err
	}
	defer func() { _ = rows.Close() }()
	var chunks [][]byte
	var chunkBytes int64
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return record, nil, err
		}
		if len(payload) == 0 || len(payload) > 65536 {
			return record, nil, ErrImportedRemovalInvalid
		}
		chunkBytes += int64(len(payload))
		if len(chunks) >= maxImportedRemovalChunks || chunkBytes > int64(maxImportedRemovalBytes) {
			return record, nil, fmt.Errorf("%w: fragment bound", ErrImportedRemovalInvalid)
		}
		chunks = append(chunks, payload)
	}
	return record, chunks, rows.Err()
}

func canonicalInstallRemoval(record importedRemovalRecord) ([]byte, error) {
	return json.Marshal(record)
}

// Capture summarizes every removed imported row of the pinned current copy.
func (OriginalImportedRemovalRecovery) Capture(ctx context.Context, src *sql.DB, r Recovery) (ImportedRemovalManifest, error) {
	return captureRemovedImported(ctx, src, r)
}

// Verify recomputes the manifest over the same pinned source.
func (OriginalImportedRemovalRecovery) Verify(ctx context.Context, src *sql.DB, r Recovery, m ImportedRemovalManifest) error {
	again, err := captureRemovedImported(ctx, src, r)
	if err != nil {
		return err
	}
	if again != m {
		return fmt.Errorf("%w: manifest does not match the pinned copy", ErrImportedRemovalInvalid)
	}
	return nil
}

// Reconcile restores one bounded batch of removed imported rows.
func (o OriginalImportedRemovalRecovery) Reconcile(ctx context.Context, src *sql.DB, dest *store.DB, r Recovery, m ImportedRemovalManifest, p ImportedRemovalProgress) (ImportedRemovalProgress, bool, error) {
	if p.Epoch != m.Epoch || p.ManifestSHA256 != m.SHA256 {
		return p, false, fmt.Errorf("%w: progress generation", ErrImportedRemovalInvalid)
	}
	var id int64
	err := src.QueryRowContext(ctx, `SELECT id FROM blocklist
		WHERE origin = 'imported' AND state = 'removed' AND id > ? ORDER BY id LIMIT 1`, p.AfterID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		p.Done = true
		return p, true, nil
	}
	if err != nil {
		return p, false, err
	}
	record, chunks, err := readInstallRemoval(ctx, src, id)
	if err != nil {
		return p, false, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	if err := dest.Write(ctx, func(tx *sql.Tx) error {
		return o.reconcileInstallRemoval(ctx, tx, record, chunks)
	}); err != nil {
		return p, false, err
	}
	p.AfterID = id
	return p, false, nil
}

func captureRemovedImported(ctx context.Context, src *sql.DB, r Recovery) (ImportedRemovalManifest, error) {
	m := ImportedRemovalManifest{Version: "imported_removal_1", Epoch: r.Epoch}
	if err := src.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&m.InstallationID); err != nil {
		return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	var tables int
	if err := src.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'blocklist'`).Scan(&tables); err != nil {
		return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	if tables == 0 {
		return m, nil
	}
	rows, err := src.QueryContext(ctx, `SELECT id FROM blocklist
		WHERE origin = 'imported' AND state = 'removed' ORDER BY id`)
	if err != nil {
		return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
		}
		if len(ids) >= maxImportedRemovalRows {
			_ = rows.Close()
			return m, fmt.Errorf("%w: capture row bound", ErrImportedRemovalInvalid)
		}
		ids = append(ids, id)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
	}
	whole := sha256.New()
	for _, id := range ids {
		record, chunks, err := readInstallRemoval(ctx, src, id)
		if err != nil {
			return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
		}
		record.Chunks = make([]string, 0, len(chunks))
		for _, chunk := range chunks {
			sum := sha256.Sum256(chunk)
			record.Chunks = append(record.Chunks, hex.EncodeToString(sum[:]))
		}
		body, err := canonicalInstallRemoval(record)
		if err != nil {
			return m, fmt.Errorf("%w: %v", ErrImportedRemovalInvalid, err)
		}
		m.RowCount++
		m.EncodedBytes += int64(len(body))
		if m.EncodedBytes > int64(maxImportedRemovalBytes) {
			return m, fmt.Errorf("%w: capture bound", ErrImportedRemovalInvalid)
		}
		whole.Write(body)
		m.Chunks += int64(len(chunks))
	}
	m.SHA256 = hex.EncodeToString(whole.Sum(nil))
	return m, nil
}

func (o OriginalImportedRemovalRecovery) reconcileInstallRemoval(ctx context.Context, tx *sql.Tx, record importedRemovalRecord, chunks [][]byte) error {
	var aliases int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist
		WHERE id = ? OR imported_identity = ?`, record.ID, record.ImportedIdentity).Scan(&aliases); err != nil {
		return err
	}
	if aliases > 1 {
		// The source id and identity each name a different target row: neither
		// row may absorb the other's evidence.
		return fmt.Errorf("%w: removed imported identity %s aliases %d rows",
			ErrImportedRemovalIdentityConflict, record.ImportedIdentity, aliases)
	}
	var existing importedRemovalRecord
	var title, sealedM, removed sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT `+removalColumns+` FROM blocklist
		WHERE id = ? OR imported_identity = ? LIMIT 1`, record.ID, record.ImportedIdentity).Scan(
		&existing.ID, &title, &existing.ReleaseKey, &existing.Title, &existing.Protocol, &existing.Indexer,
		&existing.Infohash, &existing.Reason, &existing.Origin, &existing.State, &existing.ImportedIdentity,
		&existing.ImportedMaterial, &existing.ImportedResult, &existing.ImportedRelationship,
		&existing.SourceHeader, &sealedM, &existing.CreatedAt, &removed)
	switch {
	case err == nil:
		if o.fieldVerifyHook != nil {
			if err := o.fieldVerifyHook(); err != nil {
				return fmt.Errorf("%w: %w", ErrImportedRemovalIdentityConflict, wrapLeaf(leafFieldVerify, err))
			}
		}
		if existing.ID != record.ID || existing.ImportedIdentity != record.ImportedIdentity ||
			existing.ImportedMaterial != record.ImportedMaterial || existing.ImportedResult != record.ImportedResult ||
			existing.ImportedRelationship != record.ImportedRelationship || existing.SourceHeader != record.SourceHeader ||
			existing.ReleaseKey != record.ReleaseKey || existing.Title != record.Title || existing.Protocol != record.Protocol ||
			existing.Indexer != record.Indexer || existing.Infohash != record.Infohash || existing.Reason != record.Reason ||
			existing.CreatedAt != record.CreatedAt {
			return fmt.Errorf("%w: removed imported identity %s changed", ErrImportedRemovalIdentityConflict, record.ImportedIdentity)
		}
		if err := o.reconcileInstallChunks(ctx, tx, record.ID, chunks); err != nil {
			return err
		}
		if err := o.reconcileInstallSeal(ctx, tx, record, sealedM); err != nil {
			return err
		}
		if existing.State == "removed" {
			return nil
		}
		if o.overlayHook != nil {
			if err := o.overlayHook(); err != nil {
				return wrapLeaf(leafOverlay, err)
			}
		}
		removedAt := record.RemovedAt
		if removedAt == nil {
			value := record.CreatedAt
			removedAt = &value
		}
		_, err := tx.ExecContext(ctx, `UPDATE blocklist SET state = 'removed', removed_at = ?
			WHERE id = ? AND state = 'active'`, *removedAt, record.ID)
		return err
	case !errors.Is(err, sql.ErrNoRows):
		return err
	}
	var titleID sql.NullInt64
	if record.TitleID != nil {
		var present int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM title WHERE id = ?`, *record.TitleID).Scan(&present); err != nil {
			return err
		}
		if present == 1 {
			titleID = sql.NullInt64{Int64: *record.TitleID, Valid: true}
		}
	}
	if o.headerHook != nil {
		if err := o.headerHook(); err != nil {
			return wrapLeaf(leafHeader, err)
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO blocklist
		(id, title_id, release_key, title, protocol, indexer, infohash, reason, origin, state,
		 imported_identity, imported_material, imported_result, imported_relationship, source_header,
		 sealed_at, created_at, removed_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'imported', 'removed', ?, ?, ?, ?, ?, ?, ?, ?)`,
		record.ID, titleID, record.ReleaseKey, record.Title, record.Protocol, record.Indexer, record.Infohash,
		record.Reason, record.ImportedIdentity, record.ImportedMaterial, record.ImportedResult,
		record.ImportedRelationship, record.SourceHeader, nil, record.CreatedAt, record.RemovedAt)
	if err != nil {
		return err
	}
	if err := o.reconcileInstallChunks(ctx, tx, record.ID, chunks); err != nil {
		return err
	}
	if record.SealedAt != nil {
		_, err := tx.ExecContext(ctx, `UPDATE blocklist SET sealed_at = ? WHERE id = ? AND sealed_at IS NULL`,
			*record.SealedAt, record.ID)
		return err
	}
	return nil
}

// reconcileInstallSeal restores the pinned seal onto an existing row. Two
// recorded seals must agree: a differing seal is a changed removal, not an
// overwrite.
func (o OriginalImportedRemovalRecovery) reconcileInstallSeal(ctx context.Context, tx *sql.Tx, record importedRemovalRecord, existing sql.NullInt64) error {
	if record.SealedAt == nil {
		return nil
	}
	if existing.Valid {
		if existing.Int64 != *record.SealedAt {
			return fmt.Errorf("%w: removed imported identity %s sealed at %d, not %d",
				ErrImportedRemovalIdentityConflict, record.ImportedIdentity, existing.Int64, *record.SealedAt)
		}
		return nil
	}
	if o.sealHook != nil {
		if err := o.sealHook(); err != nil {
			return wrapLeaf(leafSeal, err)
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE blocklist SET sealed_at = ? WHERE id = ? AND sealed_at IS NULL`,
		*record.SealedAt, record.ID)
	return err
}

func (o OriginalImportedRemovalRecovery) reconcileInstallChunks(ctx context.Context, tx *sql.Tx, blocklistID int64, chunks [][]byte) error {
	for ordinal, payload := range chunks {
		var stored []byte
		err := tx.QueryRowContext(ctx, `SELECT payload FROM blocklist_imported_chunk
			WHERE blocklist_id = ? AND ordinal = ?`, blocklistID, ordinal).Scan(&stored)
		switch {
		case err == nil:
			if string(stored) != string(payload) {
				return fmt.Errorf("%w: removed imported fragment %d changed", ErrImportedRemovalIdentityConflict, ordinal)
			}
			continue
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}
		var sealed sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT sealed_at FROM blocklist WHERE id = ?`, blocklistID).Scan(&sealed); err != nil {
			return err
		}
		if sealed.Valid {
			return fmt.Errorf("%w: sealed row %d lacks fragment %d", ErrImportedRemovalIdentityConflict, blocklistID, ordinal)
		}
		if o.fragmentHook != nil {
			if err := o.fragmentHook(); err != nil {
				return wrapLeaf(leafFragment, err)
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO blocklist_imported_chunk (blocklist_id, ordinal, payload)
			VALUES (?, ?, ?)`, blocklistID, ordinal, payload); err != nil {
			return err
		}
	}
	return nil
}

// clearJournal removes the journal the caller's operation completed.
func clearJournal(fsys restoreFS, l Layout) error {
	if err := removeIfPresent(l.Journal()); err != nil {
		return err
	}
	return fsys.syncDir(l.Dir)
}

// Resume finishes or discards the restore a journal records. The caller holds
// the lifetime lock. Where the platform has no namespace barrier every journal is
// refused before it is read, so nothing is discarded or resumed there.
func Resume(ctx context.Context, l Layout, opts RestoreOptions) (out Recovery, err error) {
	opts = opts.withDefaults()
	if opts.Reconcile == nil {
		return out, errors.New("install: resume needs the reconciliation step")
	}
	if err := opts.fs.requireNamespace(); err != nil {
		return out, err
	}
	out, ok, err := readJournal(opts.fs, l)
	if err != nil || !ok {
		return out, err
	}
	kind, err := Dispatch(out)
	if err != nil {
		return out, fmt.Errorf("install: resume: %w", err)
	}
	if kind == JournalKindSourceCopy {
		// A source-copy record names its own phases and never enters the legacy
		// replacement machine. The handler that owns the operation's paths
		// completes it; without one the record is refused, not discarded.
		if opts.SourceCopy == nil {
			return out, ErrSourceCopyUnavailable
		}
		if err := opts.SourceCopy(ctx, l, out); err != nil {
			return out, err
		}
		if err := removeIfPresent(l.Journal()); err != nil {
			return out, fmt.Errorf("install: resume: %w", err)
		}
		return out, opts.fs.syncDir(l.Dir)
	}
	switch out.Phase {
	case PhaseBeforeReplace:
		// Nothing was replaced: the staged copy and the journal are this
		// installation's own leftovers.
		errs := []error{removeStaged(l.RestoreStaged())}
		if err := removeIfPresent(l.Journal()); err != nil {
			return out, fmt.Errorf("install: resume: %w", err)
		}
		if err := opts.fs.syncDir(l.Dir); err != nil {
			return out, fmt.Errorf("install: resume: %w", err)
		}
		return out, errors.Join(errs...)
	case PhaseReconcile:
		sum, err := fileSum(out.RecoveryPath)
		if err != nil {
			return out, fmt.Errorf("install: resume: %w", err)
		}
		if out.RecoverySHA256 == "" || sum != out.RecoverySHA256 {
			return out, fmt.Errorf("install: resume: the recovery copy is not the pinned one")
		}
		if opts.fs.resumePin != nil {
			if err := opts.fs.resumePin(); err != nil {
				return out, fmt.Errorf("install: resume: %w", wrapLeaf(leafResumePin, err))
			}
		}
		pinned, err := ReadAuthority(ctx, out.RecoveryPath)
		if err != nil {
			return out, fmt.Errorf("%w: %w", ErrAuthorizationStateUnavailable, err)
		}
		if err := replace(ctx, opts.fs, l, l.RestoreStaged()); err != nil {
			return out, fmt.Errorf("install: resume: %w", err)
		}
		if err := finish(ctx, l, out, pinned, opts); err != nil {
			return out, err
		}
		return out, nil
	default:
		return out, fmt.Errorf("install: resume: unknown journal phase %q", out.Phase)
	}
}

// replace puts the staged snapshot in place of the database. A close of every
// earlier connection is the caller's: a -wal or -shm left beside the database
// would otherwise be replayed into the restored file and mix two states.
func replace(ctx context.Context, fsys restoreFS, l Layout, staged string) error {
	if _, err := fsys.lstat(staged); errors.Is(err, fs.ErrNotExist) {
		return nil // already replaced before an interruption
	} else if err != nil {
		return err
	}
	// The store's own connections are closed; these two are the log a stopped
	// write may have left behind.
	if err := checkpointAndDropLog(ctx, l.DB()); err != nil {
		return err
	}
	if err := fsys.syncFile(staged); err != nil {
		return err
	}
	// The validation reads reopened the staged file in WAL mode, so it has a log
	// of its own again: a log is never renamed into place with the file it logged.
	if err := dropLog(staged); err != nil {
		return err
	}
	if err := fsys.rename(staged, l.DB()); err != nil {
		return err
	}
	return fsys.syncDir(l.Dir)
}

// finish brings a replaced file up to the binary's schema and applies the pinned
// current authority in one pre-ready Write, then removes the journal.
func finish(ctx context.Context, l Layout, r Recovery, pinned Authority, opts RestoreOptions) (err error) {
	// The restored file is in WAL mode before any pool reads it: VACUUM INTO and a
	// plain copy both write rollback-journal files, and every policy below assumes
	// the log.
	if err := requireWAL(ctx, l.DB()); err != nil {
		return fmt.Errorf("install: restore: %w", err)
	}
	db, err := store.Open(ctx, l.DB(), store.Options{
		Log: opts.Log,
		BeforeMigrate: func(ctx context.Context, p store.Pending) error {
			if opts.Snapshot == nil {
				return store.ErrBackupRequired
			}
			return opts.Snapshot(ctx, l, p)
		},
	})
	if err != nil {
		return fmt.Errorf("install: restore: %w", err)
	}
	closed := false
	defer func() {
		if !closed {
			err = errors.Join(err, db.Close())
		}
	}()
	if err := opts.Reconcile(ctx, db, pinned, r); err != nil {
		return err
	}
	// The recovered file is not exposed until the generation-fenced removed
	// imported blocklist evidence has been completly reconciled from the pinned
	// current copy. The journal stays as the fence when this refuses.
	if err := finishImportedRemovals(ctx, opts, r, db); err != nil {
		return err
	}
	// The captured everyday set is reconciled from the pinned copy before
	// the recovered installation is exposed; the journal stays as the fence
	// when this refuses.
	if err := finishEveryday(ctx, opts, r, db); err != nil {
		return err
	}
	// Unknown bin files the restored database never tracked gain durable
	// adoption before the recovered installation is exposed.
	if opts.RestoredFiles != nil {
		if err := opts.RestoredFiles(ctx, db); err != nil {
			return err
		}
	}
	// A restored file is exposed only when every retained client.config receipt
	// decodes as one complete config.1 record: a malformed receipt is damaged
	// key inventory, never silently dropped or treated as absent.
	if _, err := ClientConfigReceiptKeyIDs(ctx, db); err != nil {
		return err
	}
	if opts.fs.completeVerify != nil {
		if err := opts.fs.completeVerify(); err != nil {
			return wrapLeaf(leafComplete, err)
		}
	}
	if opts.fs.afterReconcile != nil {
		if err := opts.fs.afterReconcile(); err != nil {
			return err
		}
	}
	if err := db.Close(); err != nil {
		closed = true
		return fmt.Errorf("install: restore: %w", err)
	}
	closed = true
	if err := removeIfPresent(l.Journal()); err != nil {
		return fmt.Errorf("install: restore: %w", err)
	}
	return opts.fs.syncDir(l.Dir)
}

// requireWAL asserts that the database file is in WAL mode, the mode every pool
// policy and every credential write assumes.
func requireWAL(ctx context.Context, path string) error {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	var mode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode = WAL").Scan(&mode); err != nil {
		return err
	}
	if !strings.EqualFold(mode, "wal") {
		return fmt.Errorf("install: the restored file reads journal_mode %q, want wal", mode)
	}
	return nil
}

// checkpointAndDropLog closes the database's write-ahead log and removes the log
// and shared-memory files a stopped process may have left, so they cannot be
// replayed into a different file.
func checkpointAndDropLog(ctx context.Context, path string) error {
	if fi, err := os.Lstat(path); err == nil && fi.Mode().IsRegular() && fi.Size() > 0 {
		db, err := sql.Open("sqlite", path)
		if err != nil {
			return err
		}
		conn, err := db.Conn(ctx)
		if err != nil {
			return errors.Join(err, db.Close())
		}
		var mode string
		if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
			return errors.Join(err, conn.Close(), db.Close())
		}
		if strings.EqualFold(mode, "wal") {
			if _, err := conn.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
				return errors.Join(err, conn.Close(), db.Close())
			}
		}
		if err := errors.Join(conn.Close(), db.Close()); err != nil {
			return err
		}
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return dropLog(path)
}

// probeSnapshot validates a file through the store's own migration inspection:
// every recorded hash must match the embedded migration, a file a newer binary
// wrote is refused, and a pending migration is reported without being applied.
func probeSnapshot(ctx context.Context, path string) (pending bool, err error) {
	db, err := store.Open(ctx, path, store.Options{BeforeMigrate: func(context.Context, store.Pending) error { return errProbePending }})
	switch {
	case errors.Is(err, errProbePending):
		return true, nil
	case errors.Is(err, store.ErrSchemaNewer):
		return false, fmt.Errorf("%w: %w", ErrSnapshotNewer, err)
	case err != nil:
		return false, fmt.Errorf("%w: %w", ErrSnapshotInvalid, err)
	}
	if err := db.Close(); err != nil {
		return false, fmt.Errorf("%w: %w", ErrSnapshotInvalid, err)
	}
	return false, nil
}

// vacuumInto copies the database at src as it stands, committed log frames
// included, to the not-yet-existing dest.
func vacuumInto(ctx context.Context, src, dest string) error {
	db, err := sql.Open("sqlite", src)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	_, err = conn.ExecContext(ctx, "VACUUM INTO ?", dest)
	return err
}

// writeJournal replaces the restore journal atomically: the bytes are flushed
// before the name exists and the directory is flushed after it does.
func writeJournal(fsys restoreFS, l Layout, r Recovery) error {
	if _, err := Dispatch(r); err != nil {
		return err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if len(body)+1 > MaxJournalBytes {
		return fmt.Errorf("%w: journal record exceeds %d bytes", ErrJournalInvalid, MaxJournalBytes)
	}
	tmp := l.Journal() + ".tmp"
	journalWrite := fsys.journalWrite
	if journalWrite == nil {
		journalWrite = fsys.writeFile
	}
	if err := journalWrite(tmp, append(body, '\n'), 0o600); err != nil {
		return errors.Join(wrapLeaf(leafJournalWrite, err), removeIfPresent(tmp))
	}
	journalFileSync := fsys.journalFileSync
	if journalFileSync == nil {
		journalFileSync = fsys.syncFile
	}
	if err := journalFileSync(tmp); err != nil {
		return errors.Join(wrapLeaf(leafJournalFileSync, err), removeIfPresent(tmp))
	}
	journalRename := fsys.journalRename
	if journalRename == nil {
		journalRename = fsys.rename
	}
	if err := journalRename(tmp, l.Journal()); err != nil {
		return errors.Join(wrapLeaf(leafJournalRename, err), removeIfPresent(tmp))
	}
	journalDirSync := fsys.journalDirSync
	if journalDirSync == nil {
		journalDirSync = fsys.syncDir
	}
	if err := journalDirSync(l.Dir); err != nil {
		return wrapLeaf(leafJournalDirSync, err)
	}
	return nil
}

// decodeJournal strictly decodes one record. An unknown field, a trailing
// token, an over-bound body, or a kind/arm mismatch is refused before any
// cleanup or callback runs.
func decodeJournal(body []byte) (Recovery, error) {
	var r Recovery
	if len(body) == 0 || len(body) > MaxJournalBytes {
		return r, fmt.Errorf("%w: %d bytes", ErrJournalInvalid, len(body))
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, fmt.Errorf("%w: %v", ErrJournalInvalid, err)
	}
	if dec.More() {
		return r, fmt.Errorf("%w: trailing token", ErrJournalInvalid)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return r, fmt.Errorf("%w: trailing data", ErrJournalInvalid)
	}
	if _, err := Dispatch(r); err != nil {
		return r, err
	}
	return r, nil
}

// readJournal returns the journal of l, and whether there is one. The bytes are
// read through the platform seam and bounded before any decode runs, so an
// oversized journal is refused without being held whole.
func readJournal(fsys restoreFS, l Layout) (r Recovery, ok bool, err error) {
	info, err := fsys.lstat(l.Journal())
	if errors.Is(err, fs.ErrNotExist) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("install: restore journal: %w", err)
	}
	if !info.Mode().IsRegular() {
		return r, false, fmt.Errorf("install: restore journal: %s is not a regular file", l.Journal())
	}
	body, err := fsys.readFile(l.Journal(), MaxJournalBytes)
	if err != nil {
		return r, false, fmt.Errorf("install: restore journal: %w", err)
	}
	r, err = decodeJournal(body)
	if err != nil {
		return Recovery{}, false, fmt.Errorf("install: restore journal: %w", err)
	}
	return r, true, nil
}

// readBoundedFile is the production journal read: it opens the name and reads
// at most max+1 bytes, so one byte past the bound is enough to refuse it.
func readBoundedFile(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > max {
		return nil, fmt.Errorf("%w: journal exceeds %d bytes", ErrJournalInvalid, max)
	}
	return body, nil
}

// dropLog removes the write-ahead log and the shared-memory file a stopped write
// may have left beside path, so they cannot be replayed into a different file.
func dropLog(path string) error {
	return errors.Join(removeIfPresent(path+"-wal"), removeIfPresent(path+"-shm"))
}

// removeStaged removes a staged snapshot and the journal and log files a probe or
// a stopped write may have left beside it.
func removeStaged(staged string) error {
	return errors.Join(
		removeIfPresent(staged),
		dropLog(staged),
		removeIfPresent(staged+"-journal"),
	)
}

// fileSum is the lowercase hex SHA-256 of the file at path.
func fileSum(path string) (string, error) {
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

// copyFile writes the bytes of src to the new file dst and flushes it.
func copyFile(src, dst string) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	if err := removeIfPresent(dst); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, out.Close(), removeIfPresent(dst))
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	return out.Close()
}

// readBounded reads 1..max bytes from an already checked handle.
func readBounded(f *os.File, max int64) ([]byte, error) {
	if max < 1 {
		return nil, fmt.Errorf("%w: the byte bound %d is not positive", ErrSecretInput, max)
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSecretInput, err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: the file is empty", ErrSecretInput)
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%w: the file is larger than %d bytes", ErrSecretInput, max)
	}
	return data, nil
}

// openSecretFile opens path for reading and writing after requiring a regular
// file, never a symlink: the platform barrier of a key file needs a writable
// handle, and a link would make the checked file another one.
func openSecretFile(path string) (*os.File, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrSecretFileUnsafe, path)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return f, nil
}

// requireFingerprint requires the opened file's bytes to hash to keyID.
func requireFingerprint(f *os.File, path, keyID string) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("install: %s: %w", path, err)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("install: %s: %w", path, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != keyID {
		return fmt.Errorf("%w: %s holds the bytes of %s", ErrSecretFileUnsafe, path, got)
	}
	return nil
}
