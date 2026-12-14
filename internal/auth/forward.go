package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strings"
	"time"
	"unicode/utf8"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// CredentialForward is the credential kind of a validated forward identity.
// It is never issued as a cookie or bearer: the guard mints it per request
// from the actual TCP peer plus the configured headers, and it dies with
// that request (streams carry it only as a short-lived provenance ref).
const CredentialForward = "forward"

// ForwardLease bounds one validated forward assertion.
const ForwardLease = 60 * time.Second

// ForwardConfig is the one configured forward-trust row (installation
// singleton id=1). TrustedPeers are canonical CIDR strings. ProviderID is
// zero for a forward-only installation (no OIDC provider rows needed) or
// names the provider whose exact issuer this config also asserts.
type ForwardConfig struct {
	ID               int64
	Revision         int64
	GroupMapRevision int64
	Enabled          bool
	Issuer           string
	ProviderID       int64
	TrustedPeers     []string
	SubjectHeader    string
	GroupsHeader     string
	GroupsEncoding   string
	GroupMap         []GroupMapping
}

// ForwardConfigure is one ConfigureForward save. ExpectedRevision zero is
// the explicit absent arm (first save over the empty singleton); a positive
// value CAS-edits the current row. There is no fabricated initial revision.
type ForwardConfigure struct {
	RequestID        string
	ExpectedRevision int64
	Config           ForwardConfig
}

// ForwardBind creates one explicit forward-only link to a local account.
type ForwardBind struct {
	RequestID string
	UserID    int64
	Subject   string
}

func validHTTPToken(s string) bool {
	if len(s) < 1 || len(s) > 64 {
		return false
	}
	for _, c := range []byte(s) {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0:
		default:
			return false
		}
	}
	return true
}

// canonicalPrefix returns the stored form of one peer prefix: masked, with
// an IPv4-mapped IPv6 prefix folded to its IPv4 form. ok is false for an
// invalid prefix.
func canonicalPrefix(raw string) (netip.Prefix, bool) {
	p, err := netip.ParsePrefix(raw)
	if err != nil || !p.IsValid() {
		return netip.Prefix{}, false
	}
	addr := p.Addr()
	bits := p.Bits()
	if addr.Is4In6() {
		addr = addr.Unmap()
		bits -= 96
		if bits < 0 {
			return netip.Prefix{}, false
		}
	}
	return netip.PrefixFrom(addr, bits).Masked(), true
}

// ParseForwardPeers parses and canonicalizes configured peer CIDRs.
func ParseForwardPeers(raws []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(raws))
	for _, raw := range raws {
		p, ok := canonicalPrefix(raw)
		if !ok {
			return nil, errors.New("forward_config_invalid")
		}
		out = append(out, p)
	}
	return out, nil
}

// Validate reports the first closed reason code a forward configuration is
// refused for, or nil. It never echoes a configured value back.
func (c ForwardConfig) Validate() error {
	if len(c.Issuer) < 1 || len(c.Issuer) > 2048 || !utf8.ValidString(c.Issuer) || hasControlOrSpace(c.Issuer) {
		return errors.New("forward_config_invalid")
	}
	if c.ProviderID < 0 {
		return errors.New("forward_config_invalid")
	}
	peers, err := ParseForwardPeers(c.TrustedPeers)
	if err != nil {
		return err
	}
	if len(peers) < 1 || len(peers) > 64 {
		return errors.New("forward_config_invalid")
	}
	seen := make(map[string]bool, len(peers))
	for i, raw := range c.TrustedPeers {
		if peers[i].String() != raw || seen[raw] {
			return errors.New("forward_config_invalid")
		}
		seen[raw] = true
	}
	if !validHTTPToken(c.SubjectHeader) || !validHTTPToken(c.GroupsHeader) ||
		strings.EqualFold(c.SubjectHeader, c.GroupsHeader) {
		return errors.New("forward_config_invalid")
	}
	if c.GroupsEncoding != "json_array" {
		return errors.New("forward_config_invalid")
	}
	if len(c.GroupMap) > 256 {
		return errors.New("forward_config_invalid")
	}
	seenGroup := make(map[string]bool)
	for _, m := range c.GroupMap {
		if len(m.Group) < 1 || len(m.Group) > 256 || !utf8.ValidString(m.Group) || seenGroup[m.Group] {
			return errors.New("forward_config_invalid")
		}
		seenGroup[m.Group] = true
		switch m.Role {
		case RoleAdmin, RoleMember, RoleViewer:
		default:
			return errors.New("forward_config_invalid")
		}
	}
	return nil
}

