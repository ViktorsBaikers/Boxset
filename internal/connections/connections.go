package connections

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ErrNotFound: no connection names this id.
var ErrNotFound = errors.New("connection_not_found")

// ErrRevisionConflict: the caller's expected revision is stale.
var ErrRevisionConflict = errors.New("connection_revision_conflict")

// ErrUnavailable: the registry has no store, key store or HTTP client.
var ErrUnavailable = errors.New("connection_unavailable")

// ErrDisabled: a test was asked of a disabled connection. Nothing was sent.
var ErrDisabled = errors.New("connection_disabled")

// ErrInvalid: a create or patch field is outside its bounds.
var ErrInvalid = errors.New("connection_invalid")

// KindWebhook is the one destination kind this slice registers.
const KindWebhook = "webhook"

// Doer is the shared bounded outbound client the registry sends through.
type Doer interface {
	Do(ctx context.Context, op outbound.Op, park func(context.Context, func(context.Context) error) error) (outbound.Response, error)
}

// Connection is one configured destination as the registry reports it. It
// never carries credential bytes: HasSecret names their presence only.
type Connection struct {
	ID        int64
	Kind      string
	Name      string
	URL       string
	Private   bool
	Enabled   bool
	Revision  int64
	HasSecret bool
	Pin       string
	Origin    outbound.Origin
	LastTest  *Attempt
}

// Attempt is one recorded test delivery and its outcome.
type Attempt struct {
	ID         int64
	Status     string
	Reason     string
	StatusCode int
	ActualPin  string
	At         time.Time
}

// Attempt statuses a test delivery settles in.
const (
	AttemptDelivered  = "delivered"
	AttemptRefused    = "refused"
	AttemptFailed     = "failed"
	AttemptPinChanged = "pin_changed"
	AttemptUnknown    = "outcome_unknown"
)

// Create is one new destination. Secret is sealed before it is stored and
// empty means the destination carries no credential.
type Create struct {
	Name    string
	URL     string
	Private bool
	Enabled bool
	Pin     string
	Secret  string
}

// Patch edits one destination. A nil field keeps the stored value; a
// Secret pointer to the empty string clears the credential.
type Patch struct {
	ExpectedRevision int64
	Name             *string
	URL              *string
	Private          *bool
	Enabled          *bool
	Pin              *string
	Secret           *string
}

// PinChanged is the explicit re-pin refusal: the peer presented a
// different pin than the configured one. Actual names the presented pin
// so the operator can deliberately save it as the new pin.
type PinChanged struct{ Actual string }

func (e *PinChanged) Error() string { return "connections: certificate_pin_changed" }

// DeliveryRefused is a test delivery the outbound client refused before
// or without completing the exchange. Reason is its reason token.
type DeliveryRefused struct{ Reason string }

func (e *DeliveryRefused) Error() string { return "connections: " + e.Reason }

// Service is the connection registry over the installation store.
type Service struct {
	DB      *store.DB
	Secrets *secret.Store
	HTTP    Doer
	// Forbidden holds the SHA-256 digests of hosts a target may not name.
	Forbidden []string
	// Authorize rechecks the caller's right inside a write transaction.
	// Nil skips the recheck (unit compositions without a principal).
	Authorize func(ctx context.Context, tx *sql.Tx, right string) error
	// Now reads the registry clock; nil means the process clock.
	Now func() time.Time
}

// New builds a registry over one store, key store and shared client.
func New(db *store.DB, secrets *secret.Store, http Doer, authorize func(context.Context, *sql.Tx, string) error) *Service {
	return &Service{DB: db, Secrets: secrets, HTTP: http, Authorize: authorize}
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) ready() error {
	if s == nil || s.DB == nil || s.HTTP == nil {
		return ErrUnavailable
	}
	return nil
}

func (s *Service) authorize(ctx context.Context, tx *sql.Tx) error {
	if s.Authorize == nil {
		return nil
	}
	return s.Authorize(ctx, tx, auth.RightConnectionsWrite)
}

func purposeOf(id int64) string {
	return "connection.credential." + strconv.FormatInt(id, 10)
}

// List returns every configured destination in id order with its target,
// credential presence and latest recorded test.
func (s *Service) List(ctx context.Context) ([]Connection, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	var out []Connection
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		rows, err := q.ListConnections(ctx)
		if err != nil {
			return err
		}
		out = make([]Connection, 0, len(rows))
		for _, row := range rows {
			conn, err := viewOf(ctx, q, row)
			if err != nil {
				return err
			}
			out = append(out, conn)
		}
		return nil
	})
	return out, err
}

