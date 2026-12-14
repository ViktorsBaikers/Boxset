package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydaySearchService is the four-kind global search capability. A
// composition without it refuses with recovering, never results.
type EverydaySearchService interface {
	EverydaySearch(ctx context.Context, actor auth.Actor, q library.EverydaySearchQuery) (library.EverydaySearchPage, error)
}

type EverydaySearchInput struct {
	Q        string `query:"q" minLength:"1" maxLength:"128" required:"true"`
	Language string `query:"language" maxLength:"64"`
	Limit    int    `query:"limit" minimum:"0" maximum:"50"`
	Cursor   string `query:"cursor" maxLength:"512"`
}

type EverydaySearchOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydaySearchPage
}

func (h *handlers) getEverydaySearch(ctx context.Context, in *EverydaySearchInput) (*EverydaySearchOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydaySearchService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydaySearch(ctx, actor, library.EverydaySearchQuery{
		Q: in.Q, Language: in.Language, Limit: in.Limit, Cursor: in.Cursor,
	})
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &EverydaySearchOutput{CacheControl: "no-store", Body: out}, nil
}

// everydaySearchOperations registers the one global-search read. It is
// available to every library:read principal; settings and
// administrative actions inside the page are rechecked server-side and
// never enrich a shared reader's DTO.
func everydaySearchOperations(h *handlers) []operation {
	errs := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url", "body_invalid", "query_invalid"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusNotFound:            {"resource_not_found"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getEverydaySearch", Method: http.MethodGet, Path: Prefix + "/search", Summary: "Search titles, people, settings and actions", Tags: []string{"search"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getEverydaySearch) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errs,
		},
	}
}
