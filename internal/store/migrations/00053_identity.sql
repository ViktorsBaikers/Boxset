-- +goose Up
-- Federated identity persistence: one configured OIDC provider row,
-- explicit issuer+subject bindings to local accounts, immutable
-- observations of verified assertions, and ephemeral provenance
-- tying an OIDC-minted original session to its binding/observation.
-- household_operation gains the identity receipt operation codes;
-- both CHECKs cannot widen in place, so that parent is rebuilt
-- parent-down (the 00048 precedent) with every row, index and child
-- reference preserved. Identity receipts require a keyed digest.
-- forward_identity_config (item 7) lands here too:
-- binding/observation forward arms FK it, and SQLite refuses child
-- inserts while a referenced parent table is absent.

PRAGMA defer_foreign_keys = ON;

ALTER TABLE household_operation RENAME TO household_operation_old;

CREATE TABLE household_operation_new (
    id                    INTEGER PRIMARY KEY CHECK (id > 0),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    installation_ref      TEXT NOT NULL CHECK (length(installation_ref) BETWEEN 1 AND 128),
    subject_kind          TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass')),
    subject_user_id       INTEGER REFERENCES "user" (id) ON DELETE RESTRICT,
    qualified_bypass_scope TEXT CHECK (qualified_bypass_scope IS NULL OR (length(qualified_bypass_scope) = 64 AND qualified_bypass_scope NOT GLOB '*[^0-9a-f]*')),
    operation_code        TEXT NOT NULL CHECK (operation_code IN ('account_create', 'request_scope_prepare', 'request_create', 'request_join', 'request_cancel', 'identity_provider_create', 'identity_provider_configure', 'identity_bind', 'identity_unbind', 'identity_forward_configure')),
    resource_namespace    TEXT NOT NULL CHECK (length(resource_namespace) BETWEEN 1 AND 64),
    resource_id           INTEGER NOT NULL CHECK (resource_id > 0),
    request_id            TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    payload_digest        TEXT NOT NULL CHECK (length(payload_digest) = 64 AND payload_digest NOT GLOB '*[^0-9a-f]*'),
    digest_key_id         TEXT CHECK (digest_key_id IS NULL OR (length(digest_key_id) = 64 AND digest_key_id NOT GLOB '*[^0-9a-f]*')),
    state                 TEXT NOT NULL CHECK (state IN ('accepted', 'completed', 'review', 'retired')),
    result_namespace      TEXT,
    result_id             INTEGER CHECK (result_id IS NULL OR result_id > 0),
    result_revision       INTEGER CHECK (result_revision IS NULL OR result_revision > 0),
    result_digest         TEXT CHECK (result_digest IS NULL OR (length(result_digest) = 64 AND result_digest NOT GLOB '*[^0-9a-f]*')),
    created_at            INTEGER NOT NULL,
    CHECK ((subject_kind = 'user' AND subject_user_id IS NOT NULL AND qualified_bypass_scope IS NULL)
        OR (subject_kind = 'local_bypass' AND subject_user_id IS NULL AND qualified_bypass_scope IS NOT NULL)),
    CHECK ((result_namespace IS NULL) = (result_id IS NULL) AND (result_id IS NULL) = (result_revision IS NULL)),
    CHECK (operation_code <> 'account_create' OR (resource_namespace = 'user' AND result_namespace = 'user' AND digest_key_id IS NOT NULL)),
    CHECK (operation_code <> 'request_scope_prepare' OR subject_kind = 'user'),
    CHECK (operation_code NOT IN ('account_create', 'identity_provider_create', 'identity_provider_configure', 'identity_bind', 'identity_unbind', 'identity_forward_configure') OR digest_key_id IS NOT NULL)
) STRICT;

INSERT INTO household_operation_new
    (id, revision, installation_ref, subject_kind, subject_user_id, qualified_bypass_scope,
     operation_code, resource_namespace, resource_id, request_id, payload_digest, digest_key_id,
     state, result_namespace, result_id, result_revision, result_digest, created_at)
SELECT id, revision, installation_ref, subject_kind, subject_user_id, qualified_bypass_scope,
     operation_code, resource_namespace, resource_id, request_id, payload_digest, digest_key_id,
     state, result_namespace, result_id, result_revision, result_digest, created_at
FROM household_operation_old;

ALTER TABLE household_operation_new RENAME TO household_operation;

PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'household_operation_old', 'household_operation')
WHERE type = 'table' AND name IN ('household_privilege_audit', 'delivery_intent');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000053;

DROP TABLE household_operation_old;

CREATE UNIQUE INDEX household_operation_replay
    ON household_operation (installation_ref, subject_kind, subject_user_id, qualified_bypass_scope, operation_code, resource_namespace, resource_id, request_id);
