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

-- The grab half: the interactive search selection with its exact expiry, the
-- selected work and its members, the durable intent and submission a client
-- add produces, the observed member and its admission, custody, removal and
-- correction records. A selected work keeps the whole requested scope; a member
-- that is unresolved stays unresolved without holding back an admitted sibling.

-- One cached interactive-search release and the exact search/revision it was
-- selected under. Expiry is the recorded instant a grab must still see; a later
-- search writes a new row, so an evicted selection is never revived.
CREATE TABLE grab_selection (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    search_id        INTEGER NOT NULL REFERENCES indexer_search (id) ON DELETE CASCADE,
    release_id       INTEGER NOT NULL REFERENCES release_cache (id) ON DELETE RESTRICT,
    release_revision INTEGER NOT NULL CHECK (release_revision > 0),
    config_revision  INTEGER NOT NULL CHECK (config_revision > 0),
    expires_at       INTEGER NOT NULL CHECK (expires_at > 0),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    created_at       INTEGER NOT NULL,
    UNIQUE (search_id, release_id)
) STRICT;

CREATE INDEX grab_selection_expiry ON grab_selection (expires_at, id);

-- One selected work: the immutable client/release/execution binding of one
-- accepted grab and the state of the whole selected scope. Uniqueness is
-- client and release, so an equivalent in-flight request converges on the same
-- work and the first accepted execution binding stays authoritative.
CREATE TABLE selected_work (
    id              INTEGER PRIMARY KEY CHECK (id > 0),
    client_id       TEXT NOT NULL REFERENCES client_config (id) ON DELETE RESTRICT,
    release_id      INTEGER NOT NULL REFERENCES release_cache (id) ON DELETE RESTRICT,
    execution_id    INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    installation_id TEXT NOT NULL CHECK (length(installation_id) = 12 AND installation_id NOT GLOB '*[^0-9a-f]*'),
    subject_kind    TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass')),
    subject_key     TEXT NOT NULL CHECK (length(subject_key) = 64 AND subject_key NOT GLOB '*[^0-9a-f]*'),
    protocol        TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    release_key     TEXT NOT NULL CHECK (length(release_key) BETWEEN 1 AND 256),
    state           TEXT NOT NULL CHECK (state IN ('accepted', 'submitting', 'submitted', 'unknown', 'completed', 'failed', 'removed')),
    revision        INTEGER NOT NULL CHECK (revision > 0),
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL,
    UNIQUE (client_id, release_id)
) STRICT;

CREATE INDEX selected_work_state ON selected_work (state, id);

-- One member of a selected work. A paused or unresolved slot is still a member;
-- its state never blocks an admitted sibling.
CREATE TABLE selected_member (
    selected_work_id INTEGER NOT NULL REFERENCES selected_work (id) ON DELETE CASCADE,
    slot_id          INTEGER NOT NULL REFERENCES slot (id) ON DELETE RESTRICT,
    ordinal          INTEGER NOT NULL CHECK (ordinal > 0),
    state            TEXT NOT NULL CHECK (state IN ('pending', 'admitted', 'blocked', 'removed')),
    PRIMARY KEY (selected_work_id, slot_id),
    UNIQUE (selected_work_id, ordinal)
) STRICT;

CREATE INDEX selected_member_slot ON selected_member (slot_id, selected_work_id);

-- One required grab intent: the immutable source, artifact and execution
-- binding committed before any client add. One intent per selected work.
CREATE TABLE grab_intent (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    selected_work_id INTEGER NOT NULL UNIQUE REFERENCES selected_work (id) ON DELETE CASCADE,
    client_id        TEXT NOT NULL REFERENCES client_config (id) ON DELETE RESTRICT,
    release_id       INTEGER NOT NULL REFERENCES release_cache (id) ON DELETE RESTRICT,
    release_revision INTEGER NOT NULL CHECK (release_revision > 0),
    search_id        INTEGER NOT NULL REFERENCES indexer_search (id) ON DELETE RESTRICT,
    query_id         INTEGER NOT NULL REFERENCES indexer_query (id) ON DELETE RESTRICT,
    artifact_id      INTEGER NOT NULL REFERENCES release_artifact (id) ON DELETE RESTRICT,
    execution_id     INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    protocol         TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    kind             TEXT NOT NULL CHECK (kind IN ('torrent', 'nzb', 'magnet')),
    title            TEXT NOT NULL CHECK (length(CAST(title AS BLOB)) BETWEEN 1 AND 4096),
    manifest_sha256  TEXT NOT NULL CHECK (length(manifest_sha256) = 64 AND manifest_sha256 NOT GLOB '*[^0-9a-f]*'),
    intent_sha256    TEXT NOT NULL CHECK (length(intent_sha256) = 64 AND intent_sha256 NOT GLOB '*[^0-9a-f]*'),
    state            TEXT NOT NULL CHECK (state IN ('pending', 'submitted', 'unknown', 'failed', 'reconciled')),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
) STRICT;

CREATE INDEX grab_intent_state ON grab_intent (state, id);

-- One physical add attempt of one intent. A pending row exists before the call;
-- an unknown outcome keeps the same row and is reconciled, never resent as a
-- second attempt.
CREATE TABLE grab_submission (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    intent_id  INTEGER NOT NULL REFERENCES grab_intent (id) ON DELETE CASCADE,
    attempt    INTEGER NOT NULL CHECK (attempt >= 1),
    state      TEXT NOT NULL CHECK (state IN ('pending', 'submitted', 'unknown', 'failed', 'reconciled')),
    item_id    TEXT NOT NULL DEFAULT '' CHECK (length(item_id) <= 512),
    reason     TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (intent_id, attempt)
) STRICT;

