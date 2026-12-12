-- +goose Up
-- Versions: per-library configuration, per-slot policy/destination, active
-- needs and exact keeps, loss grants, retirement scope/receipts/suppression
-- and the resumable backfill cursor. Every table is STRICT; references use
-- RESTRICT so accepted intent, ownership and history are never lost by a
-- cascade. The selection rows are the canonical selection identity this
-- model's accepted-policy association binds to; ordinal identity is the
-- (selection, revision, ordinal) tuple and is never renumbered.

CREATE TABLE library_selection (
    id       INTEGER NOT NULL CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision > 0),
    mode     TEXT NOT NULL CHECK (mode IN ('browse', 'versions')),
    state    TEXT NOT NULL CHECK (state IN ('inactive', 'active', 'cancelled', 'exhausted')),
    PRIMARY KEY (id, revision)
) STRICT;

CREATE TABLE library_selection_item (
    selection_id     INTEGER NOT NULL,
    selection_revision INTEGER NOT NULL CHECK (selection_revision > 0),
    ordinal          INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 999999),
    title_id         INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    library_id       INTEGER REFERENCES library (id) ON DELETE RESTRICT,
    PRIMARY KEY (selection_id, selection_revision, ordinal),
    UNIQUE (selection_id, selection_revision, ordinal, slot_id, title_id),
    FOREIGN KEY (selection_id, selection_revision) REFERENCES library_selection (id, revision) ON DELETE RESTRICT,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE library_selection_item_target (
    selection_id     INTEGER NOT NULL,
    selection_revision INTEGER NOT NULL CHECK (selection_revision > 0),
    ordinal          INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 999999),
    target_id        INTEGER NOT NULL REFERENCES library_target (id) ON DELETE RESTRICT,
    PRIMARY KEY (selection_id, selection_revision, ordinal, target_id),
    FOREIGN KEY (selection_id, selection_revision, ordinal)
        REFERENCES library_selection_item (selection_id, selection_revision, ordinal) ON DELETE RESTRICT
) STRICT;

CREATE TABLE library_version_config (
    library_id           INTEGER PRIMARY KEY REFERENCES library (id) ON DELETE RESTRICT,
    revision             INTEGER NOT NULL CHECK (revision > 0),
    kind                 TEXT NOT NULL CHECK (kind IN ('movie', 'series', 'mixed')),
    display_language     TEXT NOT NULL CHECK (length(display_language) BETWEEN 1 AND 64),
    numbering_order      TEXT NOT NULL CHECK (length(numbering_order) BETWEEN 1 AND 128 AND numbering_order NOT GLOB '*[^A-Za-z0-9._:-]*'),
    numbering_revision   INTEGER NOT NULL CHECK (numbering_revision > 0),
    restriction_mode     TEXT NOT NULL CHECK (restriction_mode IN ('unrestricted', 'allowlist')),
    restrictions_revision INTEGER NOT NULL CHECK (restrictions_revision > 0),
    defaults_revision    INTEGER NOT NULL CHECK (defaults_revision > 0)
) STRICT;

CREATE TABLE library_version_default (
    library_id        INTEGER PRIMARY KEY REFERENCES library_version_config (library_id) ON DELETE RESTRICT,
    root_id           TEXT NOT NULL CHECK (length(root_id) BETWEEN 1 AND 128 AND root_id NOT GLOB '*[^A-Za-z0-9._:-]*'),
    edition_state     TEXT NOT NULL CHECK (edition_state IN ('unknown', 'any', 'exact')),
    edition_value     TEXT CHECK (edition_value IS NULL OR length(edition_value) BETWEEN 1 AND 256),
    episode_existing  INTEGER NOT NULL CHECK (episode_existing IN (0, 1)),
    episode_future    INTEGER NOT NULL CHECK (episode_future IN (0, 1)),
    upgrades_allowed  INTEGER NOT NULL CHECK (upgrades_allowed IN (0, 1)),
    cutoff_policy_id  INTEGER NOT NULL CHECK (cutoff_policy_id > 0),
    cutoff_revision   INTEGER NOT NULL CHECK (cutoff_revision > 0),
    CHECK ((edition_state = 'exact') = (edition_value IS NOT NULL))
) STRICT;

