-- +goose Up
-- Durable household module state: one row for the household module
-- key carrying its lifecycle state and the revision each transition
-- bumps. The row is the restart truth; the in-memory participant
-- mirrors it and reloads it on install. Transitions are
-- compare-and-swap updates on revision. updated_by is the acting
-- user when a caller transaction names one, else NULL for a system
-- transition. Persisting a state grants and resumes nothing: it
-- only records whether new ordinary household admission is open.

CREATE TABLE household_module_state (
    module_key TEXT PRIMARY KEY CHECK (module_key = 'household'),
    state      TEXT NOT NULL CHECK (state IN ('enabled', 'stopping', 'disabled')),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    updated_at INTEGER NOT NULL CHECK (updated_at >= 0),
    updated_by INTEGER REFERENCES "user" (id) ON DELETE RESTRICT
) STRICT;

INSERT INTO household_module_state (module_key, state, revision, updated_at, updated_by)
VALUES ('household', 'enabled', 1, 0, NULL);

-- +goose Down
-- Forward-only: no down migration.
