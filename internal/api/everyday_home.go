package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// EverydayHomeService is the public Home capability. A composition
// without it refuses with recovering, never sections.
type EverydayHomeService interface {
	EverydayHome(ctx context.Context, actor auth.Actor, q library.EverydayHomeQuery) (library.EverydayHomePage, error)
}

type EverydayHomeInput struct {
	Language string `query:"language" minLength:"1" maxLength:"64" required:"true"`
	Zone     string `query:"zone" minLength:"1" maxLength:"128" required:"true"`
}

type EverydayHomeOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         library.EverydayHomePage
}

func (h *handlers) getEverydayHome(ctx context.Context, in *EverydayHomeInput) (*EverydayHomeOutput, error) {
	actor, err := everydayActor(ctx)
	if err != nil {
		return nil, err
	}
	svc, ok := h.svc.(EverydayHomeService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	out, err := svc.EverydayHome(ctx, actor, library.EverydayHomeQuery{Language: in.Language, Zone: in.Zone})
	if err != nil {
		return nil, everydayCorrectionProblem(err)
	}
	return &EverydayHomeOutput{CacheControl: "no-store", Body: out}, nil
}

// everydayHomeOperations registers the one public Home read. It is
// available to every library:read principal, managers included, and
// never enriches the shared DTO with administrative facts.
func everydayHomeOperations(h *handlers) []operation {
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
			op:       huma.Operation{OperationID: "getEverydayHome", Method: http.MethodGet, Path: Prefix + "/home", Summary: "Read the five public Home sections", Tags: []string{"home"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getEverydayHome) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: errs,
		},
	}
}
