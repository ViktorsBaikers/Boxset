package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// compatRecords resolves the exact compatibility records for this
// request, or none when the path/method is not a recorded
// compatibility route. HEAD resolves its GET records.
func (s *Server) compatRecords(r *http.Request) []compat.Record {
	if s.compat == nil {
		return nil
	}
	return s.compat.ResolveRequest(r.Method, r.URL.Path)
}

// authenticateCompat is the guard's compatibility authenticator,
// entered only for an exact resolved compatibility route/method.
// Resolution precedes every transport: an explicit credential is
// verified as a compatibility key (never a native bxk_ key, which
// carries no compatibility persona), an invalid or conflicting
// explicit credential is terminal with no cookie fallback, and a
// cookie-only request is admitted only to non-effectful routes
// under its current role rights. The direct-peer bypass grants no
// compatibility persona.
func (s *Server) authenticateCompat(w http.ResponseWriter, r *http.Request, b *Backend, records []compat.Record) (auth.Principal, *http.Request, auth.CredentialRef, bool) {
	var p auth.Principal
	var ref auth.CredentialRef
	explicit := compat.ExtractExplicit(r)
	if explicit.Conflict {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "compat_credential_conflict"), nil)
		return p, r, ref, false
	}
	if explicit.Present {
		if b.DB == nil {
			api.WriteProblem(w, api.NewProblem(500, "internal_error"), nil)
			return p, r, ref, false
		}
		var authority compat.Authority
		err := b.DB.Read(r.Context(), func(tx *sql.Tx) error {
			var err error
			authority, err = compat.VerifyCompatKey(r.Context(), storedb.New(tx), explicit.Token, explicit.Transport)
			return err
		})
		if err != nil {
			if lookupExpired(w, r) {
				return p, r, ref, false
			}
			status, reason := 500, "internal_error"
			if errors.Is(err, compat.ErrCompatKeyInvalid) {
				status, reason = http.StatusUnauthorized, "credential_invalid"
			}
			api.WriteProblem(w, api.NewProblem(status, reason), nil)
			return p, r, ref, false
		}
		if !compat.Authorized(authority.Rights, records) {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "forbidden"), nil)
			return p, r, ref, false
		}
		identity := auth.Session{
			ID: authority.KeyID,
			User: auth.User{
				ID: authority.UserID, Username: authority.Username, Role: authority.Role,
				Revision: authority.UserRevision,
			},
			Rights: authority.Rights, Credential: "compat_key",
			RestoreEpoch: authority.RestoreEpoch, InstallationID: authority.InstallationID,
			CredentialRevision: authority.CredentialRevision, UserRevision: authority.UserRevision,
			PermissionRevision: authority.PermissionRevision, IdentityConfigRevision: authority.IdentityRevision,
		}
		p, err = auth.SessionPrincipal(identity)
		if err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "credential_invalid"), nil)
			return p, r, ref, false
		}
		ref = auth.KeyRef(identity)
		// The actor is fail-closed for native recheck (a compat_key
		// actor matches no native credential row); compatibility
		// handlers recheck through compat.RecheckCompatAuthority.
		ctx := compat.WithAuthority(r.Context(), authority)
		ctx = auth.WithActor(auth.WithSession(ctx, identity), auth.ActorOf(identity))
		return p, r.WithContext(ctx), ref, true
	}
	if s.compat.Effectful(r.Method, r.URL.Path) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "compat_explicit_key_required"), nil)
		return p, r, ref, false
	}
	token, ok, err := s.presentedCookie(r, b)
	if err != nil {
		if lookupExpired(w, r) {
			return p, r, ref, false
		}
		api.WriteProblem(w, api.NewProblem(500, "internal_error"), nil)
		return p, r, ref, false
	}
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "unauthenticated"), nil)
		return p, r, ref, false
	}
	identity, err := b.Sessions.AuthenticateReadOnly(r.Context(), token)
	if err != nil {
		if lookupExpired(w, r) {
			return p, r, ref, false
		}
		if errors.Is(err, auth.ErrSessionInvalid) {
			api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "credential_invalid"), nil)
		} else {
			api.WriteProblem(w, api.NewProblem(500, "internal_error"), nil)
		}
		return p, r, ref, false
	}
	if !compat.Authorized(identity.Rights, records) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "forbidden"), nil)
		return p, r, ref, false
	}
	identity.CanLogout = true
	var perr error
	p, perr = auth.SessionPrincipal(identity)
	if perr != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "credential_invalid"), nil)
		return p, r, ref, false
	}
	ref = auth.SessionRef(identity)
	ctx := auth.WithActor(auth.WithSession(r.Context(), identity), auth.ActorOf(identity))
	r = r.WithContext(auth.WithCookieSession(ctx, identity))
	return p, r, ref, true
}

// CreateCompatKey is the native key-administration delegate: the
// guard has required keys:manage, and issuance stores only the
// verifier. The raw key leaves in this return value exactly once.
func (s *Server) CreateCompatKey(ctx context.Context, username, scope string) (api.CompatKeyCreated, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return api.CompatKeyCreated{}, errors.New("compat key store unavailable")
	}
	_, key, err := auth.UsernameIdentity(username)
	if err != nil {
		return api.CompatKeyCreated{}, compat.ErrCompatKeyInput
	}
	var created api.CompatKeyCreated
	err = b.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		user, err := q.CompatKeyUser(ctx, key)
		if err != nil {
			return err
		}
		id, raw, err := compat.IssueCompatKey(ctx, q, key, scope, time.Now())
		if err != nil {
			return err
		}
		created = api.CompatKeyCreated{ID: id, Username: user.Username, Scope: scope, Key: raw}
		return nil
	})
	if errors.Is(err, sql.ErrNoRows) {
		return api.CompatKeyCreated{}, compat.ErrCompatKeyInput
	}
	return created, err
}

// RevokeCompatKey is the native key-administration delegate.
func (s *Server) RevokeCompatKey(ctx context.Context, id int64) (bool, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return false, errors.New("compat key store unavailable")
	}
	var revoked bool
	err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		var err error
		revoked, err = compat.RevokeCompatKeyByID(ctx, storedb.New(tx), id, time.Now())
		return err
	})
	return revoked, err
}
