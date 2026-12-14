package lists

import "strings"

// exclusionSet normalizes an explicit exclusion scope: canonical keys
// and external ids, trimmed, de-duplicated, sorted.
func exclusionSet(keys []string) map[string]bool {
	out := map[string]bool{}
	for _, k := range keys {
		if k = strings.TrimSpace(k); k != "" {
			out[k] = true
		}
	}
	return out
}

// SetExclusions replaces one source's explicit exclusion scope. Excluded
// items never activate and never create needs; they are counted on the
// outcome that fetched them.
func (s *Service) SetExclusions(sourceID int64, keys []string) (Source, error) {
	if err := s.ready(); err != nil {
		return Source{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	src, ok := s.sources[sourceID]
	if !ok {
		return Source{}, ErrNotFound
	}
	src.exclusions = exclusionSet(keys)
	return s.view(src), nil
}
