-- +goose Up
-- Private artwork publication. The cache index, epoch fence and current
-- pointer live here; the encoded bytes live under the installation's owned
-- cache directory and are never part of a database backup. A generation is
-- immutable: its identity, source facts, recipe and variant digests freeze on
-- insert, and only the current pointer advances.

-- One installation-wide clear fence. A publication captures the epoch before
-- its source fetch and refuses to become current if the epoch moved, so a
-- concurrent Clear cannot be repopulated by a stale encode.
CREATE TABLE artwork_clear_epoch (
    id         INTEGER PRIMARY KEY CHECK (id = 1),
    epoch      INTEGER NOT NULL CHECK (epoch > 0),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    updated_at INTEGER NOT NULL
) STRICT;

INSERT INTO artwork_clear_epoch (id, epoch, revision, updated_at)
VALUES (1, 1, 1, 0);

-- One complete encoded generation. source_path, source_revision and the clear
-- epoch form the publication fence: a different value belongs to a later
-- generation, not to these bytes.
CREATE TABLE artwork_generation (
    id              INTEGER PRIMARY KEY CHECK (id > 0),
    title_id        INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    kind            TEXT NOT NULL CHECK (kind IN ('poster', 'backdrop', 'still', 'profile', 'logo')),
    generation      INTEGER NOT NULL CHECK (generation > 0),
    source_provider TEXT NOT NULL CHECK (source_provider IN ('tmdb', 'tvdb', 'anilist')),
    source_id       TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 256),
    source_revision TEXT NOT NULL DEFAULT '' CHECK (length(source_revision) <= 128),
    source_path     TEXT NOT NULL DEFAULT '' CHECK (length(source_path) <= 512),
    source_sha256   TEXT NOT NULL CHECK (length(source_sha256) = 64),
    source_width    INTEGER NOT NULL CHECK (source_width > 0),
    recipe_version  INTEGER NOT NULL CHECK (recipe_version > 0),
    clear_epoch     INTEGER NOT NULL CHECK (clear_epoch > 0),
    revision        INTEGER NOT NULL CHECK (revision > 0),
    created_at      INTEGER NOT NULL,
    UNIQUE (title_id, kind, generation)
) STRICT;

CREATE INDEX artwork_generation_title ON artwork_generation (title_id, kind, id);

-- One verified output of a generation. The content digest is the immutable
-- final identity; the relative path is resolved beneath the owned cache root.
CREATE TABLE artwork_variant (
    generation_id   INTEGER NOT NULL REFERENCES artwork_generation (id) ON DELETE CASCADE,
    ordinal         INTEGER NOT NULL CHECK (ordinal >= 0 AND ordinal < 2),
    width           INTEGER NOT NULL CHECK (width BETWEEN 1 AND 8192),
    height          INTEGER NOT NULL CHECK (height BETWEEN 1 AND 8192),
    codec           TEXT NOT NULL CHECK (codec IN ('avif', 'jpeg')),
    recipe_version  INTEGER NOT NULL CHECK (recipe_version > 0),
    content_sha256  TEXT NOT NULL CHECK (length(content_sha256) = 64),
    relative_path   TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 512),
    byte_size       INTEGER NOT NULL CHECK (byte_size BETWEEN 1 AND 10485760),
    PRIMARY KEY (generation_id, ordinal),
    UNIQUE (generation_id, width, codec)
) STRICT;

-- The one served generation of a title and kind. The pinned flag marks the
-- current poster pair the catalogue keeps against automatic eviction.
CREATE TABLE artwork_current (
    title_id      INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('poster', 'backdrop', 'still', 'profile', 'logo')),
    generation_id INTEGER NOT NULL REFERENCES artwork_generation (id) ON DELETE RESTRICT,
    revision      INTEGER NOT NULL CHECK (revision > 0),
    pinned        INTEGER NOT NULL DEFAULT 0 CHECK (pinned IN (0, 1)),
    updated_at    INTEGER NOT NULL,
    PRIMARY KEY (title_id, kind)
) STRICT;

CREATE INDEX artwork_current_generation ON artwork_current (generation_id);

-- One short-lived provider JPEG. It has its own identity and URL, never the
-- final generation's, and stops being served once its window closes.
CREATE TABLE artwork_temporary (
    title_id       INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    kind           TEXT NOT NULL CHECK (kind IN ('poster', 'backdrop', 'still', 'profile', 'logo')),
    content_sha256 TEXT NOT NULL CHECK (length(content_sha256) = 64),
    source_provider TEXT NOT NULL CHECK (source_provider IN ('tmdb', 'tvdb', 'anilist')),
    source_id      TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 256),
    source_revision TEXT NOT NULL DEFAULT '' CHECK (length(source_revision) <= 128),
    source_path    TEXT NOT NULL DEFAULT '' CHECK (length(source_path) <= 512),
    clear_epoch    INTEGER NOT NULL CHECK (clear_epoch > 0),
    width          INTEGER NOT NULL CHECK (width BETWEEN 1 AND 8192),
    height         INTEGER NOT NULL CHECK (height BETWEEN 1 AND 8192),
    relative_path  TEXT NOT NULL CHECK (length(relative_path) BETWEEN 1 AND 512),
    byte_size      INTEGER NOT NULL CHECK (byte_size BETWEEN 1 AND 10485760),
    revision       INTEGER NOT NULL CHECK (revision > 0),
    expires_at     INTEGER NOT NULL,
    PRIMARY KEY (title_id, kind, content_sha256)
) STRICT;

CREATE INDEX artwork_temporary_expiry ON artwork_temporary (expires_at);
CREATE INDEX artwork_variant_content ON artwork_variant (content_sha256, width, codec);

-- A generation and its variants are immutable identities: a late writer can
-- never mutate bytes behind an already published URL.
-- +goose StatementBegin
CREATE TRIGGER artwork_generation_immutable BEFORE UPDATE ON artwork_generation
BEGIN
    SELECT RAISE(ABORT, 'artwork_generation_immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER artwork_variant_immutable BEFORE UPDATE ON artwork_variant
BEGIN
    SELECT RAISE(ABORT, 'artwork_variant_immutable');
END;
-- +goose StatementEnd

-- +goose Down
-- The cache is rebuildable, but its index is authoritative for what may be
-- served. This project publishes forward-only migrations; no down body.
