-- Grab selections, selected work, the durable intent and submission, the
-- observed member and its admission, custody, removal and correction. Every
-- write that records an effect is paired with the row the effect was accepted
-- under; no client item or final extracted manifest is a substitute.

-- name: InsertGrabSelection :exec
INSERT INTO grab_selection (search_id, release_id, release_revision, config_revision, expires_at, revision, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (search_id, release_id) DO UPDATE SET
    expires_at = excluded.expires_at,
    revision = grab_selection.revision + 1;

-- name: GetGrabSelection :one
SELECT id, search_id, release_id, release_revision, config_revision, expires_at, revision, created_at
FROM grab_selection WHERE search_id = ? AND release_id = ?;

-- name: InsertSelectedWork :one
INSERT INTO selected_work (
    client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
    protocol, release_key, state, revision, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (client_id, release_id) DO NOTHING
RETURNING id;

-- name: FindSelectedWork :one
SELECT id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
       protocol, release_key, state, revision, created_at, updated_at
FROM selected_work WHERE client_id = ? AND release_id = ?;

-- name: GetSelectedWork :one
SELECT id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
       protocol, release_key, state, revision, created_at, updated_at
FROM selected_work WHERE id = ?;

-- name: UpdateSelectedWorkState :execrows
UPDATE selected_work SET state = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertSelectedMember :exec
INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state)
VALUES (?, ?, ?, ?)
ON CONFLICT (selected_work_id, slot_id) DO NOTHING;

-- name: ListSelectedMembers :many
SELECT selected_work_id, slot_id, ordinal, state
FROM selected_member WHERE selected_work_id = ? ORDER BY ordinal;

-- name: SetSelectedMemberState :execrows
UPDATE selected_member SET state = ?
WHERE selected_work_id = ? AND slot_id = ?;

-- name: InsertGrabIntent :one
INSERT INTO grab_intent (
    selected_work_id, client_id, release_id, release_revision, search_id, query_id,
    artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256,
    state, revision, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetGrabIntentByWork :one
SELECT id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
       artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256,
       state, revision, created_at, updated_at
FROM grab_intent WHERE selected_work_id = ?;

-- name: GetGrabIntent :one
SELECT id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
       artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256,
       state, revision, created_at, updated_at
FROM grab_intent WHERE id = ?;

-- name: UpdateGrabIntentState :execrows
UPDATE grab_intent SET state = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertGrabSubmission :one
INSERT INTO grab_submission (intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetGrabSubmission :one
SELECT id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at
FROM grab_submission WHERE intent_id = ? ORDER BY attempt DESC LIMIT 1;

-- name: UpdateGrabSubmission :execrows
UPDATE grab_submission SET state = ?, item_id = ?, reason = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertGrabObservation :one
INSERT INTO grab_observation (submission_id, ordinal, item_id, name, size_bytes, state, observed_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: ListGrabObservations :many
SELECT id, submission_id, ordinal, item_id, name, size_bytes, state, observed_at
FROM grab_observation WHERE submission_id = ? ORDER BY ordinal;

-- name: UpsertMemberAdmission :exec
INSERT INTO member_admission (
    selected_work_id, slot_id, observation_id, decision, reason, evidence_sha256, admitted_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (selected_work_id, slot_id) DO UPDATE SET
    observation_id = excluded.observation_id,
    decision = excluded.decision,
    reason = excluded.reason,
    evidence_sha256 = excluded.evidence_sha256,
    admitted_at = excluded.admitted_at;

-- name: GetMemberAdmission :one
SELECT selected_work_id, slot_id, observation_id, decision, reason, evidence_sha256, admitted_at
FROM member_admission WHERE selected_work_id = ? AND slot_id = ?;

-- name: UpsertMemberCustody :exec
INSERT INTO member_custody (
    selected_work_id, slot_id, root_key, relative_path, state, revision, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (selected_work_id, slot_id) DO UPDATE SET
    root_key = excluded.root_key,
    relative_path = excluded.relative_path,
    state = excluded.state,
    revision = member_custody.revision + 1,
    updated_at = excluded.updated_at;

-- name: GetMemberCustody :one
SELECT selected_work_id, slot_id, root_key, relative_path, state, revision, updated_at
FROM member_custody WHERE selected_work_id = ? AND slot_id = ?;

-- name: InsertGrabRemoval :one
INSERT INTO grab_removal (
    selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (selected_work_id, slot_id, execution_id) DO NOTHING
RETURNING id;

-- name: GetGrabRemoval :one
SELECT id, selected_work_id, slot_id, execution_id, effect, state, reason, revision, created_at, updated_at
FROM grab_removal WHERE id = ?;

-- name: UpdateGrabRemovalState :execrows
UPDATE grab_removal SET state = ?, reason = ?, revision = revision + 1, updated_at = ?
WHERE id = ? AND revision = ?;

-- name: InsertGrabCorrection :one
INSERT INTO grab_correction (
    namespace, operation_id, execution_id, subject_key, member_denominator,
    payload_sha256, binding_sha256, state, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: GetGrabCorrection :one
SELECT id, namespace, operation_id, execution_id, subject_key, member_denominator,
       payload_sha256, binding_sha256, state, created_at
FROM grab_correction WHERE namespace = ? AND operation_id = ? AND payload_sha256 = ?;

-- name: GetLatestGrabCorrection :one
SELECT id, namespace, operation_id, execution_id, subject_key, member_denominator,
       payload_sha256, binding_sha256, state, created_at
FROM grab_correction WHERE namespace = ? AND operation_id = ?
ORDER BY id DESC LIMIT 1;

-- name: InsertGrabCorrectionMember :exec
INSERT INTO grab_correction_member (correction_id, ordinal, slot_id, outcome, check_evidence)
VALUES (?, ?, ?, ?, ?);

-- name: ListGrabCorrectionMembers :many
SELECT correction_id, ordinal, slot_id, outcome, check_evidence
FROM grab_correction_member WHERE correction_id = ? ORDER BY ordinal;

-- name: GetGrabObservationByID :one
SELECT id, submission_id, ordinal, item_id, name, size_bytes, state, observed_at
FROM grab_observation WHERE id = ?;
