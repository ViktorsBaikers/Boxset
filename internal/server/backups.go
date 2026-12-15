package server

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"regexp"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// backupCreateKind is the on-demand manual-backup job kind one POST admits.
// Runtime.Accept dedupes the open row, so concurrent posts answer with the
// one running job instead of admitting second copies.
const backupCreateKind = "backup.create"

const backupCreateDeadline = 15 * time.Minute

// backupCursorPattern admits exactly the tokens a list page returns: a
// manual 32-hex token, a scheduled- stem or a pre-migration snapshot stem.
// Anything else is a malformed cursor, never a path.
var backupCursorPattern = regexp.MustCompile(`^(?:[0-9a-f]{32}|scheduled-[0-9a-f]{32}|pre-migration-[0-9]+-[0-9]{8}T[0-9]{6}\.[0-9]{9}Z)$`)

func (s *Server) backupBackend() (*Backend, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.DataDir == "" {
		return nil, api.ErrBackupNoService
	}
	return b, nil
}

// ListBackups is the listBackups service: current private-read authority
// first in a short read, then the owned copies inspected from their files
// outside any transaction. The read writes nothing and never pins a copy.
func (s *Server) ListBackups(ctx context.Context, query api.BackupQuery) (api.BackupPage, error) {
	b, err := s.backupBackend()
	if err != nil {
		return api.BackupPage{}, err
	}
	if query.Cursor != "" && !backupCursorPattern.MatchString(query.Cursor) {
		return api.BackupPage{}, api.ErrBackupCursor
	}
	switch query.Class {
	case "", install.BackupManual, install.BackupScheduled, install.BackupPreMigration:
	default:
		return api.BackupPage{}, api.ErrBackupCursor
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.BackupPage{}, api.ErrBackupForbidden
	}
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrBackupForbidden
		}
		return nil
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, api.ErrBackupForbidden) ||
			errors.Is(authErr, auth.ErrSessionInvalid) {
			return api.BackupPage{}, api.ErrBackupForbidden
		}
		return api.BackupPage{}, authErr
	}
	records, more, err := install.ListBackups(ctx, install.Layout{Dir: b.DataDir}, query.Class, query.Cursor, query.Limit)
	if err != nil {
		return api.BackupPage{}, err
	}
	page := api.BackupPage{Items: make([]api.BackupRecord, 0, len(records))}
	for _, record := range records {
		page.Items = append(page.Items, backupRecordOf(record))
	}
	if more && len(page.Items) > 0 {
		page.NextCursor = page.Items[len(page.Items)-1].ID
	}
	return page, nil
}

// BackupRecovery is the getBackupRecovery service: current private-read
// authority first, then a read-only classification of every key the
// database's records name. It verifies key files through the secret owner
// and writes nothing — a GET never mints a replacement key, because a new
// key cannot decrypt old ciphertext. KeyIncluded stays false: key
// recovery is the stopped local command, never an HTTP path.
func (s *Server) BackupRecovery(ctx context.Context) (api.BackupRecovery, error) {
	b, err := s.backupBackend()
	if err != nil {
		return api.BackupRecovery{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.BackupRecovery{}, api.ErrBackupForbidden
	}
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrBackupForbidden
		}
		return nil
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, api.ErrBackupForbidden) ||
			errors.Is(authErr, auth.ErrSessionInvalid) {
			return api.BackupRecovery{}, api.ErrBackupForbidden
		}
		return api.BackupRecovery{}, authErr
	}
	out := api.BackupRecovery{
		KeyState:         "unknown",
		DatabaseIncluded: true,
		Guidance:         "none",
	}
	keys := secret.New(b.DB, b.DataDir)
	ids, err := keys.RecordedKeyIDs(ctx)
	if err != nil {
		return api.BackupRecovery{}, err
	}
	if len(ids) == 0 {
		return out, nil
	}
	out.KeyState = "available"
	out.Guidance = "create_include_key_bundle"
	for _, id := range ids {
		key, err := keys.ReadKey(id)
		if err == nil {
			for i := range key {
				key[i] = 0
			}
			continue
		}
		if errors.Is(err, fs.ErrNotExist) {
			if out.KeyState == "available" {
				out.KeyState = "missing"
				out.Guidance = "key_import"
				out.ReasonCode = "key_missing"
			}
			continue
		}
		out.KeyState = "mismatch"
		out.Guidance = "secret_reenter"
		out.ReasonCode = "key_mismatch"
	}
	return out, nil
}

