package auth

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ReconcileRestore applies the current installation's authority to the restored
// file in one Write before access resumes. The current authority is the pinned
// pre-replacement copy, never the snapshot: an account the installation disabled
// or demoted, and a setup it consumed, stay that way, while an account created
// after the snapshot is kept.
//
// Every current row is written back by id with its current name, verifier, role
// and disabled flag; a restored id the current installation does not know is
// disabled; the consumed setup side wins; each touched row's revision and the
// users collection revision advance above both sides; and the installation's
// restore epoch becomes the journal's, so no session or key from before the
// restore authenticates again.
func ReconcileRestore(ctx context.Context, db *store.DB, current install.Authority, r install.Recovery) error {
	restored, err := readAuthority(ctx, db)
	if err != nil {
		return err
	}
	if current.InstallID == "" || current.InstallID != restored.InstallID {
		return fmt.Errorf("%w: the pinned copy and the restored file are not one installation", install.ErrInstallationMismatch)
	}
	// A snapshot's grant is never authority on its own: a restored file that holds
	// accounts or a consumed setup the pinned copy does not know is refused before
	// the write.
	if restored.HasAuthority() && !current.HasAuthority() {
		return fmt.Errorf("%w: the restored file holds access state the pinned copy does not", install.ErrAuthorizationStateUnavailable)
	}
	// A restored file that carries an identity section the pinned copy
	// cannot describe refuses too: missing capable state is never read as
	// an empty default that would resurrect snapshot bindings.
	if restored.IdentityCapable && !current.IdentityCapable {
		return fmt.Errorf("%w: the restored file holds identity state the pinned copy does not", install.ErrAuthorizationStateUnavailable)
	}
	return db.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		installation, err := q.GetInstallation(ctx)
		if err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
		if installation.InstallID != current.InstallID {
			return fmt.Errorf("%w: the restored file changed installation under the reconciliation", install.ErrInstallationMismatch)
		}
		inFile, err := q.ListUserAuthority(ctx)
		if err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
		restoredRevision := make(map[int64]int64, len(inFile))
		for _, row := range inFile {
			restoredRevision[row.ID] = row.Revision
		}
		// Every current row is written back by id, so an account the snapshot
		// lacked is re-created and one it had keeps the current name, verifier,
		// role and disabled flag. Usernames are immutable per id, so the upsert
		// cannot collide.
		known := make(map[int64]bool, len(current.Users))
		for _, keep := range current.Users {
			known[keep.ID] = true
			if err := q.UpsertRestoredUser(ctx, storedb.UpsertRestoredUserParams{
				ID:          keep.ID,
				Username:    keep.Username,
				UsernameKey: keep.UsernameKey,
				PasswordPhc: keep.PasswordPHC,
				Role:        keep.Role,
				Disabled:    keep.Disabled,
				Revision:    max(keep.Revision, restoredRevision[keep.ID]) + 1,
				CreatedAt:   keep.CreatedAt,
			}); err != nil {
				return fmt.Errorf("auth: restore reconcile: %w", err)
			}
		}
		// A restored id the current installation does not know loses its access.
		for _, row := range inFile {
			if known[row.ID] {
				continue
			}
			if err := q.DisableRestoredUser(ctx, storedb.DisableRestoredUserParams{
				Revision: max(row.Revision, 1) + 1,
				ID:       row.ID,
			}); err != nil {
				return fmt.Errorf("auth: restore reconcile: %w", err)
			}
		}
		if err := reconcileSetup(ctx, q, current.Setup, restored); err != nil {
			return err
		}
		if err := reconcileIdentity(ctx, tx, current, restored); err != nil {
			return err
		}
		// The users trigger advances this on every row write; setting it last
		// keeps one final value above both sides and every trigger's bump.
		revision, err := q.UsersCollectionRevision(ctx)
		if err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
		if err := q.SetCollectionRevision(ctx, storedb.SetCollectionRevisionParams{
			Name:     "users",
			Revision: max(revision, restored.CollectionRevision, 1) + 1,
		}); err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
		if err := q.SetRestoreEpoch(ctx, r.Epoch); err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
		return nil
	})
}

