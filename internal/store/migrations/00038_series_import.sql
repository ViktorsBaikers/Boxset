-- +goose Up
-- Series selected-work membership: one extension row per accepted selected
-- member beside (never instead of) the 00017 selected scope and the 00019
-- queue outcome. A member row exists before any assignment, so an
-- unassigned or ambiguous member keeps its pending outcome with no invented
-- target. Targets name canonical episode/required-part identity only; the
-- publication receipt stays the fileplace owner's row.

ALTER TABLE file_naming_config ADD COLUMN wait_for_title INTEGER NOT NULL DEFAULT 0 CHECK (wait_for_title IN (0, 1));

CREATE TABLE series_import_member (
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    title_id         INTEGER NOT NULL REFERENCES title (id) ON DELETE RESTRICT,
    ordinal          INTEGER NOT NULL CHECK (ordinal > 0),
    state            TEXT NOT NULL CHECK (state IN ('pending', 'assigned', 'ambiguous', 'published', 'held')),
    reason           TEXT NOT NULL DEFAULT '' CHECK (length(reason) <= 64),
    revision         INTEGER NOT NULL CHECK (revision > 0),
    created_at       INTEGER NOT NULL CHECK (created_at >= 0),
    updated_at       INTEGER NOT NULL CHECK (updated_at >= 0),
    PRIMARY KEY (selected_work_id, slot_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES selected_member (selected_work_id, slot_id) ON DELETE CASCADE,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT,
    UNIQUE (selected_work_id, ordinal)
) STRICT;

CREATE INDEX series_import_member_operation ON series_import_member (selected_work_id, ordinal, slot_id);

CREATE TABLE series_member_target (
    selected_work_id   INTEGER NOT NULL,
    slot_id            INTEGER NOT NULL,
    title_id           INTEGER NOT NULL,
    episode_id         INTEGER NOT NULL,
    required_part_id   INTEGER NOT NULL,
    season             INTEGER NOT NULL CHECK (season >= 0),
    number             INTEGER NOT NULL CHECK (number >= 0),
    mapping_revision   INTEGER NOT NULL CHECK (mapping_revision > 0),
    authority_revision INTEGER NOT NULL CHECK (authority_revision > 0),
    evidence_sha256    TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    assigned_at        INTEGER NOT NULL CHECK (assigned_at >= 0),
    PRIMARY KEY (selected_work_id, slot_id, episode_id, required_part_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES series_import_member (selected_work_id, slot_id) ON DELETE RESTRICT,
    FOREIGN KEY (required_part_id, episode_id, title_id) REFERENCES episode_required_part (id, episode_id, title_id) ON DELETE RESTRICT,
    FOREIGN KEY (slot_id, title_id) REFERENCES slot (id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX series_member_target_episode_slot ON series_member_target (episode_id, slot_id, selected_work_id, required_part_id);

CREATE TABLE series_member_outcome_attestation (
    outcome_id             INTEGER NOT NULL REFERENCES download_outcome (id) ON DELETE RESTRICT,
    selected_work_id       INTEGER NOT NULL,
    slot_id                INTEGER NOT NULL,
    title_id               INTEGER NOT NULL,
    episode_id             INTEGER NOT NULL,
    required_part_id       INTEGER NOT NULL,
    publication_receipt_id INTEGER REFERENCES fileplace_publication_receipt (id) ON DELETE RESTRICT,
    evidence_sha256        TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    attested_at            INTEGER NOT NULL CHECK (attested_at >= 0),
    PRIMARY KEY (outcome_id, episode_id, required_part_id),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES series_import_member (selected_work_id, slot_id) ON DELETE RESTRICT,
    FOREIGN KEY (required_part_id, episode_id, title_id) REFERENCES episode_required_part (id, episode_id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX series_member_outcome_attestation_outcome ON series_member_outcome_attestation (outcome_id, selected_work_id, slot_id);

CREATE TABLE series_skip_member (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    outcome_id       INTEGER NOT NULL UNIQUE REFERENCES download_outcome (id) ON DELETE RESTRICT,
    selected_work_id INTEGER NOT NULL,
    slot_id          INTEGER NOT NULL,
    reason           TEXT NOT NULL CHECK (length(reason) BETWEEN 1 AND 64),
    evidence_sha256  TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    created_at       INTEGER NOT NULL CHECK (created_at >= 0),
    FOREIGN KEY (selected_work_id, slot_id) REFERENCES series_import_member (selected_work_id, slot_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX series_skip_member_receipt ON series_skip_member (outcome_id, selected_work_id, slot_id);

CREATE TABLE series_selection_carry (
    id               INTEGER PRIMARY KEY CHECK (id > 0),
    from_outcome_id  INTEGER NOT NULL REFERENCES download_outcome (id) ON DELETE RESTRICT,
    to_work_id       INTEGER NOT NULL CHECK (to_work_id > 0),
    to_slot_id       INTEGER NOT NULL CHECK (to_slot_id > 0),
    title_id         INTEGER NOT NULL,
    episode_id       INTEGER NOT NULL,
    required_part_id INTEGER NOT NULL,
    evidence_sha256  TEXT NOT NULL CHECK (length(evidence_sha256) = 64 AND evidence_sha256 NOT GLOB '*[^0-9a-f]*'),
    created_at       INTEGER NOT NULL CHECK (created_at >= 0),
    FOREIGN KEY (to_work_id, to_slot_id) REFERENCES series_import_member (selected_work_id, slot_id) ON DELETE RESTRICT,
    FOREIGN KEY (required_part_id, episode_id, title_id) REFERENCES episode_required_part (id, episode_id, title_id) ON DELETE RESTRICT
) STRICT;

CREATE INDEX series_selection_carry_to_member ON series_selection_carry (to_work_id, to_slot_id, episode_id, required_part_id);

-- +goose Down
DROP TABLE series_selection_carry;
DROP TABLE series_skip_member;
DROP TABLE series_member_outcome_attestation;
DROP TABLE series_member_target;
DROP TABLE series_import_member;
ALTER TABLE file_naming_config DROP COLUMN wait_for_title;
