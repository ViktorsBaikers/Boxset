-- +goose Up
-- Private wrong-copy symptom reports. A report records what the
-- reporter saw, never which copy it was: identified_file_id stays
-- NULL (unknown version) until an authorized identification names
-- an actual file, and only an explicit resolve closes the report.
-- Publication, cancellation, replacement or absence never touch
-- this table. Every transition appends one immutable history row;
-- the digest columns on history make a lost-response retry converge
-- on the recorded transition instead of applying it twice.

CREATE TABLE request_symptom (
    id                INTEGER PRIMARY KEY CHECK (id > 0),
    revision          INTEGER NOT NULL CHECK (revision > 0),
    title_id          INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    slot_id           INTEGER REFERENCES slot (id) ON DELETE RESTRICT,
    request_id        INTEGER REFERENCES household_request (id) ON DELETE RESTRICT,
    reporter_id       INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    status            TEXT NOT NULL CHECK (status IN ('unresolved', 'resolved')),
    identified_file_id INTEGER REFERENCES file (id) ON DELETE RESTRICT,
    note              TEXT NOT NULL CHECK (length(note) BETWEEN 1 AND 500),
    client_request_id TEXT NOT NULL CHECK (length(client_request_id) BETWEEN 1 AND 128),
    request_digest    TEXT NOT NULL CHECK (length(request_digest) = 64 AND request_digest NOT GLOB '*[^0-9a-f]*'),
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    UNIQUE (reporter_id, client_request_id),
    CHECK (request_id IS NULL OR slot_id IS NOT NULL)
) STRICT;
CREATE INDEX request_symptom_reporter ON request_symptom (reporter_id, id);
CREATE INDEX request_symptom_request ON request_symptom (request_id, id);
CREATE INDEX request_symptom_title ON request_symptom (title_id, id);

CREATE TABLE request_symptom_history (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    symptom_id         INTEGER NOT NULL REFERENCES request_symptom (id) ON DELETE RESTRICT,
    revision           INTEGER NOT NULL CHECK (revision > 0),
    actor_id           INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    action             TEXT NOT NULL CHECK (action IN ('reported', 'identified', 'resolved', 'reopened')),
    from_status        TEXT CHECK (from_status IS NULL OR from_status IN ('unresolved', 'resolved')),
    to_status          TEXT NOT NULL CHECK (to_status IN ('unresolved', 'resolved')),
    identified_file_id INTEGER REFERENCES file (id) ON DELETE RESTRICT,
    note               TEXT NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    client_request_id  TEXT CHECK (client_request_id IS NULL OR length(client_request_id) BETWEEN 1 AND 128),
    request_digest     TEXT CHECK (request_digest IS NULL OR (length(request_digest) = 64 AND request_digest NOT GLOB '*[^0-9a-f]*')),
    created_at         INTEGER NOT NULL
) STRICT;
CREATE INDEX request_symptom_history_symptom ON request_symptom_history (symptom_id, id);
CREATE INDEX request_symptom_history_client ON request_symptom_history (actor_id, client_request_id)
    WHERE client_request_id IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER request_symptom_history_no_update
BEFORE UPDATE ON request_symptom_history
BEGIN
    SELECT RAISE(ABORT, 'symptom history is immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER request_symptom_history_no_delete
BEFORE DELETE ON request_symptom_history
BEGIN
    SELECT RAISE(ABORT, 'symptom history is immutable');
END;
-- +goose StatementEnd

-- +goose Down
-- Forward-only: no down migration.
