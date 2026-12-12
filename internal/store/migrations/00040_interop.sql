-- +goose Up
-- Interop complete representation: bounded source observations, previews,
-- operations, sends and the append-only sync audit foundation. No raw
-- source body, URL, secret or path dump is stored here; typed observations
-- are bounded JSON validated by the owning writer before insert.

CREATE TABLE interop_snapshot (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    group_code TEXT NOT NULL CHECK (group_code IN (
        'library','membership_monitoring','tags','quality_profiles_definitions',
        'custom_formats','delay_release_profiles','roots','indexers','clients')),
    profile_id TEXT CHECK (profile_id IS NULL OR length(profile_id) BETWEEN 1 AND 128),
    profile_revision INTEGER CHECK (profile_revision IS NULL OR profile_revision >= 0),
    scope_digest TEXT NOT NULL CHECK (length(scope_digest) = 64),
    content_digest TEXT NOT NULL CHECK (length(content_digest) = 64),
    observed_at INTEGER NOT NULL,
    completeness TEXT NOT NULL CHECK (completeness IN ('complete','partial','unknown')),
    state TEXT NOT NULL CHECK (state IN ('staging','sealed','active','retired')),
    row_count INTEGER NOT NULL CHECK (row_count BETWEEN 0 AND 500000),
    encoded_bytes INTEGER NOT NULL CHECK (encoded_bytes BETWEEN 0 AND 2147483648),
    origin_operation_id INTEGER,
    origin_baseline_digest TEXT CHECK (origin_baseline_digest IS NULL OR length(origin_baseline_digest) = 64),
    origin_side TEXT NOT NULL CHECK (origin_side IN ('local','remote')),
    UNIQUE (instance_id, group_code, revision),
    UNIQUE (id, instance_id, group_code)
) STRICT;

CREATE TABLE interop_snapshot_item (
    snapshot_id INTEGER NOT NULL REFERENCES interop_snapshot (id) ON DELETE RESTRICT,
    ordinal INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 499999),
    entity_kind TEXT NOT NULL CHECK (entity_kind IN (
        'library','tags','quality_profiles','quality_definitions','custom_formats',
        'delay_profiles','release_profiles','roots','remote_paths','indexers',
        'clients','notifications','blocklist','exclusions','history')),
    source_id TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 128),
    identity_digest TEXT NOT NULL CHECK (length(identity_digest) = 64),
    typed_observation TEXT NOT NULL CHECK (json_valid(typed_observation) AND length(typed_observation) <= 1048576),
    observation_digest TEXT NOT NULL CHECK (length(observation_digest) = 64),
    PRIMARY KEY (snapshot_id, ordinal),
    UNIQUE (snapshot_id, entity_kind, source_id)
) STRICT;

CREATE TABLE interop_snapshot_active (
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    group_code TEXT NOT NULL CHECK (group_code IN (
        'library','membership_monitoring','tags','quality_profiles_definitions',
        'custom_formats','delay_release_profiles','roots','indexers','clients')),
    snapshot_id INTEGER NOT NULL,
    snapshot_revision INTEGER NOT NULL CHECK (snapshot_revision >= 1),
    scope_digest TEXT NOT NULL CHECK (length(scope_digest) = 64),
    PRIMARY KEY (instance_id, group_code),
    FOREIGN KEY (snapshot_id, instance_id, group_code)
        REFERENCES interop_snapshot (id, instance_id, group_code) ON DELETE RESTRICT
) STRICT;

CREATE TABLE interop_entity (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    entity_kind TEXT NOT NULL CHECK (entity_kind IN (
        'library','tags','quality_profiles','quality_definitions','custom_formats',
        'delay_profiles','release_profiles','roots','remote_paths','indexers',
        'clients','notifications','blocklist','exclusions','history')),
    source_id TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 128),
    identity_digest TEXT NOT NULL CHECK (length(identity_digest) = 64),
    canonical_namespace TEXT CHECK (canonical_namespace IS NULL OR length(canonical_namespace) BETWEEN 1 AND 64),
    canonical_id TEXT CHECK (canonical_id IS NULL OR length(canonical_id) BETWEEN 1 AND 128),
    source_incarnation_digest TEXT CHECK (source_incarnation_digest IS NULL OR length(source_incarnation_digest) = 64),
    disposition TEXT NOT NULL CHECK (disposition IN ('mapped','review','unsupported')),
    profile_id TEXT CHECK (profile_id IS NULL OR length(profile_id) BETWEEN 1 AND 128),
    profile_revision INTEGER CHECK (profile_revision IS NULL OR profile_revision >= 0),
    evidence_digest TEXT NOT NULL CHECK (length(evidence_digest) = 64),
    UNIQUE (instance_id, entity_kind, source_id)
) STRICT;

