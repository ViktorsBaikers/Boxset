package store

import (
	"database/sql"
	"errors"
	"github.com/ViktorsBaikers/Boxset/internal/compat"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
	"path/filepath"
	"testing"
)

// TestCompatSchemaMigration proves migration 00047 (the next free
// ordinal; 00012 is the landed profile migration) applies on a fresh
// store, reopens with nothing pending, refuses junk rows at its
// closed arms, and leaves the compat contract tables in place. The
// later 00048 request-cancel and 00049 symptom migrations apply after
// household module state, then 00053 identity, then 00054 correction rekey.
func TestCompatSchemaMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	tables := []string{"compat_id", "compat_key", "compat_operation", "compat_import_file", "compat_indexer", "compat_config_scope", "compat_extract", "compat_indexer_membership"}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, table := range tables {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_schema WHERE type = 'table' AND name = ?`, table).Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				t.Fatalf("compat table %s missing", table)
			}
		}
		var version int64
		if err := tx.QueryRowContext(ctx, `SELECT max(version_id) FROM goose_db_version WHERE is_applied = 1`).Scan(&version); err != nil {
			return err
		}
		if version != 54 {
			t.Errorf("latest applied migration = %d, want 54", version)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Closed arms refuse junk before any later slice writes rows.
	junk := []string{
		`INSERT INTO compat_id (kind, canonical_id, wire_id, created_at) VALUES ('bogus', 1, 1, 1)`,
		`INSERT INTO compat_id (kind, canonical_id, wire_id, created_at) VALUES ('title', 0, 1, 1)`,
		`INSERT INTO compat_key (id, key_sha256, user_id, scope, revision, created_at) VALUES (1, 'xyz', 1, 'bogus', 1, 1)`,
		`INSERT INTO compat_operation (id, scope_key, operation_key, payload_hash, state, created_at, updated_at) VALUES (1, 's', 'k', 'xyz', 'bogus', 1, 1)`,
		`INSERT INTO compat_import_file (id, operation_id, ordinal, path, state) VALUES (1, 99, 0, '/x', 'bogus')`,
		`INSERT INTO compat_extract (id, operation_id, extractor, readiness, updated_at) VALUES (1, 99, 'x', 'bogus', 1)`,
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range junk {
			if _, err := tx.ExecContext(ctx, stmt); err == nil {
				return errors.New("junk compat row accepted: " + stmt)
			}
		}
		// A wire ID is minted once per canonical identity; a second
		// mapping for the same identity refuses.
		if _, err := tx.ExecContext(ctx, `INSERT INTO compat_id (kind, canonical_id, wire_id, created_at) VALUES ('title', 7, 1, 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO compat_id (kind, canonical_id, wire_id, created_at) VALUES ('title', 7, 2, 1)`); err == nil {
			return errors.New("duplicate wire ID for one canonical identity accepted")
		}
		// The allocator mints once and reuses: same identity, same ID.
		q := storedb.New(tx)
		first, err := compat.AllocateWireID(ctx, q, "title", 7)
		if err != nil {
			return err
		}
		second, err := compat.AllocateWireID(ctx, q, "title", 7)
		if err != nil {
			return err
		}
		if first != 1 || second != 1 {
			return errors.New("wire ID allocator did not reuse the stable mapping")
		}
		other, err := compat.AllocateWireID(ctx, q, "file", 7)
		if err != nil {
			return err
		}
		if other == first {
			return errors.New("wire ID shared across kinds")
		}
		if _, err := compat.AllocateWireID(ctx, q, "bogus", 7); err == nil {
			return errors.New("unknown wire kind allocated")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// Reopen: forward-only, nothing pending, tables preserved.
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM compat_id WHERE kind = 'title' AND canonical_id = 7 AND wire_id = 1`).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return errors.New("compat_id row lost across reopen")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestIdentitySchemaMigration proves 00053 applies and reopens: the
// OIDC provider/binding/observation/federated-session chain inserts,
// closed arms refuse junk, and identity operation receipts require a
// keyed digest.
func TestIdentitySchemaMigration(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	digest := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO "user" (id, username, username_key, password_phc, role, created_at) VALUES (1, 'ada', 'ada', 'phc', 'member', 1)`,
			`INSERT INTO identity_provider (id, revision, enabled, kind, display_name, issuer, client_id, token_auth_style, group_source, group_claim, group_map_revision, provider_artifact_digest, scopes, signing_algorithms, group_mappings) VALUES (1, 1, 1, 'keycloak', 'KC', 'https://idp.example.com', 'boxset', 'none', 'id_token', 'groups', 1, '` + digest + `', '["openid"]', '["RS256"]', '[]')`,
			`INSERT INTO identity_binding (id, revision, user_id, source_kind, provider_id, provider_config_revision, issuer, subject, enabled, created_at) VALUES (1, 1, 1, 'oidc', 1, 1, 'https://idp.example.com', 'sub-1', 1, 1)`,
			`INSERT INTO identity_observation (id, revision, binding_id, binding_revision, source_kind, provider_config_revision, group_map_revision, observed_at, valid_until, groups_digest, mapped_role, state) VALUES (1, 1, 1, 1, 'oidc', 1, 1, 10, 20, '` + digest + `', 'member', 'valid')`,
			`INSERT INTO session (id, token_sha256, user_id, epoch, created_at, expires_at) VALUES (1, '` + digest + `', 1, 1, 10, 20)`,
			`INSERT INTO federated_session (session_id, binding_id, binding_revision, observation_id, provider_config_revision, provenance_version) VALUES (1, 1, 1, 1, 1, 1)`,
			`INSERT INTO household_operation (id, revision, installation_ref, subject_kind, subject_user_id, operation_code, resource_namespace, resource_id, request_id, payload_digest, digest_key_id, state, created_at) VALUES (1, 1, 'install-1', 'user', 1, 'identity_bind', 'identity_binding', 1, 'req-1', '` + digest + `', '` + digest + `', 'completed', 1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		junk := []string{
			`INSERT INTO identity_binding (id, revision, user_id, source_kind, issuer, subject, enabled, created_at) VALUES (2, 1, 1, 'oidc', 'https://idp.example.com', 'sub-2', 1, 1)`,
			`INSERT INTO identity_binding (id, revision, user_id, source_kind, provider_id, provider_config_revision, issuer, subject, enabled, created_at) VALUES (3, 1, 1, 'oidc', 1, 1, 'https://idp.example.com', 'sub-1', 1, 1)`,
			`INSERT INTO identity_observation (id, revision, binding_id, binding_revision, source_kind, provider_config_revision, group_map_revision, observed_at, valid_until, groups_digest, state) VALUES (2, 1, 1, 1, 'oidc', 1, 1, 10, 20, '` + digest + `', 'valid')`,
			`INSERT INTO household_operation (id, revision, installation_ref, subject_kind, subject_user_id, operation_code, resource_namespace, resource_id, request_id, payload_digest, state, created_at) VALUES (2, 1, 'install-1', 'user', 1, 'identity_bind', 'identity_binding', 1, 'req-2', '` + digest + `', 'completed', 1)`,
		}
		for _, stmt := range junk {
			if _, err := tx.ExecContext(ctx, stmt); err == nil {
				return errors.New("junk identity row accepted: " + stmt)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path, Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM federated_session WHERE session_id = 1`).Scan(&n); err != nil {
			return err
		}
		if n != 1 {
			return errors.New("federated_session row lost across reopen")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
