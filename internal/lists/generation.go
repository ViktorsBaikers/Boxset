package lists

import (
	"slices"
	"strings"
	"time"
)

// Member is one canonical entry in one activated generation, with the
// provenance it arrived by. File links live on needs, never here, so a
// generation can never lose or rewrite them.
type Member struct {
	CanonicalKey string
	ExternalIDs  []string // sorted, unique: every external id seen for this member
	SourceIDs    []int64  // sorted, unique: sources contributing this member
}

// Generation is one activated complete snapshot of one source.
// Generations are immutable once appended; readers pin a number.
type Generation struct {
	SourceID      int64
	Number        int64
	At            string
	CompleteEmpty bool
	Members       []Member // canonical-key order
}

// Need is one tracked list-owned (or externally owned) requirement.
// Retirement removes a need only under the retire rules; its file links
// are preserved on the retirement record, never disposed of here.
type Need struct {
	CanonicalKey   string
	OwnerSourceIDs []int64 // OwnerExternal (0) for non-list owners
	FileLinks      []string
	ExactKeep      bool // an owner's exact keep survives any retirement
	AcceptedWork   bool // accepted work survives any retirement
}

// ReviewItem is an identity that could not be reconciled automatically:
// the same external id now resolves to a different canonical key, or to
// a tombstoned one. The item is withheld from activation and every
// existing need and file link is left untouched until resolution.
type ReviewItem struct {
	ExternalID     string
	KnownCanonical string
	SeenCanonical  string
	SourceID       int64
	Reason         string
	At             string
}

func (s *Service) activateLocked(src *source, items []rawItem, at time.Time) (genNo int64, excluded, reviews, echoes int) {
	merged := map[string]*Member{}
	for _, it := range items {
		if src.exclusions[it.CanonicalKey] || src.exclusions[it.ExternalID] {
			excluded++
			continue
		}
		if known, ok := s.identity[it.ExternalID]; ok && known != it.CanonicalKey {
			s.reviews = append(s.reviews, ReviewItem{
				ExternalID: it.ExternalID, KnownCanonical: known, SeenCanonical: it.CanonicalKey,
				SourceID: src.id, Reason: ReasonIdentityConflict, At: at.Format(time.RFC3339)})
			reviews++
			continue
		}
		if s.deleted[it.CanonicalKey] {
			s.reviews = append(s.reviews, ReviewItem{
				ExternalID: it.ExternalID, KnownCanonical: it.CanonicalKey, SeenCanonical: it.CanonicalKey,
				SourceID: src.id, Reason: ReasonIdentityDeleted, At: at.Format(time.RFC3339)})
			reviews++
			continue
		}
		if _, ok := s.identity[it.ExternalID]; !ok {
			s.identity[it.ExternalID] = it.CanonicalKey
		}
		m, ok := merged[it.CanonicalKey]
		if !ok {
			m = &Member{CanonicalKey: it.CanonicalKey}
			merged[it.CanonicalKey] = m
		}
		if !slices.Contains(m.ExternalIDs, it.ExternalID) {
			m.ExternalIDs = append(m.ExternalIDs, it.ExternalID)
		}
		if !slices.Contains(m.SourceIDs, src.id) {
			m.SourceIDs = append(m.SourceIDs, src.id)
		}
	}
	members := make([]Member, 0, len(merged))
	for _, m := range merged {
		slices.Sort(m.ExternalIDs)
		members = append(members, *m)
	}
	slices.SortFunc(members, func(a, b Member) int { return strings.Compare(a.CanonicalKey, b.CanonicalKey) })

	genNo = s.active[src.id] + 1
	s.gens[src.id] = append(s.gens[src.id], Generation{
		SourceID: src.id, Number: genNo, At: at.Format(time.RFC3339),
		CompleteEmpty: len(items) == 0, Members: members,
	})
	s.active[src.id] = genNo

	// A complete activation creates list-owned needs for its members.
	// A member whose scope was already retired is an echo: it stays in
	// the snapshot truthfully but reacquires no need.
	for _, m := range members {
		if _, gone := s.retired[m.CanonicalKey]; gone {
			echoes++
			continue
		}
		need, ok := s.needs[m.CanonicalKey]
		if !ok {
			need = &Need{CanonicalKey: m.CanonicalKey}
			s.needs[m.CanonicalKey] = need
		}
		if !slices.Contains(need.OwnerSourceIDs, src.id) {
			need.OwnerSourceIDs = append(need.OwnerSourceIDs, src.id)
			slices.Sort(need.OwnerSourceIDs)
		}
	}
	return genNo, excluded, reviews, echoes
}