CREATE TABLE interop_preview (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    subject_digest TEXT NOT NULL CHECK (length(subject_digest) = 64),
    kind TEXT NOT NULL CHECK (kind IN ('import','transfer','sync')),
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    snapshot_id INTEGER REFERENCES interop_snapshot (id) ON DELETE RESTRICT,
    selection_id INTEGER CHECK (selection_id IS NULL OR selection_id > 0),
    selection_revision INTEGER CHECK (selection_revision IS NULL OR selection_revision >= 0),
    selection_digest TEXT CHECK (selection_digest IS NULL OR length(selection_digest) = 64),
    source_digest TEXT NOT NULL CHECK (length(source_digest) = 64),
    target_fence_id TEXT NOT NULL CHECK (length(target_fence_id) BETWEEN 1 AND 128),
    target_fence_revision INTEGER NOT NULL CHECK (target_fence_revision >= 0),
    target_fence_digest TEXT NOT NULL CHECK (length(target_fence_digest) = 64),
    config_revision INTEGER NOT NULL CHECK (config_revision >= 0),
    report_digest TEXT NOT NULL CHECK (length(report_digest) = 64),
    expires_at INTEGER NOT NULL,
    state TEXT NOT NULL CHECK (state IN ('draft','sealed','accepted','expired'))
) STRICT;

CREATE TABLE interop_operation (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    subject_digest TEXT NOT NULL CHECK (length(subject_digest) = 64),
    kind TEXT NOT NULL CHECK (kind IN ('import','forward','transfer','sync','historical_resume')),
    request_id TEXT NOT NULL CHECK (length(request_id) = 32),
    payload_digest TEXT NOT NULL CHECK (length(payload_digest) = 64),
    resource_namespace TEXT NOT NULL CHECK (length(resource_namespace) BETWEEN 1 AND 64),
    resource_id TEXT NOT NULL CHECK (length(resource_id) BETWEEN 1 AND 128),
    execution_id INTEGER CHECK (execution_id IS NULL OR execution_id > 0),
    preview_id INTEGER REFERENCES interop_preview (id) ON DELETE RESTRICT,
    selection_id INTEGER CHECK (selection_id IS NULL OR selection_id > 0),
    selection_revision INTEGER CHECK (selection_revision IS NULL OR selection_revision >= 0),
    selection_digest TEXT CHECK (selection_digest IS NULL OR length(selection_digest) = 64),
    instance_id TEXT CHECK (instance_id IS NULL OR length(instance_id) BETWEEN 1 AND 128),
    direction TEXT CHECK (direction IS NULL OR direction IN ('remote_to_local','local_to_remote')),
    from_owner TEXT CHECK (from_owner IS NULL OR (json_valid(from_owner) AND length(from_owner) <= 4096)),
    to_owner TEXT CHECK (to_owner IS NULL OR (json_valid(to_owner) AND length(to_owner) <= 4096)),
    state TEXT NOT NULL CHECK (length(state) BETWEEN 1 AND 64),
    checkpoint TEXT CHECK (checkpoint IS NULL OR length(checkpoint) BETWEEN 1 AND 128),
    applied INTEGER NOT NULL CHECK (applied >= 0),
    total INTEGER NOT NULL CHECK (total >= 0),
    reason TEXT CHECK (reason IS NULL OR (json_valid(reason) AND length(reason) <= 4096)),
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (subject_digest, kind, resource_namespace, resource_id, request_id),
    UNIQUE (id, kind)
) STRICT;

