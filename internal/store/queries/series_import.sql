-- name: InsertSeriesImportMember :exec
INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, 'pending', '', 1, ?, ?);

-- name: GetSeriesImportMember :one
SELECT selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at
FROM series_import_member
WHERE selected_work_id = ? AND slot_id = ?;

-- name: ListSeriesImportMembers :many
SELECT selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at
FROM series_import_member
WHERE selected_work_id = ?
ORDER BY ordinal;

-- name: UpdateSeriesImportMemberState :execrows
UPDATE series_import_member SET state = ?, reason = ?, revision = revision + 1, updated_at = ?
WHERE selected_work_id = ? AND slot_id = ? AND state IN ('pending', 'ambiguous', 'held');

-- name: InsertSeriesMemberTarget :exec
INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: ListSeriesMemberTargets :many
SELECT selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at
FROM series_member_target
WHERE selected_work_id = ? AND slot_id = ?
ORDER BY episode_id, required_part_id;

-- name: InsertSeriesMemberOutcomeAttestation :exec
INSERT INTO series_member_outcome_attestation (outcome_id, selected_work_id, slot_id, title_id, episode_id, required_part_id, publication_receipt_id, evidence_sha256, attested_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?);

-- name: InsertSeriesSkipMember :exec
INSERT INTO series_skip_member (outcome_id, selected_work_id, slot_id, reason, evidence_sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?);

-- name: InsertSeriesSelectionCarry :exec
INSERT INTO series_selection_carry (from_outcome_id, to_work_id, to_slot_id, title_id, episode_id, required_part_id, evidence_sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?);

-- name: GetNamingWaitForTitle :one
SELECT wait_for_title FROM file_naming_config WHERE id = 1;
