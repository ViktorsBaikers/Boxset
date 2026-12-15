package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// LogProblem codes the log read maps domain refusals onto.
var (
	ErrLogForbidden = errors.New("log read forbidden")
	ErrLogNoService = errors.New("log service unavailable")
	ErrLogInvalid   = errors.New("log filter invalid")
)

// LogEntry is one retained safe record: sequenced in its handler boot,
// already redacted at retention, scalars only. It is also the live tail's
// frame payload, so a snapshot and a tail frame decode identically.
type LogEntry struct {
	Seq     int64             `json:"seq" minimum:"1" doc:"Sequence within the retaining handler's boot."`
	Time    time.Time         `json:"time" format:"date-time" doc:"When the record was logged, UTC."`
	Level   string            `json:"level" enum:"debug,info,warn,error"`
	Message string            `json:"message" maxLength:"1024"`
	Attrs   map[string]string `json:"attrs,omitempty" maxProps:"16"`
}

// LogPage is one bounded filtered read of the retained records. Boot names
// the retaining start, Watermark is its last appended sequence, and Gap
// reports a retained record that could not be projected truthfully.
type LogPage struct {
	Boot      string     `json:"boot" pattern:"^[0-9a-f]{1,64}$" doc:"Identity of the start that retained these records."`
	Watermark int64      `json:"watermark" minimum:"0" doc:"Last appended sequence at the read."`
	Gap       bool       `json:"gap" doc:"A retained record could not be projected; the page is partial."`
	Entries   []LogEntry `json:"entries"`
}

// LogFilter is the server-side page filter. Authority never travels in it.
type LogFilter struct {
	MinLevel string
	Query    string
	Limit    int
}

// LogService is the retained-log read capability. A composition without it
// answers recovering, never a fabricated empty page.
type LogService interface {
	ReadLogs(ctx context.Context, filter LogFilter) (LogPage, error)
}

type logReadInput struct {
	Level string `query:"level" enum:"debug,info,warn,error" doc:"Minimum level; all levels when omitted."`
	Query string `query:"q" maxLength:"128" doc:"Case-insensitive text matched against the message and attribute values."`
	Limit int    `query:"limit" minimum:"1" maximum:"256" doc:"Latest entries to return; 100 when omitted."`
}
type logReadOutput struct {
	Body LogPage
}

func logProblem(err error) error {
	switch {
	case errors.Is(err, ErrLogForbidden), errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, ErrLogInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, ErrLogNoService):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	default:
		return NewProblem(http.StatusInternalServerError, "internal_error")
	}
}

func (h *handlers) readLogs(ctx context.Context, in *logReadInput) (*logReadOutput, error) {
	svc, ok := h.svc.(LogService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	limit := in.Limit
	if limit == 0 {
		limit = 100
	}
	page, err := svc.ReadLogs(ctx, LogFilter{MinLevel: in.Level, Query: in.Query, Limit: limit})
	if err != nil {
		return nil, logProblem(err)
	}
	if page.Entries == nil {
		page.Entries = []LogEntry{}
	}
	return &logReadOutput{Body: page}, nil
}

func logOperations(h *handlers) []operation {
	readErrors := map[int][]string{
		http.StatusBadRequest:          {"secret_in_url"},
		http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:           {"forbidden"},
		http.StatusUnprocessableEntity: {"validation_failed"},
		http.StatusServiceUnavailable:  {"draining", "recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getLogs", Method: http.MethodGet, Path: Prefix + "/system/logs", Summary: "Read one bounded page of retained safe log records", Tags: []string{"system"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.readLogs) }, class: ClassPrincipal, right: auth.RightStatusRead,
			errors: readErrors,
		},
	}
}
