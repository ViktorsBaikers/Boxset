-- +goose Up
-- Poll state, the tracked-item registry, per-member queue outcomes and the
-- activity history. The accepted selected-work scope in 00017 and the physical
-- placement receipts in 00018 stay the owners of identity and evidence; this
-- migration adds the queue projection those rows feed and the immutable
-- outcome keys a completed import records.

-- One tracked client item. The unique pair is the client's own identity; a
-- completed observation never rewrites an item into a second row. The queue
-- state is the item's current truth, and the two instants retain the healthy
-- completion-to-import-start delay AC-010 reports.
CREATE TABLE download_item (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    client_id          TEXT NOT NULL REFERENCES client_config (id) ON DELETE RESTRICT,
    selected_work_id   INTEGER REFERENCES selected_work (id) ON DELETE RESTRICT,
    item_id            TEXT NOT NULL CHECK (length(item_id) BETWEEN 1 AND 512),
    protocol           TEXT NOT NULL CHECK (protocol IN ('torrent', 'usenet')),
    name               TEXT NOT NULL DEFAULT '' CHECK (length(CAST(name AS BLOB)) <= 4096),
    size_bytes         INTEGER NOT NULL DEFAULT 0 CHECK (size_bytes >= 0),
    state              TEXT NOT NULL CHECK (state IN ('downloading', 'failed', 'import_pending', 'import_blocked', 'importing', 'imported', 'ignored')),
    reason             TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    completed_at       INTEGER,
    import_started_at  INTEGER,
    revision           INTEGER NOT NULL CHECK (revision > 0),
    created_at         INTEGER NOT NULL,
    updated_at         INTEGER NOT NULL,
    UNIQUE (client_id, item_id)
) STRICT;

CREATE INDEX download_item_state ON download_item (state, id);
CREATE INDEX download_item_work ON download_item (selected_work_id) WHERE selected_work_id IS NOT NULL;

-- One ordered observation of one client item. A poll sequence is monotonic per
-- client; a session reset starts a new generation and sequence at zero instead
-- of aliasing an old ordinal.
CREATE TABLE download_observation (
    id           INTEGER PRIMARY KEY CHECK (id > 0),
    client_id    TEXT NOT NULL REFERENCES client_config (id) ON DELETE RESTRICT,
    item_id      TEXT NOT NULL CHECK (length(item_id) BETWEEN 1 AND 512),
    generation   INTEGER NOT NULL CHECK (generation >= 0),
    sequence     INTEGER NOT NULL CHECK (sequence >= 0),
    state        TEXT NOT NULL CHECK (state IN ('downloading', 'completed', 'failed', 'removed')),
    reason       TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    observed_at  INTEGER NOT NULL,
    UNIQUE (client_id, generation, sequence)
) STRICT;

CREATE INDEX download_observation_item ON download_observation (client_id, item_id, id);

-- One poll session per client. Only one row may be running; a second request
-- while it runs increments the coalesced counter and returns without a second
-- external call. A lost session advances the generation and clears the cursor.
CREATE TABLE download_poll (
    client_id     TEXT PRIMARY KEY REFERENCES client_config (id) ON DELETE CASCADE,
    generation    INTEGER NOT NULL DEFAULT 0 CHECK (generation >= 0),
    state         TEXT NOT NULL CHECK (state IN ('idle', 'running')),
    coalesced     INTEGER NOT NULL DEFAULT 0 CHECK (coalesced >= 0),
    started_at    INTEGER,
    finished_at   INTEGER,
    reset_at      INTEGER,
    revision      INTEGER NOT NULL CHECK (revision > 0)
) STRICT;

-- The one configured client poll interval. The parity clamp is both a column
-- check and the read path: the default is one minute and the floor is one
-- minute, so no stored value can poll faster than the provider contract.
CREATE TABLE download_poll_config (
    id               INTEGER PRIMARY KEY CHECK (id = 1),
    interval_seconds INTEGER NOT NULL DEFAULT 60 CHECK (interval_seconds >= 60),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    updated_at       INTEGER NOT NULL
) STRICT;

INSERT INTO download_poll_config (id, interval_seconds, revision, updated_at)
VALUES (1, 60, 1, 0);

