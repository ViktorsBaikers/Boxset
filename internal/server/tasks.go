package server

// The tasks service: current private authority reads the registered kinds
// with their persisted schedule and newest job; current Admin authority
// admits one on-demand run. Admission is Runtime.Accept in one Write after
// the recheck, so a refusal writes nothing and no effect follows a row that
// never committed. Required history is never pruned by this surface: the
// prune handler owns only terminal optional rows past retention.

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func (s *Server) taskBackend() (*Backend, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Jobs == nil {
		return nil, api.ErrTaskNoService
	}
	return b, nil
}

// ListTaskKinds is the listTasks service: current private-read authority
// first, then the runtime's registered kinds. A kind with no schedule row
// or no job yet reports absence, never an invented schedule or run.
func (s *Server) ListTaskKinds(ctx context.Context) ([]api.TaskKind, error) {
	b, err := s.taskBackend()
	if err != nil {
		return nil, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, api.ErrTaskForbidden
	}
	readErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrTaskForbidden
		}
		return nil
	})
	if readErr != nil {
		if errors.Is(readErr, auth.ErrForbidden) || errors.Is(readErr, api.ErrTaskForbidden) || errors.Is(readErr, auth.ErrSessionInvalid) {
			return nil, api.ErrTaskForbidden
		}
		return nil, readErr
	}
	kinds, err := b.Jobs.TaskKinds(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]api.TaskKind, 0, len(kinds))
	for _, kind := range kinds {
		out = append(out, taskKindOf(kind))
	}
	return out, nil
}

// RunTask is the runTask service: current Admin authority rechecked in a
// read, then one admitted on-demand run of the named kind. Runtime.Accept
// refuses a kind that is not runnable on demand before any row is written,
// and an open run of the kind answers with that same row.
func (s *Server) RunTask(ctx context.Context, kind string) (api.Job, error) {
	b, err := s.taskBackend()
	if err != nil {
		return api.Job{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.Job{}, api.ErrTaskForbidden
	}
	var userID int64
	readErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		p, err := actor.Recheck(ctx, storedb.New(tx), auth.RightProvidersManage, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !p.Has(auth.RightAccountsManage) {
			return api.ErrTaskForbidden
		}
		subject, err := auth.PersistentSubjectFor(p)
		if err != nil || subject.UserID < 1 {
			return api.ErrTaskForbidden
		}
		userID = subject.UserID
		return nil
	})
	if readErr != nil {
		if errors.Is(readErr, auth.ErrForbidden) || errors.Is(readErr, api.ErrTaskForbidden) || errors.Is(readErr, auth.ErrSessionInvalid) {
			return api.Job{}, api.ErrTaskForbidden
		}
		return api.Job{}, readErr
	}
	job, err := b.Jobs.Accept(ctx, jobs.Caller{UserID: userID}, kind)
	switch {
	case errors.Is(err, jobs.ErrKindNotRunnable):
		return api.Job{}, api.ErrTaskNotRunnable
	case err != nil:
		var refused *jobs.AdmissionError
		if errors.As(err, &refused) {
			return api.Job{}, api.ErrTaskBusy
		}
		return api.Job{}, err
	}
	return taskJobOf(job), nil
}

func taskKindOf(kind jobs.TaskKind) api.TaskKind {
	out := api.TaskKind{Kind: kind.Kind, Class: kind.Class, Lane: kind.Lane, RunNow: kind.RunNow, MaxAttempts: kind.MaxAttempts}
	if kind.Schedule != nil {
		schedule := &api.TaskSchedule{
			Name:      kind.Schedule.Name,
			Rule:      kind.Schedule.Rule,
			NextDueAt: time.Unix(kind.Schedule.NextDueAt, 0).UTC(),
			Revision:  kind.Schedule.Revision,
		}
		if kind.Schedule.HasInterval {
			interval := kind.Schedule.IntervalSeconds
			schedule.IntervalSeconds = &interval
		}
		if kind.Schedule.LocalTime != "" {
			localTime := kind.Schedule.LocalTime
			schedule.LocalTime = &localTime
		}
		if kind.Schedule.Zone != "" {
			zone := kind.Schedule.Zone
			schedule.Zone = &zone
		}
		out.Schedule = schedule
	}
	if kind.LastJob != nil {
		job := taskJobOf(*kind.LastJob)
		out.LastJob = &job
	}
	return out
}

func taskJobOf(row jobs.Job) api.Job {
	job := api.Job{
		ID:          row.ID,
		Kind:        row.Kind,
		Class:       row.Class,
		Lane:        row.Lane,
		State:       row.State,
		ReasonCode:  row.ReasonCode,
		Attempts:    row.Attempts,
		MaxAttempts: row.MaxAttempts,
		DueAt:       time.Unix(row.DueAt, 0).UTC(),
		CreatedAt:   time.Unix(row.CreatedAt, 0).UTC(),
		UpdatedAt:   time.Unix(row.UpdatedAt, 0).UTC(),
		Revision:    row.Revision,
	}
	if row.StartedAt > 0 {
		started := time.Unix(row.StartedAt, 0).UTC()
		job.StartedAt = &started
	}
	if len(row.ReasonParams) > 0 {
		job.ReasonParams = make(api.ProblemParams, len(row.ReasonParams))
		for name, value := range row.ReasonParams {
			job.ReasonParams[name] = value
		}
	}
	return job
}
