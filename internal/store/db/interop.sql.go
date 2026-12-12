// Generated from queries/interop.sql; kept in the same sqlc output
// shape as the neighbouring files (the pinned sqlc cannot parse the older
// migration corpus, so this file is maintained beside its source query).
// source: interop.sql

package db

import (
	"context"
	"database/sql"
)

const insertInteropSnapshot = `-- name: InsertInteropSnapshot :one
INSERT INTO interop_snapshot (revision, instance_id, group_code, profile_id, profile_revision, scope_digest, content_digest, observed_at, completeness, state, row_count, encoded_bytes, origin_operation_id, origin_baseline_digest, origin_side)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropSnapshotParams struct {
	Revision             int64
	InstanceID           string
	GroupCode            string
	ProfileID            sql.NullString
	ProfileRevision      sql.NullInt64
	ScopeDigest          string
	ContentDigest        string
	ObservedAt           int64
	Completeness         string
	State                string
	RowCount             int64
	EncodedBytes         int64
	OriginOperationID    sql.NullInt64
	OriginBaselineDigest sql.NullString
	OriginSide           string
}

func (q *Queries) InsertInteropSnapshot(ctx context.Context, arg InsertInteropSnapshotParams) (InteropSnapshot, error) {
	row := q.db.QueryRowContext(ctx, insertInteropSnapshot, arg.Revision, arg.InstanceID, arg.GroupCode, arg.ProfileID, arg.ProfileRevision, arg.ScopeDigest, arg.ContentDigest, arg.ObservedAt, arg.Completeness, arg.State, arg.RowCount, arg.EncodedBytes, arg.OriginOperationID, arg.OriginBaselineDigest, arg.OriginSide)
	var i InteropSnapshot
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.ProfileID, &i.ProfileRevision, &i.ScopeDigest, &i.ContentDigest, &i.ObservedAt, &i.Completeness, &i.State, &i.RowCount, &i.EncodedBytes, &i.OriginOperationID, &i.OriginBaselineDigest, &i.OriginSide)
	return i, err
}

const getInteropSnapshot = `-- name: GetInteropSnapshot :one
SELECT * FROM interop_snapshot WHERE id = ?
`

func (q *Queries) GetInteropSnapshot(ctx context.Context, iD int64) (InteropSnapshot, error) {
	row := q.db.QueryRowContext(ctx, getInteropSnapshot, iD)
	var i InteropSnapshot
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.ProfileID, &i.ProfileRevision, &i.ScopeDigest, &i.ContentDigest, &i.ObservedAt, &i.Completeness, &i.State, &i.RowCount, &i.EncodedBytes, &i.OriginOperationID, &i.OriginBaselineDigest, &i.OriginSide)
	return i, err
}

const insertInteropSnapshotItem = `-- name: InsertInteropSnapshotItem :exec
INSERT INTO interop_snapshot_item (snapshot_id, ordinal, entity_kind, source_id, identity_digest, typed_observation, observation_digest)
VALUES (?, ?, ?, ?, ?, ?, ?)
`

type InsertInteropSnapshotItemParams struct {
	SnapshotID        int64
	Ordinal           int64
	EntityKind        string
	SourceID          string
	IdentityDigest    string
	TypedObservation  string
	ObservationDigest string
}

func (q *Queries) InsertInteropSnapshotItem(ctx context.Context, arg InsertInteropSnapshotItemParams) error {
	_, err := q.db.ExecContext(ctx, insertInteropSnapshotItem, arg.SnapshotID, arg.Ordinal, arg.EntityKind, arg.SourceID, arg.IdentityDigest, arg.TypedObservation, arg.ObservationDigest)
	return err
}

const listInteropSnapshotItems = `-- name: ListInteropSnapshotItems :many
SELECT * FROM interop_snapshot_item
WHERE snapshot_id = ? AND ordinal > ?
ORDER BY ordinal LIMIT ?
`

type ListInteropSnapshotItemsParams struct {
	SnapshotID int64
	Ordinal    int64
	Limit      int64
}

func (q *Queries) ListInteropSnapshotItems(ctx context.Context, arg ListInteropSnapshotItemsParams) ([]InteropSnapshotItem, error) {
	rows, err := q.db.QueryContext(ctx, listInteropSnapshotItems, arg.SnapshotID, arg.Ordinal, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropSnapshotItem
	for rows.Next() {
		var i InteropSnapshotItem
		if err := rows.Scan(&i.SnapshotID, &i.Ordinal, &i.EntityKind, &i.SourceID, &i.IdentityDigest, &i.TypedObservation, &i.ObservationDigest); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const sealInteropSnapshot = `-- name: SealInteropSnapshot :execrows
UPDATE interop_snapshot
SET state = 'sealed', revision = revision + 1, content_digest = ?, row_count = ?, encoded_bytes = ?
WHERE id = ? AND state = 'staging' AND revision = ?
`

type SealInteropSnapshotParams struct {
	ContentDigest string
	RowCount      int64
	EncodedBytes  int64
	ID            int64
	Revision      int64
}

func (q *Queries) SealInteropSnapshot(ctx context.Context, arg SealInteropSnapshotParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, sealInteropSnapshot, arg.ContentDigest, arg.RowCount, arg.EncodedBytes, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const getActiveInteropSnapshot = `-- name: GetActiveInteropSnapshot :one
SELECT s.* FROM interop_snapshot s
JOIN interop_snapshot_active a ON a.snapshot_id = s.id
WHERE a.instance_id = ? AND a.group_code = ?
`

type GetActiveInteropSnapshotParams struct {
	InstanceID string
	GroupCode  string
}

func (q *Queries) GetActiveInteropSnapshot(ctx context.Context, arg GetActiveInteropSnapshotParams) (InteropSnapshot, error) {
	row := q.db.QueryRowContext(ctx, getActiveInteropSnapshot, arg.InstanceID, arg.GroupCode)
	var i InteropSnapshot
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.ProfileID, &i.ProfileRevision, &i.ScopeDigest, &i.ContentDigest, &i.ObservedAt, &i.Completeness, &i.State, &i.RowCount, &i.EncodedBytes, &i.OriginOperationID, &i.OriginBaselineDigest, &i.OriginSide)
	return i, err
}

const activateInteropSnapshot = `-- name: ActivateInteropSnapshot :exec
INSERT INTO interop_snapshot_active (instance_id, group_code, snapshot_id, snapshot_revision, scope_digest)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (instance_id, group_code) DO UPDATE SET
    snapshot_id = excluded.snapshot_id,
    snapshot_revision = excluded.snapshot_revision,
    scope_digest = excluded.scope_digest
`

type ActivateInteropSnapshotParams struct {
	InstanceID       string
	GroupCode        string
	SnapshotID       int64
	SnapshotRevision int64
	ScopeDigest      string
}

func (q *Queries) ActivateInteropSnapshot(ctx context.Context, arg ActivateInteropSnapshotParams) error {
	_, err := q.db.ExecContext(ctx, activateInteropSnapshot, arg.InstanceID, arg.GroupCode, arg.SnapshotID, arg.SnapshotRevision, arg.ScopeDigest)
	return err
}

const listResumableInteropSnapshots = `-- name: ListResumableInteropSnapshots :many
SELECT * FROM interop_snapshot WHERE state = 'staging' ORDER BY id LIMIT ?
`

func (q *Queries) ListResumableInteropSnapshots(ctx context.Context, limit int64) ([]InteropSnapshot, error) {
	rows, err := q.db.QueryContext(ctx, listResumableInteropSnapshots, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropSnapshot
	for rows.Next() {
		var i InteropSnapshot
		if err := rows.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.ProfileID, &i.ProfileRevision, &i.ScopeDigest, &i.ContentDigest, &i.ObservedAt, &i.Completeness, &i.State, &i.RowCount, &i.EncodedBytes, &i.OriginOperationID, &i.OriginBaselineDigest, &i.OriginSide); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const getInteropEntity = `-- name: GetInteropEntity :one
