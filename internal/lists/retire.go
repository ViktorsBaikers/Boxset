package lists

import (
	"slices"
	"strings"
	"time"
)

// Retirement is the record of one retired need. File links are carried
// over intact: retiring a need never disposes of media.
type Retirement struct {
	CanonicalKey string
	SourceID     int64
	Generation   int64
	Reason       string
	At           string
	FileLinks    []string
}

// Retirements returns every retirement in canonical-key order.
func (s *Service) Retirements() ([]Retirement, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Retirement, 0, len(s.retired))
	for _, r := range s.retired {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b Retirement) int { return strings.Compare(a.CanonicalKey, b.CanonicalKey) })
	return out, nil
}

// EvaluateRetirement runs the retirement pass for one source against
// its active generation. Refresh runs it after every activation; the
// pass itself is the authority, so it can be re-run idempotently.
func (s *Service) EvaluateRetirement(sourceID int64) ([]Retirement, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	src, ok := s.sources[sourceID]
	if !ok {
		return nil, ErrNotFound
	}
	gen := s.active[sourceID]
	if gen == 0 {
		return nil, nil
	}
	return s.retireLocked(src, gen, s.now()), nil
}

// retireLocked retires sole-owned needs absent from src's new complete
// generation AND from the complete configured set (the union of every
// configured source's active generation). It runs only under explicit
// opt-in, never touches exact keeps, accepted work, other sources'
// needs or external needs, and never infers retirement from absence in
// a partial or failed fetch (this pass only ever follows an activation).
func (s *Service) retireLocked(src *source, genNo int64, at time.Time) []Retirement {
	if !src.retireOptIn || genNo == 0 {
		return nil
	}
	present := map[string]bool{}
	for sid, gens := range s.gens {
		for _, g := range gens {
			if sid != src.id && s.active[sid] != g.Number {
				continue
			}
			if sid == src.id && g.Number != genNo {
				continue
			}
			for _, m := range g.Members {
				present[m.CanonicalKey] = true
			}
		}
	}
	var out []Retirement
	for key, need := range s.needs {
		if present[key] || need.ExactKeep || need.AcceptedWork {
			continue
		}
		if len(need.OwnerSourceIDs) != 1 || need.OwnerSourceIDs[0] != src.id {
			continue // other sources, shared ownership, external: survives
		}
		rec := Retirement{CanonicalKey: key, SourceID: src.id, Generation: genNo,
			Reason: ReasonRetiredOptIn, At: at.Format(time.RFC3339),
			FileLinks: append([]string(nil), need.FileLinks...)}
		s.retired[key] = rec
		delete(s.needs, key)
		out = append(out, rec)
	}
	slices.SortFunc(out, func(a, b Retirement) int { return strings.Compare(a.CanonicalKey, b.CanonicalKey) })
	return out
}
