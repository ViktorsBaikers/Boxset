// Package indexer owns the canonical source declarations an indexer produces:
// the complete release value, the retained source profile binding and the
// namespace-qualified provider title identities. This owner declares the shape
// only; a later configured source fills it and a later engine consumes it.
package indexer

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// SourceID, SearchID, QueryID and ReleaseID are the named identities of a
// configured source and the work it records.
type SourceID int64
type SearchID int64
type QueryID int64
type ReleaseID int64

// ReleaseRef names one retained release and the exact source operation it was
// observed under. A cache row's own id is not a source, query or artifact
// identity.
type ReleaseRef struct {
	ID       ReleaseID `json:"id"`
	SourceID SourceID  `json:"sourceId"`
	SearchID SearchID  `json:"searchId"`
	QueryID  QueryID   `json:"queryId"`
	Key      string    `json:"key"`
	Revision int64     `json:"revision"`
}

// SearchPlan is one frozen automatic search: every query is accepted before
// any send, so a restart or replay resumes the same rows and spends nothing
// twice. Each query runs on its own configured source; the decision engine
// is the server's step after this owner, never a callback into it.
type SearchPlan struct {
	RequestID string
	Mode      string // automatic
	Queries   []QueryStep
}

// QueryStep is one frozen query of a SearchPlan: the source, the admitted
// search mode that source declared, and the exact query text.
type QueryStep struct {
	SourceID SourceID
	Mode     string
	Query    string
}

// QueryCheckpoint is one query's retained state inside a SearchCheckpoint.
type QueryCheckpoint struct {
	QueryID      QueryID  `json:"queryId"`
	SearchID     SearchID `json:"searchId"`
	SourceID     SourceID `json:"sourceId"`
	State        string   `json:"state"`
	ResultCount  int      `json:"resultCount"`
	PhysicalUsed uint32   `json:"physicalUsed"`
	Reason       string   `json:"reason,omitempty"`
}

// SearchCheckpoint is the durable truth of one accepted search. Outcome is
// set only at a terminal state; a complete search with zero results is
// no_result, and an outage, partial or exhausted search never reads as one.
type SearchCheckpoint struct {
	ID               SearchID          `json:"id"`
	Revision         int64             `json:"revision"`
	State            string            `json:"state"`
	Outcome          string            `json:"outcome,omitempty"`
	CompletedQueries uint32            `json:"completedQueries"`
	TotalQueries     uint32            `json:"totalQueries"`
	PhysicalReserved uint32            `json:"physicalReserved"`
	PhysicalFinished uint32            `json:"physicalFinished"`
	Searches         []SearchID        `json:"searches,omitempty"`
	Queries          []QueryCheckpoint `json:"queries"`
}

// SearchResultPage is one retained page of a search across its sources.
type SearchResultPage struct {
	SearchID   SearchID  `json:"searchId"`
	Revision   int64     `json:"revision"`
	Items      []Release `json:"items"`
	Total      int       `json:"total"`
	NextCursor *int64    `json:"nextCursor,omitempty"`
}

// ErrSourceNotFound is a source id no configured row names.
var ErrSourceNotFound = errors.New("indexer: source_not_found")

// ErrSourceDisabled is a source whose configuration forbids use, or one that was
// never tested at its current configuration.
var ErrSourceDisabled = errors.New("indexer: source_disabled")

// ErrSourceUnhealthy is a source whose recorded health is a failure at its
// current configuration. A scheduled pass must not report it as a clean skip.
var ErrSourceUnhealthy = errors.New("indexer: source_unhealthy")

// ErrInvalidInput is a create or edit the source owner cannot accept.
var ErrInvalidInput = errors.New("indexer: invalid_input")

// ErrRevisionConflict is a compare-and-swap edit whose expected revision is stale.
var ErrRevisionConflict = errors.New("indexer: revision_conflict")

// ErrSourceInUse is a source whose retained searches, campaigns or releases still
// reference it.
var ErrSourceInUse = errors.New("indexer: source_in_use")

// ErrSourceExists is a create whose key another configured source already holds.
var ErrSourceExists = errors.New("indexer: source_exists")

// ErrTestFailed is a source whose Test exchanged but did not produce usable
// capability knowledge.
var ErrTestFailed = errors.New("indexer: test_failed")

// ErrPullFailed is a Prowlarr pull whose answer could not be admitted.
var ErrPullFailed = errors.New("indexer: pull_failed")

// ErrCapabilityUnsupported is a requested mode the source did not declare
// supported.
var ErrCapabilityUnsupported = errors.New("indexer: capability_unsupported")

// PurposePrefix is the secret purpose namespace of an indexer API key. The
// purpose is derived from the source key, so an id allocation is not needed
// before the encrypted row.
const PurposePrefix = "indexer."

// Purpose is the secret purpose of one configured source key.
func Purpose(key string) string {
	digest := sha256.Sum256([]byte(key))
	return PurposePrefix + hex.EncodeToString(digest[:8])
}

