-- +goose Up
-- Calendar feeds: one credentialed feed per row under its subject's
-- preference parent, token held only as its SHA-256 hash, plus the tag and
-- release-type child sets of the sole feed options. A feed is revoked, never
-- deleted or un-revoked; revocation is a state transition on this row.

CREATE TABLE calendar_feed (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    subject_key             TEXT NOT NULL REFERENCES everyday_preference (subject_key) ON DELETE RESTRICT,
    revision                INTEGER NOT NULL CHECK (revision > 0),
    label                   TEXT NOT NULL CHECK (length(label) BETWEEN 1 AND 320),
    token_sha256            TEXT NOT NULL UNIQUE CHECK (length(token_sha256) = 64 AND token_sha256 NOT GLOB '*[^0-9a-f]*'),
    library_id              INTEGER REFERENCES library (id) ON DELETE RESTRICT,
    slot_id                 INTEGER REFERENCES slot (id) ON DELETE RESTRICT,
    language                TEXT NOT NULL CHECK (length(language) BETWEEN 1 AND 64),
    scope_revision          TEXT NOT NULL CHECK (length(scope_revision) = 64 AND scope_revision NOT GLOB '*[^0-9a-f]*'),
    revoked                 INTEGER NOT NULL CHECK (revoked IN (0, 1)),
    include_unmonitored     INTEGER NOT NULL CHECK (include_unmonitored IN (0, 1)),
    all_day                 INTEGER NOT NULL CHECK (all_day IN (0, 1)),
    season_premieres_only   INTEGER NOT NULL CHECK (season_premieres_only IN (0, 1)),
    include_specials        INTEGER NOT NULL CHECK (include_specials IN (0, 1)),
    past_days               INTEGER NOT NULL CHECK (past_days BETWEEN 0 AND 3660),
    future_days             INTEGER NOT NULL CHECK (future_days BETWEEN 0 AND 3660),
    zone                    TEXT NOT NULL CHECK (length(zone) BETWEEN 1 AND 128),
    kind                    TEXT NOT NULL CHECK (kind IN ('movie', 'series', 'all')),
    created_at              INTEGER NOT NULL CHECK (created_at >= 0),
    updated_at              INTEGER NOT NULL CHECK (updated_at >= 0),
    CHECK (past_days + future_days > 0),
    CHECK (updated_at >= created_at)
) STRICT;

CREATE INDEX calendar_feed_subject ON calendar_feed (subject_key, revoked, id);

CREATE TABLE calendar_feed_tag (
    feed_id INTEGER NOT NULL REFERENCES calendar_feed (id) ON DELETE CASCADE,
    tag_id  INTEGER NOT NULL REFERENCES tag (id) ON DELETE RESTRICT,
    ordinal INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 255),
    PRIMARY KEY (feed_id, tag_id),
    UNIQUE (feed_id, ordinal)
) STRICT;

CREATE INDEX calendar_feed_tag_by_tag ON calendar_feed_tag (tag_id, feed_id);

CREATE TABLE calendar_feed_release_type (
    feed_id      INTEGER NOT NULL REFERENCES calendar_feed (id) ON DELETE CASCADE,
    release_type TEXT NOT NULL CHECK (release_type IN ('cinema', 'digital', 'physical')),
    PRIMARY KEY (feed_id, release_type)
) STRICT;

-- +goose Down
-- Forward-only: no down migration.
