package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// Diagnostics problem codes the export maps domain refusals onto.
var (
	ErrDiagnosticsForbidden   = errors.New("diagnostics export forbidden")
	ErrDiagnosticsNoService   = errors.New("diagnostics service unavailable")
	ErrDiagnosticsTooLarge    = errors.New("diagnostics archive too large")
	ErrDiagnosticsIncomplete  = errors.New("diagnostics retained records incomplete")
	ErrDiagnosticsUnavailable = errors.New("diagnostics source unavailable")
)

// DiagnosticsService is the complete-archive export capability. A
// composition without it answers recovering, never an empty archive.
type DiagnosticsService interface {
	ExportDiagnostics(ctx context.Context) ([]byte, error)
}

type diagnosticsOutput struct {
	ContentType        string `header:"Content-Type"`
	ContentDisposition string `header:"Content-Disposition"`
	Body               []byte `contentType:"application/gzip"`
}

func diagnosticsProblem(err error) error {
	switch {
	case errors.Is(err, ErrDiagnosticsForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrDiagnosticsTooLarge):
		return NewProblem(http.StatusRequestEntityTooLarge, "diagnostics_too_large")
	case errors.Is(err, ErrDiagnosticsIncomplete):
		return NewProblem(http.StatusConflict, "diagnostics_incomplete")
	case errors.Is(err, ErrDiagnosticsNoService), errors.Is(err, ErrDiagnosticsUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

// exportDiagnostics assembles the whole archive through the service
// before Huma writes any header, so a refusal or a cancellation during
// assembly can never present a truncated archive as a complete one.
func (h *handlers) exportDiagnostics(ctx context.Context, _ *struct{}) (*diagnosticsOutput, error) {
	svc, ok := h.svc.(DiagnosticsService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	raw, err := svc.ExportDiagnostics(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
		}
		return nil, diagnosticsProblem(err)
	}
	if len(raw) == 0 {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return &diagnosticsOutput{
		ContentType:        "application/gzip",
		ContentDisposition: `attachment; filename="boxset-diagnostics.tar.gz"`,
		Body:               raw,
	}, nil
}

func diagnosticsOperations(h *handlers) []operation {
	exportErrors := map[int][]string{
		http.StatusBadRequest:            {"secret_in_url"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden"},
		http.StatusConflict:              {"diagnostics_incomplete"},
		http.StatusRequestEntityTooLarge: {"diagnostics_too_large"},
		http.StatusServiceUnavailable:    {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getDiagnostics", Method: http.MethodGet, Path: Prefix + "/system/diagnostics", Summary: "Export the complete fixed allowlisted redacted diagnostics archive", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.exportDiagnostics) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: exportErrors,
		},
	}
}
