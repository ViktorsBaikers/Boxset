-- +goose Up
-- The client-configuration boundary: the execution binding every accepted
-- client operation carries, the canonical qBittorrent/SAB configuration with its
-- credentials, admitted schema and capability knowledge, and the all-state
-- request index on the existing job row. Configuration acceptance and the
-- required local handoff commit together; no second configuration store exists.
--
-- 00017 is first authored by the client-configuration capability. Later serial
-- owners extend the same migration with the grab/selection tables; this body
-- carries only the configuration half and no grab workflow.

-- One durable execution binding. origin selects the exclusive variant: a
-- user_execution carries the authenticated subject and credential provenance,
-- while a client_policy execution carries the saved configured-policy reference
-- and no user credential, accepted right, expiry or bypass field.
CREATE TABLE auth_execution (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    installation_id         TEXT NOT NULL CHECK (length(installation_id) = 12 AND installation_id NOT GLOB '*[^0-9a-f]*'),
    origin                  TEXT NOT NULL CHECK (origin IN ('user_execution', 'client_policy')),
    parent_execution_id     INTEGER REFERENCES auth_execution (id) ON DELETE RESTRICT,
    operation_kind          TEXT NOT NULL CHECK (length(operation_kind) BETWEEN 1 AND 64),
    operation_id            INTEGER NOT NULL CHECK (operation_id > 0),
    resource_kind           TEXT NOT NULL CHECK (length(resource_kind) BETWEEN 1 AND 64),
    resource_id             INTEGER NOT NULL CHECK (resource_id > 0),
    subject_kind            TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass', 'client_policy')),
    subject_key             TEXT NOT NULL CHECK (length(subject_key) = 64 AND subject_key NOT GLOB '*[^0-9a-f]*'),
    subject_user_id         INTEGER,
    subject_bypass_digest   TEXT CHECK (subject_bypass_digest IS NULL OR (length(subject_bypass_digest) = 64 AND subject_bypass_digest NOT GLOB '*[^0-9a-f]*')),
    credential_kind         TEXT CHECK (credential_kind IS NULL OR credential_kind IN ('cookie', 'key', 'forward', 'local_bypass')),
    credential_revision     INTEGER,
    permission_revision     INTEGER,
    identity_config_revision INTEGER,
    restore_epoch           INTEGER NOT NULL CHECK (restore_epoch > 0),
    accepted_rights         TEXT NOT NULL CHECK (json_valid(accepted_rights) AND length(accepted_rights) <= 4096),
    payload_sha256          TEXT NOT NULL CHECK (length(payload_sha256) = 64 AND payload_sha256 NOT GLOB '*[^0-9a-f]*'),
    binding_sha256          TEXT NOT NULL CHECK (length(binding_sha256) = 64 AND binding_sha256 NOT GLOB '*[^0-9a-f]*'),
    expires_at              INTEGER NOT NULL CHECK (expires_at > 0),
    created_at              INTEGER NOT NULL,
    client_policy_client_id        TEXT,
    client_policy_config_revision  INTEGER,
    client_policy_revision         INTEGER,
    client_policy_branch           TEXT,
    CHECK (
        (subject_kind = 'user' AND subject_user_id IS NOT NULL AND subject_user_id > 0 AND subject_bypass_digest IS NULL)
        OR (subject_kind = 'local_bypass' AND subject_user_id IS NULL AND subject_bypass_digest IS NOT NULL)
        OR (subject_kind = 'client_policy' AND subject_user_id IS NULL AND subject_bypass_digest IS NULL)
    ),
    CHECK (
        (origin = 'user_execution'
            AND subject_kind IN ('user', 'local_bypass')
            AND credential_kind IS NOT NULL
            AND credential_revision IS NOT NULL AND credential_revision > 0
            AND permission_revision IS NOT NULL AND permission_revision > 0
            AND identity_config_revision IS NOT NULL AND identity_config_revision > 0
            AND accepted_rights <> '[]'
            AND client_policy_client_id IS NULL
            AND client_policy_config_revision IS NULL
            AND client_policy_revision IS NULL
            AND client_policy_branch IS NULL)
        OR (origin = 'client_policy'
            AND subject_kind = 'client_policy'
            AND parent_execution_id IS NULL
            AND operation_kind = 'client_remove'
            AND resource_kind = 'client_item'
            AND credential_kind IS NULL
            AND credential_revision IS NULL
            AND permission_revision IS NULL
            AND identity_config_revision IS NULL
            AND accepted_rights = '[]'
            AND client_policy_client_id IS NOT NULL
            AND client_policy_config_revision IS NOT NULL AND client_policy_config_revision > 0
            AND client_policy_revision IS NOT NULL AND client_policy_revision > 0
            AND client_policy_branch IN ('completed', 'failed'))
    )
) STRICT;