-- One immutable outcome key per selected member. The identity, source event,
-- material, profile binding and observation references freeze on first write;
-- only the state, reason, check and placement references may advance. A
-- pending member stays pending while an admitted sibling imports.
CREATE TABLE download_outcome (
    id                    INTEGER PRIMARY KEY CHECK (id > 0),
    selected_work_id      INTEGER NOT NULL,
    slot_id               INTEGER NOT NULL,
    ordinal               INTEGER NOT NULL CHECK (ordinal > 0),
    state                 TEXT NOT NULL CHECK (state IN ('pending', 'importing', 'imported', 'blocked', 'failed', 'ignored')),
    reason                TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    observation_id        INTEGER REFERENCES grab_observation (id) ON DELETE RESTRICT,
    admission_id          INTEGER REFERENCES grab_observation (id) ON DELETE RESTRICT,
    intent_id             INTEGER REFERENCES grab_intent (id) ON DELETE RESTRICT,
    submission_id         INTEGER REFERENCES grab_submission (id) ON DELETE RESTRICT,
    execution_id          INTEGER REFERENCES auth_execution (id) ON DELETE RESTRICT,
    imported_identity     TEXT NOT NULL DEFAULT '' CHECK (length(imported_identity) <= 256),
    imported_material     TEXT NOT NULL DEFAULT '' CHECK (length(imported_material) <= 256),
    source_profile_binding TEXT CHECK (source_profile_binding IS NULL OR (json_valid(source_profile_binding) AND length(source_profile_binding) <= 4096)),
    source_header         TEXT NOT NULL DEFAULT '' CHECK (length(source_header) <= 65536),
    release_key           TEXT NOT NULL DEFAULT '' CHECK (length(release_key) <= 256),
    evidence_sha256       TEXT NOT NULL DEFAULT '' CHECK (evidence_sha256 = '' OR (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*')),
    check_state           TEXT NOT NULL DEFAULT 'pending' CHECK (check_state IN ('pending', 'verified', 'failed')),
    binding_sha256        TEXT NOT NULL DEFAULT '' CHECK (binding_sha256 = '' OR (length(binding_sha256) = 64 AND binding_sha256 NOT GLOB '*[^0-9a-f]*')),
    operation_id          INTEGER REFERENCES fileplace_file_operation (id) ON DELETE RESTRICT,
    publication_receipt_id INTEGER REFERENCES fileplace_publication_receipt (id) ON DELETE RESTRICT,
    bin_entry_id          INTEGER REFERENCES fileplace_bin_entry (id) ON DELETE RESTRICT,
    revision              INTEGER NOT NULL CHECK (revision > 0),
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    UNIQUE (selected_work_id, slot_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX download_outcome_state ON download_outcome (state, selected_work_id, slot_id);

-- The accepted identity, source and evidence columns never change after insert.
-- +goose StatementBegin
CREATE TRIGGER download_outcome_immutable_keys BEFORE UPDATE OF
    selected_work_id, slot_id, ordinal, observation_id, admission_id, intent_id,
    submission_id, execution_id, imported_identity, imported_material,
    source_profile_binding, source_header, release_key, evidence_sha256,
    binding_sha256, created_at
ON download_outcome
BEGIN
    SELECT RAISE(ABORT, 'download_outcome immutable key');
END;
-- +goose StatementEnd

-- One producer stage observation for a selected member. The queue owns the
-- stage vocabulary and the timestamps; a producer only reports primitives.
CREATE TABLE download_stage (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    stage            TEXT NOT NULL CHECK (stage IN ('download', 'identify', 'place', 'publish')),
    state            TEXT NOT NULL CHECK (state IN ('started', 'finished', 'failed')),
    reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    observed_at      INTEGER NOT NULL,
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE CASCADE
) STRICT;

CREATE INDEX download_stage_member ON download_stage (selected_work_id, slot_id, id);

-- One durable activity history row. A native row names its own operation; an
-- imported row names the source event identity and carries the complete generic
-- imported detail in one bounded body. Movie rows are title-only; the optional
-- episode/part columns are the Series owner's later mapping. The unique key is
-- the canonical event identity, never the observation time or provenance hash.
CREATE TABLE download_history (
    id                     INTEGER PRIMARY KEY CHECK (id > 0),
    kind                   TEXT NOT NULL CHECK (kind IN ('native_operation', 'imported_source')),
    title_id               INTEGER NOT NULL REFERENCES title (id) ON DELETE CASCADE,
    slot_id                INTEGER REFERENCES slot (id) ON DELETE SET NULL,
    episode_id             INTEGER CHECK (episode_id IS NULL OR episode_id > 0),
    required_part_id       INTEGER CHECK (required_part_id IS NULL OR required_part_id > 0),
    native_operation_id    INTEGER CHECK (native_operation_id IS NULL OR native_operation_id > 0),
    imported_identity      TEXT NOT NULL DEFAULT '' CHECK (length(imported_identity) <= 256),
    imported_material      TEXT NOT NULL DEFAULT '' CHECK (length(imported_material) <= 256),
    event_key              TEXT NOT NULL CHECK (length(event_key) BETWEEN 1 AND 320),
    event_time             INTEGER NOT NULL,
    observed_at            INTEGER NOT NULL,
    source_header          TEXT NOT NULL DEFAULT '' CHECK (length(source_header) <= 65536),
    indexer_name           TEXT,
    source_profile_binding TEXT CHECK (source_profile_binding IS NULL OR (json_valid(source_profile_binding) AND length(source_profile_binding) <= 4096)),
    retention_route        TEXT NOT NULL DEFAULT '' CHECK (length(retention_route) <= 64),
    retained_nulls         TEXT CHECK (retained_nulls IS NULL OR (json_valid(retained_nulls) AND length(retained_nulls) <= 65536)),
    detail                 TEXT NOT NULL CHECK (json_valid(detail) AND length(CAST(detail AS BLOB)) <= 1048576),
    created_at             INTEGER NOT NULL,
    CHECK ((kind = 'native_operation' AND native_operation_id IS NOT NULL AND imported_identity = '')
        OR (kind = 'imported_source' AND native_operation_id IS NULL AND imported_identity <> '')),
    UNIQUE (event_key)
) STRICT;

CREATE UNIQUE INDEX download_history_native ON download_history (native_operation_id) WHERE kind = 'native_operation';
CREATE UNIQUE INDEX download_history_imported ON download_history (imported_identity) WHERE kind = 'imported_source';
CREATE INDEX download_history_title ON download_history (title_id, id);
CREATE INDEX download_history_seek ON download_history (title_id, event_time, id);

-- The generic plural mapping of one imported history row. Movie rows carry no
-- rows here; an imported Series event may name several episode/part/file links
-- without losing any of them on read.
CREATE TABLE download_history_mapping (
    history_id        INTEGER NOT NULL REFERENCES download_history (id) ON DELETE CASCADE,
    ordinal           INTEGER NOT NULL CHECK (ordinal >= 0),
    episode_id        INTEGER CHECK (episode_id IS NULL OR episode_id > 0),
    required_part_id  INTEGER CHECK (required_part_id IS NULL OR required_part_id > 0),
    file_path         TEXT NOT NULL DEFAULT '' CHECK (length(CAST(file_path AS BLOB)) <= 1024),
    evidence          TEXT NOT NULL DEFAULT '' CHECK (length(evidence) <= 256),
    PRIMARY KEY (history_id, ordinal),
    CHECK ((episode_id IS NULL) = (required_part_id IS NULL))
) STRICT;

-- An item-bound removal request. A member removal in 00017 stays the accepted
-- operation; this row records the queue item it applies to so a retry aliases
-- one external effect per item.
CREATE TABLE download_removal (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    client_id        TEXT NOT NULL REFERENCES client_config (id) ON DELETE RESTRICT,
    item_id          TEXT NOT NULL CHECK (length(item_id) BETWEEN 1 AND 512),
    execution_id     INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    state            TEXT NOT NULL CHECK (state IN ('requested', 'unknown', 'removed', 'failed')),
    reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    UNIQUE (selected_work_id, slot_id, execution_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE RESTRICT
) STRICT;

-- +goose Down
DROP TABLE download_removal;
DROP TABLE download_history_mapping;
DROP TABLE download_history;
DROP TABLE download_stage;
DROP TRIGGER download_outcome_immutable_keys;
DROP TABLE download_outcome;
DROP TABLE download_poll_config;
DROP TABLE download_poll;
DROP TABLE download_observation;
DROP TABLE download_item;
