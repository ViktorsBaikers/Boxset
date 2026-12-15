package api

// The tasks surface: registered handler kinds with their persisted schedule
// and newest job, and one on-demand run of a runnable kind. Listing is a
// private read; running rechecks current Admin authority in the service
// before admission, and admission itself (Runtime.Accept) refuses any kind
// that is not runnable on demand. A generic task right never grants a
// handler operation beyond that admission.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
)

var (
	ErrTaskForbidden   = errors.New("task forbidden")
	ErrTaskNotRunnable = errors.New("task not runnable")
	ErrTaskBusy        = errors.New("task admission refused")
	ErrTaskNoService   = errors.New("task service unavailable")
)

// TaskSchedule is one persisted schedule row naming a task kind. NextDueAt
// is the stored instant, never recomputed for display.
type TaskSchedule struct {
	Name            string    `json:"name" pattern:"^[a-z0-9._-]{1,64}$"`
	Rule            string    `json:"rule" enum:"interval,daily"`
	IntervalSeconds *int64    `json:"intervalSeconds,omitempty" minimum:"1"`
	LocalTime       *string   `json:"localTime,omitempty" maxLength:"8"`
	Zone            *string   `json:"zone,omitempty" maxLength:"64"`
	NextDueAt       time.Time `json:"nextDueAt"`
	Revision        int64     `json:"revision" minimum:"1"`
}

// TaskKind is one registered handler kind. Schedule and LastJob are absent
// (not fabricated) when no row names the kind or no job of it exists yet.
type TaskKind struct {
	Kind        string        `json:"kind" pattern:"^[a-z0-9._-]{1,64}$"`
	Class       string        `json:"class" enum:"required,optional"`
	Lane        string        `json:"lane" enum:"interactive,background"`
	RunNow      bool          `json:"runNow"`
	MaxAttempts int           `json:"maxAttempts" minimum:"1" maximum:"10"`
	Schedule    *TaskSchedule `json:"schedule,omitempty"`
	LastJob     *Job          `json:"lastJob,omitempty"`
}

// TaskList is every registered kind, ordered by kind.
type TaskList struct {
	Items []TaskKind `json:"items" maxItems:"500" nullable:"false"`
}

// TaskRun is one on-demand run request. Authority never travels in it: the
// actor comes from the current credential.
type TaskRun struct {
	Kind string `json:"kind" pattern:"^[a-z0-9._-]{1,64}$"`
}

// TaskService is the tasks capability. A composition without it answers
// recovering, never a fabricated kind or run.
type TaskService interface {
	ListTaskKinds(ctx context.Context) ([]TaskKind, error)
	RunTask(ctx context.Context, kind string) (Job, error)
}

type taskListInput struct{}
type taskListOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         TaskList
}
type taskRunInput struct {
	Body TaskRun
}
type taskRunOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         Job
}

func taskProblem(err error) error {
	switch {
	case errors.Is(err, ErrTaskForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrTaskNotRunnable), errors.Is(err, jobs.ErrKindNotRunnable):
		return NewProblem(http.StatusUnprocessableEntity, "task_not_runnable")
	case errors.Is(err, ErrTaskBusy):
		return NewProblem(http.StatusTooManyRequests, "task_busy")
	case errors.Is(err, ErrTaskNoService):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

func (h *handlers) listTasks(ctx context.Context, _ *taskListInput) (*taskListOutput, error) {
	svc, ok := h.svc.(TaskService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightStatusRead) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	items, err := svc.ListTaskKinds(ctx)
	if err != nil {
		return nil, taskProblem(err)
	}
	if items == nil {
		items = []TaskKind{}
	}
	return &taskListOutput{CacheControl: "private, no-cache", Body: TaskList{Items: items}}, nil
}

func (h *handlers) runTask(ctx context.Context, in *taskRunInput) (*taskRunOutput, error) {
	svc, ok := h.svc.(TaskService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightProvidersManage) {
		return nil, NewProblem(http.StatusForbidden, "forbidden")
	}
	job, err := svc.RunTask(ctx, in.Body.Kind)
	if err != nil {
		return nil, taskProblem(err)
	}
	return &taskRunOutput{CacheControl: "private, no-cache", Body: job}, nil
}

func taskOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	runErrors := operationErrors(readErrors, map[int][]string{
		http.StatusBadRequest:            {"body_invalid"},
		http.StatusForbidden:             {"cross_origin_denied"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusTooManyRequests:       {"task_busy"},
	})
	runErrors[http.StatusUnprocessableEntity] = []string{"task_not_runnable", "validation_failed"}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listTasks", Method: http.MethodGet, Path: Prefix + "/system/tasks", Summary: "List registered task kinds with schedule and last job", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listTasks) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
		{
			op:       huma.Operation{OperationID: "runTask", Method: http.MethodPost, Path: Prefix + "/system/tasks/run", Summary: "Run one registered task kind on demand", Tags: []string{"system"}, DefaultStatus: http.StatusAccepted, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.runTask) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: runErrors,
		},
	}
}
