package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/connections"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// ConnectionService is the connection registry capability. The composition
// supplies it when the connections owner is attached; a service without it
// answers recovering rather than inventing destinations.
type ConnectionService interface {
	ListConnections(ctx context.Context) ([]connections.Connection, error)
	CreateConnection(ctx context.Context, in connections.Create) (connections.Connection, error)
	UpdateConnection(ctx context.Context, id int64, patch connections.Patch) (connections.Connection, error)
	DeleteConnection(ctx context.Context, id int64) error
	TestConnection(ctx context.Context, id int64) (connections.Attempt, error)
}

// ConnectionOrigin is the validated origin a destination may be sent to.
type ConnectionOrigin struct {
	Scheme string `json:"scheme" enum:"http,https"`
	Host   string `json:"host" minLength:"1" maxLength:"253"`
	Port   int    `json:"port" minimum:"1" maximum:"65535"`
}

// ConnectionAttemptView is the latest recorded test delivery of a
// destination. Its pin field appears only when the peer presented a pin
// different from the configured one.
type ConnectionAttemptView struct {
	ID         int64     `json:"id" minimum:"1"`
	Status     string    `json:"status" enum:"delivered,refused,failed,pin_changed,outcome_unknown"`
	Reason     string    `json:"reason,omitempty" maxLength:"64"`
	StatusCode int       `json:"statusCode" minimum:"0" maximum:"599"`
	ActualPin  string    `json:"actualPin,omitempty" maxLength:"64"`
	At         time.Time `json:"at"`
}

// Connection is one configured destination as the API reports it. It never
// carries credential bytes: hasSecret names their presence only, and the
// URL is rendered through the shared redactor.
type Connection struct {
	ID            int64                  `json:"id" minimum:"1"`
	Kind          string                 `json:"kind" enum:"webhook"`
	Name          string                 `json:"name" minLength:"1" maxLength:"128"`
	URL           string                 `json:"url" minLength:"1" maxLength:"2048"`
	Private       bool                   `json:"private"`
	Enabled       bool                   `json:"enabled"`
	Revision      int64                  `json:"revision" minimum:"1"`
	HasSecret     bool                   `json:"credentialSet"`
	PinConfigured bool                   `json:"pinConfigured"`
	Origin        ConnectionOrigin       `json:"origin"`
	LastTest      *ConnectionAttemptView `json:"lastTest,omitempty"`
}

// ConnectionCreate is one new destination proposal. The secret is write-only:
// it is sealed at rest and never returned.
type ConnectionCreate struct {
	Name    string `json:"name" minLength:"1" maxLength:"128"`
	URL     string `json:"url" minLength:"1" maxLength:"2048"`
	Private bool   `json:"private"`
	Enabled *bool  `json:"enabled,omitempty"`
	Pin     string `json:"pin,omitempty" maxLength:"64"`
	Secret  string `json:"secret,omitempty" maxLength:"512"`
}

// ConnectionPatch edits one destination at an expected revision. An absent
// secret keeps the stored credential; an empty secret clears it.
type ConnectionPatch struct {
	ExpectedRevision int64   `json:"expectedRevision" minimum:"1"`
	Name             *string `json:"name,omitempty" maxLength:"128"`
	URL              *string `json:"url,omitempty" maxLength:"2048"`
	Private          *bool   `json:"private,omitempty"`
	Enabled          *bool   `json:"enabled,omitempty"`
	Pin              *string `json:"pin,omitempty" maxLength:"64"`
	Secret           *string `json:"secret,omitempty" maxLength:"512"`
}

// ConnectionTest is one settled test delivery.
type ConnectionTest struct {
	AttemptID    int64     `json:"attemptId" minimum:"1"`
	ConnectionID int64     `json:"connectionId" minimum:"1"`
	Status       string    `json:"status" enum:"delivered,refused,failed,pin_changed,outcome_unknown"`
	Reason       string    `json:"reason,omitempty" maxLength:"64"`
	StatusCode   int       `json:"statusCode" minimum:"0" maximum:"599"`
	ActualPin    string    `json:"actualPin,omitempty" maxLength:"64"`
	At           time.Time `json:"at"`
}

// EventConnections is one committed registry change: the connection it
// names (zero for a deletion with no surviving row) and what changed. It
// carries ids only, never a URL, a name or a credential.
type EventConnections struct {
	ConnectionID int64  `json:"connectionId" minimum:"0"`
	Change       string `json:"change" enum:"created,updated,deleted,tested"`
}

type connectionsOutput struct {
	Body []Connection `nullable:"false"`
}

type connectionOutput struct {
	Body Connection
}

type connectionTestOutput struct {
	Body ConnectionTest
}

type createConnectionInput struct {
	Body ConnectionCreate
}

