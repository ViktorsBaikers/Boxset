// Package client declares and executes the lower download-client values a grab
// produces: the selected submission, the client item reference, the selected
// member, and the canonical configuration participant both protocol drivers
// share. Configuration is stored once, in the installation database, and every
// save, test and reload reads that one owner.
package client

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Protocol is the release transport.
type Protocol string

const (
	ProtocolUsenet  Protocol = "usenet"
	ProtocolTorrent Protocol = "torrent"
)

// ClientKind is the admitted download client implementation.
type ClientKind string

const (
	ClientQBittorrent      ClientKind = "qbittorrent"
	ClientSABnzbd          ClientKind = "sabnzbd"
	ClientNZBGet           ClientKind = "nzbget"
	ClientTransmission     ClientKind = "transmission"
	ClientTorrentBlackhole ClientKind = "torrent_blackhole"
)

// SaveMode is the closed configuration write mode.
type SaveMode string

const (
	ModeCreate SaveMode = "create"
	ModePatch  SaveMode = "patch"
)

// Submission is one selected release handed to a client after durable intent.
type Submission struct {
	ReleaseKey string   `json:"releaseKey"`
	Title      string   `json:"title"`
	Protocol   Protocol `json:"protocol"`
	ClientID   string   `json:"clientId"`
}

// ItemRef names the client item that accepted a submission.
type ItemRef struct {
	ClientID string `json:"clientId"`
	ItemID   string `json:"itemId"`
}

// SelectedMember is one member of a selected client work.
type SelectedMember struct {
	ItemRef
	Name      string `json:"name"`
	SizeBytes int64  `json:"sizeBytes"`
	// State is the queue-facing state a completed poll observed. An empty value
	// is a member whose driver predates the observation contract and is treated
	// as still downloading, never as completed.
	State       ItemState `json:"state,omitempty"`
	Reason      string    `json:"reason,omitempty"`
	ContentPath string    `json:"contentPath,omitempty"`
}

// ItemState is the canonical client item state the queue records. A driver
// normalizes its protocol's raw status into one of these values; the queue never
// parses protocol strings.
type ItemState string

const (
	ItemDownloading ItemState = "downloading"
	ItemCompleted   ItemState = "completed"
	ItemFailed      ItemState = "failed"
	ItemRemoved     ItemState = "removed"
)

// ItemObservation is one item a poll observed. The queue records the state and
// reason, and a completed item's content path is the physical source a later
// placement reads.
type ItemObservation struct {
	ItemRef
	Name        string    `json:"name"`
	SizeBytes   int64     `json:"sizeBytes"`
	State       ItemState `json:"state"`
	Reason      string    `json:"reason,omitempty"`
	ContentPath string    `json:"contentPath,omitempty"`
}

// Poller is the observation capability a configured driver exposes. A driver
// that does not implement it is not polled instead of being guessed complete.
type Poller interface {
	Observe(context.Context) ([]ItemObservation, error)
}

// sabHistory is the bounded completed/failed page SABnzbd reports. A slot that
// also appears in the queue is still in progress and is observed once from the
// queue list.
type sabHistory struct {
	History struct {
		Slots []sabHistorySlot `json:"slots"`
	} `json:"history"`
}

type sabHistorySlot struct {
	NZOID   string `json:"nzo_id"`
	Name    string `json:"name"`
	Status  string `json:"status"`
	Storage string `json:"storage"`
	Bytes   int64  `json:"bytes"`
}

// Observe reports one qBittorrent info snapshot normalized to the queue's item
// states. A completed torrent keeps seeding, so completion is its own status,
// never absence from the list.
func (q *QBittorrent) Observe(ctx context.Context) ([]ItemObservation, error) {
	response, err := q.authenticated(ctx, outbound.Op{
		Name:   "qbittorrent.info",
		Method: http.MethodGet,
		URL:    &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/torrents/info"},
		Safe:   true,
	})
	if err != nil {
		return nil, err
	}
	var rows []struct {
		Hash        string  `json:"hash"`
		Name        string  `json:"name"`
		Size        int64   `json:"size"`
		State       string  `json:"state"`
		ContentPath string  `json:"content_path"`
		Progress    float64 `json:"progress"`
	}
	if err := json.Unmarshal([]byte(response.Body), &rows); err != nil {
		return nil, fmt.Errorf("client: qbittorrent info: %w", err)
	}
	out := make([]ItemObservation, 0, len(rows))
	for _, row := range rows {
		state, reason := qbittorrentState(row.State)
		out = append(out, ItemObservation{
			ItemRef: ItemRef{ClientID: q.cfg.ID, ItemID: row.Hash}, Name: row.Name,
			SizeBytes: row.Size, State: state, Reason: reason, ContentPath: row.ContentPath,
		})
	}
	return out, nil
}

// qbittorrentState maps qBittorrent's status vocabulary to the queue states. A
// status this build does not know stays downloading: an unknown status is not
// evidence that the item failed or completed.
func qbittorrentState(raw string) (ItemState, string) {
	switch raw {
	case "error", "missingFiles", "unknown":
		return ItemFailed, raw
	case "uploading", "stalledUP", "queuedUP", "pausedUP", "forcedUP", "checkingUP", "moving", "completed":
		return ItemCompleted, ""
	default:
		return ItemDownloading, ""
	}
}

// Observe reports one SABnzbd snapshot: queue slots are in progress and the
// bounded history page names completed or failed slots. The same NZO id keeps
// one identity across both lists.
func (s *SABnzbd) Observe(ctx context.Context) ([]ItemObservation, error) {
	queued, err := s.Sync(ctx)
	if err != nil {
		return nil, err
	}
	response, err := s.http.Do(ctx, outbound.Op{
		Name:   "sabnzbd.history",
		Target: s.target(),
		Method: http.MethodGet,
		URL:    s.api("history", url.Values{"start": {"0"}, "limit": {"100"}}),
		Safe:   true,
	}, nil)
	if err != nil {
		return nil, err
	}
	var parsed sabHistory
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return nil, fmt.Errorf("client: sabnzbd history: %w", err)
	}
	seen := make(map[string]bool, len(queued))
	out := make([]ItemObservation, 0, len(queued)+len(parsed.History.Slots))
	for _, member := range queued {
		seen[member.ItemID] = true
		out = append(out, ItemObservation{ItemRef: member.ItemRef, Name: member.Name, SizeBytes: member.SizeBytes, State: ItemDownloading})
	}
	for _, slot := range parsed.History.Slots {
		// One identity, one observation: a queued slot already reported
		// above stays in progress this poll even if the history page
		// (read after the queue) already shows its terminal state.
		if slot.NZOID == "" || seen[slot.NZOID] {
			continue
		}
		seen[slot.NZOID] = true
		state, reason := sabHistoryState(slot)
		out = append(out, ItemObservation{
			ItemRef: ItemRef{ClientID: s.cfg.ID, ItemID: slot.NZOID}, Name: slot.Name,
			SizeBytes: slot.Bytes, State: state, Reason: reason, ContentPath: slot.Storage,
		})
	}
	return out, nil
}

// sabHistoryState normalizes one SABnzbd history slot. The history page
// mixes active post-processing slots (status Extracting/Moving/Verifying/
// Repairing/Running/QuickCheck, empty storage) with persisted terminal
// rows. Only a Completed row carrying its final storage path is completed;
// anything still post-processing stays downloading with that reason, never
// completed on transport evidence alone.
func sabHistoryState(slot sabHistorySlot) (ItemState, string) {
	switch slot.Status {
	case "Completed":
		if slot.Storage != "" {
			return ItemCompleted, ""
		}
		return ItemDownloading, "postprocessing"
	case "Failed":
		return ItemFailed, "client_failed"
	case "Extracting", "Moving", "Verifying", "Repairing", "Running", "QuickCheck", "Queued":
		return ItemDownloading, "postprocessing"
	default:
		return ItemDownloading, ""
	}
}

// Artifact is one validated spool source a client upload consumes. Open returns
// a fresh reader at byte zero for each physical attempt; the source owns the
// handle and the bound.
type Artifact struct {
	Kind      string
	SizeBytes int64
	Open      func(context.Context) (io.ReadCloser, error)
}

