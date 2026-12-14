-- name: GetIdentityProvider :one
SELECT * FROM identity_provider WHERE id = ?;

-- name: ListIdentityProviders :many
SELECT * FROM identity_provider ORDER BY id LIMIT ?;

-- name: InsertIdentityProvider :one
INSERT INTO identity_provider (id, revision, enabled, kind, display_name, issuer, client_id, token_auth_style, group_source, group_claim, userinfo_url, group_map_revision, provider_artifact_digest, scopes, signing_algorithms, group_mappings, secret_id, secret_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: CASIdentityProvider :one
UPDATE identity_provider SET revision = ?, enabled = ?, kind = ?, display_name = ?, issuer = ?, client_id = ?, token_auth_style = ?, group_source = ?, group_claim = ?, userinfo_url = ?, group_map_revision = ?, provider_artifact_digest = ?, scopes = ?, signing_algorithms = ?, group_mappings = ?, secret_id = ?, secret_version = ?
WHERE id = ? AND revision = ? RETURNING *;

-- name: GetIdentityBinding :one
SELECT * FROM identity_binding WHERE id = ?;

-- name: FindIdentityBindingBySubject :one
SELECT * FROM identity_binding WHERE issuer = ? COLLATE BINARY AND subject = ? COLLATE BINARY;

-- name: ListIdentityBindings :many
SELECT * FROM identity_binding WHERE user_id = ? ORDER BY id LIMIT ?;

-- name: InsertIdentityBinding :one
INSERT INTO identity_binding (id, revision, user_id, source_kind, provider_id, provider_config_revision, forward_config_id, forward_config_revision, issuer, subject, enabled, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: CASIdentityBinding :one
UPDATE identity_binding SET revision = ?, user_id = ?, source_kind = ?, provider_id = ?, provider_config_revision = ?, forward_config_id = ?, forward_config_revision = ?, issuer = ?, subject = ?, enabled = ?
WHERE id = ? AND revision = ? RETURNING *;

-- name: GetIdentityObservation :one
SELECT * FROM identity_observation WHERE id = ?;

-- name: ListIdentityObservationsByBinding :many
SELECT * FROM identity_observation WHERE binding_id = ? ORDER BY id LIMIT ?;

-- name: InsertIdentityObservation :one
INSERT INTO identity_observation (id, revision, binding_id, binding_revision, source_kind, provider_config_revision, forward_config_id, forward_config_revision, group_map_revision, observed_at, valid_until, groups_digest, mapped_role, state, encrypted_claim_secret_id, encrypted_claim_secret_version)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING *;

-- name: CASIdentityObservation :one
UPDATE identity_observation SET revision = ?, binding_revision = ?, source_kind = ?, provider_config_revision = ?, forward_config_id = ?, forward_config_revision = ?, group_map_revision = ?, observed_at = ?, valid_until = ?, groups_digest = ?, mapped_role = ?, state = ?, encrypted_claim_secret_id = ?, encrypted_claim_secret_version = ?
WHERE id = ? AND revision = ? RETURNING *;

-- name: ListExpiredIdentityObservations :many
SELECT * FROM identity_observation WHERE valid_until <= ? ORDER BY valid_until, id LIMIT ?;

-- name: GetFederatedSession :one
SELECT * FROM federated_session WHERE session_id = ?;

-- name: InsertFederatedSession :one
INSERT INTO federated_session (session_id, binding_id, binding_revision, observation_id, provider_config_revision, provenance_version)
VALUES (?, ?, ?, ?, ?, ?) RETURNING *;

-- name: DeleteFederatedSession :exec
DELETE FROM federated_session WHERE session_id = ?;
