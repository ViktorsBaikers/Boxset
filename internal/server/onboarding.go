package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/onboarding"
)

// OnboardingProgress and OnboardingTransition are the server side of the
// setup-progress capability. Durable progress needs its store migration,
// which the settings slice owns; until that lands these refuse with
// owner_unavailable instead of inventing steps, marks or receipts. The
// route guard still applies each operation's declared right first.
func (s *Server) OnboardingProgress(_ context.Context, _ auth.Actor) (onboarding.Snapshot, error) {
	return onboarding.Snapshot{}, fmt.Errorf("%w: durable progress migration not yet applied", onboarding.ErrUnavailable)
}

func (s *Server) OnboardingTransition(_ context.Context, _ auth.Actor, _ onboarding.Step, _ onboarding.Transition) (onboarding.Snapshot, error) {
	return onboarding.Snapshot{}, fmt.Errorf("%w: durable progress migration not yet applied", onboarding.ErrUnavailable)
}

// ReadOnboardingRoute projects one exact configured root's cached
// producer observation. It resolves the root id exactly (no prefix or
// longest-prefix guess), never probes, and never returns the raw path:
// an unobserved or changed root reads unknown/stale, not success.
func (s *Server) ReadOnboardingRoute(_ context.Context, _ auth.Actor, rootID string) (onboarding.RouteCapability, error) {
	b := s.backend.Load()
	if b == nil || b.Roots == nil {
		return onboarding.RouteCapability{}, fmt.Errorf("%w: route registry not composed", onboarding.ErrUnavailable)
	}
	_, revision, ok := b.Roots.Lookup(fileplace.RootID(rootID))
	if !ok {
		return onboarding.RouteCapability{}, onboarding.ErrRouteNotFound
	}
	obs, observed := b.Roots.Observation(fileplace.RootID(rootID))
	return onboarding.ProjectRoute(obs, observed, revision, time.Now().UTC()), nil
}

// OnboardingHealth reads one bounded page of current attributable
// observations through the same caller-transaction reader the
// everyday health surface uses, under the subject minted for this
// exact delivery. It runs no check, probe or correction: a stale
// or partial page here simply is not newer authority.
func (s *Server) OnboardingHealth(ctx context.Context, actor auth.Actor, q api.HealthQuery) (api.HealthPage, error) {
	subject, err := s.settingsSubject(ctx)
	if err != nil {
		return api.HealthPage{}, err
	}
	obs := library.EverydayHealthObservationQuery{
		Limit: q.Limit, Cursor: q.Cursor, Producer: q.Producer,
		ResourceID: q.ResourceID, CheckID: q.CheckID,
	}
	if err := validateEverydayAttentionQuery(obs); err != nil {
		return api.HealthPage{}, err
	}
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.HealthPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	var page library.EverydayHealthObservationPage
	err = b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err2 error
		page, err2 = s.readEverydayHealthObservations(ctx, tx, actor, obs)
		return err2
	})
	if err != nil {
		return api.HealthPage{}, err
	}
	return api.HealthPage{Subject: subject, Items: page.Items, NextCursor: page.NextCursor}, nil
}
