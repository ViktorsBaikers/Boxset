package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/interop"
)

// The interop source-inspection operations: connect and probe a source
// GET-only, list stored connections, and seal a bounded preview report.
// The handlers decide only transport shape and the route right; the domain
// service rechecks authority inside its write transactions.

type createInteropConnectionInput struct {
	Body interop.InteropConnectionCreate
}

type createInteropConnectionOutput struct {
	Body interop.ConnectionMeta
}

type listInteropConnectionsInput struct {
	Limit  int    `query:"limit" minimum:"0" maximum:"500"`
	Cursor string `query:"cursor"`
}

type listInteropConnectionsOutput struct {
	Body interop.ConnectionPage
}

type previewInteropImportInput struct {
	Body interop.SelectionInput
}

type previewInteropImportOutput struct {
	Body interop.ImportReport
}

func interopActor(ctx context.Context) (auth.Actor, error) {
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return auth.Actor{}, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	return actor, nil
}

func interopProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	var sf *interop.SourceFailure
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, interop.ErrInvalid):
		return NewProblem(http.StatusBadRequest, "body_invalid")
	case errors.Is(err, interop.ErrNotFound):
		return NewProblem(http.StatusNotFound, "connection_not_found")
	case errors.Is(err, interop.ErrConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, interop.ErrUnsupported):
		return NewProblem(http.StatusUnprocessableEntity, "source_unsupported")
	case errors.Is(err, interop.ErrUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	case errors.As(err, &sf):
		switch sf.Reason {
		case "source_auth_required":
			return NewProblem(http.StatusUnauthorized, "source_auth_required")
		case "source_unsupported":
			return NewProblem(http.StatusUnprocessableEntity, "source_unsupported")
		case "source_too_large":
			return NewProblem(http.StatusUnprocessableEntity, "source_too_large")
		default:
			return NewProblem(http.StatusBadGateway, "source_unavailable")
		}
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

func (h *handlers) createInteropConnection(ctx context.Context, in *createInteropConnectionInput) (*createInteropConnectionOutput, error) {
	actor, err := interopActor(ctx)
	if err != nil {
		return nil, err
	}
	if strings.Contains(strings.ToLower(in.Body.URL), "api_key=") || strings.Contains(strings.ToLower(in.Body.URL), "apikey=") {
		return nil, NewProblem(http.StatusBadRequest, "secret_in_url")
	}
	meta, err := h.svc.InteropConnect(ctx, actor, in.Body)
	if err != nil {
		return nil, interopProblem(err)
	}
	return &createInteropConnectionOutput{Body: meta}, nil
}

func (h *handlers) listInteropConnections(ctx context.Context, in *listInteropConnectionsInput) (*listInteropConnectionsOutput, error) {
	actor, err := interopActor(ctx)
	if err != nil {
		return nil, err
	}
	q := interop.PageQuery{Limit: in.Limit}
	if in.Cursor != "" {
		q.Cursor = &in.Cursor
	}
	page, err := h.svc.InteropConnections(ctx, actor, q)
	if err != nil {
		return nil, interopProblem(err)
	}
	return &listInteropConnectionsOutput{Body: page}, nil
}

func (h *handlers) previewInteropImport(ctx context.Context, in *previewInteropImportInput) (*previewInteropImportOutput, error) {
	actor, err := interopActor(ctx)
	if err != nil {
		return nil, err
	}
	report, err := h.svc.InteropPreview(ctx, actor, in.Body)
	if err != nil {
		return nil, interopProblem(err)
	}
	return &previewInteropImportOutput{Body: report}, nil
}

func interopSourceOperations(h *handlers) []operation {
	base := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "secret_in_url", "query_invalid"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid", "source_auth_required"},
		http.StatusForbidden:             {"forbidden", "cross_origin_denied"},
		http.StatusNotFound:              {"connection_not_found"},
		http.StatusConflict:              {"revision_conflict", "idempotency_conflict"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   {"source_unsupported", "source_too_large", "validation_failed"},
		http.StatusBadGateway:            {"source_unavailable"},
		http.StatusServiceUnavailable:    {"recovering", "draining"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "createInteropConnection", Method: http.MethodPost, Path: Prefix + "/interop/connections", Summary: "Connect a source", Tags: []string{"interop"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createInteropConnection) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "listInteropConnections", Method: http.MethodGet, Path: Prefix + "/interop/connections", Summary: "List interop connections", Tags: []string{"interop"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listInteropConnections) }, class: ClassPrincipal, right: auth.RightProvidersManage,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "previewInteropImport", Method: http.MethodPost, Path: Prefix + "/interop/imports/preview", Summary: "Preview a source import", Tags: []string{"interop"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.previewInteropImport) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: base,
		},
	}
}
