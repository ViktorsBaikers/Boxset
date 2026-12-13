-- +goose Up
-- Everyday surfaces: the persisted per-subject preference (first useful
-- writer: the selected Calendar zone) and the sole replay/result record.
-- SQL NULL is an unconfigured override, never a default. The seven
-- operation/result arms are complete now so later writers (saved filters,
-- feeds) consume this representation without rewriting published DDL.

CREATE TABLE everyday_preference (
    subject_key       TEXT PRIMARY KEY CHECK (length(subject_key) = 64 AND subject_key NOT GLOB '*[^0-9a-f]*'),
    subject_kind      TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass')),
    user_id           INTEGER REFERENCES "user" (id) ON DELETE CASCADE,
    bypass_scope_digest TEXT CHECK (bypass_scope_digest IS NULL OR (length(bypass_scope_digest) = 64 AND bypass_scope_digest NOT GLOB '*[^0-9a-f]*')),
    revision          INTEGER NOT NULL CHECK (revision > 0),
    display_language  TEXT CHECK (display_language IS NULL OR length(display_language) BETWEEN 1 AND 64),
    calendar_zone     TEXT CHECK (calendar_zone IS NULL OR length(calendar_zone) BETWEEN 1 AND 128),
    single_key_enabled INTEGER CHECK (single_key_enabled IS NULL OR single_key_enabled IN (0, 1)),
    first_weekday     INTEGER CHECK (first_weekday IS NULL OR first_weekday BETWEEN 1 AND 7),
    week_header_key   TEXT CHECK (week_header_key IS NULL OR length(week_header_key) BETWEEN 1 AND 64),
    updated_at        INTEGER NOT NULL CHECK (updated_at >= 0),
    CHECK ((subject_kind = 'user' AND user_id IS NOT NULL AND bypass_scope_digest IS NULL)
        OR (subject_kind = 'local_bypass' AND user_id IS NULL AND bypass_scope_digest IS NOT NULL))
) STRICT;

CREATE UNIQUE INDEX everyday_preference_user ON everyday_preference (user_id) WHERE subject_kind = 'user';
CREATE UNIQUE INDEX everyday_preference_bypass ON everyday_preference (bypass_scope_digest) WHERE subject_kind = 'local_bypass';

CREATE TABLE everyday_shortcut (
    subject_key   TEXT NOT NULL REFERENCES everyday_preference (subject_key) ON DELETE CASCADE,
    command       TEXT NOT NULL CHECK (length(command) BETWEEN 1 AND 64),
    ordinal       INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 63),
    key           TEXT NOT NULL CHECK (length(key) BETWEEN 1 AND 128),
    modifier_mask INTEGER NOT NULL CHECK (modifier_mask BETWEEN 0 AND 15),
    enabled       INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    PRIMARY KEY (subject_key, command),
    UNIQUE (subject_key, ordinal)
) STRICT;