CREATE TABLE interop_operation_item (
    operation_id INTEGER NOT NULL,
    ordinal INTEGER NOT NULL CHECK (ordinal BETWEEN 0 AND 999999),
    canonical_item_namespace TEXT NOT NULL CHECK (length(canonical_item_namespace) BETWEEN 1 AND 64),
    canonical_item_id TEXT NOT NULL CHECK (length(canonical_item_id) BETWEEN 1 AND 128),
    selected_membership_digest TEXT NOT NULL CHECK (length(selected_membership_digest) = 64),
    expected_fence_id TEXT NOT NULL CHECK (length(expected_fence_id) BETWEEN 1 AND 128),
    expected_fence_revision INTEGER NOT NULL CHECK (expected_fence_revision >= 0),
    expected_fence_digest TEXT NOT NULL CHECK (length(expected_fence_digest) = 64),
    outcome TEXT NOT NULL CHECK (outcome IN (
        'pending','applied','unknown','blocked','conflict','denied','failed',
        'activated','preserved','quarantined')),
    owner_ref TEXT CHECK (owner_ref IS NULL OR (json_valid(owner_ref) AND length(owner_ref) <= 4096)),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    reason TEXT CHECK (reason IS NULL OR (json_valid(reason) AND length(reason) <= 4096)),
    sync_field_baseline_id INTEGER,
    sync_field_id TEXT CHECK (sync_field_id IS NULL OR length(sync_field_id) BETWEEN 1 AND 128),
    sync_direction TEXT CHECK (sync_direction IS NULL OR sync_direction IN ('pull','push')),
    audit_sequence INTEGER NOT NULL DEFAULT 0 CHECK (audit_sequence BETWEEN 0 AND 3),
    audit_state TEXT CHECK (audit_state IS NULL OR audit_state IN ('reserved','applied','unknown','reconciled','rejected')),
    last_audit_id INTEGER REFERENCES interop_write_audit (id) ON DELETE RESTRICT DEFERRABLE INITIALLY DEFERRED,
    PRIMARY KEY (operation_id, ordinal),
    UNIQUE (operation_id, ordinal, sync_field_baseline_id, sync_field_id, sync_direction),
    FOREIGN KEY (operation_id) REFERENCES interop_operation (id) ON DELETE RESTRICT,
    CHECK ((sync_field_baseline_id IS NULL) = (sync_field_id IS NULL)
       AND (sync_field_id IS NULL) = (sync_direction IS NULL))
) STRICT;

CREATE TABLE interop_send (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id INTEGER NOT NULL,
    item_ordinal INTEGER NOT NULL CHECK (item_ordinal BETWEEN 0 AND 999999),
    effect_ordinal INTEGER NOT NULL CHECK (effect_ordinal >= 0),
    effect_kind TEXT NOT NULL CHECK (length(effect_kind) BETWEEN 1 AND 64),
    target_instance_id TEXT NOT NULL CHECK (length(target_instance_id) BETWEEN 1 AND 128),
    target_source_id TEXT CHECK (target_source_id IS NULL OR length(target_source_id) BETWEEN 1 AND 128),
    request_digest TEXT NOT NULL CHECK (length(request_digest) = 64),
    correlation_digest TEXT NOT NULL CHECK (length(correlation_digest) = 64),
    authority_id TEXT NOT NULL CHECK (length(authority_id) BETWEEN 1 AND 128),
    baseline_digest TEXT CHECK (baseline_digest IS NULL OR length(baseline_digest) = 64),
    state TEXT NOT NULL CHECK (state IN ('reserved','sent','applied','unknown','reconciled','rejected')),
    reserved_at INTEGER NOT NULL,
    sent_at INTEGER,
    observed_at INTEGER,
    result_digest TEXT CHECK (result_digest IS NULL OR length(result_digest) = 64),
    reason TEXT CHECK (reason IS NULL OR (json_valid(reason) AND length(reason) <= 4096)),
    UNIQUE (operation_id, item_ordinal, effect_ordinal),
    UNIQUE (id, operation_id, item_ordinal),
    FOREIGN KEY (operation_id, item_ordinal)
        REFERENCES interop_operation_item (operation_id, ordinal) ON DELETE RESTRICT
) STRICT;

