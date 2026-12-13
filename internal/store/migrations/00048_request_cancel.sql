-- +goose Up
-- Durable request cancellation. household_request gains the terminal
-- 'cancelled' status and household_operation the 'request_cancel'
-- operation code; both CHECKs cannot widen in place, so each parent
-- is rebuilt parent-down (the 00044 precedent) with every row, index
-- and child reference preserved. A request reaches 'cancelled' only
-- when its last linked member cancels; the cancelled row stays
-- readable by its creator as cancelled.

PRAGMA defer_foreign_keys = ON;

ALTER TABLE household_request RENAME TO household_request_old;

CREATE TABLE household_request_new (
    id          INTEGER PRIMARY KEY CHECK (id > 0),
    revision    INTEGER NOT NULL CHECK (revision > 0),
    title_id    INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    slot_id     INTEGER NOT NULL,
    status      TEXT NOT NULL CHECK (status IN ('requested', 'awaiting_approval', 'approved', 'denied', 'cancelled')),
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
WHERE type = 'table' AND name IN ('request_need_link', 'delivery_intent', 'request_decision', 'limit_charge', 'policy_dimension_charge', 'request_expansion_cursor', 'request_expansion_target');
PRAGMA writable_schema = OFF;

DROP TABLE household_request_old;

CREATE UNIQUE INDEX household_request_open_slot
    ON household_request (slot_id) WHERE status IN ('requested', 'awaiting_approval');
CREATE INDEX household_request_creator ON household_request (created_by, id);

ALTER TABLE household_operation RENAME TO household_operation_old;

CREATE TABLE household_operation_new (
    id                    INTEGER PRIMARY KEY CHECK (id > 0),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    installation_ref      TEXT NOT NULL CHECK (length(installation_ref) BETWEEN 1 AND 128),
    subject_kind          TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass')),
    subject_user_id       INTEGER REFERENCES "user" (id) ON DELETE RESTRICT,
    qualified_bypass_scope TEXT CHECK (qualified_bypass_scope IS NULL OR (length(qualified_bypass_scope) = 64 AND qualified_bypass_scope NOT GLOB '*[^0-9a-f]*')),
    operation_code        TEXT NOT NULL CHECK (operation_code IN ('account_create', 'request_scope_prepare', 'request_create', 'request_join', 'request_cancel')),
    resource_namespace    TEXT NOT NULL CHECK (length(resource_namespace) BETWEEN 1 AND 64),
    resource_id           INTEGER NOT NULL CHECK (resource_id > 0),
    request_id            TEXT NOT NULL CHECK (length(request_id) BETWEEN 1 AND 128),
    payload_digest        TEXT NOT NULL CHECK (length(payload_digest) = 64 AND payload_digest NOT GLOB '*[^0-9a-f]*'),
    digest_key_id         TEXT CHECK (digest_key_id IS NULL OR (length(digest_key_id) = 64 AND digest_key_id NOT GLOB '*[^0-9a-f]*')),
    state                 TEXT NOT NULL CHECK (state IN ('accepted', 'completed', 'review', 'retired')),
    result_namespace      TEXT,
    result_id             INTEGER CHECK (result_id IS NULL OR result_id > 0),
    result_revision       INTEGER CHECK (result_revision IS NULL OR result_revision > 0),
    result_digest         TEXT CHECK (result_digest IS NULL OR (length(result_digest) = 64 AND result_digest NOT GLOB '*[^0-9a-f]*')),
    created_at            INTEGER NOT NULL,
    CHECK ((subject_kind = 'user' AND subject_user_id IS NOT NULL AND qualified_bypass_scope IS NULL)
        OR (subject_kind = 'local_bypass' AND subject_user_id IS NULL AND qualified_bypass_scope IS NOT NULL)),
    CHECK ((result_namespace IS NULL) = (result_id IS NULL) AND (result_id IS NULL) = (result_revision IS NULL)),
    CHECK (operation_code <> 'account_create' OR (resource_namespace = 'user' AND result_namespace = 'user' AND digest_key_id IS NOT NULL)),
    CHECK (operation_code <> 'request_scope_prepare' OR subject_kind = 'user')
) STRICT;

INSERT INTO household_operation_new
    (id, revision, installation_ref, subject_kind, subject_user_id, qualified_bypass_scope,
     operation_code, resource_namespace, resource_id, request_id, payload_digest, digest_key_id,
     state, result_namespace, result_id, result_revision, result_digest, created_at)
SELECT id, revision, installation_ref, subject_kind, subject_user_id, qualified_bypass_scope,
     operation_code, resource_namespace, resource_id, request_id, payload_digest, digest_key_id,
     state, result_namespace, result_id, result_revision, result_digest, created_at
FROM household_operation_old;

ALTER TABLE household_operation_new RENAME TO household_operation;

PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'household_operation_old', 'household_operation')
WHERE type = 'table' AND name IN ('delivery_intent');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000048;

DROP TABLE household_operation_old;

CREATE UNIQUE INDEX household_operation_replay
    ON household_operation (installation_ref, subject_kind, subject_user_id, qualified_bypass_scope, operation_code, resource_namespace, resource_id, request_id);
CREATE UNIQUE INDEX household_account_create_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code = 'account_create';
CREATE UNIQUE INDEX household_account_create_bypass_once
    ON household_operation (installation_ref, qualified_bypass_scope, operation_code, request_id)
    WHERE subject_kind = 'local_bypass' AND operation_code = 'account_create';
CREATE UNIQUE INDEX household_request_accept_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code IN ('request_create', 'request_join');
CREATE UNIQUE INDEX household_request_scope_prepare_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code = 'request_scope_prepare';
CREATE UNIQUE INDEX household_request_cancel_user_once
    ON household_operation (installation_ref, subject_user_id, operation_code, request_id)
    WHERE subject_kind = 'user' AND operation_code = 'request_cancel';

-- +goose Down
-- Forward-only: no down migration.
