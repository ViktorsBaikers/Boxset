package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// CurrentAuthority is the one current-configuration resolver Server supplies.
// It answers the reconciled bypass snapshot and the standing slot-automation
// recheck; later capabilities extend the same interface atomically.
type CurrentAuthority interface {
	CurrentBypass() (BypassConfig, bool)
	RecheckSlotAutomation(context.Context, *sql.Tx, AutomationSlotRef, ExecutionBinding, time.Time) error
}

// ExecutionOrigin is the exclusive durable authority origin of one auth_execution
// row. A user execution carries an authenticated subject; a client policy
// execution carries only the saved configured-policy reference.
type ExecutionOrigin string

const (
	ExecutionOriginUser         ExecutionOrigin = "user_execution"
	ExecutionOriginClientPolicy ExecutionOrigin = "client_policy"
)

// ExecutionBinding is the non-secret durable identity an accepted client
// operation records. It names the operation, resource and accepted payload; no
// credential or user identity travels here.
type ExecutionBinding struct {
	OperationKind string
	OperationID   int64
	ResourceKind  string
	ResourceID    int64
	PayloadSHA256 string
	BindingSHA256 string
}

// AutomationSlotRef names the persisted slot-automation owner an accepted
// finite Follow was captured under. The namespace is fixed to the one Series
// scope owner; the IDs and restore epoch are canonical local values, never a
// retained browser credential.
type AutomationSlotRef struct {
	ScopeNamespace string
	ScopeID        int64
	ScopeRevision  int64
	TitleID        int64
	SlotID         int64
	RestoreEpoch   int64
}

// Validate checks the exact automation reference shape without reading the
// database. The fixed namespace is the only one this capability admits.
func (r AutomationSlotRef) Validate() error {
	if r.ScopeNamespace != AutomationScopeNamespace || r.ScopeID <= 0 || r.ScopeRevision <= 0 ||
		r.TitleID <= 0 || r.SlotID <= 0 || r.RestoreEpoch <= 0 {
		return ErrAutomationDenied
	}
	return nil
}

// AutomationScopeNamespace is the sole namespace an automation slot names.
const AutomationScopeNamespace = "library.series_scope_policy"

// ExecutionID names one persisted automation slot row. It is never an
// auth_execution ID: the additive relation keeps the two namespaces apart.
type ExecutionID int64

var (
	// ErrAutomationUnavailable: no current slot-automation delegate is attached.
	ErrAutomationUnavailable = errors.New("auth: automation delegate unavailable")
	// ErrAutomationDenied: the automation reference or current policy refused.
	ErrAutomationDenied = errors.New("auth: automation slot denied")
	// ErrAutomationStale: the retained automation owner moved or expired.
	ErrAutomationStale = errors.New("auth: automation slot stale")
)

// ClientPolicyRef names the originally saved configured-removal policy a
// client_policy execution was accepted under. Field evidence lives in the
// client_config saved-policy rows; this reference is not authority by itself.
type ClientPolicyRef struct {
	ClientID       string
	ConfigRevision int64
	PolicyRevision int64
	Branch         string
}

// BypassConfig is the reconciled current direct-peer configuration. Revision and
// ValidatedConfigDigest are provider-produced facts, never request input.
type BypassConfig struct {
	Enabled                bool
	LocalBypass            []netip.Prefix
	TrustedProxies         []netip.Prefix
	AllowedHosts           []string
	URLBase                string
	Revision               int64
	ValidatedConfigDigest  string
	PermissionRevision     int64
	IdentityConfigRevision int64
}

// ErrConfigOverflow: advancing one current-configuration component would leave
// its checked positive int64 range.
var ErrConfigOverflow = errors.New("config_revision_overflow")

// ErrConfigConflict: another writer reconciled a different configuration after
// this caller read the singleton.
var ErrConfigConflict = errors.New("config_revision_conflict")