CREATE TABLE interop_field_baseline (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    group_code TEXT NOT NULL CHECK (group_code IN (
        'membership_monitoring','tags','quality_profiles_definitions',
        'custom_formats','delay_release_profiles','roots','indexers','clients')),
    entity_id INTEGER NOT NULL REFERENCES interop_entity (id) ON DELETE RESTRICT,
    field_id TEXT NOT NULL CHECK (length(field_id) BETWEEN 1 AND 128),
    accepted_baseline_digest TEXT NOT NULL CHECK (length(accepted_baseline_digest) = 64),
    baseline_value TEXT CHECK (baseline_value IS NULL OR (json_valid(baseline_value) AND length(baseline_value) <= 1048576)),
    local_revision INTEGER NOT NULL CHECK (local_revision >= 0),
    remote_digest TEXT CHECK (remote_digest IS NULL OR length(remote_digest) = 64),
    state TEXT NOT NULL CHECK (state IN ('known','unknown','conflict','soft_deleted')),
    managed_scope_id INTEGER,
    accepted_by_operation_id INTEGER NOT NULL REFERENCES interop_operation (id) ON DELETE RESTRICT,
    UNIQUE (instance_id, group_code, entity_id, field_id, accepted_baseline_digest),
    UNIQUE (id, field_id)
) STRICT;

CREATE TABLE interop_write_audit (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    operation_id INTEGER NOT NULL,
    item_ordinal INTEGER NOT NULL CHECK (item_ordinal BETWEEN 0 AND 999999),
    transition_sequence INTEGER NOT NULL CHECK (transition_sequence BETWEEN 1 AND 3),
    previous_sequence INTEGER CHECK (previous_sequence IS NULL OR previous_sequence BETWEEN 1 AND 2),
    previous_audit_id INTEGER REFERENCES interop_write_audit (id) ON DELETE RESTRICT DEFERRABLE INITIALLY DEFERRED,
    send_id INTEGER,
    field_baseline_id INTEGER NOT NULL,
    field_id TEXT NOT NULL CHECK (length(field_id) BETWEEN 1 AND 128),
    direction TEXT NOT NULL CHECK (direction IN ('pull','push')),
    before_digest TEXT NOT NULL CHECK (length(before_digest) = 64),
    desired_digest TEXT NOT NULL CHECK (length(desired_digest) = 64),
    observed_after_digest TEXT CHECK (observed_after_digest IS NULL OR length(observed_after_digest) = 64),
    state TEXT NOT NULL CHECK (state IN ('reserved','applied','unknown','reconciled','rejected')),
    reason TEXT CHECK (reason IS NULL OR (json_valid(reason) AND length(reason) <= 4096)),
    at INTEGER NOT NULL,
    event_digest TEXT NOT NULL CHECK (length(event_digest) = 64),
    UNIQUE (operation_id, item_ordinal, transition_sequence),
    FOREIGN KEY (operation_id, item_ordinal, field_baseline_id, field_id, direction)
        REFERENCES interop_operation_item (operation_id, ordinal, sync_field_baseline_id, sync_field_id, sync_direction)
        ON DELETE RESTRICT,
    FOREIGN KEY (send_id, operation_id, item_ordinal)
        REFERENCES interop_send (id, operation_id, item_ordinal) ON DELETE RESTRICT,
    CHECK ((transition_sequence = 1) = (previous_sequence IS NULL))
) STRICT;

CREATE TABLE interop_quarantine (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    entity_kind TEXT NOT NULL CHECK (entity_kind IN (
        'library','tags','quality_profiles','quality_definitions','custom_formats',
        'delay_profiles','release_profiles','roots','remote_paths','indexers',
        'clients','notifications','blocklist','exclusions','history')),
    source_id TEXT NOT NULL CHECK (length(source_id) BETWEEN 1 AND 128),
    reason_code TEXT NOT NULL CHECK (length(reason_code) BETWEEN 1 AND 64),
    existing_target_namespace TEXT CHECK (existing_target_namespace IS NULL OR length(existing_target_namespace) BETWEEN 1 AND 64),
    existing_target_id TEXT CHECK (existing_target_id IS NULL OR length(existing_target_id) BETWEEN 1 AND 128),
    proposed_target_namespace TEXT CHECK (proposed_target_namespace IS NULL OR length(proposed_target_namespace) BETWEEN 1 AND 64),
    proposed_target_id TEXT CHECK (proposed_target_id IS NULL OR length(proposed_target_id) BETWEEN 1 AND 128),
    existing_target_digest TEXT CHECK (existing_target_digest IS NULL OR length(existing_target_digest) = 64),
    proposed_target_digest TEXT CHECK (proposed_target_digest IS NULL OR length(proposed_target_digest) = 64),
    evidence_digest TEXT NOT NULL CHECK (length(evidence_digest) = 64),
    operation_id INTEGER REFERENCES interop_operation (id) ON DELETE RESTRICT,
    state TEXT NOT NULL CHECK (state IN ('open','resolved')),
    created_at INTEGER NOT NULL,
    CHECK ((existing_target_namespace IS NULL) = (existing_target_id IS NULL)),
    CHECK ((proposed_target_namespace IS NULL) = (proposed_target_id IS NULL))
) STRICT;

