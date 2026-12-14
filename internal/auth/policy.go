package auth

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ErrForbidden: the credential is current but its role intersect its scope no
// longer holds the right the request needs.
var ErrForbidden = errors.New("forbidden")

// Policy intersects the current user's rights with the key's scope and the
// role's ceiling.
type Policy struct{}

func (Policy) Rights(role, scope string) []string {
	return intersect(roleRights(role), scopeRights(scope))
}

func (s Session) Has(right string) bool { return slices.Contains(s.Rights, right) }

// CredentialLocalBypass is the credential kind of the direct-peer grant.
const CredentialLocalBypass = "local_bypass"

// Actor is the authority of one request, made by the server apart from the
// response Session. It carries only what a use-time recheck needs: the stored
// verifier and immutable user id of the credential, the kind of credential, the
// accepted credential revision, the restore epoch and the published bypass
// snapshot the guard accepted. A bypass actor carries no identity at all. No
// value of this type carries a raw token.
type Actor struct {
	verifier   string
	userID     int64
	credential string
	epoch      int64
	expires    time.Time
	revision   int64
	bypassRev  int64
	configHash string
}

// ActorOf is the actor of a validated credential: the session or key that was
// authenticated on this request.
func ActorOf(s Session) Actor {
	return Actor{verifier: s.tokenSHA256, userID: s.User.ID, credential: s.Credential, epoch: s.RestoreEpoch, expires: s.ExpiresAt, revision: s.CredentialRevision}
}

// BypassActor is the actor of the direct-peer grant, which holds no credential.
func BypassActor(epoch int64, cfg BypassConfig) Actor {
	return Actor{credential: CredentialLocalBypass, epoch: epoch, bypassRev: cfg.Revision, configHash: cfg.ValidatedConfigDigest}
}

// Credential is the actor's credential kind: "cookie", "key" or "local_bypass".
func (a Actor) Credential() string { return a.credential }

type actorKey struct{}

// WithActor returns ctx carrying a.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the actor the guard attached to ctx.
func ActorFrom(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(actorKey{}).(Actor)
	return a, ok
}

// Recheck re-reads the actor's authority inside the caller's transaction or
// snapshot, after any competing writer committed: the installation epoch, the
// credential row by verifier, its matching user, the current auth-configuration
// revisions and, for the direct-peer grant, the published configuration
// snapshot. A grant that was withdrawn while the request waited never survives.
// right is the one its calling route authorizes: when the current role
// intersect the stored scope no longer holds that right, the request is
// ErrForbidden. Derived rights are never returned, so another route's requests
// cannot be decided by this route's right.
func (a Actor) Recheck(ctx context.Context, q *storedb.Queries, right string, now time.Time, current CurrentAuthority) (Principal, error) {
	if current == nil {
		return Principal{}, ErrSessionInvalid
	}
	i, err := q.GetInstallation(ctx)
	if err != nil {
		return Principal{}, err
	}
	if i.RestoreEpoch != a.epoch {
		return Principal{}, ErrSessionInvalid
	}
	cfg, err := q.GetCurrentAuthConfiguration(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, ErrSessionInvalid
	}
	if err != nil {
		return Principal{}, err
	}
	var rights []string
	var principal Principal
	switch a.credential {
	case "key":
		row, err := q.ReadAPIKey(ctx, a.verifier)
		if errors.Is(err, sql.ErrNoRows) {
			return Principal{}, ErrSessionInvalid
		}
		if err != nil {
			return Principal{}, err
		}
		if row.UserID != a.userID || row.Disabled != 0 || row.Epoch != row.RestoreEpoch ||
			row.CredentialRevision != a.revision {
			return Principal{}, ErrSessionInvalid
		}
		rights = Policy{}.Rights(row.Role, row.Scope)
		principal = confirmed(&principal, row.InstallID, row.UserID, row.UserRevision, "key", row.Epoch, row.CredentialRevision, cfg, rights)
	case "cookie":
		row, err := q.ReadSession(ctx, a.verifier)
		if errors.Is(err, sql.ErrNoRows) {
			return Principal{}, ErrSessionInvalid
		}
		if err != nil {
			return Principal{}, err
		}
		// The guard's effective expiry already merges the pending sliding
		// extension, so the stored row's older value is not the bound.
		if row.UserID != a.userID || row.Disabled != 0 || row.Epoch != row.RestoreEpoch ||
			row.CredentialRevision != a.revision || !now.Before(a.expires) {
			return Principal{}, ErrSessionInvalid
		}
		rights = roleRights(row.Role)
		principal = confirmed(&principal, row.InstallID, row.UserID, row.UserRevision, "cookie", row.Epoch, row.CredentialRevision, cfg, rights)
	case CredentialLocalBypass:
		published, ok := current.CurrentBypass()
		// The published snapshot, the row the same transaction reads and the
		// revision the guard accepted must be one configuration. A competing
		// writer that commits a narrowed row while the published snapshot stays
		// behind is not the grant this request was authenticated with.
		if !ok ||
			published.Revision != cfg.BypassRevision ||
			published.ValidatedConfigDigest != cfg.ValidatedConfigDigest ||
			a.bypassRev != cfg.BypassRevision ||
			a.configHash != cfg.ValidatedConfigDigest {
			return Principal{}, ErrSessionInvalid
		}
		st, err := readSetup(ctx, q)
		if err != nil {
			return Principal{}, err
		}
		if st.Open {
			return Principal{}, ErrSessionInvalid
		}
		rights = BypassRights()
		principal = confirmed(&principal, i.InstallID, 0, 0, CredentialLocalBypass, i.RestoreEpoch, cfg.BypassRevision, cfg, rights)
	case CredentialForward:
		// The guard validated the peer, headers, binding and a fresh
		// observation for this request; the recheck re-reads the current
		// account so a disable or role change fences the next decision.
		// Streams additionally fence config/binding/observation currency
		// in Revalidate.
		row, err := q.GetUser(ctx, a.userID)
		if errors.Is(err, sql.ErrNoRows) {
			return Principal{}, ErrSessionInvalid
		}
		if err != nil {
			return Principal{}, err
		}
		if row.Disabled != 0 || !now.Before(a.expires) {
			return Principal{}, ErrSessionInvalid
		}
		rights = roleRights(row.Role)
		principal = confirmed(&principal, i.InstallID, row.ID, row.Revision, CredentialForward, i.RestoreEpoch, a.revision, cfg, rights)
	default:
		return Principal{}, ErrSessionInvalid
	}
	if right != "" && !slices.Contains(rights, right) {
		return Principal{}, ErrForbidden
	}
	return principal, nil
}

