-- +goose Up
-- Movie facts, local tags, and the first decision-facing state. The canonical
-- title row keeps its identity and name; the provider-derived facts hang off it
-- and never replace an independent local identity, membership or monitoring
-- value. A source fact that is stale or unavailable keeps serving the local
-- state, so these columns are the provider projection, not the title.

ALTER TABLE title ADD COLUMN year INTEGER CHECK (year IS NULL OR year BETWEEN 1800 AND 9999);
ALTER TABLE title ADD COLUMN overview TEXT NOT NULL DEFAULT '';
ALTER TABLE title ADD COLUMN poster_path TEXT NOT NULL DEFAULT '';
ALTER TABLE title ADD COLUMN metadata_state TEXT NOT NULL DEFAULT 'unavailable'
    CHECK (metadata_state IN ('known', 'stale', 'unavailable'));
ALTER TABLE title ADD COLUMN revision INTEGER NOT NULL DEFAULT 1
    CHECK (revision BETWEEN 1 AND 9223372036854775807);
ALTER TABLE title ADD COLUMN name_unavailable_reason TEXT NOT NULL DEFAULT ''
    CHECK (name_unavailable_reason IN ('', 'source_unavailable', 'rights_unavailable', 'identity_conflict'));

-- The canonical title keeps its local identity while its external identity and
-- name become selected projections of separately admitted observations. An
-- unresolved or source-absent title has no usable provider identity and is never
-- guessed back to identified by a reader.
ALTER TABLE title ADD COLUMN identity_state TEXT NOT NULL DEFAULT 'identified'
    CHECK (identity_state IN ('identified', 'unresolved', 'source_absent'));
ALTER TABLE title ADD COLUMN identity_revision INTEGER NOT NULL DEFAULT 1
    CHECK (identity_revision BETWEEN 1 AND 9223372036854775807);
ALTER TABLE title ADD COLUMN metadata_observation_id INTEGER;
ALTER TABLE title ADD COLUMN name_observation_id INTEGER;
ALTER TABLE title ADD COLUMN metadata_field TEXT;
ALTER TABLE title ADD COLUMN name_field TEXT;

-- One admitted title identity or name observation. The fact and its routing
-- context are separate bounded JSON documents: eligibility is readable from the
-- header columns alone, and the payload is read only after that header passes.
CREATE TABLE metadata_title_observation (
    id                     INTEGER PRIMARY KEY CHECK (id > 0),
    revision               INTEGER NOT NULL CHECK (revision > 0),
    title_id               INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    field                  TEXT NOT NULL CHECK (field IN ('metadata_id', 'name')),
    fact                   TEXT NOT NULL CHECK (length(CAST(fact AS BLOB)) <= 65536 AND json_valid(fact)),
    source_context         TEXT NOT NULL CHECK (length(CAST(source_context AS BLOB)) <= 16384 AND json_valid(source_context)),
    eligibility            TEXT NOT NULL CHECK (eligibility IN ('current', 'unknown', 'expired', 'terminated')),
    eligibility_revision   INTEGER NOT NULL CHECK (eligibility_revision > 0),
    acquired_at            INTEGER,
    expires_at             INTEGER,
    retention_due_at       INTEGER,
    origin                 TEXT NOT NULL CHECK (origin IN ('independent', 'source', 'unclassified')),
    admission_ref          TEXT,
    admission_revision     INTEGER CHECK (admission_revision > 0),
    access_partition_digest TEXT CHECK (length(access_partition_digest) = 64),
    configuration_revision INTEGER CHECK (configuration_revision > 0),
    CHECK (NOT (origin = 'unclassified' AND eligibility = 'current')),
    UNIQUE (id, title_id, field)
) STRICT;

CREATE INDEX metadata_title_observation_title ON metadata_title_observation (title_id, field, id);
CREATE INDEX metadata_title_observation_due ON metadata_title_observation (eligibility, expires_at, id);
CREATE INDEX title_identity_review ON title (kind, identity_state, id);

-- One durable clock high-water for source-bearing work. A wall clock that fell
-- behind the retained floor is uncertain; it never reopens an expired or
-- terminated observation.
CREATE TABLE metadata_source_clock (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    revision       INTEGER NOT NULL CHECK (revision > 0),
    high_water_utc INTEGER NOT NULL
) STRICT;

-- One accepted provider observation. It binds the exact title, provider subject,
-- configuration, language, representation and access partition the response was
-- admitted under; release classifications reference this same row.
CREATE TABLE metadata_movie_observation (
    id                     INTEGER PRIMARY KEY CHECK (id > 0),
    revision               INTEGER NOT NULL CHECK (revision > 0),
    title_id               INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    provider               TEXT NOT NULL CHECK (provider = 'tmdb'),
    provider_id            TEXT NOT NULL CHECK (length(provider_id) BETWEEN 1 AND 256),
    configuration_revision INTEGER NOT NULL CHECK (configuration_revision > 0),
    requested_language     TEXT NOT NULL CHECK (length(requested_language) BETWEEN 1 AND 64),
    representation         TEXT NOT NULL CHECK (length(representation) BETWEEN 1 AND 128),
    access_partition_digest TEXT NOT NULL CHECK (length(access_partition_digest) = 64),
    endpoint_ref           TEXT NOT NULL CHECK (length(endpoint_ref) BETWEEN 1 AND 128),
    admission_ref          TEXT NOT NULL CHECK (length(admission_ref) BETWEEN 1 AND 128),
    input_sha256           TEXT NOT NULL CHECK (length(input_sha256) = 64),
    observed_at            INTEGER NOT NULL,
    accepted_at            INTEGER NOT NULL,
    source_revision        TEXT CHECK (source_revision IS NULL OR length(source_revision) BETWEEN 1 AND 128),
    UNIQUE (id, revision, title_id)
) STRICT;

