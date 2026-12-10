-- Header-only series provider, episode provider and episode air reads. Each
-- query names its header columns explicitly and binds the exact local key and
-- revision; no payload column is selected, so a caller must pass current
-- admission before reading the source body.

-- name: GetSeriesProviderLinkHeader :one
SELECT id, revision, title_id, provider, provider_id, verified_at,
       origin, admission_ref, admission_revision, access_partition_digest,
       configuration_revision, eligibility, eligibility_revision,
       acquired_at, expires_at, retention_due_at
FROM series_provider_link
WHERE title_id = ? AND id = ?;

-- name: GetEpisodeProviderLinkHeader :one
SELECT id, revision, title_id, episode_id, provider, provider_id, verified_at,
       origin, admission_ref, admission_revision, access_partition_digest,
       configuration_revision, eligibility, eligibility_revision,
       acquired_at, expires_at, retention_due_at
FROM episode_provider_link
WHERE title_id = ? AND episode_id = ? AND id = ?;

-- name: GetEpisodeAirHeader :one
SELECT id, title_id, revision, air_precision, air_source_date, air_utc,
       air_source_zone, air_observation_id, air_observation_revision, air_committed_at
FROM episode
WHERE title_id = ? AND id = ?;

-- name: GetSeriesAuthority :one
SELECT title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health
FROM series_authority
WHERE title_id = ?;

-- name: ListSeriesProviderLinkHeaders :many
SELECT id, revision, title_id, provider, provider_id, verified_at,
       origin, admission_ref, admission_revision, access_partition_digest,
       configuration_revision, eligibility, eligibility_revision,
       acquired_at, expires_at, retention_due_at
FROM series_provider_link
WHERE title_id = ? AND eligibility = ?
ORDER BY id
LIMIT ?;

-- name: GetSeriesScopePreview :one
SELECT id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed
FROM scope_operation
WHERE title_id = ? AND slot_id = ? AND id = ? AND revision = ?;

-- name: ListSeriesScopePreviewItems :many
SELECT operation_id, operation_revision, title_id, slot_id, ordinal, episode_id
FROM scope_operation_item
WHERE title_id = ? AND slot_id = ? AND operation_id = ? AND operation_revision = ? AND ordinal > ?
ORDER BY ordinal
LIMIT ?;
