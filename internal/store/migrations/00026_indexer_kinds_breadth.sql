-- +goose Up
-- The indexer kind and capability representation CHECKs widen to the full
-- provider inventory: newznab, torznab, btn, filelist, hdbit, ptp,
-- torrentpotato, fanzub, nyaa, torrentleech, iptorrents and rss. SQLite
-- cannot widen a CHECK in place, so the indexer configuration chain is
-- rebuilt with every row preserved, one table at a time from the parent
-- down: the old table renames aside (foreign keys naming it follow the
-- rename), its widened replacement is created spelling the final
-- foreign-key names - every parent it names has already taken its final
-- name by then - filled from the old table, and renamed into place. The
-- old tables drop only at the end, child-first, when no remaining old
-- table references a dropped one, so no cascade or restrict action can
-- fire on a row not yet copied. Foreign-key checks are deferred to the
-- commit, when every replacement carries the same ids the old tables had.

PRAGMA defer_foreign_keys = ON;

ALTER TABLE indexer_config RENAME TO indexer_config_old;

CREATE TABLE indexer_config_new (
    id                   INTEGER PRIMARY KEY CHECK (id > 0),
    key                  TEXT NOT NULL UNIQUE CHECK (length(key) BETWEEN 1 AND 128),
    name                 TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 256),
    kind                 TEXT NOT NULL CHECK (kind IN ('newznab', 'torznab', 'btn', 'filelist', 'hdbit', 'ptp', 'torrentpotato', 'fanzub', 'nyaa', 'torrentleech', 'iptorrents', 'rss')),
    base_url             TEXT NOT NULL CHECK (length(base_url) BETWEEN 1 AND 2048),
    api_path             TEXT NOT NULL DEFAULT '/api' CHECK (length(api_path) BETWEEN 1 AND 512),
    secret_id            INTEGER NOT NULL CHECK (secret_id > 0),
    enabled              INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    priority             INTEGER NOT NULL DEFAULT 5 CHECK (priority BETWEEN 1 AND 1000),
    config_revision      INTEGER NOT NULL CHECK (config_revision > 0),
    capability_revision  INTEGER NOT NULL DEFAULT 0 CHECK (capability_revision >= 0),
    api_limit            INTEGER NOT NULL CHECK (api_limit BETWEEN 1 AND 1000000),
    api_window_s         INTEGER NOT NULL CHECK (api_window_s BETWEEN 1 AND 604800),
    grab_limit           INTEGER NOT NULL CHECK (grab_limit BETWEEN 1 AND 1000000),
    grab_window_s        INTEGER NOT NULL CHECK (grab_window_s BETWEEN 1 AND 604800),
    created_at           INTEGER NOT NULL,
    updated_at           INTEGER NOT NULL
) STRICT;

