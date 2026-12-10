-- +goose Up
-- One persisted slot-automation owner. This is an additive relation: the
-- incumbent auth_execution origins and every row it already holds stay exactly
-- as they are. A Follow capture names the exact scope revision it was accepted
-- under, the install restore epoch it belongs to and the finite lifetime of the
-- grant. Only one active owner may exist for one slot; a new accepted scope
-- revokes the old owner in the same transaction.

CREATE TABLE auth_automation_slot (
    id              INTEGER PRIMARY KEY CHECK (id > 0),
    revision        INTEGER NOT NULL CHECK (revision > 0),
    title_id        INTEGER NOT NULL,
    slot_id         INTEGER NOT NULL,
    restore_epoch   INTEGER NOT NULL CHECK (restore_epoch > 0),
    scope_namespace TEXT NOT NULL CHECK (scope_namespace = 'library.series_scope_policy'),
    scope_id        INTEGER NOT NULL CHECK (scope_id > 0),
    scope_revision  INTEGER NOT NULL CHECK (scope_revision > 0),
    state           TEXT NOT NULL CHECK (state IN ('active', 'paused', 'stopped', 'revoked')),
    expires_at      INTEGER CHECK (expires_at IS NULL OR expires_at > 0),
    created_at      INTEGER NOT NULL CHECK (created_at >= 0),
    revoked_at      INTEGER CHECK (revoked_at IS NULL OR revoked_at >= 0),
    CHECK ((state = 'revoked') = (revoked_at IS NOT NULL)),
    CHECK (expires_at IS NULL OR expires_at > created_at),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE CASCADE
) STRICT;

-- One standing automation owner per slot. A changed accepted scope revokes the
-- old row before the new active row is written, so the head cannot fork.
CREATE UNIQUE INDEX auth_automation_slot_active ON auth_automation_slot (title_id, slot_id)
    WHERE state = 'active';
CREATE INDEX auth_automation_slot_scope ON auth_automation_slot (scope_namespace, scope_id, scope_revision);

-- +goose Down
-- Forward-only: the additive relation stays.