CREATE INDEX auth_execution_parent ON auth_execution (parent_execution_id, id);
CREATE INDEX auth_execution_resource ON auth_execution (resource_kind, resource_id);
CREATE INDEX auth_execution_policy ON auth_execution (client_policy_client_id)
    WHERE origin = 'client_policy';

-- The one canonical client configuration. Revision is the configuration CAS
-- token; the admitted schema and capability rows below are its typed knowledge.
CREATE TABLE client_config (
    id                  TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 128),
    revision            INTEGER NOT NULL CHECK (revision > 0),
    kind                TEXT NOT NULL CHECK (kind IN ('qbittorrent', 'sabnzbd')),
    name                TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 256),
    enabled             INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    protocol            TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    priority            INTEGER NOT NULL CHECK (priority BETWEEN 1 AND 1000),
    implementation      TEXT NOT NULL CHECK (length(implementation) BETWEEN 1 AND 128),
    version             TEXT NOT NULL CHECK (length(version) BETWEEN 1 AND 128),
    api_version         TEXT NOT NULL CHECK (length(api_version) BETWEEN 1 AND 128),
    origin_scheme       TEXT NOT NULL CHECK (origin_scheme IN ('http', 'https')),
    origin_host         TEXT NOT NULL CHECK (length(origin_host) BETWEEN 1 AND 255),
    origin_port         INTEGER NOT NULL CHECK (origin_port BETWEEN 1 AND 65535),
    tls_pin_spki        TEXT CHECK (tls_pin_spki IS NULL OR (length(tls_pin_spki) = 44 AND tls_pin_spki NOT GLOB '*[^A-Za-z0-9+/=]*')),
    category            TEXT NOT NULL DEFAULT '' CHECK (length(category) <= 64),
    scope_revision      INTEGER NOT NULL CHECK (scope_revision > 0),
    settings            TEXT NOT NULL CHECK (json_valid(settings) AND length(CAST(settings AS BLOB)) <= 16384),
    remove_completed_downloads INTEGER CHECK (remove_completed_downloads IS NULL OR remove_completed_downloads IN (0, 1)),
    remove_failed_downloads    INTEGER CHECK (remove_failed_downloads IS NULL OR remove_failed_downloads IN (0, 1)),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
) STRICT;

CREATE INDEX client_config_enabled ON client_config (enabled, id);
CREATE INDEX client_config_protocol_priority ON client_config (protocol, priority, id);

-- One credential field binding. The secret row is the encrypted version; this
-- row is the client/field relationship the participant validates, never an
-- alternate credential store.
CREATE TABLE client_config_credential (
    client_id       TEXT NOT NULL REFERENCES client_config (id) ON DELETE CASCADE,
    field           TEXT NOT NULL CHECK (length(field) BETWEEN 1 AND 128),
    secret_id       INTEGER NOT NULL,
    secret_version  INTEGER NOT NULL CHECK (secret_version > 0),
    purpose         TEXT NOT NULL CHECK (length(purpose) BETWEEN 1 AND 64),
    PRIMARY KEY (client_id, field),
    FOREIGN KEY (secret_id, secret_version) REFERENCES secret (id, version) ON DELETE RESTRICT
) STRICT;

