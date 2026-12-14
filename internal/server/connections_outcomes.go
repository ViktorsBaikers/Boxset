package server

import (
	"context"
	"database/sql"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// outcomeHistoryLimit bounds one history read (P-04 page ceiling).
const outcomeHistoryLimit = 500

// ListOutcomes serves the outcome history: every recorded delivered or
// uncertain attempt, newest first, projected through the correlation
// rules. This is a read: it sends nothing and changes nothing.
func (s *Server) ListOutcomes(ctx context.Context) ([]connections.View, error) {
	svc := s.connectionsServiceOf()
	if svc == nil || svc.DB == nil {
		return nil, connections.ErrUnavailable
	}
	names := make(map[int64]string)
	rows, err := svc.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		names[row.ID] = row.Name
	}
	var records []connections.Record
	err = svc.DB.Read(ctx, func(tx *sql.Tx) error {
		attempts, err := storedb.New(tx).ListConnectionAttempts(ctx, outcomeHistoryLimit)
		if err != nil {
			return err
		}
		records = make([]connections.Record, 0, len(attempts))
		for _, a := range attempts {
			records = append(records, connections.FromAttempt(
				connections.Connection{ID: a.ConnectionID, Name: names[a.ConnectionID]},
				connections.Attempt{
					ID: a.ID, Status: a.Status, Reason: a.Reason,
					StatusCode: int(a.StatusCode), ActualPin: a.ActualPin,
					At: time.Unix(a.CreatedAt, 0).UTC(),
				}))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return connections.Correlate(records), nil
}

// GetOutcome serves one history row by attempt id (the deep-link target).
func (s *Server) GetOutcome(ctx context.Context, id int64) (connections.View, error) {
	views, err := s.ListOutcomes(ctx)
	if err != nil {
		return connections.View{}, err
	}
	want := "connection-attempt:" + strconv.FormatInt(id, 10)
	for _, v := range views {
		if strings.EqualFold(v.Identity, want) {
			return v, nil
		}
	}
	return connections.View{}, connections.ErrNotFound
}

var _ api.OutcomeService = (*Server)(nil)