// SessionPrincipal mints the confirmed principal of an already authenticated
// session without a second store read. The write path still runs Actor.Recheck
// in its own transaction, so use-time authority is not weakened by this mint.
func SessionPrincipal(s Session) (Principal, error) { return sessionPrincipal(s) }

// sessionPrincipal mints the confirmed principal of an already authenticated
// session in a composition without a store (test fixtures and early guard
// proofs). Production always passes the store and runs Recheck.
func sessionPrincipal(s Session) (Principal, error) {
	if s.InstallationID == "" || s.Credential == "" || s.PermissionRevision <= 0 || s.IdentityConfigRevision <= 0 {
		return Principal{}, ErrSessionInvalid
	}
	var p Principal
	cfg := storedb.AuthCurrentConfig{PermissionRevision: s.PermissionRevision, IdentityConfigRevision: s.IdentityConfigRevision, BypassRevision: s.CredentialRevision}
	return confirmed(&p, s.InstallationID, s.User.ID, s.UserRevision, s.Credential, s.RestoreEpoch, s.CredentialRevision, cfg, s.Rights), nil
}

func confirmed(p *Principal, installation string, userID, userRevision int64, credential string, epoch int64, credentialRevision int64, cfg storedb.AuthCurrentConfig, rights []string) Principal {
	p.installation = installation
	p.userID = userID
	p.userRevision = userRevision
	p.credential = credential
	p.confirmed = true
	p.Rights = slices.Clone(rights)
	p.exact = exactAuthority(installation, userID, userRevision, credential, epoch, credentialRevision, cfg, rights)
	return *p
}

func roleRights(role string) []string {
	switch role {
	case RoleAdmin:
		return allRights()
	case RoleMember:
		return []string{RightStatusRead, RightLibraryRead, RightRequestsReadOwn, RightRequestsWriteOwn}
	case RoleViewer:
		return []string{RightStatusRead, RightLibraryRead}
	}
	return nil
}

func scopeRights(scope string) []string {
	switch scope {
	case "read":
		return []string{RightStatusRead, RightUsersRead, RightLibraryRead, RightRequestsReadOwn, RightConnectionsRead}
	case "write":
		return []string{RightStatusRead, RightUsersRead, RightLibraryRead, RightLibraryManage, RightRequestsReadOwn, RightRequestsWriteOwn, RightConnectionsRead}
	case "indexer-admin":
		return []string{RightStatusRead, RightUsersRead, RightLibraryRead, RightProvidersManage}
	case "admin":
		return allRights()
	}
	return nil
}

// BypassRights is the one direct-peer grant set: the installation's own library
// and profiles are part of the eligible local profile, and no route adds to it.
func BypassRights() []string {
	return []string{RightStatusRead, RightUsersRead, RightLibraryRead, RightLibraryManage, RightAccountsManage}
}

func allRights() []string {
	return []string{
		RightStatusRead, RightUsersRead, RightLibraryRead, RightLibraryManage,
		RightProvidersManage, RightRequestsReadOwn, RightRequestsWriteOwn,
		RightRequestsApprove, RightAccountsManage, RightIdentityManage,
		RightKeysManage, RightSystemRecover, RightConnectionsRead, RightConnectionsWrite,
	}
}

func intersect(a, b []string) []string {
	var out []string
	for _, right := range a {
		if slices.Contains(b, right) {
			out = append(out, right)
		}
	}
	return out
}

// Key returns the current exact permission key carried by this confirmed
// principal. It is empty for setup and rights-only principals.
func (p Principal) Key() string { return p.exact.PermissionKey }

// ExactAuthority returns the protected confirmation projection. It grants
// nothing and is empty for setup and rights-only principals.
func (p Principal) ExactAuthority() ExactAuthority { return p.exact }