// Get returns one destination or ErrNotFound.
func (s *Service) Get(ctx context.Context, id int64) (Connection, error) {
	if err := s.ready(); err != nil {
		return Connection{}, err
	}
	var out Connection
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetConnection(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = viewOf(ctx, q, row)
		return err
	})
	return out, err
}

func viewOf(ctx context.Context, q *storedb.Queries, row storedb.Connection) (Connection, error) {
	conn := Connection{
		ID: row.ID, Kind: row.Kind, Name: row.Name, URL: row.Url,
		Private: row.Private == 1, Enabled: row.Enabled == 1, Revision: row.Revision,
	}
	target, err := q.GetConnectionTarget(ctx, row.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Connection{}, err
	}
	if err == nil {
		conn.Pin = target.Pin
		conn.Origin = outbound.Origin{Scheme: target.Scheme, Host: target.Host, Port: int(target.Port)}
	}
	if _, err := q.GetConnectionSecret(ctx, row.ID); err == nil {
		conn.HasSecret = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Connection{}, err
	}
	latest, err := q.LatestConnectionAttempt(ctx, row.ID)
	if err == nil {
		conn.LastTest = &Attempt{
			ID: latest.ID, Status: latest.Status, Reason: latest.Reason,
			StatusCode: int(latest.StatusCode), ActualPin: latest.ActualPin,
			At: time.Unix(latest.CreatedAt, 0).UTC(),
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return Connection{}, err
	}
	return conn, nil
}

// Create saves one destination: validated target first, then the sealed
// credential binding, all in one write transaction.
func (s *Service) Create(ctx context.Context, in Create) (Connection, error) {
	if err := s.ready(); err != nil {
		return Connection{}, err
	}
	if !validName(in.Name) || len(in.Secret) > 512 {
		return Connection{}, ErrInvalid
	}
	target, err := Validate(in.URL, in.Private, in.Pin, s.Forbidden)
	if err != nil {
		return Connection{}, err
	}
	name := strings.TrimSpace(in.Name)
	now := s.now().Unix()
	var created Connection
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx); err != nil {
			return err
		}
		q := storedb.New(tx)
		id, err := q.InsertConnection(ctx, storedb.InsertConnectionParams{
			Kind: KindWebhook, Name: name, Url: target.URL,
			Private: boolInt(in.Private), Enabled: boolInt(in.Enabled),
			CreatedAt: now, UpdatedAt: now,
		})
		if err != nil {
			return err
		}
		if err := q.InsertConnectionTarget(ctx, storedb.InsertConnectionTargetParams{
			ConnectionID: id, Scheme: target.Origin.Scheme, Host: target.Origin.Host,
			Port: int64(target.Origin.Port), Pin: target.Pin, UpdatedAt: now,
		}); err != nil {
			return err
		}
		if in.Secret != "" {
			if err := s.seal(ctx, tx, id, in.Secret); err != nil {
				return err
			}
		}
		row, err := q.GetConnection(ctx, id)
		if err != nil {
			return err
		}
		created, err = viewOf(ctx, q, row)
		return err
	})
	return created, err
}

// Update applies one revision-checked patch. The effective target is
// revalidated before anything is written.
func (s *Service) Update(ctx context.Context, id int64, patch Patch) (Connection, error) {
	if err := s.ready(); err != nil {
		return Connection{}, err
	}
	if patch.ExpectedRevision < 1 {
		return Connection{}, ErrInvalid
	}
	if patch.Secret != nil && len(*patch.Secret) > 512 {
		return Connection{}, ErrInvalid
	}
	now := s.now().Unix()
	var updated Connection
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx); err != nil {
			return err
		}
		q := storedb.New(tx)
		row, err := q.GetConnection(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if row.Revision != patch.ExpectedRevision {
			return ErrRevisionConflict
		}
		name, urlText := row.Name, row.Url
		private, enabled := row.Private == 1, row.Enabled == 1
		if patch.Name != nil {
			if !validName(*patch.Name) {
				return ErrInvalid
			}
			name = strings.TrimSpace(*patch.Name)
		}
		if patch.URL != nil {
			urlText = *patch.URL
		}
		if patch.Private != nil {
			private = *patch.Private
		}
		if patch.Enabled != nil {
			enabled = *patch.Enabled
		}
		pin := ""
		if target, err := q.GetConnectionTarget(ctx, id); err == nil {
			pin = target.Pin
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if patch.Pin != nil {
			pin = *patch.Pin
		}
		target, err := Validate(urlText, private, pin, s.Forbidden)
		if err != nil {
			return err
		}
		affected, err := q.UpdateConnection(ctx, storedb.UpdateConnectionParams{
			Name: name, Url: target.URL, Private: boolInt(private), Enabled: boolInt(enabled),
			UpdatedAt: now, ID: id, Revision: patch.ExpectedRevision,
		})
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrRevisionConflict
		}
		if err := q.InsertConnectionTarget(ctx, storedb.InsertConnectionTargetParams{
			ConnectionID: id, Scheme: target.Origin.Scheme, Host: target.Origin.Host,
			Port: int64(target.Origin.Port), Pin: target.Pin, UpdatedAt: now,
		}); err != nil {
			return err
		}
		if patch.Secret != nil {
			if *patch.Secret == "" {
				if err := s.clearSecret(ctx, tx, id); err != nil {
					return err
				}
			} else if err := s.seal(ctx, tx, id, *patch.Secret); err != nil {
				return err
			}
		}
		fresh, err := q.GetConnection(ctx, id)
		if err != nil {
			return err
		}
		updated, err = viewOf(ctx, q, fresh)
		return err
	})
	return updated, err
}

