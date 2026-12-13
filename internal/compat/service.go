package compat

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Service is the compatibility composition root: the validated finite
// manifest, its exact route registry and the stable wire-ID allocator.
// Later slices append fields and handlers here; nothing renames.
type Service struct {
	records []Record
	routes  []Route
	reasons []Reason
	streams *StreamRegistry
}

// NewService loads and validates the embedded manifest, route join
// and reason registry. A malformed manifest refuses construction.
func NewService() (*Service, error) {
	records, err := Manifest()
	if err != nil {
		return nil, err
	}
	reasons, err := Reasons()
	if err != nil {
		return nil, err
	}
	return &Service{records: records, routes: Routes(records), reasons: reasons, streams: NewStreamRegistry(nil)}, nil
}

// Records returns the finite manifest records.
func (s *Service) Records() []Record { return s.records }

// Routes returns the exact route registry joined from the records.
func (s *Service) Routes() []Route { return s.routes }

// Reasons returns the finite reason registry.
func (s *Service) Reasons() []Reason { return s.reasons }

// Streams returns the service-level live-media stream registry.
// Its check is nil: the guard rechecks authority at admission and
// the registry enforces revoke/drain from that point.
func (s *Service) Streams() *StreamRegistry { return s.streams }

// Resolve returns every record matching the exact method+path.
func (s *Service) Resolve(method, path string) []Record {
	return Resolve(s.records, method, path)
}

// QuerySecretAllowed reports whether an exact resolved record permits
// a credential in the query (its transport allowance). Classification
// by exact route/method happens before the native query-secret
// refusal; unknown paths never qualify.
func (s *Service) QuerySecretAllowed(method, path string) bool {
	for _, rec := range s.ResolveRequest(method, path) {
		if rec.QuerySecret {
			return true
		}
	}
	return false
}

// ErrWireBlocked refuses dispatch of a record whose advertised
// version is not settled (HZN-001). It is fail-closed: no DTO, status
// or version is guessed to serve the request.
var ErrWireBlocked = errors.New("compat_wire_blocked")

// Wire kinds the stable allocator may mint. A kind outside this set
// is a programming error, never a guessed mapping.
var wireKinds = map[string]bool{
	"title": true, "slot": true, "episode": true, "file": true,
	"indexer": true, "profile": true, "command": true, "operation": true,
}

// AllocateWireID returns the stable wire ID for one canonical
// identity, minting it exactly once. Rebuilds, restores and replays
// reuse the mapping; row order is never an identity.
func AllocateWireID(ctx context.Context, q *db.Queries, kind string, canonicalID int64) (int64, error) {
	if !wireKinds[kind] {
		return 0, fmt.Errorf("compat wire kind %q: %w", kind, ErrWireBlocked)
	}
	if canonicalID <= 0 {
		return 0, fmt.Errorf("compat canonical id %d: %w", canonicalID, ErrWireBlocked)
	}
	if _, err := q.InsertCompatID(ctx, db.InsertCompatIDParams{
		Kind: kind, CanonicalID: canonicalID, CreatedAt: time.Now().Unix(),
	}); err != nil {
		return 0, err
	}
	id, err := q.GetCompatWireID(ctx, kind, canonicalID)
	if err != nil {
		return 0, fmt.Errorf("compat wire id lookup %s/%d: %w", kind, canonicalID, err)
	}
	return id, nil
}
