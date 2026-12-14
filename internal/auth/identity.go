package auth

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Provider kinds an installation may configure. All four speak the same
// authorization-code + PKCE flow (oidc.go); the kind records which deployed
// artifact the configuration was admitted against, never a separate protocol.
const (
	ProviderAuthelia  = "authelia"
	ProviderAuthentik = "authentik"
	ProviderKeycloak  = "keycloak"
	ProviderPocketID  = "pocket_id"
)

// Token authentication styles for the code exchange. One style is configured
// per provider and used exactly; the token endpoint is never probed with a
// second style.
const (
	TokenAuthNone              = "none"
	TokenAuthClientSecretBasic = "client_secret_basic"
	TokenAuthClientSecretPost  = "client_secret_post"
)

// Group sources: where the verified group claim is read from.
const (
	GroupSourceIDToken  = "id_token"
	GroupSourceUserInfo = "userinfo"
)

// Signing algorithms a provider configuration may admit.
const (
	SignRS256 = "RS256"
	SignES256 = "ES256"
	SignEdDSA = "EdDSA"
)

// GroupMapping binds one exact, case-sensitive provider group to a local
// role. Resolution intersects the mapped role with the bound account's own
// role (the local ceiling); a mapping never rewrites the account role and
// never provisions an account.
type GroupMapping struct {
	Group string
	Role  string
}

// ProviderConfig is one configured OIDC provider. ClientSecret is held only
// for the exchange and is never serialized, logged or returned by an API.
type ProviderConfig struct {
	ID                     int64
	Revision               int64
	GroupMapRevision       int64
	Enabled                bool
	Kind                   string
	DisplayName            string
	Issuer                 string
	ClientID               string
	ClientSecret           string
	TokenAuthStyle         string
	GroupSource            string
	GroupClaim             string
	UserInfoURL            string
	Scopes                 []string
	SigningAlgorithms      []string
	GroupMap               []GroupMapping
	ProviderArtifactDigest string
}

func validHTTPSBounded(raw string, max int) bool {
	if raw == "" || len(raw) > max || !utf8.ValidString(raw) {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	return true
}

func hasControlOrSpace(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == ' ' {
			return true
		}
	}
	return false
}

// Validate reports the first closed reason code a configuration is refused
// for, or nil. It never echoes a configured value back.
func (c ProviderConfig) Validate() error {
	switch c.Kind {
	case ProviderAuthelia, ProviderAuthentik, ProviderKeycloak, ProviderPocketID:
	default:
		return errors.New("identity_config_invalid")
	}
	if len(c.DisplayName) < 1 || len(c.DisplayName) > 128 || !utf8.ValidString(c.DisplayName) {
		return errors.New("identity_config_invalid")
	}
	if !validHTTPSBounded(c.Issuer, 2048) {
		return errors.New("identity_config_invalid")
	}
	if c.UserInfoURL != "" && !validHTTPSBounded(c.UserInfoURL, 2048) {
		return errors.New("identity_config_invalid")
	}
	if len(c.ClientID) < 1 || len(c.ClientID) > 256 || !utf8.ValidString(c.ClientID) {
		return errors.New("identity_config_invalid")
	}
	switch c.TokenAuthStyle {
	case TokenAuthNone:
		if c.ClientSecret != "" {
			return errors.New("identity_config_invalid")
		}
	case TokenAuthClientSecretBasic, TokenAuthClientSecretPost:
		if c.ClientSecret == "" {
			return errors.New("secret_required")
		}
	default:
		return errors.New("identity_config_invalid")
	}
	switch c.GroupSource {
	case GroupSourceIDToken, GroupSourceUserInfo:
	default:
		return errors.New("identity_config_invalid")
	}
	if len(c.GroupClaim) < 1 || len(c.GroupClaim) > 128 || hasControlOrSpace(c.GroupClaim) ||
		strings.ContainsAny(c.GroupClaim, "./[]") {
		return errors.New("identity_config_invalid")
	}
	if len(c.Scopes) < 1 || len(c.Scopes) > 8 {
		return errors.New("identity_config_invalid")
	}
	seenScope := make(map[string]bool, len(c.Scopes))
	scopeBytes := 0
	hasOpenID := false
	for _, s := range c.Scopes {
		if s == "" || len(s) > 128 || seenScope[s] || hasControlOrSpace(s) {
			return errors.New("identity_config_invalid")
		}
		seenScope[s] = true
		scopeBytes += len(s)
		hasOpenID = hasOpenID || s == "openid"
	}
	if !hasOpenID || scopeBytes > 512 {
		return errors.New("identity_config_invalid")
	}
	if len(c.SigningAlgorithms) < 1 || len(c.SigningAlgorithms) > 3 {
		return errors.New("identity_config_invalid")
	}
	seenAlg := make(map[string]bool)
	for _, a := range c.SigningAlgorithms {
		switch a {
		case SignRS256, SignES256, SignEdDSA:
		default:
			return errors.New("identity_config_invalid")
		}
		if seenAlg[a] {
			return errors.New("identity_config_invalid")
		}
		seenAlg[a] = true
	}
	if len(c.GroupMap) > 256 {
		return errors.New("identity_config_invalid")
	}
	seenGroup := make(map[string]bool)
	for _, m := range c.GroupMap {
		if len(m.Group) < 1 || len(m.Group) > 256 || !utf8.ValidString(m.Group) || seenGroup[m.Group] {
			return errors.New("identity_config_invalid")
		}
		seenGroup[m.Group] = true
		switch m.Role {
		case RoleAdmin, RoleMember, RoleViewer:
		default:
			return errors.New("identity_config_invalid")
		}
	}
	if c.ProviderArtifactDigest != "" && !isLowerHex64(c.ProviderArtifactDigest) {
		return errors.New("identity_config_invalid")
	}
	return nil
}

func isLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func roleRank(role string) int {
	switch role {
	case RoleViewer:
		return 1
	case RoleMember:
		return 2
	case RoleAdmin:
		return 3
	}
	return 0
}

// GroupDecision is the closed outcome of mapping verified groups.
type GroupDecision struct {
	State string // "valid" | "no_role" | "conflict"
	Role  string // set only when State is "valid"
}

// MapGroups resolves verified groups against configured mappings. An empty
// verified group list is a known no_role, never an unknown. Multiple matches
// grant only when every match names the same role.
func MapGroups(groups []string, mappings []GroupMapping) GroupDecision {
	if len(groups) == 0 {
		return GroupDecision{State: "no_role"}
	}
	role := ""
	for _, g := range groups {
		for _, m := range mappings {
			if m.Group != g {
				continue
			}
			if role == "" {
				role = m.Role
			} else if role != m.Role {
				return GroupDecision{State: "conflict"}
			}
		}
	}
	if role == "" {
		return GroupDecision{State: "no_role"}
	}
	return GroupDecision{State: "valid", Role: role}
}

// EffectiveRole intersects a mapped role with the local account ceiling: the
// lower of the two. An empty mapped role (no group map configured) leaves
// the local role untouched.
func EffectiveRole(localRole, mappedRole string) string {
	if mappedRole == "" || roleRank(mappedRole) >= roleRank(localRole) {
		return localRole
	}
	return mappedRole
}

// Binding is one explicit link between an exact issuer+subject pair and one
// existing local account. Sign-in never creates one. SourceKind is "oidc"
// (ProviderID/ProviderConfigRevision set) or "forward" (ForwardConfigID/
// ForwardConfigRevision set, no provider fields).
type Binding struct {
	ID                     int64
	Revision               int64
	UserID                 int64
	SourceKind             string
	ProviderID             int64
	ProviderConfigRevision int64
	ForwardConfigID        int64
	ForwardConfigRevision  int64
	Issuer                 string
	Subject                string
	Enabled                bool
	CreatedAt              time.Time
}

// IdentityRefusal is a closed sign-in refusal. It carries a reason code
// only: no subject, group, issuer or provider value is ever attached.
type IdentityRefusal struct{ Code string }

func (e *IdentityRefusal) Error() string { return e.Code }

