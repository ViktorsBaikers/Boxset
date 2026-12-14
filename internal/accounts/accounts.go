// Package accounts runs the four account providers (Trakt, MAL, Simkl,
// AniList) under their real lifecycle: guided user-registered apps, no
// project-operated OAuth server, per-provider expiry and revocation as
// each provider's contract actually is. Tokens and client secrets are
// sealed at rest behind the Sealer seam and never appear in a view, an
// error, or a log string this package builds.
//
// Persistence is blocked on the next migration ordinal (00054): the
// service holds sealed records in memory and Snapshot/Restore moves
// only sealed bytes, so durable custody lands behind the same seam
// without a lifecycle rewrite.
package accounts

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

// Account statuses, honestly per provider contract.
const (
	StatusUnconfigured = "unconfigured"
	StatusAwaiting     = "awaiting_authorization"
	StatusConnected    = "connected"
	StatusExpired      = "expired"
	StatusFailed       = "failed"
	StatusRevoked      = "revoked"
	StatusIdentity     = "identity_changed"
)

// Start modes.
const (
	ModeCode   = "authorization_code"
	ModeDevice = "device_code"
)

var (
	ErrInvalid     = errors.New("account_invalid")
	ErrNotFound    = errors.New("account_not_found")
	ErrUnavailable = errors.New("account_unavailable")
	ErrRevoked     = errors.New("account_revoked")
	ErrExpired     = errors.New("account_expired")
	ErrIdentity    = errors.New("account_identity_changed")
	ErrPending     = errors.New("account_authorization_pending")
	ErrUnsupported = errors.New("account_flow_unsupported")
)

// ProviderError is a provider-side refusal, reduced to a reason token.
// It never carries a response body, which may echo credential material.
type ProviderError struct{ Reason string }

func (e *ProviderError) Error() string { return "account_provider: " + e.Reason }

// Doer is the shared bounded outbound client (the connections shape).
type Doer interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

// Sealer seals one account bundle under its purpose. Production custody
// backs this with the secret table; the in-memory service seals with
// the same AES-256-GCM construction via secret.Seal/Open.
type Sealer interface {
	Seal(purpose string, plaintext []byte) ([]byte, error)
	Open(purpose string, sealed []byte) ([]byte, error)
}

// aesSealer packs nonce||ciphertext under a purpose-derived id. A fresh
// random nonce per call makes a fixed version safe.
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
		return nil, errors.New("account: sealed bundle too short")
	}
	return secret.Open(s.key, purposeID(purpose), 1, purpose, sealed[:12], sealed[12:])
}

// Provider is one provider's actual contract: endpoints, flows it
// really offers, and whether it really issues refresh tokens. Nothing
// here invents a capability a provider does not have.
type Provider struct {
	ID              string
	Label           string
	RegistrationURL string
	AuthorizeURL    string
	TokenURL        string
	DeviceURL       string // empty unless the provider offers device flow
	ProfileURL      string
	ProfilePOST     bool // AniList GraphQL
	// ClientIDHeader names the client-id header some profile calls
	// require (Trakt, Simkl). outbound.Op has no general header seam
	// yet, so profile sends ride the bearer credential only until
	// that seam lands; the name is recorded, not silently sent.
	ClientIDHeader string
	AuthCode       bool
	Device         bool
	PKCE           bool
	Refresh        bool
	TokenJSON      bool
}

// Guide is the registration help shown before an app exists.
type Guide struct {
	Provider        string
	RegistrationURL string
	Steps           []string
}

// Account is one provider connection as reported. It never carries
// credential bytes: presence flags only.
type Account struct {
	ID          int64
	Provider    string
	Status      string
	Identity    string
	ClientIDSet bool
	HasToken    bool
	ExpiresAt   *time.Time
	Reason      string
	Guide       Guide
}

// StartResult is the owner-facing half of one started flow.
type StartResult struct {
	Provider        string
	Mode            string
	AuthorizeURL    string // authorization-code flow
	UserCode        string // device flow
	VerificationURL string // device flow
	PollInterval    time.Duration
	ExpiresAt       *time.Time
}

