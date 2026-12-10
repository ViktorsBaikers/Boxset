package metadata

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ViktorsBaikers/Boxset/internal/secret"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// The TVDB project-key channel (H11). The linked release key and the dedicated
// development environment key select one channel at composition; the channel
// names the input's origin, never an entitlement or an authentication. The
// subscriber PIN is a second, encrypted credential: it is write-only, stored
// under its own secret purpose beside the TMDB key, and never substitutes for
// the project key.
const (
	// PurposeTVDBPIN is the secret purpose of the stored subscriber PIN.
	PurposeTVDBPIN = "metadata.tvdb.pin"

	TVDBChannelRelease     = "release"
	TVDBChannelDevelopment = "development"
	TVDBChannelUnavailable = "unavailable"

	TVDBAccessReady        = "ready"
	TVDBAccessAuthRequired = "auth_required"
	TVDBAccessUnavailable  = "unavailable"
)

var (
	// ErrTVDBProjectKeyMissing: a subscriber PIN was offered without any
	// configured project key. A PIN alone never authenticates.
	ErrTVDBProjectKeyMissing = errors.New("metadata: tvdb_project_key_missing")
	// ErrTVDBPINInvalid: the PIN is outside its admitted byte bound.
	ErrTVDBPINInvalid = errors.New("metadata: tvdb_pin_invalid")
	// ErrTVDBRevisionConflict: the caller's expected PIN revision is not the
	// stored secret version inside the write transaction.
	ErrTVDBRevisionConflict = errors.New("metadata: tvdb_revision_conflict")
)

// TVDBAccess is the safe TVDB settings view: booleans and the channel word
// only. No credential byte, mask or verifier ever rides in it.
type TVDBAccess struct {
	Revision             int64
	Mode                 string
	ProjectKeyConfigured bool
	PINConfigured        bool
	Channel              string
	AccessState          string
}

// TVDBAccess reports the configured channel and PIN state without opening the
// PIN. An unreadable stored PIN counts as configured and refuses use, exactly
// like the TMDB key: it is never replaced by a fallback.
func (c *Client) TVDBAccess(ctx context.Context) (TVDBAccess, error) {
	version, configured, err := c.tvdbPINRow(ctx)
	if err != nil {
		return TVDBAccess{}, err
	}
	channel := c.tvdbChannel
	if channel == "" {
		channel = TVDBChannelUnavailable
	}
	access := TVDBAccess{
		Revision:             version,
		Mode:                 "project",
		ProjectKeyConfigured: c.tvdbKey != "",
		PINConfigured:        configured,
		Channel:              channel,
		AccessState:          TVDBAccessUnavailable,
	}
	if configured {
		access.Mode = "subscriber"
	}
	switch {
	case c.tvdbKey != "":
		access.AccessState = TVDBAccessReady
	case configured:
		access.AccessState = TVDBAccessAuthRequired
	}
	return access, nil
}

// SaveTVDBPIN stores one subscriber PIN encrypted under its own purpose. It
// refuses without a configured project key: PIN-only is never a success. The
// PIN is validated by length only here; provider authentication happens at
// use, through the one outbound client, never by storing it.
func (c *Client) SaveTVDBPIN(ctx context.Context, pin string, expectedRevision int64) (TVDBAccess, error) {
	if c.tvdbKey == "" {
		return TVDBAccess{}, ErrTVDBProjectKeyMissing
	}
	if len(pin) < 1 || len(pin) > 512 {
		return TVDBAccess{}, ErrTVDBPINInvalid
	}
	var status TVDBAccess
	err := c.db.Write(ctx, func(tx *sql.Tx) error {
		if c.authorize != nil {
			if err := c.authorize(ctx, tx); err != nil {
				return err
			}
		}
		q := storedb.New(tx)
		var id, version int64
		var haveID, haveVersion int64
		err := tx.QueryRowContext(ctx, `SELECT id, version FROM secret
			WHERE purpose = ? AND is_current = 1`, PurposeTVDBPIN).Scan(&haveID, &haveVersion)
		currentVersion := haveVersion
		if errors.Is(err, sql.ErrNoRows) {
			currentVersion = 0
		}
		if err == nil || errors.Is(err, sql.ErrNoRows) {
			if currentVersion != expectedRevision {
				return ErrTVDBRevisionConflict
			}
		}
		switch {
		case err == nil:
			id, version = haveID, haveVersion+1
			if err := q.RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: haveID, Version: haveVersion}); err != nil {
				return err
			}
		case errors.Is(err, sql.ErrNoRows):
			version = 1
			id, err = secret.NextID(ctx, tx)
			if err != nil {
				return err
			}
		default:
			return err
		}
		keyID, haveCurrent, err := currentKeyID(ctx, tx)
		if err != nil {
			return err
		}
		if !haveCurrent {
			minted, _, err := c.secrets.MintKey()
			if err != nil {
				return err
			}
			keyID = minted
			if err := q.SetInstallationKey(ctx, keyID); err != nil {
				return err
			}
		}
		keyBytes, err := c.secrets.ReadKey(keyID)
		if err != nil {
			return ErrKeyUnreadable
		}
		nonce, ciphertext, err := secret.Seal(keyBytes, id, version, PurposeTVDBPIN, []byte(pin))
		if err != nil {
			return err
		}
		if err := q.InsertSecretVersion(ctx, storedb.InsertSecretVersionParams{
			ID: id, Version: version, Purpose: PurposeTVDBPIN, KeyID: keyID,
			Nonce: nonce, Ciphertext: ciphertext, IsCurrent: 1, UpdatedAt: c.now().Unix(),
		}); err != nil {
			return err
		}
		status = TVDBAccess{Revision: version, Mode: "subscriber", ProjectKeyConfigured: true,
			PINConfigured: true, Channel: c.tvdbChannel, AccessState: TVDBAccessReady}
		return nil
	})
	if err != nil {
		return TVDBAccess{}, err
	}
	return status, nil
}

// ClearTVDBPIN retires the stored subscriber PIN. The archived ciphertext
// stays, as every retired secret version does; no current row remains.
func (c *Client) ClearTVDBPIN(ctx context.Context, expectedRevision int64) (TVDBAccess, error) {
	err := c.db.Write(ctx, func(tx *sql.Tx) error {
		if c.authorize != nil {
			if err := c.authorize(ctx, tx); err != nil {
				return err
			}
		}
		var id, version int64
		err := tx.QueryRowContext(ctx, `SELECT id, version FROM secret
			WHERE purpose = ? AND is_current = 1`, PurposeTVDBPIN).Scan(&id, &version)
		if errors.Is(err, sql.ErrNoRows) {
			if expectedRevision != 0 {
				return ErrTVDBRevisionConflict
			}
			return nil
		}
		if err != nil {
			return err
		}
		if version != expectedRevision {
			return ErrTVDBRevisionConflict
		}
		if err != nil {
			return err
		}
		return storedb.New(tx).RetireSecretVersion(ctx, storedb.RetireSecretVersionParams{ID: id, Version: version})
	})
	if err != nil {
		return TVDBAccess{}, err
	}
	return c.TVDBAccess(ctx)
}

func (c *Client) tvdbPINRow(ctx context.Context) (version int64, configured bool, err error) {
	err = c.db.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT version FROM secret
			WHERE purpose = ? AND is_current = 1`, PurposeTVDBPIN).Scan(&version)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return version, err == nil, err
}
