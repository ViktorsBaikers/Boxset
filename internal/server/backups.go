package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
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

// backupTestKind is the required restore-test job one POST admits per copy.
// Its dedupe key names the copy, so a replay answers the open test instead
// of admitting a second one.
const backupTestKind = "backup.test"

const backupTestDeadline = 15 * time.Minute

var errBackupTestConflict = errors.New("server: backup_test_conflict")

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
	layout := install.Layout{Dir: b.DataDir}
	for _, record := range records {
		status := install.ReadBackupTestStatus(layout, record.Token, record.SHA256, record.SchemaVersion)
		page.Items = append(page.Items, backupRecordOf(record, status))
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
// unknown — no producer has checked it — while the restore test reads the
// copy's own digest-bound receipt: never when none binds this copy,
// unavailable when the receipt is malformed, else its recorded outcome.
func backupRecordOf(record install.BackupRecord, status install.BackupTestStatus) api.BackupRecord {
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
		RestoreTest:      status.State,
		DatabaseIncluded: true,
	}
	if !status.TestedAt.IsZero() {
		testedAt := status.TestedAt
		out.RestoreTestedAt = &testedAt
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

// TestBackup is the testBackup service: current system:recover Admin
// authority, the copy's own validation and digest, then — in one Write —
// the recheck and the required backup.test job row bound to that digest and
// to the durable pin acquired just before it. The pin file is flushed
// before the Write commits, so no attempt can run unpinned; a replay
// answers the open job instead of admitting a second test. Acceptance is
// the durable row only: the receipt appears when the handler completes.
func (s *Server) TestBackup(ctx context.Context, id string) (jobs.Job, error) {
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
	layout := install.Layout{Dir: b.DataDir}
	record, err := install.InspectBackup(ctx, layout, id)
	if errors.Is(err, install.ErrBackupNotFound) {
		return jobs.Job{}, api.ErrBackupTestNotFound
	}
	if err != nil {
		return jobs.Job{}, err
	}
	if record.Validation != install.BackupValid || record.SHA256 == "" {
		return jobs.Job{}, api.ErrBackupTestRefused
	}
	principal := "user:" + strconv.FormatInt(userID, 10)
	pinDigest, pinCreated, err := install.AcquireBackupTestPin(layout, install.BackupTestPin{
		Token: record.Token, SHA256: record.SHA256, PrincipalRef: principal, AcquiredAt: time.Now().UTC(),
	})
	if errors.Is(err, install.ErrBackupTestPinConflict) {
		return jobs.Job{}, api.ErrBackupTestConflict
	}
	if err != nil {
		return jobs.Job{}, err
	}
	params := map[string]string{"backup": record.Token, "sha256": record.SHA256, "pin": pinDigest}
	var job jobs.Job
	var created bool
	writeErr := b.DB.Write(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightSystemRecover, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !p.Has(auth.RightAccountsManage) {
			return api.ErrBackupForbidden
		}
		id, inserted, err := store.EnqueueJob(ctx, tx, store.JobIntent{
			Kind:           backupTestKind,
			Class:          store.JobRequired,
			Lane:           store.JobInteractive,
			DedupeKey:      "backup-test:" + record.Token,
			ConcurrencyKey: backupTestKind,
			Params:         params,
			MaxAttempts:    3,
			DueAt:          time.Now().Unix(),
			CreatedBy:      &userID,
		})
		if err != nil {
			return err
		}
		created = inserted
		row, err := storedb.New(tx).GetJob(ctx, id)
		if err != nil {
			return err
		}
		if !inserted {
			var held map[string]string
			if err := json.Unmarshal([]byte(row.Params), &held); err != nil {
				return errBackupTestConflict
			}
			if held["backup"] != record.Token || held["sha256"] != record.SHA256 || held["pin"] != pinDigest {
				return errBackupTestConflict
			}
		}
		job = backupTestJobOf(row)
		return nil
	})
	if writeErr != nil {
		if pinCreated {
			_ = install.ReleaseBackupTestPin(layout, record.Token, pinDigest)
		}
		switch {
		case errors.Is(writeErr, errBackupTestConflict):
			return jobs.Job{}, api.ErrBackupTestConflict
		case errors.Is(writeErr, auth.ErrForbidden) || errors.Is(writeErr, api.ErrBackupForbidden) ||
			errors.Is(writeErr, auth.ErrSessionInvalid):
			return jobs.Job{}, api.ErrBackupForbidden
		default:
			return jobs.Job{}, writeErr
		}
	}
	if created {
		b.Jobs.Wake()
	}
	return job, nil
}

func backupTestJobOf(row storedb.Job) jobs.Job {
	job := jobs.Job{
		ID: row.ID, Kind: row.Kind, Class: row.Class, Lane: row.Lane, State: row.State,
		ReasonCode: row.ReasonCode.String, Attempts: int(row.Attempts), MaxAttempts: int(row.MaxAttempts),
		DueAt: row.DueAt, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Revision: row.Revision,
	}
	if row.ReasonParams.Valid {
		if err := json.Unmarshal([]byte(row.ReasonParams.String), &job.ReasonParams); err != nil {
			job.ReasonParams = nil
		}
	}
	return job
}

// backupTestHandler is the backup.test work: one actual isolated
// Restore/Resume of the pinned copy inside a throwaway fixture layout,
// then fixture assertions. Only a correlated completion — this job, this
// pin, this digest — writes the receipt and releases the pin exactly
// once. The live installation is only read (its snapshot becomes the
// fixture's current file); nothing live is replaced or signalled.
func backupTestHandler(db *store.DB, dir string) jobs.Handler {
	run := func(ctx context.Context, attempt *jobs.Attempt) jobs.Outcome {
		token := attempt.Params["backup"]
		sha := attempt.Params["sha256"]
		pinDigest := attempt.Params["pin"]
		layout := install.Layout{Dir: dir}
		_, heldDigest, held, err := install.ReadBackupTestPin(layout, token)
		if err != nil || !held || heldDigest != pinDigest {
			return jobs.Outcome{Result: jobs.Failed, Reason: "backup_test_pin_missing"}
		}
		complete := func(result jobs.Result, reason, receiptResult, bindSHA string, bindSchema int64) jobs.Outcome {
			if receiptResult != "" {
				err := install.WriteBackupTestReceipt(layout, install.BackupTestReceipt{
					Token: token, SHA256: bindSHA, SchemaVersion: bindSchema,
					Result: receiptResult, ReasonCode: reason, JobID: attempt.JobID, TestedAt: time.Now().UTC(),
				})
				if err != nil {
					return jobs.Outcome{Result: jobs.Unknown, Reason: "backup_test_receipt_failed"}
				}
			}
			if err := install.ReleaseBackupTestPin(layout, token, pinDigest); err != nil {
				return jobs.Outcome{Result: jobs.Unknown, Reason: "backup_test_release_failed"}
			}
			return jobs.Outcome{
				Result: result, Reason: reason,
				Params: map[string]string{"backup": token, "sha256": bindSHA},
			}
		}
		record, err := install.InspectBackup(ctx, layout, token)
		if err != nil {
			if errors.Is(err, install.ErrBackupNotFound) {
				return complete(jobs.Failed, "backup_test_failed", install.BackupTestFailed, sha, 0)
			}
			return jobs.Outcome{Result: jobs.Unknown, Reason: "backup_test_failed"}
		}
		if record.SHA256 != sha {
			return complete(jobs.Failed, "backup_test_digest_changed", install.BackupTestFailed, record.SHA256, record.SchemaVersion)
		}
		if record.Validation != install.BackupValid {
			return complete(jobs.Failed, "backup_test_failed", install.BackupTestFailed, record.SHA256, record.SchemaVersion)
		}
		if err := runBackupRehearsal(ctx, db, dir, token); err != nil {
			switch {
			case ctx.Err() != nil:
				return jobs.Outcome{Result: jobs.Unknown, Reason: "backup_test_interrupted"}
			case errors.Is(err, install.ErrSnapshotUnsupported):
				return complete(jobs.Failed, "backup_test_unsupported", install.BackupTestFailed, record.SHA256, record.SchemaVersion)
			default:
				return complete(jobs.Failed, "backup_test_failed", install.BackupTestFailed, record.SHA256, record.SchemaVersion)
			}
		}
		return complete(jobs.Succeeded, "backup_test_passed", install.BackupTestPassed, record.SHA256, record.SchemaVersion)
	}
	return jobs.Handler{
		Kind:        backupTestKind,
		Class:       jobs.ClassRequired,
		Lane:        jobs.LaneInteractive,
		RunNow:      true,
		MaxAttempts: 3,
		Deadline:    backupTestDeadline,
		Run:         run,
	}
}

// runBackupRehearsal restores the copy at dir/backups/<token>.db into a
// fresh temporary fixture and asserts the restored installation identity.
// The fixture's current file is a snapshot of the live database, so the
// real Restore/Resume protocol runs closed and stopped against the
// fixture only; the live data directory keeps no journal and is never
// replaced.
func runBackupRehearsal(ctx context.Context, db *store.DB, dir, token string) error {
	tmp, err := os.MkdirTemp("", "boxset-restore-test-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	modeErr := os.Chmod(tmp, 0o700)
	if modeErr != nil {
		return modeErr
	}
	fixture := install.Layout{Dir: tmp}
	live := install.Layout{Dir: dir}
	current, err := install.CreateManualBackup(ctx, db, fixture)
	if err != nil {
		return err
	}
	if err := copyBackupFile(filepath.Join(fixture.Backups(), current.Token+".db"), fixture.DB()); err != nil {
		return err
	}
	backupPath := filepath.Join(live.Backups(), token+".db")
	before, err := install.ReadAuthority(ctx, backupPath)
	if err != nil {
		return err
	}
	if before.InstallID == "" {
		return errors.New("server: backup_test_no_installation")
	}
	opts := RestoreOptions(slog.New(slog.DiscardHandler), install.PublishSnapshot)
	opts.RestoredFiles = nil
	if _, err := install.Restore(ctx, fixture, backupPath, opts); err != nil {
		return err
	}
	if _, err := install.Resume(ctx, fixture, opts); err != nil {
		return err
	}
	after, err := install.ReadAuthority(ctx, fixture.DB())
	if err != nil {
		return err
	}
	if after.InstallID != before.InstallID || after.Epoch < before.Epoch {
		return errors.New("server: backup_test_authority_mismatch")
	}
	if _, err := os.Lstat(fixture.Journal()); !errors.Is(err, fs.ErrNotExist) {
		return errors.New("server: backup_test_journal_left")
	}
	if _, err := os.Lstat(live.Journal()); err == nil {
		return errors.New("server: backup_test_live_journal")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func copyBackupFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
