package server

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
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
