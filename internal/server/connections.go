package server

import (
	"context"
	"database/sql"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// connectionsServiceOf is the attached registry, or nil until the
// composition supplies one.
func (s *Server) connectionsServiceOf() *connections.Service {
	b := s.backend.Load()
	if b == nil {
		return nil
	}
	return b.Connections
}

// defaultConnections builds the production registry from the attached
// store and key store: the shared client spends the jobs runtime's slot
// when the runtime is attached, so a test delivery counts against the
// one installation ceiling.
func defaultConnections(b Backend, authorize func(context.Context, *sql.Tx, string) error) *connections.Service {
	if b.Connections != nil || b.DB == nil || b.Secrets == nil {
		return b.Connections
	}
	slot := func(context.Context) (func(), error) { return func() {}, nil }
	if b.Jobs != nil {
		slot = b.Jobs.Slot
	}
	return connections.New(b.DB, b.Secrets, outbound.New(outbound.Config{
		Slot: slot, Version: b.Version,
	}), authorize)
}

// ListConnections serves the connections read model.
func (s *Server) ListConnections(ctx context.Context) ([]connections.Connection, error) {
	svc := s.connectionsServiceOf()
	if svc == nil {
		return nil, connections.ErrUnavailable
	}
	return svc.List(ctx)
}

// CreateConnection saves one destination and publishes its change after
// the commit.
func (s *Server) CreateConnection(ctx context.Context, in connections.Create) (connections.Connection, error) {
	svc := s.connectionsServiceOf()
	if svc == nil {
		return connections.Connection{}, connections.ErrUnavailable
	}
	created, err := svc.Create(ctx, in)
	if err != nil {
		return connections.Connection{}, err
	}
	s.publishConnections(created.ID, "created")
	return created, nil
}

// UpdateConnection edits one destination and publishes its change after
// the commit.
func (s *Server) UpdateConnection(ctx context.Context, id int64, patch connections.Patch) (connections.Connection, error) {
	svc := s.connectionsServiceOf()
	if svc == nil {
		return connections.Connection{}, connections.ErrUnavailable
	}
	updated, err := svc.Update(ctx, id, patch)
	if err != nil {
		return connections.Connection{}, err
	}
	s.publishConnections(updated.ID, "updated")
	return updated, nil
}

// DeleteConnection removes one destination and publishes its change after
// the commit.
func (s *Server) DeleteConnection(ctx context.Context, id int64) error {
	svc := s.connectionsServiceOf()
	if svc == nil {
		return connections.ErrUnavailable
	}
	if err := svc.Delete(ctx, id); err != nil {
		return err
	}
	s.publishConnections(id, "deleted")
	return nil
}

// TestConnection test-delivers to one destination. The attempt publishes
// whenever it was recorded, delivered or refused alike.
func (s *Server) TestConnection(ctx context.Context, id int64) (connections.Attempt, error) {
	svc := s.connectionsServiceOf()
	if svc == nil {
		return connections.Attempt{}, connections.ErrUnavailable
	}
	attempt, err := svc.Test(ctx, id)
	if attempt.ID > 0 {
		s.publishConnections(id, "tested")
	}
	return attempt, err
}

// publishConnections announces one committed registry change on the
// installation hub. The payload carries ids only.
func (s *Server) publishConnections(id int64, change string) {
	b := s.backend.Load()
	if b == nil || b.Hub == nil {
		return
	}
	b.Hub.Publish(events.Event{
		Name:    events.NameConnections,
		Payload: api.EventConnections{ConnectionID: id, Change: change},
	})
}

// connectionsAuthorize is the use-time recheck a write runs inside its
// own transaction, over this server's current authority.
func (s *Server) connectionsAuthorize() func(context.Context, *sql.Tx, string) error {
	return func(ctx context.Context, tx *sql.Tx, right string) error {
		actor, ok := auth.ActorFrom(ctx)
		if !ok {
			return auth.ErrSessionInvalid
		}
		_, err := actor.Recheck(ctx, storedb.New(tx), right, time.Now().UTC(), s)
		return err
	}
}

var _ api.ConnectionService = (*Server)(nil)
