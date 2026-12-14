// Package mediaserver refreshes Plex, Jellyfin and Emby catalogues for
// mapped library paths and records what the server actually observed
// back. Three facts stay separate, always: a refresh was requested, the
// server acknowledged it, and a timestamped catalogue observation later
// proved the item/file association. An acknowledgement alone, and a
// filename alone, never prove presence; delayed or unsupported
// observations stay unknown. Playback and watch state are never read or
// inferred.
//
// Persistence is blocked on the next migration ordinal (00054): the
// service holds sealed records in memory and Snapshot/Restore moves
// only sealed token bytes plus the last-known inventory, so durable
// custody lands behind the same seam without a lifecycle rewrite.
// Tokens are sealed at rest and never appear in a view, an outcome, an
// error, or a log string this package builds.
package mediaserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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

// Provider kinds.
const (
	KindPlex     = "plex"
	KindJellyfin = "jellyfin"
	KindEmby     = "emby"
)

// Outcome statuses. Acknowledged is not observed: only StatusObserved
// carries catalogue proof, and only with a provider timestamp.
const (
	StatusObserved               = "observed"
	StatusAcknowledgedUnobserved = "acknowledged_unobserved"
	StatusDelayed                = "delayed"
	StatusUnsupported            = "unsupported"
	StatusUnknown                = "unknown"
	StatusRefused                = "refused"
)

// Reason codes recorded on every outcome (P-10).
const (
	ReasonCatalogueObserved    = "catalogue_observed"
	ReasonAckOnlyUnobserved    = "ack_only_unobserved"
	ReasonCatalogueDelayed     = "catalogue_delayed"
	ReasonObservationUnsupport = "observation_unsupported"
	ReasonPathInvisible        = "path_invisible"
	ReasonOutage               = "outage"
	ReasonLostAck              = "lost_ack"
	ReasonDisabled             = "disabled"
	ReasonPinChanged           = "pin_changed"
	ReasonProviderRejected     = "provider_rejected"
	ReasonInvalidTarget        = "invalid_target"
)

var (
	ErrInvalid     = errors.New("mediaserver_invalid")
	ErrNotFound    = errors.New("mediaserver_not_found")
	ErrUnavailable = errors.New("mediaserver_unavailable")
)

// Doer is the shared bounded outbound client (the connections shape).
type Doer interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

// Sealer seals one server token under its purpose (the accounts shape).
type Sealer interface {
	Seal(purpose string, plaintext []byte) ([]byte, error)
	Open(purpose string, sealed []byte) ([]byte, error)
}

type aesSealer struct{ key []byte }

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
		return nil, errors.New("mediaserver: sealed token too short")
	}
	return secret.Open(s.key, purposeID(purpose), 1, purpose, sealed[:12], sealed[12:])
}

// Provider is one server's real refresh/observe contract.
type Provider struct {
	ID    string
	Label string
}

func Providers() []Provider {
	return []Provider{{KindPlex, "Plex"}, {KindJellyfin, "Jellyfin"}, {KindEmby, "Emby"}}
}