type connectionIDInput struct {
	ID int64 `path:"id" minimum:"1"`
}

type patchConnectionInput struct {
	ID   int64 `path:"id" minimum:"1"`
	Body ConnectionPatch
}

func connectionService(h *handlers) (ConnectionService, error) {
	svc, ok := h.svc.(ConnectionService)
	if !ok || svc == nil {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func connectionRight(ctx context.Context, right string) error {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(right) {
		return NewProblem(http.StatusForbidden, "forbidden")
	}
	return nil
}

func (h *handlers) listConnections(ctx context.Context, _ *struct{}) (*connectionsOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsRead); err != nil {
		return nil, err
	}
	svc, err := connectionService(h)
	if err != nil {
		return nil, err
	}
	rows, err := svc.ListConnections(ctx)
	if err != nil {
		return nil, connectionProblem(err)
	}
	out := make([]Connection, 0, len(rows))
	for _, row := range rows {
		out = append(out, connectionView(row))
	}
	return &connectionsOutput{Body: out}, nil
}

func (h *handlers) createConnection(ctx context.Context, in *createConnectionInput) (*connectionOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsWrite); err != nil {
		return nil, err
	}
	svc, err := connectionService(h)
	if err != nil {
		return nil, err
	}
	enabled := true
	if in.Body.Enabled != nil {
		enabled = *in.Body.Enabled
	}
	created, err := svc.CreateConnection(ctx, connections.Create{
		Name: in.Body.Name, URL: in.Body.URL, Private: in.Body.Private,
		Enabled: enabled, Pin: in.Body.Pin, Secret: in.Body.Secret,
	})
	if err != nil {
		return nil, connectionProblem(err)
	}
	return &connectionOutput{Body: connectionView(created)}, nil
}

func (h *handlers) patchConnection(ctx context.Context, in *patchConnectionInput) (*connectionOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsWrite); err != nil {
		return nil, err
	}
	svc, err := connectionService(h)
	if err != nil {
		return nil, err
	}
	updated, err := svc.UpdateConnection(ctx, in.ID, connections.Patch{
		ExpectedRevision: in.Body.ExpectedRevision,
		Name:             in.Body.Name, URL: in.Body.URL, Private: in.Body.Private,
		Enabled: in.Body.Enabled, Pin: in.Body.Pin, Secret: in.Body.Secret,
	})
	if err != nil {
		return nil, connectionProblem(err)
	}
	return &connectionOutput{Body: connectionView(updated)}, nil
}

func (h *handlers) deleteConnection(ctx context.Context, in *connectionIDInput) (*struct{}, error) {
	if err := connectionRight(ctx, auth.RightConnectionsWrite); err != nil {
		return nil, err
	}
	svc, err := connectionService(h)
	if err != nil {
		return nil, err
	}
	if err := svc.DeleteConnection(ctx, in.ID); err != nil {
		return nil, connectionProblem(err)
	}
	return nil, nil
}

func (h *handlers) testConnection(ctx context.Context, in *connectionIDInput) (*connectionTestOutput, error) {
	if err := connectionRight(ctx, auth.RightConnectionsWrite); err != nil {
		return nil, err
	}
	svc, err := connectionService(h)
	if err != nil {
		return nil, err
	}
	attempt, err := svc.TestConnection(ctx, in.ID)
	if err != nil {
		var pinChanged *connections.PinChanged
		if errors.As(err, &pinChanged) {
			problem := NewProblem(http.StatusBadGateway, "certificate_pin_changed")
			problem.Detail = "The destination presented a different certificate pin. Save the presented pin to re-pin it deliberately."
			problem.Params = ProblemParams{"actualPin": pinChanged.Actual}
			return nil, problem
		}
		var refused *connections.DeliveryRefused
		if errors.As(err, &refused) {
			if refused.Reason == "outcome_unknown" {
				return nil, NewProblem(http.StatusBadGateway, "outcome_unknown")
			}
			if refused.Reason == "delivery_failed" || refused.Reason == "connection_disabled" {
				if refused.Reason == "connection_disabled" {
					return nil, NewProblem(http.StatusUnprocessableEntity, "connection_disabled")
				}
				return nil, NewProblem(http.StatusBadGateway, "delivery_failed")
			}
			return nil, NewProblem(http.StatusUnprocessableEntity, refused.Reason)
		}
		return nil, connectionProblem(err)
	}
	return &connectionTestOutput{Body: ConnectionTest{
		AttemptID: attempt.ID, ConnectionID: in.ID, Status: attempt.Status,
		Reason: attempt.Reason, StatusCode: attempt.StatusCode,
		ActualPin: attempt.ActualPin, At: attempt.At,
	}}, nil
}