CREATE TABLE library_version_root (
    library_id INTEGER NOT NULL REFERENCES library_version_config (library_id) ON DELETE RESTRICT,
    ordinal    INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 63),
    root_id    TEXT NOT NULL CHECK (length(root_id) BETWEEN 1 AND 128 AND root_id NOT GLOB '*[^A-Za-z0-9._:-]*'),
    PRIMARY KEY (library_id, root_id),
    UNIQUE (library_id, ordinal)
) STRICT;

CREATE TABLE library_version_recipe (
    library_id INTEGER NOT NULL REFERENCES library_version_config (library_id) ON DELETE RESTRICT,
    ordinal    INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 2),
    recipe     TEXT NOT NULL CHECK (recipe IN ('custom', 'plex_edition', 'jellyfin_resolution')),
    PRIMARY KEY (library_id, recipe),
    UNIQUE (library_id, ordinal)
) STRICT;

CREATE TABLE library_version_template_default (
    library_id       INTEGER NOT NULL,
    slot_key         TEXT NOT NULL,
    revision         INTEGER NOT NULL CHECK (revision > 0),
    profile_name     TEXT NOT NULL CHECK (length(profile_name) BETWEEN 1 AND 128),
    root_id          TEXT NOT NULL CHECK (length(root_id) BETWEEN 1 AND 128 AND root_id NOT GLOB '*[^A-Za-z0-9._:-]*'),
    edition_state    TEXT NOT NULL CHECK (edition_state IN ('unknown', 'any', 'exact')),
    edition_value    TEXT CHECK (edition_value IS NULL OR length(edition_value) BETWEEN 1 AND 256),
    monitored        INTEGER NOT NULL CHECK (monitored IN (0, 1)),
    naming_language  TEXT NOT NULL CHECK (length(naming_language) BETWEEN 1 AND 64),
    search_language  TEXT NOT NULL CHECK (length(search_language) BETWEEN 1 AND 64),
    episode_existing INTEGER NOT NULL CHECK (episode_existing IN (0, 1)),
    episode_future   INTEGER NOT NULL CHECK (episode_future IN (0, 1)),
    upgrades_allowed INTEGER NOT NULL CHECK (upgrades_allowed IN (0, 1)),
    cutoff_policy_id INTEGER NOT NULL CHECK (cutoff_policy_id > 0),
    cutoff_revision  INTEGER NOT NULL CHECK (cutoff_revision > 0),
    PRIMARY KEY (library_id, slot_key),
    FOREIGN KEY (library_id, slot_key) REFERENCES library_template (library_id, slot_key) ON DELETE RESTRICT,
    CHECK ((edition_state = 'exact') = (edition_value IS NOT NULL))
) STRICT;

CREATE TABLE library_version_restriction (
    library_id INTEGER NOT NULL REFERENCES library_version_config (library_id) ON DELETE RESTRICT,
    source_id  TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 128 AND source_id NOT GLOB '*[^A-Za-z0-9._:-]*'),
    PRIMARY KEY (library_id, source_id)
) STRICT;

