-- +goose Up
-- Persona-indexer membership: one persona's claim on one shared
-- compat_indexer row. Deleting a membership drops only that claim;
-- the shared row survives for every other persona. Both parents use
-- RESTRICT, mirroring 00047: a parent with memberships cannot vanish
-- underneath them.

CREATE TABLE compat_indexer_membership (
    persona_key TEXT NOT NULL REFERENCES persona (key) ON DELETE RESTRICT,
    indexer_id  INTEGER NOT NULL REFERENCES compat_indexer (id) ON DELETE RESTRICT,
    created_at  INTEGER NOT NULL,
    PRIMARY KEY (persona_key, indexer_id)
) STRICT;
CREATE INDEX compat_indexer_membership_indexer ON compat_indexer_membership (indexer_id, persona_key);

-- +goose Down
-- Forward-only: no down migration.
