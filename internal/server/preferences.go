package server

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/preferences"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// unavailablePreferenceStore is the honest durable seam until the
// user_preference/preference_request tables land: the next migration
// ordinal is outside this slice's allowlist (the SLICE-020 durable-table
// block), so reads and saves after the credential gate refuse as
// recovering instead of inventing a pose. The gate itself (cookie owns,
// key 403, bypass 409) is fully live.
type unavailablePreferenceStore struct{}

func (unavailablePreferenceStore) GetUserPreference(context.Context, string) (preferences.Snapshot, bool, error) {
	return preferences.Snapshot{}, false, preferences.ErrUnavailable
}

func (unavailablePreferenceStore) InsertUserPreference(context.Context, string, int64, preferences.Snapshot) error {
	return preferences.ErrUnavailable
}

func (unavailablePreferenceStore) CASUserPreference(context.Context, string, int64, preferences.Snapshot) (bool, error) {
	return false, preferences.ErrUnavailable
}

func (unavailablePreferenceStore) FindPreferenceRequest(context.Context, string, string) (preferences.StoredRequest, bool, error) {
	return preferences.StoredRequest{}, false, nil
}

func (unavailablePreferenceStore) InsertPreferenceRequest(context.Context, string, string, string, preferences.Snapshot) error {
	return preferences.ErrUnavailable
}

func (s *Server) preferenceDomain() *preferences.Service {
	return preferences.New(unavailablePreferenceStore{})
}

// preferenceSubject resolves the current subject inside tx after a
// current-authority recheck, so a withdrawal while waiting refuses. The
// credential kind rides along: the domain gate answers key/bypass before
// any store work.
func (s *Server) preferenceSubject(ctx context.Context, tx *sql.Tx, actor auth.Actor) (preferences.Subject, error) {
	principal, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s)
	if err != nil {
		return preferences.Subject{}, err
	}
	persistent, err := auth.PersistentSubjectFor(principal)
	if err != nil {
		return preferences.Subject{}, err
	}
	return preferences.Subject{
		Key:        string(persistent.Key),
		UserID:     persistent.UserID,
		Credential: actor.Credential(),
	}, nil
}

func preferenceView(subject api.SettingsSubject, snap preferences.Snapshot) api.PreferenceSnapshot {
	state := "absent"
	if snap.Configured {
		state = "configured"
	}
	return api.PreferenceSnapshot{
		Subject:       subject,
		State:         state,
		Revision:      strconv.FormatInt(snap.Revision, 10),
		Theme:         snap.Theme,
		Density:       snap.Density,
		ReducedMotion: snap.ReducedMotion,
		Language:      snap.Language,
		Advanced:      snap.Advanced,
	}
}

// CurrentPreferences implements api.PreferencesService.
func (s *Server) CurrentPreferences(ctx context.Context, actor auth.Actor) (api.PreferenceSnapshot, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.PreferenceSnapshot{}, api.NewProblem(503, "recovering")
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.PreferenceSnapshot{}, err
	}
	var snap preferences.Snapshot
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		subj, err := s.preferenceSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		snap, err2 = s.preferenceDomain().Read(ctx, subj)
		return err2
	})
	if err != nil {
		return api.PreferenceSnapshot{}, err
	}
	return preferenceView(subject, snap), nil
}

// PatchCurrentPreferences implements api.PreferencesService.
func (s *Server) PatchCurrentPreferences(ctx context.Context, actor auth.Actor, body api.PreferencePatchBody, expected int64, requestID string) (api.PreferenceSnapshot, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.PreferenceSnapshot{}, api.NewProblem(503, "recovering")
	}
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.PreferenceSnapshot{}, err
	}
	patch := preferences.Patch{
		Theme:         body.Theme,
		Density:       body.Density,
		ReducedMotion: body.ReducedMotion,
		Language:      body.Language,
		Advanced:      body.Advanced,
	}
	var snap preferences.Snapshot
	err = b.DB.Write(ctx, func(tx *sql.Tx) error {
		subj, err := s.preferenceSubject(ctx, tx, actor)
		if err != nil {
			return err
		}
		var err2 error
		snap, _, err2 = s.preferenceDomain().Patch(ctx, subj, patch, expected, requestID)
		return err2
	})
	if err != nil {
		return api.PreferenceSnapshot{}, err
	}
	return preferenceView(subject, snap), nil
}

// PreferenceLocales implements api.PreferencesService.
func (s *Server) PreferenceLocales(ctx context.Context) (api.LocaleManifest, error) {
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.LocaleManifest{}, err
	}
	manifest := api.LocaleManifest{Subject: subject, Fallback: "en"}
	for _, l := range preferences.Locales() {
		manifest.Locales = append(manifest.Locales, api.PreferenceLocale{Tag: l.Tag, Fallback: l.Fallback})
	}
	return manifest, nil
}
