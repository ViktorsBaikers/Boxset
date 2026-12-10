-- +goose Up
-- Canonical series authority and episode identity. A series episode is its
-- canonical id; season/number are one recorded coordinate, never an identity.
-- Provider links and observations carry a separately readable routing and
-- eligibility header so a payload is read only after current admission. The
-- episode and slot_episode rows are rebuilt in place to preserve every id and
-- relationship; legacy date-only air rows without a retained civil date become
-- unknown rather than an invented date.

PRAGMA defer_foreign_keys = ON;

CREATE TABLE series_authority (
    title_id          INTEGER PRIMARY KEY REFERENCES title (id) ON DELETE CASCADE,
    revision          INTEGER NOT NULL CHECK (revision > 0),
    state             TEXT NOT NULL CHECK (state IN ('legacy_unverified', 'active', 'review')),
    selected_provider TEXT CHECK (selected_provider IS NULL OR selected_provider IN ('tvdb', 'tmdb')),
    selected_order    TEXT CHECK (selected_order IS NULL OR selected_order IN ('tvdb_aired', 'tmdb_default')),
    mapping_revision  INTEGER NOT NULL CHECK (mapping_revision > 0),
    source_health     TEXT NOT NULL CHECK (json_valid(source_health) AND length(CAST(source_health AS BLOB)) <= 4096),
    CHECK ((state = 'active') = (selected_provider IS NOT NULL AND selected_order IS NOT NULL))
) STRICT;

-- One provider correspondence of a canonical series. The original source
-- payload is read only after the header columns pass current admission.
CREATE TABLE series_provider_link (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    title_id                INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    provider                TEXT NOT NULL CHECK (provider IN ('tvdb', 'tmdb')),
    provider_id             TEXT NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 256),
    verified_at             INTEGER CHECK (verified_at IS NULL OR verified_at >= 0),
    payload                 TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 65536),
    origin                  TEXT NOT NULL CHECK (origin IN ('independent', 'source', 'unclassified')),
    admission_ref           TEXT CHECK (admission_ref IS NULL OR length(admission_ref) BETWEEN 1 AND 128),
    admission_revision      INTEGER CHECK (admission_revision IS NULL OR admission_revision > 0),
    access_partition_digest TEXT CHECK (access_partition_digest IS NULL OR (length(access_partition_digest) = 64 AND access_partition_digest NOT GLOB '*[^0-9a-f]*')),
    configuration_revision  INTEGER CHECK (configuration_revision IS NULL OR configuration_revision > 0),
    eligibility             TEXT NOT NULL CHECK (eligibility IN ('current', 'unknown', 'expired', 'terminated')),
    eligibility_revision    INTEGER NOT NULL CHECK (eligibility_revision > 0),
    acquired_at             INTEGER CHECK (acquired_at IS NULL OR acquired_at >= 0),
    expires_at              INTEGER CHECK (expires_at IS NULL OR expires_at >= 0),
    retention_due_at        INTEGER CHECK (retention_due_at IS NULL OR retention_due_at >= 0),
    CHECK (NOT (origin = 'unclassified' AND eligibility = 'current')),
    CHECK (expires_at IS NULL OR acquired_at IS NULL OR expires_at >= acquired_at),
    CHECK (retention_due_at IS NULL OR acquired_at IS NULL OR retention_due_at >= acquired_at),
    UNIQUE (id, title_id),
    UNIQUE (title_id, provider, provider_id)
) STRICT;

CREATE INDEX series_provider_link_header ON series_provider_link (title_id, eligibility, id);
CREATE INDEX series_provider_link_due ON series_provider_link (eligibility, expires_at, id);