// Indexer is one configured source as the API exposes it. It never carries the
// API key: SecretID names the encrypted record and Masked is the only display.
type Indexer struct {
	ID      SourceID `json:"id"`
	Key     string   `json:"key"`
	Name    string   `json:"name"`
	Kind    string   `json:"kind"`
	BaseURL string   `json:"baseUrl"`
	APIPath string   `json:"apiPath"`
	// SizeUnit and SourceContractDigest carry the torrentpotato-only
	// producer profile (empty for every other kind); the digest is public
	// contract evidence, never a credential.
	SizeUnit             string `json:"sizeUnit,omitempty"`
	SourceContractDigest string `json:"sourceContractDigest,omitempty"`
	SecretID             int64  `json:"-"`
	Masked               string `json:"masked"`
	Unreadable           bool   `json:"unreadable,omitempty"`
	Enabled              bool   `json:"enabled"`
	Priority             int    `json:"priority"`
	ConfigRevision       int64  `json:"configRevision"`
	CapabilityRevision   int64  `json:"capabilityRevision"`
	APILimit             uint32 `json:"apiLimit"`
	APIWindowSeconds     uint32 `json:"apiWindowSeconds"`
	GrabLimit            uint32 `json:"grabLimit"`
	GrabWindowSeconds    uint32 `json:"grabWindowSeconds"`
	CreatedAt            int64  `json:"createdAt"`
	UpdatedAt            int64  `json:"updatedAt"`
}

// SaveInput is one create or compare-and-swap edit. An empty APIKey keeps the
// stored key on an edit; a create requires one.
type SaveInput struct {
	ID      SourceID
	Key     string
	Name    string
	Kind    string
	BaseURL string
	APIPath string
	APIKey  string
	// Username and Passkey are the sealed credential pair (the FileList
	// Basic pair, and for ptp the apiUser/apiKey pair). They are write-only,
	// sealed together as one credential, and only ever sent as an
	// Authorization value to the configured origin.
	Username string
	Passkey  string
	// RequiredFlags is the ptp-only configured flag list, bounded to 32
	// entries from the admitted vocabulary. No column persists it yet (the
	// HDBits codec precedent: validation ships, persistence waits for a
	// migration slice), so it is validated here and never silently widened.
	RequiredFlags []string
	// SizeUnit and SourceContractDigest are the torrentpotato-only producer
	// profile, bound together by ValidateTorrentPotatoProfile. No column
	// persists them yet; Save records the validated pair in the capability
	// payload at the current configuration revision, and any later config
	// edit makes that payload stale so the send refuses until retested.
	SizeUnit             string
	SourceContractDigest string
	Enabled              bool
	APILimit             uint32
	APIWindowSeconds     uint32
	GrabLimit            uint32
	GrabWindowSeconds    uint32
	ExpectedRevision     int64
}

// Status is one source's health.
type Status struct {
	SourceID           SourceID `json:"sourceId"`
	State              string   `json:"state"`
	Reason             string   `json:"reason"`
	ConfigRevision     int64    `json:"configRevision"`
	CapabilityRevision int64    `json:"capabilityRevision"`
	LastTestAt         *int64   `json:"lastTestAt,omitempty"`
	Revision           int64    `json:"revision"`
}

// Capabilities is the admitted knowledge of one source. A missing mode is
// unknown, never unsupported by default.
type Capabilities struct {
	SourceID       SourceID `json:"sourceId"`
	ConfigRevision int64    `json:"configRevision"`
	Revision       int64    `json:"revision"`
	Protocol       string   `json:"protocol"`
	Representation string   `json:"representation"`
	Version        string   `json:"version,omitempty"`
	SearchModes    []Mode   `json:"searchModes"`
	PageLimit      *uint16  `json:"pageLimit,omitempty"`
	PageDefault    *uint16  `json:"pageDefault,omitempty"`
	Categories     []int    `json:"categories,omitempty"`
	// CategoryNames is the advertised category name at the same position as
	// Categories. A name is provider text, never a local catalogue.
	CategoryNames []string `json:"categoryNames,omitempty"`
	// AnimeCategories names the advertised categories whose provider label
	// carries the anime token. It is derived from that label, never a default.
	AnimeCategories []int `json:"animeCategories,omitempty"`
	// SizeUnit and SourceContractDigest are the torrentpotato-only producer
	// profile the capability was recorded under. Empty for other kinds.
	SizeUnit             string `json:"sizeUnit,omitempty"`
	SourceContractDigest string `json:"sourceContractDigest,omitempty"`
}

// Mode is one search mode the source answered about. Params is the advertised
// supported parameter vocabulary; an absent element stays unknown.
type Mode struct {
	Mode   string   `json:"mode"`
	State  string   `json:"state"`
	Params []string `json:"params,omitempty"`
}

// Config is the source owner's injected environment.
type Config struct {
	Now func() time.Time
	Log *slog.Logger
	// Authorize rechecks the current request right inside a write transaction.
	// Nil keeps an embedded owner that has no request context.
	Authorize func(context.Context, *sql.Tx) error
}

// Source is the configured indexer owner. The outbound client is the only
// transport; this owner never builds an HTTP client of its own.
type Source struct {
	db        *store.DB
	client    *outbound.Client
	secrets   *secret.Store
	now       func() time.Time
	log       *slog.Logger
	authorize func(context.Context, *sql.Tx) error
}

// New builds the configured source owner.
func New(db *store.DB, client *outbound.Client, secrets *secret.Store, cfg Config) *Source {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Source{db: db, client: client, secrets: secrets, now: now, log: cfg.Log, authorize: cfg.Authorize}
}

// List returns every configured source in id order.
func (s *Source) List(ctx context.Context) ([]Indexer, error) {
	var out []Indexer
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := storedb.New(tx).ListIndexers(ctx)
		if err != nil {
			return err
		}
		out = make([]Indexer, 0, len(rows))
		for _, row := range rows {
			view, err := s.view(ctx, tx, row)
			if err != nil {
				return err
			}
			out = append(out, view)
		}
		return nil
	})
	return out, err
}