func connectionView(row connections.Connection) Connection {
	display := row.URL
	if parsed, err := url.Parse(row.URL); err == nil {
		display = redact.URL(parsed)
	}
	view := Connection{
		ID: row.ID, Kind: row.Kind, Name: row.Name, URL: display,
		Private: row.Private, Enabled: row.Enabled, Revision: row.Revision,
		HasSecret: row.HasSecret, PinConfigured: row.Pin != "",
		Origin: ConnectionOrigin{Scheme: row.Origin.Scheme, Host: row.Origin.Host, Port: row.Origin.Port},
	}
	if row.LastTest != nil {
		view.LastTest = &ConnectionAttemptView{
			ID: row.LastTest.ID, Status: row.LastTest.Status, Reason: row.LastTest.Reason,
			StatusCode: row.LastTest.StatusCode, ActualPin: row.LastTest.ActualPin, At: row.LastTest.At,
		}
	}
	return view
}

// connectionProblem is the one registry error translation.
func connectionProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, connections.ErrNotFound):
		return NewProblem(http.StatusNotFound, "connection_not_found")
	case errors.Is(err, connections.ErrRevisionConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, connections.ErrInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "connection_invalid")
	case errors.Is(err, connections.ErrUnavailable):
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if reason, ok := connections.IsRefusal(err); ok {
		return NewProblem(http.StatusUnprocessableEntity, reason)
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

var connectionTargetCodes = []string{
	connections.ReasonInvalid, connections.ReasonSchemeRefused, connections.ReasonUserinfo,
	connections.ReasonHostRefused, connections.ReasonHostForbidden, connections.ReasonPinInvalid,
	connections.ReasonMetadataHost, "connection_invalid", "validation_failed",
}

// Register the connection operations in the shared operation table.
func connectionsOperations(h *handlers) []operation {
	base := map[int][]string{
		http.StatusBadRequest:            {"body_invalid", "secret_in_url"},
		http.StatusUnauthorized:          {"unauthenticated", "credential_invalid"},
		http.StatusForbidden:             {"forbidden", "cross_origin_denied"},
		http.StatusRequestEntityTooLarge: {"body_too_large"},
		http.StatusUnprocessableEntity:   connectionTargetCodes,
		http.StatusServiceUnavailable:    {"recovering", "draining"},
	}
	withNotFound := func(extra map[int][]string) map[int][]string {
		out := operationErrors(base, extra)
		out[http.StatusNotFound] = []string{"connection_not_found"}
		out[http.StatusConflict] = []string{"revision_conflict"}
		return out
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "listConnections", Method: http.MethodGet, Path: Prefix + "/connections", Summary: "List connections", Tags: []string{"connections"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listConnections) }, class: ClassPrincipal, right: auth.RightConnectionsRead,
			errors: map[int][]string{
				http.StatusBadRequest:         {"secret_in_url"},
				http.StatusUnauthorized:       {"unauthenticated", "credential_invalid"},
				http.StatusForbidden:          {"forbidden"},
				http.StatusServiceUnavailable: {"recovering"},
			},
		},
		{
			op:       huma.Operation{OperationID: "createConnection", Method: http.MethodPost, Path: Prefix + "/connections", Summary: "Create a connection", Tags: []string{"connections"}, DefaultStatus: http.StatusCreated, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.createConnection) }, class: ClassPrincipal, right: auth.RightConnectionsWrite,
			errors: base,
		},
		{
			op:       huma.Operation{OperationID: "updateConnection", Method: http.MethodPatch, Path: Prefix + "/connections/{id}", Summary: "Edit a connection", Tags: []string{"connections"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchConnection) }, class: ClassPrincipal, right: auth.RightConnectionsWrite,
			errors: withNotFound(nil),
		},
		{
			op:       huma.Operation{OperationID: "deleteConnection", Method: http.MethodDelete, Path: Prefix + "/connections/{id}", Summary: "Delete a connection", Tags: []string{"connections"}, DefaultStatus: http.StatusNoContent},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.deleteConnection) }, class: ClassPrincipal, right: auth.RightConnectionsWrite,
			errors: withNotFound(nil),
		},
		{
			op:       huma.Operation{OperationID: "testConnection", Method: http.MethodPost, Path: Prefix + "/connections/{id}/test", Summary: "Test-deliver to a connection", Tags: []string{"connections"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.testConnection) }, class: ClassPrincipal, right: auth.RightConnectionsWrite,
			errors: operationErrors(withNotFound(nil), map[int][]string{
				http.StatusUnprocessableEntity: {"dial_denied", "redirect_denied", "host_forbidden", "rejected", "auth_failed", "connection_disabled"},
				http.StatusBadGateway:          {"certificate_pin_changed", "outcome_unknown", "delivery_failed"},
			}),
		},
	}
}