CREATE TABLE interop_dirty_scope (
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    group_code TEXT NOT NULL CHECK (group_code IN (
        'membership_monitoring','tags','quality_profiles_definitions',
        'custom_formats','delay_release_profiles','roots','indexers','clients')),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    active_operation_id INTEGER REFERENCES interop_operation (id) ON DELETE RESTRICT,
    pending INTEGER NOT NULL DEFAULT 0 CHECK (pending IN (0, 1)),
    last_hint_digest TEXT CHECK (last_hint_digest IS NULL OR length(last_hint_digest) = 64),
    next_due_at INTEGER,
    reason TEXT CHECK (reason IS NULL OR (json_valid(reason) AND length(reason) <= 4096)),
    PRIMARY KEY (instance_id, group_code)
) STRICT;

CREATE TABLE interop_manager_scope (
    id INTEGER PRIMARY KEY CHECK (id > 0),
    revision INTEGER NOT NULL CHECK (revision >= 1),
    instance_id TEXT NOT NULL CHECK (length(instance_id) BETWEEN 1 AND 128),
    group_code TEXT NOT NULL CHECK (group_code IN (
        'membership_monitoring','tags','quality_profiles_definitions',
        'custom_formats','delay_release_profiles','roots','indexers','clients')),
    declared_manager TEXT NOT NULL CHECK (length(declared_manager) BETWEEN 1 AND 128),
    edit_location TEXT NOT NULL CHECK (length(edit_location) BETWEEN 1 AND 512),
    baseline_digest TEXT NOT NULL CHECK (length(baseline_digest) = 64),
    state TEXT NOT NULL CHECK (state IN ('active','conflict','stopped')),
    reassignment_operation_id INTEGER REFERENCES interop_operation (id) ON DELETE RESTRICT
) STRICT;

CREATE TABLE interop_manager_field (
    scope_id INTEGER NOT NULL REFERENCES interop_manager_scope (id) ON DELETE RESTRICT,
    entity_id INTEGER NOT NULL REFERENCES interop_entity (id) ON DELETE RESTRICT,
    field_id TEXT NOT NULL CHECK (length(field_id) BETWEEN 1 AND 128),
    accepted_baseline_digest TEXT NOT NULL CHECK (length(accepted_baseline_digest) = 64),
    correction_spent INTEGER NOT NULL DEFAULT 0 CHECK (correction_spent IN (0, 1)),
    send_id INTEGER REFERENCES interop_send (id) ON DELETE RESTRICT,
    PRIMARY KEY (scope_id, entity_id, field_id, accepted_baseline_digest)
) STRICT;

CREATE TABLE interop_request_tombstone (
    subject_digest TEXT NOT NULL CHECK (length(subject_digest) = 64),
    kind TEXT NOT NULL CHECK (kind IN ('import','forward','transfer','sync','historical_resume')),
    resource_namespace TEXT NOT NULL CHECK (length(resource_namespace) BETWEEN 1 AND 64),
    resource_id TEXT NOT NULL CHECK (length(resource_id) BETWEEN 1 AND 128),
    request_id TEXT NOT NULL CHECK (length(request_id) = 32),
    payload_digest TEXT NOT NULL CHECK (length(payload_digest) = 64),
    terminal_operation_id INTEGER NOT NULL REFERENCES interop_operation (id) ON DELETE RESTRICT,
    terminal_result_digest TEXT NOT NULL CHECK (length(terminal_result_digest) = 64),
    PRIMARY KEY (subject_digest, kind, resource_namespace, resource_id, request_id)
) STRICT;

