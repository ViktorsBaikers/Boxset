// Package queue owns the durable blocklist representation the matcher and the
// activity surfaces read. The migration owns the physical table; this file owns
// the typed model, its bounded codec, the native-versus-imported constraints and
// the bounded query closure. Runtime capture and the matcher engine belong to
// their later owners.
package queue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Blocklist origins and lifecycle states.
const (
	BlocklistNative   = "native"
	BlocklistImported = "imported"

	BlocklistActive  = "active"
	BlocklistRemoved = "removed"
)

// Bounds for one imported entry body and chunk.
const (
	maxBlocklistEntryBytes = 1 << 20
	maxBlocklistChunkBytes = 65536
	maxBlocklistPage       = 500
)

// ErrBlocklistInvalid refuses a model that violates the native/imported arms.
var ErrBlocklistInvalid = errors.New("queue: invalid blocklist entry")

// BlocklistEntry is one durable prohibition. A native row keeps a release key,
// title, protocol and reason; an imported row additionally keeps the source
// identity, accepted material, result and relationship closure. Removal is a
// logical overlay: the accepted identity and material never change.
type BlocklistEntry struct {
	ID                   int64  `json:"id"`
	TitleID              *int64 `json:"titleId,omitempty"`
	ReleaseKey           string `json:"releaseKey"`
	Title                string `json:"title"`
	Protocol             string `json:"protocol"`
	Indexer              string `json:"indexer,omitempty"`
	Infohash             string `json:"infohash,omitempty"`
	Reason               string `json:"reason"`
	Origin               string `json:"origin"`
	State                string `json:"state"`
	ImportedIdentity     string `json:"importedIdentity,omitempty"`
	ImportedMaterial     string `json:"importedMaterial,omitempty"`
	ImportedResult       string `json:"importedResult,omitempty"`
	ImportedRelationship string `json:"importedRelationship,omitempty"`
	SourceHeader         string `json:"sourceHeader,omitempty"`
	SealedAt             *int64 `json:"sealedAt,omitempty"`
	CreatedAt            int64  `json:"createdAt"`
	RemovedAt            *int64 `json:"removedAt,omitempty"`
}

// ValidateBlocklistEntry enforces the native/imported arms before any write.
func ValidateBlocklistEntry(e BlocklistEntry) error {
	if e.ReleaseKey == "" || e.Title == "" || e.Reason == "" {
		return fmt.Errorf("%w: release key, title and reason are required", ErrBlocklistInvalid)
	}
	if e.Protocol != "usenet" && e.Protocol != "torrent" {
		return fmt.Errorf("%w: protocol %q", ErrBlocklistInvalid, e.Protocol)
	}
	switch e.Origin {
	case BlocklistNative:
		if e.ImportedIdentity != "" || e.ImportedMaterial != "" || e.ImportedResult != "" ||
			e.ImportedRelationship != "" || e.SourceHeader != "" {
			return fmt.Errorf("%w: a native row cannot carry imported identity", ErrBlocklistInvalid)
		}
	case BlocklistImported:
		if e.ImportedIdentity == "" || e.ImportedMaterial == "" || e.ImportedResult == "" {
			return fmt.Errorf("%w: an imported row needs identity, material and result", ErrBlocklistInvalid)
		}
	default:
		return fmt.Errorf("%w: origin %q", ErrBlocklistInvalid, e.Origin)
	}
	if e.State == "" {
		e.State = BlocklistActive
	}
	if e.State != BlocklistActive && e.State != BlocklistRemoved {
		return fmt.Errorf("%w: state %q", ErrBlocklistInvalid, e.State)
	}
	return nil
}

// EncodeBlocklistEntry is the bounded durable codec for one entry.
func EncodeBlocklistEntry(e BlocklistEntry) ([]byte, error) {
	if err := ValidateBlocklistEntry(e); err != nil {
		return nil, err
	}
	if e.State == "" {
		e.State = BlocklistActive
	}
	body, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if len(body) > maxBlocklistEntryBytes {
		return nil, fmt.Errorf("%w: entry exceeds its bound", ErrBlocklistInvalid)
	}
	return body, nil
}