-- One verified provider episode identity. Identity is the provider pair plus
-- the canonical episode; equal coordinates never establish a link.
CREATE TABLE episode_provider_link (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    title_id                INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    episode_id              INTEGER NOT NULL,
    provider                TEXT NOT NULL CHECK (provider IN ('tvdb', 'tmdb')),
    provider_id             TEXT NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 256),
    verified_at             INTEGER CHECK (verified_at IS NULL OR verified_at >= 0),
    payload                 TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 65536),
    origin                  TEXT NOT NULL CHECK (origin IN ('independent', 'source', 'unclassified')),
    admission_ref           TEXT CHECK (admission_ref IS NULL OR length(admission_ref) BETWEEN 1 AND 128),
    admission_revision      INTEGER CHECK (admission_revision IS NULL OR admission_revision > 0),
    access_partition_digest TEXT CHECK (access_partition_digest IS NULL OR (length(access_partition_digest) = 64 AND access_partition_digest NOT GLOB '*[^0-9a-f]*')),
    configuration_revision  INTEGER CHECK (configuration_revision IS NULL OR configuration_revision > 0),
    eligibility             TEXT NOT NULL CHECK (eligibility IN ('current', 'unknown', 'expired', 'terminated')),
    eligibility_revision    INTEGER NOT NULL CHECK (eligibility_revision > 0),
    acquired_at             INTEGER CHECK (acquired_at IS NULL OR acquired_at >= 0),
    expires_at              INTEGER CHECK (expires_at IS NULL OR expires_at >= 0),
    retention_due_at        INTEGER CHECK (retention_due_at IS NULL OR retention_due_at >= 0),
    CHECK (NOT (origin = 'unclassified' AND eligibility = 'current')),
    CHECK (expires_at IS NULL OR acquired_at IS NULL OR expires_at >= acquired_at),
    CHECK (retention_due_at IS NULL OR acquired_at IS NULL OR retention_due_at >= acquired_at),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    UNIQUE (id, title_id),
    UNIQUE (title_id, provider, provider_id),
    UNIQUE (episode_id, provider, provider_id)
) STRICT;

CREATE INDEX episode_provider_link_header ON episode_provider_link (episode_id, eligibility, id);
CREATE INDEX episode_provider_link_due ON episode_provider_link (eligibility, expires_at, id);

-- One accepted source episode observation. The composite key names the exact
-- canonical episode of the title. The Air union is independent of the header:
-- an unavailable observation has unknown precision and no evidence scalars.
CREATE TABLE episode_metadata_observation (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    title_id                INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    episode_id              INTEGER NOT NULL,
    provider                TEXT NOT NULL CHECK (provider IN ('tvdb', 'tmdb')),
    provider_id             TEXT NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 256),
    air_precision           TEXT NOT NULL CHECK (air_precision IN ('unknown', 'date', 'instant')),
    air_source_date         TEXT CHECK (air_source_date IS NULL OR air_source_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]'),
    air_utc_seconds         INTEGER,
    air_source_zone         TEXT CHECK (air_source_zone IS NULL OR length(air_source_zone) BETWEEN 1 AND 128),
    air_committed_at        INTEGER CHECK (air_committed_at IS NULL OR air_committed_at >= 0),
    selected_status         TEXT CHECK (selected_status IS NULL OR selected_status IN ('confirmed', 'tentative')),
    premiere                INTEGER CHECK (premiere IS NULL OR premiere IN (0, 1)),
    finale                  INTEGER CHECK (finale IS NULL OR finale IN (0, 1)),
    special                 INTEGER CHECK (special IS NULL OR special IN (0, 1)),
    classification          TEXT CHECK (classification IS NULL OR (json_valid(classification) AND length(CAST(classification AS BLOB)) <= 65536)),
    payload                 TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 65536),
    origin                  TEXT NOT NULL CHECK (origin IN ('independent', 'source', 'unclassified')),
    admission_ref           TEXT CHECK (admission_ref IS NULL OR length(admission_ref) BETWEEN 1 AND 128),
    admission_revision      INTEGER CHECK (admission_revision IS NULL OR admission_revision > 0),
    access_partition_digest TEXT CHECK (access_partition_digest IS NULL OR (length(access_partition_digest) = 64 AND access_partition_digest NOT GLOB '*[^0-9a-f]*')),
    configuration_revision  INTEGER CHECK (configuration_revision IS NULL OR configuration_revision > 0),
    eligibility             TEXT NOT NULL CHECK (eligibility IN ('current', 'unknown', 'expired', 'terminated')),
    eligibility_revision    INTEGER NOT NULL CHECK (eligibility_revision > 0),
    acquired_at             INTEGER CHECK (acquired_at IS NULL OR acquired_at >= 0),
    expires_at              INTEGER CHECK (expires_at IS NULL OR expires_at >= 0),
    retention_due_at        INTEGER CHECK (retention_due_at IS NULL OR retention_due_at >= 0),
    CHECK (NOT (origin = 'unclassified' AND eligibility = 'current')),
    CHECK (expires_at IS NULL OR acquired_at IS NULL OR expires_at >= acquired_at),
    CHECK (retention_due_at IS NULL OR acquired_at IS NULL OR retention_due_at >= acquired_at),
    CHECK ((air_precision = 'unknown' AND air_source_date IS NULL AND air_utc_seconds IS NULL)
        OR (air_precision = 'date' AND air_source_date IS NOT NULL AND air_utc_seconds IS NULL)
        OR (air_precision = 'instant' AND air_utc_seconds IS NOT NULL)),
    CHECK ((selected_status IS NOT NULL AND premiere IS NOT NULL AND finale IS NOT NULL AND special IS NOT NULL)
        OR (selected_status IS NULL AND premiere IS NULL AND finale IS NULL AND special IS NULL)),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    UNIQUE (id, revision, episode_id, title_id)
) STRICT;