var (
	ErrProviderDisabled  = &IdentityRefusal{Code: "provider_disabled"}
	ErrIssuerMismatch    = &IdentityRefusal{Code: "issuer_mismatch"}
	ErrBindingNotFound   = &IdentityRefusal{Code: "binding_not_found"}
	ErrBindingDisabled   = &IdentityRefusal{Code: "binding_disabled"}
	ErrProviderMismatch  = &IdentityRefusal{Code: "provider_mismatch"}
	ErrBoundUserNotFound = &IdentityRefusal{Code: "user_not_found"}
	ErrBoundUserDisabled = &IdentityRefusal{Code: "user_disabled"}
	ErrNoRole            = &IdentityRefusal{Code: "no_role"}
	ErrGroupConflict     = &IdentityRefusal{Code: "group_conflict"}
)

// SignInResolution is the authorized outcome of one verified provider
// assertion against one explicit binding: the local account and the
// effective (ceiling-intersected) role its session rights are minted from.
type SignInResolution struct {
	UserID        int64
	BindingID     int64
	EffectiveRole string
}

// ResolveSignIn decides one sign-in. findBinding resolves an exact
// issuer+subject pair; loadUser loads the bound local account. Any failure
// is a refusal that creates nothing: no binding, account, session or role.
func ResolveSignIn(cfg ProviderConfig, claims VerifiedClaims,
	findBinding func(issuer, subject string) (Binding, bool),
	loadUser func(id int64) (User, bool)) (SignInResolution, error) {
	if !cfg.Enabled {
		return SignInResolution{}, ErrProviderDisabled
	}
	if claims.Issuer != cfg.Issuer {
		return SignInResolution{}, ErrIssuerMismatch
	}
	binding, ok := findBinding(claims.Issuer, claims.Subject)
	if !ok {
		return SignInResolution{}, ErrBindingNotFound
	}
	if !binding.Enabled {
		return SignInResolution{}, ErrBindingDisabled
	}
	if binding.ProviderID != cfg.ID || binding.Issuer != claims.Issuer || binding.Subject != claims.Subject {
		return SignInResolution{}, ErrProviderMismatch
	}
	user, ok := loadUser(binding.UserID)
	if !ok {
		return SignInResolution{}, ErrBoundUserNotFound
	}
	if user.Disabled {
		return SignInResolution{}, ErrBoundUserDisabled
	}
	effective := user.Role
	if len(cfg.GroupMap) > 0 {
		switch d := MapGroups(claims.Groups, cfg.GroupMap); d.State {
		case "valid":
			effective = EffectiveRole(user.Role, d.Role)
		case "conflict":
			return SignInResolution{}, ErrGroupConflict
		default:
			return SignInResolution{}, ErrNoRole
		}
	}
	if effective == "" {
		return SignInResolution{}, ErrNoRole
	}
	return SignInResolution{UserID: user.ID, BindingID: binding.ID, EffectiveRole: effective}, nil
}

// VerifiedClaims is the verified provider assertion. Groups are the exact
// verified group strings from the configured claim source; nothing else
// from the provider (email, name) is carried or matched on.
type VerifiedClaims struct {
	Issuer    string
	Subject   string
	Groups    []string
	ExpiresAt time.Time

	// raw holds the verified id_token members only until Complete has
	// read the configured group claim; it is cleared before return and
	// never serialized.
	raw map[string]json.RawMessage
}

// ProviderRelink is the one explicit replacement recorded against a retained
// binding row: target UserID is the NEW account (the current account for a
// reactivation of a disabled row). ExpectedRevision is the retained binding
// revision the administrator saw; a stale view conflicts and never replaces
// an intervening winner.
type ProviderRelink struct {
	RequestID        string
	ExpectedRevision int64
	UserID           int64
}

// Observation is one bounded read of a retained verified-assertion
// observation. It carries no group names and no claim material: only the
// mapped role, the lease bounds and the closed state.
type Observation struct {
	ID                     int64
	Revision               int64
	BindingID              int64
	BindingRevision        int64
	GroupMapRevision       int64
	ProviderConfigRevision int64
	ForwardConfigID        int64
	ForwardConfigRevision  int64
	ObservedAt             time.Time
	ValidUntil             time.Time
	MappedRole             string
	State                  string
}

