// Package discover projects the shared catalogue into the six Discover
// modes. Request facts are private: the hide filters and the owned /
// requested badges are computed only from the current actor's own
// facts, supplied through FactsSource under a server-derived actor
// key. No client-supplied identity, technical filter or foreign
// request fact ever reaches the catalogue read, the page count or
// the cursor.
package discover

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrUnavailable names a missing catalogue or facts producer.
	ErrUnavailable = errors.New("discover_unavailable")
	// ErrInvalidMode names a mode outside the six Discover modes.
	ErrInvalidMode = errors.New("discover_invalid_mode")
	// ErrForbiddenFilter names a technical filter outside the allowlist.
	ErrForbiddenFilter = errors.New("discover_forbidden_filter")
	// ErrInvalidCursor names a cursor not minted for this actor, mode
	// and filter combination.
	ErrInvalidCursor = errors.New("discover_invalid_cursor")
	// ErrSeedNotFound names a recommendation seed absent from the catalogue.
	ErrSeedNotFound = errors.New("discover_seed_not_found")
	// ErrValidation names a query that cannot run as stated.
	ErrValidation = errors.New("discover_validation_failed")
)

const (
	// maxItems bounds one catalogue read.
	maxItems = 10000
	// defaultLimit and maxLimit follow the list contract (50 / 500).
	defaultLimit = 50
	maxLimit     = 500
)

// Item is one shared-catalogue candidate. SlotID is the canonical slot
// the catalogue already knows, or zero when the item is not yet in the
// library; owned and requested facts key on it.
type Item struct {
	Key        string   `json:"key"`
	SlotID     int64    `json:"slotId"`
	Title      string   `json:"title"`
	Kind       string   `json:"kind"`
	Networks   []string `json:"networks"`
	Studios    []string `json:"studios"`
	Season     string   `json:"season"`
	AirsOn     string   `json:"airsOn"`
	TrendScore int64    `json:"trendScore"`
	Popularity int64    `json:"popularity"`
}

// Facts is the current actor's own authorized request surface. Owned
// slot ids are the slots visible to this actor in the shared library;
// requested slot ids are slots this actor requested. Neither set ever
// carries another member's facts.
type Facts struct {
	OwnedSlotIDs     []int64
	RequestedSlotIDs []int64
}

// Catalogue is the shared catalogue seam.
type Catalogue interface {
	Items(ctx context.Context) ([]Item, error)
}

// FactsSource resolves one actor's own facts by server-derived key.
type FactsSource interface {
	FactsFor(ctx context.Context, actorKey string) (Facts, error)
}

// Query is one Discover read. Filters carries raw `key=value` tokens;
// anything outside the allowlist refuses before the catalogue read.
type Query struct {
	Mode          string
	Scope         string
	SeedKey       string
	HideOwned     bool
	HideRequested bool
	Limit         int
	Cursor        string
	Filters       []string
}

// Result is one catalogue item with this actor's own badges only.
type Result struct {
	Item
	Owned     bool `json:"owned"`
	Requested bool `json:"requested"`
}

// Page is one bounded mode page. Total counts the actor-filtered set,
// never the unfiltered catalogue.
type Page struct {
	Items      []Result
	Total      int
	NextCursor string
	Mode       string
}

// Service is the Discover projection authority.
type Service struct {
	catalogue Catalogue
	facts     FactsSource
	now       func() time.Time
}

// New builds a Service over the catalogue and per-actor facts seams.
func New(catalogue Catalogue, facts FactsSource, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{catalogue: catalogue, facts: facts, now: now}
}

// Browse validates the query fully before any catalogue read, then
// projects the mode and applies only this actor's hide filters.
func (s *Service) Browse(ctx context.Context, actorKey string, q Query) (Page, error) {
	if err := ValidateFilters(q.Filters); err != nil {
		return Page{}, err
	}
	mode := strings.ToLower(strings.TrimSpace(q.Mode))
	if !validMode(mode) {
		return Page{}, fmt.Errorf("%w: %q", ErrInvalidMode, q.Mode)
	}
	scope := strings.TrimSpace(q.Scope)
	seed := strings.TrimSpace(q.SeedKey)
	if mode == ModeNetworkStudio && scope == "" {
		return Page{}, fmt.Errorf("%w: network-studio needs a scope", ErrValidation)
	}
	if mode == ModeRecommendation && seed == "" {
		return Page{}, fmt.Errorf("%w: recommendation needs a seed", ErrValidation)
	}
	limit := q.Limit
	switch {
	case limit == 0:
		limit = defaultLimit
	case limit < 0:
		return Page{}, fmt.Errorf("%w: limit", ErrValidation)
	case limit > maxLimit:
		limit = maxLimit
	}
	actorKey = strings.TrimSpace(actorKey)
	if actorKey == "" {
		return Page{}, fmt.Errorf("%w: actor", ErrValidation)
	}
	offset, err := decodeCursor(q.Cursor, cursorBind{actorKey: actorKey, mode: mode, scope: scope, seed: seed, hideOwned: q.HideOwned, hideRequested: q.HideRequested})
	if err != nil {
		return Page{}, err
	}
	if s == nil || s.catalogue == nil || s.facts == nil {
		return Page{}, ErrUnavailable
	}
	items, err := s.catalogue.Items(ctx)
	if err != nil {
		return Page{}, err
	}
	if len(items) > maxItems {
		return Page{}, fmt.Errorf("%w: catalogue too large", ErrValidation)
	}
	facts, err := s.facts.FactsFor(ctx, actorKey)
	if err != nil {
		return Page{}, err
	}
	selected, err := applyMode(items, modeQuery{mode: mode, scope: scope, seed: seed}, s.now().UTC())
	if err != nil {
		return Page{}, err
	}
	results := applyActorFacts(selected, facts, q.HideOwned, q.HideRequested)
	total := len(results)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := Page{Items: results[offset:end], Total: total, Mode: mode}
	if page.Items == nil {
		page.Items = []Result{}
	}
	if end < total {
		page.NextCursor = encodeCursor(end, cursorBind{actorKey: actorKey, mode: mode, scope: scope, seed: seed, hideOwned: q.HideOwned, hideRequested: q.HideRequested})
	}
	return page, nil
}

func applyActorFacts(items []Item, facts Facts, hideOwned, hideRequested bool) []Result {
	owned := idSet(facts.OwnedSlotIDs)
	requested := idSet(facts.RequestedSlotIDs)
	out := make([]Result, 0, len(items))
	for _, it := range items {
		r := Result{Item: it, Owned: it.SlotID != 0 && owned[it.SlotID], Requested: it.SlotID != 0 && requested[it.SlotID]}
		if hideOwned && r.Owned {
			continue
		}
		if hideRequested && r.Requested {
			continue
		}
		out = append(out, r)
	}
	return out
}

func idSet(ids []int64) map[int64]bool {
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id != 0 {
			out[id] = true
		}
	}
	return out
}
