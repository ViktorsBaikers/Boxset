package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

// BackupProblem codes the backup operations map domain refusals onto.
var (
	ErrBackupForbidden    = errors.New("backup: forbidden")
	ErrBackupNoService    = errors.New("backup: no service")
	ErrBackupBusy         = errors.New("backup: busy")
	ErrBackupCursor       = errors.New("backup: cursor_invalid")
	ErrBackupTestNotFound = errors.New("backup: backup_not_found")
	ErrBackupTestRefused  = errors.New("backup: backup_test_refused")
	ErrBackupTestConflict = errors.New("backup: backup_test_conflict")
)

// BackupRecord is one published database copy as an authorized reader sees
// it. Contents are stated separately from validation and key state: a
// database-only copy never claims media or key recovery, and a restore
// test that never ran reads never, never passed.
type BackupRecord struct {
	ID               string     `json:"id" pattern:"^(?:[0-9a-f]{32}|pre-migration-[0-9]+-[0-9]{8}T[0-9]{6}\\.[0-9]{9}Z)$" doc:"The copy's file token; never a path."`
	Class            string     `json:"class" enum:"manual,scheduled,pre_migration"`
	State            string     `json:"state" enum:"ready,review" doc:"Ready only when this copy itself validated."`
	CreatedAt        time.Time  `json:"createdAt" format:"date-time"`
	PublishedAt      time.Time  `json:"publishedAt" format:"date-time"`
	SchemaVersion    string     `json:"schemaVersion,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	SHA256           string     `json:"sha256,omitempty" pattern:"^[0-9a-f]{64}$"`
	SizeBytes        string     `json:"sizeBytes,omitempty" pattern:"^[1-9][0-9]{0,18}$" doc:"Exact byte count as a decimal string."`
	Validation       string     `json:"validation" enum:"unknown,valid,invalid"`
	KeyState         string     `json:"keyState" enum:"unknown,available,missing,mismatch"`
	Presence         string     `json:"presence" enum:"present,missing,unknown"`
	RestoreTest      string     `json:"restoreTest" enum:"never,passed,failed,unavailable"`
	RestoreTestedAt  *time.Time `json:"restoreTestedAt,omitempty" format:"date-time"`
	DatabaseIncluded bool       `json:"databaseIncluded"`
	MediaIncluded    bool       `json:"mediaIncluded"`
	KeyIncluded      bool       `json:"keyIncluded"`
	ReasonCode       string     `json:"reasonCode,omitempty" pattern:"^[a-z_]{1,64}$"`
}

// BackupQuery is the list's class filter, page bound and cursor. The cursor
// is the last item's token; it names a position in newest-first order, never
// a file path.
type BackupQuery struct {
	Limit  int    `query:"limit" default:"50" minimum:"1" maximum:"500"`
	Cursor string `query:"cursor" maxLength:"1024"`
	Class  string `query:"class" enum:"manual,scheduled,pre_migration" doc:"Copy class; every class when omitted."`
}

// BackupPage is one page of copies, newest first.
type BackupPage struct {
	Items      []BackupRecord `json:"items" maxItems:"500" nullable:"false"`
	NextCursor string         `json:"nextCursor,omitempty" maxLength:"1024"`
}

// BackupService is the manual-backup capability. A composition without it
// answers recovering, never a fabricated empty catalogue.
type BackupService interface {
	ListBackups(ctx context.Context, query BackupQuery) (BackupPage, error)
	TestBackup(ctx context.Context, id string) (jobs.Job, error)
	CreateBackup(ctx context.Context) (jobs.Job, error)
}

type backupListInput struct{ BackupQuery }

type backupListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         BackupPage
}

type backupCreateOutput struct {
	Body Job
}

func backupProblem(err error) error {
	switch {
	case errors.Is(err, ErrBackupCursor):
		return NewProblem(http.StatusBadRequest, "cursor_invalid")
	case errors.Is(err, ErrBackupForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrBackupTestNotFound):
		return NewProblem(http.StatusNotFound, "backup_not_found")
	case errors.Is(err, ErrBackupTestRefused):
		return NewProblem(http.StatusUnprocessableEntity, "backup_test_refused")
	case errors.Is(err, ErrBackupTestConflict):
		return NewProblem(http.StatusConflict, "backup_test_conflict")
	case errors.Is(err, ErrBackupBusy):
		return NewProblem(http.StatusTooManyRequests, "backup_busy")
	case errors.Is(err, ErrBackupNoService):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	case errors.Is(err, jobs.ErrKindNotRunnable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

func (h *handlers) listBackups(ctx context.Context, in *backupListInput) (*backupListOutput, error) {
	svc, ok := h.svc.(BackupService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	page, err := svc.ListBackups(ctx, in.BackupQuery)
	if err != nil {
		return nil, backupProblem(err)
	}
	if page.Items == nil {
		page.Items = []BackupRecord{}
	}
	return &backupListOutput{CacheControl: "private, no-cache", Body: page}, nil
}

func (h *handlers) createBackup(ctx context.Context, _ *struct{}) (*backupCreateOutput, error) {
	svc, ok := h.svc.(BackupService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	job, err := svc.CreateBackup(ctx)
	if err != nil {
		return nil, backupProblem(err)
	}
	return &backupCreateOutput{Body: jobOf(job)}, nil
}

type backupTestInput struct {
	ID string `path:"id" pattern:"^(?:[0-9a-f]{32}|scheduled-[0-9a-f]{32}|pre-migration-[0-9]+-[0-9]{8}T[0-9]{6}\\.[0-9]{9}Z)$" doc:"The copy to test; never a path."`
}

func (h *handlers) testBackup(ctx context.Context, in *backupTestInput) (*backupCreateOutput, error) {
	svc, ok := h.svc.(BackupService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	job, err := svc.TestBackup(ctx, in.ID)
	if err != nil {
		return nil, backupProblem(err)
	}
	return &backupCreateOutput{Body: jobOf(job)}, nil
}
func backupOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusBadRequest:          {"cursor_invalid", "secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	createErrors := map[int][]string{
		http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:          {"cross_origin_denied", "forbidden"},
		http.StatusTooManyRequests:    {"backup_busy"},
		http.StatusServiceUnavailable: {"draining", "recovering"},
	}
	testErrors := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"cross_origin_denied", "forbidden"},
		http.StatusNotFound:            {"backup_not_found"},
		http.StatusConflict:            {"backup_test_conflict"},
		http.StatusUnprocessableEntity: {"backup_test_refused", "validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listBackups", Method: http.MethodGet, Path: Prefix + "/system/backups", Summary: "List published database backups, newest first", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listBackups) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
		{
			op:       huma.Operation{OperationID: "createBackup", Method: http.MethodPost, Path: Prefix + "/system/backups", Summary: "Admit one manual database backup job", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createBackup) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: createErrors,
		},
		{
			op:       huma.Operation{OperationID: "testBackup", Method: http.MethodPost, Path: Prefix + "/system/backups/{id}/test", Summary: "Admit one isolated restore test of a published copy", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.testBackup) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: testErrors,
		},
	}
}
