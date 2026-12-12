// Generated from queries/series_import.sql; kept in the same sqlc output
// shape as the neighbouring files (the pinned sqlc cannot parse the older
// migration corpus, so this file is maintained beside its source query).
// source: series_import.sql

package db

import (
	"context"
	"database/sql"
)

const insertSeriesImportMember = `-- name: InsertSeriesImportMember :exec
INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
VALUES (?, ?, ?, ?, 'pending', '', 1, ?, ?)
`

type InsertSeriesImportMemberParams struct {
	SelectedWorkID int64
	SlotID         int64
	TitleID        int64
	Ordinal        int64
	CreatedAt      int64
	UpdatedAt      int64
}

func (q *Queries) InsertSeriesImportMember(ctx context.Context, arg InsertSeriesImportMemberParams) error {
	_, err := q.db.ExecContext(ctx, insertSeriesImportMember, arg.SelectedWorkID, arg.SlotID, arg.TitleID, arg.Ordinal, arg.CreatedAt, arg.UpdatedAt)
	return err
}

const getSeriesImportMember = `-- name: GetSeriesImportMember :one
SELECT selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at
FROM series_import_member
WHERE selected_work_id = ? AND slot_id = ?
`

func (q *Queries) GetSeriesImportMember(ctx context.Context, selectedWorkID, slotID int64) (SeriesImportMember, error) {
	row := q.db.QueryRowContext(ctx, getSeriesImportMember, selectedWorkID, slotID)
	var i SeriesImportMember
	err := row.Scan(&i.SelectedWorkID, &i.SlotID, &i.TitleID, &i.Ordinal, &i.State, &i.Reason, &i.Revision, &i.CreatedAt, &i.UpdatedAt)
	return i, err
}

const listSeriesImportMembers = `-- name: ListSeriesImportMembers :many
SELECT selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at
FROM series_import_member
WHERE selected_work_id = ?
ORDER BY ordinal
`

