package server

import (
	"context"
	"database/sql"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayPreferences reads the caller's persisted preference under current
// authority. A missing parent reads absent, never a fabricated default.
func (s *Server) EverydayPreferences(ctx context.Context, actor auth.Actor) (library.EverydayPreference, bool, error) {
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

// PatchEverydayPreferences persists one preference patch in one writer
// transaction: current authority and subject are resolved inside the
// transaction after admission, then exact replay/CAS runs in the library
// owner, so a withdrawal while waiting for the writer refuses.
func (s *Server) PatchEverydayPreferences(ctx context.Context, actor auth.Actor, patch library.EverydayPreferencePatch, expected *int64, requestID string) (library.EverydayPreference, bool, error) {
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
		out, replayed, err2 = library.PatchEverydayPreferences(ctx, tx, subject, patch, expected, requestID, time.Now().UTC().Unix())
		return err2
	})
	if err != nil {
		return library.EverydayPreference{}, false, err
	}
	return out, replayed, nil
}
