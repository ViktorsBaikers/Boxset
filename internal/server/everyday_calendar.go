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

// EverydayCalendar serves the bounded authorized agenda after a
// current-authority recheck in its own read snapshot.
func (s *Server) EverydayCalendar(ctx context.Context, actor auth.Actor, q library.EverydayCalendarQuery) (library.EverydayCalendarPage, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Library == nil {
		return library.EverydayCalendarPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var page library.EverydayCalendarPage
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s); err != nil {
			return err
		}
		var err2 error
		page, err2 = b.Library.EverydayCalendar(ctx, tx, q)
		return err2
	})
	if err != nil {
		return library.EverydayCalendarPage{}, err
	}
	return page, nil
}

func (s *Server) everydaySubject(ctx context.Context, tx *sql.Tx, actor auth.Actor) (auth.PersistentSubject, error) {
	principal, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s)
	if err != nil {
		return auth.PersistentSubject{}, err
	}
	return auth.PersistentSubjectFor(principal)
}

// EverydayZone reads the caller's persisted zone under current authority.
func (s *Server) EverydayZone(ctx context.Context, actor auth.Actor) (library.EverydayPreference, bool, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayPreference{}, false, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayPreference
	var configured bool
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		subject, err := s.everydaySubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		out, configured, err2 = library.ReadEverydayPreference(ctx, tx, subject)
		return err2
	})
	if err != nil {
		return library.EverydayPreference{}, false, err
	}
	return out, configured, nil
}

// PatchEverydayZone persists the selected zone in one writer transaction:
// current authority first, then exact replay/CAS in the library owner.
func (s *Server) PatchEverydayZone(ctx context.Context, actor auth.Actor, zone string, expected *int64, requestID string) (library.EverydayPreference, bool, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return library.EverydayPreference{}, false, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var out library.EverydayPreference
	var replayed bool
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		subject, err := s.everydaySubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		out, replayed, err2 = library.PatchEverydayZone(ctx, tx, subject, zone, expected, requestID, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return library.EverydayPreference{}, false, err
	}
	return out, replayed, nil
}
