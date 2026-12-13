package compat

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ErrCompatKeyInvalid: an explicit compatibility credential failed
// format, hash, revocation or current-user verification. Terminal:
// it never falls back to a cookie or a broader principal.
var ErrCompatKeyInvalid = errors.New("compat_key_invalid")

// ErrCompatCredentialConflict: more than one explicit transport, a
// malformed explicit credential, Basic auth, or an access_token
// outside SignalR scope. Terminal, like an invalid key.
var ErrCompatCredentialConflict = errors.New("compat_credential_conflict")

// ErrCompatKeyInput: key administration named an unknown or disabled
// user, or an unknown scope.
var ErrCompatKeyInput = errors.New("compat_key_input_invalid")

// ErrCompatForbidden: the current role intersect the key scope does
// not hold the right the resolved route requires.
var ErrCompatForbidden = errors.New("compat_forbidden")

// Explicit transports a compatibility request may present. Exactly
// one may be present; a second explicit credential is a conflict.
const (
	TransportHeader  = "header"
	TransportQuery   = "query-apikey"
	TransportBearer  = "bearer"
	TransportSignalR = "signalr-token"
)

// Explicit is the extracted explicit credential of one request. Token
// is empty unless exactly one well-formed transport presented one.
type Explicit struct {
	Token     string
	Transport string
	Present   bool
	Conflict  bool
}

// ExtractExplicit resolves the request's explicit compatibility
// credential candidates. It reads no credential value into any log
// or error. access_token counts only on a SignalR path; anywhere
// else it is a present-but-conflicting credential, never ignored.
func ExtractExplicit(r *http.Request) Explicit {
	var found []string
	var transports []string
	conflict := false
	add := func(token, transport string) {
		if token == "" {
			conflict = true
			return
		}
		found = append(found, token)
		transports = append(transports, transport)
	}
	if values, ok := r.Header["X-Api-Key"]; ok {
		if len(values) != 1 {
			conflict = true
		} else {
			add(values[0], TransportHeader)
		}
	}
	if values, ok := r.Header["Authorization"]; ok {
		if len(values) != 1 {
			conflict = true
		} else if scheme, token, foundScheme := strings.Cut(values[0], " "); !foundScheme || !strings.EqualFold(scheme, "Bearer") {
			// Basic and every other scheme are not a compatibility
			// transport: present explicit authority that conflicts.
			conflict = true
		} else {
			add(strings.TrimSpace(token), TransportBearer)
		}
	}
	query := r.URL.Query()
	if values, ok := query["apikey"]; ok {
		if len(values) != 1 {
			conflict = true
		} else {
			add(values[0], TransportQuery)
		}
	}
	if values, ok := query["access_token"]; ok {
		if !isSignalRPath(r.URL.Path) || len(values) != 1 {
			conflict = true
		} else {
			add(values[0], TransportSignalR)
		}
	}
	out := Explicit{Conflict: conflict || len(found) > 1}
	out.Present = out.Conflict || len(found) > 0
	if len(found) == 1 && !out.Conflict {
		out.Token = found[0]
		out.Transport = transports[0]
	}
	return out
}

func isSignalRPath(p string) bool {
	lower := strings.ToLower(p)
	return lower == "/signalr" || strings.HasPrefix(lower, "/signalr/")
}