CREATE INDEX interop_snapshot_resume ON interop_snapshot (state, id);
CREATE INDEX interop_snapshot_items_page ON interop_snapshot_item (snapshot_id, ordinal);
CREATE INDEX interop_entity_canonical ON interop_entity (canonical_namespace, canonical_id, id) WHERE canonical_id IS NOT NULL;
CREATE INDEX interop_preview_subject ON interop_preview (subject_digest, kind, id);
CREATE INDEX interop_preview_expiry ON interop_preview (state, expires_at, id);
CREATE INDEX interop_operation_pending ON interop_operation (state, id);
CREATE INDEX interop_operation_instance ON interop_operation (instance_id, id);
CREATE INDEX interop_operation_items_page ON interop_operation_item (operation_id, ordinal);
CREATE INDEX interop_send_reconcile ON interop_send (state, id);
CREATE INDEX interop_send_correlation ON interop_send (target_instance_id, correlation_digest, id);
CREATE INDEX interop_baseline_field ON interop_field_baseline (instance_id, group_code, entity_id, field_id, id);
CREATE INDEX interop_audit_operation ON interop_write_audit (operation_id, item_ordinal, transition_sequence);
CREATE INDEX interop_audit_page ON interop_write_audit (operation_id, id);
CREATE INDEX interop_quarantine_open ON interop_quarantine (instance_id, entity_kind, source_id, id) WHERE state = 'open';
CREATE INDEX interop_dirty_due ON interop_dirty_scope (next_due_at, instance_id, group_code);
CREATE INDEX interop_manager_field_spend ON interop_manager_field (entity_id, field_id, accepted_baseline_digest);