// reconcileSetup keeps the consumed side of the one-time first-admin credential.
// Setup never reopens: a consumed current verifier replaces an open restored one,
// and a consumed restored row stays when the current installation never consumed
// it.
func reconcileSetup(ctx context.Context, q *storedb.Queries, current *install.AuthoritySetup, restored restoreAuthority) error {
	if current == nil || current.ConsumedAt == 0 {
		return nil
	}
	if restored.Setup != nil && restored.Setup.ConsumedAt == current.ConsumedAt && restored.Setup.TokenSHA256 == current.TokenSHA256 {
		return nil
	}
	if err := q.UpsertSetup(ctx, storedb.UpsertSetupParams{
		TokenSha256: current.TokenSHA256,
		ConsumedAt:  sql.NullInt64{Int64: current.ConsumedAt, Valid: true},
	}); err != nil {
		return fmt.Errorf("auth: restore reconcile: %w", err)
	}
	return nil
}

// restoreAuthority is the access state one database file holds, as the
// reconciliation reads it.
type restoreAuthority struct {
	InstallID          string
	Epoch              int64
	Users              []storedb.User
	Setup              *install.AuthoritySetup
	CollectionRevision int64
	Bindings           []install.AuthorityBinding
	Providers          []install.AuthorityProvider
	IdentityCapable    bool
}

// HasAuthority reports whether the file already holds accounts, a consumed
// setup credential, or identity rows.
func (a restoreAuthority) HasAuthority() bool {
	return len(a.Users) > 0 || (a.Setup != nil && a.Setup.ConsumedAt > 0) || len(a.Bindings) > 0 || len(a.Providers) > 0
}

// reconcileIdentity writes the pinned copy's binding and provider fencing
// state back over the restored file in the same writer: every pinned
// binding is upserted at a revision above both sides, restored-only
// bindings and providers are disabled, and pinned providers present in the
// file take the pinned enablement, revision and group-map revision. An
// unlink or disable committed after the snapshot therefore cannot be
// resurrected by it. A pinned binding whose provider row the snapshot
// predates fails the foreign key and refuses the whole restore closed.
func reconcileIdentity(ctx context.Context, tx *sql.Tx, current install.Authority, restored restoreAuthority) error {
	if !current.IdentityCapable && !restored.IdentityCapable {
		return nil
	}
	restoredProviderRevision := make(map[int64]int64, len(restored.Providers))
	for _, row := range restored.Providers {
		restoredProviderRevision[row.ID] = row.Revision
	}
	knownProviders := make(map[int64]bool, len(current.Providers))
	for _, keep := range current.Providers {
		knownProviders[keep.ID] = true
		if _, err := tx.ExecContext(ctx, `UPDATE identity_provider SET enabled = ?, revision = ?, group_map_revision = ? WHERE id = ?`,
			keep.Enabled, max(keep.Revision, restoredProviderRevision[keep.ID])+1, keep.GroupMapRevision, keep.ID); err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
	}
	for _, row := range restored.Providers {
		if knownProviders[row.ID] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE identity_provider SET enabled = 0, revision = ? WHERE id = ?`, row.Revision+1, row.ID); err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
	}
	restoredBindingRevision := make(map[int64]int64, len(restored.Bindings))
	for _, row := range restored.Bindings {
		restoredBindingRevision[row.ID] = row.Revision
	}
	knownBindings := make(map[int64]bool, len(current.Bindings))
	for _, keep := range current.Bindings {
		knownBindings[keep.ID] = true
		revision := max(keep.Revision, restoredBindingRevision[keep.ID]) + 1
		if _, err := tx.ExecContext(ctx, `INSERT INTO identity_binding (id, revision, user_id, source_kind, provider_id, provider_config_revision, forward_config_id, forward_config_revision, issuer, subject, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET revision = excluded.revision, user_id = excluded.user_id, source_kind = excluded.source_kind,
			provider_id = excluded.provider_id, provider_config_revision = excluded.provider_config_revision,
			forward_config_id = excluded.forward_config_id, forward_config_revision = excluded.forward_config_revision,
			issuer = excluded.issuer, subject = excluded.subject, enabled = excluded.enabled, created_at = excluded.created_at`,
			keep.ID, revision, keep.UserID, keep.SourceKind, keep.ProviderID, keep.ProviderConfigRevision,
			keep.ForwardConfigID, keep.ForwardConfigRevision, keep.Issuer, keep.Subject, keep.Enabled, keep.CreatedAt); err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
	}
	for _, row := range restored.Bindings {
		if knownBindings[row.ID] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE identity_binding SET enabled = 0, revision = ? WHERE id = ?`, row.Revision+1, row.ID); err != nil {
			return fmt.Errorf("auth: restore reconcile: %w", err)
		}
	}
	return nil
}

