// Package push is the browser Web Push channel: VAPID identity, sealed
// subscriptions, RFC 8291 encrypted delivery, and the secure-context
// honesty the UI depends on. Push exists only where a browser offers it
// — a secure context with a PushManager — and this package never claims
// otherwise: an ordinary HTTP origin has no subscription and no prompt.
//
// Persistence is blocked on the next migration ordinal (00054): the
// service holds sealed records in memory and Snapshot/Restore moves
// only sealed bytes, so durable custody lands behind the same seam
// without a lifecycle rewrite. Subscription secrets (the auth secret,
// the VAPID private key) are sealed at rest and never appear in a view,
// an error, or a receipt.
package push

import (
	"context"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
)

var (
	ErrInvalid     = errors.New("push_invalid_subscription")
	ErrNotFound    = errors.New("push_subscription_not_found")
	ErrUnavailable = errors.New("push_unavailable")
	ErrGone        = errors.New("push_subscription_gone")
	ErrTooLarge    = errors.New("push_payload_too_large")
	ErrDelivery    = errors.New("push_delivery_failed")
)

// MaxPayload bounds one Web Push plaintext. The aes128gcm record framing
// (salt, length, key id and tag) leaves this much of a 4096-byte record.
const MaxPayload = 4000

// Availability reasons. A caller renders the reason beside the state; it
// never renders a prompt or a success the browser cannot back.
const (
	ReasonSecureContext = "secure_context"
	ReasonHTTPSRequired = "https_required"
)

// SecureContext reports whether a browser at scheme/host offers service
// workers and push at all: any HTTPS origin, plus the loopback HTTP
// origins browsers treat as secure contexts. Ordinary remote HTTP —
// including LAN addresses — is not one, and no Boxset surface may claim
// install or push there.
func SecureContext(scheme, host string) (bool, string) {
	switch strings.ToLower(scheme) {
	case "https":
		return true, ReasonSecureContext
	case "http":
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return true, ReasonSecureContext
		}
		if strings.EqualFold(host, "localhost") {
			return true, ReasonSecureContext
		}
	}
	return false, ReasonHTTPSRequired
}

// Doer is the shared bounded outbound client (the connections shape).
type Doer interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

// Sealer seals one push bundle under its purpose. Production custody
// backs this with the secret table; the in-memory service seals with
// the same AES-256-GCM construction via secret.Seal/Open.
type Sealer interface {
	Seal(purpose string, plaintext []byte) ([]byte, error)
	Open(purpose string, sealed []byte) ([]byte, error)
}

// aesSealer packs nonce||ciphertext under a purpose-derived id.
type aesSealer struct{ key []byte }

func NewAESSealer(key []byte) Sealer { return &aesSealer{key: append([]byte(nil), key...)} }

func purposeID(purpose string) int64 {
	sum := sha256.Sum256([]byte(purpose))
	v := int64(sum[0]&0x7f)<<56 | int64(sum[1])<<48 | int64(sum[2])<<40 | int64(sum[3])<<32 |
		int64(sum[4])<<24 | int64(sum[5])<<16 | int64(sum[6])<<8 | int64(sum[7])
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
		return nil, errors.New("push: sealed bundle too short")
	}
	return secret.Open(s.key, purposeID(purpose), 1, purpose, sealed[:12], sealed[12:])
}

const vapidPurpose = "push.vapid"