// Get returns one source.
func (s *Source) Get(ctx context.Context, id SourceID) (Indexer, error) {
	var out Indexer
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSourceNotFound
		}
		if err != nil {
			return err
		}
		out, err = s.view(ctx, tx, row)
		return err
	})
	return out, err
}

// Status returns one source's health, or unknown when no Test ran.
func (s *Source) Status(ctx context.Context, id SourceID) (Status, error) {
	var out Status
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexer(ctx, int64(id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSourceNotFound
		}
		if err != nil {
			return err
		}
		status, err := storedb.New(tx).GetIndexerStatus(ctx, int64(id))
		if errors.Is(err, sql.ErrNoRows) {
			out = Status{SourceID: id, State: "unknown", ConfigRevision: row.ConfigRevision, Revision: 1}
			return nil
		}
		if err != nil {
			return err
		}
		out = statusOf(status)
		return nil
	})
	return out, err
}

// RecordFailure records one source-local RSS or decision failure without hiding
// the other sources' progress. The reason is a bounded token.
func (s *Source) RecordFailure(ctx context.Context, id SourceID, reason string) {
	if len(reason) > 64 {
		reason = reason[:64]
	}
	_ = s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIndexer(ctx, int64(id))
		if err != nil {
			return err
		}
		return q.UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: row.ID, State: "failed", Reason: reason,
			ConfigRevision: row.ConfigRevision, CapabilityRevision: row.CapabilityRevision,
		})
	})
}

// usable reports whether a source may send: enabled and its current health is ok
// at the same configuration revision.
func usable(row storedb.IndexerConfig, status storedb.IndexerStatus) bool {
	return row.Enabled == 1 && status.State == "ok" && status.ConfigRevision == row.ConfigRevision
}

// Save creates or CAS-edits one source. A create or edit that asks to be enabled
// requires a successful Test at the resulting configuration revision, so a failed
// Test never enables. The API key is sealed in the same transaction as the
// configuration row.
func (s *Source) Save(ctx context.Context, in SaveInput) (Indexer, error) {
	var out Indexer
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.saveTx(ctx, tx, in)
		return err
	})
	return out, err
}

