-- +goose Up
-- Per-dimension request policy rules and standing-demand expansion
-- ledgers. The singleton request_policy (00044) stays the master
-- switch: missing row = unknown (refuse), enabled=0 = explicitly
-- disabled. Dimension rules refine an enabled singleton per user,
-- library and quality value; members are the relational value set a
-- rule limits (at most 256 per dimension, ordinal-bounded). Dimension
-- charges record one row per (request, dimension, value) actually
-- charged, so replay never double-charges and dimension counts stay
-- exact under later policy changes. Expansion state pins the accepted
-- future rule (season), a monotonic keyset cursor over episode ids, a
-- spent-batch ledger that never refills, and per-episode target
-- membership admitted exactly once.

CREATE TABLE request_policy_rule (
    dimension      TEXT PRIMARY KEY CHECK (dimension IN ('user', 'library', 'quality')),
    revision       INTEGER NOT NULL CHECK (revision > 0),
    enabled        INTEGER NOT NULL CHECK (enabled IN (0, 1)),
    max_admissions INTEGER NOT NULL CHECK (max_admissions >= 0),
    window_seconds INTEGER NOT NULL CHECK (window_seconds > 0),
    CHECK (enabled = 0 OR max_admissions > 0)
) STRICT;

CREATE TABLE request_policy_member (
    dimension TEXT NOT NULL REFERENCES request_policy_rule (dimension) ON DELETE CASCADE,
    value     TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 128),
    ordinal   INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 255),
    PRIMARY KEY (dimension, value),
    UNIQUE (dimension, ordinal)
) STRICT;

CREATE TABLE policy_dimension_charge (
    id         INTEGER PRIMARY KEY CHECK (id > 0),
    revision   INTEGER NOT NULL CHECK (revision > 0),
    dimension  TEXT NOT NULL CHECK (dimension IN ('user', 'library', 'quality')),
    value      TEXT NOT NULL CHECK (length(value) BETWEEN 1 AND 128),
    request_id INTEGER NOT NULL REFERENCES household_request (id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL,
    UNIQUE (request_id, dimension, value)
) STRICT;
CREATE INDEX policy_dimension_charge_window ON policy_dimension_charge (dimension, value, created_at);

CREATE TABLE request_expansion_cursor (
    request_id      INTEGER PRIMARY KEY REFERENCES household_request (id) ON DELETE RESTRICT,
    revision        INTEGER NOT NULL CHECK (revision > 0),
    pinned_season   INTEGER NOT NULL CHECK (pinned_season >= 0),
    cursor_episode_id INTEGER NOT NULL CHECK (cursor_episode_id >= 0),
    spent_calls     INTEGER NOT NULL CHECK (spent_calls >= 0),
    updated_at      INTEGER NOT NULL
) STRICT;

CREATE TABLE request_expansion_target (
    request_id INTEGER NOT NULL REFERENCES household_request (id) ON DELETE RESTRICT,
    episode_id INTEGER NOT NULL REFERENCES episode (id) ON DELETE RESTRICT,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (request_id, episode_id)
) STRICT;

-- +goose Down
-- Forward-only: no down migration.
