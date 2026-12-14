package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// IdentityStore is the persistence owner for configured OIDC providers and
// their explicit bindings (00053). Every write rechecks the actor's
// identity:manage authority inside its writer transaction, records one
// household_operation identity receipt, and CAS-guards revisioned rows.
// The client secret is sealed in the secret store (purpose per provider)
// and never appears on a ProviderRecord.
type IdentityStore struct {
	DB      *store.DB
	Secrets *secret.Store
	Now     func() time.Time
	// RP is the relying-party owner Start/CompleteSignIn compose over; the
	// server composition sets it (shared outbound transport). Nil means the
	// flow is unavailable, never a direct fetch fallback.
	RP *OIDC
}

func NewIdentityStore(db *store.DB, secrets *secret.Store) *IdentityStore {
	return &IdentityStore{DB: db, Secrets: secrets, Now: time.Now}
}

func (s *IdentityStore) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

var (
	ErrIdentityConflict        = errors.New("identity_conflict")
	ErrIdentityUnavailable     = errors.New("identity_unavailable")
	ErrIdentityNotFound        = errors.New("identity_not_found")
	ErrIdentityBindingDisabled = errors.New("identity_binding_disabled")
)

// ProviderRecord is one provider as callers outside sign-in see it: the
// validated configuration with the client secret removed and its presence
// reported as a boolean.
type ProviderRecord struct {
	Config               ProviderConfig
	CredentialConfigured bool
}

type ProviderCreate struct {
	RequestID string
	Config    ProviderConfig
}

type ProviderConfigure struct {
	RequestID        string
	ExpectedRevision int64
	Config           ProviderConfig
}

type ProviderBind struct {
	RequestID  string
	ProviderID int64
	UserID     int64
	Subject    string
}

type ProviderUnbind struct {
	RequestID        string
	ExpectedRevision int64
}