// saveTx is the one writer both a direct save and a reviewed pull apply use.
func (s *Source) saveTx(ctx context.Context, tx *sql.Tx, in SaveInput) (Indexer, error) {
	if err := s.checkAuthorize(ctx, tx); err != nil {
		return Indexer{}, err
	}
	if err := validateSave(in); err != nil {
		return Indexer{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	var out Indexer
	err := func() error {
		q := storedb.New(tx)
		now := s.now().Unix()
		if in.ID == 0 {
			plain := in.APIKey
			if pairKind(in.Kind) {
				if in.Username == "" || in.Passkey == "" {
					return fmt.Errorf("%w: a username and passkey are required", ErrInvalidInput)
				}
				plain = in.Username + ":" + in.Passkey
			} else if in.APIKey == "" {
				return fmt.Errorf("%w: an api key is required", ErrInvalidInput)
			}
			// A new source has no Test at its resulting revision, so it cannot
			// start enabled. The owner runs Test once and then enables it.
			if in.Enabled {
				return fmt.Errorf("%w: a new source needs a successful Test", ErrTestFailed)
			}
			secretID, err := s.sealKey(ctx, tx, in.Key, plain)
			if err != nil {
				return err
			}
			id, err := q.InsertIndexer(ctx, storedb.InsertIndexerParams{
				Key: in.Key, Name: in.Name, Kind: in.Kind, BaseUrl: strings.TrimRight(in.BaseURL, "/"),
				ApiPath: normalizePath(in.APIPath), SecretID: secretID, Enabled: 0,
				ApiLimit: int64(in.APILimit), ApiWindowS: int64(in.APIWindowSeconds),
				GrabLimit: int64(in.GrabLimit), GrabWindowS: int64(in.GrabWindowSeconds),
				CreatedAt: now, UpdatedAt: now,
			})
			if err != nil {
				// The key is the create-time identity and the name is unique too;
				// a duplicate is the caller's input, not a server failure.
				switch {
				case strings.Contains(err.Error(), "indexer_config.key"):
					return fmt.Errorf("%w: key %q", ErrSourceExists, in.Key)
				case strings.Contains(err.Error(), "indexer_config.name"):
					return fmt.Errorf("%w: name %q already exists", ErrInvalidInput, in.Name)
				}
				return err
			}
			if err := q.UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
				SourceID: id, State: "unknown", Reason: "", ConfigRevision: 1, CapabilityRevision: 0,
			}); err != nil {
				return err
			}
			if _, err := q.InsertScheduleIfAbsent(ctx, storedb.InsertScheduleIfAbsentParams{
				Name: "indexer.rss", Kind: "indexer.rss", Rule: "interval",
				IntervalS: sql.NullInt64{Int64: RSSIntervalSeconds, Valid: true}, NextDueAt: now,
			}); err != nil {
				return err
			}
			row, err := q.GetIndexer(ctx, id)
			if err != nil {
				return err
			}
			if in.Kind == torrentpotatoKind {
				profile, profileErr := ValidateTorrentPotatoProfile(in.SizeUnit, in.SourceContractDigest)
				if profileErr != nil {
					return fmt.Errorf("%w: %v", ErrInvalidInput, profileErr)
				}
				if _, err := s.potatoStoreProfileTx(ctx, tx, row, profile); err != nil {
					return err
				}
				row, err = q.GetIndexer(ctx, id)
				if err != nil {
					return err
				}
			}
			out, err = s.view(ctx, tx, row)
			return err
		}
		row, err := q.GetIndexer(ctx, int64(in.ID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSourceNotFound
		}
		if err != nil {
			return err
		}
		if in.Key != "" && in.Key != row.Key {
			return fmt.Errorf("%w: key is immutable", ErrInvalidInput)
		}
		if row.ConfigRevision != in.ExpectedRevision {
			return fmt.Errorf("%w: config_revision %d, want %d", ErrRevisionConflict, row.ConfigRevision, in.ExpectedRevision)
		}
		if pairKind(row.Kind) && !pairKind(in.Kind) && in.APIKey == "" {
			return fmt.Errorf("%w: kind change away from a credential-pair kind needs a fresh api key", ErrInvalidInput)
		}
		if pairKind(in.Kind) && row.Kind != in.Kind && (in.Username == "" || in.Passkey == "") {
			return fmt.Errorf("%w: kind change to a credential-pair kind needs a fresh username and passkey", ErrInvalidInput)
		}
		secretID := row.SecretID
		if pairKind(in.Kind) {
			if in.Username != "" {
				secretID, err = s.sealKey(ctx, tx, row.Key, in.Username+":"+in.Passkey)
				if err != nil {
					return err
				}
			}
		} else if in.APIKey != "" {
			secretID, err = s.sealKey(ctx, tx, row.Key, in.APIKey)
			if err != nil {
				return err
			}
		}
		profileUnchanged := true
		if in.Kind == torrentpotatoKind {
			stored, profileErr := potatoProfileOfTx(ctx, tx, row)
			profileUnchanged = profileErr == nil && stored.SizeUnit == strings.TrimSpace(in.SizeUnit) &&
				stored.SourceContractDigest == strings.TrimSpace(in.SourceContractDigest)
		}
		unchanged := profileUnchanged && secretID == row.SecretID &&
			row.Name == in.Name && row.Kind == in.Kind &&
			strings.TrimRight(row.BaseUrl, "/") == strings.TrimRight(in.BaseURL, "/") &&
			row.ApiPath == normalizePath(in.APIPath) &&
			uint32(row.ApiLimit) == in.APILimit && uint32(row.ApiWindowS) == in.APIWindowSeconds &&
			uint32(row.GrabLimit) == in.GrabLimit && uint32(row.GrabWindowS) == in.GrabWindowSeconds
		if in.Enabled {
			status, statusErr := q.GetIndexerStatus(ctx, row.ID)
			if statusErr != nil || status.State != "ok" || status.ConfigRevision != row.ConfigRevision {
				return fmt.Errorf("%w: a failed or stale Test cannot enable", ErrTestFailed)
			}
			if !unchanged {
				return fmt.Errorf("%w: enabling must not change the tested configuration", ErrTestFailed)
			}
			// Enabling alone keeps the tested configuration revision and its ok
			// status, so the source becomes usable without a new Test.
			updated, err := q.SetIndexerEnabled(ctx, storedb.SetIndexerEnabledParams{
				Enabled: 1, UpdatedAt: now, ID: row.ID, ConfigRevision: row.ConfigRevision,
			})
			if err != nil {
				return err
			}
			out, err = s.view(ctx, tx, updated)
			return err
		}
		updated, err := q.UpdateIndexer(ctx, storedb.UpdateIndexerParams{
			Name: in.Name, Kind: in.Kind, BaseUrl: strings.TrimRight(in.BaseURL, "/"),
			ApiPath: normalizePath(in.APIPath), SecretID: secretID, Enabled: 0,
			ApiLimit: int64(in.APILimit), ApiWindowS: int64(in.APIWindowSeconds),
			GrabLimit: int64(in.GrabLimit), GrabWindowS: int64(in.GrabWindowSeconds),
			UpdatedAt: now, ID: row.ID, ConfigRevision: row.ConfigRevision,
		})
		if err != nil {
			// The name is unique across sources, so renaming onto another source's
			// name is the caller's input, not a server failure.
			if strings.Contains(err.Error(), "indexer_config.name") {
				return fmt.Errorf("%w: name %q already exists", ErrInvalidInput, in.Name)
			}
			return err
		}
		if in.Kind == torrentpotatoKind {
			profile, profileErr := ValidateTorrentPotatoProfile(in.SizeUnit, in.SourceContractDigest)
			if profileErr != nil {
				return fmt.Errorf("%w: %v", ErrInvalidInput, profileErr)
			}
			revision, err := s.potatoStoreProfileTx(ctx, tx, updated, profile)
			if err != nil {
				return err
			}
			updated.CapabilityRevision = revision
		}
		if err := q.UpsertIndexerStatus(ctx, storedb.UpsertIndexerStatusParams{
			SourceID: updated.ID, State: "unknown", Reason: "", ConfigRevision: updated.ConfigRevision,
			CapabilityRevision: updated.CapabilityRevision,
		}); err != nil {
			return err
		}
		out, err = s.view(ctx, tx, updated)
		return err
	}()
	return out, err
}

// Delete removes one configuration row. The encrypted key is retained with the
// secret owner's own retention policy; nothing here deletes credential evidence.
func (s *Source) Delete(ctx context.Context, id SourceID) error {
	return s.db.Write(ctx, func(tx *sql.Tx) error {
		var used int64
		err := tx.QueryRowContext(ctx, `SELECT
			(SELECT count(*) FROM indexer_search WHERE source_id = ?) +
			(SELECT count(*) FROM indexer_campaign WHERE source_id = ?) +
			(SELECT count(*) FROM release_cache WHERE source_id = ?)`, int64(id), int64(id), int64(id)).Scan(&used)
		if err != nil {
			return err
		}
		if used > 0 {
			return ErrSourceInUse
		}
		return storedb.New(tx).DeleteIndexer(ctx, int64(id))
	})
}

// view turns one row into the public view, opening the secret only to mask it.
func (s *Source) view(ctx context.Context, tx *sql.Tx, row storedb.IndexerConfig) (Indexer, error) {
	masked := ""
	unreadable := false
	key, err := s.readKey(ctx, tx, row)
	switch {
	case err == nil:
		masked = mask(key)
	case errors.Is(err, sql.ErrNoRows), errors.Is(err, secret.ErrKeyUnknown):
		unreadable = true
	default:
		// One corrupt key must not hide every configured source: the row is read
		// and the surface names the credential unreadable.
		unreadable = true
	}
	profile := TorrentPotatoProfile{}
	if row.Kind == torrentpotatoKind {
		// Best effort like the mask above: a missing or stale payload leaves
		// the profile empty here and refuses typed at send time instead.
		profile, _ = potatoProfileOfTx(ctx, tx, row)
	}
	return Indexer{
		ID: SourceID(row.ID), Key: row.Key, Name: row.Name, Kind: row.Kind,
		SizeUnit: profile.SizeUnit, SourceContractDigest: profile.SourceContractDigest,
		BaseURL: row.BaseUrl, APIPath: row.ApiPath, SecretID: row.SecretID, Masked: masked,
		Unreadable: unreadable, Enabled: row.Enabled == 1, Priority: int(row.Priority),
		ConfigRevision: row.ConfigRevision, CapabilityRevision: row.CapabilityRevision,
		APILimit: uint32(row.ApiLimit), APIWindowSeconds: uint32(row.ApiWindowS),
		GrabLimit: uint32(row.GrabLimit), GrabWindowSeconds: uint32(row.GrabWindowS),
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}, nil
}

// sealKey retires the current purpose record and appends the next sealed version.
func (s *Source) sealKey(ctx context.Context, tx *sql.Tx, sourceKey, plaintext string) (int64, error) {
	q := storedb.New(tx)
	purpose := Purpose(sourceKey)
	var id, version int64
	var haveID, haveVersion int64
	err := tx.QueryRowContext(ctx, `SELECT id, version FROM secret
		WHERE purpose = ? AND is_current = 1`, purpose).Scan(&haveID, &haveVersion)
	switch {
	case err == nil:
		id, version = haveID, haveVersion+1
		if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: haveID, Version: haveVersion}); err != nil {
			return 0, err
		}
	case errors.Is(err, sql.ErrNoRows):
		version = 1
		id, err = secret.NextID(ctx, tx)
		if err != nil {
			return 0, err
		}
	default:
		return 0, err
	}
	keyID, haveCurrent, err := currentKeyID(ctx, tx)
	if err != nil {
		return 0, err
	}
	if !haveCurrent {
		minted, _, err := s.secrets.MintKey()
		if err != nil {
			return 0, err
		}
		keyID = minted
		if err := q.SetInstallationKey(ctx, keyID); err != nil {
			return 0, err
		}
	}
	keyBytes, err := s.secrets.ReadKey(keyID)
	if err != nil {
		return 0, err
	}
	nonce, ciphertext, err := secret.Seal(keyBytes, id, version, purpose, []byte(plaintext))
	if err != nil {
		return 0, err
	}
	if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
		ID: id, Version: version, Purpose: purpose, KeyID: keyID,
		Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: s.now().Unix(),
	}); err != nil {
		return 0, err
	}
	return id, nil
}