CREATE TABLE version_policy (
    slot_id               INTEGER PRIMARY KEY,
    title_id              INTEGER NOT NULL,
    edition_state         TEXT NOT NULL CHECK (edition_state IN ('unknown', 'any', 'exact')),
    edition_value         TEXT CHECK (edition_value IS NULL OR length(edition_value) BETWEEN 1 AND 256),
    wanted_kind           TEXT NOT NULL CHECK (wanted_kind IN ('movie', 'episodes')),
    wanted_existing       INTEGER NOT NULL CHECK (wanted_existing IN (0, 1)),
    wanted_future         INTEGER NOT NULL CHECK (wanted_future IN (0, 1)),
    target_set_id         INTEGER CHECK (target_set_id IS NULL OR target_set_id > 0),
    target_set_revision   INTEGER CHECK (target_set_revision IS NULL OR target_set_revision > 0),
    upgrades_allowed      INTEGER NOT NULL CHECK (upgrades_allowed IN (0, 1)),
    cutoff_policy_id      INTEGER NOT NULL CHECK (cutoff_policy_id > 0),
    cutoff_revision       INTEGER NOT NULL CHECK (cutoff_revision > 0),
    finite_search_id      INTEGER CHECK (finite_search_id IS NULL OR finite_search_id > 0),
    finite_state          TEXT NOT NULL CHECK (finite_state IN ('none', 'pending', 'paused', 'exhausted', 'complete')),
    reason                TEXT CHECK (reason IS NULL OR (json_valid(reason) AND length(CAST(reason AS BLOB)) <= 4096)),
    ownership_revision    INTEGER NOT NULL CHECK (ownership_revision > 0),
    restriction_revision  INTEGER NOT NULL CHECK (restriction_revision > 0),
    retirement_revision   INTEGER NOT NULL CHECK (retirement_revision > 0),
    coverage_revision     INTEGER NOT NULL CHECK (coverage_revision > 0),
    needs_revision        INTEGER NOT NULL CHECK (needs_revision > 0),
    keeps_revision        INTEGER NOT NULL CHECK (keeps_revision > 0),
    retired               INTEGER NOT NULL CHECK (retired IN (0, 1)),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT,
    CHECK ((edition_state = 'exact') = (edition_value IS NOT NULL)),
    CHECK ((wanted_kind = 'movie') = (wanted_existing = 1 AND wanted_future = 0)),
    CHECK ((target_set_id IS NULL) = (target_set_revision IS NULL)),
    CHECK ((finite_state = 'none') = (finite_search_id IS NULL))
) STRICT;

CREATE INDEX version_policy_title ON version_policy (title_id, slot_id);
CREATE INDEX version_policy_wanted ON version_policy (wanted_kind, retired, slot_id);

CREATE TABLE version_destination (
    slot_id               INTEGER PRIMARY KEY REFERENCES version_policy (slot_id) ON DELETE RESTRICT,
    revision              INTEGER NOT NULL CHECK (revision > 0),
    root_id               TEXT NOT NULL CHECK (length(root_id) BETWEEN 1 AND 128 AND root_id NOT GLOB '*[^A-Za-z0-9._:-]*'),
    root_revision         INTEGER CHECK (root_revision IS NULL OR root_revision > 0),
    title_relative_folder TEXT NOT NULL CHECK (length(CAST(title_relative_folder AS BLOB)) BETWEEN 1 AND 1024),
    path_key_digest       TEXT NOT NULL CHECK (length(path_key_digest) = 64 AND path_key_digest NOT GLOB '*[^0-9a-f]*'),
    reservation_id        INTEGER CHECK (reservation_id IS NULL OR reservation_id > 0),
    state                 TEXT NOT NULL CHECK (state IN ('resolved', 'unavailable', 'changed', 'review'))
) STRICT;

CREATE INDEX version_destination_root ON version_destination (root_id, state, slot_id);
CREATE INDEX version_destination_key ON version_destination (root_id, path_key_digest, slot_id);

CREATE TABLE version_need (
    id                  INTEGER PRIMARY KEY CHECK (id > 0),
    revision            INTEGER NOT NULL CHECK (revision > 0),
    slot_id             INTEGER NOT NULL,
    title_id            INTEGER NOT NULL,
    target_set_id       INTEGER NOT NULL CHECK (target_set_id > 0),
    target_set_revision INTEGER NOT NULL CHECK (target_set_revision > 0),
    state               TEXT NOT NULL CHECK (state IN ('active', 'retired')),
    quality_policy_id   INTEGER NOT NULL CHECK (quality_policy_id > 0),
    quality_revision    INTEGER NOT NULL CHECK (quality_revision > 0),
    edition_state       TEXT NOT NULL CHECK (edition_state IN ('unknown', 'any', 'exact')),
    edition_value       TEXT CHECK (edition_value IS NULL OR length(edition_value) BETWEEN 1 AND 256),
    source_kind         TEXT NOT NULL CHECK (source_kind IN ('owner', 'standing_interest', 'accepted_request')),
    source_reference    TEXT NOT NULL CHECK (length(source_reference) BETWEEN 1 AND 128 AND source_reference NOT GLOB '*[^A-Za-z0-9._:-]*'),
    source_revision     INTEGER NOT NULL CHECK (source_revision > 0),
    UNIQUE (slot_id, source_kind, source_reference, target_set_id),
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT,
    CHECK ((edition_state = 'exact') = (edition_value IS NOT NULL))
) STRICT;

