package server

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// interopServiceOf is the attached source-inspection service, or nil until
// the composition supplies one.
func (s *Server) interopServiceOf() *interop.Service {
	b := s.backend.Load()
	if b == nil {
		return nil
	}
	return b.Interop
}

// defaultInterop builds the production service from the attached store and
// key store when the composition did not supply one (test Attach paths).
func defaultInterop(b Backend, authorize func(context.Context, *sql.Tx, string) error) *interop.Service {
	if b.Interop != nil || b.DB == nil || b.Secrets == nil {
		return b.Interop
	}
	slot := func(context.Context) (func(), error) { return func() {}, nil }
	if b.Jobs != nil {
		slot = b.Jobs.Slot
	}
	return &interop.Service{
		DB: b.DB, Secrets: b.Secrets,
		HTTP:      outbound.New(outbound.Config{Slot: slot, Version: b.Version}),
		Authorize: authorize,
	}
}

func (s *Server) interopOrRefuse() (*interop.Service, error) {
	svc := s.interopServiceOf()
	if svc == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return svc, nil
}

// InteropConnect probes and stores one source connection, then publishes
// the committed revision hint. A refused probe publishes nothing.
func (s *Server) InteropConnect(ctx context.Context, actor auth.Actor, in interop.InteropConnectionCreate) (interop.ConnectionMeta, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ConnectionMeta{}, err
	}
	meta, err := svc.InteropConnect(ctx, actor, in)
	if err != nil {
		return interop.ConnectionMeta{}, err
	}
	s.publishInterop(meta.ID, "conn-"+meta.ID, meta.Revision)
	return meta, nil
}

// InteropConnections pages stored connections under the caller's right.
func (s *Server) InteropConnections(ctx context.Context, actor auth.Actor, q interop.PageQuery) (interop.ConnectionPage, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ConnectionPage{}, err
	}
	return svc.InteropConnections(ctx, actor, q)
}

// InteropPreview seals one bounded preview and publishes its hint after the
// commit. The hint never completes the operation by itself.
func (s *Server) InteropPreview(ctx context.Context, actor auth.Actor, in interop.SelectionInput) (interop.ImportReport, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ImportReport{}, err
	}
	report, err := svc.InteropPreview(ctx, actor, in)
	if err != nil {
		return interop.ImportReport{}, err
	}
	s.publishInterop(report.ID, report.Source.ID, report.Revision)
	return report, nil
}

// managerCtx binds the attached corrective writer, if any, for one call.
func (s *Server) managerCtx(ctx context.Context) context.Context {
	b := s.backend.Load()
	if b == nil || b.ManagerSender == nil {
		return ctx
	}
	return interop.WithCorrectionSender(ctx, b.ManagerSender)
}

// InteropPreviewSync seals a manager preview; it spends nothing.
func (s *Server) InteropPreviewSync(ctx context.Context, actor auth.Actor, in interop.SyncInput) (interop.SyncPreview, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.SyncPreview{}, err
	}
	return svc.InteropPreviewSync(s.managerCtx(ctx), actor, in)
}

// InteropReassignManager assigns/reassigns/unmanages and publishes the
// committed revision hint after the durable assignment.
func (s *Server) InteropReassignManager(ctx context.Context, actor auth.Actor, in interop.ManagerReassignment) (interop.ManagerScope, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ManagerScope{}, err
	}
	scope, err := svc.InteropReassignManager(s.managerCtx(ctx), actor, in)
	if err != nil {
		return interop.ManagerScope{}, err
	}
	s.publishInterop(scope.ID, scope.InstanceID, scope.Revision)
	return scope, nil
}

// InteropSyncConfig patches mode/managed fields of one scope.
func (s *Server) InteropSyncConfig(ctx context.Context, actor auth.Actor, id string, patch interop.SyncConfigPatch) (interop.ManagerScope, error) {
	svc, err := s.interopOrRefuse()
	if err != nil {
		return interop.ManagerScope{}, err
	}
	scope, err := svc.InteropSyncConfig(s.managerCtx(ctx), actor, id, patch)
	if err != nil {
		return interop.ManagerScope{}, err
	}
	s.publishInterop(scope.ID, scope.InstanceID, scope.Revision)
	return scope, nil
}

// publishInterop announces one committed interop change on the installation
// hub. The payload carries revisions only.
func (s *Server) publishInterop(operationID, instanceID, revision string) {
	b := s.backend.Load()
	if b == nil || b.Hub == nil {
		return
	}
	op := operationID
	b.Hub.Publish(events.Event{
		Name: "interop",
		Payload: api.EventInterop{
			OperationID: &op, InstanceID: instanceID,
			ResourceRevision: revision, CollectionRevision: revision,
		},
	})
}

var _ = errors.New
var _ = time.Now