// BindingObservation is the current identity state of one binding: the
// binding and its provider enablement, the local account ceiling, the
// effective role a still-valid latest observation grants, and a bounded
// newest-first observation history. State is one of valid, no_role,
// unavailable, revoked, expired, unbound or unobserved; only valid grants.
type BindingObservation struct {
	Binding         Binding
	ProviderEnabled bool
	LocalRole       string
	EffectiveRole   string
	State           string
	Latest          *Observation
	Observations    []Observation
}

func observationOf(row storedb.IdentityObservation) Observation {
	o := Observation{
		ID: row.ID, Revision: row.Revision, BindingID: row.BindingID,
		BindingRevision: row.BindingRevision, GroupMapRevision: row.GroupMapRevision,
		ObservedAt: time.Unix(row.ObservedAt, 0).UTC(), ValidUntil: time.Unix(row.ValidUntil, 0).UTC(),
		State: row.State,
	}
	if row.ProviderConfigRevision.Valid {
		o.ProviderConfigRevision = row.ProviderConfigRevision.Int64
	}
	if row.ForwardConfigID.Valid {
		o.ForwardConfigID = row.ForwardConfigID.Int64
	}
	if row.ForwardConfigRevision.Valid {
		o.ForwardConfigRevision = row.ForwardConfigRevision.Int64
	}
	if row.MappedRole.Valid {
		o.MappedRole = row.MappedRole.String
	}
	return o
}

// Relink replaces the account of one retained OIDC binding, or reactivates
// it when the target is its current account and the row is disabled. The
// row keeps its id, issuer+subject pair and history; its revision advances
// exactly once, so every federated session minted against the old revision
// or account fences at its next current-authority read. The local role of
// either account is never rewritten here. All preconditions enter the same
// canonical identity_bind receipt as Bind.
func (s *IdentityStore) Relink(ctx context.Context, actor Actor, id int64, in ProviderRelink, current CurrentAuthority) (Binding, bool, error) {
	if !validRequestID(in.RequestID) || id <= 0 || in.ExpectedRevision <= 0 || in.UserID <= 0 {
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
		fmt.Sprint(id), fmt.Sprint(in.ExpectedRevision), fmt.Sprint(in.UserID))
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
		if currentRow.SourceKind != "oidc" && currentRow.SourceKind != "forward" {
			return ErrIdentityConflict
		}
		if currentRow.Enabled == 1 && currentRow.UserID == in.UserID {
			return ErrIdentityConflict
		}
		target, err := q.GetUser(ctx, in.UserID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUserNotFound
		}
		if err != nil {
			return err
		}
		if target.Disabled != 0 {
			return ErrIdentityConflict
		}
		providerRevision := currentRow.ProviderConfigRevision
		forwardRevision := currentRow.ForwardConfigRevision
		if currentRow.SourceKind == "oidc" {
			if !currentRow.ProviderID.Valid {
				return ErrIdentityConflict
			}
			provider, err := q.GetIdentityProvider(ctx, currentRow.ProviderID.Int64)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrIdentityNotFound
			}
			if err != nil {
				return err
			}
			providerRevision = sql.NullInt64{Int64: provider.Revision, Valid: true}
		} else {
			cfg, found, err := loadForwardConfig(ctx, tx)
			if err != nil {
				return err
			}
			if !found {
				return ErrIdentityNotFound
			}
			forwardRevision = sql.NullInt64{Int64: cfg.Revision, Valid: true}
		}
		row, err := q.CASIdentityBinding(ctx, storedb.CASIdentityBindingParams{
			Revision: in.ExpectedRevision + 1, UserID: in.UserID, SourceKind: currentRow.SourceKind,
			ProviderID:             currentRow.ProviderID,
			ProviderConfigRevision: providerRevision,
			ForwardConfigID:        currentRow.ForwardConfigID, ForwardConfigRevision: forwardRevision,
			Issuer: currentRow.Issuer, Subject: currentRow.Subject, Enabled: 1,
			ID: id, ExpectedRevision: in.ExpectedRevision,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		if err != nil {
			return err
		}
		binding = bindingOf(row)
		return insertReceipt(ctx, tx, q, installation, "identity_bind", "identity_binding", id, in.RequestID, digest, keyID, kind, userID, scope, "identity_binding", id, row.Revision, s.now())
	})
	if err != nil {
		return Binding{}, false, err
	}
	return binding, replayed, nil
}

