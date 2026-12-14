package server

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// EverydayWork dispatches one administrative group through the
// original queue owners after a current library:manage recheck.
// Unknown group or limit refuses before any row is read; a shared
// reader never reaches a row, count or order.
func (s *Server) EverydayWork(ctx context.Context, actor auth.Actor, q library.EverydayWorkQuery) (library.EverydayWorkGroupPage, error) {
	if err := library.ValidateEverydayWorkQuery(q); err != nil {
		return library.EverydayWorkGroupPage{}, err
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Queue == nil {
		return library.EverydayWorkGroupPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		_, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s)
		return err
	}); err != nil {
		return library.EverydayWorkGroupPage{}, err
	}
	switch q.Group {
	case "queue":
		page, err := s.Queue(ctx, q.After, q.Limit, q.ReviewAfter, q.ReviewLimit)
		if err != nil {
			return library.EverydayWorkGroupPage{}, err
		}
		projected := api.ProjectQueuePage(page)
		return library.EverydayWorkGroupPage{Group: "queue", Queue: &projected}, nil
	case "history":
		page, err := s.History(ctx, queue.HistoryQuery{
			TitleID: q.TitleID, AfterID: q.After, BeforeTime: q.BeforeTime,
			BeforeID: q.BeforeID, Limit: q.Limit,
		})
		if err != nil {
			return library.EverydayWorkGroupPage{}, err
		}
		projected := api.ProjectHistoryPage(page)
		return library.EverydayWorkGroupPage{Group: "history", History: &projected}, nil
	case "blocklist":
		page, err := s.Blocklist(ctx, q.After, q.Limit)
		if err != nil {
			return library.EverydayWorkGroupPage{}, err
		}
		projected := api.ProjectBlocklistPage(page)
		return library.EverydayWorkGroupPage{Group: "blocklist", Blocklist: &projected}, nil
	}
	return library.EverydayWorkGroupPage{}, library.ErrInvalidInput
}
