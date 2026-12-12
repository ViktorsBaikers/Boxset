-- +goose Up
-- Torrent blackhole durable handoff: the client kind inventory gains
-- torrent_blackhole, the rooted file operation and publication receipt gain
-- the handoff work kind, and one submission owns at most one handoff with
-- its one or two published objects and its immutable local receipt. SQLite
-- cannot widen a CHECK in place, so the three parent tables are rebuilt
-- parent-down with every row preserved (the 00026 precedent): foreign keys
-- naming a renamed parent are restored to the final name in the stored
-- definitions before the old tables drop.

PRAGMA defer_foreign_keys = ON;

ALTER TABLE client_config RENAME TO client_config_old;

CREATE TABLE client_config_new (
    id                  TEXT PRIMARY KEY CHECK (length(id) BETWEEN 1 AND 128),
    revision            INTEGER NOT NULL CHECK (revision > 0),
    kind                TEXT NOT NULL CHECK (kind IN ('qbittorrent', 'sabnzbd', 'torrent_blackhole')),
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

INSERT INTO client_config_new
    (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
     origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
     remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
SELECT id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
     origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
     remove_completed_downloads, remove_failed_downloads, created_at, updated_at
FROM client_config_old;

ALTER TABLE client_config_new RENAME TO client_config;

ALTER TABLE fileplace_file_operation RENAME TO fileplace_file_operation_old;

CREATE TABLE fileplace_file_operation_new (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    work_kind        TEXT NOT NULL CHECK (work_kind IN ('import', 'rename', 'restore', 'handoff')),
    state            TEXT NOT NULL CHECK (state IN ('pending', 'accepted', 'reconciling', 'committed', 'blocked', 'cancelled')),
    authority_id     INTEGER NOT NULL CHECK (authority_id >= 0),
    source_root      TEXT NOT NULL,
    source_path      TEXT NOT NULL CHECK (length(source_path) BETWEEN 1 AND 1024),
    destination_root TEXT NOT NULL,
    destination_path TEXT NOT NULL CHECK (length(destination_path) BETWEEN 1 AND 1024),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
) STRICT;

INSERT INTO fileplace_file_operation_new
    (id, revision, work_kind, state, authority_id, source_root, source_path,
     destination_root, destination_path, created_at, updated_at)
SELECT id, revision, work_kind, state, authority_id, source_root, source_path,
     destination_root, destination_path, created_at, updated_at
FROM fileplace_file_operation_old;

ALTER TABLE fileplace_file_operation_new RENAME TO fileplace_file_operation;

ALTER TABLE fileplace_publication_receipt RENAME TO fileplace_publication_receipt_old;

CREATE TABLE fileplace_publication_receipt_new (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id     INTEGER NOT NULL REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    work_kind        TEXT NOT NULL CHECK (work_kind IN ('import', 'rename', 'restore', 'handoff')),
    file_id          INTEGER REFERENCES file (id) ON DELETE RESTRICT,
    source_root      TEXT NOT NULL,
    source_path      TEXT NOT NULL CHECK (length(source_path) BETWEEN 1 AND 1024),
    destination_root TEXT NOT NULL,
    destination_path TEXT NOT NULL CHECK (length(destination_path) BETWEEN 1 AND 1024),
    transfer_mode    TEXT NOT NULL CHECK (transfer_mode IN ('hardlink', 'copy', 'rename', 'already_in_place', 'unknown')),
    bytes_read       INTEGER NOT NULL CHECK (bytes_read >= 0),
    bytes_written    INTEGER NOT NULL CHECK (bytes_written >= 0),
    source_sha256    TEXT CHECK (source_sha256 IS NULL OR length(source_sha256) = 64),
    destination_sha256 TEXT CHECK (destination_sha256 IS NULL OR length(destination_sha256) = 64),
    sha256           TEXT CHECK (sha256 IS NULL OR length(sha256) = 64),
    state            TEXT NOT NULL CHECK (state IN ('verified', 'unknown')),
    verified_at      INTEGER NOT NULL,
    committed_at     INTEGER NOT NULL
) STRICT;

INSERT INTO fileplace_publication_receipt_new
    (id, operation_id, work_kind, file_id, source_root, source_path, destination_root,
     destination_path, transfer_mode, bytes_read, bytes_written, source_sha256,
     destination_sha256, sha256, state, verified_at, committed_at)
SELECT id, operation_id, work_kind, file_id, source_root, source_path, destination_root,
     destination_path, transfer_mode, bytes_read, bytes_written, source_sha256,
     destination_sha256, sha256, state, verified_at, committed_at
FROM fileplace_publication_receipt_old;

ALTER TABLE fileplace_publication_receipt_new RENAME TO fileplace_publication_receipt;

-- Children naming a rebuilt parent spell the final table name again.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'client_config_old', 'client_config')
WHERE type = 'table' AND name IN (
    'client_config_credential', 'client_config_schema', 'client_config_capability',
    'client_config_saved_policy', 'selected_work', 'grab_intent');
UPDATE sqlite_schema SET sql = replace(sql, 'fileplace_file_operation_old', 'fileplace_file_operation')
WHERE type = 'table' AND name IN (
    'fileplace_effect_step', 'fileplace_bin_receipt', 'fileplace_publication_receipt',
    'library_publication_link', 'fileplace_publication_receipt_old');
UPDATE sqlite_schema SET sql = replace(sql, 'fileplace_publication_receipt_old', 'fileplace_publication_receipt')
WHERE type = 'table' AND name IN (
    'fileplace_publication_preservation', 'library_publication_link');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000004;

DROP TABLE fileplace_publication_receipt_old;
DROP TABLE fileplace_file_operation_old;
DROP TABLE client_config_old;

CREATE INDEX client_config_enabled ON client_config (enabled, id);
CREATE INDEX client_config_protocol_priority ON client_config (protocol, priority, id);

-- One durable handoff per accepted submission intent. The operation row is
-- the rooted physical ancestry; downstream_state stays unknown: a local
-- publication is never evidence a remote consumer accepted anything.
CREATE TABLE handoff (
    id                   INTEGER PRIMARY KEY CHECK (id > 0),
    revision             INTEGER NOT NULL CHECK (revision > 0),
    submission_intent_id INTEGER NOT NULL UNIQUE REFERENCES grab_intent (id) ON DELETE RESTRICT,
    operation_id         INTEGER NOT NULL UNIQUE REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    execution_id         INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    client_id            TEXT NOT NULL REFERENCES client_config (id) ON DELETE RESTRICT,
    kind                 TEXT NOT NULL CHECK (kind IN ('torrent', 'magnet')),
    payload_digest       TEXT NOT NULL CHECK (length(payload_digest) = 64 AND payload_digest NOT GLOB '*[^0-9a-f]*'),
    state                TEXT NOT NULL CHECK (state IN ('pending', 'staged', 'handed_off', 'unknown', 'reconciling', 'failed')),
    downstream_state     TEXT NOT NULL DEFAULT 'unknown' CHECK (downstream_state = 'unknown'),
    object_count         INTEGER NOT NULL CHECK (object_count BETWEEN 1 AND 2),
    reason               TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 4096),
    created_at           INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL
) STRICT;

CREATE TABLE handoff_object (
    handoff_id    INTEGER NOT NULL REFERENCES handoff (id) ON DELETE RESTRICT,
    ordinal       INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 1),
    relative_path TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 1024),
    sha256        TEXT NOT NULL CHECK (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    size_bytes    INTEGER NOT NULL CHECK (size_bytes >= 0),
    PRIMARY KEY (handoff_id, ordinal)
) STRICT;

-- The immutable local publication receipt. It records the historical
-- publish, never perpetual presence of the file.
CREATE TABLE handoff_receipt (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    handoff_id   INTEGER NOT NULL UNIQUE REFERENCES handoff (id) ON DELETE RESTRICT,
    operation_id INTEGER NOT NULL REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    sha256       TEXT NOT NULL CHECK (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*'),
    state        TEXT NOT NULL CHECK (state IN ('verified', 'unknown')),
    committed_at INTEGER NOT NULL
) STRICT;

CREATE INDEX handoff_state ON handoff (state, id);
CREATE INDEX handoff_client ON handoff (client_id, id);

-- +goose Down
-- Forward-only: no down migration.