-- One release classification observed by one accepted observation. Presence,
-- status, premiere and finale are separate bounded Fact documents: a missing key
-- is unobserved, never false or confirmed.
CREATE TABLE metadata_movie_release_event (
    title_id                  INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    release_type              TEXT NOT NULL CHECK (release_type IN ('cinema', 'digital', 'physical')),
    revision                  INTEGER NOT NULL CHECK (revision > 0),
    precision                 TEXT NOT NULL CHECK (precision IN ('unknown', 'date', 'instant')),
    source_date               TEXT,
    utc_seconds               INTEGER,
    source_zone               TEXT CHECK (source_zone IS NULL OR length(source_zone) BETWEEN 1 AND 128),
    evidence_owner            TEXT NOT NULL CHECK (length(evidence_owner) BETWEEN 1 AND 128),
    source                    TEXT NOT NULL CHECK (length(source) BETWEEN 1 AND 128),
    source_id                 TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 256),
    source_revision           TEXT CHECK (source_revision IS NULL OR length(source_revision) BETWEEN 1 AND 128),
    input_sha256              TEXT NOT NULL CHECK (length(input_sha256) = 64),
    observed_at               INTEGER NOT NULL,
    reason_code               TEXT CHECK (reason_code IS NULL OR length(reason_code) BETWEEN 1 AND 64),
    source_observation_id     INTEGER NOT NULL,
    source_observation_revision INTEGER NOT NULL CHECK (source_observation_revision > 0),
    committed_at              INTEGER NOT NULL,
    presence_fact             TEXT NOT NULL CHECK (json_valid(presence_fact)),
    status_fact               TEXT CHECK (status_fact IS NULL OR json_valid(status_fact)),
    premiere_fact             TEXT CHECK (premiere_fact IS NULL OR json_valid(premiere_fact)),
    finale_fact               TEXT CHECK (finale_fact IS NULL OR json_valid(finale_fact)),
    PRIMARY KEY (title_id, release_type),
    UNIQUE (title_id, release_type, revision),
    CHECK ((precision = 'unknown' AND source_date IS NULL AND utc_seconds IS NULL)
        OR (precision = 'date' AND source_date IS NOT NULL AND utc_seconds IS NULL)
        OR (precision = 'instant' AND source_date IS NULL AND utc_seconds IS NOT NULL)),
    FOREIGN KEY (source_observation_id, source_observation_revision, title_id)
        REFERENCES metadata_movie_observation (id, revision, title_id)
) STRICT;

CREATE INDEX metadata_movie_release_instant ON metadata_movie_release_event (utc_seconds, title_id, release_type) WHERE precision = 'instant';
CREATE INDEX metadata_movie_release_date ON metadata_movie_release_event (source_date, title_id, release_type) WHERE precision = 'date';
CREATE INDEX metadata_movie_release_unknown ON metadata_movie_release_event (title_id, release_type) WHERE precision = 'unknown';

