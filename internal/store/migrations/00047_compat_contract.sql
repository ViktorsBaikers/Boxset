-- +goose Up
-- Compatibility contract storage: stable wire identities, compatibility
-- keys, operation correlation and the per-file/config/extractor ledgers
-- the compatibility adapter appends to. Migration ordinal 00047, not
-- 00012: 00012 is already landed (profile), so the next free ordinal
-- carries this contract (dispatch instruction, recorded here).
-- Wire IDs are allocated once and never reused; a missing mapping is an
-- explicit reconciliation outcome, never a guess from row order.

CREATE TABLE compat_id (
    kind         TEXT NOT NULL CHECK (kind IN ('title', 'slot', 'episode', 'file', 'indexer', 'profile', 'command', 'operation')),
    canonical_id INTEGER NOT NULL CHECK (canonical_id > 0),
    wire_id      INTEGER PRIMARY KEY CHECK (wire_id > 0),
    created_at   INTEGER NOT NULL,
    UNIQUE (kind, canonical_id)
) STRICT;

CREATE TABLE compat_key (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    key_sha256 TEXT NOT NULL UNIQUE CHECK (length(key_sha256) = 64 AND key_sha256 NOT GLOB '*[^0-9a-f]*'),
    user_id    INTEGER NOT NULL REFERENCES user (id) ON DELETE RESTRICT,
    scope      TEXT NOT NULL CHECK (scope IN ('read', 'write', 'indexer-admin', 'admin')),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    created_at INTEGER NOT NULL,
    revoked_at INTEGER
) STRICT;

CREATE TABLE compat_operation (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    scope_key     TEXT NOT NULL CHECK (length(scope_key) BETWEEN 1 AND 256),
    operation_key TEXT NOT NULL CHECK (length(operation_key) BETWEEN 1 AND 256),
    payload_hash  TEXT NOT NULL CHECK (length(payload_hash) = 64 AND payload_hash NOT GLOB '*[^0-9a-f]*'),
    state         TEXT NOT NULL CHECK (state IN ('accepted', 'pending', 'completed', 'failed', 'unknown', 'conflict')),
    result_json   TEXT NOT NULL DEFAULT '',
    reason_code   TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    UNIQUE (scope_key, operation_key)
) STRICT;

CREATE TABLE compat_import_file (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id INTEGER NOT NULL REFERENCES compat_operation (id) ON DELETE RESTRICT,
    ordinal      INTEGER NOT NULL CHECK (ordinal >= 0),
    client_key   TEXT NOT NULL DEFAULT '',
    download_key TEXT NOT NULL DEFAULT '',
    slot_id      INTEGER REFERENCES slot (id) ON DELETE RESTRICT,
    path         TEXT NOT NULL CHECK (length(path) > 0),
    state        TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'completed', 'failed', 'unknown', 'refused')),
    receipt_json TEXT NOT NULL DEFAULT '',
    reason_code  TEXT NOT NULL DEFAULT '',
    UNIQUE (operation_id, ordinal)
) STRICT;

CREATE TABLE compat_indexer (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    source_url   TEXT NOT NULL CHECK (length(source_url) > 0),
    external_id  TEXT NOT NULL CHECK (length(external_id) > 0),
    fields_json  TEXT NOT NULL DEFAULT '{}',
    revision     INTEGER NOT NULL CHECK (revision > 0),
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    UNIQUE (source_url, external_id)
) STRICT;

CREATE TABLE compat_config_scope (
    scope_key        TEXT PRIMARY KEY CHECK (length(scope_key) BETWEEN 1 AND 256),
    managed_json     TEXT NOT NULL DEFAULT '{}',
    durable_location TEXT NOT NULL DEFAULT '',
    conflict_state   TEXT NOT NULL DEFAULT '' CHECK (conflict_state IN ('', 'none', 'conflict', 'stopped')),
    reapply_count    INTEGER NOT NULL DEFAULT 0 CHECK (reapply_count >= 0),
    updated_at       INTEGER NOT NULL
) STRICT;

CREATE TABLE compat_extract (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id INTEGER NOT NULL REFERENCES compat_operation (id) ON DELETE RESTRICT,
    extractor    TEXT NOT NULL CHECK (length(extractor) > 0),
    readiness    TEXT NOT NULL CHECK (readiness IN ('pending', 'ready', 'blocked', 'failed', 'unsupported')),
    deadline_at  INTEGER,
    strikes      INTEGER NOT NULL DEFAULT 0 CHECK (strikes >= 0),
    reason_code  TEXT NOT NULL DEFAULT '',
    updated_at   INTEGER NOT NULL
) STRICT;

-- +goose Down
-- Forward-only: no down migration.