// Observe reads the current identity state of one binding with a bounded
// observation history (at most 100 rows, newest first). It writes nothing
// and extends no lease: an expired or superseded latest observation reports
// its closed state and grants nothing.
func (s *IdentityStore) Observe(ctx context.Context, bindingID int64, limit int) (BindingObservation, error) {
	if bindingID <= 0 {
		return BindingObservation{}, errors.New("identity_config_invalid")
	}
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	now := s.now().UTC()
	var out BindingObservation
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		row, err := q.GetIdentityBinding(ctx, bindingID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrIdentityNotFound
		}
		if err != nil {
			return err
		}
		out.Binding = bindingOf(row)
		user, err := q.GetUser(ctx, row.UserID)
		if err != nil {
			return err
		}
		out.LocalRole = user.Role
		var groupMapRevision int64
		var haveProvider bool
		if row.SourceKind == "oidc" && row.ProviderID.Valid {
			provider, perr := q.GetIdentityProvider(ctx, row.ProviderID.Int64)
			if perr != nil && !errors.Is(perr, sql.ErrNoRows) {
				return perr
			}
			if perr == nil {
				haveProvider = true
				out.ProviderEnabled = provider.Enabled == 1
				groupMapRevision = provider.GroupMapRevision
			}
		}
		var forwardGroupMapRevision int64
		var forwardRevision int64
		var haveForward bool
		if row.SourceKind == "forward" {
			cfg, found, ferr := loadForwardConfig(ctx, tx)
			if ferr != nil {
				return ferr
			}
			if found {
				haveForward = true
				out.ProviderEnabled = cfg.Enabled
				forwardGroupMapRevision = cfg.GroupMapRevision
				forwardRevision = cfg.Revision
			}
		}
		rows, err := q.ListIdentityObservationsByBinding(ctx, storedb.ListIdentityObservationsByBindingParams{BindingID: bindingID, Limit: int64(limit)})
		if err != nil {
			return err
		}
		out.Observations = make([]Observation, 0, len(rows))
		for i := len(rows) - 1; i >= 0; i-- {
			out.Observations = append(out.Observations, observationOf(rows[i]))
		}
		switch {
		case row.Enabled != 1:
			out.State = "unbound"
		case len(rows) == 0:
			out.State = "unobserved"
		default:
			latest := observationOf(rows[len(rows)-1])
			out.Latest = &latest
			switch {
			case latest.BindingRevision != row.Revision:
				out.State = "revoked"
			case latest.State != "valid":
				if latest.State == "no_role" {
					out.State = "no_role"
				} else {
					out.State = "unavailable"
				}
			case !latest.ValidUntil.After(now):
				out.State = "expired"
			case haveProvider && latest.GroupMapRevision != groupMapRevision:
				out.State = "unavailable"
			case !out.ProviderEnabled && row.SourceKind == "oidc":
				out.State = "unavailable"
			case row.SourceKind == "forward" && (!haveForward || !out.ProviderEnabled || latest.ForwardConfigRevision != forwardRevision || latest.GroupMapRevision != forwardGroupMapRevision):
				out.State = "unavailable"
			default:
				out.State = "valid"
				out.EffectiveRole = EffectiveRole(out.LocalRole, latest.MappedRole)
			}
		}
		return nil
	})
	if err != nil {
		return BindingObservation{}, err
	}
	return out, nil
}

// groupsDigestOf derives the retained observation digest. groups is empty
// only for a mapped-role sign-in recorded through LoginBoundUser, which
// never sees the verified group strings; the digest then binds the mapped
// role and binding revision instead of inventing group membership.
func groupsDigestOf(role string, bindingID, bindingRevision int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("identity-observation-v1\n%s\n%d\n%d", role, bindingID, bindingRevision)))
	return hex.EncodeToString(sum[:])
}
