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

// EverydayObserved reads one bounded observed page through the
// original queue owners after a current library:manage recheck. It
// runs no matcher, admission or import: untracked observations stay
// review rows and tracked rows keep their producer state.
func (s *Server) EverydayObserved(ctx context.Context, actor auth.Actor, q library.EverydayObservedQuery) (library.EverydayObservedPage, error) {
	if err := library.ValidateEverydayObservedQuery(q); err != nil {
		return library.EverydayObservedPage{}, err
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Queue == nil {
		return library.EverydayObservedPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		_, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s)
		return err
	}); err != nil {
		return library.EverydayObservedPage{}, err
	}
	page, err := s.Queue(ctx, q.After, q.Limit, q.ReviewAfter, q.ReviewLimit)
	if err != nil {
		return library.EverydayObservedPage{}, err
	}
	return api.ProjectObservedPage(page), nil
}
