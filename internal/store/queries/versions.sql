-- M05 version configuration, policy, destination, needs, keeps, retirement
-- scope purposes and backfill cursor. Every statement is parameterized with
-- explicit columns; lists are keyset-bounded by the caller.

-- name: GetVersionConfig :one
SELECT * FROM library_version_config WHERE library_id = ?;

-- name: InsertVersionConfig :one
INSERT INTO library_version_config (library_id, revision, kind, display_language, numbering_order, numbering_revision, restriction_mode, restrictions_revision, defaults_revision)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: CASVersionConfig :one
UPDATE library_version_config SET revision = revision + 1, kind = ?, display_language = ?,
    numbering_order = ?, numbering_revision = ?, restriction_mode = ?,
    restrictions_revision = ?, defaults_revision = ?
WHERE library_id = ? AND revision = ? RETURNING *;

-- name: GetVersionDefaults :one
SELECT * FROM library_version_default WHERE library_id = ?;

-- name: PutVersionDefaults :one
INSERT INTO library_version_default (library_id, root_id, edition_state, edition_value, episode_existing, episode_future, upgrades_allowed, cutoff_policy_id, cutoff_revision)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (library_id) DO UPDATE SET root_id = excluded.root_id, edition_state = excluded.edition_state,
    edition_value = excluded.edition_value, episode_existing = excluded.episode_existing,
    episode_future = excluded.episode_future, upgrades_allowed = excluded.upgrades_allowed,
    cutoff_policy_id = excluded.cutoff_policy_id, cutoff_revision = excluded.cutoff_revision
RETURNING *;

-- name: ListVersionRoots :many
SELECT * FROM library_version_root WHERE library_id = ? ORDER BY ordinal, root_id;

-- name: PutVersionRoot :one
INSERT INTO library_version_root (library_id, ordinal, root_id) VALUES (?, ?, ?)
ON CONFLICT (library_id, root_id) DO UPDATE SET ordinal = excluded.ordinal RETURNING *;

-- name: DeleteVersionRoots :exec
DELETE FROM library_version_root WHERE library_id = ?;

-- name: ListVersionRecipes :many
SELECT * FROM library_version_recipe WHERE library_id = ? ORDER BY ordinal, recipe;

-- name: PutVersionRecipe :one
INSERT INTO library_version_recipe (library_id, ordinal, recipe) VALUES (?, ?, ?)
ON CONFLICT (library_id, recipe) DO UPDATE SET ordinal = excluded.ordinal RETURNING *;

-- name: DeleteVersionRecipes :exec
DELETE FROM library_version_recipe WHERE library_id = ?;

-- name: GetVersionTemplateDefaults :one
SELECT * FROM library_version_template_default WHERE library_id = ? AND slot_key = ?;

-- name: PutVersionTemplateDefaults :one
INSERT INTO library_version_template_default (library_id, slot_key, revision, profile_name, root_id, edition_state, edition_value, monitored, naming_language, search_language, episode_existing, episode_future, upgrades_allowed, cutoff_policy_id, cutoff_revision)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (library_id, slot_key) DO UPDATE SET revision = excluded.revision, profile_name = excluded.profile_name,
    root_id = excluded.root_id, edition_state = excluded.edition_state, edition_value = excluded.edition_value,
    monitored = excluded.monitored, naming_language = excluded.naming_language, search_language = excluded.search_language,
    episode_existing = excluded.episode_existing, episode_future = excluded.episode_future,
    upgrades_allowed = excluded.upgrades_allowed, cutoff_policy_id = excluded.cutoff_policy_id,
    cutoff_revision = excluded.cutoff_revision
RETURNING *;

-- name: ListVersionRestrictions :many
SELECT * FROM library_version_restriction WHERE library_id = ? ORDER BY source_id;

-- name: DeleteVersionRestrictions :exec
DELETE FROM library_version_restriction WHERE library_id = ?;

-- name: InsertVersionRestriction :one
INSERT INTO library_version_restriction (library_id, source_id) VALUES (?, ?) RETURNING *;

-- name: GetVersionPolicy :one
SELECT * FROM version_policy WHERE slot_id = ?;

-- name: InsertVersionPolicy :one
INSERT INTO version_policy (slot_id, title_id, edition_state, edition_value, wanted_kind, wanted_existing, wanted_future, target_set_id, target_set_revision, upgrades_allowed, cutoff_policy_id, cutoff_revision, finite_search_id, finite_state, reason, ownership_revision, restriction_revision, retirement_revision, coverage_revision, needs_revision, keeps_revision, retired)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: CASVersionPolicy :one
UPDATE version_policy SET edition_state = ?, edition_value = ?
WHERE slot_id = ? AND ownership_revision = ? RETURNING *;