// SubscriptionInput is one browser subscription as PushSubscription.toJSON
// reports it: the push-service endpoint and the base64url client keys.
type SubscriptionInput struct {
	Endpoint string `json:"endpoint"`
	P256DH   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

// View is one stored subscription as reported. It carries the origin
// only: a full endpoint embeds the push service's recipient id.
type View struct {
	ID        string    `json:"id"`
	Origin    string    `json:"origin"`
	CreatedAt time.Time `json:"created_at"`
}

// Receipt is one settled delivery attempt. A gone endpoint reports
// Status "gone" beside ErrGone — removal is never delivery success.
type Receipt struct {
	SubscriptionID string    `json:"subscription_id"`
	Status         string    `json:"status"` // delivered | gone
	StatusCode     int       `json:"status_code"`
	At             time.Time `json:"at"`
}

// DeliveryError is a refused delivery reduced to its status and the
// shared client's reason token. It never carries a URL or a body.
type DeliveryError struct {
	Status int
	Reason string
}

func (e *DeliveryError) Error() string {
	return fmt.Sprintf("%s: status=%d reason=%s", ErrDelivery, e.Status, e.Reason)
}
func (e *DeliveryError) Unwrap() error { return ErrDelivery }

// Availability is the honest push state for one page origin.
type Availability struct {
	Available bool   `json:"available"`
	Reason    string `json:"reason"`
	// PublicKey is the VAPID public key, present only when Available:
	// handing a key to a context that cannot subscribe would invite a
	// prompt the browser must refuse anyway.
	PublicKey string `json:"public_key,omitempty"`
}

type bundle struct {
	Endpoint string `json:"endpoint"`
	P256DH   string `json:"p256dh"`
	Auth     string `json:"auth"`
}

type subscription struct {
	id        string
	origin    outbound.Origin
	sealed    []byte
	createdAt time.Time
}

// Service is the push lifecycle authority: VAPID identity, sealed
// subscriptions and encrypted delivery over the shared client.
type Service struct {
	HTTP    Doer
	Sealer  Sealer
	Now     func() time.Time
	Subject string // VAPID sub claim: an https URL or mailto, never a person.

	mu       sync.Mutex
	subs     map[string]*subscription
	vapid    *ecdsa.PrivateKey
	sealedID []byte // the sealed VAPID private key, as Snapshot stores it
}

// NewService builds a service with a fresh sealed VAPID identity. The
// subject is validated here so a misconfigured installation fails at
// composition, not at the first delivery.
func NewService(http Doer, sealer Sealer, subject string, now func() time.Time) (*Service, error) {
	if err := validSubject(subject); err != nil {
		return nil, err
	}
	s := &Service{HTTP: http, Sealer: sealer, Now: now, Subject: subject, subs: map[string]*subscription{}}
	if sealer != nil {
		if err := s.ensureVAPIDLocked(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func validSubject(subject string) error {
	if strings.HasPrefix(subject, "https://") {
		if _, err := url.Parse(subject); err == nil && len(subject) > len("https://") {
			return nil
		}
	}
	if strings.HasPrefix(subject, "mailto:") && strings.Contains(subject, "@") && len(subject) > len("mailto:a@b") {
		return nil
	}
	return fmt.Errorf("%w: subject must be an https URL or a mailto address", ErrInvalid)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now().UTC()
}

func (s *Service) ready() error {
	if s.Sealer == nil {
		return ErrUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vapid == nil {
		return ErrUnavailable
	}
	return nil
}

// ensureVAPIDLocked generates and seals the VAPID identity when absent.
// Caller holds mu (or is the constructor before publication).
func (s *Service) ensureVAPIDLocked() error {
	if s.vapid != nil {
		return nil
	}
	priv, err := generateVAPIDKey()
	if err != nil {
		return err
	}
	sealed, err := s.Sealer.Seal(vapidPurpose, privateKeyBytes(priv))
	if err != nil {
		return err
	}
	s.vapid = priv
	s.sealedID = sealed
	return nil
}

// PublicKey returns the base64url VAPID public key a browser subscribes
// with, and false while no identity exists.
func (s *Service) PublicKey() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vapid == nil {
		return "", false
	}
	return base64.RawURLEncoding.EncodeToString(publicKeyBytes(&s.vapid.PublicKey)), true
}

// AvailabilityFor answers for one page origin: reachable only in a
// secure context, and only with a VAPID identity to subscribe under.
func (s *Service) AvailabilityFor(scheme, host string) Availability {
	ok, reason := SecureContext(scheme, host)
	if !ok {
		return Availability{Available: false, Reason: reason}
	}
	key, hasKey := s.PublicKey()
	if !hasKey {
		return Availability{Available: false, Reason: ReasonHTTPSRequired}
	}
	return Availability{Available: true, Reason: ReasonSecureContext, PublicKey: key}
}

func subscriptionID(endpoint string) string {
	sum := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(sum[:])
}

func decodeKey(s string) ([]byte, error) {
	if b, err := base64.RawURLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.URLEncoding.DecodeString(s)
}

// Subscribe validates and seals one browser subscription. Re-subscribing
// the same endpoint converges on the new keys; it never duplicates.
func (s *Service) Subscribe(in SubscriptionInput) (View, error) {
	if err := s.ready(); err != nil {
		return View{}, err
	}
	u, err := url.Parse(in.Endpoint)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return View{}, fmt.Errorf("%w: endpoint must be an https URL without credentials", ErrInvalid)
	}
	p256dh, err := decodeKey(in.P256DH)
	if err != nil || len(p256dh) != 65 || p256dh[0] != 0x04 {
		return View{}, fmt.Errorf("%w: p256dh must be a 65-byte uncompressed P-256 key", ErrInvalid)
	}
	if _, err := ecdh.P256().NewPublicKey(p256dh); err != nil {
		return View{}, fmt.Errorf("%w: p256dh is not on the P-256 curve", ErrInvalid)
	}
	auth, err := decodeKey(in.Auth)
	if err != nil || len(auth) < 16 {
		return View{}, fmt.Errorf("%w: auth secret must be at least 16 bytes", ErrInvalid)
	}
	origin := outbound.Origin{Scheme: "https", Host: u.Hostname(), Port: effectivePort(u)}
	raw, err := json.Marshal(bundle(in))
	if err != nil {
		return View{}, err
	}
	id := subscriptionID(in.Endpoint)
	sealed, err := s.Sealer.Seal("push.subscription."+id, raw)
	if err != nil {
		return View{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, exists := s.subs[id]
	if !exists {
		rec = &subscription{id: id, origin: origin, createdAt: s.now()}
		s.subs[id] = rec
	}
	rec.origin = origin
	rec.sealed = sealed
	return viewOf(rec), nil
}

func effectivePort(u *url.URL) int {
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			return n
		}
	}
	return 443
}

func viewOf(rec *subscription) View {
	port := ""
	if rec.origin.Port != 443 {
		port = ":" + strconv.Itoa(rec.origin.Port)
	}
	return View{ID: rec.id, Origin: rec.origin.Scheme + "://" + rec.origin.Host + port, CreatedAt: rec.createdAt}
}

// Unsubscribe removes one subscription by endpoint. It reports whether
// one was stored; removing an unknown endpoint is not an error.
func (s *Service) Unsubscribe(endpoint string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := subscriptionID(endpoint)
	if _, ok := s.subs[id]; !ok {
		return false
	}
	delete(s.subs, id)
	return true
}

// List returns every stored subscription view in creation order is not
// promised; ids sort the output so callers see a stable order.
func (s *Service) List() []View {
	s.mu.Lock()
	defer s.mu.Unlock()
	views := make([]View, 0, len(s.subs))
	for _, rec := range s.subs {
		views = append(views, viewOf(rec))
	}
	sortViews(views)
	return views
}

func sortViews(views []View) {
	slices.SortFunc(views, func(a, b View) int { return strings.Compare(a.ID, b.ID) })
}

func (s *Service) openBundle(rec *subscription) (bundle, error) {
	raw, err := s.Sealer.Open("push.subscription."+rec.id, rec.sealed)
	if err != nil {
		return bundle{}, err
	}
	var b bundle
	if err := json.Unmarshal(raw, &b); err != nil {
		return bundle{}, err
	}
	return b, nil
}

// Deliver encrypts payload for one subscription and posts it through the
// shared client under a fresh VAPID authorization. A 404/410 from the
// push service removes the subscription and returns ErrGone beside a
// "gone" receipt: the endpoint is dead, nothing was delivered.
func (s *Service) Deliver(ctx context.Context, id string, payload []byte) (Receipt, error) {
	if len(payload) > MaxPayload {
		return Receipt{}, fmt.Errorf("%w: %d bytes exceeds %d", ErrTooLarge, len(payload), MaxPayload)
	}
	if err := s.ready(); err != nil {
		return Receipt{}, err
	}
	if s.HTTP == nil {
		return Receipt{}, ErrUnavailable
	}
	s.mu.Lock()
	rec, ok := s.subs[id]
	priv := s.vapid
	s.mu.Unlock()
	if !ok {
		return Receipt{}, ErrNotFound
	}
	b, err := s.openBundle(rec)
	if err != nil {
		return Receipt{}, err
	}
	endpoint, err := url.Parse(b.Endpoint)
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	p256dh, err := decodeKey(b.P256DH)
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	auth, err := decodeKey(b.Auth)
	if err != nil {
		return Receipt{}, ErrInvalid
	}
	body, err := encryptPayload(p256dh, auth, payload)
	if err != nil {
		return Receipt{}, err
	}
	aud := endpoint.Scheme + "://" + endpoint.Host
	jwt, err := signVAPID(priv, aud, s.Subject, s.now().Add(12*time.Hour))
	if err != nil {
		return Receipt{}, err
	}
	pub, _ := s.PublicKey()
	authorization := "vapid t=" + jwt + ", k=" + pub
	op := outbound.Op{
		Name: "web-push",
		Target: &outbound.Target{ID: "push", Origin: rec.origin, Credential: &outbound.Credential{
			Header: "Authorization",
			Value:  func(context.Context) ([]byte, error) { return []byte(authorization), nil },
		}},
		Method:      httpMethodPost,
		URL:         endpoint,
		Body:        string(body),
		ContentType: "application/octet-stream",
	}
	resp, err := s.HTTP.Do(ctx, op, nil)
	if err != nil {
		var oe *outbound.Error
		if errors.As(err, &oe) {
			status, _ := strconv.Atoi(oe.Params["status"])
			if status == 404 || status == 410 {
				s.mu.Lock()
				delete(s.subs, id)
				s.mu.Unlock()
				return Receipt{SubscriptionID: id, Status: "gone", StatusCode: status, At: s.now()}, ErrGone
			}
			return Receipt{}, &DeliveryError{Status: status, Reason: oe.Reason}
		}
		return Receipt{}, &DeliveryError{Reason: "unavailable"}
	}
	return Receipt{SubscriptionID: id, Status: "delivered", StatusCode: resp.Status, At: s.now()}, nil
}

const httpMethodPost = "POST"

// Record is one sealed subscription as persistence will store it at
// ordinal 00054: ciphertext and lifecycle facts only, never plaintext.
type Record struct {
	ID        string
	Origin    outbound.Origin
	Sealed    []byte
	CreatedAt time.Time
}

// Snapshot is the full sealed state: the VAPID identity and every
// subscription, in sealed form only.
type Snapshot struct {
	VAPIDSealed   []byte
	Subscriptions []Record
}

// Snapshot returns every record. Sealed bytes are copied.
func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap := Snapshot{VAPIDSealed: append([]byte(nil), s.sealedID...)}
	for _, rec := range s.subs {
		snap.Subscriptions = append(snap.Subscriptions, Record{
			ID: rec.id, Origin: rec.origin,
			Sealed: append([]byte(nil), rec.sealed...), CreatedAt: rec.createdAt,
		})
	}
	return snap
}

// Restore rebuilds a service from sealed records (persistence seam).
// The VAPID identity is reopened, never regenerated: a new identity
// would silently orphan every live browser subscription.
func Restore(http Doer, sealer Sealer, subject string, now func() time.Time, snap Snapshot) (*Service, error) {
	if err := validSubject(subject); err != nil {
		return nil, err
	}
	s := &Service{HTTP: http, Sealer: sealer, Now: now, Subject: subject, subs: map[string]*subscription{}}
	if sealer == nil {
		return s, nil
	}
	if len(snap.VAPIDSealed) == 0 {
		if err := s.ensureVAPIDLocked(); err != nil {
			return nil, err
		}
		return s, nil
	}
	raw, err := sealer.Open(vapidPurpose, snap.VAPIDSealed)
	if err != nil {
		return nil, err
	}
	priv, err := privateKeyFromBytes(raw)
	if err != nil {
		return nil, err
	}
	s.vapid = priv
	s.sealedID = append([]byte(nil), snap.VAPIDSealed...)
	for _, r := range snap.Subscriptions {
		s.subs[r.ID] = &subscription{id: r.ID, origin: r.Origin, sealed: append([]byte(nil), r.Sealed...), createdAt: r.CreatedAt}
	}
	return s, nil
}
