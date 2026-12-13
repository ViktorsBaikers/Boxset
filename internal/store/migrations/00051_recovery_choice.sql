-- +goose Up
-- Durable household recovery choice. Choosing a recovery scope
-- appends one immutable row fenced by the restore epoch the owner
-- read: the actor, the effective checked/excluded/unknown partition
-- as JSON, and a digest over epoch, actor and partition. History is
-- append-only; the latest row for the current epoch is the effective
-- choice, and a choice recorded under an older epoch never applies
-- after the epoch advances. Persisting a choice grants and resumes
-- nothing: it only records which dated partition the owner picked.

CREATE TABLE recovery_choice (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    restore_epoch    INTEGER NOT NULL CHECK (restore_epoch > 0),
    actor_id         INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    partition_json   TEXT NOT NULL CHECK (length(partition_json) BETWEEN 2 AND 65536 AND json_valid(partition_json)),
    partition_digest TEXT NOT NULL CHECK (length(partition_digest) = 64 AND partition_digest NOT GLOB '*[^0-9a-f]*'),
    created_at       INTEGER NOT NULL
) STRICT;

-- +goose StatementBegin
CREATE TRIGGER recovery_choice_no_update
BEFORE UPDATE ON recovery_choice
BEGIN
    SELECT RAISE(ABORT, 'recovery choice is immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER recovery_choice_no_delete
BEFORE DELETE ON recovery_choice
BEGIN
    SELECT RAISE(ABORT, 'recovery choice is immutable');
END;
-- +goose StatementEnd

-- +goose Down
-- Forward-only: no down migration.