CREATE TABLE everyday_request (
    subject_key       TEXT NOT NULL CHECK (length(subject_key) = 64 AND subject_key NOT GLOB '*[^0-9a-f]*'),
    operation         TEXT NOT NULL CHECK (operation IN ('preference_patch', 'filter_create', 'filter_patch', 'filter_delete', 'feed_create', 'feed_patch', 'feed_revoke')),
    resource_kind     TEXT NOT NULL CHECK (resource_kind IN ('preference', 'saved_filter', 'calendar_feed')),
    resource_key      TEXT NOT NULL CHECK (length(resource_key) BETWEEN 1 AND 128),
    request_id        TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    payload_digest    TEXT NOT NULL CHECK (length(payload_digest) = 64 AND payload_digest NOT GLOB '*[^0-9a-f]*'),
    state             TEXT NOT NULL CHECK (state IN ('accepted', 'completed', 'retired')),
    result_namespace  TEXT NOT NULL CHECK (length(result_namespace) BETWEEN 1 AND 64),
    result_id         INTEGER CHECK (result_id IS NULL OR result_id > 0),
    result_revision   INTEGER CHECK (result_revision IS NULL OR result_revision > 0),
    result_digest     TEXT NOT NULL CHECK (length(result_digest) = 64 AND result_digest NOT GLOB '*[^0-9a-f]*'),
    result_kind       TEXT NOT NULL CHECK (result_kind IN ('user_preference', 'saved_filter', 'feed_meta', 'no_content')),
    result_schema     INTEGER NOT NULL CHECK (result_schema = 1),
    result_status     INTEGER NOT NULL CHECK (result_status IN (200, 201, 204)),
    result_body       TEXT CHECK (result_body IS NULL OR (json_valid(result_body) AND length(CAST(result_body AS BLOB)) BETWEEN 1 AND 32768)),
    created_at        INTEGER NOT NULL CHECK (created_at >= 0),
    PRIMARY KEY (subject_key, operation, request_id),
    CHECK (
        (operation = 'preference_patch' AND resource_kind = 'preference' AND result_namespace = 'everyday.preference'
            AND result_kind = 'user_preference' AND result_status = 200 AND result_id IS NULL AND result_revision IS NOT NULL)
        OR (operation = 'filter_create' AND resource_kind = 'saved_filter' AND result_namespace = 'everyday.saved_filter'
            AND result_kind = 'saved_filter' AND result_status = 201 AND result_id IS NOT NULL AND result_revision IS NOT NULL)
        OR (operation = 'filter_patch' AND resource_kind = 'saved_filter' AND result_namespace = 'everyday.saved_filter'
            AND result_kind = 'saved_filter' AND result_status = 200 AND result_id IS NOT NULL AND result_revision IS NOT NULL)
        OR (operation = 'filter_delete' AND resource_kind = 'saved_filter' AND result_namespace = 'everyday.saved_filter'
            AND result_kind = 'no_content' AND result_status = 204 AND result_id IS NOT NULL AND result_revision IS NULL)
        OR (operation = 'feed_create' AND resource_kind = 'calendar_feed' AND result_namespace = 'everyday.calendar_feed'
            AND result_kind = 'feed_meta' AND result_status = 201 AND result_id IS NOT NULL AND result_revision IS NOT NULL)
        OR (operation = 'feed_patch' AND resource_kind = 'calendar_feed' AND result_namespace = 'everyday.calendar_feed'
            AND result_kind = 'feed_meta' AND result_status = 200 AND result_id IS NOT NULL AND result_revision IS NOT NULL)
        OR (operation = 'feed_revoke' AND resource_kind = 'calendar_feed' AND result_namespace = 'everyday.calendar_feed'
            AND result_kind = 'no_content' AND result_status = 204 AND result_id IS NOT NULL AND result_revision IS NULL)
    ),
    CHECK ((result_kind = 'no_content' AND result_status = 204 AND result_body IS NULL)
        OR (result_kind IN ('user_preference', 'saved_filter', 'feed_meta') AND result_status IN (200, 201)
            AND result_body IS NOT NULL AND json_valid(result_body) AND json_type(result_body) = 'object')),
    CHECK (CASE WHEN result_kind = 'user_preference' AND result_body IS NOT NULL AND json_valid(result_body)
            THEN json_type(result_body, '$.state') = 'text' AND json_extract(result_body, '$.state') = 'configured'
                AND json_type(result_body, '$.revision') = 'text'
                AND json_extract(result_body, '$.revision') = CAST(result_revision AS TEXT)
            ELSE 1 END),
    CHECK (CASE WHEN result_kind IN ('saved_filter', 'feed_meta') AND result_body IS NOT NULL AND json_valid(result_body)
            THEN json_type(result_body, '$.id') = 'text'
                AND json_extract(result_body, '$.id') = CAST(result_id AS TEXT)
                AND json_type(result_body, '$.revision') = 'text'
                AND json_extract(result_body, '$.revision') = CAST(result_revision AS TEXT)
            ELSE 1 END)
) STRICT;

CREATE INDEX everyday_request_resource ON everyday_request (subject_key, resource_kind, resource_key, created_at);

-- +goose Down
-- Forward-only: no down migration.
