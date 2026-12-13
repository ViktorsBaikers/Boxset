package api

import (
	"context"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/danielgtaylor/huma/v2"
)

// approvalOperations is the Admin manual-decision surface: one
// immutable approve/deny per private request, replayable by client
// key. The decision itself is committed by the requests service in
// its writer transaction; these handlers only carry the outcome.
func approvalOperations(h *handlers) []operation {
	return []operation{
		{
			op:       huma.Operation{OperationID: "decideRequest", Method: http.MethodPost, Path: Prefix + "/requests/{id}/decision", Summary: "Approve or deny a private request", Tags: []string{"requests"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.decideRequest) }, class: ClassPrincipal, right: auth.RightRequestsApprove,
			errors: map[int][]string{400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"}, 404: {"request_not_found"}, 409: {"request_decision_conflict", "request_limit_policy_missing", "request_limit_exceeded"}, 422: {"validation_failed"}, 503: {"draining", "recovering"}},
		},
	}
}

// DecisionBody is one Admin decision: the revision read, the word,
// the private reason (mandatory on denial), and the client key that
// makes a repeated call converge.
type DecisionBody struct {
	ExpectedRevision int64  `json:"expectedRevision" minimum:"1"`
	Decision         string `json:"decision" enum:"approved,denied"`
	Note             string `json:"note,omitempty" maxLength:"500"`
	ClientRequestID  string `json:"clientRequestId" minLength:"1" maxLength:"128"`
}

type DecideRequestInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body DecisionBody
}
type DecideRequestOutput struct{ Body Request }

func (h *handlers) decideRequest(ctx context.Context, in *DecideRequestInput) (*DecideRequestOutput, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "unauthenticated")
	}
	if !p.Has(auth.RightRequestsApprove) {
		return nil, NewProblem(403, "forbidden")
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil, NewProblem(401, "credential_invalid")
	}
	svc, err := h.requestSvc()
	if err != nil {
		return nil, err
	}
	d, err := svc.DecideRequest(ctx, actor, requests.DecideInput{
		ID: in.ID, ExpectedRevision: in.Body.ExpectedRevision,
		Decision: in.Body.Decision, Note: in.Body.Note,
		ClientRequestID: in.Body.ClientRequestID,
	})
	if err != nil {
		return nil, requestProblem(err)
	}
	return &DecideRequestOutput{Body: requestOf(d)}, nil
}
