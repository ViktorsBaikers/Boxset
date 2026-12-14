package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
)

// HealthService is the degradation-projection capability. The one
// read is a GET: it observes committed state and changes nothing.
type HealthService interface {
	ConnectionHealth(ctx context.Context) (connections.Degradation, error)
}

// ConnectionDependency is one labelled dependency on the health
// surface. It carries an id key, an owner-chosen name and a reason
// token only: no destination URL, no credential, no provider body.
type ConnectionDependency struct {
	Key    string     `json:"key" minLength:"1" maxLength:"128"`
	Name   string     `json:"name,omitempty" maxLength:"128"`
	Kind   string     `json:"kind" enum:"destination,local-inventory"`
	State  string     `json:"state" enum:"available,failed,unknown,untested,disabled"`
	Reason string     `json:"reason,omitempty" maxLength:"64"`
	At     *time.Time `json:"at,omitempty"`
}

// ConnectionHealth is the degradation snapshot: the honest overall
// label, whether known local inventory stays usable while a
// destination or provider is down, whether independent delivered
// work advances, and every dependency's own state.
type ConnectionHealth struct {
	Overall                 string                 `json:"overall" enum:"operational,degraded,unconfigured"`
	LocalInventoryUsable    bool                   `json:"localInventoryUsable"`
	IndependentWorkAdvances bool                   `json:"independentWorkAdvances"`
	FailedDestinations      int                    `json:"failedDestinations" minimum:"0"`
	Dependencies            []ConnectionDependency `json:"dependencies" nullable:"false"`
}

type connectionHealthOutput struct {
	Body ConnectionHealth
}

func healthService(h *handlers) (HealthService, error) {
	svc, ok := h.svc.(HealthService)
	if !ok || svc == nil {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func healthProblem(err error) error {
	if errors.Is(err, connections.ErrUnavailable) {
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return connectionProblem(err)
}

func (h *handlers) getConnectionsHealth(ctx context.Context, _ *struct{}) (*connectionHealthOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsRead); err != nil {
		return nil, err
	}
	svc, err := healthService(h)
	if err != nil {
		return nil, err
	}
	snap, err := svc.ConnectionHealth(ctx)
	if err != nil {
		return nil, healthProblem(err)
	}
	deps := make([]ConnectionDependency, 0, len(snap.Dependencies))
	for _, dep := range snap.Dependencies {
		view := ConnectionDependency{
			Key: dep.Key, Name: dep.Name, Kind: dep.Kind,
			State: dep.State, Reason: dep.Reason,
		}
		if !dep.At.IsZero() {
			at := dep.At
			view.At = &at
		}
		deps = append(deps, view)
	}
	return &connectionHealthOutput{Body: ConnectionHealth{
		Overall:                 snap.Overall,
		LocalInventoryUsable:    snap.LocalInventoryUsable,
		IndependentWorkAdvances: snap.IndependentWorkAdvances,
		FailedDestinations:      snap.FailedDestinations,
		Dependencies:            deps,
	}}, nil
}

// healthOperations registers the one health read. GET only: reading
// it sends nothing to any destination or provider.
func healthOperations(h *handlers) []operation {
	errorsFor := map[int][]string{
		http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:          {"forbidden"},
		http.StatusServiceUnavailable: {"recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getConnectionsHealth", Method: http.MethodGet, Path: Prefix + "/connections/health", Summary: "Read connection degradation health", Tags: []string{"connections"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getConnectionsHealth) }, class: ClassPrincipal, right: auth.RightConnectionsRead,
			errors: errorsFor,
		},
	}
}
