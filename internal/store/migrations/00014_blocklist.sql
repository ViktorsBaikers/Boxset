-- +goose Up
-- Blocklisted releases keep one durable row across restarts. A native rejection
-- matches by release key, title and protocol; an imported row additionally keeps
-- its source identity and material so a removal or an accepted result cannot be
-- confused with a fresh native rejection. Removal is a logical overlay: the row
-- and every imported identity stay readable, and an ordinary list returns active
-- rows only.

CREATE TABLE blocklist (
    id            INTEGER PRIMARY KEY,
    title_id      INTEGER REFERENCES title (id) ON DELETE CASCADE,
    release_key   TEXT NOT NULL UNIQUE CHECK (length(release_key) BETWEEN 1 AND 512),
    title         TEXT NOT NULL CHECK (length(title) BETWEEN 1 AND 512),
    protocol      TEXT NOT NULL CHECK (protocol IN ('usenet', 'torrent')),
    indexer       TEXT NOT NULL DEFAULT '',
    infohash      TEXT NOT NULL DEFAULT '',
    reason        TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 64),
    origin        TEXT NOT NULL DEFAULT 'native' CHECK (origin IN ('native', 'imported')),
    state         TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'removed')),
    imported_identity     TEXT NOT NULL DEFAULT '',
    imported_material     TEXT NOT NULL DEFAULT '',
    imported_result       TEXT NOT NULL DEFAULT '',
    imported_relationship TEXT NOT NULL DEFAULT '',
    source_header         TEXT NOT NULL DEFAULT '',
    sealed_at     INTEGER,
    created_at    INTEGER NOT NULL,
    removed_at    INTEGER,
    CHECK (origin = 'imported' OR (imported_identity = '' AND imported_material = ''
        AND imported_result = '' AND imported_relationship = '' AND source_header = ''))
) STRICT;

CREATE INDEX blocklist_active ON blocklist (title, protocol, indexer) WHERE state = 'active';
CREATE INDEX blocklist_by_title ON blocklist (title_id);

-- One imported row per source identity: a re-import of the same record lands on
-- the row it already owns instead of a duplicate.
CREATE UNIQUE INDEX blocklist_imported_identity ON blocklist (imported_identity) WHERE imported_identity <> '';

-- Imported blocklist records may exceed one row body. The header names the
-- complete record; bounded chunks hold its bytes until a reader seals it.
CREATE TABLE blocklist_imported_chunk (
    blocklist_id INTEGER NOT NULL REFERENCES blocklist (id) ON DELETE CASCADE,
    ordinal      INTEGER NOT NULL CHECK (ordinal >= 0),
    payload      BLOB NOT NULL CHECK (length(payload) <= 65536),
    PRIMARY KEY (blocklist_id, ordinal)
) STRICT;

-- An imported record is sealed only when its header and every chunk agree; a
-- sealed record never accepts another chunk.
-- +goose StatementBegin
CREATE TRIGGER blocklist_sealed_closed BEFORE INSERT ON blocklist_imported_chunk
WHEN EXISTS (SELECT 1 FROM blocklist WHERE id = NEW.blocklist_id AND sealed_at IS NOT NULL)
BEGIN
    SELECT RAISE(ABORT, 'blocklist record is sealed');
END;
-- +goose StatementEnd