// DecodeBlocklistEntry reads one bounded entry body and re-validates its arm.
func DecodeBlocklistEntry(body []byte) (BlocklistEntry, error) {
	if len(body) > maxBlocklistEntryBytes {
		return BlocklistEntry{}, fmt.Errorf("%w: entry exceeds its bound", ErrBlocklistInvalid)
	}
	var e BlocklistEntry
	if err := json.Unmarshal(body, &e); err != nil {
		return BlocklistEntry{}, fmt.Errorf("%w: %v", ErrBlocklistInvalid, err)
	}
	if err := ValidateBlocklistEntry(e); err != nil {
		return BlocklistEntry{}, err
	}
	// ValidateBlocklistEntry normalizes its value copy; the decoded entry keeps
	// the same active default as Encode and Insert.
	if e.State == "" {
		e.State = BlocklistActive
	}
	return e, nil
}

// InsertBlocklist writes one native or imported entry in the caller's
// transaction and returns its durable id. Duplicate native release keys and
// duplicate imported identities are refused by the schema.
func InsertBlocklist(ctx context.Context, tx *sql.Tx, e BlocklistEntry) (int64, error) {
	if err := ValidateBlocklistEntry(e); err != nil {
		return 0, err
	}
	if e.State == "" {
		e.State = BlocklistActive
	}
	var titleID sql.NullInt64
	if e.TitleID != nil {
		titleID = sql.NullInt64{Int64: *e.TitleID, Valid: true}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO blocklist
		(title_id, release_key, title, protocol, indexer, infohash, reason, origin, state,
		 imported_identity, imported_material, imported_result, imported_relationship, source_header, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		titleID, e.ReleaseKey, e.Title, e.Protocol, e.Indexer, e.Infohash, e.Reason, e.Origin, e.State,
		e.ImportedIdentity, e.ImportedMaterial, e.ImportedResult, e.ImportedRelationship, e.SourceHeader, e.CreatedAt)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// PutBlocklistChunk appends one bounded fragment to an imported entry. A sealed
// entry is closed by the schema trigger.
func PutBlocklistChunk(ctx context.Context, tx *sql.Tx, blocklistID int64, ordinal int, payload []byte) error {
	if blocklistID < 1 || ordinal < 0 || len(payload) == 0 || len(payload) > maxBlocklistChunkBytes {
		return fmt.Errorf("%w: chunk bound", ErrBlocklistInvalid)
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO blocklist_imported_chunk (blocklist_id, ordinal, payload) VALUES (?, ?, ?)`,
		blocklistID, ordinal, payload)
	return err
}

// BlocklistProgress reports the number of chunks already stored, the next
// ordinal to write.
func BlocklistProgress(ctx context.Context, tx *sql.Tx, blocklistID int64) (int, error) {
	var count int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist_imported_chunk WHERE blocklist_id = ?`, blocklistID).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// SealBlocklist closes an imported entry once every expected chunk is present.
func SealBlocklist(ctx context.Context, tx *sql.Tx, blocklistID int64, expectChunks int) error {
	have, err := BlocklistProgress(ctx, tx, blocklistID)
	if err != nil {
		return err
	}
	if have != expectChunks {
		return fmt.Errorf("%w: sealed with %d chunks, want %d", ErrBlocklistInvalid, have, expectChunks)
	}
	// Only one unsealed imported row may flip: a native row, an already sealed
	// row and an unknown id all match zero rows and are refused, never ignored.
	res, err := tx.ExecContext(ctx, `UPDATE blocklist SET sealed_at = strftime('%s','now')
		WHERE id = ? AND origin = 'imported' AND sealed_at IS NULL`, blocklistID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("%w: no unsealed imported row %d", ErrBlocklistInvalid, blocklistID)
	}
	return nil
}

const blocklistColumns = `id, title_id, release_key, title, protocol, indexer, infohash, reason, origin, state,
	imported_identity, imported_material, imported_result, imported_relationship, source_header, sealed_at, created_at, removed_at`

func scanBlocklist(row interface{ Scan(...any) error }) (BlocklistEntry, error) {
	var e BlocklistEntry
	var titleID, sealed, removed sql.NullInt64
	if err := row.Scan(&e.ID, &titleID, &e.ReleaseKey, &e.Title, &e.Protocol, &e.Indexer, &e.Infohash, &e.Reason,
		&e.Origin, &e.State, &e.ImportedIdentity, &e.ImportedMaterial, &e.ImportedResult, &e.ImportedRelationship,
		&e.SourceHeader, &sealed, &e.CreatedAt, &removed); err != nil {
		return BlocklistEntry{}, err
	}
	if titleID.Valid {
		v := titleID.Int64
		e.TitleID = &v
	}
	if sealed.Valid {
		v := sealed.Int64
		e.SealedAt = &v
	}
	if removed.Valid {
		v := removed.Int64
		e.RemovedAt = &v
	}
	return e, nil
}

// ListBlocklist returns one page of active entries in ascending id order with
// the active total and a further-page flag.
func ListBlocklist(ctx context.Context, tx *sql.Tx, after int64, limit int) ([]BlocklistEntry, int64, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > maxBlocklistPage {
		return nil, 0, false, fmt.Errorf("%w: limit", ErrBlocklistInvalid)
	}
	var total int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE state = 'active'`).Scan(&total); err != nil {
		return nil, 0, false, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+blocklistColumns+` FROM blocklist
		WHERE state = 'active' AND id > ? ORDER BY id LIMIT ?`, after, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = rows.Close() }()
	var out []BlocklistEntry
	for rows.Next() {
		e, err := scanBlocklist(rows)
		if err != nil {
			return nil, 0, false, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, false, err
	}
	more := false
	if len(out) > limit {
		out = out[:limit]
		more = true
	}
	return out, total, more, nil
}

// CountBlocklist counts active entries; removed rows stay out of ordinary pages.
func CountBlocklist(ctx context.Context, tx *sql.Tx) (int64, error) {
	var total int64
	err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM blocklist WHERE state = 'active'`).Scan(&total)
	return total, err
}

// MatchBlocklist returns active entries a matcher may skip for one title,
// protocol and indexer. Removed rows and other indexers never match.
func MatchBlocklist(ctx context.Context, tx *sql.Tx, title, protocol, indexer string, limit int) ([]BlocklistEntry, error) {
	if limit <= 0 || limit > maxBlocklistPage {
		limit = maxBlocklistPage
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+blocklistColumns+` FROM blocklist
		WHERE state = 'active' AND title = ? AND protocol = ? AND indexer = ? ORDER BY id LIMIT ?`,
		title, protocol, indexer, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []BlocklistEntry
	for rows.Next() {
		e, err := scanBlocklist(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MatchBlocklistInfohash returns the active entries that name one infohash a
// matcher may skip. Removed rows and other infohashes never match.
func MatchBlocklistInfohash(ctx context.Context, tx *sql.Tx, infohash string, limit int) ([]BlocklistEntry, error) {
	if infohash == "" {
		return nil, fmt.Errorf("%w: empty infohash", ErrBlocklistInvalid)
	}
	if limit <= 0 || limit > maxBlocklistPage {
		limit = maxBlocklistPage
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+blocklistColumns+` FROM blocklist
		WHERE state = 'active' AND infohash = ? ORDER BY id LIMIT ?`, infohash, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []BlocklistEntry
	for rows.Next() {
		e, err := scanBlocklist(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ReadImportedBlocklist returns one imported entry by source identity including
// a removed row, so a replay reads the retained identity and current lifecycle.
func ReadImportedBlocklist(ctx context.Context, tx *sql.Tx, importedIdentity string) (BlocklistEntry, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+blocklistColumns+` FROM blocklist WHERE imported_identity = ? AND origin = 'imported'`, importedIdentity)
	return scanBlocklist(row)
}

// RemoveBlocklistImported marks one imported entry removed without touching its
// immutable identity, material or result. A native row is refused.
func RemoveBlocklistImported(ctx context.Context, tx *sql.Tx, blocklistID int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE blocklist SET state = 'removed', removed_at = strftime('%s','now')
		WHERE id = ? AND origin = 'imported' AND state = 'active'`, blocklistID)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: no active imported row %d", ErrBlocklistInvalid, blocklistID)
	}
	return nil
}

// ReadBlocklistChunks reads the sealed fragments of one imported entry in
// ordinal order, each within the chunk bound.
func ReadBlocklistChunks(ctx context.Context, tx *sql.Tx, blocklistID int64) ([][]byte, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM blocklist_imported_chunk WHERE blocklist_id = ? ORDER BY ordinal`, blocklistID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out [][]byte
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if len(payload) > maxBlocklistChunkBytes {
			return nil, fmt.Errorf("%w: stored chunk exceeds its bound", ErrBlocklistInvalid)
		}
		out = append(out, payload)
	}
	return out, rows.Err()
}