// ReconcileCurrentConfiguration validates the effective immutable Server
// configuration, digests it and its auth-owned components, and inserts or CASes
// the auth_current_config singleton in the caller's transaction. It opens no
// reader or writer, performs no I/O and publishes nothing. The caller commits
// before exposing the returned snapshot.
func ReconcileCurrentConfiguration(ctx context.Context, tx *sql.Tx, cfg BypassConfig) (BypassConfig, error) {
	if tx == nil {
		return BypassConfig{}, errors.New("auth: reconcile without a transaction")
	}
	validated := canonicalBypass(cfg)
	validatedDigest := digest("boxset.validated-config/1", validated)
	permissionDigest := digest("boxset.permission-policy/1", []string{strconv.Itoa(policyVersion), strings.Join(allRights(), " ")})
	identityDigest := digest("boxset.identity-local-only/1", nil)
	bypassDigest := digest("boxset.bypass-config/1", validated)

	q := storedb.New(tx)
	current, err := q.GetCurrentAuthConfiguration(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		if err := q.InsertCurrentAuthConfiguration(ctx, storedb.InsertCurrentAuthConfigurationParams{
			ValidatedConfigDigest:  validatedDigest,
			PermissionConfigDigest: permissionDigest,
			IdentityConfigDigest:   identityDigest,
			BypassConfigDigest:     bypassDigest,
		}); err != nil {
			return BypassConfig{}, fmt.Errorf("auth: insert current configuration: %w", err)
		}
		return BypassConfig{
			Enabled:                len(cfg.LocalBypass) > 0,
			LocalBypass:            slices.Clone(cfg.LocalBypass),
			TrustedProxies:         slices.Clone(cfg.TrustedProxies),
			AllowedHosts:           slices.Clone(cfg.AllowedHosts),
			URLBase:                cfg.URLBase,
			Revision:               1,
			ValidatedConfigDigest:  validatedDigest,
			PermissionRevision:     1,
			IdentityConfigRevision: 1,
		}, nil
	}
	if err != nil {
		return BypassConfig{}, fmt.Errorf("auth: read current configuration: %w", err)
	}
	if current.ValidatedConfigDigest == validatedDigest &&
		current.PermissionConfigDigest == permissionDigest &&
		current.IdentityConfigDigest == identityDigest &&
		current.BypassConfigDigest == bypassDigest {
		return BypassConfig{
			Enabled:                len(cfg.LocalBypass) > 0,
			LocalBypass:            slices.Clone(cfg.LocalBypass),
			TrustedProxies:         slices.Clone(cfg.TrustedProxies),
			AllowedHosts:           slices.Clone(cfg.AllowedHosts),
			URLBase:                cfg.URLBase,
			Revision:               current.BypassRevision,
			ValidatedConfigDigest:  validatedDigest,
			PermissionRevision:     current.PermissionRevision,
			IdentityConfigRevision: current.IdentityConfigRevision,
		}, nil
	}
	permissionRevision, err := advance(current.PermissionRevision, current.PermissionConfigDigest != permissionDigest)
	if err != nil {
		return BypassConfig{}, err
	}
	identityRevision, err := advance(current.IdentityConfigRevision, current.IdentityConfigDigest != identityDigest)
	if err != nil {
		return BypassConfig{}, err
	}
	bypassRevision, err := advance(current.BypassRevision, current.ValidatedConfigDigest != validatedDigest || current.BypassConfigDigest != bypassDigest)
	if err != nil {
		return BypassConfig{}, err
	}
	n, err := q.UpdateCurrentAuthConfiguration(ctx, storedb.UpdateCurrentAuthConfigurationParams{
		PermissionRevision:     permissionRevision,
		IdentityConfigRevision: identityRevision,
		BypassRevision:         bypassRevision,
		ValidatedConfigDigest:  validatedDigest,
		PermissionConfigDigest: permissionDigest,
		IdentityConfigDigest:   identityDigest,
		BypassConfigDigest:     bypassDigest,
		PermissionRevisionOld:  current.PermissionRevision,
		IdentityRevisionOld:    current.IdentityConfigRevision,
		BypassRevisionOld:      current.BypassRevision,
	})
	if err != nil {
		return BypassConfig{}, fmt.Errorf("auth: update current configuration: %w", err)
	}
	if n != 1 {
		return BypassConfig{}, ErrConfigConflict
	}
	return BypassConfig{
		Enabled:                len(cfg.LocalBypass) > 0,
		LocalBypass:            slices.Clone(cfg.LocalBypass),
		TrustedProxies:         slices.Clone(cfg.TrustedProxies),
		AllowedHosts:           slices.Clone(cfg.AllowedHosts),
		URLBase:                cfg.URLBase,
		Revision:               bypassRevision,
		ValidatedConfigDigest:  validatedDigest,
		PermissionRevision:     permissionRevision,
		IdentityConfigRevision: identityRevision,
	}, nil
}