CREATE INDEX episode_metadata_observation_header ON episode_metadata_observation (episode_id, eligibility, id);
CREATE INDEX episode_metadata_observation_due ON episode_metadata_observation (eligibility, expires_at, id);

-- Canonical episodes carry the accepted Air scalar and the exact accepted
-- observation. The observation relation is deferred because the observation
-- itself names the episode.
ALTER TABLE episode ADD COLUMN revision INTEGER NOT NULL DEFAULT 1 CHECK (revision > 0);
ALTER TABLE episode ADD COLUMN air_source_date TEXT CHECK (air_source_date IS NULL OR air_source_date GLOB '[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]');
ALTER TABLE episode ADD COLUMN air_source_zone TEXT CHECK (air_source_zone IS NULL OR length(air_source_zone) BETWEEN 1 AND 128);
ALTER TABLE episode ADD COLUMN air_observation_id INTEGER;
ALTER TABLE episode ADD COLUMN air_observation_revision INTEGER CHECK (air_observation_revision IS NULL OR air_observation_revision > 0);
ALTER TABLE episode ADD COLUMN air_committed_at INTEGER CHECK (air_committed_at IS NULL OR air_committed_at >= 0);

-- A legacy date without a retained civil date is unknown, not an invented day.
UPDATE episode SET air_precision = 'unknown', air_utc = NULL WHERE air_precision = 'date';

-- Trigger enforcement of the declared episode-air observation relation. The
-- table rebuild that would carry the composite FK would cascade-delete the
-- child rows under foreign_keys=ON, so the exact same-title/same-episode/
-- same-revision relation is enforced here and exercised by the migration test.
-- +goose StatementBegin
CREATE TRIGGER episode_air_observation_ai BEFORE INSERT ON episode
WHEN NEW.air_observation_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM episode_metadata_observation o
    WHERE o.id = NEW.air_observation_id AND o.revision = NEW.air_observation_revision
      AND o.episode_id = NEW.id AND o.title_id = NEW.title_id)
BEGIN
    SELECT RAISE(ABORT, 'episode air observation mismatch');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER episode_air_observation_au BEFORE UPDATE OF air_observation_id, air_observation_revision ON episode
WHEN NEW.air_observation_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM episode_metadata_observation o
    WHERE o.id = NEW.air_observation_id AND o.revision = NEW.air_observation_revision
      AND o.episode_id = NEW.id AND o.title_id = NEW.title_id)
BEGIN
    SELECT RAISE(ABORT, 'episode air observation mismatch');
END;
-- +goose StatementEnd

DROP INDEX slot_episode_by_ord;
DROP INDEX slot_episode_live;
DROP INDEX slot_episode_next_unaired;
DROP INDEX slot_episode_airing;
CREATE INDEX slot_episode_by_ord ON slot_episode (slot_id, ord, episode_id);
CREATE INDEX slot_episode_live ON slot_episode (slot_id, ord, episode_id) WHERE state = 'live';
CREATE INDEX slot_episode_next_unaired ON slot_episode (slot_id, ord, episode_id) WHERE state = 'unaired' AND monitored = 1;
CREATE INDEX slot_episode_airing ON slot_episode (slot_id, air_utc, episode_id) WHERE state = 'unaired' AND air_utc IS NOT NULL;

CREATE INDEX episode_provider_link_identity ON episode_provider_link (provider, provider_id, title_id)
    WHERE eligibility = 'current';

-- library_target points at the same title as the episode/part it names.
-- +goose StatementBegin
CREATE TRIGGER library_target_episode_ai BEFORE INSERT ON library_target
WHEN NEW.episode_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM episode WHERE id = NEW.episode_id AND title_id = NEW.title_id)
BEGIN
    SELECT RAISE(ABORT, 'library target episode title mismatch');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER library_target_part_ai BEFORE INSERT ON library_target
WHEN NEW.required_part_id IS NOT NULL AND NOT EXISTS (
    SELECT 1 FROM episode_required_part p
    WHERE p.id = NEW.required_part_id AND p.episode_id = NEW.episode_id AND p.title_id = NEW.title_id)
BEGIN
    SELECT RAISE(ABORT, 'library target part mismatch');
END;
-- +goose StatementEnd

