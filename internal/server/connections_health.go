package server

import (
	"context"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
)

// ConnectionHealth serves the degradation projection from committed
// producer state: the destination registry's own rows (each with its
// last recorded attempt) plus the local-inventory answer from that
// same read. It sends nothing to any destination or provider, so a
// down destination cannot stop this read — foreground work continues
// and independent delivered work is reported from the attempts other
// destinations actually committed. A failed registry read is not an
// empty inventory: it projects as a failed local-inventory
// dependency under a degraded overall label.
func (s *Server) ConnectionHealth(ctx context.Context) (connections.Degradation, error) {
	svc := s.connectionsServiceOf()
	if svc == nil || svc.DB == nil {
		return connections.Degradation{}, connections.ErrUnavailable
	}
	rows, err := svc.List(ctx)
	if err != nil {
		return connections.ProjectDegradation(connections.DegradationInputs{
			InventoryUsable: false,
		}), nil
	}
	independent := false
	for _, row := range rows {
		if row.Enabled && row.LastTest != nil && row.LastTest.Status == connections.AttemptDelivered {
			independent = true
			break
		}
	}
	return connections.ProjectDegradation(connections.DegradationInputs{
		Destinations:         rows,
		InventoryUsable:      true,
		IndependentDelivered: independent,
	}), nil
}

var _ api.HealthService = (*Server)(nil)
