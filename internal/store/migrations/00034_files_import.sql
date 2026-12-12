-- +goose Up
-- The files catalogue: one bounded scan generation of rooted observations,
-- sealed complete before it may become the active inventory. A generation
-- is written only while staging; once it leaves staging its observations
-- are immutable (triggers below), so a later scan can never rewrite the
-- last complete inventory it replaces. Observations grant no ownership:
-- there is no managed-file link in this introduction.

CREATE TABLE file_catalogue_generation (
    id             INTEGER PRIMARY KEY CHECK (id > 0),
    root_path      TEXT NOT NULL CHECK (length(root_path) BETWEEN 1 AND 2048),
    state          TEXT NOT NULL CHECK (state IN ('staging', 'complete', 'partial', 'failed')),
    entry_count    INTEGER NOT NULL DEFAULT 0 CHECK (entry_count >= 0),
    candidate_count INTEGER NOT NULL DEFAULT 0 CHECK (candidate_count >= 0),
    unknown_count  INTEGER NOT NULL DEFAULT 0 CHECK (unknown_count >= 0),
    created_at     INTEGER NOT NULL,
    completed_at   INTEGER,
    activated_at   INTEGER,
    CHECK ((state = 'staging' AND completed_at IS NULL AND activated_at IS NULL)
        OR (state IN ('complete', 'partial', 'failed') AND completed_at IS NOT NULL)
        )
) STRICT;

CREATE TABLE file_observation (
    id                  INTEGER PRIMARY KEY CHECK (id > 0),
    generation_id       INTEGER NOT NULL REFERENCES file_catalogue_generation (id) ON DELETE RESTRICT,
    raw_relative_path   TEXT NOT NULL CHECK (length(raw_relative_path) BETWEEN 1 AND 1024),
    path_key            TEXT NOT NULL CHECK (length(path_key) BETWEEN 1 AND 1024),
    size_bytes          INTEGER NOT NULL CHECK (size_bytes >= 0),
    mtime_ns            INTEGER NOT NULL,
    kind                TEXT NOT NULL CHECK (kind IN ('media', 'subtitle', 'image', 'metadata', 'extra', 'unknown')),
    classification      TEXT NOT NULL CHECK (classification IN ('candidate', 'unmatched', 'unknown')),
    observed_at         INTEGER NOT NULL,
    UNIQUE (generation_id, raw_relative_path)
) STRICT;

CREATE INDEX file_observation_generation_page ON file_observation (generation_id, id);
CREATE INDEX file_observation_generation_path ON file_observation (generation_id, path_key, id);
CREATE INDEX file_catalogue_generation_state ON file_catalogue_generation (state, id);
-- +goose StatementBegin
CREATE TRIGGER file_observation_staging_insert
BEFORE INSERT ON file_observation
WHEN NOT EXISTS (SELECT 1 FROM file_catalogue_generation WHERE id = NEW.generation_id AND state = 'staging')
BEGIN
    SELECT RAISE(ABORT, 'observation into a sealed generation');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER file_observation_terminal_update
BEFORE UPDATE ON file_observation
WHEN EXISTS (SELECT 1 FROM file_catalogue_generation WHERE id = OLD.generation_id AND state <> 'staging')
BEGIN
    SELECT RAISE(ABORT, 'observation of a sealed generation is immutable');
END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER file_observation_terminal_delete
BEFORE DELETE ON file_observation
WHEN EXISTS (SELECT 1 FROM file_catalogue_generation WHERE id = OLD.generation_id AND state <> 'staging')
BEGIN
    SELECT RAISE(ABORT, 'observation of a sealed generation is immutable');
END;
-- +goose StatementEnd

-- +goose Down
-- Forward-only: catalogue generations and their observations stay admitted.