// Driver is the protocol participant a configured client exposes.
type Driver interface {
	Test(ctx context.Context) error
	Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error)
	Locate(ctx context.Context, ref ItemRef) (SelectedMember, error)
	Sync(ctx context.Context) ([]SelectedMember, error)
	Remove(ctx context.Context, ref ItemRef) error
}

var (
	// ErrConfigNotFound: no configuration row has this identifier.
	ErrConfigNotFound = errors.New("client: config_not_found")
	// ErrConfigConflict: the configuration revision or the request tuple changed
	// under a writer that already committed a different acceptance.
	ErrConfigConflict = errors.New("client: config_conflict")
	// ErrConfigKey: the supplied key is not the installation key a fresh write
	// may seal under, or its bytes do not match its fingerprint.
	ErrConfigKey = errors.New("client: config_key_refused")
	// ErrConfigReplayKey: replay needs the exact retained digest key, not today's
	// rotated installation key.
	ErrConfigReplayKey = errors.New("client: config_replay_key")
	// ErrConfigSchema: the supplied schema revision or digest is not the admitted
	// schema of this configuration.
	ErrConfigSchema = errors.New("client: config_schema_refused")
	// ErrConfigField: a field mask, value or credential action is not admitted.
	ErrConfigField = errors.New("client: config_field_refused")
	// ErrConfigEmptyPatch: a patch carries no non-secret change and no secret
	// replace or optional clear.
	ErrConfigEmptyPatch = errors.New("client: config_patch_empty")
	// ErrConfigRequired: an admitted required secret has no value after the write.
	ErrConfigRequired = errors.New("client: config_secret_required")
	// ErrConfigRequest: the request identity is not one canonical tuple.
	ErrConfigRequest = errors.New("client: config_request_refused")
	// ErrPinMismatch: the peer certificate does not present the confirmed SPKI.
	ErrPinMismatch = errors.New("client: tls_pin_mismatch")
	// ErrPinRequired: the configured client carries a confirmed pin but the
	// composed outbound client was not built for that pin.
	ErrPinRequired = errors.New("client: tls_pin_not_composed")
	// ErrItemNotFound: the named item is not present in the client.
	ErrItemNotFound = errors.New("client: item_not_found")
)

// ConfigKey is request-scoped key material. It is never stored, logged or
// retained beyond the call that seals or verifies a receipt.
type ConfigKey struct {
	ID    string
	Bytes []byte
}

// ConfigSchemaQuery names the admitted profile whose field inventory is wanted.
type ConfigSchemaQuery struct {
	ClientID       string
	Kind           ClientKind
	Implementation string
	Version        string
	APIVersion     string
}

// FieldSchema is one admitted non-secret or secret configuration field.
type FieldSchema struct {
	Field     string `json:"field"`
	Type      string `json:"type"`
	Required  bool   `json:"required"`
	Secret    bool   `json:"secret"`
	ReadOnly  bool   `json:"readOnly"`
	Nullable  bool   `json:"nullable"`
	MaxLength int    `json:"maxLength,omitempty"`
}

// ConfigSchema is the complete admitted field inventory of one profile.
type ConfigSchema struct {
	ID             string        `json:"id"`
	Revision       int64         `json:"revision"`
	Digest         string        `json:"digest"`
	Implementation string        `json:"implementation"`
	Version        string        `json:"version"`
	APIVersion     string        `json:"apiVersion"`
	Fields         []FieldSchema `json:"fields"`
}

// ConfigRequest is the immutable request identity a save or replay carries.
type ConfigRequest struct {
	Mode      SaveMode
	ClientID  string
	RequestID string
}

// ConfigValues is the public non-secret proposal of one save. A nil field is
// omitted and keeps the current value.
type ConfigValues struct {
	Name                     *string           `json:"name,omitempty"`
	Enabled                  *bool             `json:"enabled,omitempty"`
	Priority                 *int              `json:"priority,omitempty"`
	OriginScheme             *string           `json:"originScheme,omitempty"`
	OriginHost               *string           `json:"originHost,omitempty"`
	OriginPort               *int              `json:"originPort,omitempty"`
	TLSPinSPKI               *string           `json:"tlsPinSPKI,omitempty"`
	Category                 *string           `json:"category,omitempty"`
	RemoveCompletedDownloads *bool             `json:"removeCompletedDownloads,omitempty"`
	RemoveFailedDownloads    *bool             `json:"removeFailedDownloads,omitempty"`
	Settings                 map[string]string `json:"settings,omitempty"`
}

// ConfigSecretWrite is one explicit credential action. Keep forbids a value;
// replace requires 1..4096 bytes; clear is valid only for an optional field.
type ConfigSecretWrite struct {
	Field  string `json:"field"`
	Action string `json:"action"`
	Value  []byte `json:"-"`
}

const (
	SecretKeep    = "keep"
	SecretReplace = "replace"
	SecretClear   = "clear"
)

// ConfigSave is one create or patch proposal. SchemaRevision/Digest bind the
// admitted schema the caller read; Values.ID is the same configured token.
type ConfigSave struct {
	Request          ConfigRequest
	Kind             ClientKind
	Implementation   string
	Version          string
	APIVersion       string
	ExpectedRevision *int64
	SchemaRevision   int64
	SchemaDigest     string
	Fields           []string
	Values           ConfigValues
	Secrets          []ConfigSecretWrite
}

// ConfigReceipt is the immutable accepted request. ID is the required job id;
// Revision is fixed 1 for the acceptance receipt, never the job revision.
type ConfigReceipt struct {
	ID                   int64  `json:"id"`
	Revision             int64  `json:"revision"`
	Mode                 string `json:"mode"`
	RequestID            string `json:"requestId"`
	InstallationID       string `json:"installationId"`
	SubjectKey           string `json:"subjectKey"`
	SubjectKind          string `json:"subjectKind"`
	ClientID             string `json:"clientId"`
	ConfigRevision       int64  `json:"configRevision"`
	SchemaID             string `json:"schemaId"`
	SchemaRevision       int64  `json:"schemaRevision"`
	SchemaDigest         string `json:"schemaDigest"`
	RequestScopeDigest   string `json:"requestScopeDigest"`
	PayloadDigest        string `json:"payloadDigest"`
	DigestKeyID          string `json:"-"`
	ConfigDigest         string `json:"-"`
	SecretBindingsDigest string `json:"-"`
	CommittedAt          int64  `json:"committedAt"`
}

// ClientConfig is one loaded canonical configuration. Credential bindings are
// private: the driver resolves their values only at the call that needs them.
type ClientConfig struct {
	ID                       string
	Revision                 int64
	Kind                     ClientKind
	Name                     string
	Enabled                  bool
	Protocol                 Protocol
	Priority                 int
	Implementation           string
	Version                  string
	APIVersion               string
	OriginScheme             string
	OriginHost               string
	OriginPort               int
	TLSPinSPKI               string
	Category                 string
	ScopeRevision            int64
	Settings                 map[string]string
	RemoveCompletedDownloads *bool
	RemoveFailedDownloads    *bool
	CreatedAt                int64
	UpdatedAt                int64
	Credentials              []ConfigCredentialBinding
}

// ConfigCredentialBinding names one encrypted secret version; the value stays in
// the secret store until a protocol call resolves it.
type ConfigCredentialBinding struct {
	Field         string
	SecretID      int64
	SecretVersion int64
	Purpose       string
}

// ConfigSaveResult is one accepted or replayed save. Config is the authorized
// current configuration; Receipt is the immutable older acceptance on replay.
type ConfigSaveResult struct {
	Config   ClientConfig
	Receipt  ConfigReceipt
	Replayed bool
}

// ConfigService is the one configuration participant. It owns the single writer
// call that accepts configuration, field-bound secrets and the required local
// handoff together.
type ConfigService struct {
	db   *store.DB
	keys *secret.Store
	now  func() time.Time
}

// NewConfigService returns the participant over one installation store.
func NewConfigService(db *store.DB, keys *secret.Store) *ConfigService {
	return &ConfigService{db: db, keys: keys, now: func() time.Time { return time.Now().UTC() }}
}