INSERT INTO indexer_config_new
    (id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
SELECT id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at
FROM indexer_config_old;

ALTER TABLE indexer_config_new RENAME TO indexer_config;

ALTER TABLE indexer_capability RENAME TO indexer_capability_old;

CREATE TABLE indexer_capability_new (
    source_id       INTEGER PRIMARY KEY REFERENCES indexer_config (id) ON DELETE CASCADE,
    revision        INTEGER NOT NULL CHECK (revision > 0),
    config_revision INTEGER NOT NULL CHECK (config_revision > 0),
    protocol        TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    representation  TEXT NOT NULL CHECK (representation IN ('newznab', 'torznab', 'btn', 'filelist', 'hdbit', 'ptp', 'torrentpotato', 'fanzub', 'nyaa', 'torrentleech', 'iptorrents', 'rss')),
    page_limit      INTEGER CHECK (page_limit IS NULL OR page_limit BETWEEN 1 AND 1000),
    payload         TEXT NOT NULL CHECK (length(CAST(payload AS BLOB)) <= 65536 AND json_valid(payload)),
    tested_at       INTEGER NOT NULL
) STRICT;

INSERT INTO indexer_capability_new
    (source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
SELECT source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at
FROM indexer_capability_old;

ALTER TABLE indexer_capability_new RENAME TO indexer_capability;

ALTER TABLE indexer_status RENAME TO indexer_status_old;

CREATE TABLE indexer_status_new (
    source_id           INTEGER PRIMARY KEY REFERENCES indexer_config (id) ON DELETE CASCADE,
    state               TEXT NOT NULL CHECK (state IN ('unknown', 'ok', 'failed', 'disabled')),
    reason              TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    config_revision     INTEGER NOT NULL CHECK (config_revision > 0),
    capability_revision INTEGER NOT NULL DEFAULT 0 CHECK (capability_revision >= 0),
    last_test_at        INTEGER,
    revision            INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

INSERT INTO indexer_status_new
    (source_id, state, reason, config_revision, capability_revision, last_test_at, revision)
SELECT source_id, state, reason, config_revision, capability_revision, last_test_at, revision
FROM indexer_status_old;

ALTER TABLE indexer_status_new RENAME TO indexer_status;

ALTER TABLE indexer_search RENAME TO indexer_search_old;

CREATE TABLE indexer_search_new (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    source_id          INTEGER NOT NULL REFERENCES indexer_config (id) ON DELETE RESTRICT,
    mode               TEXT NOT NULL CHECK (mode IN ('automatic', 'interactive', 'rss')),
    state              TEXT NOT NULL CHECK (state IN ('accepted', 'running', 'partial', 'complete', 'unavailable', 'exhausted', 'cancelled', 'reconciling')),
    accepted_at        INTEGER NOT NULL,
    completed_queries  INTEGER NOT NULL DEFAULT 0 CHECK (completed_queries >= 0),
    total_queries      INTEGER NOT NULL DEFAULT 0 CHECK (total_queries >= 0),
    physical_reserved  INTEGER NOT NULL DEFAULT 0 CHECK (physical_reserved >= 0),
    physical_finished  INTEGER NOT NULL DEFAULT 0 CHECK (physical_finished >= 0),
    revision           INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

INSERT INTO indexer_search_new
    (id, source_id, mode, state, accepted_at, completed_queries, total_queries, physical_reserved, physical_finished, revision)
SELECT id, source_id, mode, state, accepted_at, completed_queries, total_queries, physical_reserved, physical_finished, revision
FROM indexer_search_old;

ALTER TABLE indexer_search_new RENAME TO indexer_search;

ALTER TABLE indexer_campaign RENAME TO indexer_campaign_old;

CREATE TABLE indexer_campaign_new (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    source_id  INTEGER NOT NULL REFERENCES indexer_config (id) ON DELETE RESTRICT,
    kind       TEXT NOT NULL CHECK (kind IN ('rss', 'search')),
    cursor     TEXT NOT NULL DEFAULT '' CHECK (length(cursor) <= 4096),
    state      TEXT NOT NULL CHECK (state IN ('idle', 'running', 'complete', 'failed')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    revision   INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

INSERT INTO indexer_campaign_new
    (id, source_id, kind, cursor, state, created_at, updated_at, revision)
SELECT id, source_id, kind, cursor, state, created_at, updated_at, revision
FROM indexer_campaign_old;

ALTER TABLE indexer_campaign_new RENAME TO indexer_campaign;

ALTER TABLE indexer_query RENAME TO indexer_query_old;

CREATE TABLE indexer_query_new (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    search_id    INTEGER NOT NULL REFERENCES indexer_search (id) ON DELETE CASCADE,
    campaign_id  INTEGER REFERENCES indexer_campaign (id) ON DELETE SET NULL,
    mode         TEXT NOT NULL CHECK (length(mode) BETWEEN 1 AND 32),
    query        TEXT NOT NULL CHECK (length(query) BETWEEN 1 AND 512),
    state        TEXT NOT NULL CHECK (state IN ('pending', 'in_flight', 'complete', 'unavailable', 'exhausted', 'cancelled')),
    physical_used INTEGER NOT NULL DEFAULT 0 CHECK (physical_used BETWEEN 0 AND 3),
    result_count INTEGER NOT NULL DEFAULT 0 CHECK (result_count >= 0),
    reason       TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    revision     INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

INSERT INTO indexer_query_new
    (id, search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision)
SELECT id, search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision
FROM indexer_query_old;

ALTER TABLE indexer_query_new RENAME TO indexer_query;

ALTER TABLE indexer_physical_attempt RENAME TO indexer_physical_attempt_old;

CREATE TABLE indexer_physical_attempt_new (
    id              INTEGER PRIMARY KEY CHECK (id > 0),
    query_id        INTEGER NOT NULL REFERENCES indexer_query (id) ON DELETE CASCADE,
    retry_ordinal   INTEGER NOT NULL CHECK (retry_ordinal BETWEEN 0 AND 3),
    state           TEXT NOT NULL CHECK (state IN ('reserved', 'sent', 'succeeded', 'failed', 'unknown')),
    reserved_at     INTEGER NOT NULL,
    sent_at         INTEGER,
    finished_at     INTEGER,
    outcome         TEXT NOT NULL DEFAULT '' CHECK (length(outcome) <= 64),
    response_digest TEXT CHECK (response_digest IS NULL OR (length(response_digest) = 64 AND response_digest NOT GLOB '*[^0-9a-f]*')),
    UNIQUE (query_id, retry_ordinal)
) STRICT;

INSERT INTO indexer_physical_attempt_new
    (id, query_id, retry_ordinal, state, reserved_at, sent_at, finished_at, outcome, response_digest)
SELECT id, query_id, retry_ordinal, state, reserved_at, sent_at, finished_at, outcome, response_digest
FROM indexer_physical_attempt_old;

ALTER TABLE indexer_physical_attempt_new RENAME TO indexer_physical_attempt;

ALTER TABLE release_cache RENAME TO release_cache_old;

CREATE TABLE release_cache_new (
    id          INTEGER PRIMARY KEY CHECK (id > 0),
    source_id   INTEGER NOT NULL REFERENCES indexer_config (id) ON DELETE RESTRICT,
    search_id   INTEGER REFERENCES indexer_search (id) ON DELETE SET NULL,
    query_id    INTEGER REFERENCES indexer_query (id) ON DELETE SET NULL,
    key         TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 256),
    revision    INTEGER NOT NULL CHECK (revision > 0),
    protocol    TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    name        TEXT NOT NULL CHECK (length(CAST(name AS BLOB)) BETWEEN 1 AND 4096),
    artifact_id INTEGER REFERENCES release_artifact (id) ON DELETE RESTRICT,
    body        TEXT NOT NULL CHECK (length(CAST(body AS BLOB)) <= 65536 AND json_valid(body)),
    created_at  INTEGER NOT NULL,
    UNIQUE (source_id, key)
) STRICT;

INSERT INTO release_cache_new
    (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
SELECT id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at
FROM release_cache_old;

ALTER TABLE release_cache_new RENAME TO release_cache;

ALTER TABLE release_search_result RENAME TO release_search_result_old;

CREATE TABLE release_search_result_new (
    search_id  INTEGER NOT NULL REFERENCES indexer_search (id) ON DELETE CASCADE,
    release_id INTEGER NOT NULL REFERENCES release_cache (id) ON DELETE RESTRICT,
    position   INTEGER NOT NULL CHECK (position >= 0),
    PRIMARY KEY (search_id, release_id),
    UNIQUE (search_id, position)
) STRICT;

INSERT INTO release_search_result_new
    (search_id, release_id, position)
SELECT search_id, release_id, position
FROM release_search_result_old;
-- The grab tables name the rebuilt parents in their foreign keys, and each
-- rename above rewrote those names to the old tables. Restoring the final
-- names in the stored definitions (the 00013 precedent) keeps every grab
-- row and foreign key exactly as it was, under the widened parents.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(replace(replace(sql,
    'indexer_search_old', 'indexer_search'),
    'indexer_query_old', 'indexer_query'),
    'release_cache_old', 'release_cache')
WHERE type = 'table' AND name IN ('grab_selection', 'selected_work', 'grab_intent');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000003;


ALTER TABLE release_search_result_new RENAME TO release_search_result;

DROP TABLE release_search_result_old;
DROP TABLE indexer_physical_attempt_old;
DROP TABLE indexer_query_old;
DROP TABLE release_cache_old;
DROP TABLE indexer_campaign_old;
DROP TABLE indexer_search_old;
DROP TABLE indexer_status_old;
DROP TABLE indexer_capability_old;
DROP TABLE indexer_config_old;

CREATE INDEX indexer_config_enabled ON indexer_config (enabled, id);
CREATE INDEX indexer_search_state ON indexer_search (state, id);
CREATE UNIQUE INDEX indexer_campaign_kind ON indexer_campaign (source_id, kind);
CREATE INDEX indexer_query_search ON indexer_query (search_id, id);
CREATE INDEX release_cache_search ON release_cache (search_id, id);

-- +goose Down
-- Forward-only: the widened kind and representation values stay admitted.
