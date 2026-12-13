package db

import "context"

// Hand-written in sqlc shape (compat_contract.sql.go precedent:
// the generated file is tool-locked, so membership queries live
// beside it). Types for the queries in queries/compat_contract.sql.

const upsertCompatIndexerMembership = `-- name: UpsertCompatIndexerMembership :execrows
INSERT INTO compat_indexer_membership (persona_key, indexer_id, created_at)
VALUES (?, ?, ?)
ON CONFLICT (persona_key, indexer_id) DO NOTHING
`

type UpsertCompatIndexerMembershipParams struct {
	PersonaKey string
	IndexerID  int64
	CreatedAt  int64
}

func (q *Queries) UpsertCompatIndexerMembership(ctx context.Context, arg UpsertCompatIndexerMembershipParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, upsertCompatIndexerMembership, arg.PersonaKey, arg.IndexerID, arg.CreatedAt)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

const deleteCompatIndexerMembership = `-- name: DeleteCompatIndexerMembership :execrows
DELETE FROM compat_indexer_membership
WHERE persona_key = ? AND indexer_id = ?
`

type DeleteCompatIndexerMembershipParams struct {
	PersonaKey string
	IndexerID  int64
}

func (q *Queries) DeleteCompatIndexerMembership(ctx context.Context, arg DeleteCompatIndexerMembershipParams) (int64, error) {
	result, err := q.db.ExecContext(ctx, deleteCompatIndexerMembership, arg.PersonaKey, arg.IndexerID)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