// ReadSchema returns the admitted field inventory of an existing configuration,
// or the server-owned inventory of an explicit create profile.
func (s *ConfigService) ReadSchema(ctx context.Context, actor auth.Actor, query ConfigSchemaQuery, current auth.CurrentAuthority) (ConfigSchema, error) {
	now := s.now()
	var schema ConfigSchema
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := actor.Recheck(ctx, q, "providers:manage", now, current); err != nil {
			return err
		}
		if query.ClientID != "" {
			configRow, err := q.GetClientConfigByID(ctx, query.ClientID)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrConfigNotFound
			} else if err != nil {
				return err
			}
			row, err := q.GetClientConfigSchema(ctx, query.ClientID)
			if err != nil {
				return err
			}
			schema, err = schemaFromRow(row, ClientKind(configRow.Kind))
			return err
		}
		var err error
		schema, err = defaultSchema(query.Kind, query.Implementation, query.Version, query.APIVersion)
		return err
	})
	return schema, err
}

// FindReceipt returns the immutable acceptance of an exact request scope. No
// row is sql.ErrNoRows after current authorization; a damaged row is an error.
func (s *ConfigService) FindReceipt(ctx context.Context, actor auth.Actor, request ConfigRequest, current auth.CurrentAuthority) (ConfigReceipt, error) {
	now := s.now()
	var receipt ConfigReceipt
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		principal, err := actor.Recheck(ctx, q, "providers:manage", now, current)
		if err != nil {
			return err
		}
		subject, err := auth.PersistentSubjectFor(principal)
		if err != nil {
			return err
		}
		installation, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		if err := auth.ValidatePersistentSubject(installation.InstallID, subject); err != nil {
			return err
		}
		scope := receiptScope(installation.InstallID, subject, request)
		_, dedupe, err := storedb.ClientConfigRequestDigests(scope)
		if err != nil {
			return err
		}
		row, err := q.FindClientConfigRequest(ctx, dedupe)
		if err != nil {
			return err
		}
		params, err := storedb.DecodeClientConfigReceiptParams(row.Params)
		if err != nil {
			return err
		}
		if !sameScope(params.Scope, scope) {
			return ErrConfigConflict
		}
		receipt = receiptOf(row.ID, params)
		return nil
	})
	return receipt, err
}

// Save accepts one configuration create or patch. The writer rechecks current
// authority, resolves replay before stale revision, writes configuration,
// field-bound secrets and the required local handoff in one transaction, and
// returns a result that is provisional until the outer commit succeeds.
func (s *ConfigService) Save(ctx context.Context, actor auth.Actor, save ConfigSave, key ConfigKey, current auth.CurrentAuthority) (ConfigSaveResult, error) {
	if err := validateSaveShape(save); err != nil {
		return ConfigSaveResult{}, err
	}
	if len(key.Bytes) != secret.KeySize || !validDigest(key.ID) || secret.Fingerprint(key.Bytes) != key.ID {
		return ConfigSaveResult{}, ErrConfigKey
	}
	now := s.now()
	var result ConfigSaveResult
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		principal, err := actor.Recheck(ctx, q, "providers:manage", now, current)
		if err != nil {
			return err
		}
		subject, err := auth.PersistentSubjectFor(principal)
		if err != nil {
			return err
		}
		installation, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		if err := auth.ValidatePersistentSubject(installation.InstallID, subject); err != nil {
			return err
		}
		scope := receiptScope(installation.InstallID, subject, save.Request)
		scopeDigest, dedupeKey, err := storedb.ClientConfigRequestDigests(scope)
		if err != nil {
			return err
		}

		existing, err := q.FindClientConfigRequest(ctx, dedupeKey)
		switch {
		case err == nil:
			return s.replay(ctx, q, save, key, scope, scopeDigest, existing, &result)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		}

		return s.accept(ctx, tx, q, installation, subject, save, key, scope, scopeDigest, dedupeKey, now, &result)
	})
	if err != nil {
		return ConfigSaveResult{}, err
	}
	return result, nil
}

// LoadConfig returns one canonical configuration, its schema and credential
// bindings by client id. It performs no current-authorization decision: callers
// use it only after an authorized save, on the startup path that already owns
// the database, or in a test fixture.
func (s *ConfigService) LoadConfig(ctx context.Context, clientID string) (ClientConfig, ConfigSchema, error) {
	var cfg ClientConfig
	var schema ConfigSchema
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetClientConfigByID(ctx, clientID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrConfigNotFound
		}
		if err != nil {
			return err
		}
		cfg, err = configFromRow(row)
		if err != nil {
			return err
		}
		schemaRow, err := q.GetClientConfigSchema(ctx, clientID)
		if err != nil {
			return err
		}
		if schema, err = schemaFromRow(schemaRow, cfg.Kind); err != nil {
			return err
		}
		bindings, err := q.ListClientConfigCredentials(ctx, clientID)
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			cfg.Credentials = append(cfg.Credentials, ConfigCredentialBinding{
				Field: binding.Field, SecretID: binding.SecretID, SecretVersion: binding.SecretVersion, Purpose: binding.Purpose,
			})
		}
		return nil
	})
	return cfg, schema, err
}

// OpenCredentials resolves the encrypted value of each binding for one driver
// construction. The values live only in the returned map; no caller receives
// ciphertext or key material.
func (s *ConfigService) OpenCredentials(ctx context.Context, cfg ClientConfig) (map[string][]byte, error) {
	out := map[string][]byte{}
	for _, binding := range cfg.Credentials {
		var row storedb.GetCurrentSecretRow
		err := s.db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			row, err = storedb.New(tx).GetCurrentSecret(ctx, binding.SecretID)
			return err
		})
		if err != nil {
			return nil, fmt.Errorf("client: credential %s: %w", binding.Field, err)
		}
		if row.Version != binding.SecretVersion || row.Purpose != binding.Purpose {
			return nil, ErrConfigField
		}
		key, err := s.keys.ReadKey(row.KeyID)
		if err != nil {
			return nil, err
		}
		value, err := secret.Open(key, row.ID, row.Version, row.Purpose, row.Nonce, row.Ciphertext)
		if err != nil {
			return nil, err
		}
		out[binding.Field] = value
	}
	return out, nil
}

// NewDriver loads one configured client and returns its protocol participant.
// transportPin is the SPKI the caller composed the shared outbound client for; a
// stored confirmed pin must match it, so a stored pin never rides an unpinned
// exchange. Build the client with PinnedTransport(transportPin).
func NewDriver(ctx context.Context, service *ConfigService, httpClient *outbound.Client, transportPin, clientID string) (Driver, error) {
	cfg, _, err := service.LoadConfig(ctx, clientID)
	if err != nil {
		return nil, err
	}
	if cfg.TLSPinSPKI != "" && cfg.TLSPinSPKI != transportPin {
		return nil, ErrPinRequired
	}
	creds, err := service.OpenCredentials(ctx, cfg)
	if err != nil {
		return nil, err
	}
	switch cfg.Kind {
	case ClientQBittorrent:
		if cfg.Implementation == DecypharrQBitImplementation {
			return NewDecypharrQBit(cfg, httpClient, creds)
		}
		if cfg.Implementation == RdtQBitImplementation {
			return NewRdtQBit(cfg, httpClient, creds)
		}
		return NewQBittorrent(cfg, httpClient, creds)
	case ClientSABnzbd:
		if cfg.Implementation == DecypharrSABImplementation {
			return NewDecypharrSAB(cfg, httpClient, creds)
		}
		if cfg.Implementation == RdtSABImplementation {
			return NewRdtSAB(cfg, httpClient, creds)
		}
		return NewSABnzbd(cfg, httpClient, creds)
	case ClientTorrentBlackhole:
		return NewTorrentBlackhole(cfg)
	}
	return nil, ErrConfigField
}

// Capability knowledge is one admitted Test result. Revision advances only when
// the complete payload changes.
type CapabilityKnowledge struct {
	Revision int64
	Digest   string
	Payload  string
	TestedAt int64
}

// RecordCapability stores one admitted client capability snapshot after a Test.
func (s *ConfigService) RecordCapability(ctx context.Context, clientID string, knowledge CapabilityKnowledge) error {
	if clientID == "" || knowledge.Revision <= 0 || !validDigest(knowledge.Digest) ||
		!json.Valid([]byte(knowledge.Payload)) || len(knowledge.Payload) > 65536 || knowledge.TestedAt <= 0 {
		return ErrConfigField
	}
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertClientConfigCapability(ctx, storedb.InsertClientConfigCapabilityParams{
			ClientID: clientID, Revision: knowledge.Revision, Digest: knowledge.Digest, Payload: knowledge.Payload, TestedAt: knowledge.TestedAt,
		})
	})
}