CREATE INDEX version_need_active ON version_need (slot_id, state, id);
CREATE INDEX version_need_target ON version_need (target_set_id, state, id);

CREATE TABLE version_need_language (
    need_id   INTEGER NOT NULL REFERENCES version_need (id) ON DELETE RESTRICT,
    kind      TEXT NOT NULL CHECK (kind IN ('audio', 'subtitle')),
    language  TEXT NOT NULL CHECK (length(language) BETWEEN 1 AND 64),
    ordinal   INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 31),
    PRIMARY KEY (need_id, kind, language),
    UNIQUE (need_id, kind, ordinal)
) STRICT;

CREATE INDEX version_need_language_match ON version_need_language (kind, language, need_id);

CREATE TABLE version_exact_keep (
    id                      INTEGER PRIMARY KEY CHECK (id > 0),
    revision                INTEGER NOT NULL CHECK (revision > 0),
    file_id                 INTEGER NOT NULL REFERENCES file (id) ON DELETE RESTRICT,
    artifact_identity_digest TEXT NOT NULL CHECK (length(artifact_identity_digest) = 64 AND artifact_identity_digest NOT GLOB '*[^0-9a-f]*'),
    state                   TEXT NOT NULL CHECK (state IN ('active', 'released')),
    owner_authority_ref     INTEGER NOT NULL CHECK (owner_authority_ref > 0),
    UNIQUE (file_id, artifact_identity_digest, owner_authority_ref)
) STRICT;

CREATE INDEX version_keep_active ON version_exact_keep (file_id, state, id);

CREATE TABLE version_coverage_witness (
    need_id                    INTEGER NOT NULL REFERENCES version_need (id) ON DELETE RESTRICT,
    need_revision              INTEGER NOT NULL CHECK (need_revision > 0),
    file_id                    INTEGER NOT NULL REFERENCES file (id) ON DELETE RESTRICT,
    publication_receipt_id     INTEGER NOT NULL CHECK (publication_receipt_id > 0),
    assignment_revision        INTEGER NOT NULL CHECK (assignment_revision > 0),
    facts_revision             INTEGER NOT NULL CHECK (facts_revision > 0),
    covered_target_set_id      INTEGER NOT NULL CHECK (covered_target_set_id > 0),
    covered_target_set_revision INTEGER NOT NULL CHECK (covered_target_set_revision > 0),
    state                      TEXT NOT NULL CHECK (state IN ('satisfied', 'unsatisfied', 'unknown')),
    PRIMARY KEY (need_id, file_id, covered_target_set_id)
) STRICT;

CREATE INDEX version_coverage_file ON version_coverage_witness (file_id, need_id);
CREATE INDEX version_coverage_need_state ON version_coverage_witness (need_id, state, file_id);

CREATE TABLE version_loss_grant (
    id                    INTEGER PRIMARY KEY CHECK (id > 0),
    revision              INTEGER NOT NULL CHECK (revision > 0),
    execution_ref         INTEGER REFERENCES auth_execution (id) ON DELETE RESTRICT,
    operation_namespace   TEXT NOT NULL CHECK (operation_namespace IN ('library.movie_action', 'library.bulk_operation', 'fileplace.file_operation', 'grab.grabbing', 'client.removal')),
    operation_id          INTEGER NOT NULL CHECK (operation_id > 0),
    protected_set_digest  TEXT NOT NULL CHECK (length(protected_set_digest) = 64 AND protected_set_digest NOT GLOB '*[^0-9a-f]*'),
    consequence_digest    TEXT NOT NULL CHECK (length(consequence_digest) = 64 AND consequence_digest NOT GLOB '*[^0-9a-f]*'),
    consumed              INTEGER NOT NULL CHECK (consumed IN (0, 1)),
    UNIQUE (operation_namespace, operation_id, protected_set_digest, consequence_digest),
    CHECK (consumed = 0 OR execution_ref IS NOT NULL)
) STRICT;

