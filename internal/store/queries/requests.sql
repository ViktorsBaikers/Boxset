-- name: InsertHouseholdRequest :one
INSERT INTO household_request (id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetHouseholdRequest :one
SELECT * FROM household_request WHERE id = ?;

-- name: FindOpenRequestForSlot :one
SELECT * FROM household_request WHERE slot_id = ? AND status IN ('requested', 'awaiting_approval') ORDER BY id LIMIT 1;

-- name: ListHouseholdRequestsForUser :many
SELECT r.* FROM household_request r
WHERE r.created_by = ? OR EXISTS (SELECT 1 FROM request_need_link l WHERE l.request_id = r.id AND l.user_id = ?)
ORDER BY r.id DESC LIMIT ?;

-- name: GetRequestLinkForUser :one
SELECT * FROM request_need_link WHERE request_id = ? AND user_id = ?;

-- name: InsertRequestNeedLink :one
INSERT INTO request_need_link (request_id, need_id, user_id, linked, created_at)
VALUES (?, ?, ?, ?, ?) RETURNING *;

-- name: ListRequestLinks :many
SELECT * FROM request_need_link WHERE request_id = ? ORDER BY created_at, need_id;

-- name: DecideHouseholdRequest :one
UPDATE household_request SET status = ?, reason_code = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ? RETURNING *;

-- name: CancelHouseholdRequest :one
UPDATE household_request SET status = ?, reason_code = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND status <> 'cancelled' RETURNING *;

-- name: InsertRequestDecision :one
INSERT INTO request_decision (id, revision, request_id, decider_id, decision, note, client_request_id, request_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetRequestDecision :one
SELECT * FROM request_decision WHERE request_id = ?;

-- name: GetRequestDecisionByClient :one
SELECT * FROM request_decision WHERE decider_id = ? AND client_request_id = ?;

-- name: GetRequestLimitPolicy :one
SELECT * FROM request_policy WHERE id = 1;

-- name: CountRequestLimitAdmissions :one
SELECT count(*) FROM limit_charge WHERE user_id = ? AND created_at > ?;

-- name: GetRequestLimitCharge :one
SELECT * FROM limit_charge WHERE request_id = ?;

-- name: RecordRequestLimitCharge :one
INSERT INTO limit_charge (id, revision, user_id, request_id, created_at)
VALUES (?, ?, ?, ?, ?) RETURNING *;

-- name: UpsertRequestPolicy :one
INSERT INTO request_policy (id, revision, enabled, max_admissions, window_seconds)
VALUES (1, 1, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET revision = revision + 1, enabled = excluded.enabled, max_admissions = excluded.max_admissions, window_seconds = excluded.window_seconds
RETURNING *;

-- name: ListRequestPolicyRules :many
SELECT * FROM request_policy_rule ORDER BY dimension;

-- name: ListRequestPolicyMembers :many
SELECT * FROM request_policy_member ORDER BY dimension, ordinal;

-- name: InsertRequestPolicyRule :one
INSERT INTO request_policy_rule (dimension, revision, enabled, max_admissions, window_seconds)
VALUES (?, ?, ?, ?, ?) RETURNING *;

-- name: InsertRequestPolicyMember :one
INSERT INTO request_policy_member (dimension, value, ordinal)
VALUES (?, ?, ?) RETURNING *;

-- name: DeleteRequestPolicyMembers :exec
DELETE FROM request_policy_member;

-- name: DeleteRequestPolicyRules :exec
DELETE FROM request_policy_rule;

-- name: CountPolicyDimensionCharges :one
SELECT count(*) FROM policy_dimension_charge WHERE dimension = ? AND value = ? AND created_at > ?;

-- name: CountPolicyDimensionChargesForRequest :one
SELECT count(*) FROM policy_dimension_charge WHERE request_id = ?;

-- name: RecordPolicyDimensionCharge :one
INSERT INTO policy_dimension_charge (id, revision, dimension, value, request_id, created_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(request_id, dimension, value) DO NOTHING RETURNING *;

-- name: GetRequestExpansionCursor :one
SELECT * FROM request_expansion_cursor WHERE request_id = ?;

-- name: InsertRequestExpansionCursor :one
INSERT INTO request_expansion_cursor (request_id, revision, pinned_season, cursor_episode_id, spent_calls, updated_at)
VALUES (?, ?, ?, ?, ?, ?) RETURNING *;

-- name: AdvanceRequestExpansionCursor :one
UPDATE request_expansion_cursor
SET revision = revision + 1, cursor_episode_id = ?, spent_calls = spent_calls + 1, updated_at = ?
WHERE request_id = ? AND revision = ? RETURNING *;

-- name: InsertRequestExpansionTarget :exec
INSERT INTO request_expansion_target (request_id, episode_id, created_at)
VALUES (?, ?, ?) ON CONFLICT(request_id, episode_id) DO NOTHING;

-- name: CountRequestExpansionTargets :one
SELECT count(*) FROM request_expansion_target WHERE request_id = ?;

-- name: InsertRequestSymptom :one
INSERT INTO request_symptom (id, revision, title_id, slot_id, request_id, reporter_id, status, identified_file_id, note, client_request_id, request_digest, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetRequestSymptom :one
SELECT * FROM request_symptom WHERE id = ?;

-- name: GetRequestSymptomByClient :one
SELECT * FROM request_symptom WHERE reporter_id = ? AND client_request_id = ?;

-- name: ListRequestSymptomsForUser :many
SELECT * FROM request_symptom WHERE reporter_id = ? ORDER BY id DESC LIMIT ?;

-- name: ListRequestSymptoms :many
SELECT * FROM request_symptom ORDER BY id DESC LIMIT ?;

-- name: IdentifyRequestSymptom :one
UPDATE request_symptom SET identified_file_id = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ? AND status = 'unresolved' RETURNING *;

-- name: ResolveRequestSymptom :one
UPDATE request_symptom SET status = 'resolved', revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ? AND status = 'unresolved' RETURNING *;

-- name: ReopenRequestSymptom :one
UPDATE request_symptom SET status = 'unresolved', revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ? AND status = 'resolved' RETURNING *;

-- name: InsertRequestSymptomHistory :one
INSERT INTO request_symptom_history (id, revision, symptom_id, actor_id, action, from_status, to_status, identified_file_id, note, client_request_id, request_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: ListRequestSymptomHistory :many
SELECT * FROM request_symptom_history WHERE symptom_id = ? ORDER BY id;

-- name: GetRequestSymptomHistoryByClient :one
SELECT * FROM request_symptom_history WHERE actor_id = ? AND client_request_id = ?;

-- name: InsertRecoveryChoice :one
INSERT INTO recovery_choice (id, revision, restore_epoch, actor_id, partition_json, partition_digest, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetLatestRecoveryChoice :one
SELECT * FROM recovery_choice WHERE restore_epoch = ? ORDER BY id DESC LIMIT 1;

-- name: GetHouseholdModuleState :one
SELECT module_key, state, revision, updated_at, updated_by FROM household_module_state WHERE module_key = ?;

-- name: InsertHouseholdModuleState :one
INSERT INTO household_module_state (module_key, state, revision, updated_at, updated_by)
VALUES (?, ?, ?, ?, ?) RETURNING module_key, state, revision, updated_at, updated_by;

-- name: UpdateHouseholdModuleState :one
UPDATE household_module_state SET state = ?, revision = ?, updated_at = ?, updated_by = ?
WHERE module_key = ? AND revision = ? RETURNING module_key, state, revision, updated_at, updated_by;