func (s *ConfigService) replay(ctx context.Context, q *storedb.Queries, save ConfigSave, key ConfigKey, scope storedb.ClientConfigRequestScope, scopeDigest string, existing storedb.FindClientConfigRequestRow, result *ConfigSaveResult) error {
	params, err := storedb.DecodeClientConfigReceiptParams(existing.Params)
	if err != nil {
		return err
	}
	if !sameScope(params.Scope, scope) || params.RequestScopeDigest != scopeDigest {
		return ErrConfigConflict
	}
	if key.ID != params.DigestKeyID {
		return ErrConfigReplayKey
	}
	payload, err := payloadDigest(key.Bytes, save, scopeDigest)
	if err != nil {
		return err
	}
	if payload != params.PayloadDigest {
		return ErrConfigConflict
	}
	cfg, _, err := loadConfigTx(ctx, q, scope.ClientID)
	if err != nil {
		return err
	}
	result.Config = cfg
	result.Receipt = receiptOf(existing.ID, params)
	result.Replayed = true
	return nil
}

func (s *ConfigService) accept(ctx context.Context, tx *sql.Tx, q *storedb.Queries, installation storedb.GetInstallationRow, subject auth.PersistentSubject, save ConfigSave, key ConfigKey, scope storedb.ClientConfigRequestScope, scopeDigest, dedupeKey string, now time.Time, result *ConfigSaveResult) error {
	// A fresh acceptance seals under the installation's current key and nothing
	// else. Replay above used the retained receipt key and never reaches here.
	currentKey, err := q.GetInstallationKey(ctx)
	if err != nil {
		return err
	}
	if currentKey != key.ID {
		return ErrConfigKey
	}

	existing, err := q.GetClientConfigByID(ctx, save.Request.ClientID)
	hasConfig := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if save.Request.Mode == ModeCreate {
		if hasConfig {
			return ErrConfigConflict
		}
	} else {
		if !hasConfig {
			return ErrConfigNotFound
		}
		if save.ExpectedRevision == nil || existing.Revision != *save.ExpectedRevision {
			return ErrConfigConflict
		}
	}

	schema, err := admittedSchema(ctx, q, save, ClientKind(existing.Kind), hasConfig)
	if err != nil {
		return err
	}
	if save.SchemaRevision != schema.Revision || save.SchemaDigest != schema.Digest {
		return ErrConfigSchema
	}
	base, err := configFromRow(existing)
	if !hasConfig {
		base = defaultConfig(save)
	}
	if err != nil {
		return err
	}
	merged, err := applyValues(base, save, schema)
	if err != nil {
		return err
	}
	if save.Request.Mode == ModePatch && !hasConfigChange(save) && len(replaceOrClear(save.Secrets)) == 0 {
		return ErrConfigEmptyPatch
	}

	payload, err := payloadDigest(key.Bytes, save, scopeDigest)
	if err != nil {
		return err
	}
	configDigest, err := configDigest(key.Bytes, merged)
	if err != nil {
		return err
	}

	merged.Revision = 1
	nowUnix := now.Unix()
	merged.CreatedAt = nowUnix
	merged.UpdatedAt = nowUnix
	if hasConfig {
		merged.Revision = existing.Revision + 1
		merged.CreatedAt = existing.CreatedAt
		n, err := q.CASClientConfig(ctx, storedb.CASClientConfigParams{
			Revision:                 merged.Revision,
			Name:                     merged.Name,
			Enabled:                  boolInt(merged.Enabled),
			Priority:                 int64(merged.Priority),
			OriginScheme:             merged.OriginScheme,
			OriginHost:               merged.OriginHost,
			OriginPort:               int64(merged.OriginPort),
			TLSPinSPKI:               nullString(merged.TLSPinSPKI),
			Category:                 merged.Category,
			ScopeRevision:            merged.ScopeRevision,
			Settings:                 encodeSettings(merged.Settings),
			RemoveCompletedDownloads: optionalBool(merged.RemoveCompletedDownloads),
			RemoveFailedDownloads:    optionalBool(merged.RemoveFailedDownloads),
			UpdatedAt:                nowUnix,
			ID:                       merged.ID,
			RevisionOld:              existing.Revision,
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConfigConflict
		}
	} else {
		err := q.InsertClientConfig(ctx, storedb.InsertClientConfigParams{
			ID:                       merged.ID,
			Revision:                 merged.Revision,
			Kind:                     string(merged.Kind),
			Name:                     merged.Name,
			Enabled:                  boolInt(merged.Enabled),
			Protocol:                 string(merged.Protocol),
			Priority:                 int64(merged.Priority),
			Implementation:           merged.Implementation,
			Version:                  merged.Version,
			APIVersion:               merged.APIVersion,
			OriginScheme:             merged.OriginScheme,
			OriginHost:               merged.OriginHost,
			OriginPort:               int64(merged.OriginPort),
			TLSPinSPKI:               nullString(merged.TLSPinSPKI),
			Category:                 merged.Category,
			ScopeRevision:            merged.ScopeRevision,
			Settings:                 encodeSettings(merged.Settings),
			RemoveCompletedDownloads: optionalBool(merged.RemoveCompletedDownloads),
			RemoveFailedDownloads:    optionalBool(merged.RemoveFailedDownloads),
			CreatedAt:                nowUnix,
			UpdatedAt:                nowUnix,
		})
		if err != nil {
			return err
		}
		fields, err := json.Marshal(schema.Fields)
		if err != nil {
			return err
		}
		if err := q.InsertClientConfigSchema(ctx, storedb.InsertClientConfigSchemaParams{
			ClientID:       merged.ID,
			Revision:       schema.Revision,
			Digest:         schema.Digest,
			Implementation: schema.Implementation,
			Version:        schema.Version,
			APIVersion:     schema.APIVersion,
			Fields:         string(fields),
		}); err != nil {
			return err
		}
	}

	// A save makes the client poll due under the one stored interval. Seeding the
	// row here means a client configured after the composition starts polling
	// without a restart; an unchanged interval keeps the stored instant.
	if _, err := tx.ExecContext(ctx, `INSERT INTO schedule (name, kind, rule, interval_s, next_due_at, revision)
		SELECT 'client.poll', 'client.poll', 'interval', interval_seconds, ?, 1
		FROM download_poll_config WHERE id = 1
		ON CONFLICT (name) DO UPDATE SET
			interval_s = excluded.interval_s,
			next_due_at = CASE WHEN schedule.interval_s <> excluded.interval_s
				THEN excluded.next_due_at ELSE schedule.next_due_at END,
			revision = schedule.revision + CASE WHEN schedule.interval_s <> excluded.interval_s
				THEN 1 ELSE 0 END`, now.Unix()); err != nil {
		return err
	}

	credentials, err := applySecrets(ctx, tx, q, save, schema, key, now.Unix())
	if err != nil {
		return err
	}
	for _, field := range schema.Fields {
		if field.Secret && field.Required && !hasCredential(credentials, field.Field) {
			return ErrConfigRequired
		}
	}
	bindingsDigest, err := bindingsDigest(key.Bytes, save.Request.ClientID, credentials)
	if err != nil {
		return err
	}
	merged.Credentials = credentials

	receipt := ConfigReceipt{
		Revision:             1,
		Mode:                 string(save.Request.Mode),
		RequestID:            save.Request.RequestID,
		InstallationID:       scope.InstallationID,
		SubjectKey:           scope.SubjectKey,
		SubjectKind:          scope.SubjectKind,
		ClientID:             scope.ClientID,
		ConfigRevision:       merged.Revision,
		SchemaID:             schema.ID,
		SchemaRevision:       schema.Revision,
		SchemaDigest:         schema.Digest,
		RequestScopeDigest:   scopeDigest,
		PayloadDigest:        payload,
		DigestKeyID:          key.ID,
		ConfigDigest:         configDigest,
		SecretBindingsDigest: bindingsDigest,
		CommittedAt:          nowUnix,
	}
	params := storedb.ClientConfigReceiptParams{
		Scope:                scope,
		ConfigRevision:       receipt.ConfigRevision,
		SchemaID:             receipt.SchemaID,
		SchemaRevision:       receipt.SchemaRevision,
		SchemaDigest:         receipt.SchemaDigest,
		RequestScopeDigest:   receipt.RequestScopeDigest,
		PayloadDigest:        receipt.PayloadDigest,
		DigestKeyID:          receipt.DigestKeyID,
		ConfigDigest:         receipt.ConfigDigest,
		SecretBindingsDigest: receipt.SecretBindingsDigest,
		CommittedAt:          receipt.CommittedAt,
	}
	jobParams, err := storedb.EncodeClientConfigReceiptParams(params)
	if err != nil {
		return err
	}
	jobID, created, err := store.EnqueueJob(ctx, tx, store.JobIntent{
		Kind:           storedb.ClientConfigKind,
		Class:          store.JobRequired,
		Lane:           store.JobBackground,
		DedupeKey:      dedupeKey,
		ConcurrencyKey: "client.config:" + digestHex([]byte(scope.ClientID)),
		Params:         jobParams,
		MaxAttempts:    1,
		DueAt:          nowUnix,
		CreatedBy:      subjectUserID(scope),
	})
	if err != nil {
		return err
	}
	if !created {
		return ErrConfigConflict
	}
	receipt.ID = jobID
	result.Config = merged
	result.Receipt = receipt
	result.Replayed = false
	return nil
}

func defaultConfig(save ConfigSave) ClientConfig {
	cfg := ClientConfig{
		ID:             save.Request.ClientID,
		Kind:           save.Kind,
		Name:           save.Request.ClientID,
		Enabled:        true,
		Priority:       5,
		Implementation: save.Implementation,
		Version:        save.Version,
		APIVersion:     save.APIVersion,
		ScopeRevision:  1,
		Settings:       map[string]string{},
	}
	switch save.Kind {
	case ClientQBittorrent, ClientTransmission:
		cfg.Protocol = ProtocolTorrent
	case ClientTorrentBlackhole:
		cfg.Protocol = ProtocolTorrent
		cfg.OriginScheme, cfg.OriginHost, cfg.OriginPort = "https", "blackhole.invalid", 443
	case ClientSABnzbd, ClientNZBGet:
		cfg.Protocol = ProtocolUsenet
	}
	return cfg
}

func applyValues(base ClientConfig, save ConfigSave, schema ConfigSchema) (ClientConfig, error) {
	out := base
	if err := validateFieldMask(save, schema); err != nil {
		return ClientConfig{}, err
	}
	masked := map[string]bool{}
	for _, field := range save.Fields {
		masked[field] = true
	}
	out.Settings = map[string]string{}
	for key, value := range base.Settings {
		out.Settings[key] = value
	}
	set := func(field string, present bool) error {
		if present && !masked[field] {
			return ErrConfigField
		}
		return nil
	}
	if err := set("name", save.Values.Name != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.Name != nil {
		out.Name = *save.Values.Name
	}
	if err := set("enabled", save.Values.Enabled != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.Enabled != nil {
		out.Enabled = *save.Values.Enabled
	}
	if err := set("priority", save.Values.Priority != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.Priority != nil {
		out.Priority = *save.Values.Priority
	}
	if err := set("originScheme", save.Values.OriginScheme != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.OriginScheme != nil {
		out.OriginScheme = strings.ToLower(*save.Values.OriginScheme)
	}
	if err := set("originHost", save.Values.OriginHost != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.OriginHost != nil {
		out.OriginHost = strings.ToLower(strings.TrimSuffix(*save.Values.OriginHost, "."))
	}
	if err := set("originPort", save.Values.OriginPort != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.OriginPort != nil {
		out.OriginPort = *save.Values.OriginPort
	}
	pinMasked := masked["tlsPin"] || masked["tlsPinSPKI"]
	if save.Values.TLSPinSPKI != nil && !pinMasked {
		return ClientConfig{}, ErrConfigField
	}
	if save.Values.TLSPinSPKI != nil {
		out.TLSPinSPKI = *save.Values.TLSPinSPKI
	}
	if err := set("category", save.Values.Category != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.Category != nil {
		out.Category = *save.Values.Category
	}
	if err := set("removeCompletedDownloads", save.Values.RemoveCompletedDownloads != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.RemoveCompletedDownloads != nil {
		out.RemoveCompletedDownloads = save.Values.RemoveCompletedDownloads
	}
	if err := set("removeFailedDownloads", save.Values.RemoveFailedDownloads != nil); err != nil {
		return ClientConfig{}, err
	}
	if save.Values.RemoveFailedDownloads != nil {
		out.RemoveFailedDownloads = save.Values.RemoveFailedDownloads
	}
	for key, value := range save.Values.Settings {
		if !masked[key] {
			return ClientConfig{}, ErrConfigField
		}
		out.Settings[key] = value
	}
	if err := validateConfig(out, schema); err != nil {
		return ClientConfig{}, err
	}
	return out, nil
}

func validateConfig(cfg ClientConfig, _ ConfigSchema) error {
	if cfg.ID == "" || len(cfg.Name) < 1 || len(cfg.Name) > 256 || cfg.Priority < 1 || cfg.Priority > 1000 ||
		len(cfg.Implementation) < 1 || len(cfg.Implementation) > 128 ||
		len(cfg.Version) < 1 || len(cfg.Version) > 128 || len(cfg.APIVersion) < 1 || len(cfg.APIVersion) > 128 ||
		(cfg.OriginScheme != "http" && cfg.OriginScheme != "https") ||
		len(cfg.OriginHost) < 1 || len(cfg.OriginHost) > 255 ||
		cfg.OriginPort < 1 || cfg.OriginPort > 65535 || len(cfg.Category) > 64 || cfg.ScopeRevision <= 0 {
		return ErrConfigField
	}
	if cfg.TLSPinSPKI != "" {
		if raw, err := base64.StdEncoding.DecodeString(cfg.TLSPinSPKI); err != nil || len(raw) != sha256.Size {
			return ErrConfigField
		}
	}
	switch cfg.Kind {
	case ClientTorrentBlackhole:
		if cfg.Protocol != ProtocolTorrent || cfg.Settings["watchDirectory"] == "" {
			return ErrConfigField
		}
	case ClientQBittorrent, ClientTransmission:
		if cfg.Protocol != ProtocolTorrent {
			return ErrConfigField
		}
		if (cfg.Implementation == DecypharrQBitImplementation || cfg.Implementation == RdtQBitImplementation) && cfg.Settings["startPaused"] != "" {
			return ErrConfigField
		}
	case ClientSABnzbd, ClientNZBGet:
		if cfg.Protocol != ProtocolUsenet {
			return ErrConfigField
		}
	default:
		return ErrConfigField
	}
	return nil
}

func validateFieldMask(save ConfigSave, schema ConfigSchema) error {
	server := map[string]bool{
		"name": true, "enabled": true, "priority": true,
		"originScheme": true, "originHost": true, "originPort": true,
		"tlsPin": true, "tlsPinSPKI": true, "category": true,
		"removeCompletedDownloads": true, "removeFailedDownloads": true, "settings": true,
	}
	for _, field := range save.Fields {
		if server[field] {
			continue
		}
		admitted, ok := fieldOf(schema, field)
		if !ok || admitted.Secret || admitted.ReadOnly {
			return ErrConfigField
		}
	}
	for key := range save.Values.Settings {
		admitted, ok := fieldOf(schema, key)
		if !ok || admitted.Secret || admitted.ReadOnly {
			return ErrConfigField
		}
	}
	return nil
}

func validateSaveShape(save ConfigSave) error {
	if save.Request.Mode != ModeCreate && save.Request.Mode != ModePatch {
		return ErrConfigRequest
	}
	if !validToken(save.Request.ClientID, 128) || len(save.Request.RequestID) != 32 ||
		strings.ToLower(save.Request.RequestID) != save.Request.RequestID {
		return ErrConfigRequest
	}
	if _, err := hex.DecodeString(save.Request.RequestID); err != nil {
		return ErrConfigRequest
	}
	if save.Request.Mode == ModeCreate && save.ExpectedRevision != nil ||
		save.Request.Mode == ModePatch && (save.ExpectedRevision == nil || *save.ExpectedRevision <= 0) {
		return ErrConfigRequest
	}
	if save.SchemaRevision <= 0 || !validDigest(save.SchemaDigest) {
		return ErrConfigSchema
	}
	if len(save.Fields) > 128 {
		return ErrConfigField
	}
	seen := map[string]bool{}
	for _, field := range save.Fields {
		if !validToken(field, 128) || seen[field] {
			return ErrConfigField
		}
		seen[field] = true
	}
	seen = map[string]bool{}
	for _, secretWrite := range save.Secrets {
		if !validToken(secretWrite.Field, 128) || seen[secretWrite.Field] {
			return ErrConfigField
		}
		seen[secretWrite.Field] = true
		switch secretWrite.Action {
		case SecretKeep:
			if len(secretWrite.Value) != 0 {
				return ErrConfigField
			}
		case SecretReplace:
			if len(secretWrite.Value) < 1 || len(secretWrite.Value) > 4096 {
				return ErrConfigField
			}
		case SecretClear:
			if len(secretWrite.Value) != 0 {
				return ErrConfigField
			}
		default:
			return ErrConfigField
		}
	}
	return nil
}

func admittedSchema(ctx context.Context, q *storedb.Queries, save ConfigSave, existingKind ClientKind, hasConfig bool) (ConfigSchema, error) {
	if hasConfig {
		row, err := q.GetClientConfigSchema(ctx, save.Request.ClientID)
		if err != nil {
			return ConfigSchema{}, err
		}
		return schemaFromRow(row, existingKind)
	}
	return defaultSchema(save.Kind, save.Implementation, save.Version, save.APIVersion)
}

func applySecrets(ctx context.Context, tx *sql.Tx, q *storedb.Queries, save ConfigSave, schema ConfigSchema, key ConfigKey, now int64) ([]ConfigCredentialBinding, error) {
	bindings := map[string]ConfigCredentialBinding{}
	existingRows, err := q.ListClientConfigCredentials(ctx, save.Request.ClientID)
	if err != nil {
		return nil, err
	}
	for _, row := range existingRows {
		bindings[row.Field] = ConfigCredentialBinding{Field: row.Field, SecretID: row.SecretID, SecretVersion: row.SecretVersion, Purpose: row.Purpose}
	}
	for _, secretWrite := range save.Secrets {
		field, ok := fieldOf(schema, secretWrite.Field)
		if !ok || !field.Secret {
			return nil, ErrConfigField
		}
		existing, hasExisting := bindings[secretWrite.Field]
		switch secretWrite.Action {
		case SecretKeep:
			if !hasExisting && field.Required {
				return nil, ErrConfigRequired
			}
		case SecretReplace:
			purpose := credentialPurpose(save.Request.ClientID, secretWrite.Field)
			id, err := secret.NextID(ctx, tx)
			if err != nil {
				return nil, err
			}
			nonce, ciphertext, err := secret.Seal(key.Bytes, id, 1, purpose, secretWrite.Value)
			if err != nil {
				return nil, err
			}
			if hasExisting {
				if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: existing.SecretID, Version: existing.SecretVersion}); err != nil {
					return nil, err
				}
				// The binding is keyed (client_id, field); replace it before
				// inserting the new secret or the insert collides.
				if _, err := q.DeleteClientConfigCredential(ctx, storedb.DeleteClientConfigCredentialParams{ClientID: save.Request.ClientID, Field: secretWrite.Field}); err != nil {
					return nil, err
				}
			}
			if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
				ID: id, Version: 1, Purpose: purpose, KeyID: key.ID, Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: now,
			}); err != nil {
				return nil, err
			}
			if err := q.InsertClientConfigCredential(ctx, storedb.InsertClientConfigCredentialParams{
				ClientID: save.Request.ClientID, Field: secretWrite.Field, SecretID: id, SecretVersion: 1, Purpose: purpose,
			}); err != nil {
				return nil, err
			}
			bindings[secretWrite.Field] = ConfigCredentialBinding{Field: secretWrite.Field, SecretID: id, SecretVersion: 1, Purpose: purpose}
		case SecretClear:
			if field.Required {
				return nil, ErrConfigField
			}
			if hasExisting {
				if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: existing.SecretID, Version: existing.SecretVersion}); err != nil {
					return nil, err
				}
				if _, err := q.DeleteClientConfigCredential(ctx, storedb.DeleteClientConfigCredentialParams{ClientID: save.Request.ClientID, Field: secretWrite.Field}); err != nil {
					return nil, err
				}
				delete(bindings, secretWrite.Field)
			}
		}
	}
	out := make([]ConfigCredentialBinding, 0, len(bindings))
	for _, binding := range bindings {
		out = append(out, binding)
	}
	slices.SortFunc(out, func(a, b ConfigCredentialBinding) int { return strings.Compare(a.Field, b.Field) })
	return out, nil
}

func payloadDigest(key []byte, save ConfigSave, scopeDigest string) (string, error) {
	mac := hmac.New(sha256.New, key)
	writeFrame(mac, "boxset.client-config.payload")
	writeFrame(mac, "1")
	// Immutable create identity: a changed implementation or version under the
	// same request id is a conflict, never a replay.
	writeFrame(mac, string(save.Kind))
	writeFrame(mac, save.Implementation)
	writeFrame(mac, save.Version)
	writeFrame(mac, save.APIVersion)
	writeFrame(mac, scopeDigest)
	if save.ExpectedRevision == nil {
		writeFrame(mac, "new")
	} else {
		writeFrame(mac, strconv.FormatInt(*save.ExpectedRevision, 10))
	}
	writeFrame(mac, strconv.FormatInt(save.SchemaRevision, 10))
	writeFrame(mac, save.SchemaDigest)
	fields := slices.Clone(save.Fields)
	slices.Sort(fields)
	for _, field := range fields {
		writeFrame(mac, "field")
		writeFrame(mac, field)
	}
	values, err := json.Marshal(save.Values)
	if err != nil {
		return "", err
	}
	writeFrame(mac, string(values))
	secrets := slices.Clone(save.Secrets)
	slices.SortFunc(secrets, func(a, b ConfigSecretWrite) int { return strings.Compare(a.Field, b.Field) })
	for _, secretWrite := range secrets {
		writeFrame(mac, "secret")
		writeFrame(mac, secretWrite.Field)
		writeFrame(mac, secretWrite.Action)
		sum := sha256.Sum256(secretWrite.Value)
		writeFrame(mac, hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func configDigest(key []byte, cfg ClientConfig) (string, error) {
	mac := hmac.New(sha256.New, key)
	writeFrame(mac, "boxset.client-config.config")
	writeFrame(mac, "1")
	writeFrame(mac, cfg.ID)
	writeFrame(mac, cfg.Kind.String())
	writeFrame(mac, cfg.Name)
	writeFrame(mac, strconv.FormatBool(cfg.Enabled))
	writeFrame(mac, string(cfg.Protocol))
	writeFrame(mac, strconv.Itoa(cfg.Priority))
	writeFrame(mac, cfg.Implementation)
	writeFrame(mac, cfg.Version)
	writeFrame(mac, cfg.APIVersion)
	writeFrame(mac, cfg.OriginScheme)
	writeFrame(mac, cfg.OriginHost)
	writeFrame(mac, strconv.Itoa(cfg.OriginPort))
	writeFrame(mac, cfg.TLSPinSPKI)
	writeFrame(mac, cfg.Category)
	writeFrame(mac, strconv.FormatInt(cfg.ScopeRevision, 10))
	writeFrame(mac, encodeSettings(cfg.Settings))
	writeFrame(mac, optionalBoolString(cfg.RemoveCompletedDownloads))
	writeFrame(mac, optionalBoolString(cfg.RemoveFailedDownloads))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func bindingsDigest(key []byte, clientID string, bindings []ConfigCredentialBinding) (string, error) {
	mac := hmac.New(sha256.New, key)
	writeFrame(mac, "boxset.client-config.secret-bindings")
	writeFrame(mac, "1")
	writeFrame(mac, clientID)
	sorted := slices.Clone(bindings)
	slices.SortFunc(sorted, func(a, b ConfigCredentialBinding) int { return strings.Compare(a.Field, b.Field) })
	for _, binding := range sorted {
		writeFrame(mac, binding.Field)
		writeFrame(mac, strconv.FormatInt(binding.SecretID, 10))
		writeFrame(mac, strconv.FormatInt(binding.SecretVersion, 10))
		writeFrame(mac, binding.Purpose)
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func credentialPurpose(clientID, field string) string {
	sum := sha256.Sum256([]byte("boxset.client-config.credential\x001" + "\x00" + clientID + "\x00" + field))
	return hex.EncodeToString(sum[:])
}

func defaultSchema(kind ClientKind, implementation, version, apiVersion string) (ConfigSchema, error) {
	if !validToken(implementation, 128) || len(version) < 1 || len(version) > 128 || len(apiVersion) < 1 || len(apiVersion) > 128 {
		return ConfigSchema{}, ErrConfigSchema
	}
	var fields []FieldSchema
	switch kind {
	case ClientQBittorrent:
		switch implementation {
		case string(ClientQBittorrent):
			fields = []FieldSchema{
				{Field: "username", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "password", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "startPaused", Type: "boolean"},
				{Field: "category", Type: "text", MaxLength: 64},
				{Field: "removeCompletedDownloads", Type: "boolean", Nullable: true},
				{Field: "removeFailedDownloads", Type: "boolean", Nullable: true},
			}
		case DecypharrQBitImplementation:
			// Exact configured profile only: the bridge add handler ignores
			// paused/stopped and its delete cannot prove record-only
			// disposal, so neither startPaused nor the remove fields exist.
			if version != DecypharrQBitVersion || apiVersion != DecypharrQBitAPIVersion {
				return ConfigSchema{}, ErrConfigSchema
			}
			fields = []FieldSchema{
				{Field: "username", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "password", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "category", Type: "text", MaxLength: 64},
			}
		case RdtQBitImplementation:
			// Exact configured profile only: the legacy add handler ignores
			// paused/stopped and FinishedAction removal cannot prove
			// record-only disposal, so neither startPaused nor the remove
			// fields exist.
			if version != RdtQBitVersion || apiVersion != RdtQBitAPIVersion {
				return ConfigSchema{}, ErrConfigSchema
			}
			fields = []FieldSchema{
				{Field: "username", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "password", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "category", Type: "text", MaxLength: 64},
			}
		default:
			return ConfigSchema{}, ErrConfigSchema
		}
	case ClientSABnzbd:
		switch implementation {
		case string(ClientSABnzbd):
			fields = []FieldSchema{
				{Field: "apiKey", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "category", Type: "text", MaxLength: 64},
				{Field: "removeCompletedDownloads", Type: "boolean", Nullable: true},
				{Field: "removeFailedDownloads", Type: "boolean", Nullable: true},
			}
		case DecypharrSABImplementation:
			// Exact configured profile only: the bridge delete forces
			// payload deletion, so the remove fields do not exist.
			if version != DecypharrSABVersion || apiVersion != DecypharrSABAPIVersion {
				return ConfigSchema{}, ErrConfigSchema
			}
			fields = []FieldSchema{
				{Field: "apiKey", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "category", Type: "text", MaxLength: 64},
			}
		case RdtSABImplementation:
			// Exact configured profile only: FinishedAction=None can
			// acknowledge no effect, so the remove fields do not exist.
			if version != RdtSABVersion || apiVersion != RdtSABAPIVersion {
				return ConfigSchema{}, ErrConfigSchema
			}
			fields = []FieldSchema{
				{Field: "apiKey", Type: "text", Required: true, Secret: true, MaxLength: 4096},
				{Field: "category", Type: "text", MaxLength: 64},
			}
		default:
			return ConfigSchema{}, ErrConfigSchema
		}
	case ClientNZBGet:
		if implementation != string(ClientNZBGet) {
			return ConfigSchema{}, ErrConfigSchema
		}
		fields = []FieldSchema{
			{Field: "username", Type: "text", Secret: true, MaxLength: 4096},
			{Field: "password", Type: "text", Secret: true, MaxLength: 4096},
			{Field: "addPaused", Type: "boolean"},
			{Field: "category", Type: "text", MaxLength: 64},
			{Field: "removeCompletedDownloads", Type: "boolean", Nullable: true},
			{Field: "removeFailedDownloads", Type: "boolean", Nullable: true},
		}
	case ClientTransmission:
		if implementation != string(ClientTransmission) {
			return ConfigSchema{}, ErrConfigSchema
		}
		fields = []FieldSchema{
			{Field: "username", Type: "text", Secret: true, MaxLength: 4096},
			{Field: "password", Type: "text", Secret: true, MaxLength: 4096},
			{Field: "addPaused", Type: "boolean"},
			{Field: "downloadDir", Type: "text", MaxLength: 1024},
			{Field: "category", Type: "text", MaxLength: 64},
			{Field: "removeCompletedDownloads", Type: "boolean", Nullable: true},
			{Field: "removeFailedDownloads", Type: "boolean", Nullable: true},
		}
	case ClientTorrentBlackhole:
		if implementation != string(ClientTorrentBlackhole) {
			return ConfigSchema{}, ErrConfigSchema
		}
		fields = []FieldSchema{
			{Field: "watchDirectory", Type: "text", Required: true, MaxLength: 1024},
			{Field: "watchRelativePath", Type: "text", MaxLength: 256},
			{Field: "readOnly", Type: "boolean"},
		}
	default:
		return ConfigSchema{}, ErrConfigSchema
	}
	body, err := json.Marshal(fields)
	if err != nil {
		return ConfigSchema{}, err
	}
	sum := sha256.Sum256(body)
	return ConfigSchema{
		ID:             string(kind) + "." + implementation,
		Revision:       1,
		Digest:         hex.EncodeToString(sum[:]),
		Implementation: implementation,
		Version:        version,
		APIVersion:     apiVersion,
		Fields:         fields,
	}, nil
}

func schemaFromRow(row storedb.ClientConfigSchema, kind ClientKind) (ConfigSchema, error) {
	var fields []FieldSchema
	if err := json.Unmarshal([]byte(row.Fields), &fields); err != nil {
		return ConfigSchema{}, ErrConfigSchema
	}
	return ConfigSchema{
		ID:             string(kind) + "." + row.Implementation,
		Revision:       row.Revision,
		Digest:         row.Digest,
		Implementation: row.Implementation,
		Version:        row.Version,
		APIVersion:     row.APIVersion,
		Fields:         fields,
	}, nil
}

func configFromRow(row storedb.ClientConfig) (ClientConfig, error) {
	settings := map[string]string{}
	if row.Settings != "" && row.Settings != "{}" {
		if err := json.Unmarshal([]byte(row.Settings), &settings); err != nil {
			return ClientConfig{}, ErrConfigField
		}
	}
	return ClientConfig{
		ID:                       row.ID,
		Revision:                 row.Revision,
		Kind:                     ClientKind(row.Kind),
		Name:                     row.Name,
		Enabled:                  row.Enabled != 0,
		Protocol:                 Protocol(row.Protocol),
		Priority:                 int(row.Priority),
		Implementation:           row.Implementation,
		Version:                  row.Version,
		APIVersion:               row.APIVersion,
		OriginScheme:             row.OriginScheme,
		OriginHost:               row.OriginHost,
		OriginPort:               int(row.OriginPort),
		TLSPinSPKI:               row.TLSPinSPKI.String,
		Category:                 row.Category,
		ScopeRevision:            row.ScopeRevision,
		Settings:                 settings,
		RemoveCompletedDownloads: optionalBoolValue(row.RemoveCompletedDownloads),
		RemoveFailedDownloads:    optionalBoolValue(row.RemoveFailedDownloads),
		CreatedAt:                row.CreatedAt,
		UpdatedAt:                row.UpdatedAt,
	}, nil
}

func loadConfigTx(ctx context.Context, q *storedb.Queries, clientID string) (ClientConfig, ConfigSchema, error) {
	row, err := q.GetClientConfigByID(ctx, clientID)
	if errors.Is(err, sql.ErrNoRows) {
		return ClientConfig{}, ConfigSchema{}, ErrConfigNotFound
	}
	if err != nil {
		return ClientConfig{}, ConfigSchema{}, err
	}
	cfg, err := configFromRow(row)
	if err != nil {
		return ClientConfig{}, ConfigSchema{}, err
	}
	schemaRow, err := q.GetClientConfigSchema(ctx, clientID)
	if err != nil {
		return ClientConfig{}, ConfigSchema{}, err
	}
	schema, err := schemaFromRow(schemaRow, cfg.Kind)
	if err != nil {
		return ClientConfig{}, ConfigSchema{}, err
	}
	bindings, err := q.ListClientConfigCredentials(ctx, clientID)
	if err != nil {
		return ClientConfig{}, ConfigSchema{}, err
	}
	for _, binding := range bindings {
		cfg.Credentials = append(cfg.Credentials, ConfigCredentialBinding{
			Field: binding.Field, SecretID: binding.SecretID, SecretVersion: binding.SecretVersion, Purpose: binding.Purpose,
		})
	}
	return cfg, schema, nil
}

func receiptScope(installationID string, subject auth.PersistentSubject, request ConfigRequest) storedb.ClientConfigRequestScope {
	scope := storedb.ClientConfigRequestScope{
		InstallationID: installationID,
		SubjectKey:     string(subject.Key),
		SubjectKind:    string(subject.Kind),
		Mode:           string(request.Mode),
		ClientID:       request.ClientID,
		RequestID:      request.RequestID,
	}
	if subject.Kind == auth.SubjectUser {
		scope.SubjectUserID = sql.NullInt64{Int64: subject.UserID, Valid: true}
	} else {
		scope.SubjectBypassScopeDigest = sql.NullString{String: subject.BypassScopeDigest, Valid: true}
	}
	return scope
}

func sameScope(a, b storedb.ClientConfigRequestScope) bool {
	return a.InstallationID == b.InstallationID && a.SubjectKey == b.SubjectKey && a.SubjectKind == b.SubjectKind &&
		a.SubjectUserID.Valid == b.SubjectUserID.Valid && a.SubjectUserID.Int64 == b.SubjectUserID.Int64 &&
		a.SubjectBypassScopeDigest.Valid == b.SubjectBypassScopeDigest.Valid &&
		a.SubjectBypassScopeDigest.String == b.SubjectBypassScopeDigest.String &&
		a.Mode == b.Mode && a.ClientID == b.ClientID && a.RequestID == b.RequestID
}

func receiptOf(id int64, params storedb.ClientConfigReceiptParams) ConfigReceipt {
	return ConfigReceipt{
		ID:                   id,
		Revision:             1,
		Mode:                 params.Scope.Mode,
		RequestID:            params.Scope.RequestID,
		InstallationID:       params.Scope.InstallationID,
		SubjectKey:           params.Scope.SubjectKey,
		SubjectKind:          params.Scope.SubjectKind,
		ClientID:             params.Scope.ClientID,
		ConfigRevision:       params.ConfigRevision,
		SchemaID:             params.SchemaID,
		SchemaRevision:       params.SchemaRevision,
		SchemaDigest:         params.SchemaDigest,
		RequestScopeDigest:   params.RequestScopeDigest,
		PayloadDigest:        params.PayloadDigest,
		DigestKeyID:          params.DigestKeyID,
		ConfigDigest:         params.ConfigDigest,
		SecretBindingsDigest: params.SecretBindingsDigest,
		CommittedAt:          params.CommittedAt,
	}
}

func subjectUserID(scope storedb.ClientConfigRequestScope) *int64 {
	if scope.SubjectUserID.Valid {
		v := scope.SubjectUserID.Int64
		return &v
	}
	return nil
}

func fieldOf(schema ConfigSchema, name string) (FieldSchema, bool) {
	for _, field := range schema.Fields {
		if field.Field == name {
			return field, true
		}
	}
	return FieldSchema{}, false
}

func hasCredential(bindings []ConfigCredentialBinding, field string) bool {
	for _, binding := range bindings {
		if binding.Field == field {
			return true
		}
	}
	return false
}

func hasConfigChange(save ConfigSave) bool {
	return len(save.Fields) > 0 || save.Values.Name != nil || save.Values.Enabled != nil || save.Values.Priority != nil ||
		save.Values.OriginScheme != nil || save.Values.OriginHost != nil || save.Values.OriginPort != nil ||
		save.Values.TLSPinSPKI != nil || save.Values.Category != nil ||
		save.Values.RemoveCompletedDownloads != nil || save.Values.RemoveFailedDownloads != nil || len(save.Values.Settings) > 0
}

func replaceOrClear(secrets []ConfigSecretWrite) []ConfigSecretWrite {
	var out []ConfigSecretWrite
	for _, secretWrite := range secrets {
		if secretWrite.Action == SecretReplace || secretWrite.Action == SecretClear {
			out = append(out, secretWrite)
		}
	}
	return out
}

func encodeSettings(settings map[string]string) string {
	if len(settings) == 0 {
		return "{}"
	}
	body, err := json.Marshal(settings)
	if err != nil {
		return "{}"
	}
	return string(body)
}

func boolInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func optionalBool(v *bool) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: boolInt(*v), Valid: true}
}

func optionalBoolValue(v sql.NullInt64) *bool {
	if !v.Valid {
		return nil
	}
	b := v.Int64 != 0
	return &b
}

func optionalBoolString(v *bool) string {
	if v == nil {
		return ""
	}
	return strconv.FormatBool(*v)
}

func nullString(value string) sql.NullString {
	return sql.NullString{String: value, Valid: value != ""}
}

func validDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func validToken(value string, max int) bool {
	if value == "" || len(value) > max {
		return false
	}
	for i := range len(value) {
		switch c := value[i]; {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == ':', c == '-':
		default:
			return false
		}
	}
	return true
}

func digestHex(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func writeFrame(h io.Writer, value string) {
	var size [4]byte
	size[0] = byte(len(value) >> 24)
	size[1] = byte(len(value) >> 16)
	size[2] = byte(len(value) >> 8)
	size[3] = byte(len(value))
	_, _ = h.Write(size[:])
	_, _ = h.Write([]byte(value))
}

// String is the stored kind token.
func (k ClientKind) String() string { return string(k) }

// PinnedTransport returns the outbound transport wrapper a configured client
// uses when it carries a confirmed SPKI pin. The pin is checked on the live TLS
// connection; a rotated certificate fails with ErrPinMismatch until re-pinned.
// Standard chain verification applies when no pin is configured.
func PinnedTransport(pinSPKI string) func(http.RoundTripper) http.RoundTripper {
	return func(base http.RoundTripper) http.RoundTripper {
		if pinSPKI == "" {
			return base
		}
		transport, ok := base.(*http.Transport)
		if !ok {
			// A configured pin that cannot be composed must fail closed,
			// never ride the base transport's chain verification.
			return &pinRequiredRoundTripper{}
		}
		transport.TLSClientConfig = &tls.Config{
			// The confirmed pin is the trust decision for this exact LAN origin;
			// chain verification is not widened for any unpinned configuration.
			InsecureSkipVerify: true, //nolint:gosec // exact SPKI pin replaces chain trust only when configured
			VerifyConnection: func(state tls.ConnectionState) error {
				if len(state.PeerCertificates) == 0 {
					return ErrPinMismatch
				}
				sum := sha256.Sum256(state.PeerCertificates[0].RawSubjectPublicKeyInfo)
				if base64.StdEncoding.EncodeToString(sum[:]) != pinSPKI {
					return ErrPinMismatch
				}
				leaf := state.PeerCertificates[0]
				now := time.Now()
				if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
					return ErrPinMismatch
				}
				return nil
			},
		}
		return &pinRoundTripper{base: transport}
	}
}

// pinRequiredRoundTripper refuses every exchange when a configured pin was
// composed over a base that cannot carry it.
type pinRequiredRoundTripper struct{}

func (*pinRequiredRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, ErrPinRequired
}

// pinRoundTripper lifts a pin refusal out of the TLS handshake into the outbound
// contract, so a rotated certificate stops the call as a rejection and is never
// retried as a transient exchange failure.
type pinRoundTripper struct {
	base http.RoundTripper
}

func (p *pinRoundTripper) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := p.base.RoundTrip(request)
	if errors.Is(err, ErrPinMismatch) {
		return nil, &outbound.Error{Reason: outbound.ReasonRejected, Params: map[string]string{"tls": "pin_mismatch"}}
	}
	return response, err
}
