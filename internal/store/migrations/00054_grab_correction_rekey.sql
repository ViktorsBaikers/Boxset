-- +goose Up
-- One operation can carry several payload-distinct corrections: Q1 and a
-- later Q2 for the same grab or removal are separate immutable records.
-- The replay key therefore widens from (namespace, operation_id) to
-- (namespace, operation_id, payload_sha256). The UNIQUE clause cannot
-- widen in place, so grab_correction is rebuilt parent-down (the 00044
-- precedent) with every row, the state index and the member table's
-- foreign key preserved.

PRAGMA defer_foreign_keys = ON;

ALTER TABLE grab_correction RENAME TO grab_correction_old;

CREATE TABLE grab_correction_new (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    namespace          TEXT NOT NULL CHECK (namespace IN ('grab', 'removal')),
    operation_id       INTEGER NOT NULL CHECK (operation_id > 0),
    execution_id       INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    subject_key        TEXT NOT NULL CHECK (length(subject_key) = 64 AND subject_key NOT GLOB '*[^0-9a-f]*'),
    member_denominator INTEGER NOT NULL CHECK (member_denominator > 0),
    payload_sha256     TEXT NOT NULL CHECK (length(payload_sha256) = 64 AND payload_sha256 NOT GLOB '*[^0-9a-f]*'),
    binding_sha256     TEXT NOT NULL CHECK (length(binding_sha256) = 64 AND binding_sha256 NOT GLOB '*[^0-9a-f]*'),
    state              TEXT NOT NULL CHECK (state IN ('accepted', 'recorded', 'unknown')),
    created_at         INTEGER NOT NULL,
    UNIQUE (namespace, operation_id, payload_sha256)
) STRICT;

INSERT INTO grab_correction_new
    (id, namespace, operation_id, execution_id, subject_key, member_denominator,
     payload_sha256, binding_sha256, state, created_at)
SELECT id, namespace, operation_id, execution_id, subject_key, member_denominator,
     payload_sha256, binding_sha256, state, created_at
FROM grab_correction_old;

ALTER TABLE grab_correction_new RENAME TO grab_correction;

PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'grab_correction_old', 'grab_correction')
WHERE type = 'table' AND name IN ('grab_correction_member');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000054;

DROP TABLE grab_correction_old;

CREATE INDEX grab_correction_state ON grab_correction (state, id);

-- +goose Down
-- Forward-only: no down migration.
