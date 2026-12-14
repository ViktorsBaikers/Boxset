package server

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/discover"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// discoverFactsSource resolves one member's own facts from durable
// owners: requested slot ids are that member's own household requests
// only, owned slot ids are the library slots visible to them. No
// foreign request row is ever read into a hide filter.
type discoverFactsSource struct {
	db      *store.DB
	library *library.Library
}

func (s discoverFactsSource) FactsFor(ctx context.Context, actorKey string) (discover.Facts, error) {
	userID, err := strconv.ParseInt(strings.TrimPrefix(actorKey, "user:"), 10, 64)
	if err != nil || userID <= 0 {
		return discover.Facts{}, fmt.Errorf("%w: actor", discover.ErrValidation)
	}
	var facts discover.Facts
	if s.db != nil {
		err := s.db.Read(ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `SELECT slot_id FROM household_request WHERE created_by = ?`, userID)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var slotID int64
				if err := rows.Scan(&slotID); err != nil {
					return err
				}
				facts.RequestedSlotIDs = append(facts.RequestedSlotIDs, slotID)
			}
			return rows.Err()
		})
		if err != nil {
			return discover.Facts{}, err
		}
	}
	if s.library != nil {
		var after *library.BrowseCursor
		for len(facts.OwnedSlotIDs) < 10000 {
			page, err := s.library.Browse(ctx, library.BrowseQuery{Limit: 500, After: after})
			if err != nil {
				return discover.Facts{}, err
			}
			for _, item := range page.Items {
				if item.SlotID != 0 {
					facts.OwnedSlotIDs = append(facts.OwnedSlotIDs, int64(item.SlotID))
				}
			}
			if page.Next == nil {
				break
			}
			after = page.Next
		}
	}
	return facts, nil
}

// Discover implements api.DiscoverService. The actor key is derived
// from the rechecked persistent subject inside a read snapshot; it is
// never taken from the request. Without an attached catalogue the
// read refuses as unavailable instead of inventing an empty page.
func (s *Server) Discover(ctx context.Context, actor auth.Actor, q api.DiscoverQuery) (api.DiscoverPage, error) {
	b := s.backend.Load()
	if b == nil || b.DiscoverCatalogue == nil {
		return api.DiscoverPage{}, discover.ErrUnavailable
	}
	if b.DB == nil {
		return api.DiscoverPage{}, api.NewProblem(503, "recovering")
	}
	var actorKey string
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		principal, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		subject, err := auth.PersistentSubjectFor(principal)
		if err != nil {
			return err
		}
		actorKey = fmt.Sprintf("user:%d", subject.UserID)
		return nil
	})
	if err != nil {
		return api.DiscoverPage{}, err
	}
	var filters []string
	if strings.TrimSpace(q.Filter) != "" {
		filters = strings.Split(q.Filter, ",")
	}
	svc := discover.New(b.DiscoverCatalogue, discoverFactsSource{db: b.DB, library: b.Library}, time.Now)
	page, err := svc.Browse(ctx, actorKey, discover.Query{
		Mode: q.Mode, Scope: q.Scope, SeedKey: q.Seed,
		HideOwned: q.HideOwned, HideRequested: q.HideRequested,
		Limit: q.Limit, Cursor: q.Cursor, Filters: filters,
	})
	if err != nil {
		return api.DiscoverPage{}, err
	}
	out := api.DiscoverPage{Mode: page.Mode, Total: int64(page.Total), NextCursor: page.NextCursor, Items: []api.DiscoverItem{}}
	for _, r := range page.Items {
		out.Items = append(out.Items, api.DiscoverItem{
			Key: r.Key, SlotID: r.SlotID, Title: r.Title, Kind: r.Kind,
			Networks: r.Networks, Studios: r.Studios, Season: r.Season, AirsOn: r.AirsOn,
			TrendScore: r.TrendScore, Popularity: r.Popularity,
			Owned: r.Owned, Requested: r.Requested,
		})
	}
	return out, nil
}