// ValidCompatKeyFormat reports whether raw is a 32 lowercase-hex
// compatibility key. Anything else (including a native bxk_ key) is
// not a compatibility credential and never gains a persona.
func ValidCompatKeyFormat(raw string) bool {
	if len(raw) != 32 {
		return false
	}
	for i := range raw {
		c := raw[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func verifierHex(raw string) string {
	v := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(v[:])
}

// intersectRights mirrors auth.Policy's role/scope tables exactly
// (compat cannot import auth: store tests import compat, and auth
// imports store). policy_compat_test in auth pins the two together.
func intersectRights(role, scope string) []string {
	var roleRights, scopeRights []string
	switch role {
	case "admin":
		roleRights = allNativeRights()
	case "member":
		roleRights = []string{"status:read", "library:read", "requests:read_own", "requests:write_own"}
	case "viewer":
		roleRights = []string{"status:read", "library:read"}
	}
	switch scope {
	case "read":
		scopeRights = []string{"status:read", "users:read", "library:read", "requests:read_own", "connections:read"}
	case "write":
		scopeRights = []string{"status:read", "users:read", "library:read", "library:manage", "requests:read_own", "requests:write_own", "connections:read"}
	case "indexer-admin":
		scopeRights = []string{"status:read", "users:read", "library:read", "providers:manage"}
	case "admin":
		scopeRights = allNativeRights()
	}
	var out []string
	for _, right := range roleRights {
		if slices.Contains(scopeRights, right) {
			out = append(out, right)
		}
	}
	return out
}

func allNativeRights() []string {
	return []string{
		"status:read", "users:read", "library:read", "library:manage",
		"providers:manage", "requests:read_own", "requests:write_own",
		"requests:approve", "accounts:manage", "identity:manage",
		"keys:manage", "system:recover", "connections:read", "connections:write",
	}
}

// Authority is the current compatibility authority of one request:
// the canonical user, its current role, the key scope, their native
// intersection, and the transport and exact route that admitted it.
// It carries the stored verifier hash only, never a raw token.
type Authority struct {
	KeyID              int64
	UserID             int64
	Username           string
	Role               string
	Scope              string
	Rights             []string
	Transport          string
	Verifier           string
	CredentialRevision int64
	UserRevision       int64
	InstallationID     string
	RestoreEpoch       int64
	PermissionRevision int64
	IdentityRevision   int64
}

// HasRequired reports whether the current intersection holds the
// native right a compatibility required-right maps to.
func (a Authority) HasRequired(required string) bool {
	right, known := NativeRight(required)
	if required == "" {
		return true
	}
	return known && slices.Contains(a.Rights, right)
}

// NativeRight maps a manifest required-right to the native right
// whose presence proves it under the current intersection.
func NativeRight(required string) (string, bool) {
	switch required {
	case "read":
		return "library:read", true
	case "write":
		return "library:manage", true
	case "indexer-admin":
		return "providers:manage", true
	case "admin":
		return "keys:manage", true
	case "":
		return "", true
	}
	return "", false
}

type authorityKey struct{}

// WithAuthority returns ctx carrying a.
func WithAuthority(ctx context.Context, a Authority) context.Context {
	return context.WithValue(ctx, authorityKey{}, a)
}

// AuthorityFrom returns the compatibility authority the guard
// attached to ctx.
func AuthorityFrom(ctx context.Context) (Authority, bool) {
	a, ok := ctx.Value(authorityKey{}).(Authority)
	return a, ok
}

// IssueCompatKey mints one random 32-hex compatibility key for the
// user named by its folded username_key, storing only the SHA-256
// verifier. The raw key is returned once, to the caller only.
func IssueCompatKey(ctx context.Context, q *db.Queries, usernameKey, scope string, now time.Time) (int64, string, error) {
	switch scope {
	case "read", "write", "indexer-admin", "admin":
	default:
		return 0, "", ErrCompatKeyInput
	}
	user, err := q.CompatKeyUser(ctx, usernameKey)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user.Disabled != 0) {
		return 0, "", ErrCompatKeyInput
	}
	if err != nil {
		return 0, "", err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return 0, "", err
	}
	raw := hex.EncodeToString(random[:])
	id, err := q.CreateCompatKey(ctx, db.CreateCompatKeyParams{
		KeySha256: verifierHex(raw), UserID: user.ID, Scope: scope, CreatedAt: now.UTC().Unix(),
	})
	if err != nil {
		return 0, "", err
	}
	return id, raw, nil
}

// VerifyCompatKey authenticates one explicit raw key at request
// time: format, hash lookup, constant-time verifier comparison, and
// the current user row (disabled, role) and revocation state.
func VerifyCompatKey(ctx context.Context, q *db.Queries, raw, transport string) (Authority, error) {
	if !ValidCompatKeyFormat(raw) {
		return Authority{}, ErrCompatKeyInvalid
	}
	v := sha256.Sum256([]byte(raw))
	row, err := q.ReadCompatKeyForAuth(ctx, hex.EncodeToString(v[:]))
	if errors.Is(err, sql.ErrNoRows) {
		return Authority{}, ErrCompatKeyInvalid
	}
	if err != nil {
		return Authority{}, err
	}
	want, err := hex.DecodeString(row.KeySha256)
	if err != nil || subtle.ConstantTimeCompare(v[:], want) != 1 || row.RevokedAt.Valid || row.Disabled != 0 {
		return Authority{}, ErrCompatKeyInvalid
	}
	return authorityOf(row, transport), nil
}

// RecheckCompatAuthority re-reads a previously verified authority's
// key and user rows: a revoke, disable or role change since the
// guard verified it narrows or ends the authority before any effect.
func RecheckCompatAuthority(ctx context.Context, q *db.Queries, a Authority) (Authority, error) {
	row, err := q.ReadCompatKeyForAuth(ctx, a.Verifier)
	if errors.Is(err, sql.ErrNoRows) {
		return Authority{}, ErrCompatKeyInvalid
	}
	if err != nil {
		return Authority{}, err
	}
	if row.ID != a.KeyID || row.UserID != a.UserID || row.RevokedAt.Valid || row.Disabled != 0 {
		return Authority{}, ErrCompatKeyInvalid
	}
	return authorityOf(row, a.Transport), nil
}

func authorityOf(row db.ReadCompatKeyForAuthRow, transport string) Authority {
	return Authority{
		KeyID: row.ID, UserID: row.UserID, Username: row.Username, Role: row.Role,
		Scope: row.Scope, Rights: intersectRights(row.Role, row.Scope),
		Transport: transport, Verifier: row.KeySha256,
		CredentialRevision: row.CredentialRevision, UserRevision: row.UserRevision,
		InstallationID: row.InstallID, RestoreEpoch: row.RestoreEpoch,
		PermissionRevision: row.PermissionRevision, IdentityRevision: row.IdentityConfigRevision,
	}
}

// RevokeCompatKey revokes the key whose raw value is presented.
func RevokeCompatKey(ctx context.Context, q *db.Queries, raw string, now time.Time) (bool, error) {
	if !ValidCompatKeyFormat(raw) {
		return false, ErrCompatKeyInvalid
	}
	n, err := q.RevokeCompatKey(ctx, db.RevokeCompatKeyParams{
		RevokedAt: sql.NullInt64{Int64: now.UTC().Unix(), Valid: true}, KeySha256: verifierHex(raw),
	})
	return n == 1, err
}

// RevokeCompatKeyByID revokes one issued key by its administration id.
func RevokeCompatKeyByID(ctx context.Context, q *db.Queries, id int64, now time.Time) (bool, error) {
	n, err := q.RevokeCompatKeyByID(ctx, db.RevokeCompatKeyByIDParams{
		RevokedAt: sql.NullInt64{Int64: now.UTC().Unix(), Valid: true}, ID: id,
	})
	return n == 1, err
}

// ResolveRequest resolves exact records for a request method; a HEAD
// resolves the GET records ServeMux dispatches it to.
func (s *Service) ResolveRequest(method, path string) []Record {
	if method == http.MethodHead {
		return s.Resolve(http.MethodGet, path)
	}
	return s.Resolve(method, path)
}

// Effectful reports whether the resolved route is effectful: an
// unsafe method, or any resolved record whose nominal verb is safe
// but whose operation changes state. Cookie-only authority never
// suffices for an effectful route.
func (s *Service) Effectful(method, path string) bool {
	if method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions {
		return true
	}
	for _, rec := range s.ResolveRequest(method, path) {
		if rec.Effectful {
			return true
		}
	}
	return false
}

// Authorized reports whether rights (a current intersection) hold
// every resolved record's required right.
func Authorized(rights []string, records []Record) bool {
	for _, rec := range records {
		right, known := NativeRight(rec.RequiredRight)
		if rec.RequiredRight != "" && (!known || !slices.Contains(rights, right)) {
			return false
		}
	}
	return true
}
