-- Configured indexer sources: their stored policy values, the admitted
-- capability snapshot and the health a Test records. The configuration row is the
-- sole authority for a source operation; a status row never enables a source.

-- name: ListIndexers :many
SELECT id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at
FROM indexer_config ORDER BY id;

-- name: GetIndexer :one
SELECT id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at
FROM indexer_config WHERE id = ?;

-- name: GetIndexerByKey :one
SELECT id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at
FROM indexer_config WHERE key = ?;

-- name: InsertIndexer :one
INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, config_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?)
RETURNING id;

-- name: UpdateIndexer :one
UPDATE indexer_config SET name = ?, kind = ?, base_url = ?, api_path = ?, secret_id = ?, enabled = ?,
    config_revision = config_revision + 1, api_limit = ?, api_window_s = ?, grab_limit = ?, grab_window_s = ?, updated_at = ?
WHERE id = ? AND config_revision = ?
RETURNING id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at;

-- name: SetIndexerEnabled :one
UPDATE indexer_config SET enabled = ?, updated_at = ?
WHERE id = ? AND config_revision = ?
RETURNING id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at;

-- name: DeleteIndexer :exec
DELETE FROM indexer_config WHERE id = ?;

-- name: GetIndexerCapability :one
SELECT source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at
FROM indexer_capability WHERE source_id = ?;

-- name: UpsertIndexerCapability :exec
INSERT INTO indexer_capability (source_id, revision, config_revision, protocol, representation, page_limit, payload, tested_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (source_id) DO UPDATE SET
    revision = excluded.revision,
    config_revision = excluded.config_revision,
    protocol = excluded.protocol,
    representation = excluded.representation,
    page_limit = excluded.page_limit,
    payload = excluded.payload,
    tested_at = excluded.tested_at;

-- name: GetIndexerStatus :one
SELECT source_id, state, reason, config_revision, capability_revision, last_test_at, revision
FROM indexer_status WHERE source_id = ?;

-- name: UpsertIndexerStatus :exec
INSERT INTO indexer_status (source_id, state, reason, config_revision, capability_revision, last_test_at, revision)
VALUES (?, ?, ?, ?, ?, ?, 1)
ON CONFLICT (source_id) DO UPDATE SET
    state = excluded.state,
    reason = excluded.reason,
    config_revision = excluded.config_revision,
    capability_revision = excluded.capability_revision,
    last_test_at = COALESCE(excluded.last_test_at, indexer_status.last_test_at),
    revision = indexer_status.revision + 1;

-- name: InsertIndexerSearch :one
INSERT INTO indexer_search (source_id, mode, state, accepted_at, completed_queries, total_queries, revision)
VALUES (?, ?, 'accepted', ?, 0, ?, 1)
RETURNING id;

-- name: GetIndexerSearch :one
SELECT id, source_id, mode, state, accepted_at, completed_queries, total_queries, physical_reserved, physical_finished, revision
FROM indexer_search WHERE id = ?;

-- name: UpdateIndexerSearch :exec
UPDATE indexer_search SET state = ?, completed_queries = ?, total_queries = ?, physical_reserved = ?, physical_finished = ?, revision = revision + 1
WHERE id = ?;

-- name: GetCampaign :one
SELECT id, source_id, kind, cursor, state, created_at, updated_at, revision
FROM indexer_campaign WHERE source_id = ? AND kind = ?;

-- name: InsertCampaign :one
INSERT INTO indexer_campaign (source_id, kind, cursor, state, created_at, updated_at, revision)
VALUES (?, ?, '', 'idle', ?, ?, 1)
RETURNING id;

-- name: InsertIndexerQuery :one
INSERT INTO indexer_query (search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision)
VALUES (?, ?, ?, ?, 'pending', 0, 0, '', 1)
RETURNING id;

-- name: GetIndexerQuery :one
SELECT id, search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision
FROM indexer_query WHERE id = ?;

-- name: UpdateIndexerQuery :exec
UPDATE indexer_query SET state = ?, physical_used = ?, result_count = ?, reason = ?, revision = revision + 1
WHERE id = ?;

-- name: ListSearchQueries :many
SELECT id, search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision
FROM indexer_query WHERE search_id = ? ORDER BY id;

-- name: InsertPhysicalAttempt :one
INSERT INTO indexer_physical_attempt (query_id, retry_ordinal, state, reserved_at)
VALUES (?, ?, 'reserved', ?)
RETURNING id;

-- name: FinishPhysicalAttempt :exec
UPDATE indexer_physical_attempt SET state = ?, sent_at = ?, finished_at = ?, outcome = ?, response_digest = ?
WHERE id = ?;

-- name: ListPhysicalAttempts :many
SELECT id, query_id, retry_ordinal, state, reserved_at, sent_at, finished_at, outcome, response_digest
FROM indexer_physical_attempt WHERE query_id = ? ORDER BY retry_ordinal;

-- name: GetIndexerSettings :one
SELECT id, rss_limit, revision FROM indexer_settings WHERE id = 1;

-- name: UpdateIndexerSettings :exec
UPDATE indexer_settings SET rss_limit = ?, revision = revision + 1 WHERE id = 1 AND revision = ?;

-- name: GetMovieTitleIDByMetadataID :one
SELECT id FROM title WHERE kind = 'movie' AND metadata_id = ?;