func advance(current int64, changed bool) (int64, error) {
	if !changed {
		return current, nil
	}
	if current <= 0 || current == int64(^uint64(0)>>1) {
		return 0, ErrConfigOverflow
	}
	return current + 1, nil
}

func canonicalBypass(cfg BypassConfig) []string {
	out := []string{"enabled=" + strconv.FormatBool(len(cfg.LocalBypass) > 0)}
	for _, p := range cfg.LocalBypass {
		out = append(out, "local="+p.Masked().String())
	}
	for _, p := range cfg.TrustedProxies {
		out = append(out, "trusted="+p.Masked().String())
	}
	hosts := slices.Clone(cfg.AllowedHosts)
	for i := range hosts {
		hosts[i] = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hosts[i]), "."))
	}
	slices.Sort(hosts)
	for _, h := range hosts {
		if h != "" {
			out = append(out, "host="+h)
		}
	}
	out = append(out, "base="+cfg.URLBase)
	return out
}

func digest(label string, parts []string) string {
	h := sha256.New()
	writeFrame(h, label)
	for _, part := range parts {
		writeFrame(h, part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// PersistentSubjectKind is the closed durable ownership discriminator.
type PersistentSubjectKind string

const (
	SubjectUser        PersistentSubjectKind = "user"
	SubjectLocalBypass PersistentSubjectKind = "local_bypass"
)

// PersistentSubjectKey is the canonical durable subject key, lowercase hex.
type PersistentSubjectKey string

// PersistentSubject is the durable subject identity stored beside an accepted
// preference, result or configuration receipt. It is not authorization.
type PersistentSubject struct {
	Key               PersistentSubjectKey
	Kind              PersistentSubjectKind
	UserID            int64
	BypassScopeDigest string
}

// PersistentSubjectFor constructs the durable subject of a confirmed principal.
// Setup, rights-only, zero or unconfirmed principals are refused.
func PersistentSubjectFor(p Principal) (PersistentSubject, error) {
	if !p.confirmed || !isInstallID(p.installation) {
		return PersistentSubject{}, ErrSessionInvalid
	}
	switch p.credential {
	case CredentialLocalBypass:
		scope := bypassScopeDigest(p.installation)
		return PersistentSubject{
			Key:               PersistentSubjectKey(persistentKey(p.installation, SubjectLocalBypass, 0, scope)),
			Kind:              SubjectLocalBypass,
			BypassScopeDigest: scope,
		}, nil
	case "cookie", "key", "forward":
		if p.userID <= 0 {
			return PersistentSubject{}, ErrSessionInvalid
		}
		return PersistentSubject{
			Key:    PersistentSubjectKey(persistentKey(p.installation, SubjectUser, p.userID, "")),
			Kind:   SubjectUser,
			UserID: p.userID,
		}, nil
	}
	return PersistentSubject{}, ErrSessionInvalid
}

// ValidatePersistentSubject recomputes the exact relation and discriminator
// rules without granting access, reading the database or creating identity.
func ValidatePersistentSubject(installationID string, subject PersistentSubject) error {
	if !isInstallID(installationID) || subject.Key == "" {
		return ErrSessionInvalid
	}
	switch subject.Kind {
	case SubjectUser:
		if subject.UserID <= 0 || subject.BypassScopeDigest != "" {
			return ErrSessionInvalid
		}
		if subject.Key != PersistentSubjectKey(persistentKey(installationID, SubjectUser, subject.UserID, "")) {
			return ErrSessionInvalid
		}
	case SubjectLocalBypass:
		if subject.UserID != 0 || !isDigest(subject.BypassScopeDigest) {
			return ErrSessionInvalid
		}
		if subject.BypassScopeDigest != bypassScopeDigest(installationID) ||
			subject.Key != PersistentSubjectKey(persistentKey(installationID, SubjectLocalBypass, 0, subject.BypassScopeDigest)) {
			return ErrSessionInvalid
		}
	default:
		return ErrSessionInvalid
	}
	return nil
}

func persistentKey(installation string, kind PersistentSubjectKind, userID int64, bypassScope string) string {
	h := sha256.New()
	writeFrame(h, "boxset.persistent-subject")
	writeFrame(h, "1")
	writeFrame(h, installation)
	writeFrame(h, string(kind))
	if kind == SubjectUser {
		writeFrame(h, strconv.FormatInt(userID, 10))
	} else {
		writeFrame(h, bypassScope)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func bypassScopeDigest(installation string) string {
	h := sha256.New()
	writeFrame(h, "boxset.persistent-bypass")
	writeFrame(h, "1")
	writeFrame(h, installation)
	return hex.EncodeToString(h.Sum(nil))
}

func isInstallID(id string) bool {
	if len(id) != 12 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func isDigest(s string) bool {
	if len(s) != 64 || strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// PermissionSubject is the user identity of one PermissionIdentity.
type PermissionSubject struct {
	Kind         string
	UserID       int64
	UserRevision int64
}

// RepresentationScope is one canonical current resource/audience scope.
type RepresentationScope struct {
	Projection  string
	ScopeDigest string
}

// PermissionIdentity is the sole canonical non-secret identity hashed into a
// PermissionKey. It is namespace identity, never authority.
type PermissionIdentity struct {
	InstallID              string
	URLBase                string
	RestoreEpoch           int64
	Subject                PermissionSubject
	CredentialKind         string
	CredentialRevision     int64
	PermissionRevision     int64
	IdentityConfigRevision int64
	PolicyVersion          int64
	EffectiveRights        []string
	Representations        []RepresentationScope
}

const policyVersion = 1

// PermissionKey hashes the canonical non-secret PermissionIdentity.
func PermissionKey(identity PermissionIdentity) (string, error) {
	if !isInstallID(identity.InstallID) || identity.RestoreEpoch <= 0 ||
		identity.CredentialRevision <= 0 || identity.PermissionRevision <= 0 ||
		identity.IdentityConfigRevision <= 0 || identity.PolicyVersion <= 0 {
		return "", ErrSessionInvalid
	}
	if len(identity.EffectiveRights) == 0 || len(identity.Representations) == 0 {
		return "", ErrSessionInvalid
	}
	switch identity.Subject.Kind {
	case "user":
		if identity.Subject.UserID <= 0 || identity.Subject.UserRevision <= 0 {
			return "", ErrSessionInvalid
		}
	case CredentialLocalBypass:
		if identity.Subject.UserID != 0 || identity.Subject.UserRevision != 0 {
			return "", ErrSessionInvalid
		}
	default:
		return "", ErrSessionInvalid
	}
	h := sha256.New()
	writeFrame(h, "boxset.permission_identity.2")
	writeFrame(h, identity.InstallID)
	writeFrame(h, identity.URLBase)
	writeFrame(h, strconv.FormatInt(identity.RestoreEpoch, 10))
	writeFrame(h, identity.Subject.Kind)
	if identity.Subject.Kind == "user" {
		writeFrame(h, strconv.FormatInt(identity.Subject.UserID, 10))
		writeFrame(h, strconv.FormatInt(identity.Subject.UserRevision, 10))
	}
	writeFrame(h, identity.CredentialKind)
	writeFrame(h, strconv.FormatInt(identity.CredentialRevision, 10))
	writeFrame(h, strconv.FormatInt(identity.PermissionRevision, 10))
	writeFrame(h, strconv.FormatInt(identity.IdentityConfigRevision, 10))
	writeFrame(h, strconv.FormatInt(identity.PolicyVersion, 10))
	rights := slices.Clone(identity.EffectiveRights)
	slices.Sort(rights)
	rights = slices.Compact(rights)
	writeFrame(h, strconv.Itoa(len(rights)))
	for _, right := range rights {
		writeFrame(h, right)
	}
	reps := slices.Clone(identity.Representations)
	slices.SortFunc(reps, func(a, b RepresentationScope) int {
		if c := strings.Compare(a.Projection, b.Projection); c != 0 {
			return c
		}
		return strings.Compare(a.ScopeDigest, b.ScopeDigest)
	})
	reps = slices.CompactFunc(reps, func(a, b RepresentationScope) bool { return a == b })
	writeFrame(h, strconv.Itoa(len(reps)))
	for _, rep := range reps {
		writeFrame(h, rep.Projection)
		writeFrame(h, rep.ScopeDigest)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ExactAuthority is the protected confirmation projection of the one auth
// identity. It grants nothing.
type ExactAuthority struct {
	Subject                ExactSubject `json:"subject"`
	UserRevision           string       `json:"userRevision,omitempty"`
	CredentialKind         string       `json:"credentialKind" enum:"cookie,key,forward,local_bypass"`
	PermissionRevision     string       `json:"permissionRevision" pattern:"^[1-9][0-9]*$"`
	CredentialRevision     string       `json:"credentialRevision" pattern:"^[1-9][0-9]*$"`
	RestoreEpoch           string       `json:"restoreEpoch" pattern:"^[1-9][0-9]*$"`
	IdentityConfigRevision string       `json:"identityConfigRevision" pattern:"^[1-9][0-9]*$"`
	PolicyVersion          string       `json:"policyVersion" pattern:"^[1-9][0-9]*$"`
	PermissionKey          string       `json:"permissionKey" pattern:"^[0-9a-f]{64}$"`
}

// ExactSubject is the account or installation subject of an exact authority.
type ExactSubject struct {
	Kind   string `json:"kind" enum:"user,local_bypass"`
	UserID string `json:"userId,omitempty" pattern:"^[1-9][0-9]*$"`
}

func exactAuthority(installation string, userID, userRevision int64, credential string, epoch, credentialRevision int64, cfg storedb.AuthCurrentConfig, rights []string) ExactAuthority {
	// The permission key must be one value for one granted set: canonicalize the
	// rights before the representation digest, whatever order the caller holds.
	rights = slices.Clone(rights)
	slices.Sort(rights)
	rights = slices.Compact(rights)
	subject := ExactSubject{Kind: "user"}
	permissionSubject := PermissionSubject{Kind: "user", UserID: userID, UserRevision: userRevision}
	if credential == CredentialLocalBypass {
		subject = ExactSubject{Kind: CredentialLocalBypass}
		permissionSubject = PermissionSubject{Kind: CredentialLocalBypass}
	} else {
		subject.UserID = strconv.FormatInt(userID, 10)
	}
	scopeDigest := digest("boxset.representation/session", rights)
	identity := PermissionIdentity{
		InstallID:              installation,
		RestoreEpoch:           epoch,
		Subject:                permissionSubject,
		CredentialKind:         credential,
		CredentialRevision:     credentialRevision,
		PermissionRevision:     cfg.PermissionRevision,
		IdentityConfigRevision: cfg.IdentityConfigRevision,
		PolicyVersion:          policyVersion,
		EffectiveRights:        rights,
		Representations:        []RepresentationScope{{Projection: "session", ScopeDigest: scopeDigest}},
	}
	key, err := PermissionKey(identity)
	if err != nil {
		key = ""
	}
	return ExactAuthority{
		Subject:                subject,
		UserRevision:           optionalPositive(userRevision),
		CredentialKind:         credential,
		PermissionRevision:     strconv.FormatInt(cfg.PermissionRevision, 10),
		CredentialRevision:     strconv.FormatInt(credentialRevision, 10),
		RestoreEpoch:           strconv.FormatInt(epoch, 10),
		IdentityConfigRevision: strconv.FormatInt(cfg.IdentityConfigRevision, 10),
		PolicyVersion:          strconv.Itoa(policyVersion),
		PermissionKey:          key,
	}
}

func optionalPositive(v int64) string {
	if v <= 0 {
		return ""
	}
	return strconv.FormatInt(v, 10)
}

func writeFrame(h interface{ Write([]byte) (int, error) }, s string) {
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(s)))
	_, _ = h.Write(size[:])
	_, _ = h.Write([]byte(s))
}

// HostAllowed admits an IP literal, localhost or a configured host name. It is
// the one Host rule shared by setup, login and the direct-peer grant.
func HostAllowed(hostport string, allowed []string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(host, "[]"), ".")
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil || strings.EqualFold(host, "localhost") {
		return true
	}
	for _, a := range allowed {
		if strings.EqualFold(host, strings.TrimSuffix(strings.TrimSpace(a), ".")) {
			return true
		}
	}
	return false
}

// CaptureAutomationExecution records one standing slot-automation owner in the
// caller's transaction. It keeps auth_execution and every incumbent origin
// untouched. A changed accepted scope revokes the previous active owner before
// the new row is written. The current authority callback runs in the same
// transaction, after the row exists, so a refused policy leaves neither row.
func CaptureAutomationExecution(ctx context.Context, tx *sql.Tx, ref AutomationSlotRef, binding ExecutionBinding, now time.Time, authority CurrentAuthority) (ExecutionID, error) {
	if tx == nil || authority == nil {
		return 0, ErrAutomationUnavailable
	}
	if err := ref.Validate(); err != nil {
		return 0, err
	}
	if err := validateAutomationBinding(binding); err != nil {
		return 0, err
	}
	var epoch int64
	if err := tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch); err != nil {
		return 0, fmt.Errorf("auth: read restore epoch: %w", err)
	}
	if epoch != ref.RestoreEpoch {
		return 0, fmt.Errorf("%w: restore epoch", ErrAutomationDenied)
	}
	var id int64
	var ns string
	var scopeID, scopeRevision, titleID, slotID, rowEpoch int64
	var expires sql.NullInt64
	err := tx.QueryRowContext(ctx, `
		SELECT id, scope_namespace, scope_id, scope_revision, title_id, slot_id, restore_epoch, expires_at
		FROM auth_automation_slot WHERE title_id = ? AND slot_id = ? AND state = 'active'`,
		ref.TitleID, ref.SlotID).
		Scan(&id, &ns, &scopeID, &scopeRevision, &titleID, &slotID, &rowEpoch, &expires)
	switch {
	case err == nil:
		if ns == ref.ScopeNamespace && scopeID == ref.ScopeID && scopeRevision == ref.ScopeRevision &&
			titleID == ref.TitleID && slotID == ref.SlotID && rowEpoch == ref.RestoreEpoch &&
			(!expires.Valid || expires.Int64 > now.Unix()) {
			if err := authority.RecheckSlotAutomation(ctx, tx, ref, binding, now); err != nil {
				return 0, err
			}
			return ExecutionID(id), nil
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE auth_automation_slot SET state = 'revoked', revoked_at = ?, revision = revision + 1
			WHERE id = ? AND state = 'active'`, now.Unix(), id); err != nil {
			return 0, fmt.Errorf("auth: revoke automation slot: %w", err)
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return 0, fmt.Errorf("auth: read automation slot: %w", err)
	}
	var next int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO auth_automation_slot
			(revision, title_id, slot_id, restore_epoch, scope_namespace, scope_id, scope_revision, state, expires_at, created_at, revoked_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, 'active', NULL, ?, NULL)
		RETURNING id`,
		ref.TitleID, ref.SlotID, ref.RestoreEpoch, ref.ScopeNamespace, ref.ScopeID, ref.ScopeRevision, now.Unix()).Scan(&next); err != nil {
		return 0, fmt.Errorf("auth: insert automation slot: %w", err)
	}
	if err := authority.RecheckSlotAutomation(ctx, tx, ref, binding, now); err != nil {
		return 0, err
	}
	return ExecutionID(next), nil
}

// RecheckAutomationExecution reloads one retained automation owner and runs the
// current policy check. It never trusts a caller-supplied existence claim: a
// revoked, expired, foreign-epoch or wrong-binding row denies.
func RecheckAutomationExecution(ctx context.Context, tx *sql.Tx, id ExecutionID, binding ExecutionBinding, now time.Time, authority CurrentAuthority) error {
	if tx == nil || authority == nil || id <= 0 {
		return ErrAutomationUnavailable
	}
	if err := validateAutomationBinding(binding); err != nil {
		return err
	}
	var ref AutomationSlotRef
	var state string
	var expires sql.NullInt64
	if err := tx.QueryRowContext(ctx, `
		SELECT scope_namespace, scope_id, scope_revision, title_id, slot_id, restore_epoch, state, expires_at
		FROM auth_automation_slot WHERE id = ?`, int64(id)).
		Scan(&ref.ScopeNamespace, &ref.ScopeID, &ref.ScopeRevision, &ref.TitleID, &ref.SlotID,
			&ref.RestoreEpoch, &state, &expires); err != nil {
		return fmt.Errorf("%w: automation slot", ErrAutomationStale)
	}
	if state != "active" || (expires.Valid && expires.Int64 <= now.Unix()) {
		return fmt.Errorf("%w: automation state", ErrAutomationStale)
	}
	var epoch int64
	if err := tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&epoch); err != nil {
		return fmt.Errorf("auth: read restore epoch: %w", err)
	}
	if epoch != ref.RestoreEpoch {
		return fmt.Errorf("%w: restore epoch", ErrAutomationStale)
	}
	return authority.RecheckSlotAutomation(ctx, tx, ref, binding, now)
}

// RevokeAutomationExecution retires one owner without touching accepted work.
func RevokeAutomationExecution(ctx context.Context, tx *sql.Tx, id ExecutionID, now time.Time) error {
	if tx == nil || id <= 0 {
		return ErrAutomationDenied
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE auth_automation_slot SET state = 'revoked', revoked_at = ?, revision = revision + 1
		WHERE id = ? AND state = 'active'`, now.Unix(), int64(id))
	return err
}

func validateAutomationBinding(binding ExecutionBinding) error {
	if binding.OperationKind != "search" || binding.ResourceKind != "indexer.search_campaign" ||
		binding.OperationID <= 0 || binding.ResourceID <= 0 || binding.OperationID != binding.ResourceID {
		return ErrAutomationDenied
	}
	if !isDigest(binding.PayloadSHA256) || !isDigest(binding.BindingSHA256) {
		return ErrAutomationDenied
	}
	return nil
}

// RequestRootNamespace is the sole namespace a request root names.
const RequestRootNamespace = "requests.household_request"

// RequestRootRef is the durable identity of one accepted private
// request need: the request, its revision, the linked member and
// need, the canonical title/slot, the approving decision and the
// restore epoch the acceptance was captured under. It carries no
// credential; current authority is rechecked from these facts at use.
type RequestRootRef struct {
	ScopeNamespace  string
	RequestID       int64
	RequestRevision int64
	UserID          int64
	NeedID          int64
	NeedRevision    int64
	TitleID         int64
	SlotID          int64
	DecisionID      int64
	RestoreEpoch    int64
}

// Validate checks the exact request-root shape without reading the
// database. The fixed namespace is the only one this capability admits.
func (r RequestRootRef) Validate() error {
	if r.ScopeNamespace != RequestRootNamespace || r.RequestID <= 0 || r.RequestRevision <= 0 ||
		r.UserID <= 0 || r.NeedID <= 0 || r.NeedRevision <= 0 ||
		r.TitleID <= 0 || r.SlotID <= 0 || r.DecisionID <= 0 || r.RestoreEpoch <= 0 {
		return ErrAutomationDenied
	}
	return nil
}

var (
	// ErrRequestRootUnavailable: no current request-root delegate is attached.
	ErrRequestRootUnavailable = errors.New("auth: request-root delegate unavailable")
	// ErrRequestRootDenied: the request root or current policy refused.
	ErrRequestRootDenied = errors.New("auth: request root denied")
)

// RequestRootAuthority is the current-authority delegate for one
// accepted request root. The concrete Server implements it by
// delegating to the requests owner's validator in the caller's
// transaction. It is deliberately separate from CurrentAuthority
// until every explicit double of that interface migrates; merging
// the method there is recorded as follow-up, not assumed.
type RequestRootAuthority interface {
	RecheckRequestRoot(context.Context, *sql.Tx, RequestRootRef, ExecutionBinding, time.Time) error
}
