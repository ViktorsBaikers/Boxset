package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
)

// OutcomeService is the outcome-history capability. Both reads are GET:
// opening a deep link performs no action and creates no work.
type OutcomeService interface {
	ListOutcomes(ctx context.Context) ([]connections.View, error)
	GetOutcome(ctx context.Context, id int64) (connections.View, error)
}

// Outcome is one inspectable history row. It carries ids and counts
// only: no destination URL, no credential, no raw provider body.
type Outcome struct {
	ID               int64     `json:"id" minimum:"1"`
	Identity         string    `json:"identity" minLength:"1" maxLength:"128"`
	Kind             string    `json:"kind" enum:"partial,follow-up,settlement,digest,event,replacement,test"`
	State            string    `json:"state" enum:"delivered,unknown,failed"`
	DestinationID    int64     `json:"destinationId" minimum:"1"`
	DestinationName  string    `json:"destinationName,omitempty" maxLength:"128"`
	Reason           string    `json:"reason,omitempty" maxLength:"64"`
	Selected         int       `json:"selected" minimum:"0"`
	Completed        int       `json:"completed" minimum:"0"`
	Skipped          int       `json:"skipped" minimum:"0"`
	Remaining        int       `json:"remaining" minimum:"0"`
	ProblemRef       string    `json:"problemRef,omitempty" maxLength:"128"`
	ReportRef        string    `json:"reportRef,omitempty" maxLength:"128"`
	ArtifactRef      string    `json:"artifactRef,omitempty" maxLength:"128"`
	CorrelationKnown bool      `json:"correlationKnown"`
	SymptomClosed    bool      `json:"symptomClosed"`
	ReplacementAdded bool      `json:"replacementAdded,omitempty"`
	Duplicate        bool      `json:"duplicate,omitempty"`
	DeepLink         string    `json:"deepLink" minLength:"1" maxLength:"512"`
	At               time.Time `json:"at"`
}

type outcomesOutput struct {
	Body []Outcome `nullable:"false"`
}

type outcomeOutput struct {
	Body Outcome
}

type outcomeIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

func outcomeService(h *handlers) (OutcomeService, error) {
	svc, ok := h.svc.(OutcomeService)
	if !ok || svc == nil {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func outcomeProblem(err error) error {
	switch {
	case errors.Is(err, connections.ErrNotFound):
		return NewProblem(http.StatusNotFound, "outcome_not_found")
	case errors.Is(err, connections.ErrDeepLinkDenied):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, connections.ErrUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return connectionProblem(err)
}

func outcomeView(ctx context.Context, v connections.View) (Outcome, error) {
	p, _ := auth.PrincipalFrom(ctx)
	link, err := connections.ResolveDeepLink("", v, p.Rights)
	if err != nil {
		return Outcome{}, outcomeProblem(err)
	}
	id, _ := strconv.ParseInt(strings.TrimPrefix(v.Identity, "connection-attempt:"), 10, 64)
	return Outcome{
		ID: id, Identity: v.Identity, Kind: v.Kind, State: v.State,
		DestinationID: v.DestinationID, DestinationName: v.DestinationName,
		Reason:   v.Reason,
		Selected: v.Counts.Selected, Completed: v.Counts.Completed,
		Skipped: v.Counts.Skipped, Remaining: v.Counts.Remaining,
		ProblemRef: v.ProblemRef, ReportRef: v.ReportRef, ArtifactRef: v.ArtifactRef,
		CorrelationKnown: v.CorrelationKnown, SymptomClosed: v.SymptomClosed,
		ReplacementAdded: v.ReplacementAdded, Duplicate: v.Duplicate,
		DeepLink: link.Path, At: v.At,
	}, nil
}

func (h *handlers) listOutcomes(ctx context.Context, _ *struct{}) (*outcomesOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsRead); err != nil {
		return nil, err
	}
	svc, err := outcomeService(h)
	if err != nil {
		return nil, err
	}
	rows, err := svc.ListOutcomes(ctx)
	if err != nil {
		return nil, outcomeProblem(err)
	}
	out := make([]Outcome, 0, len(rows))
	for _, row := range rows {
		view, err := outcomeView(ctx, row)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return &outcomesOutput{Body: out}, nil
}

func (h *handlers) getOutcome(ctx context.Context, in *outcomeIDInput) (*outcomeOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsRead); err != nil {
		return nil, err
	}
	svc, err := outcomeService(h)
	if err != nil {
		return nil, err
	}
	row, err := svc.GetOutcome(ctx, in.ID)
	if err != nil {
		return nil, outcomeProblem(err)
	}
	view, err := outcomeView(ctx, row)
	if err != nil {
		return nil, err
	}
	return &outcomeOutput{Body: view}, nil
}

// outcomeOperations registers the two history reads. GET only: opening
// one performs no reopening, repair or replay.
func outcomeOperations(h *handlers) []operation {
	errorsFor := map[int][]string{
		http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:          {"forbidden"},
		http.StatusNotFound:           {"outcome_not_found"},
		http.StatusServiceUnavailable: {"recovering"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listOutcomes", Method: http.MethodGet, Path: Prefix + "/connections/outcomes", Summary: "List outcome history", Tags: []string{"connections"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listOutcomes) }, class: ClassPrincipal, right: auth.RightConnectionsRead,
			errors: errorsFor,
		},
		{
			op:       huma.Operation{OperationID: "getOutcome", Method: http.MethodGet, Path: Prefix + "/connections/outcomes/{id}", Summary: "Read one outcome", Tags: []string{"connections"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getOutcome) }, class: ClassPrincipal, right: auth.RightConnectionsRead,
			errors: errorsFor,
		},
	}
}
