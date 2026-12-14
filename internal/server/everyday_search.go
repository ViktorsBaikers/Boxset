package server

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// EverydaySearch composes all four kinds from their actual producers.
// Current library:read authority is rechecked inside a read snapshot
// before any query, count or provider call; the people fetch then runs
// outside every transaction, and the title read rechecks again in its
// own snapshot, so a revocation in between refuses the whole page and
// the fetched people are discarded. Settings and the administrative
// actions additionally require a current library:manage recheck;
// without it those kinds are absent for a shared reader.
func (s *Server) EverydaySearch(ctx context.Context, actor auth.Actor, q library.EverydaySearchQuery) (library.EverydaySearchPage, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Library == nil {
		return library.EverydaySearchPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	now := time.Now().UTC()
	var canManage bool
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, now, s); err != nil {
			return err
		}
		_, manageErr := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, now, s)
		canManage = manageErr == nil
		return nil
	}); err != nil {
		return library.EverydaySearchPage{}, err
	}

	term, language, providerPage, err := library.EverydaySearchPeopleRequest(q, canManage)
	if err != nil {
		return library.EverydaySearchPage{}, err
	}
	people, peopleUnavailable := everydayPersonPage(ctx, b.Metadata, term, language, providerPage)

	var page library.EverydaySearchPage
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, now, s); err != nil {
			return err
		}
		_, manageErr := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, now, s)
		canManage = manageErr == nil
		var err error
		page, err = library.EverydaySearch(ctx, tx, q, people, peopleUnavailable, canManage)
		return err
	})
	if err != nil {
		return library.EverydaySearchPage{}, err
	}
	return page, nil
}

// everydayPersonPage fetches one provider page through the configured
// metadata client. A missing client or any provider refusal is
// unavailable for this page, never an empty roster.
func everydayPersonPage(ctx context.Context, client *metadata.Client, term, language string, page int) (library.EverydayPersonPage, bool) {
	if client == nil {
		return library.EverydayPersonPage{}, true
	}
	got, err := client.PersonSearch(ctx, term, language, page)
	if err != nil {
		return library.EverydayPersonPage{}, true
	}
	out := library.EverydayPersonPage{
		Total: new(got.TotalResults),
		More:  got.Page < got.TotalPages,
	}
	for _, p := range got.People {
		out.People = append(out.People, library.EverydayPersonRef{ID: p.ID, Name: p.Name, KnownFor: p.KnownFor})
	}
	return out, false
}
