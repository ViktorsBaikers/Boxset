-- +goose Up
-- Explicit anime scope: per-library anime defaults, per-title anime
-- property seeded at creation, namespaced cross-ID observations, and
-- multilingual alias provenance. Existing title_alias rows remain the sole
-- searchable alias text; provenance never replaces them.

CREATE TABLE anime_library_default (
    library_id        INTEGER PRIMARY KEY REFERENCES library (id) ON DELETE RESTRICT,
    enabled           INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    preferred_order   TEXT NOT NULL CHECK (preferred_order IN ('absolute', 'seasonal')),
    metadata_sources  TEXT NOT NULL CHECK (json_valid(metadata_sources) AND json_type(metadata_sources) = 'array' AND json_array_length(metadata_sources) BETWEEN 1 AND 5),
    indexer_ids       TEXT NOT NULL CHECK (json_valid(indexer_ids) AND json_type(indexer_ids) = 'array' AND json_array_length(indexer_ids) <= 256),
    revision          INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

CREATE TABLE anime_title_property (
    title_id        INTEGER PRIMARY KEY REFERENCES title (id) ON DELETE CASCADE,
    library_id      INTEGER NOT NULL REFERENCES library (id) ON DELETE RESTRICT,
    preferred_order TEXT NOT NULL CHECK (preferred_order IN ('absolute', 'seasonal')),
    revision        INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

CREATE TABLE anime_cross_id (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    title_id         INTEGER REFERENCES title (id) ON DELETE CASCADE,
    left_namespace   TEXT NOT NULL CHECK (left_namespace IN ('anidb', 'anilist', 'mal', 'tvdb', 'tmdb')),
    left_id          TEXT NOT NULL CHECK (length(left_id) BETWEEN 1 AND 256),
    right_namespace  TEXT NOT NULL CHECK (right_namespace IN ('anidb', 'anilist', 'mal', 'tvdb', 'tmdb')),
    right_id         TEXT NOT NULL CHECK (length(right_id) BETWEEN 1 AND 256),
    disposition      TEXT NOT NULL CHECK (disposition IN ('corroborated', 'unverified', 'conflict')),
    source_family    TEXT NOT NULL CHECK (source_family IN ('anime_offline_database', 'fribb_anime_lists', 'anime_lists', 'thexem', 'anilist')),
    source_release   TEXT NOT NULL CHECK (length(source_release) BETWEEN 1 AND 128),
    source_schema    TEXT NOT NULL CHECK (length(source_schema) BETWEEN 1 AND 128),
    payload_sha256   TEXT NOT NULL CHECK (length(payload_sha256) = 64 AND payload_sha256 NOT GLOB '*[^0-9a-f]*'),
    evidence_sha256  TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    observed_at      INTEGER NOT NULL,
    UNIQUE (left_namespace, left_id, right_namespace, right_id, source_family, source_release, source_schema, payload_sha256)
) STRICT;
CREATE INDEX anime_cross_id_title ON anime_cross_id (title_id, id) WHERE title_id IS NOT NULL;
CREATE INDEX anime_cross_id_left ON anime_cross_id (left_namespace, left_id);

CREATE TABLE anime_alias_provenance (
    id              INTEGER PRIMARY KEY CHECK (id > 0),
    title_id        INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    alias_text      TEXT NOT NULL CHECK (length(alias_text) BETWEEN 1 AND 4096),
    role            TEXT NOT NULL CHECK (role IN ('primary', 'original', 'localized', 'romanized', 'synonym')),
    language        TEXT CHECK (language IS NULL OR length(language) BETWEEN 1 AND 64),
    script          TEXT CHECK (script IS NULL OR length(script) BETWEEN 1 AND 4),
    direction       TEXT NOT NULL CHECK (direction IN ('ltr', 'rtl', 'auto')),
    source_family   TEXT NOT NULL CHECK (source_family IN ('anime_offline_database', 'fribb_anime_lists', 'anime_lists', 'thexem', 'anilist')),
    source_release  TEXT NOT NULL CHECK (length(source_release) BETWEEN 1 AND 128),
    source_schema   TEXT NOT NULL CHECK (length(source_schema) BETWEEN 1 AND 128),
    payload_sha256  TEXT NOT NULL CHECK (length(payload_sha256) = 64 AND payload_sha256 NOT GLOB '*[^0-9a-f]*'),
    evidence_sha256 TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    observed_at     INTEGER NOT NULL,
    UNIQUE (title_id, alias_text, source_family, source_release, source_schema, payload_sha256)
) STRICT;
CREATE INDEX anime_alias_provenance_title ON anime_alias_provenance (title_id, id);

-- +goose Down
-- Forward-only: no down migration.