// readKey opens the current key of one source.
func (s *Source) readKey(ctx context.Context, tx *sql.Tx, row storedb.IndexerConfig) (string, error) {
	var id, version int64
	var keyID string
	var nonce, ciphertext []byte
	err := tx.QueryRowContext(ctx, `SELECT id, version, key_id, nonce, ciphertext FROM secret
		WHERE purpose = ? AND is_current = 1`, Purpose(row.Key)).
		Scan(&id, &version, &keyID, &nonce, &ciphertext)
	if err != nil {
		return "", err
	}
	keyBytes, err := s.secrets.ReadKey(keyID)
	if err != nil {
		return "", err
	}
	plain, err := secret.Open(keyBytes, id, version, Purpose(row.Key), nonce, ciphertext)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// credential exposes the stored key to the outbound client without retaining it.
func (s *Source) credential(ctx context.Context, row storedb.IndexerConfig) (*outbound.Credential, error) {
	var id, version int64
	var keyID string
	var nonce, ciphertext []byte
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, version, key_id, nonce, ciphertext FROM secret
			WHERE purpose = ? AND is_current = 1`, Purpose(row.Key)).
			Scan(&id, &version, &keyID, &nonce, &ciphertext)
	})
	if err != nil {
		return nil, err
	}
	keyBytes, err := s.secrets.ReadKey(keyID)
	if err != nil {
		return nil, err
	}
	return &outbound.Credential{
		Query: "apikey",
		Value: func(context.Context) ([]byte, error) {
			return secret.Open(keyBytes, id, version, Purpose(row.Key), nonce, ciphertext)
		},
	}, nil
}

// policyOf is the configured api allowance one source read charges.
func policyOf(row storedb.IndexerConfig) *outbound.Policy {
	return &outbound.Policy{
		Kind: outbound.BudgetAPI, Limit: uint32(row.ApiLimit),
		WindowSeconds: uint32(row.ApiWindowS), Revision: row.ConfigRevision,
	}
}

// originOf parses one configured base URL into an approved origin and the base
// path the api path is appended to.
func originOf(row storedb.IndexerConfig) (outbound.Origin, string, *url.URL, error) {
	parsed, err := url.Parse(row.BaseUrl)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return outbound.Origin{}, "", nil, errors.New("indexer: invalid base url")
	}
	port := 443
	if parsed.Scheme == "http" {
		port = 80
	}
	if written := parsed.Port(); written != "" {
		var n int
		if _, err := fmt.Sscanf(written, "%d", &n); err == nil {
			port = n
		}
	}
	origin := outbound.Origin{Scheme: parsed.Scheme, Host: parsed.Hostname(), Port: port}
	return origin, strings.TrimRight(parsed.Path, "/"), parsed, nil
}

// apiURL is the source's api endpoint at path.
func apiURL(base *url.URL, apiPath string) *url.URL {
	out := *base
	out.Path = strings.TrimRight(base.Path, "/") + normalizePath(apiPath)
	return &out
}

// checkAuthorize runs the current request recheck inside the caller's write
// transaction. An embedded source without a request context passes through.
func (s *Source) checkAuthorize(ctx context.Context, tx *sql.Tx) error {
	if s.authorize == nil {
		return nil
	}
	return s.authorize(ctx, tx)
}

func validateSave(in SaveInput) error {
	switch {
	// The key is a create-time identity. An edit addresses the stored row and may
	// omit it; a supplied one is still bounded.
	case in.ID == 0 && strings.TrimSpace(in.Key) == "":
		return errors.New("indexer: invalid key")
	case len(in.Key) > 128:
		return errors.New("indexer: invalid key")
	case strings.TrimSpace(in.Name) == "" || len(in.Name) > 256:
		return errors.New("indexer: invalid name")
	case in.Kind != "newznab" && in.Kind != "torznab" && in.Kind != btnKind && !pairKind(in.Kind):
		return errors.New("indexer: invalid kind")
	case len(in.Username) > 512 || len(in.Passkey) > 512 ||
		strings.ContainsAny(in.Username, ":\r\n\x00") || strings.ContainsAny(in.Passkey, "\r\n\x00"):
		return errors.New("indexer: invalid credential")
	case pairKind(in.Kind) && in.APIKey != "":
		return errors.New("indexer: invalid api key")
	case !pairKind(in.Kind) && (in.Username != "" || in.Passkey != ""):
		return errors.New("indexer: invalid credential")
	case pairKind(in.Kind) && (in.Username == "") != (in.Passkey == ""):
		return errors.New("indexer: username and passkey are required together")
	case len(in.RequiredFlags) > 0 && in.Kind != ptpKind:
		return errors.New("indexer: requiredFlags only apply to ptp")
	case len(in.RequiredFlags) > maxPTPRequiredFlags:
		return errors.New("indexer: requiredFlags over bound")
	case (in.SizeUnit != "" || in.SourceContractDigest != "") && in.Kind != torrentpotatoKind:
		return errors.New("indexer: sizeUnit and sourceContractDigest only apply to torrentpotato")
	case in.Kind == torrentpotatoKind && (in.SizeUnit == "" || in.SourceContractDigest == ""):
		return errors.New("indexer: torrentpotato needs sizeUnit and sourceContractDigest")
	case in.BaseURL == "" || len(in.BaseURL) > 2048:
		return errors.New("indexer: invalid base url")
	case len(normalizePath(in.APIPath)) > 512:
		return errors.New("indexer: invalid api path")
	case len(in.APIKey) > 512:
		return errors.New("indexer: invalid api key")
	case in.APILimit < 1 || in.APILimit > 1_000_000 || in.APIWindowSeconds < 1 || in.APIWindowSeconds > 604800:
		return errors.New("indexer: invalid api policy")
	case in.GrabLimit < 1 || in.GrabLimit > 1_000_000 || in.GrabWindowSeconds < 1 || in.GrabWindowSeconds > 604800:
		return errors.New("indexer: invalid grab policy")
	case in.ID != 0 && in.ExpectedRevision < 1:
		return errors.New("indexer: invalid expected revision")
	}
	if _, err := ValidatePTPRequiredFlags(in.RequiredFlags); err != nil {
		return err
	}
	if in.Kind == torrentpotatoKind {
		if _, err := ValidateTorrentPotatoProfile(in.SizeUnit, in.SourceContractDigest); err != nil {
			return err
		}
	}
	parsed, err := url.Parse(in.BaseURL)
	if err != nil || parsed.User != nil || parsed.RawQuery != "" {
		return errors.New("indexer: base url must not carry userinfo or a query")
	}
	return nil
}

// pairKind reports whether a kind seals a username:passkey pair as one
// credential instead of an api key.
func pairKind(kind string) bool {
	return kind == filelistKind || kind == hdbitKind || kind == ptpKind || kind == torrentpotatoKind
}

func normalizePath(path string) string {
	if path == "" {
		return "/api"
	}
	if !strings.HasPrefix(path, "/") {
		return "/" + path
	}
	return path
}

func mask(key string) string {
	if len(key) <= 4 {
		return "••••"
	}
	return "••••" + key[len(key)-4:]
}

func statusOf(row storedb.IndexerStatus) Status {
	var last *int64
	if row.LastTestAt.Valid {
		v := row.LastTestAt.Int64
		last = &v
	}
	return Status{
		SourceID: SourceID(row.SourceID), State: row.State, Reason: row.Reason,
		ConfigRevision: row.ConfigRevision, CapabilityRevision: row.CapabilityRevision,
		LastTestAt: last, Revision: row.Revision,
	}
}

// FactState is the state of one provider fact. A known value is observed from
// the named source; an unknown value is absent; a conflict is two contradictory
// observations and never becomes an automatic identity.
type FactState string

const (
	FactKnown    FactState = "known"
	FactUnknown  FactState = "unknown"
	FactConflict FactState = "conflict"
)

// Fact is one attributed provider fact.
type Fact[T any] struct {
	State  FactState `json:"state"`
	Value  T         `json:"value,omitempty"`
	Source string    `json:"source,omitempty"`
}

// MarshalJSON keeps a known zero value visible. The plain omitempty tag would
// drop a real zero seed count or ratio, making it indistinguishable from an
// unknown fact; unknown and conflict facts still carry no value.
func (f Fact[T]) MarshalJSON() ([]byte, error) {
	type wire struct {
		State  FactState `json:"state"`
		Value  *T        `json:"value,omitempty"`
		Source string    `json:"source,omitempty"`
	}
	out := wire{State: f.State, Source: f.Source}
	if f.State == FactKnown {
		value := f.Value
		out.Value = &value
	}
	return json.Marshal(out)
}

// KnownFact returns a known fact observed from source.
func KnownFact[T any](value T, source string) Fact[T] {
	return Fact[T]{State: FactKnown, Value: value, Source: source}
}

// UnknownFact is a fact the source did not state.
func UnknownFact[T any]() Fact[T] { return Fact[T]{State: FactUnknown} }

// IdentityNamespace is the vocabulary a title ID lives in.
type IdentityNamespace string

const (
	NamespaceTMDB   IdentityNamespace = "tmdb"
	NamespaceIMDB   IdentityNamespace = "imdb"
	NamespaceTVDB   IdentityNamespace = "tvdb"
	NamespaceTVMaze IdentityNamespace = "tvmaze"
)

// Valid reports whether the namespace is one this build understands.
func (n IdentityNamespace) Valid() bool {
	switch n {
	case NamespaceTMDB, NamespaceIMDB, NamespaceTVDB, NamespaceTVMaze:
		return true
	}
	return false
}

// ProviderTitleIdentities is the complete namespaced identity evidence of one
// release. A missing namespace is unknown, never zero; a title-versus-ID
// disagreement stays a conflict and is never resolved by a title-only fallback.
type ProviderTitleIdentities struct {
	Movie  *Fact[int64]  `json:"movie,omitempty"`
	IMDB   *Fact[string] `json:"imdb,omitempty"`
	TVDB   *Fact[int64]  `json:"tvdb,omitempty"`
	Source string        `json:"source,omitempty"`
}

// SourceProfileBinding names the configured source profile a release was read
// under, so a later change cannot silently reinterpret the released facts.
type SourceProfileBinding struct {
	IndexerID string `json:"indexerId"`
	Profile   string `json:"profile"`
	Revision  int64  `json:"revision"`
}

// Valid reports whether the binding names its source and profile.
func (b SourceProfileBinding) Valid() bool {
	return b.IndexerID != "" && b.Profile != "" && b.Revision >= 1
}

// ArtifactRef is the retained artifact a release points at. The sealed bytes and
// their secret URL stay in the acquisition owner's storage.
type ArtifactRef struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	SizeBytes int64  `json:"sizeBytes,omitempty"`
}

// Release is the complete retained release value. IndexerName is the name the
// source reported at acquisition, independent of any later configuration rename.
type Release struct {
	Ref                ReleaseRef              `json:"ref"`
	Key                string                  `json:"key"`
	Title              string                  `json:"title"`
	Protocol           string                  `json:"protocol"`
	IndexerName        *string                 `json:"indexerName,omitempty"`
	Binding            SourceProfileBinding    `json:"binding"`
	ProviderIdentities ProviderTitleIdentities `json:"providerIdentities"`
	IndexerFlags       []string                `json:"indexerFlags,omitempty"`
	Languages          []string                `json:"languages,omitempty"`
	SizeBytes          int64                   `json:"sizeBytes,omitempty"`
	Published          int64                   `json:"published,omitempty"`
	Seeders            Fact[int64]             `json:"seeders"`
	Peers              Fact[int64]             `json:"peers"`
	Torrent            *TorrentFacts           `json:"torrent,omitempty"`
	IndexerPriority    int                     `json:"indexerPriority"`
	AgeDays            int64                   `json:"ageDays,omitempty"`
	Artifact           *ArtifactRef            `json:"artifact,omitempty"`
}

// TorrentFacts is the torrent-only evidence one Torznab release carries. A
// missing attribute stays unknown and never becomes zero; the seed time is the
// wire value in seconds and the ratio is exact thousandths, so neither is
// reinterpreted as a configured minute or a rounded float. Categories is the
// distinct list a provider repeats across category attributes.
type TorrentFacts struct {
	Hash            Fact[string] `json:"hash"`
	Categories      []int        `json:"categories,omitempty"`
	MinimumRatio    Fact[int64]  `json:"minimumRatioMilli"`
	MinimumSeedTime Fact[int64]  `json:"minimumSeedTimeSeconds"`
}

// RetainedIndexerName returns the exact name the source reported, or the empty
// string. An absent name stays distinct from a retained empty one.
func (r Release) RetainedIndexerName() string {
	if r.IndexerName == nil {
		return ""
	}
	return *r.IndexerName
}

// currentKeyID reads the installation key new records are sealed under.
func currentKeyID(ctx context.Context, tx *sql.Tx) (string, bool, error) {
	var keyID string
	err := tx.QueryRowContext(ctx, `SELECT key_id FROM installation_key WHERE id = 1`).Scan(&keyID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return keyID, err == nil, err
}

// RSSIntervalSeconds is the recorded RSS campaign interval: the spec default of
// 30 minutes. A fresh source and a composition both seed the schedule with it.
const RSSIntervalSeconds = 1800

// rssScheduleName is the persisted schedule the configured interval drives.
const rssScheduleName = "indexer.rss"

// rssPausedAt parks a disabled RSS schedule out of every due sweep. A later
// enabled save rewrites next_due_at from the new interval.
const rssPausedAt = int64(1) << 62

// RSSSetting is the installation's one RSS setting, in whole minutes.
type RSSSetting struct {
	Minutes  int   `json:"minutes"`
	Revision int64 `json:"revision"`
}

// Settings returns the stored RSS setting.
func (s *Source) Settings(ctx context.Context) (RSSSetting, error) {
	var out RSSSetting
	err := s.db.Read(ctx, func(tx *sql.Tx) error {
		row, err := storedb.New(tx).GetIndexerSettings(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			// An installation that predates the settings row keeps the recorded
			// default interval until the owner saves one.
			out = RSSSetting{Minutes: rssDefaultMinutes, Revision: 1}
			return nil
		}
		if err != nil {
			return err
		}
		out = RSSSetting{Minutes: int(row.RssLimit), Revision: row.Revision}
		return nil
	})
	return out, err
}

// SaveSettings compare-and-swaps the RSS setting and echoes the stored value.
// The clamped minutes drive the indexer.rss schedule in the same transaction: a
// positive interval rewrites interval_s and next_due_at, and zero or below parks
// the schedule out of the due sweep.
func (s *Source) SaveSettings(ctx context.Context, minutes int, expected int64) (RSSSetting, error) {
	if minutes < -1000 || minutes > 1000 {
		return RSSSetting{}, errors.New("indexer: invalid rss interval")
	}
	var out RSSSetting
	err := s.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIndexerSettings(ctx)
		if errors.Is(err, sql.ErrNoRows) {
			// A missing row is a fresh default at revision 1, not a failed edit:
			// the caller that expected that revision inserts it before the
			// compare-and-swap. Any other expectation is stale.
			if expected != 1 {
				return fmt.Errorf("%w: rss revision 1, want %d", ErrRevisionConflict, expected)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO indexer_settings (id, rss_limit, revision) VALUES (1, ?, 1)`, minutes); err != nil {
				return err
			}
			out = RSSSetting{Minutes: minutes, Revision: 1}
			return s.writeRSSSchedule(ctx, tx, minutes)
		}
		if err != nil {
			return err
		}
		if row.Revision != expected {
			return fmt.Errorf("%w: rss revision %d, want %d", ErrRevisionConflict, row.Revision, expected)
		}
		if err := q.UpdateIndexerSettings(ctx, storedb.UpdateIndexerSettingsParams{RssLimit: int64(minutes), Revision: row.Revision}); err != nil {
			return err
		}
		next, err := q.GetIndexerSettings(ctx)
		if err != nil {
			return err
		}
		out = RSSSetting{Minutes: int(next.RssLimit), Revision: next.Revision}
		return s.writeRSSSchedule(ctx, tx, out.Minutes)
	})
	return out, err
}

// writeRSSSchedule binds one stored interval to the indexer.rss schedule. The
// clamp is the same one the pass uses, so the schedule and the enabled bit can
// never disagree.
func (s *Source) writeRSSSchedule(ctx context.Context, tx *sql.Tx, stored int) error {
	clamped, enabled := RSSMinutes(stored)
	if !enabled {
		_, err := tx.ExecContext(ctx, `UPDATE schedule SET next_due_at = ?, revision = revision + 1 WHERE name = ?`,
			rssPausedAt, rssScheduleName)
		return err
	}
	interval := int64(clamped) * 60
	next := s.now().Unix() + interval
	_, err := tx.ExecContext(ctx, `INSERT INTO schedule (name, kind, rule, interval_s, local_time, zone, next_due_at, revision)
		VALUES (?, ?, 'interval', ?, NULL, NULL, ?, 1)
		ON CONFLICT (name) DO UPDATE SET interval_s = excluded.interval_s, next_due_at = excluded.next_due_at,
			revision = schedule.revision + 1`,
		rssScheduleName, rssScheduleName, interval, next)
	return err
}
