package lists

import (
	"context"
	"crypto/sha256"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

// Snapshot statuses. Only complete and complete_empty ever activate.
const (
	StatusComplete      = "complete"
	StatusCompleteEmpty = "complete_empty"
	StatusPartial       = "partial"
	StatusUnavailable   = "unavailable"
	StatusAuthFailed    = "auth_failed"
	StatusMalformed     = "malformed"
)

// Reason codes recorded on every outcome (P-10).
const (
	ReasonComplete         = "snapshot_complete"
	ReasonCompleteEmpty    = "snapshot_complete_empty"
	ReasonPageFailed       = "page_failed"
	ReasonCountMismatch    = "count_mismatch"
	ReasonAuthFailed       = "auth_failed"
	ReasonUnavailable      = "unavailable"
	ReasonMalformed        = "malformed"
	ReasonInvalidItem      = "invalid_item"
	ReasonBoundExceeded    = "bound_exceeded"
	ReasonReviewWithheld   = "review_withheld"
	ReasonEchoSuppressed   = "echo_suppressed"
	ReasonRetiredOptIn     = "retired_opt_in_absence"
	ReasonIdentityConflict = "identity_conflict"
	ReasonIdentityDeleted  = "identity_deleted"
)

var (
	ErrInvalid     = errors.New("lists_invalid")
	ErrNotFound    = errors.New("lists_not_found")
	ErrUnavailable = errors.New("lists_unavailable")
)

// OwnerExternal marks a need owned outside the list subsystem (another
// source, an exact keep registered by its owner, accepted work).
const OwnerExternal int64 = 0

// Doer is the shared bounded outbound client (the connections shape).
type Doer interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

// Sealer seals one source token under its purpose (the accounts shape).
type Sealer interface {
	Seal(purpose string, plaintext []byte) ([]byte, error)
	Open(purpose string, sealed []byte) ([]byte, error)
}

type aesSealer struct{ key []byte }

// NewAESSealer returns an AES-256-GCM sealer keyed by key (32 bytes
// required at first use; a short key seals nothing and reports error).
func NewAESSealer(key []byte) Sealer { return &aesSealer{key: append([]byte(nil), key...)} }

func purposeID(purpose string) int64 {
	sum := sha256.Sum256([]byte(purpose))
	v := int64(sum[0]&0x7f)<<56 | int64(sum[1])<<48 | int64(sum[2])<<40 | int64(sum[3])<<32 |
		int64(sum[4])<<24 | int64(sum[5])<<16 | int64(sum[6])<<8 | int64(sum[7])
	if v == 0 {
		return 1
	}
	return v
}

func (s *aesSealer) Seal(purpose string, plaintext []byte) ([]byte, error) {
	nonce, ciphertext, err := secret.Seal(s.key, purposeID(purpose), 1, purpose, plaintext)
	if err != nil {
		return nil, err
	}
	return append(append([]byte(nil), nonce...), ciphertext...), nil
}

func (s *aesSealer) Open(purpose string, sealed []byte) ([]byte, error) {
	if len(sealed) < 12 {
		return nil, errors.New("lists: sealed token too short")
	}
	return secret.Open(s.key, purposeID(purpose), 1, purpose, sealed[:12], sealed[12:])
}

// ConfigureInput is one owner-configured list source. Token, when set,
// is sealed before storage and never returned.
type ConfigureInput struct {
	Kind        string
	BaseURL     string
	Ref         string // list/collection/user/feed reference within the source
	Token       string
	RetireOptIn bool     // explicit opt-in: only this may ever retire its needs
	Exclusions  []string // canonical keys or external ids never activated
}

// Source is one configured source as reported. It never carries token
// bytes: HasToken names their presence only.
type Source struct {
	ID          int64
	Kind        string
	BaseURL     string
	Ref         string
	HasToken    bool
	RetireOptIn bool
	Enabled     bool
	Exclusions  []string
}

// source is the in-memory record. sealed holds ciphertext only.
type source struct {
	id          int64
	kind        string
	baseURL     string
	ref         string
	sealed      []byte
	retireOptIn bool
	enabled     bool
	exclusions  map[string]bool
}

// Service is the snapshot/generation/retirement authority.
type Service struct {
	HTTP   Doer
	Sealer Sealer
	Now    func() time.Time

	mu       sync.Mutex
	seq      int64
	sources  map[int64]*source
	gens     map[int64][]Generation // per source, in activation order
	active   map[int64]int64        // source -> active generation number
	needs    map[string]*Need       // canonical key -> need
	retired  map[string]Retirement  // canonical key -> retirement record
	identity map[string]string      // external id -> canonical key
	deleted  map[string]bool        // tombstoned canonical keys
	reviews  []ReviewItem
	outcomes map[int64]Outcome // source -> last outcome
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) ready() error {
	if s.HTTP == nil || s.Sealer == nil {
		return ErrUnavailable
	}
	return nil
}

func purposeOf(id int64) string { return "lists.token." + strconv.FormatInt(id, 10) }

func (s *Service) sealToken(src *source, token string) error {
	if token == "" {
		src.sealed = nil
		return nil
	}
	sealed, err := s.Sealer.Seal(purposeOf(src.id), []byte(token))
	if err != nil {
		return err
	}
	src.sealed = sealed
	return nil
}

func (s *Service) tokenOf(src *source) (string, error) {
	if len(src.sealed) == 0 {
		return "", nil
	}
	b, err := s.Sealer.Open(purposeOf(src.id), src.sealed)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func originOf(rawurl string) (outbound.Origin, *url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawurl))
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return outbound.Origin{}, nil, ErrInvalid
	}
	port := 80
	switch {
	case u.Port() != "":
		n, err := strconv.Atoi(u.Port())
		if err != nil || n < 1 || n > 65535 {
			return outbound.Origin{}, nil, ErrInvalid
		}
		port = n
	case u.Scheme == "https":
		port = 443
	}
	return outbound.Origin{Scheme: u.Scheme, Host: u.Hostname(), Port: port}, u, nil
}

