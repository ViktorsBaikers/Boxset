package auth

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// KeyMetadata is one scoped key as an administrator may see it: identity,
// owner, scope, effective rights and lifecycle facts only. It never carries
// the token, its verifier, or any prefix or suffix of either.
type KeyMetadata struct {
	ID           int64
	UserID       int64
	Username     string
	UserRole     string
	UserDisabled bool
	Name         string
	Scope        string
	Rights       []string
	Revision     int64
	CreatedAt    int64
	LastUsedAt   int64
}

// KeyQuery is one bounded metadata page request, keyed by key id.
type KeyQuery struct {
	Limit   int
	AfterID int64
}

var ErrKeyNotFound = errors.New("key_not_found")

const keyMetadataSelect = `SELECT k.id, k.user_id, u.username, u.role, u.disabled,
       k.name, k.scope, k.revision, k.created_at, k.last_used_at
FROM api_key k JOIN user u ON u.id = k.user_id`

func scanKeyMetadata(row interface{ Scan(...any) error }) (KeyMetadata, error) {
	var m KeyMetadata
	var disabled int64
	err := row.Scan(&m.ID, &m.UserID, &m.Username, &m.UserRole, &disabled,
		&m.Name, &m.Scope, &m.Revision, &m.CreatedAt, &m.LastUsedAt)
	if err != nil {
		return KeyMetadata{}, err
	}
	m.UserDisabled = disabled != 0
	if !m.UserDisabled {
		m.Rights = (Policy{}).Rights(m.UserRole, m.Scope)
	}
	return m, nil
}

func validKeyName(name string) bool {
	return utf8.ValidString(name) && len(name) >= 1 && len(name) <= 128 &&
		strings.IndexFunc(name, unicode.IsControl) < 0
}

func validKeyScope(scope string) bool {
	return scope == "read" || scope == "write" || scope == "indexer-admin" || scope == "admin"
}

// ListMetadata lists masked key metadata under the actor's current
// keys:manage authority, rechecked inside the read snapshot.
func (k *Keys) ListMetadata(ctx context.Context, actor Actor, current CurrentAuthority, query KeyQuery) ([]KeyMetadata, error) {
	limit := query.Limit
	if limit < 1 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	var items []KeyMetadata
	err := k.sessions.db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := actor.Recheck(ctx, q, RightKeysManage, k.sessions.now().UTC(), current); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, keyMetadataSelect+` WHERE k.id > ? ORDER BY k.id ASC LIMIT ?`, query.AfterID, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			m, err := scanKeyMetadata(rows)
			if err != nil {
				return err
			}
			items = append(items, m)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	if items == nil {
		items = []KeyMetadata{}
	}
	return items, nil
}

// KeyPatch changes a key's name and/or scope; the owning user is immutable
// and never changes a role. ExpectedRevision is the metadata revision the
// caller read.
type KeyPatch struct {
	ExpectedRevision int64
	Name             *string
	Scope            *string
}

// UpdateMetadata applies one name/scope change under current keys:manage
// authority. The new scope takes effect on the next request because every
// authentication re-reads the stored scope; no role is promoted by a scope.
func (k *Keys) UpdateMetadata(ctx context.Context, actor Actor, id int64, patch KeyPatch, current CurrentAuthority) (KeyMetadata, error) {
	if patch.ExpectedRevision < 1 || (patch.Name == nil && patch.Scope == nil) {
		return KeyMetadata{}, ErrKeyInput
	}
	if patch.Name != nil && !validKeyName(*patch.Name) {
		return KeyMetadata{}, ErrKeyInput
	}
	if patch.Scope != nil && !validKeyScope(*patch.Scope) {
		return KeyMetadata{}, ErrKeyInput
	}
	var out KeyMetadata
	err := k.sessions.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := actor.Recheck(ctx, q, RightKeysManage, k.sessions.now().UTC(), current); err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, keyMetadataSelect+` WHERE k.id = ?`, id)
		cur, err := scanKeyMetadata(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrKeyNotFound
		}
		if err != nil {
			return err
		}
		if cur.Revision != patch.ExpectedRevision {
			return &RevisionConflict{CurrentRevision: cur.Revision}
		}
		name, scope := cur.Name, cur.Scope
		if patch.Name != nil {
			name = *patch.Name
		}
		if patch.Scope != nil {
			scope = *patch.Scope
		}
		res, err := tx.ExecContext(ctx,
			`UPDATE api_key SET name = ?, scope = ?, revision = revision + 1 WHERE id = ? AND revision = ?`,
			name, scope, id, patch.ExpectedRevision)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return &RevisionConflict{CurrentRevision: cur.Revision}
		}
		out = cur
		out.Name, out.Scope = name, scope
		out.Revision++
		if !out.UserDisabled {
			out.Rights = (Policy{}).Rights(out.UserRole, out.Scope)
		}
		return nil
	})
	if err != nil {
		return KeyMetadata{}, err
	}
	return out, nil
}

// KeyRevoke is one authorized revocation: ExpectedRevision is the metadata
// revision the caller read and RequestID is the client's idempotency key.
type KeyRevoke struct {
	ExpectedRevision int64
	RequestID        string
}

// RevokeAuthorized revokes one key under current keys:manage authority.
// The verifier leaves runtime memory only after the delete commits, so a
// key revoked here stops authenticating immediately. A lost token is never
// recoverable from metadata; the remedy is a new terminal issuance.
func (k *Keys) RevokeAuthorized(ctx context.Context, actor Actor, id int64, in KeyRevoke, current CurrentAuthority) (KeyMetadata, error) {
	if in.ExpectedRevision < 1 || !validRequestID(in.RequestID) {
		return KeyMetadata{}, ErrKeyInput
	}
	var verifier string
	var out KeyMetadata
	err := k.sessions.db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		if _, err := actor.Recheck(ctx, q, RightKeysManage, k.sessions.now().UTC(), current); err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, keyMetadataSelect+` WHERE k.id = ?`, id)
		cur, err := scanKeyMetadata(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrKeyNotFound
		}
		if err != nil {
			return err
		}
		if cur.Revision != in.ExpectedRevision {
			return &RevisionConflict{CurrentRevision: cur.Revision}
		}
		out = cur
		var err2 error
		verifier, err2 = q.RevokeAPIKey(ctx, id)
		return err2
	})
	if err != nil {
		return KeyMetadata{}, err
	}
	k.sessions.forget(true, verifier)
	out.Revision++
	out.Rights = nil
	return out, nil
}