// Delete removes one destination and, by cascade, its target, credential
// binding and attempts. Sealed secret versions are retired, never exposed.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if err := s.ready(); err != nil {
		return err
	}
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx); err != nil {
			return err
		}
		q := storedb.New(tx)
		if _, err := q.GetConnection(ctx, id); errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		} else if err != nil {
			return err
		}
		if err := s.clearSecret(ctx, tx, id); err != nil {
			return err
		}
		affected, err := q.DeleteConnection(ctx, id)
		if err != nil {
			return err
		}
		if affected == 0 {
			return ErrNotFound
		}
		return nil
	})
}

// Test delivers one bounded test payload through the shared outbound
// client and records the attempt. A delivered attempt returns a nil
// error; every other outcome returns the recorded attempt with a typed
// refusal the caller maps to its wire code.
func (s *Service) Test(ctx context.Context, id int64) (Attempt, error) {
	if err := s.ready(); err != nil {
		return Attempt{}, err
	}
	conn, err := s.Get(ctx, id)
	if err != nil {
		return Attempt{}, err
	}
	if !conn.Enabled {
		attempt, err := s.record(ctx, id, Attempt{Status: AttemptRefused, Reason: "connection_disabled"})
		if err != nil {
			return Attempt{}, err
		}
		return attempt, &DeliveryRefused{Reason: "connection_disabled"}
	}
	// Current authority is rechecked before the send and again inside the
	// attempt's own write, so a grant withdrawn during the exchange still
	// refuses the record rather than leaving an unrecorded send.
	if err := s.DB.Write(ctx, func(tx *sql.Tx) error { return s.authorize(ctx, tx) }); err != nil {
		return Attempt{}, err
	}
	target := &outbound.Target{
		ID:      strconv.FormatInt(id, 10),
		Origin:  conn.Origin,
		Private: conn.Private,
		Pin:     conn.Pin,
	}
	if credential, err := s.credential(ctx, id); err == nil {
		target.Credential = credential
	}
	parsed, err := url.Parse(conn.URL)
	if err != nil {
		return Attempt{}, ErrInvalid
	}
	response, err := s.HTTP.Do(ctx, outbound.Op{
		Name:               "webhook-test",
		Target:             target,
		Method:             "POST",
		URL:                parsed,
		Body:               `{"event":"connection.test","source":"boxset"}`,
		ContentType:        "application/json",
		ConfigRevision:     conn.Revision,
		CredentialIdentity: purposeOf(id),
	}, nil)
	if err != nil {
		attempt, refusal := classify(err)
		recorded, rerr := s.record(ctx, id, attempt)
		if rerr != nil {
			return Attempt{}, rerr
		}
		return recorded, refusal
	}
	recorded, err := s.record(ctx, id, Attempt{Status: AttemptDelivered, StatusCode: response.Status})
	if err != nil {
		return Attempt{}, err
	}
	return recorded, nil
}

