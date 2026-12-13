-- +goose Up
-- Household operations, first private requests and the one logical
-- delivery intent. household_operation is the durable replay/audit
-- record for account_create, request_scope_prepare and
-- request_create/request_join acceptances: no password, verifier,
-- token or protected cached result is ever stored here. The digest
-- of an account_create payload is an HMAC over the complete original
-- input under the installation digest key, keyed before any user id
-- exists, so a lost acknowledgement replays the original immutable
-- acceptance and a changed payload conflicts.

CREATE TABLE household_operation (
    id                    INTEGER PRIMARY KEY CHECK (id > 0),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    installation_ref      TEXT NOT NULL CHECK (length(installation_ref) BETWEEN 1 AND 128),
    subject_kind          TEXT NOT NULL CHECK (subject_kind IN ('user', 'local_bypass')),
    subject_user_id       INTEGER REFERENCES "user" (id) ON DELETE RESTRICT,
    qualified_bypass_scope TEXT CHECK (qualified_bypass_scope IS NULL OR (length(qualified_bypass_scope) = 64 AND qualified_bypass_scope NOT GLOB '*[^0-9a-f]*')),
    operation_code        TEXT NOT NULL CHECK (operation_code IN ('account_create', 'request_scope_prepare', 'request_create', 'request_join')),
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

-- Full replay identity: one acceptance per subject variant, operation,
-- resource and client request id.
CREATE UNIQUE INDEX household_operation_replay
    ON household_operation (installation_ref, subject_kind, subject_user_id, qualified_bypass_scope, operation_code, resource_namespace, resource_id, request_id);
-- Allocation-independent identities, resolved BEFORE any new user,
-- slot or request id is allocated, so a reused request id cannot
-- escape replay by landing on a newly allocated resource.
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

-- The first real private request: one canonical title/slot reached
-- from a member's public selection, with its own version need and
-- private links. Status is readable only by its linked members and
-- admins; the reason records why it waits.
CREATE TABLE household_request (
    id             INTEGER PRIMARY KEY CHECK (id > 0),
    revision       INTEGER NOT NULL CHECK (revision > 0),
    title_id       INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    slot_id        INTEGER NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('requested', 'awaiting_approval')),
    reason_code    TEXT NOT NULL CHECK (length(reason_code) BETWEEN 1 AND 64),
    scope_text     TEXT NOT NULL CHECK (length(scope_text) BETWEEN 1 AND 256),
    created_by     INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    created_at     INTEGER NOT NULL,
    updated_at     INTEGER NOT NULL,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;
CREATE UNIQUE INDEX household_request_open_slot
    ON household_request (slot_id) WHERE status IN ('requested', 'awaiting_approval');
CREATE INDEX household_request_creator ON household_request (created_by, id);

CREATE TABLE request_need_link (
    request_id INTEGER NOT NULL REFERENCES household_request (id) ON DELETE RESTRICT,
    need_id    INTEGER NOT NULL UNIQUE REFERENCES version_need (id) ON DELETE RESTRICT,
    user_id    INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    linked     TEXT NOT NULL CHECK (linked IN ('created', 'joined')),
    created_at INTEGER NOT NULL,
    PRIMARY KEY (request_id, need_id)
) STRICT;
CREATE INDEX request_need_link_user ON request_need_link (user_id, request_id);

-- One logical delivery intent per accepted request, with one
-- subordinate handoff per recipient admin progressing independently.
CREATE TABLE delivery_intent (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    revision      INTEGER NOT NULL CHECK (revision > 0),
    request_id    INTEGER NOT NULL UNIQUE REFERENCES household_request (id) ON DELETE RESTRICT,
    operation_id  INTEGER NOT NULL REFERENCES household_operation (id) ON DELETE RESTRICT,
    state         TEXT NOT NULL CHECK (state IN ('queued', 'handed_off')),
    created_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE delivery_handoff (
    id                INTEGER PRIMARY KEY CHECK (id > 0),
    revision          INTEGER NOT NULL CHECK (revision > 0),
    intent_id         INTEGER NOT NULL REFERENCES delivery_intent (id) ON DELETE RESTRICT,
    recipient_user_id INTEGER NOT NULL REFERENCES "user" (id) ON DELETE RESTRICT,
    state             TEXT NOT NULL CHECK (state IN ('pending', 'delivered')),
    created_at        INTEGER NOT NULL,
    UNIQUE (intent_id, recipient_user_id)
) STRICT;

CREATE TABLE delivery_config (
    id       INTEGER PRIMARY KEY CHECK (id = 1),
    revision INTEGER NOT NULL CHECK (revision > 0),
    enabled  INTEGER NOT NULL CHECK (enabled IN (0, 1))
) STRICT;
INSERT INTO delivery_config (id, revision, enabled) VALUES (1, 1, 1);

-- +goose Down
-- Forward-only: no down migration.
