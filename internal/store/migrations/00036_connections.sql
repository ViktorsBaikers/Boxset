-- +goose Up
-- Connection destinations: one configured outbound target per row, its
-- validated origin and certificate pin, the sealed-credential binding and
-- the recorded test attempts. A credential's bytes live only in the sealed
-- secret records; this schema names their id and version, never a value.

CREATE TABLE connection (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    kind       TEXT NOT NULL CHECK (kind IN ('webhook')),
    name       TEXT NOT NULL CHECK (length(name) BETWEEN 1 AND 128),
    url        TEXT NOT NULL CHECK (length(url) BETWEEN 1 AND 2048),
    private    INTEGER NOT NULL DEFAULT 0 CHECK (private IN (0, 1)),
    enabled    INTEGER NOT NULL DEFAULT 1 CHECK (enabled IN (0, 1)),
    revision   INTEGER NOT NULL DEFAULT 1 CHECK (revision >= 1),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;

CREATE TABLE connection_target (
    connection_id INTEGER PRIMARY KEY REFERENCES connection (id) ON DELETE CASCADE,
    scheme        TEXT NOT NULL CHECK (scheme IN ('http', 'https')),
    host          TEXT NOT NULL CHECK (length(host) BETWEEN 1 AND 253),
    port          INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
    pin           TEXT NOT NULL DEFAULT '' CHECK (length(pin) IN (0, 64)),
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE connection_secret (
    connection_id INTEGER PRIMARY KEY REFERENCES connection (id) ON DELETE CASCADE,
    secret_id     INTEGER NOT NULL,
    version       INTEGER NOT NULL CHECK (version >= 1),
    purpose       TEXT NOT NULL CHECK (length(purpose) BETWEEN 1 AND 128),
    key_id        TEXT NOT NULL CHECK (length(key_id) BETWEEN 1 AND 128),
    updated_at    INTEGER NOT NULL
) STRICT;

CREATE TABLE connection_attempt (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    connection_id INTEGER NOT NULL REFERENCES connection (id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('test')),
    status        TEXT NOT NULL CHECK (status IN ('delivered', 'refused', 'failed', 'pin_changed', 'unknown')),
    reason        TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    status_code   INTEGER NOT NULL DEFAULT 0 CHECK (status_code BETWEEN 0 AND 599),
    actual_pin    TEXT NOT NULL DEFAULT '' CHECK (length(actual_pin) IN (0, 64)),
    created_at    INTEGER NOT NULL
) STRICT;

CREATE INDEX connection_attempt_page ON connection_attempt (connection_id, id);

-- +goose Down
-- Forward-only: connection rows, targets, secret bindings and attempts stay admitted.