CREATE UNIQUE INDEX household_account_create_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code = 'account_create';
CREATE UNIQUE INDEX household_account_create_bypass_once
    ON household_operation (installation_ref, qualified_bypass_scope, operation_code, request_id)
    WHERE subject_kind = 'local_bypass' AND operation_code = 'account_create';
CREATE UNIQUE INDEX household_request_accept_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code IN ('request_create', 'request_join');
CREATE UNIQUE INDEX household_request_scope_prepare_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code = 'request_scope_prepare';
CREATE UNIQUE INDEX household_request_cancel_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code = 'request_cancel';

CREATE TABLE identity_provider (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    enabled                 INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    kind                    TEXT NOT NULL CHECK (kind IN ('authelia', 'authentik', 'keycloak', 'pocket_id')),
    display_name            TEXT NOT NULL CHECK (length(display_name) BETWEEN 1 AND 128),
    issuer                  TEXT NOT NULL CHECK (length(issuer) BETWEEN 1 AND 2048),
    client_id               TEXT NOT NULL CHECK (length(client_id) BETWEEN 1 AND 256),
    token_auth_style        TEXT NOT NULL CHECK (token_auth_style IN ('none', 'client_secret_basic', 'client_secret_post')),
    group_source            TEXT NOT NULL CHECK (group_source IN ('id_token', 'userinfo')),
    group_claim             TEXT NOT NULL CHECK (length(group_claim) BETWEEN 1 AND 128),
    userinfo_url            TEXT CHECK (userinfo_url IS NULL OR length(userinfo_url) BETWEEN 1 AND 2048),
    group_map_revision      INTEGER NOT NULL CHECK (group_map_revision > 0),
    provider_artifact_digest TEXT NOT NULL CHECK (length(provider_artifact_digest) = 64 AND provider_artifact_digest NOT GLOB '*[^0-9a-f]*'),
    scopes                  TEXT NOT NULL CHECK (json_valid(scopes) AND json_type(scopes) = 'array' AND json_array_length(scopes) BETWEEN 1 AND 8 AND length(CAST(scopes AS BLOB)) <= 512),
    signing_algorithms      TEXT NOT NULL CHECK (json_valid(signing_algorithms) AND json_type(signing_algorithms) = 'array' AND json_array_length(signing_algorithms) BETWEEN 1 AND 3 AND length(CAST(signing_algorithms AS BLOB)) <= 64),
    group_mappings          TEXT NOT NULL CHECK (json_valid(group_mappings) AND json_type(group_mappings) = 'array' AND json_array_length(group_mappings) <= 256),
    secret_id               INTEGER CHECK (secret_id IS NULL OR secret_id > 0),
    secret_version          INTEGER CHECK (secret_version IS NULL OR secret_version > 0),
    CHECK ((secret_id IS NULL) = (secret_version IS NULL)),
    FOREIGN KEY (secret_id, secret_version) REFERENCES secret (id, version) ON DELETE RESTRICT
) STRICT;

