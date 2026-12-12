-- name: InsertInteropSnapshot :one
INSERT INTO interop_snapshot (revision, instance_id, group_code, profile_id, profile_revision, scope_digest, content_digest, observed_at, completeness, state, row_count, encoded_bytes, origin_operation_id, origin_baseline_digest, origin_side)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetInteropSnapshot :one
SELECT * FROM interop_snapshot WHERE id = ?;

-- name: InsertInteropSnapshotItem :exec
INSERT INTO interop_snapshot_item (snapshot_id, ordinal, entity_kind, source_id, identity_digest, typed_observation, observation_digest)
VALUES (?, ?, ?, ?, ?, ?, ?);

-- name: ListInteropSnapshotItems :many
SELECT * FROM interop_snapshot_item
WHERE snapshot_id = ? AND ordinal > ?
ORDER BY ordinal LIMIT ?;

-- name: SealInteropSnapshot :execrows
UPDATE interop_snapshot
SET state = 'sealed', revision = revision + 1, content_digest = ?, row_count = ?, encoded_bytes = ?
WHERE id = ? AND state = 'staging' AND revision = ?;

-- name: GetActiveInteropSnapshot :one
SELECT s.* FROM interop_snapshot s
JOIN interop_snapshot_active a ON a.snapshot_id = s.id
WHERE a.instance_id = ? AND a.group_code = ?;

-- name: ActivateInteropSnapshot :exec
INSERT INTO interop_snapshot_active (instance_id, group_code, snapshot_id, snapshot_revision, scope_digest)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (instance_id, group_code) DO UPDATE SET
    snapshot_id = excluded.snapshot_id,
    snapshot_revision = excluded.snapshot_revision,
    scope_digest = excluded.scope_digest;

-- name: ListResumableInteropSnapshots :many
SELECT * FROM interop_snapshot WHERE state = 'staging' ORDER BY id LIMIT ?;

-- name: GetInteropEntity :one
SELECT * FROM interop_entity WHERE id = ?;

-- name: FindInteropEntityBySource :one
SELECT * FROM interop_entity WHERE instance_id = ? AND entity_kind = ? AND source_id = ?;

-- name: InsertInteropEntity :one
INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest, canonical_namespace, canonical_id, source_incarnation_digest, disposition, profile_id, profile_revision, evidence_digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: CASInteropEntity :execrows
UPDATE interop_entity
SET revision = revision + 1, canonical_namespace = ?, canonical_id = ?,
    source_incarnation_digest = ?, disposition = ?
WHERE id = ? AND revision = ?;

-- name: ListInteropEntitiesByCanonical :many
SELECT * FROM interop_entity
WHERE canonical_namespace = ? AND canonical_id = ? AND id > ?
ORDER BY id LIMIT ?;

-- name: InsertInteropPreview :one
INSERT INTO interop_preview (revision, subject_digest, kind, instance_id, snapshot_id, selection_id, selection_revision, selection_digest, source_digest, target_fence_id, target_fence_revision, target_fence_digest, config_revision, report_digest, expires_at, state)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetInteropPreview :one
SELECT * FROM interop_preview WHERE id = ?;

-- name: SealInteropPreview :execrows
UPDATE interop_preview SET state = 'sealed', revision = revision + 1
WHERE id = ? AND state = 'draft' AND revision = ?;

-- name: AcceptInteropPreview :execrows
UPDATE interop_preview SET state = 'accepted', revision = revision + 1
WHERE id = ? AND state = 'sealed' AND revision = ?;

-- name: ListExpiredUnacceptedInteropPreviews :many
SELECT * FROM interop_preview
WHERE state IN ('draft', 'sealed') AND expires_at <= ?
ORDER BY id LIMIT ?;

-- name: DeleteUnacceptedInteropPreview :execrows
DELETE FROM interop_preview WHERE id = ? AND state IN ('draft', 'sealed', 'expired');

-- name: FindInteropOperationRequest :one
SELECT * FROM interop_operation
WHERE subject_digest = ? AND kind = ? AND resource_namespace = ? AND resource_id = ? AND request_id = ?;