-- One recorded coordinate of a canonical episode under one authority and
-- mapping revision. Only the active coordinate answers a coordinate lookup.
CREATE TABLE episode_coordinate (
    episode_id        INTEGER NOT NULL,
    title_id          INTEGER NOT NULL,
    authority_revision INTEGER NOT NULL CHECK (authority_revision > 0),
    mapping_revision  INTEGER NOT NULL CHECK (mapping_revision > 0),
    season            INTEGER NOT NULL CHECK (season >= 0),
    number            INTEGER NOT NULL CHECK (number >= 0),
    active            INTEGER NOT NULL CHECK (active IN (0, 1)),
    PRIMARY KEY (episode_id, authority_revision, mapping_revision),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE
) STRICT;

CREATE UNIQUE INDEX episode_coordinate_active_key ON episode_coordinate (title_id, authority_revision, season, number) WHERE active = 1;
CREATE INDEX episode_coordinate_by_episode ON episode_coordinate (episode_id, mapping_revision);
CREATE INDEX episode_coordinate_by_authority ON episode_coordinate (title_id, authority_revision, active);

-- One canonical required part of an episode.
CREATE TABLE episode_required_part (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    title_id   INTEGER NOT NULL,
    episode_id INTEGER NOT NULL,
    revision   INTEGER NOT NULL CHECK (revision > 0),
    label      TEXT NOT NULL CHECK (length(label) BETWEEN 1 AND 128),
    evidence   TEXT NOT NULL CHECK (json_valid(evidence) AND length(CAST(evidence AS BLOB)) <= 16384),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    UNIQUE (id, episode_id, title_id),
    UNIQUE (episode_id, label)
) STRICT;

CREATE INDEX episode_required_part_by_episode ON episode_required_part (episode_id, id);

CREATE TABLE episode_requirement (
    episode_id      INTEGER PRIMARY KEY,
    title_id        INTEGER NOT NULL,
    mapping_revision INTEGER NOT NULL CHECK (mapping_revision > 0),
    knowledge       TEXT NOT NULL CHECK (knowledge IN ('known', 'unknown')),
    revision        INTEGER NOT NULL CHECK (revision > 0),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX episode_requirement_by_mapping ON episode_requirement (mapping_revision, episode_id);

-- Immutable series operations. The finite action literal is stored at
-- acceptance; no read infers it from the caller or the newest operation.
CREATE TABLE series_operation (
    id          INTEGER PRIMARY KEY CHECK (id > 0),
    revision    INTEGER NOT NULL CHECK (revision > 0),
    title_id    INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    slot_id     INTEGER,
    action      TEXT NOT NULL CHECK (action IN (
        'series_initialize.associate',
        'series_scope.membership',
        'series_mapping.prepare',
        'series_mapping.apply',
        'series_follow.dispatch',
        'series_missing.find')),
    state       TEXT NOT NULL CHECK (state IN ('pending', 'running', 'reconciling', 'succeeded', 'failed', 'review')),
    applied     INTEGER NOT NULL CHECK (applied >= 0),
    total       INTEGER NOT NULL CHECK (total >= 0),
    reason      TEXT CHECK (reason IS NULL OR length(reason) <= 64),
    request_id  TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    UNIQUE (id, title_id),
    UNIQUE (title_id, request_id, action),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX series_operation_request ON series_operation (title_id, request_id);
CREATE INDEX series_operation_state ON series_operation (state, id);

-- Accepted metadata observation roots. Each retains the same separately
-- readable header as a provider link; the payload is not read before it passes.
CREATE TABLE series_metadata_observation (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    title_id                INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    payload                 TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 1048576),
    origin                  TEXT NOT NULL CHECK (origin IN ('independent', 'source', 'unclassified')),
    admission_ref           TEXT CHECK (admission_ref IS NULL OR length(admission_ref) BETWEEN 1 AND 128),
    admission_revision      INTEGER CHECK (admission_revision IS NULL OR admission_revision > 0),
    access_partition_digest TEXT CHECK (access_partition_digest IS NULL OR (length(access_partition_digest) = 64 AND access_partition_digest NOT GLOB '*[^0-9a-f]*')),
    configuration_revision  INTEGER CHECK (configuration_revision IS NULL OR configuration_revision > 0),
    eligibility             TEXT NOT NULL CHECK (eligibility IN ('current', 'unknown', 'expired', 'terminated')),
    eligibility_revision    INTEGER NOT NULL CHECK (eligibility_revision > 0),
    acquired_at             INTEGER CHECK (acquired_at IS NULL OR acquired_at >= 0),
    expires_at              INTEGER CHECK (expires_at IS NULL OR expires_at >= 0),
    retention_due_at        INTEGER CHECK (retention_due_at IS NULL OR retention_due_at >= 0),
    CHECK (NOT (origin = 'unclassified' AND eligibility = 'current')),
    CHECK (expires_at IS NULL OR acquired_at IS NULL OR expires_at >= acquired_at),
    CHECK (retention_due_at IS NULL OR acquired_at IS NULL OR retention_due_at >= acquired_at),
    UNIQUE (id, revision, title_id)
) STRICT;

CREATE TABLE season_metadata_observation (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    title_id                INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    season                  INTEGER NOT NULL CHECK (season BETWEEN 0 AND 9999),
    payload                 TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 1048576),
    origin                  TEXT NOT NULL CHECK (origin IN ('independent', 'source', 'unclassified')),
    admission_ref           TEXT CHECK (admission_ref IS NULL OR length(admission_ref) BETWEEN 1 AND 128),
    admission_revision      INTEGER CHECK (admission_revision IS NULL OR admission_revision > 0),
    access_partition_digest TEXT CHECK (access_partition_digest IS NULL OR (length(access_partition_digest) = 64 AND access_partition_digest NOT GLOB '*[^0-9a-f]*')),
    configuration_revision  INTEGER CHECK (configuration_revision IS NULL OR configuration_revision > 0),
    eligibility             TEXT NOT NULL CHECK (eligibility IN ('current', 'unknown', 'expired', 'terminated')),
    eligibility_revision    INTEGER NOT NULL CHECK (eligibility_revision > 0),
    acquired_at             INTEGER CHECK (acquired_at IS NULL OR acquired_at >= 0),
    expires_at              INTEGER CHECK (expires_at IS NULL OR expires_at >= 0),
    retention_due_at        INTEGER CHECK (retention_due_at IS NULL OR retention_due_at >= 0),
    CHECK (NOT (origin = 'unclassified' AND eligibility = 'current')),
    CHECK (expires_at IS NULL OR acquired_at IS NULL OR expires_at >= acquired_at),
    CHECK (retention_due_at IS NULL OR acquired_at IS NULL OR retention_due_at >= acquired_at),
    UNIQUE (id, revision, title_id, season)
) STRICT;