CREATE INDEX version_loss_operation ON version_loss_grant (operation_id, id);

CREATE TABLE version_loss_member (
    grant_id         INTEGER NOT NULL REFERENCES version_loss_grant (id) ON DELETE RESTRICT,
    kind             TEXT NOT NULL CHECK (kind IN ('need', 'keep', 'artifact')),
    ordinal          INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 499),
    member_id        INTEGER NOT NULL CHECK (member_id > 0),
    expected_revision INTEGER NOT NULL CHECK (expected_revision > 0),
    identity_digest  TEXT NOT NULL CHECK (length(identity_digest) = 64 AND identity_digest NOT GLOB '*[^0-9a-f]*'),
    PRIMARY KEY (grant_id, kind, member_id),
    UNIQUE (grant_id, kind, ordinal)
) STRICT;

CREATE INDEX version_loss_member_reverse ON version_loss_member (kind, member_id, grant_id);

CREATE TABLE version_accepted_policy (
    selection_id        INTEGER NOT NULL,
    selection_revision  INTEGER NOT NULL CHECK (selection_revision > 0),
    ordinal             INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 999999),
    target_id           INTEGER NOT NULL,
    slot_id             INTEGER NOT NULL,
    title_id            INTEGER NOT NULL,
    policy_revision     INTEGER NOT NULL CHECK (policy_revision > 0),
    ownership_revision  INTEGER NOT NULL CHECK (ownership_revision > 0),
    root_revision       INTEGER NOT NULL CHECK (root_revision > 0),
    evidence_revision   INTEGER NOT NULL CHECK (evidence_revision > 0),
    needs_revision      INTEGER NOT NULL CHECK (needs_revision > 0),
    keeps_revision      INTEGER NOT NULL CHECK (keeps_revision > 0),
    numbering_revision  INTEGER CHECK (numbering_revision IS NULL OR numbering_revision > 0),
    mapping_revision    INTEGER CHECK (mapping_revision IS NULL OR mapping_revision > 0),
    payload_digest      TEXT NOT NULL CHECK (length(payload_digest) = 64 AND payload_digest NOT GLOB '*[^0-9a-f]*'),
    consequence         TEXT NOT NULL CHECK (consequence IN ('existing', 'future', 'both')),
    PRIMARY KEY (selection_id, selection_revision, ordinal, target_id),
    FOREIGN KEY (selection_id, selection_revision, ordinal)
        REFERENCES library_selection_item (selection_id, selection_revision, ordinal) ON DELETE RESTRICT,
    FOREIGN KEY (selection_id, selection_revision, ordinal, target_id)
        REFERENCES library_selection_item_target (selection_id, selection_revision, ordinal, target_id) ON DELETE RESTRICT,
    FOREIGN KEY (target_id) REFERENCES library_target (id) ON DELETE RESTRICT,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX version_accepted_target ON version_accepted_policy (target_id, selection_id, selection_revision);

CREATE TABLE version_retirement_preview (
    id                 INTEGER PRIMARY KEY CHECK (id > 0),
    revision           INTEGER NOT NULL CHECK (revision > 0),
    selection_id       INTEGER NOT NULL,
    selection_revision INTEGER NOT NULL CHECK (selection_revision > 0),
    operation_namespace TEXT NOT NULL CHECK (operation_namespace IN ('library.movie_action', 'library.bulk_operation')),
    operation_id       INTEGER NOT NULL CHECK (operation_id > 0),
    slot_id            INTEGER REFERENCES version_policy (slot_id) ON DELETE RESTRICT,
    scope_kind         TEXT NOT NULL CHECK (scope_kind IN ('entire_version', 'series_previews')),
    scope_digest       TEXT NOT NULL CHECK (length(scope_digest) = 64 AND scope_digest NOT GLOB '*[^0-9a-f]*'),
    consequence_digest TEXT NOT NULL CHECK (length(consequence_digest) = 64 AND consequence_digest NOT GLOB '*[^0-9a-f]*'),
    accepted_work      INTEGER NOT NULL CHECK (accepted_work BETWEEN 0 AND 1000000),
    remaining_wanted   INTEGER NOT NULL CHECK (remaining_wanted BETWEEN 0 AND 1000000),
    expires_at         INTEGER NOT NULL CHECK (expires_at > 0),
    sealed             INTEGER NOT NULL CHECK (sealed IN (0, 1)),
    UNIQUE (id, revision, selection_id, selection_revision, scope_kind),
    UNIQUE (id, revision),
    FOREIGN KEY (selection_id, selection_revision) REFERENCES library_selection (id, revision) ON DELETE RESTRICT,
    CHECK (slot_id IS NOT NULL OR scope_kind = 'series_previews')
) STRICT;

