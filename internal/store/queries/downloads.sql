-- name: InsertClientConfig :exec
INSERT INTO client_config (
    id, revision, kind, name, enabled, protocol, priority,
    implementation, version, api_version,
    origin_scheme, origin_host, origin_port, tls_pin_spki,
    category, scope_revision, settings,
    remove_completed_downloads, remove_failed_downloads,
    created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetClientConfigByID :one
SELECT
    id, revision, kind, name, enabled, protocol, priority,
    implementation, version, api_version,
    origin_scheme, origin_host, origin_port, tls_pin_spki,
    category, scope_revision, settings,
    remove_completed_downloads, remove_failed_downloads,
    created_at, updated_at
FROM client_config WHERE id = ?;

-- name: CASClientConfig :execrows
UPDATE client_config SET
    revision = ?,
    name = ?,
    enabled = ?,
    priority = ?,
    origin_scheme = ?,
    origin_host = ?,
    origin_port = ?,
    tls_pin_spki = ?,
    category = ?,
    scope_revision = ?,
    settings = ?,
    remove_completed_downloads = ?,
    remove_failed_downloads = ?,
    updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertClientConfigSchema :exec
INSERT INTO client_config_schema (
    client_id, revision, digest, implementation, version, api_version, fields
) VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: GetClientConfigSchema :one
SELECT client_id, revision, digest, implementation, version, api_version, fields
FROM client_config_schema WHERE client_id = ?;

-- name: InsertClientConfigCapability :exec
INSERT INTO client_config_capability (client_id, revision, digest, payload, tested_at)
VALUES (?, ?, ?, ?, ?);

-- name: UpsertClientConfigCapability :exec
INSERT INTO client_config_capability (client_id, revision, digest, payload, tested_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (client_id) DO UPDATE SET
    revision = excluded.revision,
    digest = excluded.digest,
    payload = excluded.payload,
    tested_at = excluded.tested_at;

-- name: GetClientConfigCapability :one
SELECT client_id, revision, digest, payload, tested_at
FROM client_config_capability WHERE client_id = ?;

-- name: InsertClientConfigCredential :exec
INSERT INTO client_config_credential (client_id, field, secret_id, secret_version, purpose)
VALUES (?, ?, ?, ?, ?);

-- name: DeleteClientConfigCredential :execrows
DELETE FROM client_config_credential WHERE client_id = ? AND field = ?;

-- name: GetClientConfigCredential :one
SELECT client_id, field, secret_id, secret_version, purpose
FROM client_config_credential WHERE client_id = ? AND field = ?;

-- name: ListClientConfigCredentials :many
SELECT client_id, field, secret_id, secret_version, purpose
FROM client_config_credential WHERE client_id = ? ORDER BY field;

-- name: InsertClientConfigSavedPolicy :exec
INSERT INTO client_config_saved_policy (
    client_id, branch, revision, config_revision, subject_kind, subject_id,
    installation_id, restore_epoch, scope_revision, scope_digest,
    source_contract_sha256, capability_digest, effect, provenance_digest
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetClientConfigSavedPolicy :one
SELECT
    client_id, branch, revision, config_revision, subject_kind, subject_id,
    installation_id, restore_epoch, scope_revision, scope_digest,
    source_contract_sha256, capability_digest, effect, provenance_digest
FROM client_config_saved_policy WHERE client_id = ? AND branch = ?;

-- name: FindClientConfigRequest :one
SELECT id, params, state
FROM job
WHERE kind = 'client.config' AND class = 'required' AND dedupe_key = ?
ORDER BY id LIMIT 1;

-- name: GetClientConfigReceiptByID :one
SELECT id, params, state
FROM job
WHERE id = ? AND kind = 'client.config' AND class = 'required';

-- name: InsertDownloadItem :one
INSERT INTO download_item (
    client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason,
    completed_at, import_started_at, revision, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
RETURNING id;

-- name: GetDownloadItem :one
SELECT id, client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason,
       completed_at, import_started_at, revision, created_at, updated_at
FROM download_item WHERE client_id = ? AND item_id = ?;

-- name: GetDownloadItemByID :one
SELECT id, client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason,
       completed_at, import_started_at, revision, created_at, updated_at
FROM download_item WHERE id = ?;

-- name: UpdateDownloadItemState :execrows
UPDATE download_item SET
    state = ?, reason = ?, name = ?, size_bytes = ?,
    completed_at = COALESCE(?, completed_at),
    import_started_at = COALESCE(?, import_started_at),
    revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: ListDownloadItems :many
SELECT id, client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason,
       completed_at, import_started_at, revision, created_at, updated_at
FROM download_item WHERE id > ? ORDER BY id LIMIT ?;

-- name: CountDownloadItems :one
SELECT COUNT(*) FROM download_item;

-- name: InsertDownloadObservation :one
INSERT INTO download_observation (client_id, item_id, generation, sequence, state, reason, observed_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: NextDownloadObservationSequence :one
SELECT COALESCE(MAX(sequence), -1) + 1 FROM download_observation WHERE client_id = ? AND generation = ?;

-- name: GetDownloadPoll :one
SELECT client_id, generation, state, coalesced, started_at, finished_at, reset_at, revision
FROM download_poll WHERE client_id = ?;

-- name: InsertDownloadPoll :exec
INSERT INTO download_poll (client_id, generation, state, coalesced, started_at, finished_at, reset_at, revision)
VALUES (?, ?, 'idle', 0, NULL, NULL, NULL, 1);

-- name: BeginDownloadPoll :execrows
UPDATE download_poll SET
    state = 'running', started_at = ?, revision = revision + 1
WHERE client_id = ? AND state = 'idle';

-- name: CoalesceDownloadPoll :exec
UPDATE download_poll SET coalesced = coalesced + 1, revision = revision + 1
WHERE client_id = ? AND state = 'running';

-- name: FinishDownloadPoll :execrows
UPDATE download_poll SET
    state = 'idle', finished_at = ?, revision = revision + 1
WHERE client_id = ? AND state = 'running';

-- name: ResetDownloadPoll :execrows
UPDATE download_poll SET
    generation = generation + 1, reset_at = ?, state = 'idle', finished_at = ?,
    revision = revision + 1
WHERE client_id = ?;

-- name: GetDownloadPollConfig :one
SELECT id, interval_seconds, revision, updated_at FROM download_poll_config WHERE id = 1;

-- name: InsertDownloadOutcome :one
INSERT INTO download_outcome (
    selected_work_id, slot_id, ordinal, state, reason, observation_id, admission_id,
    intent_id, submission_id, execution_id, imported_identity, imported_material,
    source_profile_binding, source_header, release_key, evidence_sha256, check_state,
    binding_sha256, operation_id, publication_receipt_id, bin_entry_id,
    revision, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
RETURNING id;

-- name: GetDownloadOutcome :one
SELECT id, selected_work_id, slot_id, ordinal, state, reason, observation_id, admission_id,
       intent_id, submission_id, execution_id, imported_identity, imported_material,
       source_profile_binding, source_header, release_key, evidence_sha256, check_state,
       binding_sha256, operation_id, publication_receipt_id, bin_entry_id,
       revision, created_at, updated_at
FROM download_outcome WHERE selected_work_id = ? AND slot_id = ?;

-- name: ListDownloadOutcomes :many
SELECT id, selected_work_id, slot_id, ordinal, state, reason, observation_id, admission_id,
       intent_id, submission_id, execution_id, imported_identity, imported_material,
       source_profile_binding, source_header, release_key, evidence_sha256, check_state,
       binding_sha256, operation_id, publication_receipt_id, bin_entry_id,
       revision, created_at, updated_at
FROM download_outcome WHERE selected_work_id = ? ORDER BY ordinal;

-- name: UpdateDownloadOutcomeState :execrows
UPDATE download_outcome SET
    state = ?, reason = ?, check_state = ?, operation_id = COALESCE(?, operation_id),
    publication_receipt_id = COALESCE(?, publication_receipt_id),
    bin_entry_id = COALESCE(?, bin_entry_id), revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: CountOpenDownloadOutcomes :one
SELECT COUNT(*) FROM download_outcome WHERE selected_work_id = ? AND state NOT IN ('imported', 'ignored');

-- name: InsertDownloadStage :one
INSERT INTO download_stage (selected_work_id, slot_id, stage, state, reason, observed_at)
VALUES (?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListDownloadStages :many
SELECT id, selected_work_id, slot_id, stage, state, reason, observed_at
FROM download_stage WHERE selected_work_id = ? AND slot_id = ? ORDER BY id;

-- name: InsertDownloadHistory :one
INSERT INTO download_history (
    kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
    imported_identity, imported_material, event_key, event_time, observed_at, source_header,
    indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetDownloadHistory :one
SELECT id, kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
       imported_identity, imported_material, event_key, event_time, observed_at, source_header,
       indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at
FROM download_history WHERE id = ?;

-- name: GetDownloadHistoryByEventKey :one
SELECT id, kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
       imported_identity, imported_material, event_key, event_time, observed_at, source_header,
       indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at
FROM download_history WHERE event_key = ?;

-- name: ListDownloadHistory :many
SELECT id, kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
       imported_identity, imported_material, event_key, event_time, observed_at, source_header,
       indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at
FROM download_history WHERE id > ? ORDER BY id LIMIT ?;

-- name: ListDownloadHistoryByTitle :many
SELECT id, kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
       imported_identity, imported_material, event_key, event_time, observed_at, source_header,
       indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at
FROM download_history WHERE title_id = ? AND id > ? ORDER BY id LIMIT ?;

-- name: SeekDownloadHistory :many
SELECT id, kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
       imported_identity, imported_material, event_key, event_time, observed_at, source_header,
       indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at
FROM download_history
WHERE title_id = ? AND (event_time, id) < (?, ?)
ORDER BY event_time DESC, id DESC LIMIT ?;

-- name: CountDownloadHistory :one
SELECT COUNT(*) FROM download_history;

-- name: InsertDownloadHistoryMapping :exec
INSERT INTO download_history_mapping (history_id, ordinal, episode_id, required_part_id, file_path, evidence)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ListDownloadHistoryMappings :many
SELECT history_id, ordinal, episode_id, required_part_id, file_path, evidence
FROM download_history_mapping WHERE history_id = ? ORDER BY ordinal;

-- name: InsertDownloadRemoval :one
INSERT INTO download_removal (selected_work_id, slot_id, client_id, item_id, execution_id, state, reason, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, 'requested', ?, 1, ?, ?)
RETURNING id;

-- name: InsertClientCleanupIntent :one
INSERT INTO client_cleanup_intent (
    revision, removal_operation_id, item_record_id, item_revision, branch,
    completion_id, failure_history_id, producer_digest, effect, config_revision,
    policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
    seeding_revision, dependency_namespace, dependency_id, dependency_revision,
    dependency_digest, state, reason
)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetClientCleanupIntentByCompletion :one
SELECT
    id, revision, removal_operation_id, item_record_id, item_revision, branch,
    completion_id, failure_history_id, producer_digest, effect, config_revision,
    policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
    seeding_revision, dependency_namespace, dependency_id, dependency_revision,
    dependency_digest, state, reason
FROM client_cleanup_intent
WHERE branch = 'completed' AND completion_id = ? AND item_record_id = ?;

-- name: ListCompletedCleanupProjections :many
SELECT w.id, i.id, i.removal_operation_id, i.producer_digest, i.state
FROM selected_work w
LEFT JOIN download_item d ON d.selected_work_id = w.id
LEFT JOIN client_cleanup_intent i ON i.branch = 'completed' AND i.completion_id = w.id AND i.item_record_id = d.id
WHERE w.state = 'completed' ORDER BY w.id LIMIT ?;

-- name: InsertClientRecoveryAttempt :exec
INSERT INTO client_recovery_attempt (
    operation_namespace, operation_id, blocker_kind, evidence_revision,
    environment_revision, ordinal, revision, state, due_at, reserved_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetClientRecoveryAttempt :one
SELECT operation_namespace, operation_id, blocker_kind, evidence_revision,
    environment_revision, ordinal, revision, state, due_at, reserved_at,
    finished_at, reason
FROM client_recovery_attempt
WHERE operation_namespace = ? AND operation_id = ? AND blocker_kind = ?
  AND evidence_revision = ? AND environment_revision = ? AND ordinal = ?;

-- name: GetClientRecoveryUnresolved :one
SELECT operation_namespace, operation_id, blocker_kind, evidence_revision,
    environment_revision, ordinal, revision, state, due_at, reserved_at,
    finished_at, reason
FROM client_recovery_attempt
WHERE operation_namespace = ? AND operation_id = ? AND blocker_kind = ?
  AND evidence_revision = ? AND environment_revision = ?
  AND state IN ('reserved', 'running', 'unknown')
ORDER BY ordinal DESC LIMIT 1;

-- name: CountClientRecoveryAttempts :one
SELECT COUNT(*) FROM client_recovery_attempt
WHERE operation_namespace = ? AND operation_id = ? AND blocker_kind = ?
  AND evidence_revision = ? AND environment_revision = ?;

-- name: ListClientRecoveryAttempts :many
SELECT operation_namespace, operation_id, blocker_kind, evidence_revision,
    environment_revision, ordinal, revision, state, due_at, reserved_at,
    finished_at, reason
FROM client_recovery_attempt
ORDER BY operation_namespace, operation_id, blocker_kind, evidence_revision,
    environment_revision, ordinal LIMIT ?;

-- name: GetClientCleanupIntentByID :one
SELECT
    id, revision, removal_operation_id, item_record_id, item_revision, branch,
    completion_id, failure_history_id, producer_digest, effect, config_revision,
    policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
    seeding_revision, dependency_namespace, dependency_id, dependency_revision,
    dependency_digest, state, reason
FROM client_cleanup_intent WHERE id = ?;

-- name: LinkClientCleanupRemoval :exec
UPDATE client_cleanup_intent
SET removal_operation_id = ?, effect = ?, state = 'pending', reason = 'removal_admitted',
    revision = revision + 1
WHERE id = ? AND removal_operation_id IS NULL AND revision = ? AND state = 'waiting_eligibility';

-- name: RecordClientCleanupRemoval :exec
UPDATE client_cleanup_intent
SET state = ?, reason = ?, revision = revision + 1
WHERE id = ? AND revision = ? AND removal_operation_id = ?;

-- name: InsertClientPolicyRemovalExecution :one
INSERT INTO auth_execution
    (installation_id, origin, parent_execution_id, operation_kind, operation_id, resource_kind, resource_id,
     subject_kind, subject_key, subject_user_id, subject_bypass_digest, credential_kind, credential_revision,
     permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256,
     expires_at, created_at, client_policy_client_id, client_policy_config_revision, client_policy_revision, client_policy_branch)
VALUES (?, 'client_policy', NULL, 'client_remove', ?, 'client_item', ?, 'client_policy', ?, NULL, NULL, NULL, NULL,
     NULL, NULL, ?, '[]', ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;
