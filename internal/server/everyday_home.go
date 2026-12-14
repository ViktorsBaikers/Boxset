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

// EverydayHome composes the five public sections from their original
// owners: the concrete server's one atomic lifecycle load feeds the
// closed public attention/health arms, the calendar owner feeds
// next-up, and active/recent answer unavailable until their public
// producers land. It never calls an administrative reader, even for a
// manager: full causes stay on the separately authorized Health reads.
// Safe status:read is rechecked in the same snapshot; without it the
// lifecycle arms are unavailable, never promoted from library:read.
func (s *Server) EverydayHome(ctx context.Context, actor auth.Actor, q library.EverydayHomeQuery) (library.EverydayHomePage, error) {
	if err := library.ValidateEverydayHomeQuery(q); err != nil {
		return library.EverydayHomePage{}, err
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Library == nil {
		return library.EverydayHomePage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	now := time.Now().UTC()
	loc, _ := time.LoadLocation(q.Zone)
	from := now.In(loc).Format("2006-01-02")
	to := now.In(loc).AddDate(0, 0, 30).Format("2006-01-02")
	state := string(s.currentState())
	var page library.EverydayHomePage
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, now, s); err != nil {
			return err
		}
		_, statusErr := actor.Recheck(ctx, storedb.New(tx), auth.RightStatusRead, now, s)
		attention, health := library.EverydayLifecycleSections(state, statusErr == nil)
		next, err := library.EverydayHomeNextSection(ctx, tx, b.Library, library.EverydayCalendarQuery{
			From: from, To: to, Zone: q.Zone, Limit: 10,
		}, now.Unix())
		if err != nil {
			return err
		}
		page = library.AssembleEverydayHome(attention,
			library.EverydayUnavailableActive(now.Unix()), next,
			library.EverydayUnavailableRecent(now.Unix()), health)
		return nil
	})
	if err != nil {
		return library.EverydayHomePage{}, err
	}
	return page, nil
}
