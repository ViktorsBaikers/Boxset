-- +goose Up
-- Manual request decisions and the first real limit store. A decision
-- is one immutable append-only row per request (decider, word, private
-- note, client replay key and digest); terminal state is derived from
-- it and mirrored onto household_request.status, whose CHECK cannot
-- widen in place, so that parent is rebuilt parent-down (the 00039
-- precedent) with every row and child reference preserved. The limit
-- policy is an explicit singleton row: absent means unknown (refuse),
-- enabled=0 means explicitly disabled (admit, charge nothing).

PRAGMA defer_foreign_keys = ON;

ALTER TABLE household_request RENAME TO household_request_old;

CREATE TABLE household_request_new (
    id          INTEGER PRIMARY KEY CHECK (id > 0),
    revision    INTEGER NOT NULL CHECK (revision > 0),
    title_id    INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    slot_id     INTEGER NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('requested', 'awaiting_approval', 'approved', 'denied')),
    reason_code TEXT NOT NULL CHECK (length(reason_code) BETWEEN 1 AND 64),
    scope_text  TEXT NOT NULL CHECK (length(scope_text) BETWEEN 1 AND 256),
    created_by  INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

INSERT INTO household_request_new
    (id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at)
SELECT id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at
FROM household_request_old;

ALTER TABLE household_request_new RENAME TO household_request;

PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'household_request_old', 'household_request')
WHERE type = 'table' AND name IN ('request_need_link', 'delivery_intent');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000044;

DROP TABLE household_request_old;

CREATE UNIQUE INDEX household_request_open_slot
    ON household_request (slot_id) WHERE status IN ('requested', 'awaiting_approval');
CREATE INDEX household_request_creator ON household_request (created_by, id);

CREATE TABLE request_decision (
    id                INTEGER PRIMARY KEY CHECK (id > 0),
    revision          INTEGER NOT NULL CHECK (revision > 0),
    request_id        INTEGER NOT NULL UNIQUE REFERENCES household_request (id) ON DELETE RESTRICT,
    decider_id        INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    decision          TEXT NOT NULL CHECK (decision IN ('approved', 'denied')),
    note              TEXT NOT NULL CHECK (length(note) <= 500),
    client_request_id TEXT NOT NULL CHECK (length(client_request_id) BETWEEN 1 AND 128),
    request_digest    TEXT NOT NULL CHECK (length(request_digest) = 64 AND request_digest NOT GLOB '*[^0-9a-f]*'),
    created_at        INTEGER NOT NULL,
    UNIQUE (decider_id, client_request_id)
) STRICT;

CREATE TABLE request_policy (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    revision        INTEGER NOT NULL CHECK (revision > 0),
    enabled         INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    max_admissions  INTEGER NOT NULL CHECK (max_admissions >= 0),
    window_seconds  INTEGER NOT NULL CHECK (window_seconds > 0),
    CHECK (enabled = 0 OR max_admissions > 0)
) STRICT;

CREATE TABLE limit_charge (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    user_id    INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    request_id INTEGER NOT NULL UNIQUE REFERENCES household_request (id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL
) STRICT;
CREATE INDEX limit_charge_user_window ON limit_charge (user_id, created_at);

-- +goose Down
-- Forward-only: no down migration.