func (q *Queries) ListSeriesImportMembers(ctx context.Context, selectedWorkID int64) ([]SeriesImportMember, error) {
	rows, err := q.db.QueryContext(ctx, listSeriesImportMembers, selectedWorkID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []SeriesImportMember
	for rows.Next() {
		var i SeriesImportMember
		if err := rows.Scan(&i.SelectedWorkID, &i.SlotID, &i.TitleID, &i.Ordinal, &i.State, &i.Reason, &i.Revision, &i.CreatedAt, &i.UpdatedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const updateSeriesImportMemberState = `-- name: UpdateSeriesImportMemberState :execrows
UPDATE series_import_member SET state = ?, reason = ?, revision = revision + 1, updated_at = ?
WHERE selected_work_id = ? AND slot_id = ? AND state IN ('pending', 'ambiguous', 'held')
`

type UpdateSeriesImportMemberStateParams struct {
	State          string
	Reason         string
	UpdatedAt      int64
	SelectedWorkID int64
	SlotID         int64
}

func (q *Queries) UpdateSeriesImportMemberState(ctx context.Context, arg UpdateSeriesImportMemberStateParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, updateSeriesImportMemberState, arg.State, arg.Reason, arg.UpdatedAt, arg.SelectedWorkID, arg.SlotID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const insertSeriesMemberTarget = `-- name: InsertSeriesMemberTarget :exec
INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`

type InsertSeriesMemberTargetParams struct {
	SelectedWorkID    int64
	SlotID            int64
	TitleID           int64
	EpisodeID         int64
	RequiredPartID    int64
	Season            int64
	Number            int64
	MappingRevision   int64
	AuthorityRevision int64
	EvidenceSha256    string
	AssignedAt        int64
}

func (q *Queries) InsertSeriesMemberTarget(ctx context.Context, arg InsertSeriesMemberTargetParams) error {
	_, err := q.db.ExecContext(ctx, insertSeriesMemberTarget, arg.SelectedWorkID, arg.SlotID, arg.TitleID, arg.EpisodeID, arg.RequiredPartID, arg.Season, arg.Number, arg.MappingRevision, arg.AuthorityRevision, arg.EvidenceSha256, arg.AssignedAt)
	return err
}

const listSeriesMemberTargets = `-- name: ListSeriesMemberTargets :many
SELECT selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at
FROM series_member_target
WHERE selected_work_id = ? AND slot_id = ?
ORDER BY episode_id, required_part_id
`

func (q *Queries) ListSeriesMemberTargets(ctx context.Context, selectedWorkID, slotID int64) ([]SeriesMemberTarget, error) {
	rows, err := q.db.QueryContext(ctx, listSeriesMemberTargets, selectedWorkID, slotID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var items []SeriesMemberTarget
	for rows.Next() {
		var i SeriesMemberTarget
		if err := rows.Scan(&i.SelectedWorkID, &i.SlotID, &i.TitleID, &i.EpisodeID, &i.RequiredPartID, &i.Season, &i.Number, &i.MappingRevision, &i.AuthorityRevision, &i.EvidenceSha256, &i.AssignedAt); err != nil {
			return nil, err
		}
		items = append(items, i)
	}
	if err := rows.Err(); err != nil {
		return items, err
	}
	return items, nil
}

const insertSeriesMemberOutcomeAttestation = `-- name: InsertSeriesMemberOutcomeAttestation :exec
INSERT INTO series_member_outcome_attestation (outcome_id, selected_work_id, slot_id, title_id, episode_id, required_part_id, publication_receipt_id, evidence_sha256, attested_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
`

type InsertSeriesMemberOutcomeAttestationParams struct {
	OutcomeID            int64
	SelectedWorkID       int64
	SlotID               int64
	TitleID              int64
	EpisodeID            int64
	RequiredPartID       int64
	PublicationReceiptID sql.NullInt64
	EvidenceSha256       string
	AttestedAt           int64
}

func (q *Queries) InsertSeriesMemberOutcomeAttestation(ctx context.Context, arg InsertSeriesMemberOutcomeAttestationParams) error {
	_, err := q.db.ExecContext(ctx, insertSeriesMemberOutcomeAttestation, arg.OutcomeID, arg.SelectedWorkID, arg.SlotID, arg.TitleID, arg.EpisodeID, arg.RequiredPartID, arg.PublicationReceiptID, arg.EvidenceSha256, arg.AttestedAt)
	return err
}

const insertSeriesSkipMember = `-- name: InsertSeriesSkipMember :exec
INSERT INTO series_skip_member (outcome_id, selected_work_id, slot_id, reason, evidence_sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?)
`

type InsertSeriesSkipMemberParams struct {
	OutcomeID      int64
	SelectedWorkID int64
	SlotID         int64
	Reason         string
	EvidenceSha256 string
	CreatedAt      int64
}

func (q *Queries) InsertSeriesSkipMember(ctx context.Context, arg InsertSeriesSkipMemberParams) error {
	_, err := q.db.ExecContext(ctx, insertSeriesSkipMember, arg.OutcomeID, arg.SelectedWorkID, arg.SlotID, arg.Reason, arg.EvidenceSha256, arg.CreatedAt)
	return err
}

const insertSeriesSelectionCarry = `-- name: InsertSeriesSelectionCarry :exec
INSERT INTO series_selection_carry (from_outcome_id, to_work_id, to_slot_id, title_id, episode_id, required_part_id, evidence_sha256, created_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`

type InsertSeriesSelectionCarryParams struct {
	FromOutcomeID  int64
	ToWorkID       int64
	ToSlotID       int64
	TitleID        int64
	EpisodeID      int64
	RequiredPartID int64
	EvidenceSha256 string
	CreatedAt      int64
}

func (q *Queries) InsertSeriesSelectionCarry(ctx context.Context, arg InsertSeriesSelectionCarryParams) error {
	_, err := q.db.ExecContext(ctx, insertSeriesSelectionCarry, arg.FromOutcomeID, arg.ToWorkID, arg.ToSlotID, arg.TitleID, arg.EpisodeID, arg.RequiredPartID, arg.EvidenceSha256, arg.CreatedAt)
	return err
}

const getNamingWaitForTitle = `-- name: GetNamingWaitForTitle :one
SELECT wait_for_title FROM file_naming_config WHERE id = 1
`

func (q *Queries) GetNamingWaitForTitle(ctx context.Context) (int64, error) {
	row := q.db.QueryRowContext(ctx, getNamingWaitForTitle)
	var waitForTitle int64
	err := row.Scan(&waitForTitle)
	return waitForTitle, err
}

// Model rows for the series import tables, kept beside their queries for
// the same hand-maintained reason as the header note above.

type SeriesImportMember struct {
	SelectedWorkID int64
	SlotID         int64
	TitleID        int64
	Ordinal        int64
	State          string
	Reason         string
	Revision       int64
	CreatedAt      int64
	UpdatedAt      int64
}

type SeriesMemberTarget struct {
	SelectedWorkID    int64
	SlotID            int64
	TitleID           int64
	EpisodeID         int64
	RequiredPartID    int64
	Season            int64
	Number            int64
	MappingRevision   int64
	AuthorityRevision int64
	EvidenceSha256    string
	AssignedAt        int64
}

type SeriesMemberOutcomeAttestation struct {
	OutcomeID            int64
	SelectedWorkID       int64
	SlotID               int64
	TitleID              int64
	EpisodeID            int64
	RequiredPartID       int64
	PublicationReceiptID sql.NullInt64
	EvidenceSha256       string
	AttestedAt           int64
}

type SeriesSkipMember struct {
	ID             int64
	OutcomeID      int64
	SelectedWorkID int64
	SlotID         int64
	Reason         string
	EvidenceSha256 string
	CreatedAt      int64
}

type SeriesSelectionCarry struct {
	ID             int64
	FromOutcomeID  int64
	ToWorkID       int64
	ToSlotID       int64
	TitleID        int64
	EpisodeID      int64
	RequiredPartID int64
	EvidenceSha256 string
	CreatedAt      int64
}