CREATE TABLE forward_identity_config (
    id                  INTEGER PRIMARY KEY CHECK (id = 1),
    revision            INTEGER NOT NULL CHECK (revision > 0),
    enabled             INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    issuer              TEXT NOT NULL CHECK (length(issuer) BETWEEN 1 AND 2048),
    provider_id         INTEGER CHECK (provider_id IS NULL OR provider_id > 0),
    trusted_peer_prefixes TEXT NOT NULL CHECK (json_valid(trusted_peer_prefixes) AND json_type(trusted_peer_prefixes) = 'array' AND json_array_length(trusted_peer_prefixes) BETWEEN 1 AND 64),
    subject_header      TEXT NOT NULL CHECK (length(subject_header) BETWEEN 1 AND 64),
    groups_header       TEXT NOT NULL CHECK (length(groups_header) BETWEEN 1 AND 64),
    groups_encoding     TEXT NOT NULL CHECK (groups_encoding = 'json_array'),
    group_map_revision  INTEGER NOT NULL CHECK (group_map_revision > 0),
    group_mappings      TEXT NOT NULL CHECK (json_valid(group_mappings) AND json_type(group_mappings) = 'array' AND json_array_length(group_mappings) <= 256),
    FOREIGN KEY (id) REFERENCES installation (id) ON DELETE RESTRICT,
    FOREIGN KEY (provider_id) REFERENCES identity_provider (id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE identity_binding (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    user_id                 INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    source_kind             TEXT NOT NULL CHECK (source_kind IN ('oidc', 'forward')),
    provider_id             INTEGER CHECK (provider_id IS NULL OR provider_id > 0),
    provider_config_revision INTEGER CHECK (provider_config_revision IS NULL OR provider_config_revision > 0),
    forward_config_id       INTEGER CHECK (forward_config_id IS NULL OR forward_config_id > 0),
    forward_config_revision INTEGER CHECK (forward_config_revision IS NULL OR forward_config_revision > 0),
    issuer                  TEXT NOT NULL COLLATE BINARY CHECK (length(issuer) BETWEEN 1 AND 2048),
    subject                 TEXT NOT NULL COLLATE BINARY CHECK (length(subject) BETWEEN 1 AND 255),
    enabled                 INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    created_at              INTEGER NOT NULL,
    CHECK ((source_kind = 'oidc' AND provider_id IS NOT NULL AND provider_config_revision IS NOT NULL
        AND forward_config_id IS NULL AND forward_config_revision IS NULL)
        OR (source_kind = 'forward' AND forward_config_id IS NOT NULL AND forward_config_revision IS NOT NULL
        AND provider_id IS NULL AND provider_config_revision IS NULL)),
    FOREIGN KEY (provider_id) REFERENCES identity_provider (id) ON DELETE RESTRICT,
    FOREIGN KEY (forward_config_id) REFERENCES forward_identity_config (id) ON DELETE RESTRICT,
    UNIQUE (issuer, subject),
    UNIQUE (id, user_id)
) STRICT;
CREATE INDEX identity_binding_user ON identity_binding (user_id, id);
CREATE INDEX identity_binding_provider ON identity_binding (provider_id, id) WHERE source_kind = 'oidc';
CREATE INDEX identity_binding_forward ON identity_binding (forward_config_id, id) WHERE source_kind = 'forward';

CREATE TABLE identity_observation (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    binding_id              INTEGER NOT NULL REFERENCES identity_binding (id) ON DELETE RESTRICT,
    binding_revision        INTEGER NOT NULL CHECK (binding_revision > 0),
    source_kind             TEXT NOT NULL CHECK (source_kind IN ('oidc', 'forward')),
    provider_config_revision INTEGER CHECK (provider_config_revision IS NULL OR provider_config_revision > 0),
    forward_config_id       INTEGER CHECK (forward_config_id IS NULL OR forward_config_id > 0),
    forward_config_revision INTEGER CHECK (forward_config_revision IS NULL OR forward_config_revision > 0),
    group_map_revision      INTEGER NOT NULL CHECK (group_map_revision > 0),
    observed_at             INTEGER NOT NULL,
    valid_until             INTEGER NOT NULL,
    groups_digest           TEXT NOT NULL CHECK (length(groups_digest) = 64 AND groups_digest NOT GLOB '*[^0-9a-f]*'),
    mapped_role             TEXT CHECK (mapped_role IS NULL OR mapped_role IN ('admin', 'member', 'viewer')),
    state                   TEXT NOT NULL CHECK (state IN ('valid', 'no_role', 'unavailable', 'revoked')),
    encrypted_claim_secret_id INTEGER CHECK (encrypted_claim_secret_id IS NULL OR encrypted_claim_secret_id > 0),
    encrypted_claim_secret_version INTEGER CHECK (encrypted_claim_secret_version IS NULL OR encrypted_claim_secret_version > 0),
    CHECK ((source_kind = 'oidc' AND provider_config_revision IS NOT NULL
        AND forward_config_id IS NULL AND forward_config_revision IS NULL)
        OR (source_kind = 'forward' AND forward_config_id IS NOT NULL AND forward_config_revision IS NOT NULL)),
    CHECK ((encrypted_claim_secret_id IS NULL) = (encrypted_claim_secret_version IS NULL)),
    CHECK (state <> 'valid' OR (mapped_role IS NOT NULL AND valid_until > observed_at)),
    FOREIGN KEY (forward_config_id) REFERENCES forward_identity_config (id) ON DELETE RESTRICT,
    FOREIGN KEY (encrypted_claim_secret_id, encrypted_claim_secret_version) REFERENCES secret (id, version) ON DELETE RESTRICT
) STRICT;
CREATE INDEX observation_binding ON identity_observation (binding_id, id);
CREATE INDEX observation_expiry ON identity_observation (valid_until, id);
CREATE INDEX observation_forward ON identity_observation (forward_config_id, binding_id, binding_revision, id) WHERE source_kind = 'forward';

CREATE TABLE federated_session (
    session_id              INTEGER PRIMARY KEY REFERENCES session (id) ON DELETE CASCADE,
    binding_id              INTEGER NOT NULL REFERENCES identity_binding (id) ON DELETE RESTRICT,
    binding_revision        INTEGER NOT NULL CHECK (binding_revision > 0),
    observation_id          INTEGER NOT NULL REFERENCES identity_observation (id) ON DELETE RESTRICT,
    provider_config_revision INTEGER NOT NULL CHECK (provider_config_revision > 0),
    provenance_version      INTEGER NOT NULL CHECK (provenance_version = 1)
) STRICT;
CREATE INDEX federated_session_binding ON federated_session (binding_id, binding_revision, session_id);

-- +goose Down
-- Forward-only: no down migration.