-- name: InsertInteropOperation :one
INSERT INTO interop_operation (revision, subject_digest, kind, request_id, payload_digest, resource_namespace, resource_id, execution_id, preview_id, selection_id, selection_revision, selection_digest, instance_id, direction, from_owner, to_owner, state, checkpoint, applied, total, reason, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetInteropOperation :one
SELECT * FROM interop_operation WHERE id = ?;

-- name: CASInteropOperation :execrows
UPDATE interop_operation
SET revision = revision + 1, state = ?, checkpoint = ?, applied = ?, reason = ?, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertInteropOperationItem :exec
INSERT INTO interop_operation_item (operation_id, ordinal, canonical_item_namespace, canonical_item_id, selected_membership_digest, expected_fence_id, expected_fence_revision, expected_fence_digest, outcome, owner_ref, revision, reason, sync_field_baseline_id, sync_field_id, sync_direction, audit_sequence, audit_state, last_audit_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListInteropOperationItems :many
SELECT * FROM interop_operation_item
WHERE operation_id = ? AND ordinal > ?
ORDER BY ordinal LIMIT ?;

-- name: CASInteropOperationItem :execrows
UPDATE interop_operation_item
SET revision = revision + 1, outcome = ?, owner_ref = ?, reason = ?
WHERE operation_id = ? AND ordinal = ? AND revision = ?;

-- name: ListUnresolvedInteropOperations :many
SELECT * FROM interop_operation
WHERE state NOT IN ('complete', 'activated', 'failed')
ORDER BY id LIMIT ?;

-- name: GetInteropRequestTombstone :one
SELECT * FROM interop_request_tombstone
WHERE subject_digest = ? AND kind = ? AND resource_namespace = ? AND resource_id = ? AND request_id = ?;

-- name: InsertInteropRequestTombstone :exec
INSERT INTO interop_request_tombstone (subject_digest, kind, resource_namespace, resource_id, request_id, payload_digest, terminal_operation_id, terminal_result_digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: ReserveInteropSend :one
INSERT INTO interop_send (operation_id, item_ordinal, effect_ordinal, effect_kind, target_instance_id, target_source_id, request_digest, correlation_digest, authority_id, baseline_digest, state, reserved_at, sent_at, observed_at, result_digest, reason)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetInteropSend :one
SELECT * FROM interop_send WHERE id = ?;

-- name: FindInteropSendCorrelation :one
SELECT * FROM interop_send WHERE target_instance_id = ? AND correlation_digest = ?;

-- name: CASInteropSend :execrows
UPDATE interop_send
SET state = ?, sent_at = ?, observed_at = ?, result_digest = ?, reason = ?
WHERE id = ? AND state = ?;

-- name: ListUnresolvedInteropSends :many
SELECT * FROM interop_send WHERE state IN ('reserved', 'sent', 'unknown') ORDER BY id LIMIT ?;

-- name: GetInteropFieldBaseline :one
SELECT * FROM interop_field_baseline WHERE id = ?;

-- name: ListInteropFieldBaselines :many
SELECT * FROM interop_field_baseline
WHERE instance_id = ? AND group_code = ? AND id > ?
ORDER BY id LIMIT ?;

-- name: InsertInteropFieldBaseline :one
INSERT INTO interop_field_baseline (revision, instance_id, group_code, entity_id, field_id, accepted_baseline_digest, baseline_value, local_revision, remote_digest, state, managed_scope_id, accepted_by_operation_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: CASInteropFieldBaseline :execrows
UPDATE interop_field_baseline
SET revision = revision + 1, state = ?, baseline_value = ?, local_revision = ?, remote_digest = ?
WHERE id = ? AND revision = ?;

-- name: GetInteropAuditEvent :one
SELECT * FROM interop_write_audit
WHERE operation_id = ? AND item_ordinal = ? AND transition_sequence = ?;

-- name: GetInteropItemAuditHead :one
SELECT i.revision, i.sync_field_baseline_id, i.sync_field_id, i.sync_direction,
       i.audit_sequence, i.audit_state, i.last_audit_id
FROM interop_operation_item i
WHERE i.operation_id = ? AND i.ordinal = ?;

-- name: ListInteropItemAuditEvents :many
SELECT * FROM interop_write_audit
WHERE operation_id = ? AND item_ordinal = ? AND transition_sequence > ?
ORDER BY transition_sequence LIMIT ?;

-- name: InsertInteropWriteAudit :one
INSERT INTO interop_write_audit (operation_id, item_ordinal, transition_sequence, previous_sequence, previous_audit_id, send_id, field_baseline_id, field_id, direction, before_digest, desired_digest, observed_after_digest, state, reason, at, event_digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: CASInteropItemAuditHead :execrows
UPDATE interop_operation_item
SET revision = revision + 1, audit_sequence = ?, audit_state = ?, last_audit_id = ?
WHERE operation_id = ? AND ordinal = ? AND revision = ? AND audit_sequence = ?;

-- name: ListInteropWriteAudit :many
SELECT * FROM interop_write_audit WHERE id > ? ORDER BY id LIMIT ?;

-- name: FindInteropQuarantine :one
SELECT * FROM interop_quarantine
WHERE instance_id = ? AND entity_kind = ? AND source_id = ? AND reason_code = ?
  AND existing_target_digest IS ? AND proposed_target_digest IS ?;

-- name: InsertInteropQuarantine :one
INSERT INTO interop_quarantine (revision, instance_id, entity_kind, source_id, reason_code, existing_target_namespace, existing_target_id, proposed_target_namespace, proposed_target_id, existing_target_digest, proposed_target_digest, evidence_digest, operation_id, state, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: GetInteropQuarantine :one
SELECT * FROM interop_quarantine WHERE id = ?;

-- name: ListInteropQuarantine :many
SELECT * FROM interop_quarantine
WHERE instance_id = ? AND id > ?
ORDER BY id LIMIT ?;

-- name: CASInteropQuarantine :execrows
UPDATE interop_quarantine SET revision = revision + 1, state = ?
WHERE id = ? AND revision = ?;

-- name: GetInteropDirtyScope :one
SELECT * FROM interop_dirty_scope WHERE instance_id = ? AND group_code = ?;

-- name: UpsertInteropDirtyScope :exec
INSERT INTO interop_dirty_scope (instance_id, group_code, revision, active_operation_id, pending, last_hint_digest, next_due_at, reason)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (instance_id, group_code) DO UPDATE SET
    revision = excluded.revision,
    active_operation_id = excluded.active_operation_id,
    pending = excluded.pending,
    last_hint_digest = excluded.last_hint_digest,
    next_due_at = excluded.next_due_at,
    reason = excluded.reason;

-- name: ClaimInteropDirtyScope :execrows
UPDATE interop_dirty_scope
SET revision = revision + 1, active_operation_id = ?, pending = 0
WHERE instance_id = ? AND group_code = ? AND revision = ? AND active_operation_id IS NULL;

-- name: FinishInteropDirtyScope :execrows
UPDATE interop_dirty_scope
SET revision = revision + 1, active_operation_id = NULL, next_due_at = ?, reason = ?
WHERE instance_id = ? AND group_code = ? AND active_operation_id = ?;

-- name: ListDueInteropDirtyScopes :many
SELECT * FROM interop_dirty_scope
WHERE next_due_at IS NOT NULL AND next_due_at <= ?
ORDER BY next_due_at, instance_id, group_code LIMIT ?;

-- name: GetInteropManagerScope :one
SELECT * FROM interop_manager_scope WHERE id = ?;

-- name: InsertInteropManagerScope :one
INSERT INTO interop_manager_scope (revision, instance_id, group_code, declared_manager, edit_location, baseline_digest, state, reassignment_operation_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *;

-- name: CASInteropManagerScope :execrows
UPDATE interop_manager_scope
SET revision = revision + 1, state = ?, baseline_digest = ?, edit_location = ?
WHERE id = ? AND revision = ?;

-- name: ListInteropManagerFields :many
SELECT * FROM interop_manager_field
WHERE scope_id = ? AND entity_id > ?
ORDER BY entity_id, field_id LIMIT ?;

-- name: FindInteropManagerBaselineSpend :one
SELECT * FROM interop_manager_field
WHERE entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?;

-- name: InsertInteropManagerField :exec
INSERT INTO interop_manager_field (scope_id, entity_id, field_id, accepted_baseline_digest, correction_spent, send_id)
VALUES (?, ?, ?, ?, ?, ?);

-- name: ReserveInteropManagerCorrection :execrows
UPDATE interop_manager_field SET correction_spent = 1, send_id = ?
WHERE scope_id = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ? AND correction_spent = 0;