// readAuthority reads the identity and access rows of the open store.
func readAuthority(ctx context.Context, db *store.DB) (a restoreAuthority, err error) {
	err = db.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		installation, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		a.InstallID, a.Epoch = installation.InstallID, installation.RestoreEpoch
		if a.Users, err = q.ListUserAuthority(ctx); err != nil {
			return err
		}
		if a.CollectionRevision, err = q.UsersCollectionRevision(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		row, err := q.GetSetup(ctx)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return err
		default:
			setup := &install.AuthoritySetup{TokenSHA256: row.TokenSha256}
			if row.ConsumedAt.Valid {
				setup.ConsumedAt = row.ConsumedAt.Int64
			}
			a.Setup = setup
		}
		var identityTables int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name IN ('identity_binding', 'identity_provider')").Scan(&identityTables); err != nil {
			return err
		}
		switch identityTables {
		case 0:
		case 2:
			a.IdentityCapable = true
			brows, err := tx.QueryContext(ctx, "SELECT id, revision, user_id, source_kind, provider_id, provider_config_revision, forward_config_id, forward_config_revision, issuer, subject, enabled, created_at FROM identity_binding ORDER BY id")
			if err != nil {
				return err
			}
			for brows.Next() {
				var b install.AuthorityBinding
				if err := brows.Scan(&b.ID, &b.Revision, &b.UserID, &b.SourceKind, &b.ProviderID, &b.ProviderConfigRevision, &b.ForwardConfigID, &b.ForwardConfigRevision, &b.Issuer, &b.Subject, &b.Enabled, &b.CreatedAt); err != nil {
					_ = brows.Close()
					return err
				}
				a.Bindings = append(a.Bindings, b)
			}
			if err := brows.Err(); err != nil {
				_ = brows.Close()
				return err
			}
			if err := brows.Close(); err != nil {
				return err
			}
			prows, err := tx.QueryContext(ctx, "SELECT id, revision, enabled, issuer, group_map_revision FROM identity_provider ORDER BY id")
			if err != nil {
				return err
			}
			for prows.Next() {
				var p install.AuthorityProvider
				if err := prows.Scan(&p.ID, &p.Revision, &p.Enabled, &p.Issuer, &p.GroupMapRevision); err != nil {
					_ = prows.Close()
					return err
				}
				a.Providers = append(a.Providers, p)
			}
			if err := prows.Err(); err != nil {
				_ = prows.Close()
				return err
			}
			if err := prows.Close(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("%w: the restored file identity section is incomplete", install.ErrAuthorizationStateUnavailable)
		}
		return nil
	})
	if err != nil {
		return a, fmt.Errorf("auth: restore reconcile: %w", err)
	}
	return a, nil
}