func forwardConfigOfRow(revision, groupMapRevision int64, enabled bool, issuer string, providerID sql.NullInt64, peersJSON, subjectHeader, groupsHeader, encoding, mappingsJSON string) (ForwardConfig, error) {
	cfg := ForwardConfig{
		ID: 1, Revision: revision, GroupMapRevision: groupMapRevision, Enabled: enabled,
		Issuer: issuer, SubjectHeader: subjectHeader, GroupsHeader: groupsHeader, GroupsEncoding: encoding,
	}
	if providerID.Valid {
		cfg.ProviderID = providerID.Int64
	}
	if err := json.Unmarshal([]byte(peersJSON), &cfg.TrustedPeers); err != nil {
		return ForwardConfig{}, err
	}
	var mappings []groupMappingJSON
	if err := json.Unmarshal([]byte(mappingsJSON), &mappings); err != nil {
		return ForwardConfig{}, err
	}
	for _, m := range mappings {
		cfg.GroupMap = append(cfg.GroupMap, GroupMapping(m))
	}
	if cfg.GroupMap == nil {
		cfg.GroupMap = []GroupMapping{}
	}
	if cfg.TrustedPeers == nil {
		cfg.TrustedPeers = []string{}
	}
	return cfg, nil
}

// loadForwardConfig reads the singleton inside tx. found is false when no
// trust row exists yet: absent is a legitimate empty state, never a
// fabricated default.
func loadForwardConfig(ctx context.Context, tx *sql.Tx) (ForwardConfig, bool, error) {
	var revision, groupMapRevision int64
	var enabled int64
	var issuer, peersJSON, subjectHeader, groupsHeader, encoding, mappingsJSON string
	var providerID sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT revision, enabled, issuer, provider_id, trusted_peer_prefixes,
		subject_header, groups_header, groups_encoding, group_map_revision, group_mappings
		FROM forward_identity_config WHERE id = 1`).
		Scan(&revision, &enabled, &issuer, &providerID, &peersJSON, &subjectHeader, &groupsHeader, &encoding, &groupMapRevision, &mappingsJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ForwardConfig{}, false, nil
	}
	if err != nil {
		return ForwardConfig{}, false, err
	}
	cfg, err := forwardConfigOfRow(revision, groupMapRevision, enabled == 1, issuer, providerID, peersJSON, subjectHeader, groupsHeader, encoding, mappingsJSON)
	return cfg, err == nil, err
}

// GetForwardConfig reads the current forward trust row, if one is saved.
func (s *IdentityStore) GetForwardConfig(ctx context.Context) (ForwardConfig, bool, error) {
	var cfg ForwardConfig
	var found bool
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var e error
		cfg, found, e = loadForwardConfig(ctx, tx)
		return e
	})
	return cfg, found, err
}

func forwardParts(cfg ForwardConfig, absent bool, expected int64) []string {
	arm := "current"
	if absent {
		arm = "absent"
	}
	parts := []string{arm, fmt.Sprint(expected), fmt.Sprint(cfg.Enabled), cfg.Issuer,
		fmt.Sprint(cfg.ProviderID), cfg.SubjectHeader, cfg.GroupsHeader, cfg.GroupsEncoding}
	parts = append(parts, cfg.TrustedPeers...)
	for _, m := range cfg.GroupMap {
		parts = append(parts, m.Group+"\x00"+m.Role)
	}
	return parts
}

func encodeForward(cfg ForwardConfig) (peers, mappings string, err error) {
	pb, err := json.Marshal(cfg.TrustedPeers)
	if err != nil {
		return "", "", err
	}
	m := make([]groupMappingJSON, 0, len(cfg.GroupMap))
	for _, g := range cfg.GroupMap {
		m = append(m, groupMappingJSON(g))
	}
	mb, err := json.Marshal(m)
	if err != nil {
		return "", "", err
	}
	return string(pb), string(mb), nil
}

// ConfigureForward saves the one forward-trust row. It requires current
// identity:manage plus providers:manage. ExpectedRevision zero is the
// explicit absent first save; a positive value CAS-edits the current row,
// so competing first saves conflict instead of overwriting the winner.
func (s *IdentityStore) ConfigureForward(ctx context.Context, actor Actor, in ForwardConfigure, current CurrentAuthority) (ForwardConfig, bool, error) {
	if !validRequestID(in.RequestID) || in.ExpectedRevision < 0 {
		return ForwardConfig{}, false, errors.New("forward_config_invalid")
	}
	if err := in.Config.Validate(); err != nil {
		return ForwardConfig{}, false, err
	}
	var installation string
	if err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		i, e := storedb.New(tx).GetInstallation(ctx)
		installation = i.InstallID
		return e
	}); err != nil {
		return ForwardConfig{}, false, err
	}
	absent := in.ExpectedRevision == 0
	digest, keyID := identityDigest(installation, "identity_forward_configure", in.RequestID,
		forwardParts(in.Config, absent, in.ExpectedRevision)...)
	var (
		rec      ForwardConfig
		replayed bool
	)
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, RightIdentityManage, s.now(), current)
		if err != nil {
			return err
		}
		if _, err := actor.Recheck(ctx, q, RightProvidersManage, s.now(), current); err != nil {
			return err
		}
		kind, userID, scope, err := subjectOf(p, installation)
		if err != nil {
			return err
		}
		if op, found, err := findReceipt(ctx, tx, installation, "identity_forward_configure", in.RequestID, kind, userID, scope); err != nil {
			return err
		} else if found {
			if op.digest != digest {
				return ErrIdentityConflict
			}
			row, ok, err := loadForwardConfig(ctx, tx)
			if err != nil {
				return err
			}
			if !ok {
				return ErrIdentityNotFound
			}
			rec, replayed = row, true
			return nil
		}
		if in.Config.ProviderID > 0 {
			provider, err := q.GetIdentityProvider(ctx, in.Config.ProviderID)
			if errors.Is(err, sql.ErrNoRows) {
				return errors.New("forward_config_invalid")
			}
			if err != nil {
				return err
			}
			if provider.Issuer != in.Config.Issuer {
				return errors.New("forward_config_invalid")
			}
		}
		currentRow, found, err := loadForwardConfig(ctx, tx)
		if err != nil {
			return err
		}
		peers, mappings, err := encodeForward(in.Config)
		if err != nil {
			return err
		}
		providerArg := sql.NullInt64{}
		if in.Config.ProviderID > 0 {
			providerArg = sql.NullInt64{Int64: in.Config.ProviderID, Valid: true}
		}
		if absent {
			if found {
				return &RevisionConflict{CurrentRevision: currentRow.Revision}
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO forward_identity_config
				(id, revision, enabled, issuer, provider_id, trusted_peer_prefixes, subject_header, groups_header, groups_encoding, group_map_revision, group_mappings)
				VALUES (1, 1, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
				boolInt(in.Config.Enabled), in.Config.Issuer, providerArg, peers,
				in.Config.SubjectHeader, in.Config.GroupsHeader, in.Config.GroupsEncoding, mappings)
			if err != nil {
				return err
			}
			rec = in.Config
			rec.ID, rec.Revision, rec.GroupMapRevision = 1, 1, 1
			return insertReceipt(ctx, tx, q, installation, "identity_forward_configure", "forward_identity_config", 1, in.RequestID, digest, keyID, kind, userID, scope, "forward_identity_config", 1, 1, s.now())
		}
		if !found {
			return &RevisionConflict{}
		}
		if currentRow.Revision != in.ExpectedRevision {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		groupMapRevision := currentRow.GroupMapRevision
		if !sameMappings(currentRow.GroupMap, in.Config.GroupMap) {
			groupMapRevision++
		}
		res, err := tx.ExecContext(ctx, `UPDATE forward_identity_config SET revision = ?, enabled = ?, issuer = ?,
			provider_id = ?, trusted_peer_prefixes = ?, subject_header = ?, groups_header = ?, groups_encoding = ?,
			group_map_revision = ?, group_mappings = ? WHERE id = 1 AND revision = ?`,
			in.ExpectedRevision+1, boolInt(in.Config.Enabled), in.Config.Issuer, providerArg, peers,
			in.Config.SubjectHeader, in.Config.GroupsHeader, in.Config.GroupsEncoding,
			groupMapRevision, mappings, in.ExpectedRevision)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return &RevisionConflict{CurrentRevision: currentRow.Revision}
		}
		rec = in.Config
		rec.ID, rec.Revision, rec.GroupMapRevision = 1, in.ExpectedRevision+1, groupMapRevision
		return insertReceipt(ctx, tx, q, installation, "identity_forward_configure", "forward_identity_config", 1, in.RequestID, digest, keyID, kind, userID, scope, "forward_identity_config", 1, rec.Revision, s.now())
	})
	if err != nil {
		return ForwardConfig{}, false, err
	}
	return rec, replayed, nil
}

// BindForward creates the one explicit forward-only issuer+subject link.
// It needs no OIDC provider row: the source is the saved forward config.
func (s *IdentityStore) BindForward(ctx context.Context, actor Actor, in ForwardBind, current CurrentAuthority) (Binding, bool, error) {
	if !validRequestID(in.RequestID) || in.UserID <= 0 ||
		len(in.Subject) < 1 || len(in.Subject) > 255 || !utf8.ValidString(in.Subject) || strings.ContainsAny(in.Subject, "\x00\r\n,") {
		return Binding{}, false, errors.New("forward_config_invalid")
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
		"forward", "1", fmt.Sprint(in.UserID), in.Subject)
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
		cfg, found, err := loadForwardConfig(ctx, tx)
		if err != nil {
			return err
		}
		if !found {
			return errors.New("forward_config_invalid")
		}
		if _, err := q.GetUser(ctx, in.UserID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrUserNotFound
			}
			return err
		}
		if existing, err := q.FindIdentityBindingBySubject(ctx, storedb.FindIdentityBindingBySubjectParams{Issuer: cfg.Issuer, Subject: in.Subject}); err == nil {
			if existing.UserID == in.UserID && existing.SourceKind == "forward" {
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
			ID: bindingID, Revision: 1, UserID: in.UserID, SourceKind: "forward",
			ForwardConfigID:       sql.NullInt64{Int64: 1, Valid: true},
			ForwardConfigRevision: sql.NullInt64{Int64: cfg.Revision, Valid: true},
			Issuer:                cfg.Issuer, Subject: in.Subject, Enabled: 1, CreatedAt: s.now().Unix(),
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

func peerCovered(remoteAddr string, prefixes []netip.Prefix) bool {
	peer, err := netip.ParseAddrPort(remoteAddr)
	if err != nil {
		return false
	}
	addr := peer.Addr().Unmap()
	for _, prefix := range prefixes {
		p := prefix
		if p.Addr().Is4In6() && p.Bits() >= 96 {
			p = netip.PrefixFrom(p.Addr().Unmap(), p.Bits()-96)
		}
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func validForwardSubject(s string) bool {
	if len(s) < 1 || len(s) > 255 || !utf8.ValidString(s) || strings.Contains(s, ",") {
		return false
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return s == strings.TrimSpace(s)
}

// parseForwardGroups strictly decodes one JSON string-array header value:
// no trailing data, no non-string members, bounded counts and bytes.
func parseForwardGroups(raw string) ([]string, bool) {
	if len(raw) > 8192 {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	var groups []string
	if err := dec.Decode(&groups); err != nil || groups == nil {
		return nil, false
	}
	if dec.More() {
		return nil, false
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, false
	}
	if len(groups) > 256 {
		return nil, false
	}
	total := 0
	for _, g := range groups {
		if len(g) < 1 || len(g) > 256 || !utf8.ValidString(g) {
			return nil, false
		}
		total += len(g)
	}
	if total > 8192 {
		return nil, false
	}
	return groups, true
}

// AuthenticateForward decides one forward request. handled is false when
// this request is not forward-eligible at all (no enabled config, or the
// actual TCP peer is not both a configured trusted proxy and a configured
// forward peer): the guard then falls through to its next authenticator
// and the forwarded headers are ignored. Once the peer is trusted and an
// identity header is present, handled is true and any invalidity is a
// terminal refusal with no cookie or bypass fallback. A success mints no
// cookie and no session row; it records one bounded observation and
// returns its in-request session provenance.
func (s *IdentityStore) AuthenticateForward(ctx context.Context, remoteAddr string, trustedProxies []netip.Prefix, header http.Header) (Session, CredentialRef, bool, error) {
	cfg, found, err := s.GetForwardConfig(ctx)
	if err != nil {
		return Session{}, CredentialRef{}, false, err
	}
	if !found || !cfg.Enabled {
		return Session{}, CredentialRef{}, false, nil
	}
	peers, err := ParseForwardPeers(cfg.TrustedPeers)
	if err != nil {
		return Session{}, CredentialRef{}, true, ErrSessionInvalid
	}
	if !peerCovered(remoteAddr, trustedProxies) || !peerCovered(remoteAddr, peers) {
		return Session{}, CredentialRef{}, false, nil
	}
	subjects := header.Values(cfg.SubjectHeader)
	groupsValues := header.Values(cfg.GroupsHeader)
	if len(subjects) == 0 && len(groupsValues) == 0 {
		return Session{}, CredentialRef{}, false, nil
	}
	terminal := func() (Session, CredentialRef, bool, error) {
		return Session{}, CredentialRef{}, true, ErrSessionInvalid
	}
	if len(subjects) != 1 || len(groupsValues) != 1 || !validForwardSubject(subjects[0]) {
		return terminal()
	}
	groups, ok := parseForwardGroups(groupsValues[0])
	if !ok {
		return terminal()
	}
	now := s.now().UTC().Truncate(time.Second)
	validUntil := now.Add(ForwardLease)
	var result Session
	var resultRef CredentialRef
	err = s.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		current, found, err := loadForwardConfig(ctx, tx)
		if err != nil {
			return err
		}
		if !found || !current.Enabled || current.Issuer != cfg.Issuer {
			return ErrSessionInvalid
		}
		cfg = current
		row, err := q.FindIdentityBindingBySubject(ctx, storedb.FindIdentityBindingBySubjectParams{Issuer: cfg.Issuer, Subject: subjects[0]})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrSessionInvalid
		}
		if err != nil {
			return err
		}
		if row.SourceKind != "forward" || row.Enabled != 1 || !row.ForwardConfigID.Valid || row.ForwardConfigID.Int64 != 1 {
			return ErrSessionInvalid
		}
		var providerRevision sql.NullInt64
		if cfg.ProviderID > 0 {
			provider, err := q.GetIdentityProvider(ctx, cfg.ProviderID)
			if err != nil || provider.Enabled != 1 || provider.Issuer != cfg.Issuer {
				return ErrSessionInvalid
			}
			providerRevision = sql.NullInt64{Int64: provider.Revision, Valid: true}
		}
		user, err := q.GetUser(ctx, row.UserID)
		if err != nil || user.Disabled != 0 {
			return ErrSessionInvalid
		}
		effective := user.Role
		mapped := ""
		if len(cfg.GroupMap) > 0 {
			switch d := MapGroups(groups, cfg.GroupMap); d.State {
			case "valid":
				mapped = d.Role
				effective = EffectiveRole(user.Role, d.Role)
			default:
				return ErrSessionInvalid
			}
		}
		inst, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		authCfg, err := q.GetCurrentAuthConfiguration(ctx)
		if err != nil {
			return err
		}
		var observationID int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0)+1 FROM identity_observation`).Scan(&observationID); err != nil {
			return err
		}
		if _, err := q.InsertIdentityObservation(ctx, storedb.InsertIdentityObservationParams{
			ID: observationID, Revision: 1, BindingID: row.ID, BindingRevision: row.Revision,
			SourceKind: "forward", ProviderConfigRevision: providerRevision,
			ForwardConfigID:       sql.NullInt64{Int64: 1, Valid: true},
			ForwardConfigRevision: sql.NullInt64{Int64: cfg.Revision, Valid: true},
			GroupMapRevision:      cfg.GroupMapRevision, ObservedAt: now.Unix(), ValidUntil: validUntil.Unix(),
			GroupsDigest: groupsDigestOf(digestRole(mapped, effective), row.ID, row.Revision),
			MappedRole:   sql.NullString{String: mapped, Valid: mapped != ""}, State: "valid",
		}); err != nil {
			return err
		}
		sum := sha256.Sum256([]byte(fmt.Sprintf("forward-observation-v1\n%d\n%d", row.ID, observationID)))
		result = Session{
			User:                   User{ID: user.ID, Username: user.Username, Role: user.Role, Disabled: user.Disabled != 0, Revision: user.Revision, CreatedAt: time.Unix(user.CreatedAt, 0).UTC()},
			Rights:                 roleRights(effective),
			Credential:             CredentialForward,
			RestoreEpoch:           inst.RestoreEpoch,
			ExpiresAt:              validUntil,
			InstallationID:         inst.InstallID,
			CredentialRevision:     observationID,
			UserRevision:           user.Revision,
			PermissionRevision:     authCfg.PermissionRevision,
			IdentityConfigRevision: authCfg.IdentityConfigRevision,
			tokenSHA256:            hex.EncodeToString(sum[:]),
			federated:              true,
			fedBindingID:           row.ID,
			fedBindingRevision:     row.Revision,
			fedObservationID:       observationID,
			fedGroupMapRevision:    cfg.GroupMapRevision,
			fedValidUntil:          validUntil,
		}
		resultRef = forwardRef(result, cfg.Revision)
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrSessionInvalid) {
			return terminal()
		}
		return Session{}, CredentialRef{}, true, err
	}
	return result, resultRef, true, nil
}

func digestRole(mapped, effective string) string {
	if mapped != "" {
		return mapped
	}
	return effective
}

// PeerIsTrustedProxy reports whether the actual TCP peer is covered by the
// installation's trusted-proxy prefixes.
func PeerIsTrustedProxy(remoteAddr string, trustedProxies []netip.Prefix) bool {
	return peerCovered(remoteAddr, trustedProxies)
}