CREATE TABLE series_metadata_active (
    title_id       INTEGER PRIMARY KEY REFERENCES title (id) ON DELETE CASCADE,
    observation_id INTEGER NOT NULL,
    observation_revision INTEGER NOT NULL CHECK (observation_revision > 0),
    FOREIGN KEY (observation_id, observation_revision, title_id) REFERENCES series_metadata_observation (id, revision, title_id) ON DELETE CASCADE
) STRICT;

CREATE TABLE season_metadata_active (
    title_id       INTEGER NOT NULL,
    season         INTEGER NOT NULL CHECK (season BETWEEN 0 AND 9999),
    observation_id INTEGER NOT NULL,
    observation_revision INTEGER NOT NULL CHECK (observation_revision > 0),
    PRIMARY KEY (title_id, season),
    FOREIGN KEY (observation_id, observation_revision, title_id, season) REFERENCES season_metadata_observation (id, revision, title_id, season) ON DELETE CASCADE
) STRICT;

CREATE TABLE episode_metadata_active (
    episode_id     INTEGER PRIMARY KEY,
    title_id       INTEGER NOT NULL,
    observation_id INTEGER NOT NULL,
    observation_revision INTEGER NOT NULL CHECK (observation_revision > 0),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (observation_id, observation_revision, episode_id, title_id) REFERENCES episode_metadata_observation (id, revision, episode_id, title_id) ON DELETE CASCADE
) STRICT;

-- Durable enumeration runs and their accepted pages. A run is complete only
-- after adapter-owned terminal evidence covers every required season/page.
CREATE TABLE series_enumeration (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    title_id                INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    provider                TEXT NOT NULL CHECK (provider IN ('tvdb', 'tmdb')),
    provider_id             TEXT NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 256),
    requested_order         TEXT NOT NULL CHECK (requested_order IN ('tvdb_aired', 'tmdb_default')),
    configuration_revision  INTEGER NOT NULL CHECK (configuration_revision > 0),
    started_at              INTEGER NOT NULL,
    checkpoint              TEXT CHECK (checkpoint IS NULL OR length(checkpoint) BETWEEN 1 AND 128),
    state                   TEXT NOT NULL CHECK (state IN ('staging', 'complete', 'partial', 'unavailable', 'review')),
    accepted_pages          INTEGER NOT NULL CHECK (accepted_pages BETWEEN 0 AND 100000),
    accepted_episodes       INTEGER NOT NULL CHECK (accepted_episodes BETWEEN 0 AND 1000000),
    encoded_bytes           INTEGER NOT NULL CHECK (encoded_bytes BETWEEN 0 AND 268435456),
    digest                  TEXT CHECK (digest IS NULL OR (length(digest) = 64 AND digest NOT GLOB '*[^0-9a-f]*')),
    terminal_evidence       TEXT CHECK (terminal_evidence IS NULL OR json_valid(terminal_evidence)),
    UNIQUE (id, revision),
    UNIQUE (id, revision, title_id)
) STRICT;