func providerPurpose(id int64) string {
	return fmt.Sprintf("identity-provider-%d", id)
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func artifactDigest(cfg ProviderConfig) string {
	if cfg.ProviderArtifactDigest != "" {
		return cfg.ProviderArtifactDigest
	}
	sum := sha256.Sum256([]byte("identity_provider.config.1\x00" + cfg.Kind + "\x00" + cfg.Issuer + "\x00" + cfg.ClientID))
	return hex.EncodeToString(sum[:])
}

type groupMappingJSON struct {
	Group string `json:"group"`
	Role  string `json:"role"`
}

func encodeProvider(cfg ProviderConfig) (scopes, algs, mappings string, err error) {
	if cfg.Scopes == nil {
		cfg.Scopes = []string{}
	}
	if cfg.SigningAlgorithms == nil {
		cfg.SigningAlgorithms = []string{}
	}
	m := make([]groupMappingJSON, 0, len(cfg.GroupMap))
	for _, g := range cfg.GroupMap {
		m = append(m, groupMappingJSON(g))
	}
	sb, err := json.Marshal(cfg.Scopes)
	if err != nil {
		return "", "", "", err
	}
	ab, err := json.Marshal(cfg.SigningAlgorithms)
	if err != nil {
		return "", "", "", err
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return "", "", "", err
	}
	return string(sb), string(ab), string(mb), nil
}

func providerRecordOf(row storedb.IdentityProvider) (ProviderRecord, error) {
	cfg := ProviderConfig{
		ID: row.ID, Revision: row.Revision, GroupMapRevision: row.GroupMapRevision,
		Enabled: row.Enabled == 1, Kind: row.Kind, DisplayName: row.DisplayName,
		Issuer: row.Issuer, ClientID: row.ClientID, TokenAuthStyle: row.TokenAuthStyle,
		GroupSource: row.GroupSource, GroupClaim: row.GroupClaim,
		ProviderArtifactDigest: row.ProviderArtifactDigest,
	}
	if row.UserinfoURL.Valid {
		cfg.UserInfoURL = row.UserinfoURL.String
	}
	if err := json.Unmarshal([]byte(row.Scopes), &cfg.Scopes); err != nil {
		return ProviderRecord{}, err
	}
	if err := json.Unmarshal([]byte(row.SigningAlgorithms), &cfg.SigningAlgorithms); err != nil {
		return ProviderRecord{}, err
	}
	var mappings []groupMappingJSON
	if err := json.Unmarshal([]byte(row.GroupMappings), &mappings); err != nil {
		return ProviderRecord{}, err
	}
	for _, m := range mappings {
		cfg.GroupMap = append(cfg.GroupMap, GroupMapping(m))
	}
	if cfg.GroupMap == nil {
		cfg.GroupMap = []GroupMapping{}
	}
	return ProviderRecord{Config: cfg, CredentialConfigured: row.SecretID.Valid}, nil
}

func bindingOf(row storedb.IdentityBinding) Binding {
	return Binding{
		ID: row.ID, Revision: row.Revision, UserID: row.UserID, SourceKind: row.SourceKind,
		ProviderID: row.ProviderID.Int64, ProviderConfigRevision: row.ProviderConfigRevision.Int64,
		ForwardConfigID: row.ForwardConfigID.Int64, ForwardConfigRevision: row.ForwardConfigRevision.Int64,
		Issuer: row.Issuer, Subject: row.Subject, Enabled: row.Enabled == 1,
		CreatedAt: time.Unix(row.CreatedAt, 0).UTC(),
	}
}

func identityDigest(installation, operation, requestID string, parts ...string) (string, string) {
	key := sha256.Sum256([]byte("household." + operation + ".payload.1\x00" + installation))
	keySum := sha256.Sum256(key[:])
	keyID := hex.EncodeToString(keySum[:])
	mac := hmac.New(sha256.New, key[:])
	for _, part := range append([]string{operation, requestID}, parts...) {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		mac.Write(n[:])
		mac.Write([]byte(part))
	}
	return hex.EncodeToString(mac.Sum(nil)), keyID
}

func configParts(cfg ProviderConfig) []string {
	parts := []string{
		cfg.Kind, cfg.DisplayName, cfg.Issuer, cfg.ClientID, cfg.ClientSecret,
		cfg.TokenAuthStyle, cfg.GroupSource, cfg.GroupClaim, cfg.UserInfoURL,
		artifactDigest(cfg), fmt.Sprint(cfg.Enabled),
	}
	parts = append(parts, cfg.Scopes...)
	parts = append(parts, cfg.SigningAlgorithms...)
	for _, m := range cfg.GroupMap {
		parts = append(parts, m.Group+"\x00"+m.Role)
	}
	return parts
}

// subjectOf names the receipt subject of a rechecked principal, mirroring
// CreateAccount: a user subject, or the qualified bypass scope digest.
func subjectOf(p Principal, installation string) (kind string, userID int64, bypassScope string, err error) {
	if p.credential == CredentialLocalBypass {
		return CredentialLocalBypass, 0, bypassScopeDigest(installation), nil
	}
	subj, err := PersistentSubjectFor(p)
	if err != nil {
		return "", 0, "", err
	}
	return "user", subj.UserID, "", nil
}

type receipt struct {
	id       int64
	digest   string
	resultID int64
}

// findReceipt resolves the replay slot of one identity operation for the
// rechecked subject inside tx.
func findReceipt(ctx context.Context, tx *sql.Tx, installation, operation, requestID, kind string, userID int64, bypassScope string) (receipt, bool, error) {
	var r receipt
	err := tx.QueryRowContext(ctx, `SELECT id, payload_digest, COALESCE(result_id,0) FROM household_operation
		WHERE installation_ref = ? AND operation_code = ? AND request_id = ?
		AND ((subject_kind = 'user' AND subject_user_id = ?) OR (subject_kind = 'local_bypass' AND qualified_bypass_scope = ?)) LIMIT 1`,
		installation, operation, requestID, userID, bypassScope).Scan(&r.id, &r.digest, &r.resultID)
	if errors.Is(err, sql.ErrNoRows) {
		return receipt{}, false, nil
	}
	if err != nil {
		return receipt{}, false, err
	}
	return r, true, nil
}

func insertReceipt(ctx context.Context, tx *sql.Tx, q *storedb.Queries, installation, operation, namespace string, resourceID int64, requestID, digest, keyID, kind string, userID int64, bypassScope string, resultNamespace string, resultID, resultRevision int64, now time.Time) error {
	var nextID int64
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM household_operation`).Scan(&nextID); err != nil {
		return err
	}
	subj := sql.NullInt64{Int64: userID, Valid: kind == "user"}
	scope := sql.NullString{String: bypassScope, Valid: bypassScope != ""}
	_, err := q.InsertHouseholdOperation(ctx, storedb.InsertHouseholdOperationParams{
		ID: nextID, Revision: 1, InstallationRef: installation, SubjectKind: kind, SubjectUserID: subj, QualifiedBypassScope: scope,
		OperationCode: operation, ResourceNamespace: namespace, ResourceID: resourceID, RequestID: requestID,
		PayloadDigest: digest, DigestKeyID: sql.NullString{String: keyID, Valid: true}, State: "completed",
		ResultNamespace: sql.NullString{String: resultNamespace, Valid: true}, ResultID: sql.NullInt64{Int64: resultID, Valid: true},
		ResultRevision: sql.NullInt64{Int64: resultRevision, Valid: true}, ResultDigest: sql.NullString{String: digest, Valid: true}, CreatedAt: now.Unix(),
	})
	return err
}

func validRequestID(id string) bool { return len(id) >= 1 && len(id) <= 128 && utf8.ValidString(id) }

// sealSecret writes plaintext as the next version of provider id's secret
// record inside tx and returns its id/version. An existing id (when
// keepID > 0) is retired and version-bumped; otherwise a fresh id mints.
func (s *IdentityStore) sealSecret(ctx context.Context, tx *sql.Tx, q *storedb.Queries, providerID int64, plaintext string, keepID, keepVersion int64) (int64, int64, error) {
	if s.Secrets == nil {
		return 0, 0, ErrIdentityUnavailable
	}
	purpose := providerPurpose(providerID)
	id, version := keepID, keepVersion+1
	if keepID > 0 {
		if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: keepID, Version: keepVersion}); err != nil {
			return 0, 0, err
		}
	} else {
		var err error
		id, err = secret.NextID(ctx, tx)
		if err != nil {
			return 0, 0, err
		}
		version = 1
	}
	keyID, err := q.GetInstallationKey(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		keyID, _, err = s.Secrets.MintKey()
		if err == nil {
			err = q.SetInstallationKey(ctx, keyID)
		}
	}
	if err != nil {
		return 0, 0, err
	}
	keyBytes, err := s.Secrets.ReadKey(keyID)
	if err != nil {
		return 0, 0, err
	}
	nonce, ciphertext, err := secret.Seal(keyBytes, id, version, purpose, []byte(plaintext))
	if err != nil {
		return 0, 0, err
	}
	if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
		ID: id, Version: version, Purpose: purpose, KeyID: keyID,
		Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: s.now().Unix(),
	}); err != nil {
		return 0, 0, err
	}
	return id, version, nil
}

func (s *IdentityStore) openSecret(ctx context.Context, tx *sql.Tx, q *storedb.Queries, row storedb.IdentityProvider) (string, error) {
	if !row.SecretID.Valid || s.Secrets == nil {
		return "", nil
	}
	var keyID string
	var nonce, ciphertext []byte
	err := tx.QueryRowContext(ctx, `SELECT key_id, nonce, ciphertext FROM secret WHERE id = ? AND version = ?`,
		row.SecretID.Int64, row.SecretVersion.Int64).Scan(&keyID, &nonce, &ciphertext)
	if err != nil {
		return "", err
	}
	keyBytes, err := s.Secrets.ReadKey(keyID)
	if err != nil {
		return "", err
	}
	plain, err := secret.Open(keyBytes, row.SecretID.Int64, row.SecretVersion.Int64, providerPurpose(row.ID), nonce, ciphertext)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// CreateProvider creates one provider under identity:manage with its
// identity_provider_create receipt. A replay (same actor, RequestID and
// payload) returns the original provider; a changed payload conflicts.
func (s *IdentityStore) CreateProvider(ctx context.Context, actor Actor, in ProviderCreate, current CurrentAuthority) (ProviderRecord, bool, error) {
	if !validRequestID(in.RequestID) {
		return ProviderRecord{}, false, errors.New("identity_config_invalid")
	}
	if err := in.Config.Validate(); err != nil {
		return ProviderRecord{}, false, err
	}
	var installation string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		i, e := storedb.New(tx).GetInstallation(ctx)
		installation = i.InstallID
		return e
	}); err != nil {
		return ProviderRecord{}, false, err
	}
	digest, keyID := identityDigest(installation, "identity_provider_create", in.RequestID, configParts(in.Config)...)
	var (
		rec      ProviderRecord
		replayed bool
	)
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, RightIdentityManage, s.now(), current)
		if err != nil {
			return err
		}
		kind, userID, scope, err := subjectOf(p, installation)
		if err != nil {
			return err
		}
		if op, found, err := findReceipt(ctx, tx, installation, "identity_provider_create", in.RequestID, kind, userID, scope); err != nil {
			return err
		} else if found {
			if op.digest != digest || op.resultID <= 0 {
				return ErrIdentityConflict
			}
			row, err := q.GetIdentityProvider(ctx, op.resultID)
			if err != nil {
				return err
			}
			rec, err = providerRecordOf(row)
			replayed = true
			return err
		}
		var providerID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM identity_provider`).Scan(&providerID); err != nil {
			return err
		}
		var secretID, secretVersion sql.NullInt64
		var secretRowID, secretRowVersion int64
		if in.Config.ClientSecret != "" {
			secretRowID, secretRowVersion, err = s.sealSecret(ctx, tx, q, providerID, in.Config.ClientSecret, 0, 0)
			if err != nil {
				return err
			}
			secretID = sql.NullInt64{Int64: secretRowID, Valid: true}
			secretVersion = sql.NullInt64{Int64: secretRowVersion, Valid: true}
		}
		scopes, algs, mappings, err := encodeProvider(in.Config)
		if err != nil {
			return err
		}
		userinfo := sql.NullString{String: in.Config.UserInfoURL, Valid: in.Config.UserInfoURL != ""}
		row, err := q.InsertIdentityProvider(ctx, storedb.InsertIdentityProviderParams{
			ID: providerID, Revision: 1, Enabled: boolInt(in.Config.Enabled), Kind: in.Config.Kind,
			DisplayName: in.Config.DisplayName, Issuer: in.Config.Issuer, ClientID: in.Config.ClientID,
			TokenAuthStyle: in.Config.TokenAuthStyle, GroupSource: in.Config.GroupSource, GroupClaim: in.Config.GroupClaim,
			UserinfoURL: userinfo, GroupMapRevision: 1, ProviderArtifactDigest: artifactDigest(in.Config),
			Scopes: scopes, SigningAlgorithms: algs, GroupMappings: mappings,
			SecretID: secretID, SecretVersion: secretVersion,
		})
		if err != nil {
			return err
		}
		rec, err = providerRecordOf(row)
		if err != nil {
			return err
		}
		return insertReceipt(ctx, tx, q, installation, "identity_provider_create", "identity_provider", providerID, in.RequestID, digest, keyID, kind, userID, scope, "identity_provider", providerID, 1, s.now())
	})
	if err != nil {
		return ProviderRecord{}, false, err
	}
	return rec, replayed, nil
}

