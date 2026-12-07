-- +goose Up
-- Durable decision output: one pass, its ranked candidates, the file
-- evaluation and the ordered spec traces. The pass, candidates, evaluation and
-- traces commit as one transaction or not at all. Only this file owns these
-- tables; the release/artifact owners arrive later and no candidate carries a
-- foreign key to them.

-- The evaluation's composite parent: a file belongs to exactly one slot.
CREATE UNIQUE INDEX file_slot_identity ON file (id, slot_id);

CREATE TABLE decision_pass (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    kind             TEXT NOT NULL CHECK (kind IN ('release', 'file')),
    title_id         INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    slot_id          INTEGER NOT NULL REFERENCES slot (id) ON DELETE CASCADE,
    profile_revision INTEGER NOT NULL CHECK (profile_revision > 0),
    input_digest     TEXT NOT NULL CHECK (length(input_digest) = 64 AND input_digest NOT GLOB '*[^0-9a-f]*'),
    candidate_count  INTEGER NOT NULL CHECK (candidate_count >= 0),
    committed_at     INTEGER NOT NULL,
    UNIQUE (id, slot_id),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id)
) STRICT;

CREATE INDEX decision_pass_slot ON decision_pass (slot_id, kind, id);

CREATE TABLE decision_candidate (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    pass_id       INTEGER NOT NULL REFERENCES decision_pass (id) ON DELETE CASCADE,
    rank          INTEGER CHECK (rank IS NULL OR rank > 0),
    outcome       TEXT NOT NULL CHECK (outcome IN ('accepted', 'rejected', 'review')),
    decision_type TEXT NOT NULL CHECK (length(decision_type) BETWEEN 1 AND 64),
    decision_code TEXT NOT NULL CHECK (length(decision_code) BETWEEN 1 AND 64),
    release_ref   TEXT NOT NULL CHECK (length(release_ref) BETWEEN 1 AND 512),
    rank_input    TEXT NOT NULL CHECK (json_valid(rank_input)),
    UNIQUE (pass_id, release_ref),
    UNIQUE (pass_id, id),
    CHECK ((outcome = 'accepted') = (rank IS NOT NULL))
) STRICT;

CREATE UNIQUE INDEX decision_candidate_rank ON decision_candidate (pass_id, rank) WHERE rank IS NOT NULL;
CREATE INDEX decision_candidate_release ON decision_candidate (pass_id, release_ref);

CREATE TABLE decision_file_evaluation (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    pass_id      INTEGER NOT NULL REFERENCES decision_pass (id) ON DELETE CASCADE,
    file_id      INTEGER NOT NULL REFERENCES file (id) ON DELETE CASCADE,
    slot_id      INTEGER NOT NULL REFERENCES slot (id) ON DELETE CASCADE,
    outcome      TEXT NOT NULL CHECK (outcome IN ('accept', 'reject', 'review')),
    code         TEXT NOT NULL CHECK (length(code) BETWEEN 1 AND 64),
    evaluated_at INTEGER NOT NULL,
    UNIQUE (pass_id),
    UNIQUE (pass_id, id),
    FOREIGN KEY (pass_id, slot_id) REFERENCES decision_pass (id, slot_id),
    FOREIGN KEY (file_id, slot_id) REFERENCES file (id, slot_id)
) STRICT;

CREATE TABLE decision_trace (
    id            INTEGER PRIMARY KEY CHECK (id > 0),
    pass_id       INTEGER NOT NULL REFERENCES decision_pass (id) ON DELETE CASCADE,
    candidate_id  INTEGER,
    evaluation_id INTEGER,
    ordinal       INTEGER NOT NULL CHECK (ordinal > 0),
    spec_type     TEXT NOT NULL CHECK (spec_type IN ('allowed', 'cutoff', 'size', 'already_have', 'blocklist', 'minimum_availability', 'file')),
    outcome       TEXT NOT NULL CHECK (outcome IN ('accept', 'reject', 'review')),
    code          TEXT NOT NULL CHECK (length(code) BETWEEN 1 AND 64),
    detail        TEXT NOT NULL CHECK (length(CAST(detail AS BLOB)) <= 4096),
    created_at    INTEGER NOT NULL,
    UNIQUE (pass_id, ordinal),
    CHECK ((candidate_id IS NULL) <> (evaluation_id IS NULL)),
    FOREIGN KEY (pass_id, candidate_id) REFERENCES decision_candidate (pass_id, id),
    FOREIGN KEY (pass_id, evaluation_id) REFERENCES decision_file_evaluation (pass_id, id)
) STRICT;

CREATE INDEX decision_trace_candidate ON decision_trace (pass_id, candidate_id, ordinal);
CREATE INDEX decision_trace_evaluation ON decision_trace (pass_id, evaluation_id, ordinal);

-- +goose Down
DROP TABLE decision_trace;
DROP TABLE decision_file_evaluation;
DROP TABLE decision_candidate;
DROP TABLE decision_pass;
DROP INDEX file_slot_identity;