SELECT * FROM interop_entity WHERE id = ?
`

func (q *Queries) GetInteropEntity(ctx context.Context, iD int64) (InteropEntity, error) {
	row := q.db.QueryRowContext(ctx, getInteropEntity, iD)
	var i InteropEntity
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.IdentityDigest, &i.CanonicalNamespace, &i.CanonicalID, &i.SourceIncarnationDigest, &i.Disposition, &i.ProfileID, &i.ProfileRevision, &i.EvidenceDigest)
	return i, err
}

const findInteropEntityBySource = `-- name: FindInteropEntityBySource :one
SELECT * FROM interop_entity WHERE instance_id = ? AND entity_kind = ? AND source_id = ?
`

type FindInteropEntityBySourceParams struct {
	InstanceID string
	EntityKind string
	SourceID   string
}

func (q *Queries) FindInteropEntityBySource(ctx context.Context, arg FindInteropEntityBySourceParams) (InteropEntity, error) {
	row := q.db.QueryRowContext(ctx, findInteropEntityBySource, arg.InstanceID, arg.EntityKind, arg.SourceID)
	var i InteropEntity
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.IdentityDigest, &i.CanonicalNamespace, &i.CanonicalID, &i.SourceIncarnationDigest, &i.Disposition, &i.ProfileID, &i.ProfileRevision, &i.EvidenceDigest)
	return i, err
}

const insertInteropEntity = `-- name: InsertInteropEntity :one
INSERT INTO interop_entity (revision, instance_id, entity_kind, source_id, identity_digest, canonical_namespace, canonical_id, source_incarnation_digest, disposition, profile_id, profile_revision, evidence_digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropEntityParams struct {
	Revision                int64
	InstanceID              string
	EntityKind              string
	SourceID                string
	IdentityDigest          string
	CanonicalNamespace      sql.NullString
	CanonicalID             sql.NullString
	SourceIncarnationDigest sql.NullString
	Disposition             string
	ProfileID               sql.NullString
	ProfileRevision         sql.NullInt64
	EvidenceDigest          string
}

func (q *Queries) InsertInteropEntity(ctx context.Context, arg InsertInteropEntityParams) (InteropEntity, error) {
	row := q.db.QueryRowContext(ctx, insertInteropEntity, arg.Revision, arg.InstanceID, arg.EntityKind, arg.SourceID, arg.IdentityDigest, arg.CanonicalNamespace, arg.CanonicalID, arg.SourceIncarnationDigest, arg.Disposition, arg.ProfileID, arg.ProfileRevision, arg.EvidenceDigest)
	var i InteropEntity
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.IdentityDigest, &i.CanonicalNamespace, &i.CanonicalID, &i.SourceIncarnationDigest, &i.Disposition, &i.ProfileID, &i.ProfileRevision, &i.EvidenceDigest)
	return i, err
}

const casInteropEntity = `-- name: CASInteropEntity :execrows
UPDATE interop_entity
SET revision = revision + 1, canonical_namespace = ?, canonical_id = ?,
    source_incarnation_digest = ?, disposition = ?
WHERE id = ? AND revision = ?
`

type CASInteropEntityParams struct {
	CanonicalNamespace      sql.NullString
	CanonicalID             sql.NullString
	SourceIncarnationDigest sql.NullString
	Disposition             string
	ID                      int64
	Revision                int64
}