CREATE INDEX grab_submission_state ON grab_submission (state, id);

-- One observed client member of a submission. The ordinal is the observation
-- order under that submission; a later observation of the same item is a new
-- ordinal, never a rewrite of the earlier evidence.
CREATE TABLE grab_observation (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    submission_id INTEGER NOT NULL REFERENCES grab_submission (id) ON DELETE CASCADE,
    ordinal       INTEGER NOT NULL CHECK (ordinal >= 0),
    item_id       TEXT NOT NULL CHECK (length(item_id) BETWEEN 1 AND 512),
    name          TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 4096),
    size_bytes    INTEGER NOT NULL CHECK (size_bytes >= 0),
    state         TEXT NOT NULL CHECK (state IN ('observed', 'completed', 'failed', 'removed')),
    observed_at   INTEGER NOT NULL,
    UNIQUE (submission_id, ordinal)
) STRICT;

-- The corroborated admission of one selected member against one observation.
-- The decision is an observed outcome; a review or conflict stays reviewable and
-- never becomes an automatic admission.
CREATE TABLE member_admission (
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    observation_id   INTEGER NOT NULL REFERENCES grab_observation (id) ON DELETE RESTRICT,
    decision         TEXT NOT NULL CHECK (decision IN ('admitted', 'review', 'conflict')),
    reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    evidence_sha256  TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    admitted_at      INTEGER NOT NULL,
    PRIMARY KEY (selected_work_id, slot_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE CASCADE
) STRICT;

-- The custody state of one selected member after its file is placed. Custody is
-- recorded, never inferred from a client item or a final extracted manifest.
CREATE TABLE member_custody (
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    root_key         TEXT NOT NULL DEFAULT '' CHECK (length(root_key) <= 128),
    relative_path    TEXT NOT NULL DEFAULT '' CHECK (length(relative_path) <= 1024),
    state            TEXT NOT NULL CHECK (state IN ('held', 'imported', 'removed', 'unknown')),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    updated_at       INTEGER NOT NULL,
    PRIMARY KEY (selected_work_id, slot_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE CASCADE
) STRICT;

-- One removal request of one selected member under one execution. The effect
-- distinguishes a record-only removal from a removal that also carries a client
-- payload; an unknown client outcome keeps its row and is reconciled.
CREATE TABLE grab_removal (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    execution_id     INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    effect           TEXT NOT NULL CHECK (effect IN ('record_only', 'record_and_payload')),
    state            TEXT NOT NULL CHECK (state IN ('requested', 'unknown', 'removed', 'failed')),
    reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    UNIQUE (selected_work_id, slot_id, execution_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX grab_removal_state ON grab_removal (state, id);

-- One immutable accepted correction of a grab or removal operation. The
-- namespace and operation identify it; the complete subject, execution, payload
-- and member denominator are frozen, so a replay resolves this record and a
-- changed payload is a conflict.
CREATE TABLE grab_correction (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    namespace          TEXT NOT NULL CHECK (namespace IN ('grab', 'removal')),
    operation_id       INTEGER NOT NULL CHECK (operation_id > 0),
    execution_id       INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    subject_key        TEXT NOT NULL CHECK (length(subject_key) = 64 AND subject_key NOT GLOB '*[^0-9a-f]*'),
    member_denominator INTEGER NOT NULL CHECK (member_denominator > 0),
    payload_sha256     TEXT NOT NULL CHECK (length(payload_sha256) = 64 AND payload_sha256 NOT GLOB '*[^0-9a-f]*'),
    binding_sha256     TEXT NOT NULL CHECK (length(binding_sha256) = 64 AND binding_sha256 NOT GLOB '*[^0-9a-f]*'),
    state              TEXT NOT NULL CHECK (state IN ('accepted', 'recorded', 'unknown')),
    created_at         INTEGER NOT NULL,
    UNIQUE (namespace, operation_id)
) STRICT;

CREATE INDEX grab_correction_state ON grab_correction (state, id);

-- One member of an accepted correction. The row keeps the observed outcome and
-- its check evidence; the final member reference is never advanced by an
-- intermediate step.
CREATE TABLE grab_correction_member (
    correction_id  INTEGER NOT NULL REFERENCES grab_correction (id) ON DELETE CASCADE,
    ordinal        INTEGER NOT NULL CHECK (ordinal > 0),
    slot_id        INTEGER NOT NULL REFERENCES slot (id) ON DELETE RESTRICT,
    outcome        TEXT NOT NULL CHECK (outcome IN ('succeeded', 'failed', 'remaining_fault', 'reconciling')),
    check_evidence TEXT NOT NULL DEFAULT '' CHECK (length(CAST(check_evidence AS BLOB)) <= 4096),
    PRIMARY KEY (correction_id, ordinal)
) STRICT;

-- +goose Down
DROP TABLE grab_correction_member;
DROP TABLE grab_correction;
DROP TABLE grab_removal;
DROP TABLE member_custody;
DROP TABLE member_admission;
DROP TABLE grab_observation;
DROP TABLE grab_submission;
DROP TABLE grab_intent;
DROP TABLE selected_member;
DROP TABLE selected_work;
DROP TABLE grab_selection;
DROP INDEX client_config_request_once;
DROP TABLE client_config_saved_policy;
DROP TABLE client_config_capability;
DROP TABLE client_config_schema;
DROP TABLE client_config_credential;
DROP TABLE client_config;
DROP TABLE auth_execution;