// ConfigureProvider CAS-edits one provider. An empty ClientSecret keeps the
// sealed secret; a non-empty one replaces it with a new secret version.
func (s *IdentityStore) ConfigureProvider(ctx context.Context, actor Actor, id int64, in ProviderConfigure, current CurrentAuthority) (ProviderRecord, bool, error) {
	if !validRequestID(in.RequestID) || id <= 0 || in.ExpectedRevision <= 0 {
		return ProviderRecord{}, false, errors.New("identity_config_invalid")
	}
	var installation string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		i, e := storedb.New(tx).GetInstallation(ctx)
		installation = i.InstallID
		return e
	}); err != nil {
		return ProviderRecord{}, false, err
	}
	digest, keyID := identityDigest(installation, "identity_provider_configure", in.RequestID,
		append([]string{fmt.Sprint(id), fmt.Sprint(in.ExpectedRevision)}, configParts(in.Config)...)...)
	var (
		rec      ProviderRecord
		replayed bool
	)
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, RightIdentityManage, s.now(), current)
		if err != nil {
			return err
		}
		kind, userID, scope, err := subjectOf(p, installation)
		if err != nil {
			return err
		}
		if op, found, err := findReceipt(ctx, tx, installation, "identity_provider_configure", in.RequestID, kind, userID, scope); err != nil {
			return err
		} else if found {
			if op.digest != digest || op.resultID <= 0 {
				return ErrIdentityConflict
			}
			row, err := q.GetIdentityProvider(ctx, op.resultID)
			if err != nil {
				return err
			}
			rec, err = providerRecordOf(row)
			replayed = true
			return err
		}
		currentRow, err := q.GetIdentityProvider(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		if currentRow.Revision != in.ExpectedRevision {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		// Validate against the effective secret: a replacement when one is
		// supplied, the sealed one when kept.
		effective := in.Config
		if effective.ClientSecret == "" {
			plain, err := s.openSecret(ctx, tx, q, currentRow)
			if err != nil {
				return err
			}
			effective.ClientSecret = plain
		}
		if err := effective.Validate(); err != nil {
			return err
		}
		secretID, secretVersion := currentRow.SecretID, currentRow.SecretVersion
		if in.Config.ClientSecret != "" {
			var keepID, keepVersion int64
			if currentRow.SecretID.Valid {
				keepID, keepVersion = currentRow.SecretID.Int64, currentRow.SecretVersion.Int64
			}
			sid, sver, err := s.sealSecret(ctx, tx, q, id, in.Config.ClientSecret, keepID, keepVersion)
			if err != nil {
				return err
			}
			secretID = sql.NullInt64{Int64: sid, Valid: true}
			secretVersion = sql.NullInt64{Int64: sver, Valid: true}
		}
		groupMapRevision := currentRow.GroupMapRevision
		old, err := providerRecordOf(currentRow)
		if err != nil {
			return err
		}
		if !sameMappings(old.Config.GroupMap, in.Config.GroupMap) {
			groupMapRevision++
		}
		scopes, algs, mappings, err := encodeProvider(in.Config)
		if err != nil {
			return err
		}
		userinfo := sql.NullString{String: in.Config.UserInfoURL, Valid: in.Config.UserInfoURL != ""}
		row, err := q.CASIdentityProvider(ctx, storedb.CASIdentityProviderParams{
			Revision: in.ExpectedRevision + 1, Enabled: boolInt(in.Config.Enabled), Kind: in.Config.Kind,
			DisplayName: in.Config.DisplayName, Issuer: in.Config.Issuer, ClientID: in.Config.ClientID,
			TokenAuthStyle: in.Config.TokenAuthStyle, GroupSource: in.Config.GroupSource, GroupClaim: in.Config.GroupClaim,
			UserinfoURL: userinfo, GroupMapRevision: groupMapRevision, ProviderArtifactDigest: artifactDigest(in.Config),
			Scopes: scopes, SigningAlgorithms: algs, GroupMappings: mappings,
			SecretID: secretID, SecretVersion: secretVersion,
			ID: id, ExpectedRevision: in.ExpectedRevision,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		if err != nil {
			return err
		}
		rec, err = providerRecordOf(row)
		if err != nil {
			return err
		}
		return insertReceipt(ctx, tx, q, installation, "identity_provider_configure", "identity_provider", id, in.RequestID, digest, keyID, kind, userID, scope, "identity_provider", id, row.Revision, s.now())
	})
	if err != nil {
		return ProviderRecord{}, false, err
	}
	return rec, replayed, nil
}

func sameMappings(a, b []GroupMapping) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Bind creates the one explicit issuer+subject link to an existing local
// account. Sign-in never creates a binding; this write is the only path.
func (s *IdentityStore) Bind(ctx context.Context, actor Actor, in ProviderBind, current CurrentAuthority) (Binding, bool, error) {
	if !validRequestID(in.RequestID) || in.ProviderID <= 0 || in.UserID <= 0 ||
		len(in.Subject) < 1 || len(in.Subject) > 255 || !utf8.ValidString(in.Subject) || strings.ContainsAny(in.Subject, "\x00\r\n") {
		return Binding{}, false, errors.New("identity_config_invalid")
	}
	var installation string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		i, e := storedb.New(tx).GetInstallation(ctx)
		installation = i.InstallID
		return e
	}); err != nil {
		return Binding{}, false, err
	}
	digest, keyID := identityDigest(installation, "identity_bind", in.RequestID,
		fmt.Sprint(in.ProviderID), fmt.Sprint(in.UserID), in.Subject)
	var (
		binding  Binding
		replayed bool
	)
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, RightIdentityManage, s.now(), current)
		if err != nil {
			return err
		}
		kind, userID, scope, err := subjectOf(p, installation)
		if err != nil {
			return err
		}
		if op, found, err := findReceipt(ctx, tx, installation, "identity_bind", in.RequestID, kind, userID, scope); err != nil {
			return err
		} else if found {
			if op.digest != digest || op.resultID <= 0 {
				return ErrIdentityConflict
			}
			row, err := q.GetIdentityBinding(ctx, op.resultID)
			if err != nil {
				return err
			}
			binding = bindingOf(row)
			replayed = true
			return nil
		}
		provider, err := q.GetIdentityProvider(ctx, in.ProviderID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		if _, err := q.GetUser(ctx, in.UserID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrUserNotFound
			}
			return err
		}
		if existing, err := q.FindIdentityBindingBySubject(ctx, storedb.FindIdentityBindingBySubjectParams{Issuer: provider.Issuer, Subject: in.Subject}); err == nil {
			if existing.UserID == in.UserID && existing.ProviderID.Valid && existing.ProviderID.Int64 == in.ProviderID {
				binding = bindingOf(existing)
				replayed = true
				return nil
			}
			return ErrIdentityConflict
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var bindingID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM identity_binding`).Scan(&bindingID); err != nil {
			return err
		}
		row, err := q.InsertIdentityBinding(ctx, storedb.InsertIdentityBindingParams{
			ID: bindingID, Revision: 1, UserID: in.UserID, SourceKind: "oidc",
			ProviderID:             sql.NullInt64{Int64: in.ProviderID, Valid: true},
			ProviderConfigRevision: sql.NullInt64{Int64: provider.Revision, Valid: true},
			Issuer:                 provider.Issuer, Subject: in.Subject, Enabled: 1, CreatedAt: s.now().Unix(),
		})
		if err != nil {
			return err
		}
		binding = bindingOf(row)
		return insertReceipt(ctx, tx, q, installation, "identity_bind", "identity_binding", bindingID, in.RequestID, digest, keyID, kind, userID, scope, "identity_binding", bindingID, 1, s.now())
	})
	if err != nil {
		return Binding{}, false, err
	}
	return binding, replayed, nil
}

// Unbind disables one binding under revision CAS. The row (and any
// observations naming it) is retained; sign-in refuses a disabled binding.
func (s *IdentityStore) Unbind(ctx context.Context, actor Actor, id int64, in ProviderUnbind, current CurrentAuthority) (Binding, bool, error) {
	if !validRequestID(in.RequestID) || id <= 0 || in.ExpectedRevision <= 0 {
		return Binding{}, false, errors.New("identity_config_invalid")
	}
	var installation string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		i, e := storedb.New(tx).GetInstallation(ctx)
		installation = i.InstallID
		return e
	}); err != nil {
		return Binding{}, false, err
	}
	digest, keyID := identityDigest(installation, "identity_unbind", in.RequestID, fmt.Sprint(id), fmt.Sprint(in.ExpectedRevision))
	var (
		binding  Binding
		replayed bool
	)
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, RightIdentityManage, s.now(), current)
		if err != nil {
			return err
		}
		kind, userID, scope, err := subjectOf(p, installation)
		if err != nil {
			return err
		}
		if op, found, err := findReceipt(ctx, tx, installation, "identity_unbind", in.RequestID, kind, userID, scope); err != nil {
			return err
		} else if found {
			if op.digest != digest || op.resultID <= 0 {
				return ErrIdentityConflict
			}
			row, err := q.GetIdentityBinding(ctx, op.resultID)
			if err != nil {
				return err
			}
			binding = bindingOf(row)
			replayed = true
			return nil
		}
		currentRow, err := q.GetIdentityBinding(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		if currentRow.Revision != in.ExpectedRevision {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		row, err := q.CASIdentityBinding(ctx, storedb.CASIdentityBindingParams{
			Revision: in.ExpectedRevision + 1, UserID: currentRow.UserID, SourceKind: currentRow.SourceKind,
			ProviderID: currentRow.ProviderID, ProviderConfigRevision: currentRow.ProviderConfigRevision,
			ForwardConfigID: currentRow.ForwardConfigID, ForwardConfigRevision: currentRow.ForwardConfigRevision,
			Issuer: currentRow.Issuer, Subject: currentRow.Subject, Enabled: 0,
			ID: id, ExpectedRevision: in.ExpectedRevision,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		if err != nil {
			return err
		}
		binding = bindingOf(row)
		return insertReceipt(ctx, tx, q, installation, "identity_unbind", "identity_binding", id, in.RequestID, digest, keyID, kind, userID, scope, "identity_binding", id, row.Revision, s.now())
	})
	if err != nil {
		return Binding{}, false, err
	}
	return binding, replayed, nil
}

// ListProviders reads every configured provider, secrets masked.
func (s *IdentityStore) ListProviders(ctx context.Context) ([]ProviderRecord, error) {
	var records []ProviderRecord
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := storedb.New(tx).ListIdentityProviders(ctx, 500)
		if err != nil {
			return err
		}
		for _, row := range rows {
			rec, err := providerRecordOf(row)
			if err != nil {
				return err
			}
			records = append(records, rec)
		}
		return nil
	})
	if records == nil {
		records = []ProviderRecord{}
	}
	return records, err
}

// ListBindings reads one account's bindings (bounded).
func (s *IdentityStore) ListBindings(ctx context.Context, userID int64) ([]Binding, error) {
	var bindings []Binding
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := storedb.New(tx).ListIdentityBindings(ctx, storedb.ListIdentityBindingsParams{UserID: userID, Limit: 500})
		if err != nil {
			return err
		}
		for _, row := range rows {
			bindings = append(bindings, bindingOf(row))
		}
		return nil
	})
	if bindings == nil {
		bindings = []Binding{}
	}
	return bindings, err
}

// LoadProviderConfig loads one provider for the RP flow, secret decrypted.
// The result must never be serialized toward a client.
func (s *IdentityStore) LoadProviderConfig(ctx context.Context, id int64) (ProviderConfig, bool, error) {
	var cfg ProviderConfig
	var found bool
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIdentityProvider(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rec, err := providerRecordOf(row)
		if err != nil {
			return err
		}
		cfg = rec.Config
		plain, err := s.openSecret(ctx, tx, q, row)
		if err != nil {
			return err
		}
		cfg.ClientSecret = plain
		found = true
		return nil
	})
	return cfg, found, err
}

// Resolve decides one verified sign-in against persisted bindings via
// ResolveSignIn. An unbound subject refuses before any account or session
// exists.
func (s *IdentityStore) Resolve(ctx context.Context, cfg ProviderConfig, claims VerifiedClaims) (SignInResolution, error) {
	var (
		binding  Binding
		haveBind bool
		user     User
		haveUser bool
	)
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.FindIdentityBindingBySubject(ctx, storedb.FindIdentityBindingBySubjectParams{Issuer: claims.Issuer, Subject: claims.Subject})
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		binding, haveBind = bindingOf(row), true
		u, err := q.GetUser(ctx, row.UserID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		user = User{ID: u.ID, Username: u.Username, Role: u.Role, Disabled: u.Disabled != 0, Revision: u.Revision, CreatedAt: time.Unix(u.CreatedAt, 0).UTC()}
		haveUser = true
		return nil
	})
	if err != nil {
		return SignInResolution{}, err
	}
	return ResolveSignIn(cfg, claims,
		func(issuer, subject string) (Binding, bool) {
			if haveBind && binding.Issuer == issuer && binding.Subject == subject {
				return binding, true
			}
			return Binding{}, false
		},
		func(id int64) (User, bool) {
			if haveUser && user.ID == id {
				return user, true
			}
			return User{}, false
		})
}