CREATE INDEX version_retirement_slot ON version_retirement_preview (slot_id, id);

CREATE TABLE version_retirement_scope (
    preview_id           INTEGER NOT NULL,
    preview_revision     INTEGER NOT NULL CHECK (preview_revision > 0),
    selection_id         INTEGER NOT NULL,
    selection_revision   INTEGER NOT NULL CHECK (selection_revision > 0),
    ordinal              INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 999999),
    scope_kind           TEXT NOT NULL CHECK (scope_kind IN ('entire_version', 'series_previews')),
    title_id             INTEGER NOT NULL,
    slot_id              INTEGER NOT NULL,
    existing             INTEGER CHECK (existing IS NULL OR existing IN (0, 1)),
    future               INTEGER CHECK (future IS NULL OR future IN (0, 1)),
    entire_version       INTEGER NOT NULL CHECK (entire_version IN (0, 1)),
    series_preview_id    INTEGER CHECK (series_preview_id IS NULL OR series_preview_id > 0),
    series_preview_revision INTEGER CHECK (series_preview_revision IS NULL OR series_preview_revision > 0),
    PRIMARY KEY (preview_id, preview_revision, slot_id),
    UNIQUE (selection_id, selection_revision, ordinal),
    UNIQUE (preview_id, preview_revision, title_id, slot_id),
    FOREIGN KEY (preview_id, preview_revision, selection_id, selection_revision, scope_kind)
        REFERENCES version_retirement_preview (id, revision, selection_id, selection_revision, scope_kind) ON DELETE RESTRICT,
    FOREIGN KEY (selection_id, selection_revision, ordinal, slot_id, title_id)
        REFERENCES library_selection_item (selection_id, selection_revision, ordinal, slot_id, title_id) ON DELETE RESTRICT,
    FOREIGN KEY (series_preview_id, series_preview_revision, title_id, slot_id)
        REFERENCES scope_operation (id, revision, title_id, slot_id) ON DELETE RESTRICT,
    CHECK ((scope_kind = 'entire_version') = (entire_version = 1)),
    CHECK ((scope_kind = 'entire_version') = (existing IS NOT NULL AND future IS NOT NULL AND series_preview_id IS NULL)),
    CHECK ((scope_kind = 'series_previews') = (existing IS NULL AND future IS NULL AND series_preview_id IS NOT NULL AND series_preview_revision IS NOT NULL))
) STRICT;

CREATE INDEX version_retirement_scope_original
    ON version_retirement_scope (series_preview_id, series_preview_revision, title_id, slot_id, preview_id, preview_revision);