-- name: ListVersionPolicies :many
SELECT * FROM version_policy WHERE slot_id > ? ORDER BY slot_id LIMIT ?;

-- name: GetVersionDestination :one
SELECT * FROM version_destination WHERE slot_id = ?;

-- name: InsertVersionDestination :one
INSERT INTO version_destination (slot_id, revision, root_id, root_revision, title_relative_folder, path_key_digest, reservation_id, state)
VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: CASVersionDestination :one
UPDATE version_destination SET revision = revision + 1, root_id = ?, root_revision = ?,
    title_relative_folder = ?, path_key_digest = ?, reservation_id = ?, state = ?
WHERE slot_id = ? AND revision = ? RETURNING *;

-- name: ListVersionDestinationCollisions :many
SELECT * FROM version_destination
WHERE root_id = ? AND path_key_digest = ? AND slot_id != ? ORDER BY slot_id LIMIT ?;

-- name: ListVersionNeeds :many
SELECT * FROM version_need WHERE slot_id = ? AND state = 'active' ORDER BY id LIMIT ?;

-- name: InsertVersionNeed :one
INSERT INTO version_need (id, revision, slot_id, title_id, target_set_id, target_set_revision, state, quality_policy_id, quality_revision, edition_state, edition_value, source_kind, source_reference, source_revision)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: ListVersionKeeps :many
SELECT * FROM version_exact_keep WHERE state = 'active' ORDER BY id LIMIT ?;

-- name: InsertVersionKeep :one
INSERT INTO version_exact_keep (id, revision, file_id, artifact_identity_digest, state, owner_authority_ref)
VALUES (?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetVersionBackfill :one
SELECT * FROM version_backfill WHERE id = 1;

-- name: PutVersionBackfill :one
INSERT INTO version_backfill (id, revision, phase, last_slot_id, last_library_id, source_epoch, input_digest, processed, rejected, started_at, completed_at)
VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (id) DO UPDATE SET revision = excluded.revision, phase = excluded.phase,
    last_slot_id = excluded.last_slot_id, last_library_id = excluded.last_library_id,
    source_epoch = excluded.source_epoch, input_digest = excluded.input_digest,
    processed = excluded.processed, rejected = excluded.rejected,
    started_at = excluded.started_at, completed_at = excluded.completed_at
RETURNING *;

-- name: InsertVersionBackfillReject :one
INSERT INTO version_backfill_reject (kind, source_id, reason_code, input_digest)
VALUES (?, ?, ?, ?) RETURNING *;

-- name: InsertLibrarySelection :exec
INSERT INTO library_selection (id, revision, mode, state) VALUES (?, ?, ?, ?);

-- name: InsertLibrarySelectionItem :exec
INSERT INTO library_selection_item (selection_id, selection_revision, ordinal, title_id, slot_id, library_id)
VALUES (?, ?, ?, ?, ?, ?);

-- name: InsertLibrarySelectionItemTarget :exec
INSERT INTO library_selection_item_target (selection_id, selection_revision, ordinal, target_id)
VALUES (?, ?, ?, ?);

-- name: InsertVersionAcceptedPolicy :one
INSERT INTO version_accepted_policy (selection_id, selection_revision, ordinal, target_id, slot_id, title_id, policy_revision, ownership_revision, root_revision, evidence_revision, needs_revision, keeps_revision, numbering_revision, mapping_revision, payload_digest, consequence)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetVersionAcceptedPolicy :one
SELECT * FROM version_accepted_policy
WHERE selection_id = ? AND selection_revision = ? AND ordinal = ? AND target_id = ?;

-- name: InsertVersionRetirementPreview :one
INSERT INTO version_retirement_preview (id, revision, selection_id, selection_revision, operation_namespace, operation_id, slot_id, scope_kind, scope_digest, consequence_digest, accepted_work, remaining_wanted, expires_at, sealed)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: SealVersionRetirementPreview :one
UPDATE version_retirement_preview SET sealed = 1 WHERE id = ? AND revision = ? AND sealed = 0 RETURNING *;

-- name: InsertVersionRetirementScope :one
INSERT INTO version_retirement_scope (preview_id, preview_revision, selection_id, selection_revision, ordinal, scope_kind, title_id, slot_id, existing, future, entire_version, series_preview_id, series_preview_revision)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: GetVersionRetirementScope :one
SELECT * FROM version_retirement_scope WHERE preview_id = ? AND preview_revision = ? AND slot_id = ?;

-- name: ListVersionRetirementScopes :many
SELECT * FROM version_retirement_scope
WHERE selection_id = ? AND selection_revision = ? AND ordinal > ? ORDER BY ordinal LIMIT ?;
