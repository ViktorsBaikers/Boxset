// SPDX-License-Identifier: GPL-3.0

package server

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Selected-slot series detail composition: the concrete Server authorizes
// (the guard required library:read) and opens one read snapshot; the
// Library lower reads run inside that same transaction.

// SeriesDetail reads the selected-slot detail in one authorized snapshot.
func (s *Server) SeriesDetail(ctx context.Context, q library.SeriesDetailQuery) (library.SeriesDetail, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.SeriesDetail{}, err
	}
	if b.DB == nil {
		return library.SeriesDetail{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if q.EvaluatedAt == 0 {
		q.EvaluatedAt = time.Now().Unix()
	}
	if q.EvaluationZone == "" {
		q.EvaluationZone = installZone(nil).String()
	}
	var out library.SeriesDetail
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		var rerr error
		out, rerr = b.Library.SeriesDetail(ctx, tx, q)
		return rerr
	})
	return out, err
}

// SeriesCalendar reads one bounded civil window of series airings in one
// authorized snapshot; the read itself performs no writes.
func (s *Server) SeriesCalendar(ctx context.Context, q library.CalendarQuery) (library.CalendarPage, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.CalendarPage{}, err
	}
	if b.DB == nil {
		return library.CalendarPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if q.EvaluatedAt == 0 {
		q.EvaluatedAt = time.Now().Unix()
	}
	if q.Zone == "" {
		q.Zone = installZone(nil).String()
	}
	var out library.CalendarPage
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		var rerr error
		out, rerr = b.Library.SeriesCalendar(ctx, tx, q)
		return rerr
	})
	return out, err
}

// SeriesEpisodes reads one selected-slot episode page in one snapshot.
func (s *Server) SeriesEpisodes(ctx context.Context, q library.SeriesDetailQuery) (library.EpisodePage, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.EpisodePage{}, err
	}
	if b.DB == nil {
		return library.EpisodePage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if q.EvaluatedAt == 0 {
		q.EvaluatedAt = time.Now().Unix()
	}
	if q.EvaluationZone == "" {
		q.EvaluationZone = installZone(nil).String()
	}
	var out library.EpisodePage
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		var rerr error
		out, rerr = b.Library.SeriesEpisodes(ctx, tx, q)
		return rerr
	})
	return out, err
}