CREATE TABLE version_retirement_receipt (
    id                       INTEGER PRIMARY KEY CHECK (id > 0),
    revision                 INTEGER NOT NULL CHECK (revision > 0),
    preview_id               INTEGER NOT NULL,
    preview_revision         INTEGER NOT NULL CHECK (preview_revision > 0),
    operation_id             INTEGER NOT NULL CHECK (operation_id > 0),
    execution_ref            INTEGER NOT NULL REFERENCES auth_execution (id) ON DELETE RESTRICT,
    title_id                 INTEGER NOT NULL,
    slot_id                  INTEGER NOT NULL,
    scope_digest             TEXT NOT NULL CHECK (length(scope_digest) = 64 AND scope_digest NOT GLOB '*[^0-9a-f]*'),
    suppression_revision     INTEGER NOT NULL CHECK (suppression_revision > 0),
    history_ref              INTEGER REFERENCES movie_history (id) ON DELETE RESTRICT,
    accepted_work_retained   INTEGER NOT NULL CHECK (accepted_work_retained BETWEEN 0 AND 1000000),
    committed_at             INTEGER NOT NULL CHECK (committed_at > 0),
    UNIQUE (operation_id, preview_id, slot_id),
    UNIQUE (id, slot_id),
    FOREIGN KEY (preview_id, preview_revision, title_id, slot_id)
        REFERENCES version_retirement_scope (preview_id, preview_revision, title_id, slot_id) ON DELETE RESTRICT,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE version_retirement_suppression (
    id                        INTEGER PRIMARY KEY CHECK (id > 0),
    revision                  INTEGER NOT NULL CHECK (revision > 0),
    slot_id                   INTEGER NOT NULL REFERENCES version_policy (slot_id) ON DELETE RESTRICT,
    source_kind               TEXT NOT NULL CHECK (length(source_kind) BETWEEN 1 AND 128 AND source_kind NOT GLOB '*[^A-Za-z0-9._:-]*'),
    source_identity           TEXT NOT NULL CHECK (length(source_identity) BETWEEN 1 AND 128 AND source_identity NOT GLOB '*[^A-Za-z0-9._:-]*'),
    standing_intent_revision  INTEGER NOT NULL CHECK (standing_intent_revision > 0),
    scope_digest              TEXT NOT NULL CHECK (length(scope_digest) = 64 AND scope_digest NOT GLOB '*[^0-9a-f]*'),
    receipt_id                INTEGER NOT NULL,
    active                    INTEGER NOT NULL CHECK (active IN (0, 1)),
    UNIQUE (source_kind, source_identity, slot_id, standing_intent_revision, scope_digest),
    FOREIGN KEY (receipt_id, slot_id) REFERENCES version_retirement_receipt (id, slot_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX version_suppression_lookup ON version_retirement_suppression (slot_id, active, id);

CREATE TABLE version_backfill (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    revision       INTEGER NOT NULL CHECK (revision > 0),
    phase          TEXT NOT NULL CHECK (phase IN ('policy', 'configuration', 'verify', 'complete', 'blocked')),
    last_slot_id   INTEGER NOT NULL CHECK (last_slot_id >= 0),
    last_library_id INTEGER NOT NULL CHECK (last_library_id >= 0),
    source_epoch   INTEGER NOT NULL CHECK (source_epoch > 0),
    input_digest   TEXT NOT NULL CHECK (length(input_digest) = 64 AND input_digest NOT GLOB '*[^0-9a-f]*'),
    processed      INTEGER NOT NULL CHECK (processed >= 0),
    rejected       INTEGER NOT NULL CHECK (rejected >= 0),
    started_at     INTEGER NOT NULL CHECK (started_at > 0),
    completed_at   INTEGER CHECK (completed_at IS NULL OR completed_at > 0)
) STRICT;

CREATE TABLE version_backfill_reject (
    kind         TEXT NOT NULL CHECK (kind IN ('slot', 'library')),
    source_id    INTEGER NOT NULL CHECK (source_id > 0),
    reason_code  TEXT NOT NULL CHECK (length(reason_code) BETWEEN 1 AND 128 AND reason_code NOT GLOB '*[^A-Za-z0-9._:-]*'),
    input_digest TEXT NOT NULL CHECK (length(input_digest) = 64 AND input_digest NOT GLOB '*[^0-9a-f]*'),
    PRIMARY KEY (kind, source_id)
) STRICT;

-- The durable action replay gains the M05 result references. Its kind columns
-- are length-bounded text, so no rebuild is needed; the FK columns stay NULL
-- unless the operation kind names them.
ALTER TABLE library_movie_action ADD COLUMN library_id INTEGER REFERENCES library (id) ON DELETE RESTRICT;
ALTER TABLE library_movie_action ADD COLUMN need_id INTEGER REFERENCES version_need (id) ON DELETE RESTRICT;
ALTER TABLE library_movie_action ADD COLUMN keep_id INTEGER REFERENCES version_exact_keep (id) ON DELETE RESTRICT;
ALTER TABLE library_movie_action ADD COLUMN loss_grant_id INTEGER REFERENCES version_loss_grant (id) ON DELETE RESTRICT;
ALTER TABLE library_movie_action ADD COLUMN retirement_preview_id INTEGER REFERENCES version_retirement_preview (id) ON DELETE RESTRICT;
ALTER TABLE library_movie_action ADD COLUMN retirement_receipt_id INTEGER REFERENCES version_retirement_receipt (id) ON DELETE RESTRICT;

-- +goose StatementBegin
CREATE TRIGGER version_accepted_policy_immutable_update BEFORE UPDATE ON version_accepted_policy
WHEN EXISTS (SELECT 1 FROM library_selection s
             WHERE s.id = NEW.selection_id AND s.revision = NEW.selection_revision AND s.state = 'active')
BEGIN SELECT RAISE(ABORT, 'accepted policy is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_accepted_policy_immutable_delete BEFORE DELETE ON version_accepted_policy
WHEN EXISTS (SELECT 1 FROM library_selection s
             WHERE s.id = OLD.selection_id AND s.revision = OLD.selection_revision AND s.state = 'active')
BEGIN SELECT RAISE(ABORT, 'accepted policy is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_loss_grant_consumed_once BEFORE UPDATE ON version_loss_grant
WHEN OLD.consumed = 1 AND (NEW.consumed != 1 OR NEW.execution_ref IS NULL OR NEW.execution_ref != OLD.execution_ref)
BEGIN SELECT RAISE(ABORT, 'loss grant is already consumed'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_preview_sealed_update BEFORE UPDATE ON version_retirement_preview
WHEN OLD.sealed = 1
BEGIN SELECT RAISE(ABORT, 'sealed retirement preview is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_preview_sealed_delete BEFORE DELETE ON version_retirement_preview
WHEN OLD.sealed = 1
BEGIN SELECT RAISE(ABORT, 'sealed retirement preview is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_scope_stage_insert BEFORE INSERT ON version_retirement_scope
WHEN (SELECT sealed FROM version_retirement_preview p
      WHERE p.id = NEW.preview_id AND p.revision = NEW.preview_revision) = 1
BEGIN SELECT RAISE(ABORT, 'sealed retirement scope is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_scope_stage_update BEFORE UPDATE ON version_retirement_scope
WHEN (SELECT sealed FROM version_retirement_preview p
      WHERE p.id = OLD.preview_id AND p.revision = OLD.preview_revision) = 1
BEGIN SELECT RAISE(ABORT, 'sealed retirement scope is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_scope_stage_delete BEFORE DELETE ON version_retirement_scope
WHEN (SELECT sealed FROM version_retirement_preview p
      WHERE p.id = OLD.preview_id AND p.revision = OLD.preview_revision) = 1
BEGIN SELECT RAISE(ABORT, 'sealed retirement scope is immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_scope_original_header_pin BEFORE DELETE ON scope_operation
WHEN EXISTS (SELECT 1 FROM version_retirement_scope v
             WHERE v.series_preview_id = OLD.id AND v.series_preview_revision = OLD.revision)
BEGIN SELECT RAISE(ABORT, 'retirement scope pins the original preview'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER version_retirement_scope_original_item_pin BEFORE DELETE ON scope_operation_item
WHEN EXISTS (SELECT 1 FROM version_retirement_scope v
             WHERE v.series_preview_id = OLD.operation_id AND v.series_preview_revision = OLD.operation_revision
               AND v.title_id = OLD.title_id AND v.slot_id = OLD.slot_id)
BEGIN SELECT RAISE(ABORT, 'retirement scope pins the original preview items'); END;
-- +goose StatementEnd

INSERT INTO version_backfill (id, revision, phase, last_slot_id, last_library_id, source_epoch,
    input_digest, processed, rejected, started_at, completed_at)
VALUES (1, 1, 'policy', 0, 0, 1, '0000000000000000000000000000000000000000000000000000000000000000', 0, 0, 1, NULL);