// bundle is the sealed credential set of one account.
type bundle struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
	DeviceCode   string `json:"device_code,omitempty"`
	CodeVerifier string `json:"code_verifier,omitempty"`
}

// account is the in-memory record. Sealed holds ciphertext only.
type account struct {
	id        int64
	provider  string
	status    string
	identity  string
	reason    string
	sealed    []byte
	expiresAt *time.Time
	codeHash  string // replay convergence: one exchange per code
}

// Service is the account lifecycle authority over the four providers.
type Service struct {
	HTTP   Doer
	Sealer Sealer
	Now    func() time.Time

	mu       sync.Mutex
	accounts map[string]*account
	seq      int64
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

func purposeOf(provider string) string { return "account.bundle." + provider }

// Providers returns the four provider contracts in label order.
func Providers() []Provider {
	return []Provider{traktProvider(), malProvider(), simklProvider(), anilistProvider()}
}

// ProviderByID returns one contract or false.
func ProviderByID(id string) (Provider, bool) {
	for _, p := range Providers() {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{}, false
}

func guideOf(p Provider) Guide {
	steps := []string{
		"Register an application with " + p.Label + " and copy its client ID and client secret.",
		"Paste both here; they are sealed and never shown again.",
	}
	if p.AuthCode {
		steps = append(steps, "Add the redirect URI shown by Boxset to the application, then approve access in your browser.")
	}
	if p.Device {
		steps = append(steps, "Or enter the device code Boxset shows at the activation page while signed in.")
	}
	return Guide{Provider: p.ID, RegistrationURL: p.RegistrationURL, Steps: steps}
}

func (s *Service) view(a *account) Account {
	p, _ := ProviderByID(a.provider)
	var hasToken, clientSet bool
	if len(a.sealed) > 0 {
		if b, err := s.openBundle(a); err == nil {
			clientSet = b.ClientID != ""
			hasToken = b.AccessToken != ""
		}
	}
	out := Account{
		ID: a.id, Provider: a.provider, Status: a.status, Identity: a.identity,
		ClientIDSet: clientSet, HasToken: hasToken, Reason: a.reason, Guide: guideOf(p),
	}
	if a.expiresAt != nil {
		at := *a.expiresAt
		out.ExpiresAt = &at
	}
	return out
}

func (s *Service) openBundle(a *account) (bundle, error) {
	plain, err := s.Sealer.Open(purposeOf(a.provider), a.sealed)
	if err != nil {
		return bundle{}, err
	}
	var b bundle
	if err := json.Unmarshal(plain, &b); err != nil {
		return bundle{}, err
	}
	return b, nil
}

func (s *Service) sealBundle(a *account, b bundle) error {
	plain, err := json.Marshal(b)
	if err != nil {
		return err
	}
	sealed, err := s.Sealer.Seal(purposeOf(a.provider), plain)
	if err != nil {
		return err
	}
	a.sealed = sealed
	return nil
}

// Configure saves the owner-registered app credentials for one
// provider, sealed. New credentials invalidate any prior grant: a
// token minted for another app cannot revive under this one.
func (s *Service) Configure(provider, clientID, clientSecret string) (Account, error) {
	if _, ok := ProviderByID(provider); !ok {
		return Account{}, ErrInvalid
	}
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || len(clientID) > 256 || len(clientSecret) == 0 || len(clientSecret) > 1024 {
		return Account{}, ErrInvalid
	}
	if err := s.ready(); err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.slotLocked(provider)
	if err := s.sealBundle(a, bundle{ClientID: clientID, ClientSecret: clientSecret}); err != nil {
		return Account{}, err
	}
	a.status, a.identity, a.reason, a.expiresAt, a.codeHash = StatusUnconfigured, "", "", nil, ""
	return s.view(a), nil
}

func (s *Service) slotLocked(provider string) *account {
	if s.accounts == nil {
		s.accounts = map[string]*account{}
	}
	if a, ok := s.accounts[provider]; ok {
		return a
	}
	s.seq++
	a := &account{id: s.seq, provider: provider, status: StatusUnconfigured}
	s.accounts[provider] = a
	return a
}

// Get returns one account view.
func (s *Service) Get(provider string) (Account, error) {
	if err := s.ready(); err != nil {
		return Account{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[provider]
	if !ok {
		if _, known := ProviderByID(provider); !known {
			return Account{}, ErrInvalid
		}
		p, _ := ProviderByID(provider)
		return Account{Provider: provider, Status: StatusUnconfigured, Guide: guideOf(p)}, ErrNotFound
	}
	return s.view(a), nil
}

// List returns every configured account in provider order.
func (s *Service) List() ([]Account, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Account, 0, len(s.accounts))
	for _, p := range Providers() {
		if a, ok := s.accounts[p.ID]; ok {
			out = append(out, s.view(a))
		}
	}
	return out, nil
}

func codeHashOf(code string) string {
	sum := sha256.Sum256([]byte(code))
	return hex.EncodeToString(sum[:])
}

func originOf(rawurl string) (outbound.Origin, *url.URL, error) {
	u, err := url.Parse(rawurl)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return outbound.Origin{}, nil, ErrInvalid
	}
	port := 80
	switch {
	case u.Port() != "":
		n, err := strconv.Atoi(u.Port())
		if err != nil {
			return outbound.Origin{}, nil, ErrInvalid
		}
		port = n
	case u.Scheme == "https":
		port = 443
	}
	return outbound.Origin{Scheme: u.Scheme, Host: u.Hostname(), Port: port}, u, nil
}

func (s *Service) do(ctx context.Context, p Provider, method, rawurl, body, contentType string, cred *outbound.Credential) (outbound.Response, error) {
	origin, u, err := originOf(rawurl)
	if err != nil {
		return outbound.Response{}, err
	}
	return s.HTTP.Do(ctx, outbound.Op{
		Name: "account." + p.ID, Method: method, URL: u, Body: body, ContentType: contentType,
		Safe:           method == httpMethodGet,
		Target:         &outbound.Target{ID: p.ID, Origin: origin, Credential: cred},
		Representation: method + " " + u.Path, CredentialIdentity: p.ID,
	}, nil)
}

const httpMethodGet = "GET"

// Record is one sealed account as persistence will store it at
// ordinal 00054: ciphertext and lifecycle facts only, never plaintext.
type Record struct {
	ID        int64      `json:"id"`
	Provider  string     `json:"provider"`
	Status    string     `json:"status"`
	Identity  string     `json:"identity,omitempty"`
	Reason    string     `json:"reason,omitempty"`
	Sealed    []byte     `json:"sealed"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	CodeHash  string     `json:"codeHash,omitempty"`
	Seq       int64      `json:"seq"`
}

// Snapshot returns every account record in provider order.
func (s *Service) Snapshot() ([]Record, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, 0, len(s.accounts))
	for _, p := range Providers() {
		a, ok := s.accounts[p.ID]
		if !ok {
			continue
		}
		rec := Record{ID: a.id, Provider: a.provider, Status: a.status, Identity: a.identity,
			Reason: a.reason, Sealed: append([]byte(nil), a.sealed...), CodeHash: a.codeHash, Seq: s.seq}
		if a.expiresAt != nil {
			at := *a.expiresAt
			rec.ExpiresAt = &at
		}
		out = append(out, rec)
	}
	return out, nil
}

// Restore rebuilds a service from sealed records (persistence seam).
func Restore(http Doer, sealer Sealer, now func() time.Time, records []Record) (*Service, error) {
	if http == nil || sealer == nil {
		return nil, ErrUnavailable
	}
	s := &Service{HTTP: http, Sealer: sealer, Now: now, accounts: map[string]*account{}}
	for _, rec := range records {
		if _, ok := ProviderByID(rec.Provider); !ok {
			return nil, ErrInvalid
		}
		at := rec.ExpiresAt
		if at != nil {
			v := *at
			at = &v
		}
		s.accounts[rec.Provider] = &account{id: rec.ID, provider: rec.Provider, status: rec.Status,
			identity: rec.Identity, reason: rec.Reason, sealed: append([]byte(nil), rec.Sealed...),
			expiresAt: at, codeHash: rec.CodeHash}
		if rec.ID > s.seq {
			s.seq = rec.ID
		}
	}
	return s, nil
}