func validRef(ref string) bool {
	if len(ref) > 512 {
		return false
	}
	for _, r := range ref {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// Configure saves one source: validated kind/origin/ref first, then the
// sealed token. Each call creates a new source record.
func (s *Service) Configure(in ConfigureInput) (Source, error) {
	info, ok := kindByID(in.Kind)
	if !ok {
		return Source{}, ErrInvalid
	}
	_ = info
	raw := strings.TrimSpace(in.BaseURL)
	if _, _, err := originOf(raw); err != nil {
		return Source{}, err
	}
	ref := strings.TrimSpace(in.Ref)
	if !validRef(ref) || len(in.Token) > 4096 {
		return Source{}, ErrInvalid
	}
	if err := s.ready(); err != nil {
		return Source{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	s.seq++
	src := &source{id: s.seq, kind: in.Kind, baseURL: strings.TrimRight(raw, "/"), ref: ref,
		retireOptIn: in.RetireOptIn, enabled: true, exclusions: exclusionSet(in.Exclusions)}
	if err := s.sealToken(src, strings.TrimSpace(in.Token)); err != nil {
		return Source{}, err
	}
	s.sources[src.id] = src
	return s.view(src), nil
}

func (s *Service) initLocked() {
	if s.sources == nil {
		s.sources = map[int64]*source{}
		s.gens = map[int64][]Generation{}
		s.active = map[int64]int64{}
		s.needs = map[string]*Need{}
		s.retired = map[string]Retirement{}
		s.identity = map[string]string{}
		s.deleted = map[string]bool{}
		s.outcomes = map[int64]Outcome{}
	}
}

func (s *Service) view(src *source) Source {
	return Source{ID: src.id, Kind: src.kind, BaseURL: src.baseURL, Ref: src.ref,
		HasToken: len(src.sealed) > 0, RetireOptIn: src.retireOptIn, Enabled: src.enabled,
		Exclusions: sortedKeys(src.exclusions)}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// List returns every configured source in id order.
func (s *Service) List() ([]Source, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Source, 0, len(s.sources))
	for id := int64(1); id <= s.seq; id++ {
		if src, ok := s.sources[id]; ok {
			out = append(out, s.view(src))
		}
	}
	return out, nil
}

// SetEnabled fences fetching for one source. Disabling fetches nothing
// and keeps its active generation readable.
func (s *Service) SetEnabled(id int64, enabled bool) (Source, error) {
	if err := s.ready(); err != nil {
		return Source{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	src, ok := s.sources[id]
	if !ok {
		return Source{}, ErrNotFound
	}
	src.enabled = enabled
	return s.view(src), nil
}

// Record is one source as persistence will store it at ordinal 00054:
// sealed token bytes, generations, needs and retirement records.
type Record struct {
	Source      Source
	SealedToken []byte
	Generations []Generation
	Active      int64
	Needs       []Need
	Retired     []Retirement
	Identity    map[string]string
	Deleted     []string
	Reviews     []ReviewItem
	LastOutcome Outcome
	HasOutcome  bool
}

// Snapshot returns every source record in id order.
func (s *Service) Snapshot() ([]Record, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.initLocked()
	out := make([]Record, 0, len(s.sources))
	for id := int64(1); id <= s.seq; id++ {
		src, ok := s.sources[id]
		if !ok {
			continue
		}
		rec := Record{Source: s.view(src), SealedToken: append([]byte(nil), src.sealed...),
			Active: s.active[id], Identity: map[string]string{}, Deleted: sortedKeys(s.deleted)}
		for _, g := range s.gens[id] {
			rec.Generations = append(rec.Generations, cloneGeneration(g))
		}
		for ext, canon := range s.identity {
			rec.Identity[ext] = canon
		}
		for _, n := range s.needs {
			owned := false
			for _, o := range n.OwnerSourceIDs {
				if o == id {
					owned = true
				}
			}
			if owned {
				rec.Needs = append(rec.Needs, cloneNeed(n))
			}
		}
		for _, r := range s.retired {
			if r.SourceID == id {
				rec.Retired = append(rec.Retired, r)
			}
		}
		if len(out) == 0 {
			rec.Reviews = append(rec.Reviews, s.reviews...)
		}
		if o, ok := s.outcomes[id]; ok {
			rec.LastOutcome, rec.HasOutcome = o, true
		}
		out = append(out, rec)
	}
	return out, nil
}

// Restore rebuilds a service from sealed records (persistence seam).
func Restore(http Doer, sealer Sealer, now func() time.Time, records []Record) (*Service, error) {
	s := &Service{HTTP: http, Sealer: sealer, Now: now}
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.initLocked()
	for _, rec := range records {
		if rec.Source.ID <= 0 {
			continue
		}
		src := &source{id: rec.Source.ID, kind: rec.Source.Kind, baseURL: rec.Source.BaseURL,
			ref: rec.Source.Ref, sealed: append([]byte(nil), rec.SealedToken...),
			retireOptIn: rec.Source.RetireOptIn, enabled: rec.Source.Enabled,
			exclusions: exclusionSet(rec.Source.Exclusions)}
		s.sources[src.id] = src
		s.gens[src.id] = append([]Generation(nil), rec.Generations...)
		s.active[src.id] = rec.Active
		for _, n := range rec.Needs {
			cp := cloneNeed(&n)
			s.needs[cp.CanonicalKey] = &cp
		}
		for _, r := range rec.Retired {
			s.retired[r.CanonicalKey] = r
		}
		for ext, canon := range rec.Identity {
			s.identity[ext] = canon
		}
		for _, d := range rec.Deleted {
			s.deleted[d] = true
		}
		s.reviews = append(s.reviews, rec.Reviews...)
		if rec.HasOutcome {
			s.outcomes[src.id] = rec.LastOutcome
		}
		if src.id > s.seq {
			s.seq = src.id
		}
	}
	return s, nil
}