// classify maps one outbound failure onto the recorded attempt and the
// typed refusal the API layer renders.
func classify(err error) (Attempt, error) {
	var failure *outbound.Error
	if errors.As(err, &failure) {
		switch failure.Reason {
		case outbound.ReasonPinMismatch:
			actual := failure.Params["actual"]
			return Attempt{Status: AttemptPinChanged, Reason: failure.Reason, ActualPin: actual},
				&PinChanged{Actual: actual}
		case outbound.ReasonOutcomeUnknown:
			return Attempt{Status: AttemptUnknown, Reason: failure.Reason},
				&DeliveryRefused{Reason: failure.Reason}
		case outbound.ReasonDialDenied, outbound.ReasonRedirectDenied,
			outbound.ReasonHostForbidden, outbound.ReasonRejected, outbound.ReasonAuthFailed:
			return Attempt{Status: AttemptRefused, Reason: failure.Reason},
				&DeliveryRefused{Reason: failure.Reason}
		}
		return Attempt{Status: AttemptFailed, Reason: failure.Reason},
			&DeliveryRefused{Reason: failure.Reason}
	}
	return Attempt{Status: AttemptFailed, Reason: "delivery_failed"},
		&DeliveryRefused{Reason: "delivery_failed"}
}

func (s *Service) record(ctx context.Context, id int64, attempt Attempt) (Attempt, error) {
	var recorded Attempt
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := s.authorize(ctx, tx); err != nil {
			return err
		}
		q := storedb.New(tx)
		attempt.At = s.now().UTC()
		attemptID, err := q.InsertConnectionAttempt(ctx, storedb.InsertConnectionAttemptParams{
			ConnectionID: id, Kind: "test", Status: attempt.Status, Reason: attempt.Reason,
			StatusCode: int64(attempt.StatusCode), ActualPin: attempt.ActualPin,
			CreatedAt: attempt.At.Unix(),
		})
		if err != nil {
			return err
		}
		recorded = attempt
		recorded.ID = attemptID
		return nil
	})
	return recorded, err
}

// seal retires the connection's current credential version and appends
// the next sealed one, the indexer sources' pattern over the one secret
// table. A missingkey error is never rendered: it may hold the secret.
func (s *Service) seal(ctx context.Context, tx *sql.Tx, id int64, plaintext string) error {
	if s.Secrets == nil {
		return ErrUnavailable
	}
	q := storedb.New(tx)
	purpose := purposeOf(id)
	var secretID, version int64
	binding, err := q.GetConnectionSecret(ctx, id)
	switch {
	case err == nil:
		secretID, version = binding.SecretID, binding.Version+1
		if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{
			ID: secretID, Version: binding.Version,
		}); err != nil {
			return err
		}
	case errors.Is(err, sql.ErrNoRows):
		version = 1
		secretID, err = secret.NextID(ctx, tx)
		if err != nil {
			return err
		}
	default:
		return err
	}
	keyID, err := q.GetInstallationKey(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		minted, _, merr := s.Secrets.MintKey()
		if merr != nil {
			return merr
		}
		keyID = minted
		if err := q.SetInstallationKey(ctx, keyID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	keyBytes, err := s.Secrets.ReadKey(keyID)
	if err != nil {
		return err
	}
	nonce, ciphertext, err := secret.Seal(keyBytes, secretID, version, purpose, []byte(plaintext))
	if err != nil {
		return err
	}
	now := s.now().Unix()
	if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
		ID: secretID, Version: version, Purpose: purpose, KeyID: keyID,
		Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: now,
	}); err != nil {
		return err
	}
	return q.InsertConnectionSecret(ctx, storedb.InsertConnectionSecretParams{
		ConnectionID: id, SecretID: secretID, Version: version, Purpose: purpose,
		KeyID: keyID, UpdatedAt: now,
	})
}

func (s *Service) clearSecret(ctx context.Context, tx *sql.Tx, id int64) error {
	q := storedb.New(tx)
	binding, err := q.GetConnectionSecret(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{
		ID: binding.SecretID, Version: binding.Version,
	}); err != nil {
		return err
	}
	return q.DeleteConnectionSecret(ctx, id)
}

// credential exposes the sealed secret to the outbound client without
// retaining its bytes: the client opens it per send, on the approved
// origin only.
func (s *Service) credential(ctx context.Context, id int64) (*outbound.Credential, error) {
	if s.Secrets == nil {
		return nil, ErrUnavailable
	}
	var row storedb.GetCurrentSecretRow
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		binding, err := q.GetConnectionSecret(ctx, id)
		if err != nil {
			return err
		}
		row, err = q.GetCurrentSecret(ctx, binding.SecretID)
		return err
	})
	if err != nil {
		return nil, err
	}
	keyBytes, err := s.Secrets.ReadKey(row.KeyID)
	if err != nil {
		return nil, err
	}
	return &outbound.Credential{
		Header: "Authorization",
		Value: func(context.Context) ([]byte, error) {
			plain, err := secret.Open(keyBytes, row.ID, row.Version, row.Purpose, row.Nonce, row.Ciphertext)
			if err != nil {
				return nil, err
			}
			return []byte("Bearer " + string(plain)), nil
		},
	}, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