// CreateBackup is the createBackup service: a current system:recover Admin
// recheck, then one admitted backup.create job. Acceptance is the durable
// job row only; the copy becomes visible through the list when its handler
// publishes it, never from the admission itself.
func (s *Server) CreateBackup(ctx context.Context) (jobs.Job, error) {
	b, err := s.backupBackend()
	if err != nil {
		return jobs.Job{}, err
	}
	if b.Jobs == nil {
		return jobs.Job{}, api.ErrBackupNoService
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return jobs.Job{}, api.ErrBackupForbidden
	}
	var userID int64
	authErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightSystemRecover, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !p.Has(auth.RightAccountsManage) {
			return api.ErrBackupForbidden
		}
		subject, err := auth.PersistentSubjectFor(p)
		if err != nil || subject.UserID < 1 {
			return api.ErrBackupForbidden
		}
		userID = subject.UserID
		return nil
	})
	if authErr != nil {
		if errors.Is(authErr, auth.ErrForbidden) || errors.Is(authErr, api.ErrBackupForbidden) ||
			errors.Is(authErr, auth.ErrSessionInvalid) {
			return jobs.Job{}, api.ErrBackupForbidden
		}
		return jobs.Job{}, authErr
	}
	job, err := b.Jobs.Accept(ctx, jobs.Caller{UserID: userID}, backupCreateKind)
	switch {
	case errors.Is(err, jobs.ErrKindNotRunnable):
		return jobs.Job{}, api.ErrBackupNoService
	case err != nil:
		var refused *jobs.AdmissionError
		if errors.As(err, &refused) {
			return jobs.Job{}, api.ErrBackupBusy
		}
		return jobs.Job{}, err
	}
	return job, nil
}

// backupCreateHandler is the backup.create work: publish one validated
// database-only copy through the install owner. A snapshot failure may
// succeed on a later attempt within the runtime's bound; an unsupported
// platform barrier fails for good instead of retrying a refusal.
func backupCreateHandler(db *store.DB, dir string) jobs.Handler {
	run := func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
		// A schedule occurrence carries {"schedule": "backup.create"} in the
		// job params the runtime hands the attempt; an on-demand request
		// carries none. Scheduled copies publish under their own stem so
		// scheduled retention can own exactly them. The retain count that
		// would trigger that retention has no durable storage yet, so no
		// count is invented here and nothing is pruned on this path.
		create := install.CreateManualBackup
		if attempt != nil && attempt.Params["schedule"] == backupCreateKind {
			create = install.CreateScheduledBackup
		}
		record, err := create(ctx, db, install.Layout{Dir: dir})
		if err != nil {
			if errors.Is(err, install.ErrSnapshotUnsupported) {
				return jobs.Outcome{Result: jobs.Failed, Reason: "backup_unsupported"}
			}
			return jobs.Outcome{Result: jobs.Retry, Reason: "backup_create_failed"}
		}
		return jobs.Outcome{
			Result: jobs.Succeeded,
			Reason: "backup_created",
			Params: map[string]string{"backup": record.Token, "sha256": record.SHA256},
		}
	}
	return jobs.Handler{
		Kind:        backupCreateKind,
		Class:       jobs.ClassRequired,
		Lane:        jobs.LaneBackground,
		RunNow:      true,
		MaxAttempts: 3,
		Deadline:    backupCreateDeadline,
		Run:         run,
	}
}

// backupRecordOf projects one inspected copy onto the wire. Key state stays
// unknown and the restore test stays never: no producer in this slice has
// checked either, and validation alone never counts as a restore test.
func backupRecordOf(record install.BackupRecord) api.BackupRecord {
	out := api.BackupRecord{
		ID:               record.Token,
		Class:            record.Class,
		State:            "ready",
		CreatedAt:        record.CreatedAt,
		PublishedAt:      record.CreatedAt,
		SHA256:           record.SHA256,
		Validation:       record.Validation,
		KeyState:         "unknown",
		Presence:         "present",
		RestoreTest:      "never",
		DatabaseIncluded: true,
	}
	if record.Validation != install.BackupValid {
		out.State = "review"
		out.ReasonCode = "backup_invalid"
	}
	if record.SchemaVersion > 0 {
		out.SchemaVersion = strconv.FormatInt(record.SchemaVersion, 10)
	}
	if record.SizeBytes > 0 {
		out.SizeBytes = strconv.FormatInt(record.SizeBytes, 10)
	}
	return out
}