-- The admitted schema of one configuration. Revision changes only when the
-- complete typed field inventory changes; digest covers that whole inventory.
CREATE TABLE client_config_schema (
    client_id       TEXT PRIMARY KEY REFERENCES client_config (id) ON DELETE CASCADE,
    revision        INTEGER NOT NULL CHECK (revision > 0),
    digest          TEXT NOT NULL CHECK (length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
    implementation  TEXT NOT NULL CHECK (length(implementation) BETWEEN 1 AND 128),
    version         TEXT NOT NULL CHECK (length(version) BETWEEN 1 AND 128),
    api_version     TEXT NOT NULL CHECK (length(api_version) BETWEEN 1 AND 128),
    fields          TEXT NOT NULL CHECK (json_valid(fields) AND length(CAST(fields AS BLOB)) <= 65536)
) STRICT;

-- The last admitted capability knowledge of one configuration. A later Test
-- replaces it whole at the next revision.
CREATE TABLE client_config_capability (
    client_id       TEXT PRIMARY KEY REFERENCES client_config (id) ON DELETE CASCADE,
    revision        INTEGER NOT NULL CHECK (revision > 0),
    digest          TEXT NOT NULL CHECK (length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*'),
    payload         TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 65536),
    tested_at       INTEGER NOT NULL
) STRICT;

-- Originally saved standing automatic-removal policy, one row per branch. The
-- group is absent (no row) when the provenance is uncorroborated; it is complete
-- when present, so a boolean alone can never manufacture a saved effect.
CREATE TABLE client_config_saved_policy (
    client_id             TEXT NOT NULL REFERENCES client_config (id) ON DELETE CASCADE,
    branch                TEXT NOT NULL CHECK (branch IN ('completed', 'failed')),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    config_revision       INTEGER NOT NULL CHECK (config_revision > 0),
    subject_kind          TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass')),
    subject_id            INTEGER,
    installation_id       TEXT NOT NULL CHECK (length(installation_id) = 12 AND installation_id NOT GLOB '*[^0-9a-f]*'),
    restore_epoch         INTEGER NOT NULL CHECK (restore_epoch > 0),
    scope_revision        INTEGER NOT NULL CHECK (scope_revision > 0),
    scope_digest          TEXT NOT NULL CHECK (length(scope_digest) = 64 AND scope_digest NOT GLOB '*[^0-9a-f]*'),
    source_contract_sha256 TEXT NOT NULL CHECK (length(source_contract_sha256) = 64 AND source_contract_sha256 NOT GLOB '*[^0-9a-f]*'),
    capability_digest     TEXT NOT NULL CHECK (length(capability_digest) = 64 AND capability_digest NOT GLOB '*[^0-9a-f]*'),
    effect                TEXT NOT NULL CHECK (effect IN ('record_only', 'record_and_payload')),
    provenance_digest     TEXT NOT NULL CHECK (length(provenance_digest) = 64 AND provenance_digest NOT GLOB '*[^0-9a-f]*'),
    PRIMARY KEY (client_id, branch),
    CHECK (
        (subject_kind = 'user' AND subject_id IS NOT NULL AND subject_id > 0)
        OR (subject_kind = 'local_bypass' AND subject_id IS NULL)
    )
) STRICT;

-- One accepted client.config request per full immutable scope, in every job
-- state. The receipt is the required job row itself; an open-only index would
-- let a terminal acceptance be inserted twice.
CREATE UNIQUE INDEX client_config_request_once ON job (kind, dedupe_key)
    WHERE kind = 'client.config' AND class = 'required';

-- +goose Down
DROP INDEX client_config_request_once;
DROP TABLE client_config_saved_policy;
DROP TABLE client_config_capability;
DROP TABLE client_config_schema;
DROP TABLE client_config_credential;
DROP TABLE client_config;
DROP TABLE auth_execution;