CREATE TABLE series_enumeration_page (
    enumeration_id         INTEGER NOT NULL,
    enumeration_revision   INTEGER NOT NULL CHECK (enumeration_revision > 0),
    ordinal                INTEGER NOT NULL CHECK (ordinal >= 0),
    request_token_digest   TEXT NOT NULL CHECK (length(request_token_digest) = 64),
    response_digest        TEXT NOT NULL CHECK (length(response_digest) = 64),
    provider_revision      TEXT CHECK (provider_revision IS NULL OR length(provider_revision) BETWEEN 1 AND 128),
    next_token_digest      TEXT CHECK (next_token_digest IS NULL OR length(next_token_digest) = 64),
    identity_set           TEXT NOT NULL CHECK (json_valid(identity_set) AND length(CAST(identity_set AS BLOB)) <= 1048576),
    PRIMARY KEY (enumeration_id, enumeration_revision, ordinal),
    FOREIGN KEY (enumeration_id, enumeration_revision) REFERENCES series_enumeration (id, revision) ON DELETE CASCADE
) STRICT;

CREATE TABLE mapping_generation (
    id                    INTEGER PRIMARY KEY CHECK (id > 0),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    title_id              INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    base_authority_revision INTEGER NOT NULL CHECK (base_authority_revision > 0),
    base_mapping_revision INTEGER NOT NULL CHECK (base_mapping_revision > 0),
    source_digest         TEXT NOT NULL CHECK (length(source_digest) = 64),
    active                INTEGER NOT NULL CHECK (active IN (0, 1)),
    prepare_operation_id  INTEGER,
    UNIQUE (id, revision),
    UNIQUE (id, revision, title_id),
    FOREIGN KEY (prepare_operation_id, title_id) REFERENCES series_operation (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE UNIQUE INDEX mapping_generation_active ON mapping_generation (title_id) WHERE active = 1;
CREATE INDEX mapping_generation_operation ON mapping_generation (prepare_operation_id) WHERE prepare_operation_id IS NOT NULL;

CREATE TABLE mapping_entry (
    generation_id      INTEGER NOT NULL,
    generation_revision INTEGER NOT NULL CHECK (generation_revision > 0),
    id                 INTEGER NOT NULL CHECK (id > 0),
    ordinal            INTEGER NOT NULL CHECK (ordinal >= 0),
    disposition        TEXT NOT NULL CHECK (disposition IN ('matched', 'new', 'ambiguous', 'removed')),
    evidence           TEXT NOT NULL CHECK (json_valid(evidence)),
    PRIMARY KEY (generation_id, generation_revision, id),
    FOREIGN KEY (generation_id, generation_revision) REFERENCES mapping_generation (id, revision) ON DELETE CASCADE
) STRICT;

CREATE INDEX mapping_entry_page ON mapping_entry (generation_id, generation_revision, ordinal, id);

CREATE TABLE mapping_decision (
    generation_id      INTEGER NOT NULL,
    generation_revision INTEGER NOT NULL CHECK (generation_revision > 0),
    entry_id           INTEGER NOT NULL,
    decision           TEXT NOT NULL CHECK (decision IN ('pending', 'retain', 'accept', 'reject')),
    decided_at         INTEGER NOT NULL,
    PRIMARY KEY (generation_id, generation_revision, entry_id),
    FOREIGN KEY (generation_id, generation_revision, entry_id) REFERENCES mapping_entry (generation_id, generation_revision, id) ON DELETE CASCADE
) STRICT;

-- Per-slot scope policy and the frozen preview body/membership.
CREATE TABLE series_scope_policy (
    title_id             INTEGER NOT NULL,
    slot_id              INTEGER NOT NULL,
    revision             INTEGER NOT NULL CHECK (revision > 0),
    preset               TEXT NOT NULL CHECK (preset IN ('all', 'future', 'missing', 'existing', 'first_season', 'latest_season', 'pilot', 'none')),
    desired_set_revision INTEGER NOT NULL CHECK (desired_set_revision > 0),
    future_rule          TEXT NOT NULL CHECK (json_valid(future_rule)),
    follow               TEXT NOT NULL CHECK (follow IN ('enabled', 'paused', 'stopped')),
    stop_reason          TEXT CHECK (stop_reason IS NULL OR length(stop_reason) <= 64),
    PRIMARY KEY (title_id, slot_id),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE CASCADE,
    CHECK ((follow = 'stopped') = (stop_reason IS NOT NULL))
) STRICT;

CREATE TABLE scope_operation (
    id          INTEGER PRIMARY KEY CHECK (id > 0),
    revision    INTEGER NOT NULL CHECK (revision > 0),
    title_id    INTEGER NOT NULL,
    slot_id     INTEGER NOT NULL,
    payload     TEXT NOT NULL CHECK (json_valid(payload) AND length(CAST(payload AS BLOB)) <= 1048576),
    selected_count INTEGER NOT NULL CHECK (selected_count BETWEEN 0 AND 1000000),
    selected_digest TEXT NOT NULL CHECK (length(selected_digest) = 64),
    sealed      INTEGER NOT NULL CHECK (sealed IN (0, 1)),
    UNIQUE (id, revision),
    UNIQUE (id, revision, title_id, slot_id),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE scope_operation_item (
    operation_id       INTEGER NOT NULL,
    operation_revision INTEGER NOT NULL CHECK (operation_revision > 0),
    title_id           INTEGER NOT NULL,
    slot_id            INTEGER NOT NULL,
    ordinal            INTEGER NOT NULL CHECK (ordinal >= 0),
    episode_id         INTEGER NOT NULL,
    PRIMARY KEY (operation_id, operation_revision, ordinal),
    FOREIGN KEY (operation_id, operation_revision, title_id, slot_id) REFERENCES scope_operation (id, revision, title_id, slot_id) ON DELETE CASCADE,
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX scope_operation_item_page ON scope_operation_item (operation_id, operation_revision, episode_id);
-- +goose StatementBegin
CREATE TRIGGER scope_operation_item_sealed_ai BEFORE INSERT ON scope_operation_item
WHEN (SELECT sealed FROM scope_operation
      WHERE id = NEW.operation_id AND revision = NEW.operation_revision) = 1
BEGIN
    SELECT RAISE(ABORT, 'scope preview sealed');
END;
-- +goose StatementEnd


CREATE TABLE series_follow_work (
    id                INTEGER PRIMARY KEY CHECK (id > 0),
    revision          INTEGER NOT NULL CHECK (revision > 0),
    scope_id          INTEGER NOT NULL CHECK (scope_id > 0),
    scope_revision    INTEGER NOT NULL CHECK (scope_revision > 0),
    title_id          INTEGER NOT NULL,
    slot_id           INTEGER NOT NULL,
    mapping_revision  INTEGER NOT NULL CHECK (mapping_revision > 0),
    occurrence        TEXT NOT NULL CHECK (length(occurrence) = 32 AND occurrence NOT GLOB '*[^0-9a-f]*'),
    search_id         INTEGER CHECK (search_id IS NULL OR search_id > 0),
    state             TEXT NOT NULL CHECK (state IN ('due', 'accepted', 'running', 'reconciling', 'complete', 'unavailable', 'exhausted', 'review')),
    reason            TEXT CHECK (reason IS NULL OR length(reason) <= 64),
    next_due_at       INTEGER,
    FOREIGN KEY (scope_id, scope_revision) REFERENCES scope_operation (id, revision) ON DELETE RESTRICT,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT,
    UNIQUE (scope_id, scope_revision, occurrence)
) STRICT;

CREATE INDEX series_follow_due ON series_follow_work (state, next_due_at, id);
CREATE INDEX series_follow_occurrence ON series_follow_work (occurrence, id);

CREATE TABLE episode_file_part (
    episode_id       INTEGER NOT NULL,
    title_id         INTEGER NOT NULL,
    required_part_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    file_id          INTEGER NOT NULL CHECK (file_id > 0),
    publication_receipt_ref TEXT NOT NULL CHECK (length(publication_receipt_ref) BETWEEN 1 AND 128),
    selection_member_ref TEXT NOT NULL CHECK (length(selection_member_ref) BETWEEN 1 AND 128),
    mapping_revision INTEGER NOT NULL CHECK (mapping_revision > 0),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    PRIMARY KEY (episode_id, required_part_id, slot_id),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (required_part_id, episode_id, title_id) REFERENCES episode_required_part (id, episode_id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX episode_file_part_by_episode_slot ON episode_file_part (episode_id, slot_id, required_part_id);
CREATE INDEX episode_file_part_by_file ON episode_file_part (file_id, episode_id);

-- The stored Wanted projection for one canonical episode and slot. Air is the
-- observed-or-unavailable union; a source-only expiry never drops the row.
CREATE TABLE series_wanted_projection (
    title_id       INTEGER NOT NULL,
    slot_id        INTEGER NOT NULL,
    episode_id     INTEGER NOT NULL,
    row_revision   INTEGER NOT NULL CHECK (row_revision > 0),
    air_precision  TEXT NOT NULL CHECK (air_precision IN ('unknown', 'date', 'instant')),
    air_source_date TEXT,
    air_utc_seconds INTEGER,
    air_source_zone TEXT,
    desired        INTEGER NOT NULL CHECK (desired IN (0, 1)),
    available      INTEGER NOT NULL CHECK (available IN (0, 1)),
    remaining      INTEGER NOT NULL CHECK (remaining IN (0, 1)),
    state          TEXT NOT NULL CHECK (state IN ('unmonitored', 'unknown_air', 'unaired', 'missing', 'grabbing', 'partial', 'available', 'upgrade', 'blocked')),
    reason         TEXT CHECK (reason IS NULL OR length(reason) <= 64),
    PRIMARY KEY (title_id, slot_id, episode_id),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE CASCADE,
    CHECK ((air_precision = 'unknown' AND air_source_date IS NULL AND air_utc_seconds IS NULL)
        OR (air_precision = 'date' AND air_source_date IS NOT NULL AND air_utc_seconds IS NULL)
        OR (air_precision = 'instant' AND air_utc_seconds IS NOT NULL)),
    CHECK (remaining = (desired = 1 AND available = 0))
) STRICT;

CREATE INDEX series_wanted_episode ON series_wanted_projection (title_id, slot_id, state, episode_id);
CREATE INDEX series_wanted_air ON series_wanted_projection (title_id, slot_id, air_precision, air_utc_seconds, episode_id);

CREATE INDEX series_calendar_instant ON episode (air_utc, title_id, id) WHERE air_precision = 'instant';
CREATE INDEX series_calendar_date ON episode (air_source_date, title_id, id) WHERE air_precision = 'date';

-- Imported history mappings gain the same-title canonical key. The columns
-- stay nullable for a movie or generic imported row, so a mapping without a
-- canonical episode remains a legal historical fact.
CREATE TABLE download_history_mapping_new (
    history_id        INTEGER NOT NULL REFERENCES download_history (id) ON DELETE CASCADE,
    ordinal           INTEGER NOT NULL CHECK (ordinal >= 0),
    title_id          INTEGER REFERENCES title (id) ON DELETE CASCADE,
    episode_id        INTEGER,
    required_part_id  INTEGER,
    file_path         TEXT NOT NULL DEFAULT '' CHECK (length(CAST(file_path AS BLOB)) <= 1024),
    evidence          TEXT NOT NULL DEFAULT '' CHECK (length(evidence) <= 256),
    PRIMARY KEY (history_id, ordinal),
    FOREIGN KEY (episode_id, title_id) REFERENCES episode (id, title_id) ON DELETE CASCADE,
    FOREIGN KEY (required_part_id, episode_id, title_id) REFERENCES episode_required_part (id, episode_id, title_id) ON DELETE RESTRICT,
    CHECK ((episode_id IS NULL) = (required_part_id IS NULL))
) STRICT;

INSERT INTO download_history_mapping_new (history_id, ordinal, title_id, episode_id, required_part_id, file_path, evidence)
SELECT m.history_id, m.ordinal, h.title_id,
       CASE WHEN e.id IS NOT NULL AND p.id IS NOT NULL THEN m.episode_id END,
       CASE WHEN e.id IS NOT NULL AND p.id IS NOT NULL THEN m.required_part_id END,
       m.file_path,
       CASE WHEN m.episode_id IS NOT NULL AND (e.id IS NULL OR p.id IS NULL)
            THEN substr('legacy-ids:' || m.episode_id || ':' || COALESCE(CAST(m.required_part_id AS TEXT), '') || ':' || m.evidence, 1, 256)
            ELSE m.evidence END
FROM download_history_mapping m
JOIN download_history h ON h.id = m.history_id
LEFT JOIN episode e ON e.id = m.episode_id AND e.title_id = h.title_id
LEFT JOIN episode_required_part p ON p.id = m.required_part_id AND p.episode_id = m.episode_id AND p.title_id = h.title_id;

DROP TABLE download_history_mapping;
ALTER TABLE download_history_mapping_new RENAME TO download_history_mapping;

CREATE INDEX download_history_mapping_episode ON download_history_mapping (episode_id, required_part_id);

-- +goose Down
-- Forward-only: the canonical episode columns and history mapping keys stay.