func providerByID(id string) (Provider, bool) {
	for _, p := range Providers() {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

// ConfigureInput is one owner-configured media server. Token is sealed
// before it is stored and never returned.
type ConfigureInput struct {
	Kind      string
	BaseURL   string
	Token     string
	LibraryID string // Plex section id; Jellyfin/Emby parent library id
	Pin       string // lowercase hex SHA-256 SPKI pin, or empty
}

// Server is one configured server as reported. It never carries token
// bytes: HasToken names their presence only.
type Server struct {
	ID        int64
	Kind      string
	BaseURL   string
	LibraryID string
	HasToken  bool
	PinSet    bool
	Enabled   bool
}

// RefreshRequest asks for one targeted refresh of one mapped path for
// one canonical library identity. MappedPath is the path as the media
// server sees it; PathVisible is the caller's own visibility fact for
// that path (an invisible path is never refreshed and never proved).
type RefreshRequest struct {
	ServerID     int64
	CanonicalKey string
	MappedPath   string
	PathVisible  bool
}

// Observation is one timestamped catalogue fact: the server's stable
// item, the exact file it associates with that item, its grouping and
// label, and the provider's own timestamp. No playback fact exists here.
type Observation struct {
	ServerID          int64     `json:"serverId"`
	CanonicalKey      string    `json:"canonicalKey"`
	ProviderItemID    string    `json:"providerItemId"`
	FilePath          string    `json:"filePath"`
	GroupKey          string    `json:"groupKey,omitempty"`
	Label             string    `json:"label,omitempty"`
	ProviderUpdatedAt time.Time `json:"providerUpdatedAt"`
	RequestedAt       time.Time `json:"requestedAt"`
	ObservedAt        time.Time `json:"observedAt"`
}

// Outcome is the recorded result of one refresh attempt. Requested,
// acknowledged and observed are separate timestamps; an outcome is
// Observed only when a catalogue observation at or after the request
// proved the association.
type Outcome struct {
	ServerID       int64        `json:"serverId"`
	Kind           string       `json:"kind"`
	CanonicalKey   string       `json:"canonicalKey"`
	MappedPath     string       `json:"mappedPath"`
	Status         string       `json:"status"`
	Reason         string       `json:"reason"`
	RequestedAt    time.Time    `json:"requestedAt"`
	AcknowledgedAt *time.Time   `json:"acknowledgedAt,omitempty"`
	ObservedAt     *time.Time   `json:"observedAt,omitempty"`
	Observation    *Observation `json:"observation,omitempty"`
}

// server is the in-memory record. Sealed holds ciphertext only.
type server struct {
	id        int64
	kind      string
	baseURL   string
	libraryID string
	pin       string
	enabled   bool
	sealed    []byte
	inventory map[string]Observation
	outcomes  map[string]Outcome
}

// Service is the targeted-refresh authority over the three providers.
type Service struct {
	HTTP   Doer
	Sealer Sealer
	Now    func() time.Time

	mu      sync.Mutex
	servers map[int64]*server
	seq     int64
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *Service) ready() error {
	if s.HTTP == nil || s.Sealer == nil {
		return ErrUnavailable
	}
	return nil
}

func purposeOf(id int64) string { return "mediaserver.token." + strconv.FormatInt(id, 10) }

func (s *Service) sealToken(srv *server, token string) error {
	sealed, err := s.Sealer.Seal(purposeOf(srv.id), []byte(token))
	if err != nil {
		return err
	}
	srv.sealed = sealed
	return nil
}

func (s *Service) tokenOf(srv *server) (string, error) {
	plain, err := s.Sealer.Open(purposeOf(srv.id), srv.sealed)
	if err != nil {
		return "", err
	}
	return string(plain), nil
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

// Configure saves one media server: validated origin and pin first,
// then the sealed token. Reconfiguring an id replaces it wholesale and
// clears its inventory, so a token or library change can never inherit
// another server's observations.
func (s *Service) Configure(in ConfigureInput) (Server, error) {
	if _, ok := providerByID(in.Kind); !ok {
		return Server{}, ErrInvalid
	}
	raw := strings.TrimSpace(in.BaseURL)
	if _, _, err := originOf(raw); err != nil {
		return Server{}, err
	}
	token := strings.TrimSpace(in.Token)
	libraryID := strings.TrimSpace(in.LibraryID)
	if token == "" || len(token) > 1024 || libraryID == "" || len(libraryID) > 256 {
		return Server{}, ErrInvalid
	}
	pin := strings.ToLower(strings.TrimSpace(in.Pin))
	if pin != "" {
		if b, err := hex.DecodeString(pin); err != nil || len(b) != 32 {
			return Server{}, ErrInvalid
		}
	}
	if err := s.ready(); err != nil {
		return Server{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.servers == nil {
		s.servers = map[int64]*server{}
	}
	s.seq++
	srv := &server{id: s.seq, kind: in.Kind, baseURL: strings.TrimRight(raw, "/"), libraryID: libraryID,
		pin: pin, enabled: true, inventory: map[string]Observation{}, outcomes: map[string]Outcome{}}
	if err := s.sealToken(srv, token); err != nil {
		return Server{}, err
	}
	s.servers[srv.id] = srv
	return s.view(srv), nil
}

func (s *Service) view(srv *server) Server {
	return Server{ID: srv.id, Kind: srv.kind, BaseURL: srv.baseURL, LibraryID: srv.libraryID,
		HasToken: len(srv.sealed) > 0, PinSet: srv.pin != "", Enabled: srv.enabled}
}

// List returns every configured server in id order.
func (s *Service) List() ([]Server, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Server, 0, len(s.servers))
	for id := int64(1); id <= s.seq; id++ {
		if srv, ok := s.servers[id]; ok {
			out = append(out, s.view(srv))
		}
	}
	return out, nil
}

// SetEnabled fences refresh for one server. Disabling sends nothing and
// keeps its inventory; re-enabling never replays an outcome.
func (s *Service) SetEnabled(id int64, enabled bool) (Server, error) {
	if err := s.ready(); err != nil {
		return Server{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.servers[id]
	if !ok {
		return Server{}, ErrNotFound
	}
	srv.enabled = enabled
	return s.view(srv), nil
}

// Inventory returns the last-known observed catalogue for one server in
// canonical-key order. An outage never clears it; only a fresh
// observation for the same canonical identity replaces its entry.
func (s *Service) Inventory(serverID int64) ([]Observation, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.servers[serverID]
	if !ok {
		return nil, ErrNotFound
	}
	out := make([]Observation, 0, len(srv.inventory))
	for _, o := range srv.inventory {
		out = append(out, o)
	}
	slices.SortFunc(out, func(a, b Observation) int {
		if a.CanonicalKey < b.CanonicalKey {
			return -1
		}
		if a.CanonicalKey > b.CanonicalKey {
			return 1
		}
		return 0
	})
	return out, nil
}

// LastOutcome returns the recorded outcome for one canonical identity.
func (s *Service) LastOutcome(serverID int64, canonicalKey string) (Outcome, bool, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	srv, ok := s.servers[serverID]
	if !ok {
		return Outcome{}, false, ErrNotFound
	}
	out, ok := srv.outcomes[canonicalKey]
	return out, ok, nil
}

func cloneTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := *t
	return &v
}

func (s *Service) record(srv *server, out Outcome) Outcome {
	now := s.now()
	if out.RequestedAt.IsZero() {
		out.RequestedAt = now
	}
	out.ServerID = srv.id
	out.Kind = srv.kind
	srv.outcomes[out.CanonicalKey] = out
	return out
}

func validMappedPath(p string) bool {
	p = strings.TrimSpace(p)
	return p != "" && len(p) <= 4096 && strings.HasPrefix(p, "/")
}

// Refresh runs one targeted refresh and then one catalogue observation.
// It never imports or grabs anything: its only wire calls go to the one
// configured media server, for the one mapped path or library.
// A lost acknowledgement is reconciled, not blindly resent: when the
// last outcome for this identity is a lost-ack unknown, Refresh first
// re-observes and resends only if the catalogue still does not prove
// the item. Handled states return the outcome with a nil error; only
// validation and custody failures are errors.
func (s *Service) Refresh(ctx context.Context, req RefreshRequest) (Outcome, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, err
	}
	key := strings.TrimSpace(req.CanonicalKey)
	path := strings.TrimSpace(req.MappedPath)
	if key == "" || len(key) > 512 || !validMappedPath(path) {
		return Outcome{}, ErrInvalid
	}
	s.mu.Lock()
	srv, ok := s.servers[req.ServerID]
	s.mu.Unlock()
	if !ok {
		return Outcome{}, ErrNotFound
	}
	if !req.PathVisible {
		s.mu.Lock()
		out := s.record(srv, Outcome{CanonicalKey: key, MappedPath: path,
			Status: StatusUnknown, Reason: ReasonPathInvisible})
		s.mu.Unlock()
		return out, nil
	}
	s.mu.Lock()
	disabled := !srv.enabled
	prev, hasPrev := srv.outcomes[key]
	s.mu.Unlock()
	if disabled {
		s.mu.Lock()
		out := s.record(srv, Outcome{CanonicalKey: key, MappedPath: path,
			Status: StatusRefused, Reason: ReasonDisabled})
		s.mu.Unlock()
		return out, nil
	}
	requestedAt := s.now()
	if hasPrev && prev.Reason == ReasonLostAck && prev.MappedPath == path {
		// Reconcile before any resend: the mutation may have landed.
		if out, done, err := s.observeLocked(ctx, srv, key, path, prev.RequestedAt, prev.AcknowledgedAt); done {
			_ = out
			if err != nil {
				return out, err
			}
			if out.Status == StatusObserved {
				s.mu.Lock()
				rec := s.record(srv, out)
				s.mu.Unlock()
				return rec, nil
			}
		}
	}
	out := Outcome{CanonicalKey: key, MappedPath: path, RequestedAt: requestedAt}
	if _, reason := s.callRefresh(ctx, srv, path); reason != "" {
		out.Status, out.Reason = statusForReason(reason), reason
		s.mu.Lock()
		rec := s.record(srv, out)
		s.mu.Unlock()
		return rec, nil
	}
	ackAt := s.now()
	out.AcknowledgedAt = &ackAt
	observed, done, err := s.observeLocked(ctx, srv, key, path, requestedAt, &ackAt)
	if err != nil {
		return Outcome{}, err
	}
	_ = done
	if observed.AcknowledgedAt == nil {
		observed.AcknowledgedAt = &ackAt
	}
	s.mu.Lock()
	rec := s.record(srv, observed)
	s.mu.Unlock()
	return rec, nil
}

// Reobserve re-reads the catalogue for the last requested identity
// without sending any further refresh. It is the delayed-catalogue
// path: a later observation can prove what the acknowledgement could not.
func (s *Service) Reobserve(ctx context.Context, serverID int64, canonicalKey string) (Outcome, error) {
	if err := s.ready(); err != nil {
		return Outcome{}, err
	}
	key := strings.TrimSpace(canonicalKey)
	if key == "" {
		return Outcome{}, ErrInvalid
	}
	s.mu.Lock()
	srv, ok := s.servers[serverID]
	prev, hasPrev := srv.outcomes[key]
	s.mu.Unlock()
	if !ok {
		return Outcome{}, ErrNotFound
	}
	if !hasPrev {
		return Outcome{}, ErrNotFound
	}
	out, _, err := s.observeLocked(ctx, srv, key, prev.MappedPath, prev.RequestedAt, prev.AcknowledgedAt)
	if err != nil {
		return Outcome{}, err
	}
	s.mu.Lock()
	rec := s.record(srv, out)
	s.mu.Unlock()
	return rec, nil
}

func statusForReason(reason string) string {
	switch reason {
	case ReasonPinChanged, ReasonDisabled, ReasonInvalidTarget:
		return StatusRefused
	default:
		return StatusUnknown
	}
}

// callRefresh sends the one targeted refresh. reason is empty only on a
// 2xx acknowledgement; a lost ack is reported, never retried here.
func (s *Service) callRefresh(ctx context.Context, srv *server, mappedPath string) (bool, string) {
	token, err := s.tokenOf(srv)
	if err != nil {
		return false, ReasonOutage
	}
	cred := &outbound.Credential{Value: func(context.Context) ([]byte, error) { return []byte(token), nil }}
	switch srv.kind {
	case KindPlex:
		cred.Header = "X-Plex-Token"
	case KindJellyfin, KindEmby:
		cred.Header = "X-Emby-Token"
	}
	origin, base, err := originOf(srv.baseURL)
	if err != nil {
		return false, ReasonInvalidTarget
	}
	target := &outbound.Target{ID: "mediaserver." + strconv.FormatInt(srv.id, 10),
		Origin: origin, Private: true, Pin: srv.pin, Credential: cred}
	op, err := refreshOp(srv.kind, base, srv.libraryID, mappedPath, target)
	if err != nil {
		return false, ReasonInvalidTarget
	}
	resp, err := s.HTTP.Do(ctx, op, nil)
	if err != nil {
		var oe *outbound.Error
		if errors.As(err, &oe) {
			switch {
			case oe.Reason == outbound.ReasonPinMismatch:
				return false, ReasonPinChanged
			case oe.Unknown:
				return false, ReasonLostAck
			case oe.Reason == outbound.ReasonRejected:
				return false, ReasonProviderRejected
			}
		}
		return false, ReasonOutage
	}
	if resp.Status < 200 || resp.Status > 299 {
		return false, ReasonProviderRejected
	}
	return true, ""
}

// observeLocked reads the catalogue once and settles the outcome. done
// reports that an observation round ran at all (false only on a custody
// failure). A fresh exact-file match updates the inventory; every other
// result leaves the last-known inventory untouched.
func (s *Service) observeLocked(ctx context.Context, srv *server, key, mappedPath string, requestedAt time.Time, ackedAt *time.Time) (Outcome, bool, error) {
	out := Outcome{CanonicalKey: key, MappedPath: mappedPath, RequestedAt: requestedAt, AcknowledgedAt: cloneTime(ackedAt)}
	token, err := s.tokenOf(srv)
	if err != nil {
		out.Status, out.Reason = StatusUnknown, ReasonOutage
		return out, false, nil
	}
	items, supported, reason := s.callObserve(ctx, srv, token)
	if reason != "" {
		out.Status, out.Reason = statusForReason(reason), reason
		return out, true, nil
	}
	if !supported {
		out.Status, out.Reason = StatusUnsupported, ReasonObservationUnsupport
		return out, true, nil
	}
	obs, state := matchObservation(items, mappedPath, requestedAt)
	switch state {
	case matchFresh:
		now := s.now()
		obs.ServerID = srv.id
		obs.CanonicalKey = key
		obs.RequestedAt = requestedAt
		obs.ObservedAt = now
		out.Status, out.Reason = StatusObserved, ReasonCatalogueObserved
		out.ObservedAt = &now
		out.Observation = &obs
		s.mu.Lock()
		if srv.inventory == nil {
			srv.inventory = map[string]Observation{}
		}
		srv.inventory[key] = obs
		s.mu.Unlock()
	case matchStale:
		out.Status, out.Reason = StatusDelayed, ReasonCatalogueDelayed
	default:
		if ackedAt != nil {
			out.Status, out.Reason = StatusAcknowledgedUnobserved, ReasonAckOnlyUnobserved
		} else {
			out.Status, out.Reason = StatusDelayed, ReasonCatalogueDelayed
		}
	}
	return out, true, nil
}

func (s *Service) callObserve(ctx context.Context, srv *server, token string) ([]observedItem, bool, string) {
	cred := &outbound.Credential{Value: func(context.Context) ([]byte, error) { return []byte(token), nil }}
	switch srv.kind {
	case KindPlex:
		cred.Header = "X-Plex-Token"
	case KindJellyfin, KindEmby:
		cred.Header = "X-Emby-Token"
	}
	origin, base, err := originOf(srv.baseURL)
	if err != nil {
		return nil, false, ReasonInvalidTarget
	}
	target := &outbound.Target{ID: "mediaserver." + strconv.FormatInt(srv.id, 10),
		Origin: origin, Private: true, Pin: srv.pin, Credential: cred}
	op, err := observeOp(srv.kind, base, srv.libraryID, target)
	if err != nil {
		return nil, false, ReasonInvalidTarget
	}
	resp, err := s.HTTP.Do(ctx, op, nil)
	if err != nil {
		var oe *outbound.Error
		if errors.As(err, &oe) && oe.Reason == outbound.ReasonPinMismatch {
			return nil, false, ReasonPinChanged
		}
		return nil, false, ReasonOutage
	}
	if resp.Status < 200 || resp.Status > 299 {
		return nil, false, ReasonProviderRejected
	}
	items, supported := parseObserved(srv.kind, resp.Body)
	return items, supported, ""
}

// Record is one server as persistence will store it at ordinal 00054:
// sealed token bytes, inventory and outcomes. Never plaintext.
type Record struct {
	ID        int64         `json:"id"`
	Kind      string        `json:"kind"`
	BaseURL   string        `json:"baseUrl"`
	LibraryID string        `json:"libraryId"`
	Pin       string        `json:"pin,omitempty"`
	Enabled   bool          `json:"enabled"`
	Sealed    []byte        `json:"sealed"`
	Inventory []Observation `json:"inventory,omitempty"`
	Outcomes  []Outcome     `json:"outcomes,omitempty"`
	Seq       int64         `json:"seq"`
}

// Snapshot returns every server record in id order.
func (s *Service) Snapshot() ([]Record, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.servers))
	for id := int64(1); id <= s.seq; id++ {
		srv, ok := s.servers[id]
		if !ok {
			continue
		}
		rec := Record{ID: srv.id, Kind: srv.kind, BaseURL: srv.baseURL, LibraryID: srv.libraryID,
			Pin: srv.pin, Enabled: srv.enabled, Sealed: append([]byte(nil), srv.sealed...), Seq: s.seq}
		for _, o := range srv.inventory {
			rec.Inventory = append(rec.Inventory, o)
		}
		slices.SortFunc(rec.Inventory, func(a, b Observation) int {
			if a.CanonicalKey < b.CanonicalKey {
				return -1
			}
			if a.CanonicalKey > b.CanonicalKey {
				return 1
			}
			return 0
		})
		for _, o := range srv.outcomes {
			rec.Outcomes = append(rec.Outcomes, o)
		}
		slices.SortFunc(rec.Outcomes, func(a, b Outcome) int {
			if a.CanonicalKey < b.CanonicalKey {
				return -1
			}
			if a.CanonicalKey > b.CanonicalKey {
				return 1
			}
			return 0
		})
		out = append(out, rec)
	}
	return out, nil
}

// Restore rebuilds a service from sealed records (persistence seam).
func Restore(http Doer, sealer Sealer, now func() time.Time, records []Record) (*Service, error) {
	if http == nil || sealer == nil {
		return nil, ErrUnavailable
	}
	s := &Service{HTTP: http, Sealer: sealer, Now: now, servers: map[int64]*server{}}
	for _, rec := range records {
		if _, ok := providerByID(rec.Kind); !ok {
			return nil, ErrInvalid
		}
		if _, _, err := originOf(rec.BaseURL); err != nil {
			return nil, ErrInvalid
		}
		srv := &server{id: rec.ID, kind: rec.Kind, baseURL: rec.BaseURL, libraryID: rec.LibraryID,
			pin: rec.Pin, enabled: rec.Enabled, sealed: append([]byte(nil), rec.Sealed...),
			inventory: map[string]Observation{}, outcomes: map[string]Outcome{}}
		for _, o := range rec.Inventory {
			srv.inventory[o.CanonicalKey] = o
		}
		for _, o := range rec.Outcomes {
			srv.outcomes[o.CanonicalKey] = o
		}
		s.servers[rec.ID] = srv
		if rec.ID > s.seq {
			s.seq = rec.ID
		}
	}
	return s, nil
}
