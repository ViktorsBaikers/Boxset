package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/discover"
)

// DiscoverService is the Discover capability. The composition supplies
// it when a catalogue producer is attached; a service without it
// answers recovering rather than an empty page.
type DiscoverService interface {
	Discover(ctx context.Context, actor auth.Actor, q DiscoverQuery) (DiscoverPage, error)
}

// DiscoverQuery is one Discover read. Filter carries raw technical
// filter tokens for the engine allowlist; identity-shaped filters
// refuse before any catalogue read.
type DiscoverQuery struct {
	Mode          string
	Scope         string
	Seed          string
	HideOwned     bool
	HideRequested bool
	Limit         int
	Cursor        string
	Filter        string
}

// DiscoverItem is one shared-catalogue row with the current actor's
// own badges only.
type DiscoverItem struct {
	Key        string   `json:"key"`
	SlotID     int64    `json:"slotId"`
	Title      string   `json:"title"`
	Kind       string   `json:"kind"`
	Networks   []string `json:"networks,omitempty"`
	Studios    []string `json:"studios,omitempty"`
	Season     string   `json:"season,omitempty"`
	AirsOn     string   `json:"airsOn,omitempty"`
	TrendScore int64    `json:"trendScore"`
	Popularity int64    `json:"popularity"`
	Owned      bool     `json:"owned"`
	Requested  bool     `json:"requested"`
}

// DiscoverPage is one bounded mode page. Total counts only the
// current actor's filtered set.
type DiscoverPage struct {
	Items      []DiscoverItem `json:"items" nullable:"false"`
	Total      int64          `json:"total"`
	NextCursor string         `json:"nextCursor,omitempty"`
	Mode       string         `json:"mode" enum:"trending,upcoming,popular,network-studio,seasonal-anime,recommendation"`
}

type discoverOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         DiscoverPage
}

type discoverInput struct {
	Mode          string `query:"mode" enum:"trending,upcoming,popular,network-studio,seasonal-anime,recommendation" required:"true" doc:"One of the six Discover modes."`
	Scope         string `query:"scope,omitempty" maxLength:"128" doc:"Network or studio name for network-studio mode."`
	Seed          string `query:"seed,omitempty" maxLength:"128" doc:"Catalogue key to base recommendations on."`
	HideOwned     bool   `query:"hide_owned,omitempty" doc:"Hide items this member already owns, from this member's facts only."`
	HideRequested bool   `query:"hide_requested,omitempty" doc:"Hide items this member requested, from this member's facts only."`
	Limit         int    `query:"limit,omitempty" minimum:"0" maximum:"500" default:"50"`
	Cursor        string `query:"cursor,omitempty" maxLength:"256" doc:"Opaque continuation minted for this actor, mode and filters."`
	Filter        string `query:"filter,omitempty" maxLength:"512" doc:"Comma-separated technical filter tokens; identity-shaped filters refuse."`
}

func discoverSvc(h *handlers) (DiscoverService, error) {
	svc, ok := h.svc.(DiscoverService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func discoverProblem(err error) error {
	switch {
	case errors.Is(err, discover.ErrForbiddenFilter):
		return NewProblem(http.StatusUnprocessableEntity, "forbidden_filter")
	case errors.Is(err, discover.ErrInvalidMode),
		errors.Is(err, discover.ErrInvalidCursor),
		errors.Is(err, discover.ErrSeedNotFound),
		errors.Is(err, discover.ErrValidation):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, discover.ErrUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	default:
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
}

func (h *handlers) listDiscover(ctx context.Context, in *discoverInput) (*discoverOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, err := discoverSvc(h)
	if err != nil {
		return nil, err
	}
	page, err := svc.Discover(ctx, actor, DiscoverQuery{
		Mode: in.Mode, Scope: in.Scope, Seed: in.Seed,
		HideOwned: in.HideOwned, HideRequested: in.HideRequested,
		Limit: in.Limit, Cursor: in.Cursor, Filter: in.Filter,
	})
	if err != nil {
		return nil, discoverProblem(err)
	}
	if page.Items == nil {
		page.Items = []DiscoverItem{}
	}
	return &discoverOutput{CacheControl: "no-store", Body: page}, nil
}

// discoverOperations registers the one Discover read. GET is
// read-only and never creates a row or a request.
func discoverOperations(h *handlers) []operation {
	readErr := map[int][]string{
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed", "forbidden_filter"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listDiscover", Method: http.MethodGet, Path: Prefix + "/discover", Summary: "Browse one Discover mode over the shared catalogue with only the current member's hide filters", Tags: []string{"discover"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listDiscover) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
	}
}