-- +goose StatementBegin
CREATE TRIGGER interop_snapshot_item_staging_insert
BEFORE INSERT ON interop_snapshot_item
WHEN (SELECT state FROM interop_snapshot WHERE id = NEW.snapshot_id) <> 'staging'
BEGIN SELECT RAISE(ABORT, 'snapshot_not_staging'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_snapshot_item_staging_update
BEFORE UPDATE ON interop_snapshot_item
WHEN (SELECT state FROM interop_snapshot WHERE id = OLD.snapshot_id) <> 'staging'
BEGIN SELECT RAISE(ABORT, 'snapshot_not_staging'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_snapshot_item_staging_delete
BEFORE DELETE ON interop_snapshot_item
WHEN (SELECT state FROM interop_snapshot WHERE id = OLD.snapshot_id) <> 'staging'
BEGIN SELECT RAISE(ABORT, 'snapshot_not_staging'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_snapshot_seal_immutable
BEFORE UPDATE ON interop_snapshot
WHEN OLD.state IN ('sealed','active')
  AND (NEW.instance_id <> OLD.instance_id OR NEW.group_code <> OLD.group_code
    OR NEW.scope_digest <> OLD.scope_digest OR NEW.content_digest <> OLD.content_digest
    OR NEW.row_count <> OLD.row_count OR NEW.encoded_bytes <> OLD.encoded_bytes
    OR NEW.completeness <> OLD.completeness)
BEGIN SELECT RAISE(ABORT, 'snapshot_sealed_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_snapshot_active_complete
BEFORE INSERT ON interop_snapshot_active
WHEN NOT EXISTS (SELECT 1 FROM interop_snapshot WHERE id = NEW.snapshot_id
    AND instance_id = NEW.instance_id AND group_code = NEW.group_code
    AND completeness = 'complete' AND state IN ('sealed','active'))
BEGIN SELECT RAISE(ABORT, 'snapshot_not_complete_sealed'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_snapshot_active_complete_update
BEFORE UPDATE ON interop_snapshot_active
WHEN NOT EXISTS (SELECT 1 FROM interop_snapshot WHERE id = NEW.snapshot_id
    AND instance_id = NEW.instance_id AND group_code = NEW.group_code
    AND completeness = 'complete' AND state IN ('sealed','active'))
BEGIN SELECT RAISE(ABORT, 'snapshot_not_complete_sealed'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_preview_sealed_immutable
BEFORE UPDATE ON interop_preview
WHEN OLD.state IN ('sealed','accepted')
  AND (NEW.subject_digest <> OLD.subject_digest OR NEW.kind <> OLD.kind
    OR NEW.instance_id <> OLD.instance_id OR NEW.source_digest <> OLD.source_digest
    OR NEW.report_digest <> OLD.report_digest)
BEGIN SELECT RAISE(ABORT, 'preview_sealed_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_operation_identity_immutable
BEFORE UPDATE ON interop_operation
WHEN NEW.subject_digest <> OLD.subject_digest OR NEW.kind <> OLD.kind
  OR NEW.request_id <> OLD.request_id OR NEW.payload_digest <> OLD.payload_digest
BEGIN SELECT RAISE(ABORT, 'operation_identity_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_operation_item_membership_immutable
BEFORE UPDATE ON interop_operation_item
WHEN NEW.operation_id <> OLD.operation_id OR NEW.ordinal <> OLD.ordinal
  OR NEW.canonical_item_namespace <> OLD.canonical_item_namespace
  OR NEW.canonical_item_id <> OLD.canonical_item_id
  OR NEW.selected_membership_digest <> OLD.selected_membership_digest
  OR NEW.sync_field_baseline_id IS NOT OLD.sync_field_baseline_id
  OR NEW.sync_field_id IS NOT OLD.sync_field_id
  OR NEW.sync_direction IS NOT OLD.sync_direction
BEGIN SELECT RAISE(ABORT, 'operation_item_membership_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_send_identity_immutable
BEFORE UPDATE ON interop_send
WHEN NEW.operation_id <> OLD.operation_id OR NEW.item_ordinal <> OLD.item_ordinal
  OR NEW.effect_ordinal <> OLD.effect_ordinal OR NEW.effect_kind <> OLD.effect_kind
  OR NEW.request_digest <> OLD.request_digest
  OR NEW.correlation_digest <> OLD.correlation_digest
BEGIN SELECT RAISE(ABORT, 'send_identity_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_send_spent_monotone
BEFORE UPDATE OF state ON interop_send
WHEN OLD.state IN ('applied','rejected','reconciled') AND NEW.state <> OLD.state
BEGIN SELECT RAISE(ABORT, 'send_terminal_monotone'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_audit_immutable_update
BEFORE UPDATE ON interop_write_audit
BEGIN SELECT RAISE(ABORT, 'audit_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_audit_immutable_delete
BEFORE DELETE ON interop_write_audit
BEGIN SELECT RAISE(ABORT, 'audit_immutable'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_audit_transition_insert
BEFORE INSERT ON interop_write_audit
WHEN (NEW.transition_sequence > 1 AND (
    NEW.previous_sequence IS NULL
    OR NEW.previous_sequence <> NEW.transition_sequence - 1
    OR NEW.previous_audit_id IS NULL
    OR NOT EXISTS (SELECT 1 FROM interop_write_audit
        WHERE id = NEW.previous_audit_id AND operation_id = NEW.operation_id
          AND item_ordinal = NEW.item_ordinal
          AND transition_sequence = NEW.previous_sequence)))
  OR (NEW.transition_sequence = 1 AND (NEW.previous_sequence IS NOT NULL OR NEW.previous_audit_id IS NOT NULL))
  OR (NEW.transition_sequence = 2 AND NEW.state NOT IN ('applied','unknown','rejected'))
  OR (NEW.transition_sequence = 3 AND NEW.state <> 'reconciled')
  OR (NEW.transition_sequence = 1 AND NEW.direction = 'push' AND NEW.state <> 'reserved')
  OR (NEW.transition_sequence = 1 AND NEW.direction = 'pull' AND NEW.state NOT IN ('applied','rejected'))
BEGIN SELECT RAISE(ABORT, 'audit_transition_invalid'); END;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TRIGGER interop_manager_spent_monotone
BEFORE UPDATE OF correction_spent ON interop_manager_field
WHEN OLD.correction_spent = 1 AND NEW.correction_spent = 0
BEGIN SELECT RAISE(ABORT, 'manager_spent_monotone'); END;
-- +goose StatementEnd
