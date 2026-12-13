package requests

import (
	"context"
	"errors"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Native binding for a future compatibility client bridge
// (SLICE-016). The compatibility package and its wire contract are
// owned by boxset-m11-compat SLICE-001/002, which are not built yet:
// there is no route, schema or capture to bind, so this file carries
// no wire literal and no HTTP surface. It fixes only the native side
// of that binding: the exact canonical operations a compatibility
// handler may call, always as the guard-minted current actor, into
// the same Create/Join/DecideRequest/Get flow and its retained
// replay. A client identifier or version is never an input here, so
// it can never become actor authority; the actor is rechecked
// against current authority inside every native call.

// Compat operation words for CompatCreateInput.Operation.
const (
	CompatCreateOp = "create"
	CompatJoinOp   = "join"
)

// ErrCompatInvalid refuses a bridge call that names no exact native
// operation. There is deliberately no generic forwarder: an unknown
// operation creates nothing.
var ErrCompatInvalid = errors.New("request_compat_invalid")

// CompatCreateInput is one compatibility client's canonical create
// or join demand: the public selection, the exact scope, and the
// client replay key the native flow retains. It carries no user,
// client or version identity.
type CompatCreateInput struct {
	Operation string
	RequestID string
	Selection library.RequestSelection
	Scope     Scope
	ScopeText string
}

// CompatCreate binds one canonical demand to Create or Join by its
// exact operation word, under the caller's current actor. Replay,
// scope normalization and authority are the native flow's.
func (s *Service) CompatCreate(ctx context.Context, actor auth.Actor, in CompatCreateInput) (Detail, error) {
	native := CreateInput{RequestID: in.RequestID, Selection: in.Selection, ScopeText: in.ScopeText, Scope: in.Scope}
	switch in.Operation {
	case CompatCreateOp:
		return s.Create(ctx, actor, native)
	case CompatJoinOp:
		return s.Join(ctx, actor, native)
	default:
		return Detail{}, ErrCompatInvalid
	}
}

// CompatDecide binds one compatibility decision to the native
// DecideRequest flow under the current actor. Only the native
// decision words are accepted there; a client-reported completion
// is not a decision and can never approve or deny.
func (s *Service) CompatDecide(ctx context.Context, actor auth.Actor, in DecideInput) (Detail, error) {
	return s.DecideRequest(ctx, actor, in)
}

// CompatView is the compatibility read of one request: the native
// Detail plus the caller's own fulfillment view of the same row.
type CompatView struct {
	Detail
	Fulfillment FulfillmentView
}

// CompatGet returns the CompatView of one request to the current
// actor exactly as native Get allows. Availability in the view
// comes only from the native fulfillment read, which requires a
// verified coverage witness on an approved request; nothing a
// client reports can turn its own completion into availability.
func (s *Service) CompatGet(ctx context.Context, actor auth.Actor, id int64) (CompatView, error) {
	detail, err := s.Get(ctx, actor, id)
	if err != nil {
		return CompatView{}, err
	}
	view, err := s.FulfillmentFor(ctx, actor, id)
	if err != nil {
		return CompatView{}, err
	}
	return CompatView{Detail: detail, Fulfillment: view}, nil
}
