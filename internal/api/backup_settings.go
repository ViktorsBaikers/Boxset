package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// Backup schedule refusals the settings operations map onto problems.
var (
	ErrBackupScheduleInvalid  = errors.New("backup: schedule_invalid")
	ErrBackupScheduleConflict = errors.New("backup: revision_conflict")
)

// BackupScheduleSettings is the saved explicit backup schedule as an
// authorized reader sees it. Unconfigured is the initial state: no schedule
// row exists yet, so there is no rule to preserve and revision 0 is the
// expected revision of the first save. A disabled schedule keeps its saved
// rule and revision but parks its next due instant, so no occurrence is
// eligible. Retain count is not part of this union yet: its storage needs
// the migration this build does not carry, and a silent default would be a
// retention promise nobody made.
type BackupScheduleSettings struct {
	Revision        int64      `json:"revision" minimum:"0"`
	Enabled         bool       `json:"enabled"`
	State           string     `json:"state" enum:"unconfigured,disabled,enabled"`
	Rule            string     `json:"rule" enum:"unconfigured,interval,daily"`
	IntervalSeconds *int64     `json:"intervalSeconds,omitempty" minimum:"60" maximum:"2160000"`
	LocalTime       *string    `json:"localTime,omitempty" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$"`
	Zone            *string    `json:"zone,omitempty" maxLength:"64"`
	NextDueAt       *time.Time `json:"nextDueAt,omitempty" format:"date-time" doc:"Present only while enabled."`
}

// BackupScheduleSave is one complete save: the expected revision, the
// enabled flag and the whole chosen rule. The other rule arm's fields must
// be absent; a mixed union refuses instead of being read leniently.
type BackupScheduleSave struct {
	ExpectedRevision int64   `json:"expectedRevision" minimum:"0"`
	Enabled          bool    `json:"enabled"`
	Rule             string  `json:"rule" enum:"interval,daily"`
	IntervalSeconds  *int64  `json:"intervalSeconds,omitempty" minimum:"60" maximum:"2160000"`
	LocalTime        *string `json:"localTime,omitempty" pattern:"^([01][0-9]|2[0-3]):[0-5][0-9]$"`
	Zone             *string `json:"zone,omitempty" maxLength:"64"`
}

// BackupScheduleService is the saved-schedule capability. A composition
// without it answers recovering, never a fabricated unconfigured schedule.
type BackupScheduleService interface {
	GetBackupSchedule(ctx context.Context) (BackupScheduleSettings, error)
	SaveBackupSchedule(ctx context.Context, save BackupScheduleSave) (BackupScheduleSettings, error)
}

func backupScheduleProblem(err error) error {
	switch {
	case errors.Is(err, ErrBackupScheduleInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, ErrBackupScheduleConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, ErrBackupForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrBackupNoService):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

type backupScheduleGetOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         BackupScheduleSettings
}

type backupScheduleSaveInput struct {
	Body BackupScheduleSave
}

type backupScheduleSaveOutput struct {
	Body BackupScheduleSettings
}

func (h *handlers) getBackupSchedule(ctx context.Context, _ *struct{}) (*backupScheduleGetOutput, error) {
	svc, ok := h.svc.(BackupScheduleService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	got, err := svc.GetBackupSchedule(ctx)
	if err != nil {
		return nil, backupScheduleProblem(err)
	}
	return &backupScheduleGetOutput{CacheControl: "private, no-cache", Body: got}, nil
}

func (h *handlers) saveBackupSchedule(ctx context.Context, in *backupScheduleSaveInput) (*backupScheduleSaveOutput, error) {
	svc, ok := h.svc.(BackupScheduleService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	got, err := svc.SaveBackupSchedule(ctx, in.Body)
	if err != nil {
		return nil, backupScheduleProblem(err)
	}
	return &backupScheduleSaveOutput{Body: got}, nil
}

func backupScheduleOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	saveErrors := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"cross_origin_denied", "forbidden"},
		http.StatusConflict:            {"revision_conflict"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getBackupSchedule", Method: http.MethodGet, Path: Prefix + "/system/backup-schedule", Summary: "Read the saved backup schedule", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getBackupSchedule) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
		{
			op:       huma.Operation{OperationID: "saveBackupSchedule", Method: http.MethodPut, Path: Prefix + "/system/backup-schedule", Summary: "Save the backup schedule under its expected revision", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.saveBackupSchedule) }, class: ClassPrincipal, right: auth.RightSystemRecover,
			errors: saveErrors,
		},
	}
}
