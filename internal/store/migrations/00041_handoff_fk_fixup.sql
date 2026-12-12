-- +goose Up
-- 00039 rebuilt client_config, fileplace_file_operation and
-- fileplace_publication_receipt and restored the renamed parents in a
-- fixed child list, but missed the
-- 00019 download tables and the 00038 outcome attestation. Their stored
-- definitions still reference the dropped *_old tables, so FK-enforced
-- writes fail. Rewrite those spellings in place: no table rebuilds,
-- no row data touched.

PRAGMA writable_schema = ON;
UPDATE sqlite_schema SET sql = replace(sql, 'client_config_old', 'client_config')
WHERE type = 'table' AND name IN (
    'download_item', 'download_observation', 'download_poll', 'download_removal');
UPDATE sqlite_schema SET sql = replace(sql, 'fileplace_publication_receipt_old', 'fileplace_publication_receipt')
WHERE type = 'table' AND name IN (
    'series_member_outcome_attestation', 'download_outcome');
UPDATE sqlite_schema SET sql = replace(sql, 'fileplace_file_operation_old', 'fileplace_file_operation')
WHERE type = 'table' AND name IN (
    'download_outcome');
PRAGMA writable_schema = OFF;
PRAGMA schema_version = 2000000005;

-- +goose Down
-- Forward-only: no down migration.
