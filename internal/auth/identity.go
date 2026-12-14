package auth

import (
	"encoding/json"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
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
// existing local account. Sign-in never creates one.
type Binding struct {
	ID                     int64
	Revision               int64
	UserID                 int64
	ProviderID             int64
	ProviderConfigRevision int64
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
