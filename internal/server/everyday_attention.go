package server

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// readEverydayHealthObservations is the caller-transaction health
// reader: current library:manage authority is rechecked inside the
// caller's snapshot before any lookup, filter, count or cursor
// handling, and the ledger read itself runs in that same snapshot.
func (s *Server) readEverydayHealthObservations(ctx context.Context, tx *sql.Tx, actor auth.Actor, q library.EverydayHealthObservationQuery) (library.EverydayHealthObservationPage, error) {
	if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
		return library.EverydayHealthObservationPage{}, err
	}
	return library.ReadEverydayHealthObservations(ctx, tx, q)
}

// EverydayHealthObservations reads one bounded attributable health
// page after a current library:manage recheck. It runs no check,
// probe or correction on read.
func (s *Server) EverydayHealthObservations(ctx context.Context, actor auth.Actor, q library.EverydayHealthObservationQuery) (library.EverydayHealthObservationPage, error) {
	if err := validateEverydayAttentionQuery(q); err != nil {
		return library.EverydayHealthObservationPage{}, err
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayHealthObservationPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayHealthObservationPage
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err2 error
		out, err2 = s.readEverydayHealthObservations(ctx, tx, actor, q)
		return err2
	})
	if err != nil {
		return library.EverydayHealthObservationPage{}, err
	}
	return out, nil
}

// EverydayCauses reads verified causes under the same current
// authority. A shared reader never reaches a count or order.
func (s *Server) EverydayCauses(ctx context.Context, actor auth.Actor, q library.EverydayCauseQuery) (library.EverydayCausePage, error) {
	if q.Limit < 1 || q.Limit > 500 {
		return library.EverydayCausePage{}, library.ErrInvalidInput
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayCausePage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayCausePage
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var err2 error
		out, err2 = library.ReadEverydayCauses(ctx, tx, q)
		return err2
	})
	if err != nil {
		return library.EverydayCausePage{}, err
	}
	return out, nil
}

// EverydayCauseWork reads one exact cause's affected work under
// current library:manage authority.
func (s *Server) EverydayCauseWork(ctx context.Context, actor auth.Actor, q library.EverydayCauseWorkQuery) (library.EverydayCauseWorkPage, error) {
	if q.Limit < 1 || q.Limit > 500 {
		return library.EverydayCauseWorkPage{}, library.ErrInvalidInput
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayCauseWorkPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayCauseWorkPage
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var err2 error
		out, err2 = library.ReadEverydayCauseWork(ctx, tx, q)
		return err2
	})
	if err != nil {
		return library.EverydayCauseWorkPage{}, err
	}
	return out, nil
}

func validateEverydayAttentionQuery(q library.EverydayHealthObservationQuery) error {
	if q.Limit < 1 || q.Limit > 500 {
		return library.ErrInvalidInput
	}
	return nil
}
