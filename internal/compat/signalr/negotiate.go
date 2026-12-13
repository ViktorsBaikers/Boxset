package signalr

import (
	"errors"
	"fmt"
)

// ErrNegotiateBlocked refuses a negotiate: the finite wire manifest
// carries no SignalR record at all (and every advertised version is
// unsettled, HZN-001/HZN-004), so no connection-id, transport-list
// or version DTO may be guessed to answer one.
var ErrNegotiateBlocked = errors.New("compat_signalr_negotiate_blocked")

// Negotiate is the negotiate refusal seam. It returns no body:
// serving a shape the manifest never recorded would be a guessed
// wire contract. The HTTP dispatcher calls this after authority
// (compat.StreamWireRefusal) until a manifest record settles the
// shape.
func Negotiate() ([]byte, error) {
	return nil, fmt.Errorf("no signalr manifest record settles negotiate (HZN-001/HZN-004): %w", ErrNegotiateBlocked)
}