func (q *Queries) CASInteropEntity(ctx context.Context, arg CASInteropEntityParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropEntity, arg.CanonicalNamespace, arg.CanonicalID, arg.SourceIncarnationDigest, arg.Disposition, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listInteropEntitiesByCanonical = `-- name: ListInteropEntitiesByCanonical :many
SELECT * FROM interop_entity
WHERE canonical_namespace = ? AND canonical_id = ? AND id > ?
ORDER BY id LIMIT ?
`

type ListInteropEntitiesByCanonicalParams struct {
	CanonicalNamespace sql.NullString
	CanonicalID        sql.NullString
	ID                 int64
	Limit              int64
}

func (q *Queries) ListInteropEntitiesByCanonical(ctx context.Context, arg ListInteropEntitiesByCanonicalParams) ([]InteropEntity, error) {
	rows, err := q.db.QueryContext(ctx, listInteropEntitiesByCanonical, arg.CanonicalNamespace, arg.CanonicalID, arg.ID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropEntity
	for rows.Next() {
		var i InteropEntity
		if err := rows.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.IdentityDigest, &i.CanonicalNamespace, &i.CanonicalID, &i.SourceIncarnationDigest, &i.Disposition, &i.ProfileID, &i.ProfileRevision, &i.EvidenceDigest); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const insertInteropPreview = `-- name: InsertInteropPreview :one
INSERT INTO interop_preview (revision, subject_digest, kind, instance_id, snapshot_id, selection_id, selection_revision, selection_digest, source_digest, target_fence_id, target_fence_revision, target_fence_digest, config_revision, report_digest, expires_at, state)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropPreviewParams struct {
	Revision            int64
	SubjectDigest       string
	Kind                string
	InstanceID          string
	SnapshotID          sql.NullInt64
	SelectionID         sql.NullInt64
	SelectionRevision   sql.NullInt64
	SelectionDigest     sql.NullString
	SourceDigest        string
	TargetFenceID       string
	TargetFenceRevision int64
	TargetFenceDigest   string
	ConfigRevision      int64
	ReportDigest        string
	ExpiresAt           int64
	State               string
}

func (q *Queries) InsertInteropPreview(ctx context.Context, arg InsertInteropPreviewParams) (InteropPreview, error) {
	row := q.db.QueryRowContext(ctx, insertInteropPreview, arg.Revision, arg.SubjectDigest, arg.Kind, arg.InstanceID, arg.SnapshotID, arg.SelectionID, arg.SelectionRevision, arg.SelectionDigest, arg.SourceDigest, arg.TargetFenceID, arg.TargetFenceRevision, arg.TargetFenceDigest, arg.ConfigRevision, arg.ReportDigest, arg.ExpiresAt, arg.State)
	var i InteropPreview
	err := row.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.InstanceID, &i.SnapshotID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.SourceDigest, &i.TargetFenceID, &i.TargetFenceRevision, &i.TargetFenceDigest, &i.ConfigRevision, &i.ReportDigest, &i.ExpiresAt, &i.State)
	return i, err
}

const getInteropPreview = `-- name: GetInteropPreview :one
SELECT * FROM interop_preview WHERE id = ?
`

func (q *Queries) GetInteropPreview(ctx context.Context, iD int64) (InteropPreview, error) {
	row := q.db.QueryRowContext(ctx, getInteropPreview, iD)
	var i InteropPreview
	err := row.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.InstanceID, &i.SnapshotID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.SourceDigest, &i.TargetFenceID, &i.TargetFenceRevision, &i.TargetFenceDigest, &i.ConfigRevision, &i.ReportDigest, &i.ExpiresAt, &i.State)
	return i, err
}

const sealInteropPreview = `-- name: SealInteropPreview :execrows
UPDATE interop_preview SET state = 'sealed', revision = revision + 1
WHERE id = ? AND state = 'draft' AND revision = ?
`

type SealInteropPreviewParams struct {
	ID       int64
	Revision int64
}

func (q *Queries) SealInteropPreview(ctx context.Context, arg SealInteropPreviewParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, sealInteropPreview, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const acceptInteropPreview = `-- name: AcceptInteropPreview :execrows
UPDATE interop_preview SET state = 'accepted', revision = revision + 1
WHERE id = ? AND state = 'sealed' AND revision = ?
`

type AcceptInteropPreviewParams struct {
	ID       int64
	Revision int64
}

func (q *Queries) AcceptInteropPreview(ctx context.Context, arg AcceptInteropPreviewParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, acceptInteropPreview, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listExpiredUnacceptedInteropPreviews = `-- name: ListExpiredUnacceptedInteropPreviews :many
SELECT * FROM interop_preview
WHERE state IN ('draft', 'sealed') AND expires_at <= ?
ORDER BY id LIMIT ?
`

type ListExpiredUnacceptedInteropPreviewsParams struct {
	ExpiresAt int64
	Limit     int64
}

func (q *Queries) ListExpiredUnacceptedInteropPreviews(ctx context.Context, arg ListExpiredUnacceptedInteropPreviewsParams) ([]InteropPreview, error) {
	rows, err := q.db.QueryContext(ctx, listExpiredUnacceptedInteropPreviews, arg.ExpiresAt, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropPreview
	for rows.Next() {
		var i InteropPreview
		if err := rows.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.InstanceID, &i.SnapshotID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.SourceDigest, &i.TargetFenceID, &i.TargetFenceRevision, &i.TargetFenceDigest, &i.ConfigRevision, &i.ReportDigest, &i.ExpiresAt, &i.State); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const deleteUnacceptedInteropPreview = `-- name: DeleteUnacceptedInteropPreview :execrows
DELETE FROM interop_preview WHERE id = ? AND state IN ('draft', 'sealed', 'expired')
`

func (q *Queries) DeleteUnacceptedInteropPreview(ctx context.Context, iD int64) (int64, error) {
	result, err := q.db.ExecContext(ctx, deleteUnacceptedInteropPreview, iD)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const findInteropOperationRequest = `-- name: FindInteropOperationRequest :one
SELECT * FROM interop_operation
WHERE subject_digest = ? AND kind = ? AND resource_namespace = ? AND resource_id = ? AND request_id = ?
`

type FindInteropOperationRequestParams struct {
	SubjectDigest     string
	Kind              string
	ResourceNamespace string
	ResourceID        string
	RequestID         string
}

func (q *Queries) FindInteropOperationRequest(ctx context.Context, arg FindInteropOperationRequestParams) (InteropOperation, error) {
	row := q.db.QueryRowContext(ctx, findInteropOperationRequest, arg.SubjectDigest, arg.Kind, arg.ResourceNamespace, arg.ResourceID, arg.RequestID)
	var i InteropOperation
	err := row.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.RequestID, &i.PayloadDigest, &i.ResourceNamespace, &i.ResourceID, &i.ExecutionID, &i.PreviewID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.InstanceID, &i.Direction, &i.FromOwner, &i.ToOwner, &i.State, &i.Checkpoint, &i.Applied, &i.Total, &i.Reason, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

const insertInteropOperation = `-- name: InsertInteropOperation :one
INSERT INTO interop_operation (revision, subject_digest, kind, request_id, payload_digest, resource_namespace, resource_id, execution_id, preview_id, selection_id, selection_revision, selection_digest, instance_id, direction, from_owner, to_owner, state, checkpoint, applied, total, reason, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropOperationParams struct {
	Revision          int64
	SubjectDigest     string
	Kind              string
	RequestID         string
	PayloadDigest     string
	ResourceNamespace string
	ResourceID        string
	ExecutionID       sql.NullInt64
	PreviewID         sql.NullInt64
	SelectionID       sql.NullInt64
	SelectionRevision sql.NullInt64
	SelectionDigest   sql.NullString
	InstanceID        sql.NullString
	Direction         sql.NullString
	FromOwner         sql.NullString
	ToOwner           sql.NullString
	State             string
	Checkpoint        sql.NullString
	Applied           int64
	Total             int64
	Reason            sql.NullString
	CreatedAt         int64
	UpdatedAt         int64
}

func (q *Queries) InsertInteropOperation(ctx context.Context, arg InsertInteropOperationParams) (InteropOperation, error) {
	row := q.db.QueryRowContext(ctx, insertInteropOperation, arg.Revision, arg.SubjectDigest, arg.Kind, arg.RequestID, arg.PayloadDigest, arg.ResourceNamespace, arg.ResourceID, arg.ExecutionID, arg.PreviewID, arg.SelectionID, arg.SelectionRevision, arg.SelectionDigest, arg.InstanceID, arg.Direction, arg.FromOwner, arg.ToOwner, arg.State, arg.Checkpoint, arg.Applied, arg.Total, arg.Reason, arg.CreatedAt, arg.UpdatedAt)
	var i InteropOperation
	err := row.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.RequestID, &i.PayloadDigest, &i.ResourceNamespace, &i.ResourceID, &i.ExecutionID, &i.PreviewID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.InstanceID, &i.Direction, &i.FromOwner, &i.ToOwner, &i.State, &i.Checkpoint, &i.Applied, &i.Total, &i.Reason, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

const getInteropOperation = `-- name: GetInteropOperation :one
SELECT * FROM interop_operation WHERE id = ?
`

func (q *Queries) GetInteropOperation(ctx context.Context, iD int64) (InteropOperation, error) {
	row := q.db.QueryRowContext(ctx, getInteropOperation, iD)
	var i InteropOperation
	err := row.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.RequestID, &i.PayloadDigest, &i.ResourceNamespace, &i.ResourceID, &i.ExecutionID, &i.PreviewID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.InstanceID, &i.Direction, &i.FromOwner, &i.ToOwner, &i.State, &i.Checkpoint, &i.Applied, &i.Total, &i.Reason, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

const casInteropOperation = `-- name: CASInteropOperation :execrows
UPDATE interop_operation
SET revision = revision + 1, state = ?, checkpoint = ?, applied = ?, reason = ?, updated_at = ?
WHERE id = ? AND revision = ?
`

type CASInteropOperationParams struct {
	State      string
	Checkpoint sql.NullString
	Applied    int64
	Reason     sql.NullString
	UpdatedAt  int64
	ID         int64
	Revision   int64
}

func (q *Queries) CASInteropOperation(ctx context.Context, arg CASInteropOperationParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropOperation, arg.State, arg.Checkpoint, arg.Applied, arg.Reason, arg.UpdatedAt, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const insertInteropOperationItem = `-- name: InsertInteropOperationItem :exec
INSERT INTO interop_operation_item (operation_id, ordinal, canonical_item_namespace, canonical_item_id, selected_membership_digest, expected_fence_id, expected_fence_revision, expected_fence_digest, outcome, owner_ref, revision, reason, sync_field_baseline_id, sync_field_id, sync_direction, audit_sequence, audit_state, last_audit_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`

type InsertInteropOperationItemParams struct {
	OperationID              int64
	Ordinal                  int64
	CanonicalItemNamespace   string
	CanonicalItemID          string
	SelectedMembershipDigest string
	ExpectedFenceID          string
	ExpectedFenceRevision    int64
	ExpectedFenceDigest      string
	Outcome                  string
	OwnerRef                 sql.NullString
	Revision                 int64
	Reason                   sql.NullString
	SyncFieldBaselineID      sql.NullInt64
	SyncFieldID              sql.NullString
	SyncDirection            sql.NullString
	AuditSequence            int64
	AuditState               sql.NullString
	LastAuditID              sql.NullInt64
}

func (q *Queries) InsertInteropOperationItem(ctx context.Context, arg InsertInteropOperationItemParams) error {
	_, err := q.db.ExecContext(ctx, insertInteropOperationItem, arg.OperationID, arg.Ordinal, arg.CanonicalItemNamespace, arg.CanonicalItemID, arg.SelectedMembershipDigest, arg.ExpectedFenceID, arg.ExpectedFenceRevision, arg.ExpectedFenceDigest, arg.Outcome, arg.OwnerRef, arg.Revision, arg.Reason, arg.SyncFieldBaselineID, arg.SyncFieldID, arg.SyncDirection, arg.AuditSequence, arg.AuditState, arg.LastAuditID)
	return err
}

const listInteropOperationItems = `-- name: ListInteropOperationItems :many
SELECT * FROM interop_operation_item
WHERE operation_id = ? AND ordinal > ?
ORDER BY ordinal LIMIT ?
`

type ListInteropOperationItemsParams struct {
	OperationID int64
	Ordinal     int64
	Limit       int64
}

func (q *Queries) ListInteropOperationItems(ctx context.Context, arg ListInteropOperationItemsParams) ([]InteropOperationItem, error) {
	rows, err := q.db.QueryContext(ctx, listInteropOperationItems, arg.OperationID, arg.Ordinal, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropOperationItem
	for rows.Next() {
		var i InteropOperationItem
		if err := rows.Scan(&i.OperationID, &i.Ordinal, &i.CanonicalItemNamespace, &i.CanonicalItemID, &i.SelectedMembershipDigest, &i.ExpectedFenceID, &i.ExpectedFenceRevision, &i.ExpectedFenceDigest, &i.Outcome, &i.OwnerRef, &i.Revision, &i.Reason, &i.SyncFieldBaselineID, &i.SyncFieldID, &i.SyncDirection, &i.AuditSequence, &i.AuditState, &i.LastAuditID); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const casInteropOperationItem = `-- name: CASInteropOperationItem :execrows
UPDATE interop_operation_item
SET revision = revision + 1, outcome = ?, owner_ref = ?, reason = ?
WHERE operation_id = ? AND ordinal = ? AND revision = ?
`

type CASInteropOperationItemParams struct {
	Outcome     string
	OwnerRef    sql.NullString
	Reason      sql.NullString
	OperationID int64
	Ordinal     int64
	Revision    int64
}

func (q *Queries) CASInteropOperationItem(ctx context.Context, arg CASInteropOperationItemParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropOperationItem, arg.Outcome, arg.OwnerRef, arg.Reason, arg.OperationID, arg.Ordinal, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listUnresolvedInteropOperations = `-- name: ListUnresolvedInteropOperations :many
SELECT * FROM interop_operation
WHERE state NOT IN ('complete', 'activated', 'failed')
ORDER BY id LIMIT ?
`

func (q *Queries) ListUnresolvedInteropOperations(ctx context.Context, limit int64) ([]InteropOperation, error) {
	rows, err := q.db.QueryContext(ctx, listUnresolvedInteropOperations, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropOperation
	for rows.Next() {
		var i InteropOperation
		if err := rows.Scan(&i.ID, &i.Revision, &i.SubjectDigest, &i.Kind, &i.RequestID, &i.PayloadDigest, &i.ResourceNamespace, &i.ResourceID, &i.ExecutionID, &i.PreviewID, &i.SelectionID, &i.SelectionRevision, &i.SelectionDigest, &i.InstanceID, &i.Direction, &i.FromOwner, &i.ToOwner, &i.State, &i.Checkpoint, &i.Applied, &i.Total, &i.Reason, &i.CreatedAt, &i.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const getInteropRequestTombstone = `-- name: GetInteropRequestTombstone :one
SELECT * FROM interop_request_tombstone
WHERE subject_digest = ? AND kind = ? AND resource_namespace = ? AND resource_id = ? AND request_id = ?
`

type GetInteropRequestTombstoneParams struct {
	SubjectDigest     string
	Kind              string
	ResourceNamespace string
	ResourceID        string
	RequestID         string
}

func (q *Queries) GetInteropRequestTombstone(ctx context.Context, arg GetInteropRequestTombstoneParams) (InteropRequestTombstone, error) {
	row := q.db.QueryRowContext(ctx, getInteropRequestTombstone, arg.SubjectDigest, arg.Kind, arg.ResourceNamespace, arg.ResourceID, arg.RequestID)
	var i InteropRequestTombstone
	err := row.Scan(&i.SubjectDigest, &i.Kind, &i.ResourceNamespace, &i.ResourceID, &i.RequestID, &i.PayloadDigest, &i.TerminalOperationID, &i.TerminalResultDigest)
	return i, err
}

const insertInteropRequestTombstone = `-- name: InsertInteropRequestTombstone :exec
INSERT INTO interop_request_tombstone (subject_digest, kind, resource_namespace, resource_id, request_id, payload_digest, terminal_operation_id, terminal_result_digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`

type InsertInteropRequestTombstoneParams struct {
	SubjectDigest        string
	Kind                 string
	ResourceNamespace    string
	ResourceID           string
	RequestID            string
	PayloadDigest        string
	TerminalOperationID  int64
	TerminalResultDigest string
}

func (q *Queries) InsertInteropRequestTombstone(ctx context.Context, arg InsertInteropRequestTombstoneParams) error {
	_, err := q.db.ExecContext(ctx, insertInteropRequestTombstone, arg.SubjectDigest, arg.Kind, arg.ResourceNamespace, arg.ResourceID, arg.RequestID, arg.PayloadDigest, arg.TerminalOperationID, arg.TerminalResultDigest)
	return err
}

const reserveInteropSend = `-- name: ReserveInteropSend :one
INSERT INTO interop_send (operation_id, item_ordinal, effect_ordinal, effect_kind, target_instance_id, target_source_id, request_digest, correlation_digest, authority_id, baseline_digest, state, reserved_at, sent_at, observed_at, result_digest, reason)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type ReserveInteropSendParams struct {
	OperationID       int64
	ItemOrdinal       int64
	EffectOrdinal     int64
	EffectKind        string
	TargetInstanceID  string
	TargetSourceID    sql.NullString
	RequestDigest     string
	CorrelationDigest string
	AuthorityID       string
	BaselineDigest    sql.NullString
	State             string
	ReservedAt        int64
	SentAt            sql.NullInt64
	ObservedAt        sql.NullInt64
	ResultDigest      sql.NullString
	Reason            sql.NullString
}

func (q *Queries) ReserveInteropSend(ctx context.Context, arg ReserveInteropSendParams) (InteropSend, error) {
	row := q.db.QueryRowContext(ctx, reserveInteropSend, arg.OperationID, arg.ItemOrdinal, arg.EffectOrdinal, arg.EffectKind, arg.TargetInstanceID, arg.TargetSourceID, arg.RequestDigest, arg.CorrelationDigest, arg.AuthorityID, arg.BaselineDigest, arg.State, arg.ReservedAt, arg.SentAt, arg.ObservedAt, arg.ResultDigest, arg.Reason)
	var i InteropSend
	err := row.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.EffectOrdinal, &i.EffectKind, &i.TargetInstanceID, &i.TargetSourceID, &i.RequestDigest, &i.CorrelationDigest, &i.AuthorityID, &i.BaselineDigest, &i.State, &i.ReservedAt, &i.SentAt, &i.ObservedAt, &i.ResultDigest, &i.Reason)
	return i, err
}

const getInteropSend = `-- name: GetInteropSend :one
SELECT * FROM interop_send WHERE id = ?
`

func (q *Queries) GetInteropSend(ctx context.Context, iD int64) (InteropSend, error) {
	row := q.db.QueryRowContext(ctx, getInteropSend, iD)
	var i InteropSend
	err := row.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.EffectOrdinal, &i.EffectKind, &i.TargetInstanceID, &i.TargetSourceID, &i.RequestDigest, &i.CorrelationDigest, &i.AuthorityID, &i.BaselineDigest, &i.State, &i.ReservedAt, &i.SentAt, &i.ObservedAt, &i.ResultDigest, &i.Reason)
	return i, err
}

const findInteropSendCorrelation = `-- name: FindInteropSendCorrelation :one
SELECT * FROM interop_send WHERE target_instance_id = ? AND correlation_digest = ?
`

type FindInteropSendCorrelationParams struct {
	TargetInstanceID  string
	CorrelationDigest string
}

func (q *Queries) FindInteropSendCorrelation(ctx context.Context, arg FindInteropSendCorrelationParams) (InteropSend, error) {
	row := q.db.QueryRowContext(ctx, findInteropSendCorrelation, arg.TargetInstanceID, arg.CorrelationDigest)
	var i InteropSend
	err := row.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.EffectOrdinal, &i.EffectKind, &i.TargetInstanceID, &i.TargetSourceID, &i.RequestDigest, &i.CorrelationDigest, &i.AuthorityID, &i.BaselineDigest, &i.State, &i.ReservedAt, &i.SentAt, &i.ObservedAt, &i.ResultDigest, &i.Reason)
	return i, err
}

const casInteropSend = `-- name: CASInteropSend :execrows
UPDATE interop_send
SET state = ?, sent_at = ?, observed_at = ?, result_digest = ?, reason = ?
WHERE id = ? AND state = ?
`

type CASInteropSendParams struct {
	State        string
	SentAt       sql.NullInt64
	ObservedAt   sql.NullInt64
	ResultDigest sql.NullString
	Reason       sql.NullString
	ID           int64
	State2       string
}

func (q *Queries) CASInteropSend(ctx context.Context, arg CASInteropSendParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropSend, arg.State, arg.SentAt, arg.ObservedAt, arg.ResultDigest, arg.Reason, arg.ID, arg.State2)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listUnresolvedInteropSends = `-- name: ListUnresolvedInteropSends :many
SELECT * FROM interop_send WHERE state IN ('reserved', 'sent', 'unknown') ORDER BY id LIMIT ?
`

func (q *Queries) ListUnresolvedInteropSends(ctx context.Context, limit int64) ([]InteropSend, error) {
	rows, err := q.db.QueryContext(ctx, listUnresolvedInteropSends, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropSend
	for rows.Next() {
		var i InteropSend
		if err := rows.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.EffectOrdinal, &i.EffectKind, &i.TargetInstanceID, &i.TargetSourceID, &i.RequestDigest, &i.CorrelationDigest, &i.AuthorityID, &i.BaselineDigest, &i.State, &i.ReservedAt, &i.SentAt, &i.ObservedAt, &i.ResultDigest, &i.Reason); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const getInteropFieldBaseline = `-- name: GetInteropFieldBaseline :one
SELECT * FROM interop_field_baseline WHERE id = ?
`

func (q *Queries) GetInteropFieldBaseline(ctx context.Context, iD int64) (InteropFieldBaseline, error) {
	row := q.db.QueryRowContext(ctx, getInteropFieldBaseline, iD)
	var i InteropFieldBaseline
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.EntityID, &i.FieldID, &i.AcceptedBaselineDigest, &i.BaselineValue, &i.LocalRevision, &i.RemoteDigest, &i.State, &i.ManagedScopeID, &i.AcceptedByOperationID)
	return i, err
}

const listInteropFieldBaselines = `-- name: ListInteropFieldBaselines :many
SELECT * FROM interop_field_baseline
WHERE instance_id = ? AND group_code = ? AND id > ?
ORDER BY id LIMIT ?
`

type ListInteropFieldBaselinesParams struct {
	InstanceID string
	GroupCode  string
	ID         int64
	Limit      int64
}

func (q *Queries) ListInteropFieldBaselines(ctx context.Context, arg ListInteropFieldBaselinesParams) ([]InteropFieldBaseline, error) {
	rows, err := q.db.QueryContext(ctx, listInteropFieldBaselines, arg.InstanceID, arg.GroupCode, arg.ID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropFieldBaseline
	for rows.Next() {
		var i InteropFieldBaseline
		if err := rows.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.EntityID, &i.FieldID, &i.AcceptedBaselineDigest, &i.BaselineValue, &i.LocalRevision, &i.RemoteDigest, &i.State, &i.ManagedScopeID, &i.AcceptedByOperationID); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const insertInteropFieldBaseline = `-- name: InsertInteropFieldBaseline :one
INSERT INTO interop_field_baseline (revision, instance_id, group_code, entity_id, field_id, accepted_baseline_digest, baseline_value, local_revision, remote_digest, state, managed_scope_id, accepted_by_operation_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropFieldBaselineParams struct {
	Revision               int64
	InstanceID             string
	GroupCode              string
	EntityID               int64
	FieldID                string
	AcceptedBaselineDigest string
	BaselineValue          sql.NullString
	LocalRevision          int64
	RemoteDigest           sql.NullString
	State                  string
	ManagedScopeID         sql.NullInt64
	AcceptedByOperationID  int64
}

func (q *Queries) InsertInteropFieldBaseline(ctx context.Context, arg InsertInteropFieldBaselineParams) (InteropFieldBaseline, error) {
	row := q.db.QueryRowContext(ctx, insertInteropFieldBaseline, arg.Revision, arg.InstanceID, arg.GroupCode, arg.EntityID, arg.FieldID, arg.AcceptedBaselineDigest, arg.BaselineValue, arg.LocalRevision, arg.RemoteDigest, arg.State, arg.ManagedScopeID, arg.AcceptedByOperationID)
	var i InteropFieldBaseline
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.EntityID, &i.FieldID, &i.AcceptedBaselineDigest, &i.BaselineValue, &i.LocalRevision, &i.RemoteDigest, &i.State, &i.ManagedScopeID, &i.AcceptedByOperationID)
	return i, err
}

const casInteropFieldBaseline = `-- name: CASInteropFieldBaseline :execrows
UPDATE interop_field_baseline
SET revision = revision + 1, state = ?, baseline_value = ?, local_revision = ?, remote_digest = ?
WHERE id = ? AND revision = ?
`

type CASInteropFieldBaselineParams struct {
	State         string
	BaselineValue sql.NullString
	LocalRevision int64
	RemoteDigest  sql.NullString
	ID            int64
	Revision      int64
}

func (q *Queries) CASInteropFieldBaseline(ctx context.Context, arg CASInteropFieldBaselineParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropFieldBaseline, arg.State, arg.BaselineValue, arg.LocalRevision, arg.RemoteDigest, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const getInteropAuditEvent = `-- name: GetInteropAuditEvent :one
SELECT * FROM interop_write_audit
WHERE operation_id = ? AND item_ordinal = ? AND transition_sequence = ?
`

type GetInteropAuditEventParams struct {
	OperationID        int64
	ItemOrdinal        int64
	TransitionSequence int64
}

func (q *Queries) GetInteropAuditEvent(ctx context.Context, arg GetInteropAuditEventParams) (InteropWriteAudit, error) {
	row := q.db.QueryRowContext(ctx, getInteropAuditEvent, arg.OperationID, arg.ItemOrdinal, arg.TransitionSequence)
	var i InteropWriteAudit
	err := row.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.TransitionSequence, &i.PreviousSequence, &i.PreviousAuditID, &i.SendID, &i.FieldBaselineID, &i.FieldID, &i.Direction, &i.BeforeDigest, &i.DesiredDigest, &i.ObservedAfterDigest, &i.State, &i.Reason, &i.At, &i.EventDigest)
	return i, err
}

const getInteropItemAuditHead = `-- name: GetInteropItemAuditHead :one
SELECT i.revision, i.sync_field_baseline_id, i.sync_field_id, i.sync_direction,
       i.audit_sequence, i.audit_state, i.last_audit_id
FROM interop_operation_item i
WHERE i.operation_id = ? AND i.ordinal = ?
`

type GetInteropItemAuditHeadRow struct {
	IRevision            int64
	ISyncFieldBaselineID sql.NullInt64
	ISyncFieldID         sql.NullString
	ISyncDirection       sql.NullString
	IAuditSequence       int64
	IAuditState          sql.NullString
	ILastAuditID         sql.NullInt64
}

type GetInteropItemAuditHeadParams struct {
	OperationID int64
	Ordinal     int64
}

func (q *Queries) GetInteropItemAuditHead(ctx context.Context, arg GetInteropItemAuditHeadParams) (GetInteropItemAuditHeadRow, error) {
	row := q.db.QueryRowContext(ctx, getInteropItemAuditHead, arg.OperationID, arg.Ordinal)
	var i GetInteropItemAuditHeadRow
	err := row.Scan(&i.IRevision, &i.ISyncFieldBaselineID, &i.ISyncFieldID, &i.ISyncDirection, &i.IAuditSequence, &i.IAuditState, &i.ILastAuditID)
	return i, err
}

const listInteropItemAuditEvents = `-- name: ListInteropItemAuditEvents :many
SELECT * FROM interop_write_audit
WHERE operation_id = ? AND item_ordinal = ? AND transition_sequence > ?
ORDER BY transition_sequence LIMIT ?
`

type ListInteropItemAuditEventsParams struct {
	OperationID        int64
	ItemOrdinal        int64
	TransitionSequence int64
	Limit              int64
}

func (q *Queries) ListInteropItemAuditEvents(ctx context.Context, arg ListInteropItemAuditEventsParams) ([]InteropWriteAudit, error) {
	rows, err := q.db.QueryContext(ctx, listInteropItemAuditEvents, arg.OperationID, arg.ItemOrdinal, arg.TransitionSequence, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropWriteAudit
	for rows.Next() {
		var i InteropWriteAudit
		if err := rows.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.TransitionSequence, &i.PreviousSequence, &i.PreviousAuditID, &i.SendID, &i.FieldBaselineID, &i.FieldID, &i.Direction, &i.BeforeDigest, &i.DesiredDigest, &i.ObservedAfterDigest, &i.State, &i.Reason, &i.At, &i.EventDigest); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const insertInteropWriteAudit = `-- name: InsertInteropWriteAudit :one
INSERT INTO interop_write_audit (operation_id, item_ordinal, transition_sequence, previous_sequence, previous_audit_id, send_id, field_baseline_id, field_id, direction, before_digest, desired_digest, observed_after_digest, state, reason, at, event_digest)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropWriteAuditParams struct {
	OperationID         int64
	ItemOrdinal         int64
	TransitionSequence  int64
	PreviousSequence    sql.NullInt64
	PreviousAuditID     sql.NullInt64
	SendID              sql.NullInt64
	FieldBaselineID     int64
	FieldID             string
	Direction           string
	BeforeDigest        string
	DesiredDigest       string
	ObservedAfterDigest sql.NullString
	State               string
	Reason              sql.NullString
	At                  int64
	EventDigest         string
}

func (q *Queries) InsertInteropWriteAudit(ctx context.Context, arg InsertInteropWriteAuditParams) (InteropWriteAudit, error) {
	row := q.db.QueryRowContext(ctx, insertInteropWriteAudit, arg.OperationID, arg.ItemOrdinal, arg.TransitionSequence, arg.PreviousSequence, arg.PreviousAuditID, arg.SendID, arg.FieldBaselineID, arg.FieldID, arg.Direction, arg.BeforeDigest, arg.DesiredDigest, arg.ObservedAfterDigest, arg.State, arg.Reason, arg.At, arg.EventDigest)
	var i InteropWriteAudit
	err := row.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.TransitionSequence, &i.PreviousSequence, &i.PreviousAuditID, &i.SendID, &i.FieldBaselineID, &i.FieldID, &i.Direction, &i.BeforeDigest, &i.DesiredDigest, &i.ObservedAfterDigest, &i.State, &i.Reason, &i.At, &i.EventDigest)
	return i, err
}

const casInteropItemAuditHead = `-- name: CASInteropItemAuditHead :execrows
UPDATE interop_operation_item
SET revision = revision + 1, audit_sequence = ?, audit_state = ?, last_audit_id = ?
WHERE operation_id = ? AND ordinal = ? AND revision = ? AND audit_sequence = ?
`

type CASInteropItemAuditHeadParams struct {
	AuditSequence  int64
	AuditState     sql.NullString
	LastAuditID    sql.NullInt64
	OperationID    int64
	Ordinal        int64
	Revision       int64
	AuditSequence2 int64
}

func (q *Queries) CASInteropItemAuditHead(ctx context.Context, arg CASInteropItemAuditHeadParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropItemAuditHead, arg.AuditSequence, arg.AuditState, arg.LastAuditID, arg.OperationID, arg.Ordinal, arg.Revision, arg.AuditSequence2)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listInteropWriteAudit = `-- name: ListInteropWriteAudit :many
SELECT * FROM interop_write_audit WHERE id > ? ORDER BY id LIMIT ?
`

type ListInteropWriteAuditParams struct {
	ID    int64
	Limit int64
}

func (q *Queries) ListInteropWriteAudit(ctx context.Context, arg ListInteropWriteAuditParams) ([]InteropWriteAudit, error) {
	rows, err := q.db.QueryContext(ctx, listInteropWriteAudit, arg.ID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropWriteAudit
	for rows.Next() {
		var i InteropWriteAudit
		if err := rows.Scan(&i.ID, &i.OperationID, &i.ItemOrdinal, &i.TransitionSequence, &i.PreviousSequence, &i.PreviousAuditID, &i.SendID, &i.FieldBaselineID, &i.FieldID, &i.Direction, &i.BeforeDigest, &i.DesiredDigest, &i.ObservedAfterDigest, &i.State, &i.Reason, &i.At, &i.EventDigest); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const findInteropQuarantine = `-- name: FindInteropQuarantine :one
SELECT * FROM interop_quarantine
WHERE instance_id = ? AND entity_kind = ? AND source_id = ? AND reason_code = ?
  AND existing_target_digest IS ? AND proposed_target_digest IS ?
`

type FindInteropQuarantineParams struct {
	InstanceID           string
	EntityKind           string
	SourceID             string
	ReasonCode           string
	ExistingTargetDigest sql.NullString
	ProposedTargetDigest sql.NullString
}

func (q *Queries) FindInteropQuarantine(ctx context.Context, arg FindInteropQuarantineParams) (InteropQuarantine, error) {
	row := q.db.QueryRowContext(ctx, findInteropQuarantine, arg.InstanceID, arg.EntityKind, arg.SourceID, arg.ReasonCode, arg.ExistingTargetDigest, arg.ProposedTargetDigest)
	var i InteropQuarantine
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.ReasonCode, &i.ExistingTargetNamespace, &i.ExistingTargetID, &i.ProposedTargetNamespace, &i.ProposedTargetID, &i.ExistingTargetDigest, &i.ProposedTargetDigest, &i.EvidenceDigest, &i.OperationID, &i.State, &i.CreatedAt)
	return i, err
}

const insertInteropQuarantine = `-- name: InsertInteropQuarantine :one
INSERT INTO interop_quarantine (revision, instance_id, entity_kind, source_id, reason_code, existing_target_namespace, existing_target_id, proposed_target_namespace, proposed_target_id, existing_target_digest, proposed_target_digest, evidence_digest, operation_id, state, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropQuarantineParams struct {
	Revision                int64
	InstanceID              string
	EntityKind              string
	SourceID                string
	ReasonCode              string
	ExistingTargetNamespace sql.NullString
	ExistingTargetID        sql.NullString
	ProposedTargetNamespace sql.NullString
	ProposedTargetID        sql.NullString
	ExistingTargetDigest    sql.NullString
	ProposedTargetDigest    sql.NullString
	EvidenceDigest          string
	OperationID             sql.NullInt64
	State                   string
	CreatedAt               int64
}

func (q *Queries) InsertInteropQuarantine(ctx context.Context, arg InsertInteropQuarantineParams) (InteropQuarantine, error) {
	row := q.db.QueryRowContext(ctx, insertInteropQuarantine, arg.Revision, arg.InstanceID, arg.EntityKind, arg.SourceID, arg.ReasonCode, arg.ExistingTargetNamespace, arg.ExistingTargetID, arg.ProposedTargetNamespace, arg.ProposedTargetID, arg.ExistingTargetDigest, arg.ProposedTargetDigest, arg.EvidenceDigest, arg.OperationID, arg.State, arg.CreatedAt)
	var i InteropQuarantine
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.ReasonCode, &i.ExistingTargetNamespace, &i.ExistingTargetID, &i.ProposedTargetNamespace, &i.ProposedTargetID, &i.ExistingTargetDigest, &i.ProposedTargetDigest, &i.EvidenceDigest, &i.OperationID, &i.State, &i.CreatedAt)
	return i, err
}

const getInteropQuarantine = `-- name: GetInteropQuarantine :one
SELECT * FROM interop_quarantine WHERE id = ?
`

func (q *Queries) GetInteropQuarantine(ctx context.Context, iD int64) (InteropQuarantine, error) {
	row := q.db.QueryRowContext(ctx, getInteropQuarantine, iD)
	var i InteropQuarantine
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.ReasonCode, &i.ExistingTargetNamespace, &i.ExistingTargetID, &i.ProposedTargetNamespace, &i.ProposedTargetID, &i.ExistingTargetDigest, &i.ProposedTargetDigest, &i.EvidenceDigest, &i.OperationID, &i.State, &i.CreatedAt)
	return i, err
}

const listInteropQuarantine = `-- name: ListInteropQuarantine :many
SELECT * FROM interop_quarantine
WHERE instance_id = ? AND id > ?
ORDER BY id LIMIT ?
`

type ListInteropQuarantineParams struct {
	InstanceID string
	ID         int64
	Limit      int64
}

func (q *Queries) ListInteropQuarantine(ctx context.Context, arg ListInteropQuarantineParams) ([]InteropQuarantine, error) {
	rows, err := q.db.QueryContext(ctx, listInteropQuarantine, arg.InstanceID, arg.ID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropQuarantine
	for rows.Next() {
		var i InteropQuarantine
		if err := rows.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.EntityKind, &i.SourceID, &i.ReasonCode, &i.ExistingTargetNamespace, &i.ExistingTargetID, &i.ProposedTargetNamespace, &i.ProposedTargetID, &i.ExistingTargetDigest, &i.ProposedTargetDigest, &i.EvidenceDigest, &i.OperationID, &i.State, &i.CreatedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const casInteropQuarantine = `-- name: CASInteropQuarantine :execrows
UPDATE interop_quarantine SET revision = revision + 1, state = ?
WHERE id = ? AND revision = ?
`

type CASInteropQuarantineParams struct {
	State    string
	ID       int64
	Revision int64
}

func (q *Queries) CASInteropQuarantine(ctx context.Context, arg CASInteropQuarantineParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropQuarantine, arg.State, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const getInteropDirtyScope = `-- name: GetInteropDirtyScope :one
SELECT * FROM interop_dirty_scope WHERE instance_id = ? AND group_code = ?
`

type GetInteropDirtyScopeParams struct {
	InstanceID string
	GroupCode  string
}

func (q *Queries) GetInteropDirtyScope(ctx context.Context, arg GetInteropDirtyScopeParams) (InteropDirtyScope, error) {
	row := q.db.QueryRowContext(ctx, getInteropDirtyScope, arg.InstanceID, arg.GroupCode)
	var i InteropDirtyScope
	err := row.Scan(&i.InstanceID, &i.GroupCode, &i.Revision, &i.ActiveOperationID, &i.Pending, &i.LastHintDigest, &i.NextDueAt, &i.Reason)
	return i, err
}

const upsertInteropDirtyScope = `-- name: UpsertInteropDirtyScope :exec
INSERT INTO interop_dirty_scope (instance_id, group_code, revision, active_operation_id, pending, last_hint_digest, next_due_at, reason)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (instance_id, group_code) DO UPDATE SET
    revision = excluded.revision,
    active_operation_id = excluded.active_operation_id,
    pending = excluded.pending,
    last_hint_digest = excluded.last_hint_digest,
    next_due_at = excluded.next_due_at,
    reason = excluded.reason
`

type UpsertInteropDirtyScopeParams struct {
	InstanceID        string
	GroupCode         string
	Revision          int64
	ActiveOperationID sql.NullInt64
	Pending           int64
	LastHintDigest    sql.NullString
	NextDueAt         sql.NullInt64
	Reason            sql.NullString
}

func (q *Queries) UpsertInteropDirtyScope(ctx context.Context, arg UpsertInteropDirtyScopeParams) error {
	_, err := q.db.ExecContext(ctx, upsertInteropDirtyScope, arg.InstanceID, arg.GroupCode, arg.Revision, arg.ActiveOperationID, arg.Pending, arg.LastHintDigest, arg.NextDueAt, arg.Reason)
	return err
}

const claimInteropDirtyScope = `-- name: ClaimInteropDirtyScope :execrows
UPDATE interop_dirty_scope
SET revision = revision + 1, active_operation_id = ?, pending = 0
WHERE instance_id = ? AND group_code = ? AND revision = ? AND active_operation_id IS NULL
`

type ClaimInteropDirtyScopeParams struct {
	ActiveOperationID sql.NullInt64
	InstanceID        string
	GroupCode         string
	Revision          int64
}

func (q *Queries) ClaimInteropDirtyScope(ctx context.Context, arg ClaimInteropDirtyScopeParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, claimInteropDirtyScope, arg.ActiveOperationID, arg.InstanceID, arg.GroupCode, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const finishInteropDirtyScope = `-- name: FinishInteropDirtyScope :execrows
UPDATE interop_dirty_scope
SET revision = revision + 1, active_operation_id = NULL, next_due_at = ?, reason = ?
WHERE instance_id = ? AND group_code = ? AND active_operation_id = ?
`

type FinishInteropDirtyScopeParams struct {
	NextDueAt         sql.NullInt64
	Reason            sql.NullString
	InstanceID        string
	GroupCode         string
	ActiveOperationID sql.NullInt64
}

func (q *Queries) FinishInteropDirtyScope(ctx context.Context, arg FinishInteropDirtyScopeParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, finishInteropDirtyScope, arg.NextDueAt, arg.Reason, arg.InstanceID, arg.GroupCode, arg.ActiveOperationID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listDueInteropDirtyScopes = `-- name: ListDueInteropDirtyScopes :many
SELECT * FROM interop_dirty_scope
WHERE next_due_at IS NOT NULL AND next_due_at <= ?
ORDER BY next_due_at, instance_id, group_code LIMIT ?
`

type ListDueInteropDirtyScopesParams struct {
	NextDueAt sql.NullInt64
	Limit     int64
}

func (q *Queries) ListDueInteropDirtyScopes(ctx context.Context, arg ListDueInteropDirtyScopesParams) ([]InteropDirtyScope, error) {
	rows, err := q.db.QueryContext(ctx, listDueInteropDirtyScopes, arg.NextDueAt, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropDirtyScope
	for rows.Next() {
		var i InteropDirtyScope
		if err := rows.Scan(&i.InstanceID, &i.GroupCode, &i.Revision, &i.ActiveOperationID, &i.Pending, &i.LastHintDigest, &i.NextDueAt, &i.Reason); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const getInteropManagerScope = `-- name: GetInteropManagerScope :one
SELECT * FROM interop_manager_scope WHERE id = ?
`

func (q *Queries) GetInteropManagerScope(ctx context.Context, iD int64) (InteropManagerScope, error) {
	row := q.db.QueryRowContext(ctx, getInteropManagerScope, iD)
	var i InteropManagerScope
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.DeclaredManager, &i.EditLocation, &i.BaselineDigest, &i.State, &i.ReassignmentOperationID)
	return i, err
}

const insertInteropManagerScope = `-- name: InsertInteropManagerScope :one
INSERT INTO interop_manager_scope (revision, instance_id, group_code, declared_manager, edit_location, baseline_digest, state, reassignment_operation_id)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
RETURNING *
`

type InsertInteropManagerScopeParams struct {
	Revision                int64
	InstanceID              string
	GroupCode               string
	DeclaredManager         string
	EditLocation            string
	BaselineDigest          string
	State                   string
	ReassignmentOperationID sql.NullInt64
}

func (q *Queries) InsertInteropManagerScope(ctx context.Context, arg InsertInteropManagerScopeParams) (InteropManagerScope, error) {
	row := q.db.QueryRowContext(ctx, insertInteropManagerScope, arg.Revision, arg.InstanceID, arg.GroupCode, arg.DeclaredManager, arg.EditLocation, arg.BaselineDigest, arg.State, arg.ReassignmentOperationID)
	var i InteropManagerScope
	err := row.Scan(&i.ID, &i.Revision, &i.InstanceID, &i.GroupCode, &i.DeclaredManager, &i.EditLocation, &i.BaselineDigest, &i.State, &i.ReassignmentOperationID)
	return i, err
}

const casInteropManagerScope = `-- name: CASInteropManagerScope :execrows
UPDATE interop_manager_scope
SET revision = revision + 1, state = ?, baseline_digest = ?, edit_location = ?
WHERE id = ? AND revision = ?
`

type CASInteropManagerScopeParams struct {
	State          string
	BaselineDigest string
	EditLocation   string
	ID             int64
	Revision       int64
}

func (q *Queries) CASInteropManagerScope(ctx context.Context, arg CASInteropManagerScopeParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, casInteropManagerScope, arg.State, arg.BaselineDigest, arg.EditLocation, arg.ID, arg.Revision)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const listInteropManagerFields = `-- name: ListInteropManagerFields :many
SELECT * FROM interop_manager_field
WHERE scope_id = ? AND entity_id > ?
ORDER BY entity_id, field_id LIMIT ?
`

type ListInteropManagerFieldsParams struct {
	ScopeID  int64
	EntityID int64
	Limit    int64
}

func (q *Queries) ListInteropManagerFields(ctx context.Context, arg ListInteropManagerFieldsParams) ([]InteropManagerField, error) {
	rows, err := q.db.QueryContext(ctx, listInteropManagerFields, arg.ScopeID, arg.EntityID, arg.Limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []InteropManagerField
	for rows.Next() {
		var i InteropManagerField
		if err := rows.Scan(&i.ScopeID, &i.EntityID, &i.FieldID, &i.AcceptedBaselineDigest, &i.CorrectionSpent, &i.SendID); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const findInteropManagerBaselineSpend = `-- name: FindInteropManagerBaselineSpend :one
SELECT * FROM interop_manager_field
WHERE entity_id = ? AND field_id = ? AND accepted_baseline_digest = ?
`

type FindInteropManagerBaselineSpendParams struct {
	EntityID               int64
	FieldID                string
	AcceptedBaselineDigest string
}

func (q *Queries) FindInteropManagerBaselineSpend(ctx context.Context, arg FindInteropManagerBaselineSpendParams) (InteropManagerField, error) {
	row := q.db.QueryRowContext(ctx, findInteropManagerBaselineSpend, arg.EntityID, arg.FieldID, arg.AcceptedBaselineDigest)
	var i InteropManagerField
	err := row.Scan(&i.ScopeID, &i.EntityID, &i.FieldID, &i.AcceptedBaselineDigest, &i.CorrectionSpent, &i.SendID)
	return i, err
}

const insertInteropManagerField = `-- name: InsertInteropManagerField :exec
INSERT INTO interop_manager_field (scope_id, entity_id, field_id, accepted_baseline_digest, correction_spent, send_id)
VALUES (?, ?, ?, ?, ?, ?)
`

type InsertInteropManagerFieldParams struct {
	ScopeID                int64
	EntityID               int64
	FieldID                string
	AcceptedBaselineDigest string
	CorrectionSpent        int64
	SendID                 sql.NullInt64
}

func (q *Queries) InsertInteropManagerField(ctx context.Context, arg InsertInteropManagerFieldParams) error {
	_, err := q.db.ExecContext(ctx, insertInteropManagerField, arg.ScopeID, arg.EntityID, arg.FieldID, arg.AcceptedBaselineDigest, arg.CorrectionSpent, arg.SendID)
	return err
}

const reserveInteropManagerCorrection = `-- name: ReserveInteropManagerCorrection :execrows
UPDATE interop_manager_field SET correction_spent = 1, send_id = ?
WHERE scope_id = ? AND entity_id = ? AND field_id = ? AND accepted_baseline_digest = ? AND correction_spent = 0
`

type ReserveInteropManagerCorrectionParams struct {
	SendID                 sql.NullInt64
	ScopeID                int64
	EntityID               int64
	FieldID                string
	AcceptedBaselineDigest string
}

func (q *Queries) ReserveInteropManagerCorrection(ctx context.Context, arg ReserveInteropManagerCorrectionParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, reserveInteropManagerCorrection, arg.SendID, arg.ScopeID, arg.EntityID, arg.FieldID, arg.AcceptedBaselineDigest)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

type InteropSnapshot struct {
	ID                   int64
	Revision             int64
	InstanceID           string
	GroupCode            string
	ProfileID            sql.NullString
	ProfileRevision      sql.NullInt64
	ScopeDigest          string
	ContentDigest        string
	ObservedAt           int64
	Completeness         string
	State                string
	RowCount             int64
	EncodedBytes         int64
	OriginOperationID    sql.NullInt64
	OriginBaselineDigest sql.NullString
	OriginSide           string
}

type InteropSnapshotItem struct {
	SnapshotID        int64
	Ordinal           int64
	EntityKind        string
	SourceID          string
	IdentityDigest    string
	TypedObservation  string
	ObservationDigest string
}

type InteropEntity struct {
	ID                      int64
	Revision                int64
	InstanceID              string
	EntityKind              string
	SourceID                string
	IdentityDigest          string
	CanonicalNamespace      sql.NullString
	CanonicalID             sql.NullString
	SourceIncarnationDigest sql.NullString
	Disposition             string
	ProfileID               sql.NullString
	ProfileRevision         sql.NullInt64
	EvidenceDigest          string
}

type InteropPreview struct {
	ID                  int64
	Revision            int64
	SubjectDigest       string
	Kind                string
	InstanceID          string
	SnapshotID          sql.NullInt64
	SelectionID         sql.NullInt64
	SelectionRevision   sql.NullInt64
	SelectionDigest     sql.NullString
	SourceDigest        string
	TargetFenceID       string
	TargetFenceRevision int64
	TargetFenceDigest   string
	ConfigRevision      int64
	ReportDigest        string
	ExpiresAt           int64
	State               string
}

type InteropOperation struct {
	ID                int64
	Revision          int64
	SubjectDigest     string
	Kind              string
	RequestID         string
	PayloadDigest     string
	ResourceNamespace string
	ResourceID        string
	ExecutionID       sql.NullInt64
	PreviewID         sql.NullInt64
	SelectionID       sql.NullInt64
	SelectionRevision sql.NullInt64
	SelectionDigest   sql.NullString
	InstanceID        sql.NullString
	Direction         sql.NullString
	FromOwner         sql.NullString
	ToOwner           sql.NullString
	State             string
	Checkpoint        sql.NullString
	Applied           int64
	Total             int64
	Reason            sql.NullString
	CreatedAt         int64
	UpdatedAt         int64
}

type InteropOperationItem struct {
	OperationID              int64
	Ordinal                  int64
	CanonicalItemNamespace   string
	CanonicalItemID          string
	SelectedMembershipDigest string
	ExpectedFenceID          string
	ExpectedFenceRevision    int64
	ExpectedFenceDigest      string
	Outcome                  string
	OwnerRef                 sql.NullString
	Revision                 int64
	Reason                   sql.NullString
	SyncFieldBaselineID      sql.NullInt64
	SyncFieldID              sql.NullString
	SyncDirection            sql.NullString
	AuditSequence            int64
	AuditState               sql.NullString
	LastAuditID              sql.NullInt64
}

type InteropRequestTombstone struct {
	SubjectDigest        string
	Kind                 string
	ResourceNamespace    string
	ResourceID           string
	RequestID            string
	PayloadDigest        string
	TerminalOperationID  int64
	TerminalResultDigest string
}

type InteropSend struct {
	ID                int64
	OperationID       int64
	ItemOrdinal       int64
	EffectOrdinal     int64
	EffectKind        string
	TargetInstanceID  string
	TargetSourceID    sql.NullString
	RequestDigest     string
	CorrelationDigest string
	AuthorityID       string
	BaselineDigest    sql.NullString
	State             string
	ReservedAt        int64
	SentAt            sql.NullInt64
	ObservedAt        sql.NullInt64
	ResultDigest      sql.NullString
	Reason            sql.NullString
}

type InteropFieldBaseline struct {
	ID                     int64
	Revision               int64
	InstanceID             string
	GroupCode              string
	EntityID               int64
	FieldID                string
	AcceptedBaselineDigest string
	BaselineValue          sql.NullString
	LocalRevision          int64
	RemoteDigest           sql.NullString
	State                  string
	ManagedScopeID         sql.NullInt64
	AcceptedByOperationID  int64
}

type InteropWriteAudit struct {
	ID                  int64
	OperationID         int64
	ItemOrdinal         int64
	TransitionSequence  int64
	PreviousSequence    sql.NullInt64
	PreviousAuditID     sql.NullInt64
	SendID              sql.NullInt64
	FieldBaselineID     int64
	FieldID             string
	Direction           string
	BeforeDigest        string
	DesiredDigest       string
	ObservedAfterDigest sql.NullString
	State               string
	Reason              sql.NullString
	At                  int64
	EventDigest         string
}

type InteropQuarantine struct {
	ID                      int64
	Revision                int64
	InstanceID              string
	EntityKind              string
	SourceID                string
	ReasonCode              string
	ExistingTargetNamespace sql.NullString
	ExistingTargetID        sql.NullString
	ProposedTargetNamespace sql.NullString
	ProposedTargetID        sql.NullString
	ExistingTargetDigest    sql.NullString
	ProposedTargetDigest    sql.NullString
	EvidenceDigest          string
	OperationID             sql.NullInt64
	State                   string
	CreatedAt               int64
}

type InteropDirtyScope struct {
	InstanceID        string
	GroupCode         string
	Revision          int64
	ActiveOperationID sql.NullInt64
	Pending           int64
	LastHintDigest    sql.NullString
	NextDueAt         sql.NullInt64
	Reason            sql.NullString
}

type InteropManagerScope struct {
	ID                      int64
	Revision                int64
	InstanceID              string
	GroupCode               string
	DeclaredManager         string
	EditLocation            string
	BaselineDigest          string
	State                   string
	ReassignmentOperationID sql.NullInt64
}

type InteropManagerField struct {
	ScopeID                int64
	EntityID               int64
	FieldID                string
	AcceptedBaselineDigest string
	CorrectionSpent        int64
	SendID                 sql.NullInt64
}