// Pin returns the active generation number for one source: the reader's
// single-generation pin. It stays valid after newer generations activate.
func (s *Service) Pin(sourceID int64) (int64, error) {
	if err := s.ready(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	if _, ok := s.sources[sourceID]; !ok {
		return 0, ErrNotFound
	}
	if s.active[sourceID] == 0 {
		return 0, ErrNotFound
	}
	return s.active[sourceID], nil
}

// Generation returns one pinned generation by number. Generations are
// never deleted, so a pin keeps reading its own snapshot forever.
func (s *Service) Generation(sourceID, number int64) (Generation, error) {
	if err := s.ready(); err != nil {
		return Generation{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	if _, ok := s.sources[sourceID]; !ok {
		return Generation{}, ErrNotFound
	}
	for _, g := range s.gens[sourceID] {
		if g.Number == number {
			return cloneGeneration(g), nil
		}
	}
	return Generation{}, ErrNotFound
}

// ActiveGeneration returns the source's currently active generation.
func (s *Service) ActiveGeneration(sourceID int64) (Generation, error) {
	n, err := s.Pin(sourceID)
	if err != nil {
		return Generation{}, err
	}
	return s.Generation(sourceID, n)
}

func cloneGeneration(g Generation) Generation {
	out := g
	out.Members = make([]Member, len(g.Members))
	for i, m := range g.Members {
		out.Members[i] = Member{CanonicalKey: m.CanonicalKey,
			ExternalIDs: append([]string(nil), m.ExternalIDs...),
			SourceIDs:   append([]int64(nil), m.SourceIDs...)}
	}
	return out
}

// Needs returns every tracked need in canonical-key order.
func (s *Service) Needs() ([]Need, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Need, 0, len(s.needs))
	for _, n := range s.needs {
		out = append(out, cloneNeed(n))
	}
	slices.SortFunc(out, func(a, b Need) int { return strings.Compare(a.CanonicalKey, b.CanonicalKey) })
	return out, nil
}

func cloneNeed(n *Need) Need {
	return Need{CanonicalKey: n.CanonicalKey,
		OwnerSourceIDs: append([]int64(nil), n.OwnerSourceIDs...),
		FileLinks:      append([]string(nil), n.FileLinks...),
		ExactKeep:      n.ExactKeep, AcceptedWork: n.AcceptedWork}
}

// Need returns one tracked need by canonical key.
func (s *Service) Need(canonicalKey string) (Need, bool, error) {
	if err := s.ready(); err != nil {
		return Need{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	n, ok := s.needs[canonicalKey]
	if !ok {
		return Need{}, false, nil
	}
	return cloneNeed(n), true, nil
}

// RegisterNeed records a need owned outside a list activation (another
// source's scope, an exact keep, accepted work) so retirement can prove
// it must survive. Owners are source ids, or OwnerExternal.
func (s *Service) RegisterNeed(n Need) error {
	if err := s.ready(); err != nil {
		return err
	}
	if strings.TrimSpace(n.CanonicalKey) == "" {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	existing, ok := s.needs[n.CanonicalKey]
	if !ok {
		cp := cloneNeed(&n)
		s.needs[n.CanonicalKey] = &cp
		return nil
	}
	for _, o := range n.OwnerSourceIDs {
		if !slices.Contains(existing.OwnerSourceIDs, o) {
			existing.OwnerSourceIDs = append(existing.OwnerSourceIDs, o)
		}
	}
	slices.Sort(existing.OwnerSourceIDs)
	for _, f := range n.FileLinks {
		if !slices.Contains(existing.FileLinks, f) {
			existing.FileLinks = append(existing.FileLinks, f)
		}
	}
	existing.ExactKeep = existing.ExactKeep || n.ExactKeep
	existing.AcceptedWork = existing.AcceptedWork || n.AcceptedWork
	return nil
}

// Reviews returns every unresolved identity review in arrival order.
func (s *Service) Reviews() ([]ReviewItem, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	return append([]ReviewItem(nil), s.reviews...), nil
}

// ResolveReview accepts canonicalKey as the identity for externalID,
// clears its reviews, un-tombstones the key and keeps every existing
// need and file link under the resolved key.
func (s *Service) ResolveReview(externalID, canonicalKey string) error {
	if err := s.ready(); err != nil {
		return err
	}
	if strings.TrimSpace(externalID) == "" || strings.TrimSpace(canonicalKey) == "" {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	found := false
	kept := s.reviews[:0]
	for _, r := range s.reviews {
		if r.ExternalID == externalID {
			found = true
			continue
		}
		kept = append(kept, r)
	}
	if !found {
		return ErrNotFound
	}
	s.reviews = kept
	s.identity[externalID] = canonicalKey
	delete(s.deleted, canonicalKey)
	return nil
}

// MarkIdentityDeleted tombstones a canonical key: later snapshots that
// still carry it go to review instead of silently reactivating it.
func (s *Service) MarkIdentityDeleted(canonicalKey string) error {
	if err := s.ready(); err != nil {
		return err
	}
	if strings.TrimSpace(canonicalKey) == "" {
		return ErrInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.deleted[canonicalKey] = true
	return nil
}