-- The external-content search document keeps the title row and its aliases. A
-- title whose name is unavailable has no name to index, but its aliases stay
-- searchable; the name concatenation must tolerate the NULL projection.
DROP TRIGGER title_search_doc_title_ai;
DROP TRIGGER title_search_doc_title_au;
DROP TRIGGER title_search_doc_alias_ai;
DROP TRIGGER title_search_doc_alias_ad;
DROP TRIGGER title_search_doc_alias_au;
DROP TRIGGER title_search_doc_generation_au;

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_title_ai AFTER INSERT ON title
BEGIN
    DELETE FROM title_search_doc WHERE title_id = NEW.id;
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, coalesce(t.name, '') || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_title_au AFTER UPDATE OF id, name ON title
BEGIN
    DELETE FROM title_search_doc WHERE title_id IN (OLD.id, NEW.id);
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, coalesce(t.name, '') || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = NEW.id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_alias_ai AFTER INSERT ON title_alias
WHEN NEW.generation_id IS NULL OR EXISTS (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE title_id = NEW.title_id;
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, coalesce(t.name, '') || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = NEW.title_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_alias_ad AFTER DELETE ON title_alias
WHEN OLD.generation_id IS NULL OR EXISTS (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE title_id = OLD.title_id;
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, coalesce(t.name, '') || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id = OLD.title_id;
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_alias_au AFTER UPDATE OF id, title_id, generation_id, alias ON title_alias
WHEN OLD.generation_id IS NULL OR NEW.generation_id IS NULL
    OR EXISTS (SELECT 1 FROM alias_generation WHERE id IN (OLD.generation_id, NEW.generation_id) AND state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE
        (title_id = OLD.title_id AND (OLD.generation_id IS NULL OR EXISTS
            (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')))
        OR (title_id = NEW.title_id AND (NEW.generation_id IS NULL OR EXISTS
            (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')));
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, coalesce(t.name, '') || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE
            (t.id = OLD.title_id AND (OLD.generation_id IS NULL OR EXISTS
                (SELECT 1 FROM alias_generation WHERE id = OLD.generation_id AND state = 'active')))
            OR (t.id = NEW.title_id AND (NEW.generation_id IS NULL OR EXISTS
                (SELECT 1 FROM alias_generation WHERE id = NEW.generation_id AND state = 'active')));
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER title_search_doc_generation_au AFTER UPDATE OF state ON alias_generation
WHEN OLD.state <> NEW.state AND (OLD.state = 'active' OR NEW.state = 'active')
BEGIN
    DELETE FROM title_search_doc WHERE title_id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
    INSERT INTO title_search_doc (title_id, term)
        SELECT t.id, coalesce(t.name, '') || coalesce((SELECT char(1) || group_concat(a.alias, char(1) ORDER BY a.id)
            FROM title_alias a WHERE a.title_id = t.id AND (a.generation_id IS NULL OR
                EXISTS (SELECT 1 FROM alias_generation g WHERE g.id = a.generation_id AND g.state = 'active'))), '')
        FROM title t WHERE t.id IN (SELECT title_id FROM title_alias WHERE generation_id = NEW.id);
END;
-- +goose StatementEnd

-- SQLite cannot drop NOT NULL in place, and a rebuild inside one migration
-- transaction would fire the incoming ON DELETE CASCADE actions. Editing the
-- stored definition keeps every title row, index, trigger and foreign key
-- exactly as migration 1 left them; only the two optional provider projections
-- lose their NOT NULL limit. The schema cookie changes so connections opened
-- before this migration reload the definition.
PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(replace(sql,
    'metadata_id TEXT NOT NULL UNIQUE', 'metadata_id TEXT UNIQUE'),
    'name        TEXT NOT NULL', 'name        TEXT')
WHERE type = 'table' AND name = 'title';
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000001;

-- The technical facts an imported file contributes, recorded next to its path.
-- An empty quality means the file is present but its technical facts are not
-- known yet; no reader invents a value to satisfy policy.
ALTER TABLE file ADD COLUMN quality TEXT NOT NULL DEFAULT '';
ALTER TABLE file ADD COLUMN edition TEXT NOT NULL DEFAULT '';
ALTER TABLE file ADD COLUMN release_group TEXT NOT NULL DEFAULT '';

-- The movie's own release observations, kept separate from the pre-sized poster
-- bytes and from the canonical identity. A release type is observed or unknown;
-- an unobserved type is absent, never a fabricated premiere instant.
CREATE TABLE movie_release (
    id           INTEGER PRIMARY KEY,
    title_id     INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    release_type TEXT NOT NULL CHECK (release_type IN ('cinema', 'digital', 'physical')),
    moment       TEXT NOT NULL CHECK (moment IN ('known', 'unknown')),
    release_date TEXT,
    premiere     INTEGER,
    CHECK ((moment = 'known' AND release_date IS NOT NULL) OR (moment = 'unknown' AND release_date IS NULL)),
    UNIQUE (title_id, release_type)
) STRICT;

-- Local tags are independent owner facts: a tag never depends on a provider and
-- keeps its identity across renames and provider outages. A title may hold the
-- same tag once; a reference names the tag's use so a used tag cannot be
-- deleted silently.
CREATE TABLE tag (
    id         INTEGER PRIMARY KEY,
    name       TEXT NOT NULL UNIQUE CHECK (length(name) BETWEEN 1 AND 64),
    created_at INTEGER NOT NULL
) STRICT;

CREATE TABLE library_tag (
    title_id   INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    tag_id     INTEGER NOT NULL REFERENCES tag (id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (title_id, tag_id)
) STRICT;

CREATE INDEX library_tag_by_tag ON library_tag (tag_id);

CREATE TABLE tag_reference (
    tag_id     INTEGER NOT NULL REFERENCES tag (id) ON DELETE RESTRICT,
    ref_kind   TEXT NOT NULL CHECK (length(ref_kind) BETWEEN 1 AND 32),
    ref_id     INTEGER NOT NULL,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (tag_id, ref_kind, ref_id)
) STRICT;

-- The movie's event history. Rows are append-only: a detail page reads them,
-- and nothing rewrites an earlier outcome.
CREATE TABLE movie_history (
    id         INTEGER PRIMARY KEY,
    title_id   INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    slot_id    INTEGER REFERENCES slot (id) ON DELETE SET NULL,
    kind       TEXT NOT NULL CHECK (length(kind) BETWEEN 1 AND 64),
    detail     TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX movie_history_by_title ON movie_history (title_id, id);
