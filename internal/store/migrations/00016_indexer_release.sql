-- +goose Up
-- Configured indexer sources and the release records their searches produce.
-- The indexer configuration is the sole policy-value authority for its source
-- operations; the release body is the canonical retained value a later decision
-- consumes, never a narrowed transport DTO. Release cache rows keep the exact
-- source/query relationship they were observed under, so a rename or a later
-- configuration edit cannot reinterpret them.

CREATE TABLE indexer_config (
    id                   INTEGER PRIMARY KEY CHECK (id > 0),
    key                  TEXT NOT NULL UNIQUE CHECK (length(key) BETWEEN 1 AND 128),
    name                 TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 256),
    kind                 TEXT NOT NULL CHECK (kind IN ('newznab', 'torznab')),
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

CREATE INDEX indexer_config_enabled ON indexer_config (enabled, id);

-- The installation's one RSS setting. A value <= 0 disables the campaign; 1..9
-- is served as 10 and the maximum clamps above 500.
CREATE TABLE indexer_settings (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    rss_limit  INTEGER NOT NULL CHECK (rss_limit BETWEEN -1000 AND 1000),
    revision   INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

INSERT INTO indexer_settings (id, rss_limit, revision) VALUES (1, 30, 1);

-- The last admitted capability knowledge of a source. It is a snapshot of what
-- the source actually answered, not another writable catalogue: a later Test
-- replaces it whole at the next revision.
CREATE TABLE indexer_capability (
    source_id       INTEGER PRIMARY KEY REFERENCES indexer_config (id) ON DELETE CASCADE,
    revision        INTEGER NOT NULL CHECK (revision > 0),
    config_revision INTEGER NOT NULL CHECK (config_revision > 0),
    protocol        TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    representation  TEXT NOT NULL CHECK (representation IN ('newznab', 'torznab', 'rss')),
    page_limit      INTEGER CHECK (page_limit IS NULL OR page_limit BETWEEN 1 AND 1000),
    payload         TEXT NOT NULL CHECK (length(CAST(payload AS BLOB)) <= 65536 AND json_valid(payload)),
    tested_at       INTEGER NOT NULL
) STRICT;

-- Per-source health. A failed Test records failed and never enables; the config
-- row stays authoritative for whether the source may be used.
CREATE TABLE indexer_status (
    source_id           INTEGER PRIMARY KEY REFERENCES indexer_config (id) ON DELETE CASCADE,
    state               TEXT NOT NULL CHECK (state IN ('unknown', 'ok', 'failed', 'disabled')),
    reason              TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    config_revision     INTEGER NOT NULL CHECK (config_revision > 0),
    capability_revision INTEGER NOT NULL DEFAULT 0 CHECK (capability_revision >= 0),
    last_test_at        INTEGER,
    revision            INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

CREATE TABLE indexer_search (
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

CREATE INDEX indexer_search_state ON indexer_search (state, id);

CREATE TABLE indexer_campaign (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    source_id  INTEGER NOT NULL REFERENCES indexer_config (id) ON DELETE RESTRICT,
    kind       TEXT NOT NULL CHECK (kind IN ('rss', 'search')),
    cursor     TEXT NOT NULL DEFAULT '' CHECK (length(cursor) <= 4096),
    state      TEXT NOT NULL CHECK (state IN ('idle', 'running', 'complete', 'failed')),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    revision   INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

CREATE UNIQUE INDEX indexer_campaign_kind ON indexer_campaign (source_id, kind);

CREATE TABLE indexer_query (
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

CREATE INDEX indexer_query_search ON indexer_query (search_id, id);

-- One durable physical attempt. A reservation is committed immediately before
-- the exchange it authorizes; a crash after reservation leaves the token spent.
CREATE TABLE indexer_physical_attempt (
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

-- One sealed artifact a release points at. The spool locator is a rooted
-- relative name, never an absolute path; the row is reused by later streaming
-- owners rather than duplicated.
CREATE TABLE release_artifact (
    id             INTEGER PRIMARY KEY CHECK (id > 0),
    kind           TEXT NOT NULL CHECK (kind IN ('magnet', 'torrent', 'nzb')),
    sha256         TEXT CHECK (sha256 IS NULL OR (length(sha256) = 64 AND sha256 NOT GLOB '*[^0-9a-f]*')),
    infohash_v1    TEXT CHECK (infohash_v1 IS NULL OR length(infohash_v1) = 40),
    infohash_v2    TEXT CHECK (infohash_v2 IS NULL OR length(infohash_v2) = 64),
    size_bytes     INTEGER CHECK (size_bytes IS NULL OR size_bytes >= 0),
    expires_at     INTEGER,
    staging        TEXT NOT NULL DEFAULT 'validated' CHECK (staging IN ('staging', 'validated', 'unknown')),
    locator        TEXT NOT NULL DEFAULT '' CHECK (length(locator) <= 1024),
    decoded_length INTEGER CHECK (decoded_length IS NULL OR decoded_length >= 0),
    created_at     INTEGER NOT NULL
) STRICT;

CREATE TABLE release_cache (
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

CREATE INDEX release_cache_search ON release_cache (search_id, id);

-- One persisted outbound budget entry. The key is the digest of the charged
-- identity and kind, never the raw identity. A restart restores the token debt
-- and any live Retry-After hold before the first send.
CREATE TABLE outbound_budget (
    key          TEXT PRIMARY KEY CHECK (length(key) = 64 AND key NOT GLOB '*[^0-9a-f]*'),
    policy_kind  TEXT NOT NULL CHECK (policy_kind IN ('api', 'grab', 'host', 'ceiling', 'own')),
    configured   INTEGER NOT NULL CHECK (configured IN (0, 1)),
    rate_limit   REAL NOT NULL CHECK (rate_limit > 0),
    burst        INTEGER NOT NULL CHECK (burst > 0),
    tokens       REAL NOT NULL,
    last_used_ms INTEGER NOT NULL,
    hold_until_ms INTEGER NOT NULL,
    window_s     INTEGER NOT NULL DEFAULT 0 CHECK (window_s >= 0),
    revision     INTEGER NOT NULL DEFAULT 0 CHECK (revision >= 0),
    updated_at   INTEGER NOT NULL
) STRICT;

CREATE TABLE release_search_result (
    search_id  INTEGER NOT NULL REFERENCES indexer_search (id) ON DELETE CASCADE,
    release_id INTEGER NOT NULL REFERENCES release_cache (id) ON DELETE RESTRICT,
    position   INTEGER NOT NULL CHECK (position >= 0),
    PRIMARY KEY (search_id, release_id),
    UNIQUE (search_id, position)
) STRICT;

-- +goose Down
DROP TABLE release_search_result;
DROP TABLE outbound_budget;
DROP TABLE release_cache;
DROP TABLE release_artifact;
DROP TABLE indexer_physical_attempt;
DROP TABLE indexer_query;
DROP TABLE indexer_campaign;
DROP TABLE indexer_search;
DROP TABLE indexer_status;
DROP TABLE indexer_capability;
DROP TABLE indexer_config;
