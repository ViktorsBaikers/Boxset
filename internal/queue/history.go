// Package queue owns the durable blocklist representation the matcher and the
// activity surfaces read. The migration owns the physical table; this file owns
// the typed model, its bounded codec, the native-versus-imported constraints and
// the bounded query closure. Runtime capture and the matcher engine belong to
// their later owners.
package queue

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/client"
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

// ErrBlocklistConflict refuses a replay whose material or mapping changed.
var ErrBlocklistConflict = errors.New("queue: blocklist conflict")

// ImportedBlocklistObservation is one source-only prohibition. The profile is
// the exact retained dictionary; a configured native indexer and release key are
// not requirements and are never fabricated from source row identities.
type ImportedBlocklistObservation struct {
	Origin        ImportedOrigin         `json:"origin"`
	Profile       *HistoryProfileBinding `json:"profile,omitempty"`
	TitleSourceID string                 `json:"titleSourceId,omitempty"`
	Reason        string                 `json:"reason"`
	Facts         ImportedReleaseFacts   `json:"facts"`
}

// ImportBlocklistInput is one trusted composition import. Recheck is the
// caller's current authority/source admission check in this same transaction.
type ImportBlocklistInput struct {
	Observation ImportedBlocklistObservation
	TitleID     *int64
	Recheck     func(ctx context.Context, tx *sql.Tx) error
}

type importedBlocklistMaterial struct {
	Version       string                 `json:"version"`
	Origin        ImportedOrigin         `json:"origin"`
	Profile       *HistoryProfileBinding `json:"profile,omitempty"`
	TitleSourceID string                 `json:"titleSourceId,omitempty"`
	Reason        string                 `json:"reason"`
	Facts         ImportedReleaseFacts   `json:"facts"`
}

// ImportedBlocklistIdentity is the stable source-event identity of one imported
// row. The source length prefixes the pair, so two different (source, sourceId)
// pairs can never encode to the same identity.
func ImportedBlocklistIdentity(o ImportedOrigin) (string, error) {
	if o.Source == "" || o.SourceID == "" {
		return "", fmt.Errorf("%w: source identity missing", ErrBlocklistInvalid)
	}
	if len(o.Source) > 64 || len(o.SourceID) > 128 {
		return "", fmt.Errorf("%w: source identity overbound", ErrBlocklistInvalid)
	}
	return strconv.Itoa(len(o.Source)) + ":" + o.Source + o.SourceID, nil
}

// ImportBlocklist writes one source-only prohibition or returns the identical
// retained row. A changed material, profile or title mapping under the same
// identity is a conflict; a removed row stays removed on replay.
func ImportBlocklist(ctx context.Context, tx *sql.Tx, in ImportBlocklistInput) (BlocklistEntry, error) {
	if in.Recheck == nil {
		return BlocklistEntry{}, fmt.Errorf("%w: import needs its current authority check", ErrBlocklistInvalid)
	}
	if err := in.Recheck(ctx, tx); err != nil {
		return BlocklistEntry{}, err
	}
	obs := in.Observation
	identity, err := ImportedBlocklistIdentity(obs.Origin)
	if err != nil {
		return BlocklistEntry{}, err
	}
	if obs.Reason == "" || len(obs.Reason) > 64 {
		return BlocklistEntry{}, fmt.Errorf("%w: imported reason", ErrBlocklistInvalid)
	}
	if obs.Facts.Protocol != "torrent" && obs.Facts.Protocol != "usenet" {
		// An unknown protocol is retained only by the owning source import; the
		// ordinary row cannot be active without one.
		return BlocklistEntry{}, fmt.Errorf("%w: imported protocol", ErrBlocklistInvalid)
	}
	title := strings.TrimSpace(obs.Facts.Title)
	if title == "" || len(title) > 512 {
		return BlocklistEntry{}, fmt.Errorf("%w: imported title", ErrBlocklistInvalid)
	}
	material, err := json.Marshal(importedBlocklistMaterial{
		Version: "imported_material_1", Origin: obs.Origin, Profile: obs.Profile,
		TitleSourceID: obs.TitleSourceID, Reason: obs.Reason, Facts: obs.Facts,
	})
	if err != nil || len(material) > maxBlocklistEntryBytes {
		return BlocklistEntry{}, fmt.Errorf("%w: imported material bound", ErrBlocklistInvalid)
	}
	header, err := json.Marshal(struct {
		Profile       *HistoryProfileBinding `json:"profile,omitempty"`
		Source        ImportedOrigin         `json:"source"`
		TitleSourceID string                 `json:"titleSourceId,omitempty"`
	}{Profile: obs.Profile, Source: obs.Origin, TitleSourceID: obs.TitleSourceID})
	if err != nil || len(header) > 65536 {
		return BlocklistEntry{}, fmt.Errorf("%w: imported header bound", ErrBlocklistInvalid)
	}
	result, err := json.Marshal(struct {
		Status        string `json:"status"`
		TitleSourceID string `json:"titleSourceId,omitempty"`
	}{Status: "accepted", TitleSourceID: obs.TitleSourceID})
	if err != nil {
		return BlocklistEntry{}, err
	}
	relationship := ""
	if in.TitleID != nil {
		body, err := json.Marshal(struct {
			TitleID int64 `json:"titleId"`
		}{TitleID: *in.TitleID})
		if err != nil {
			return BlocklistEntry{}, err
		}
		relationship = string(body)
	}

	if existing, err := ReadImportedBlocklist(ctx, tx, identity); err == nil {
		if err := compareImportedReplay(existing, in.TitleID, string(material), string(result), relationship, string(header)); err != nil {
			return BlocklistEntry{}, err
		}
		return existing, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return BlocklistEntry{}, err
	}
	var titleID sql.NullInt64
	if in.TitleID != nil {
		if *in.TitleID < 1 {
			return BlocklistEntry{}, fmt.Errorf("%w: title identity", ErrBlocklistInvalid)
		}
		titleID = sql.NullInt64{Int64: *in.TitleID, Valid: true}
	}
	releaseKey := "imported:" + identity
	if len(releaseKey) > 512 {
		sum := sha256.Sum256(material)
		releaseKey = "imported:" + hex.EncodeToString(sum[:])
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO blocklist
		(title_id, release_key, title, protocol, indexer, infohash, reason, origin, state,
		 imported_identity, imported_material, imported_result, imported_relationship, source_header, created_at)
		VALUES (?, ?, ?, ?, '', '', ?, 'imported', 'active', ?, ?, ?, ?, ?, strftime('%s','now'))`,
		titleID, releaseKey, title, obs.Facts.Protocol, obs.Reason, identity,
		string(material), string(result), relationship, string(header))
	if err != nil {
		if existing, lookup := ReadImportedBlocklist(ctx, tx, identity); lookup == nil {
			if conflict := compareImportedReplay(existing, in.TitleID, string(material), string(result), relationship, string(header)); conflict != nil {
				return BlocklistEntry{}, conflict
			}
			return existing, nil
		}
		return BlocklistEntry{}, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return BlocklistEntry{}, err
	}
	row := tx.QueryRowContext(ctx, `SELECT `+blocklistColumns+` FROM blocklist WHERE id = ?`, id)
	return scanBlocklist(row)
}

// compareImportedReplay refuses a replay whose complete accepted closure under
// the same identity changed: the title relationship, material, result and
// source header are all part of what the source event accepted.
func compareImportedReplay(existing BlocklistEntry, titleID *int64, material, result, relationship, header string) error {
	if existing.ImportedMaterial != material || existing.ImportedResult != result ||
		existing.ImportedRelationship != relationship || existing.SourceHeader != header {
		return fmt.Errorf("%w: imported acceptance changed", ErrBlocklistConflict)
	}
	switch {
	case existing.TitleID == nil && titleID != nil:
		return fmt.Errorf("%w: imported title relationship changed", ErrBlocklistConflict)
	case existing.TitleID != nil && titleID == nil:
		return fmt.Errorf("%w: imported title relationship changed", ErrBlocklistConflict)
	case existing.TitleID != nil && *existing.TitleID != *titleID:
		return fmt.Errorf("%w: imported title relationship changed", ErrBlocklistConflict)
	}
	return nil
}

// ImportedRemovalIdentity reports whether one retained row is an imported row
// whose current lifecycle is removed.
func ImportedRemovalIdentity(e BlocklistEntry) bool {
	return e.Origin == BlocklistImported && e.State == BlocklistRemoved
}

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

// History arms and the closed event vocabulary.
const (
	HistoryNativeOperation = "native_operation"
	HistoryImportedSource  = "imported_source"

	HistoryImported = "imported"
	HistoryIgnored  = "ignored"
	HistoryFailed   = "failed"
)

// History bounds. The body is the complete generic imported representation; a
// row never truncates it to fit a page.
const (
	maxHistoryBodyBytes = 1 << 20
	maxHistoryMappings  = 500
	maxHistoryPage      = 500
)

// ErrHistoryInvalid refuses a malformed history row.
var ErrHistoryInvalid = errors.New("queue: invalid history entry")

// ErrHistoryConflict refuses a second event with the same identity but
// different material facts, profile or mappings.
var ErrHistoryConflict = errors.New("queue: history conflict")

// Provenance is the source attribution one imported fact retains. Times and
// hashes are evidence, never part of the dedupe identity.
type Provenance struct {
	Owner          string `json:"owner"`
	Source         string `json:"source"`
	SourceID       string `json:"sourceId,omitempty"`
	SourceRevision string `json:"sourceRevision,omitempty"`
	InputSHA256    string `json:"inputSha256,omitempty"`
	ObservedAt     int64  `json:"observedAt,omitempty"`
}

// HistoryProfileBinding is the retained source dictionary a fact came from.
type HistoryProfileBinding struct {
	ID             string     `json:"id"`
	Revision       int64      `json:"revision"`
	Family         string     `json:"family"`
	Representation string     `json:"representation"`
	ContractDigest string     `json:"contractDigest"`
	Provenance     Provenance `json:"provenance"`
}

// ImportedOrigin is the source event identity. Two decodes of the same event
// share Origin.Source and Origin.SourceID regardless of decode time.
type ImportedOrigin struct {
	Source         string `json:"source"`
	SourceID       string `json:"sourceId"`
	SourceRevision string `json:"sourceRevision,omitempty"`
	ProvenanceHash string `json:"provenanceHash,omitempty"`
}

// ImportedReleaseFacts is the complete release-side detail a history row keeps.
type ImportedReleaseFacts struct {
	Title        string `json:"title"`
	Year         int    `json:"year,omitempty"`
	Quality      string `json:"quality,omitempty"`
	Source       string `json:"source,omitempty"`
	Codec        string `json:"codec,omitempty"`
	ReleaseGroup string `json:"releaseGroup,omitempty"`
	IndexerName  string `json:"indexerName,omitempty"`
	Protocol     string `json:"protocol,omitempty"`
	SizeBytes    int64  `json:"sizeBytes,omitempty"`
	Language     string `json:"language,omitempty"`
}

// ImportedDownloadFacts is the complete client-side detail a history row keeps.
type ImportedDownloadFacts struct {
	Client        string `json:"client"`
	ClientItemID  string `json:"clientItemId,omitempty"`
	Category      string `json:"category,omitempty"`
	CompletedAt   int64  `json:"completedAt,omitempty"`
	ContentPath   string `json:"contentPath,omitempty"`
	SizeBytes     int64  `json:"sizeBytes,omitempty"`
	DownloadBytes int64  `json:"downloadBytes,omitempty"`
}

// ImportedMapping is one plural title/episode/part/file link. A Movie history
// row carries no mappings; the generic shape retains every Series link.
type ImportedMapping struct {
	EpisodeID      *int64 `json:"episodeId,omitempty"`
	RequiredPartID *int64 `json:"requiredPartId,omitempty"`
	FilePath       string `json:"filePath,omitempty"`
	Evidence       string `json:"evidence,omitempty"`
}

// ImportedDetail is the complete generic imported body. Outcome and Reason are
// part of the body so an ignored event stays visible without a work.
type ImportedDetail struct {
	Origin         ImportedOrigin         `json:"origin"`
	Release        ImportedReleaseFacts   `json:"release"`
	Download       ImportedDownloadFacts  `json:"download"`
	Mappings       []ImportedMapping      `json:"mappings"`
	Profile        *HistoryProfileBinding `json:"profile,omitempty"`
	RetentionRoute string                 `json:"retentionRoute,omitempty"`
	RetainedNulls  []string               `json:"retainedNulls,omitempty"`
	Outcome        string                 `json:"outcome,omitempty"`
	Reason         string                 `json:"reason,omitempty"`
}

// HistoryEntry is one durable activity row. An imported row keeps the complete
// generic detail; a native row names its own operation. WorkID is nullable so
// an ignored event stays visible without a fabricated work.
type HistoryEntry struct {
	ID                int64                  `json:"id"`
	Kind              string                 `json:"kind"`
	TitleID           int64                  `json:"titleId"`
	SlotID            *int64                 `json:"slotId,omitempty"`
	EpisodeID         *int64                 `json:"episodeId,omitempty"`
	RequiredPartID    *int64                 `json:"requiredPartId,omitempty"`
	NativeOperationID *int64                 `json:"nativeOperationId,omitempty"`
	WorkID            *int64                 `json:"workId,omitempty"`
	ImportedIdentity  string                 `json:"importedIdentity,omitempty"`
	ImportedMaterial  string                 `json:"importedMaterial,omitempty"`
	EventKey          string                 `json:"eventKey"`
	EventTime         int64                  `json:"eventTime"`
	ObservedAt        int64                  `json:"observedAt"`
	SourceHeader      string                 `json:"sourceHeader,omitempty"`
	IndexerName       *string                `json:"indexerName,omitempty"`
	Profile           *HistoryProfileBinding `json:"profile,omitempty"`
	RetentionRoute    string                 `json:"retentionRoute,omitempty"`
	RetainedNulls     []string               `json:"retainedNulls,omitempty"`
	Outcome           string                 `json:"outcome"`
	Reason            string                 `json:"reason,omitempty"`
	Detail            ImportedDetail         `json:"detail"`
	CreatedAt         int64                  `json:"createdAt"`
}

// ValidateHistory checks the native/imported arms and every bound before a
// write or after a decode.
func ValidateHistory(e HistoryEntry) error {
	if e.TitleID < 1 || e.EventTime <= 0 {
		return fmt.Errorf("%w: title and event time", ErrHistoryInvalid)
	}
	switch e.Kind {
	case HistoryNativeOperation:
		if e.NativeOperationID == nil || *e.NativeOperationID < 1 {
			return fmt.Errorf("%w: native row needs its operation", ErrHistoryInvalid)
		}
		if e.ImportedIdentity != "" || e.ImportedMaterial != "" {
			return fmt.Errorf("%w: native row carries imported identity", ErrHistoryInvalid)
		}
	case HistoryImportedSource:
		if e.ImportedIdentity == "" || e.ImportedMaterial == "" {
			return fmt.Errorf("%w: imported row needs identity and material", ErrHistoryInvalid)
		}
		if e.NativeOperationID != nil {
			return fmt.Errorf("%w: imported row carries a native operation", ErrHistoryInvalid)
		}
		if e.Detail.Origin.Source == "" || e.Detail.Origin.SourceID == "" {
			return fmt.Errorf("%w: imported detail needs its origin", ErrHistoryInvalid)
		}
		if len(e.Detail.Mappings) > maxHistoryMappings {
			return fmt.Errorf("%w: mapping bound", ErrHistoryInvalid)
		}
		for _, mapping := range e.Detail.Mappings {
			if (mapping.EpisodeID == nil) != (mapping.RequiredPartID == nil) {
				return fmt.Errorf("%w: a mapping names both episode and part or neither", ErrHistoryInvalid)
			}
		}
	default:
		return fmt.Errorf("%w: kind %q", ErrHistoryInvalid, e.Kind)
	}
	switch e.Outcome {
	case HistoryImported, HistoryIgnored, HistoryFailed:
	default:
		return fmt.Errorf("%w: outcome %q", ErrHistoryInvalid, e.Outcome)
	}
	if len(e.SourceHeader) > maxBlocklistChunkBytes {
		return fmt.Errorf("%w: source header bound", ErrHistoryInvalid)
	}
	if len(e.Reason) > 64 || len(e.RetentionRoute) > 64 || len(e.ImportedIdentity) > 256 || len(e.ImportedMaterial) > 256 {
		return fmt.Errorf("%w: field bound", ErrHistoryInvalid)
	}
	return nil
}

// historyEventKey is the canonical dedupe identity: the native operation or the
// imported source event. Observation time and provenance never form the key.
func historyEventKey(e HistoryEntry) (string, error) {
	if e.Kind == HistoryNativeOperation && e.NativeOperationID != nil {
		return fmt.Sprintf("native:%d", *e.NativeOperationID), nil
	}
	if e.ImportedIdentity != "" {
		return "imported:" + e.ImportedIdentity, nil
	}
	return "", fmt.Errorf("%w: event identity", ErrHistoryInvalid)
}

// canonicalHistoryBody compares the retained material facts while intentionally
// excluding decode time and acquisition attribution.
func canonicalHistoryBody(e HistoryEntry) (string, error) {
	body, err := json.Marshal(struct {
		TitleID        int64                  `json:"titleId"`
		SlotID         *int64                 `json:"slotId,omitempty"`
		EpisodeID      *int64                 `json:"episodeId,omitempty"`
		RequiredPartID *int64                 `json:"requiredPartId,omitempty"`
		Material       string                 `json:"material"`
		Outcome        string                 `json:"outcome"`
		Reason         string                 `json:"reason,omitempty"`
		Release        ImportedReleaseFacts   `json:"release"`
		Mappings       []ImportedMapping      `json:"mappings"`
		Profile        *HistoryProfileBinding `json:"profile,omitempty"`
		Retention      string                 `json:"retention"`
		Nulls          []string               `json:"nulls,omitempty"`
	}{e.TitleID, e.SlotID, e.EpisodeID, e.RequiredPartID, e.ImportedMaterial, e.Outcome, e.Reason,
		e.Detail.Release, e.Detail.Mappings, e.Profile, e.RetentionRoute, e.RetainedNulls})
	if err != nil {
		return "", err
	}
	if len(body) > maxHistoryBodyBytes {
		return "", fmt.Errorf("%w: body bound", ErrHistoryInvalid)
	}
	return string(body), nil
}

func nilIfEmpty(value string) any {
	if value == "" {
		return nil
	}
	return value
}

const historyColumns = `id, kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
	imported_identity, imported_material, event_key, event_time, observed_at, source_header,
	indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at`

func scanHistory(row interface{ Scan(...any) error }) (HistoryEntry, error) {
	var e HistoryEntry
	var slot, episode, part, native sql.NullInt64
	var indexer, profile, nulls sql.NullString
	var detail string
	if err := row.Scan(&e.ID, &e.Kind, &e.TitleID, &slot, &episode, &part, &native,
		&e.ImportedIdentity, &e.ImportedMaterial, &e.EventKey, &e.EventTime, &e.ObservedAt,
		&e.SourceHeader, &indexer, &profile, &e.RetentionRoute, &nulls, &detail, &e.CreatedAt); err != nil {
		return HistoryEntry{}, err
	}
	e.SlotID = intPtr(slot)
	e.EpisodeID = intPtr(episode)
	e.RequiredPartID = intPtr(part)
	e.NativeOperationID = intPtr(native)
	if indexer.Valid {
		v := indexer.String
		e.IndexerName = &v
	}
	if profile.Valid {
		var binding HistoryProfileBinding
		if err := json.Unmarshal([]byte(profile.String), &binding); err != nil {
			return HistoryEntry{}, fmt.Errorf("%w: stored profile binding", ErrHistoryInvalid)
		}
		e.Profile = &binding
	}
	if nulls.Valid {
		if err := json.Unmarshal([]byte(nulls.String), &e.RetainedNulls); err != nil {
			return HistoryEntry{}, fmt.Errorf("%w: stored retained nulls", ErrHistoryInvalid)
		}
	}
	if err := json.Unmarshal([]byte(detail), &e.Detail); err != nil {
		return HistoryEntry{}, fmt.Errorf("%w: stored detail", ErrHistoryInvalid)
	}
	e.RetentionRoute = e.Detail.RetentionRoute
	switch e.Kind {
	case HistoryImportedSource:
		e.Outcome = e.Detail.Outcome
		e.Reason = e.Detail.Reason
	default:
		e.Outcome = e.Detail.Outcome
		e.Reason = e.Detail.Reason
		// Native rows carry their outcome in the stored detail (a failed
		// execution is not an import); rows written before the detail
		// carried one keep the imported default.
		e.Outcome = e.Detail.Outcome
		if e.Outcome == "" {
			e.Outcome = HistoryImported
		}
	}
	return e, nil
}

// normalizeHistory keeps the top-level retained facts and the complete detail
// body in one spelling. A caller may set the profile or indexer only on either
// side; the other is filled. Two different values are a conflict, never a
// silent pick.
func normalizeHistory(e HistoryEntry) (HistoryEntry, error) {
	switch {
	case e.Profile == nil && e.Detail.Profile != nil:
		e.Profile = e.Detail.Profile
	case e.Profile != nil && e.Detail.Profile == nil:
		e.Detail.Profile = e.Profile
	case e.Profile != nil && e.Detail.Profile != nil && *e.Profile != *e.Detail.Profile:
		return HistoryEntry{}, fmt.Errorf("%w: profile binding differs between row and detail", ErrHistoryConflict)
	}
	switch {
	case e.IndexerName == nil && e.Detail.Release.IndexerName != "":
		name := e.Detail.Release.IndexerName
		e.IndexerName = &name
	case e.IndexerName != nil && e.Detail.Release.IndexerName == "":
		e.Detail.Release.IndexerName = *e.IndexerName
	case e.IndexerName != nil && e.Detail.Release.IndexerName != *e.IndexerName:
		return HistoryEntry{}, fmt.Errorf("%w: indexer differs between row and detail", ErrHistoryConflict)
	}
	return e, nil
}

// ImportHistory inserts one event or returns the identical already-retained
// row. The same source event at a later observed time converges; a genuine
// material, profile or mapping sibling is a conflict, never a second row.
func ImportHistory(ctx context.Context, tx *sql.Tx, e HistoryEntry) (int64, error) {
	e, err := normalizeHistory(e)
	if err != nil {
		return 0, err
	}
	if err := ValidateHistory(e); err != nil {
		return 0, err
	}
	key, err := historyEventKey(e)
	if err != nil {
		return 0, err
	}
	e.EventKey = key
	body, err := json.Marshal(e.Detail)
	if err != nil {
		return 0, err
	}
	if len(body) > maxHistoryBodyBytes {
		return 0, fmt.Errorf("%w: body bound", ErrHistoryInvalid)
	}
	if err := ensureTitle(ctx, tx, e.TitleID); err != nil {
		return 0, err
	}
	var existingID int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM download_history WHERE event_key = ?`, key).Scan(&existingID)
	if err == nil {
		existing, err := getHistory(ctx, tx, existingID)
		if err != nil {
			return 0, err
		}
		want, err := canonicalHistoryBody(e)
		if err != nil {
			return 0, err
		}
		got, err := canonicalHistoryBody(existing)
		if err != nil {
			return 0, err
		}
		if want != got {
			return 0, fmt.Errorf("%w: same event identity with different facts", ErrHistoryConflict)
		}
		return existingID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var slot, episode, part, native any
	if e.SlotID != nil {
		slot = *e.SlotID
	}
	if e.EpisodeID != nil {
		episode = *e.EpisodeID
	}
	if e.RequiredPartID != nil {
		part = *e.RequiredPartID
	}
	if e.NativeOperationID != nil {
		native = *e.NativeOperationID
	}
	var profile, nulls any
	if e.Profile != nil {
		encoded, err := json.Marshal(e.Profile)
		if err != nil {
			return 0, err
		}
		profile = string(encoded)
	}
	if len(e.RetainedNulls) > 0 {
		encoded, err := json.Marshal(e.RetainedNulls)
		if err != nil {
			return 0, err
		}
		nulls = string(encoded)
	}
	// The stored detail keeps the complete body, including the outcome the
	// activity surface reads.
	e.Detail.Outcome = e.Outcome
	e.Detail.Reason = e.Reason
	e.Detail.RetentionRoute = e.RetentionRoute
	e.Detail.RetainedNulls = e.RetainedNulls
	body, err = json.Marshal(e.Detail)
	if err != nil {
		return 0, err
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO download_history
		(kind, title_id, slot_id, episode_id, required_part_id, native_operation_id,
		 imported_identity, imported_material, event_key, event_time, observed_at, source_header,
		 indexer_name, source_profile_binding, retention_route, retained_nulls, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		e.Kind, e.TitleID, slot, episode, part, native, e.ImportedIdentity, e.ImportedMaterial,
		key, e.EventTime, e.ObservedAt, e.SourceHeader, nilIfEmpty(e.Detail.Release.IndexerName),
		profile, e.RetentionRoute, nulls, string(body), e.EventTime)
	if err != nil {
		return 0, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	for ordinal, mapping := range e.Detail.Mappings {
		var mappingEpisode, mappingPart any
		if mapping.EpisodeID != nil {
			mappingEpisode = *mapping.EpisodeID
		}
		if mapping.RequiredPartID != nil {
			mappingPart = *mapping.RequiredPartID
		}
		var mappingTitle any
		if mapping.EpisodeID != nil {
			mappingTitle = e.TitleID
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download_history_mapping
			(history_id, ordinal, title_id, episode_id, required_part_id, file_path, evidence)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, id, ordinal, mappingTitle, mappingEpisode, mappingPart, mapping.FilePath, mapping.Evidence); err != nil {
			return 0, err
		}
	}
	return id, nil
}

func ensureTitle(ctx context.Context, tx *sql.Tx, titleID int64) error {
	var one int64
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM title WHERE id = ?`, titleID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: unknown title %d", ErrHistoryInvalid, titleID)
	}
	return err
}

func getHistory(ctx context.Context, tx *sql.Tx, id int64) (HistoryEntry, error) {
	row := tx.QueryRowContext(ctx, `SELECT `+historyColumns+` FROM download_history WHERE id = ?`, id)
	return scanHistory(row)
}

// GetHistory reads one row by id and completes its plural mappings.
func GetHistory(ctx context.Context, tx *sql.Tx, id int64) (HistoryEntry, error) {
	e, err := getHistory(ctx, tx, id)
	if err != nil {
		return HistoryEntry{}, err
	}
	mappings, err := listHistoryMappings(ctx, tx, id)
	if err != nil {
		return HistoryEntry{}, err
	}
	e.Detail.Mappings = mappings
	return e, nil
}

func listHistoryMappings(ctx context.Context, tx *sql.Tx, id int64) ([]ImportedMapping, error) {
	rows, err := tx.QueryContext(ctx, `SELECT episode_id, required_part_id, file_path, evidence
		FROM download_history_mapping WHERE history_id = ? ORDER BY ordinal`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []ImportedMapping
	for rows.Next() {
		var mapping ImportedMapping
		var episode, part sql.NullInt64
		if err := rows.Scan(&episode, &part, &mapping.FilePath, &mapping.Evidence); err != nil {
			return nil, err
		}
		mapping.EpisodeID = intPtr(episode)
		mapping.RequiredPartID = intPtr(part)
		out = append(out, mapping)
	}
	return out, rows.Err()
}

// HistoryQuery is one keyset page request. TitleID narrows to one title;
// AfterID pages forward; BeforeTime/BeforeID page backward through the seek
// index the history view reads.
type HistoryQuery struct {
	TitleID    int64
	AfterID    int64
	BeforeTime int64
	BeforeID   int64
	Limit      int
}

// HistoryPage is one page and its further flag.
type HistoryPage struct {
	Items []HistoryEntry `json:"items"`
	More  bool           `json:"more"`
	Total int64          `json:"total"`
}

// ListHistory returns one keyset page. A title filter never leaks another
// title's rows.
func ListHistory(ctx context.Context, tx *sql.Tx, q HistoryQuery) (HistoryPage, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > maxHistoryPage {
		return HistoryPage{}, fmt.Errorf("%w: page limit", ErrHistoryInvalid)
	}
	var total int64
	if q.TitleID > 0 {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_history WHERE title_id = ? AND imported_identity NOT LIKE 'quality-original:%'`, q.TitleID).Scan(&total); err != nil {
			return HistoryPage{}, err
		}
	} else if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_history WHERE imported_identity NOT LIKE 'quality-original:%'`).Scan(&total); err != nil {
		return HistoryPage{}, err
	}
	var rows *sql.Rows
	var err error
	switch {
	case q.TitleID > 0 && q.BeforeTime > 0:
		rows, err = tx.QueryContext(ctx, `SELECT `+historyColumns+` FROM download_history
			WHERE title_id = ? AND imported_identity NOT LIKE 'quality-original:%' AND (event_time, id) < (?, ?) ORDER BY event_time DESC, id DESC LIMIT ?`,
			q.TitleID, q.BeforeTime, q.BeforeID, limit+1)
	case q.TitleID > 0:
		rows, err = tx.QueryContext(ctx, `SELECT `+historyColumns+` FROM download_history
			WHERE title_id = ? AND imported_identity NOT LIKE 'quality-original:%' AND id > ? ORDER BY id LIMIT ?`, q.TitleID, q.AfterID, limit+1)
	case q.BeforeTime > 0:
		rows, err = tx.QueryContext(ctx, `SELECT `+historyColumns+` FROM download_history
			WHERE imported_identity NOT LIKE 'quality-original:%' AND (event_time, id) < (?, ?) ORDER BY event_time DESC, id DESC LIMIT ?`,
			q.BeforeTime, q.BeforeID, limit+1)
	default:
		rows, err = tx.QueryContext(ctx, `SELECT `+historyColumns+` FROM download_history
			WHERE imported_identity NOT LIKE 'quality-original:%' AND id > ? ORDER BY id LIMIT ?`, q.AfterID, limit+1)
	}
	if err != nil {
		return HistoryPage{}, err
	}
	defer func() { _ = rows.Close() }()
	page := HistoryPage{Total: total}
	for rows.Next() {
		e, err := scanHistory(rows)
		if err != nil {
			return HistoryPage{}, err
		}
		page.Items = append(page.Items, e)
	}
	if err := rows.Err(); err != nil {
		return HistoryPage{}, err
	}
	if len(page.Items) > limit {
		page.Items = page.Items[:limit]
		page.More = true
	}
	for i := range page.Items {
		mappings, err := listHistoryMappings(ctx, tx, page.Items[i].ID)
		if err != nil {
			return HistoryPage{}, err
		}
		page.Items[i].Detail.Mappings = mappings
	}
	return page, nil
}

// History is the queue service read of one history page.
func (m *Machine) History(ctx context.Context, q HistoryQuery) (HistoryPage, error) {
	var page HistoryPage
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		page, err = ListHistory(ctx, tx, q)
		return err
	})
	return page, err
}

// BlocklistPage is one active blocklist page.
type BlocklistPage struct {
	Items []BlocklistEntry `json:"items"`
	Total int64            `json:"total"`
	More  bool             `json:"more"`
}

// Blocklist is the queue service read of one active blocklist page.
func (m *Machine) Blocklist(ctx context.Context, after int64, limit int) (BlocklistPage, error) {
	if limit <= 0 {
		limit = 50
	}
	var page BlocklistPage
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		items, total, more, err := ListBlocklist(ctx, tx, after, limit)
		if err != nil {
			return err
		}
		page = BlocklistPage{Items: items, Total: total, More: more}
		return nil
	})
	return page, err
}

// QueuePage is one tracked item page plus the restored items no tracked row
// owns. The review rows carry no title or slot: the client's own observation is
// all that is known until an operator resolves it.
type QueuePage struct {
	Items       []QueueItem         `json:"items"`
	Review      []QueueReview       `json:"review,omitempty"`
	Total       int64               `json:"total"`
	More        bool                `json:"more"`
	ReviewTotal int64               `json:"reviewTotal"`
	ReviewMore  bool                `json:"reviewMore"`
	ReviewNext  int64               `json:"reviewNext,omitempty"`
	Handoffs    []HandoffProjection `json:"handoffs,omitempty"`
	HandoffMore bool                `json:"handoffMore,omitempty"`
	Cleanups    []CleanupProjection `json:"cleanups,omitempty"`
}

// CleanupProjection is one completed work's typed cleanup consequence: the
// waiting variant carries its durable intent with a NULL removal, the
// clientless variant carries no intent at all. A completed work completed
// before this projection existed (no intent, but a tracked item) surfaces
// as waiting with no intent id rather than being hidden.
type CleanupProjection struct {
	SelectedWorkID     int64  `json:"selectedWorkId"`
	Variant            string `json:"variant"`
	State              string `json:"state,omitempty"`
	CleanupIntentID    *int64 `json:"cleanupIntentId,omitempty"`
	RemovalOperationID *int64 `json:"removalOperationId,omitempty"`
	ProducerDigest     string `json:"producerDigest,omitempty"`
}

// HandoffProjection is the redacted current view of one local handoff: its
// state and age, never a watch path, URI or remote item claim.
type HandoffProjection struct {
	ID              int64  `json:"id"`
	ClientID        string `json:"clientId"`
	Kind            string `json:"kind"`
	State           string `json:"state"`
	DownstreamState string `json:"downstreamState"`
	Reason          string `json:"reason,omitempty"`
	ObjectCount     int64  `json:"objectCount"`
	AgeSeconds      int64  `json:"ageSeconds"`
	CreatedAt       int64  `json:"createdAt"`
}

// QueueReview is one restored client item surfaced for review.
type QueueReview struct {
	ClientID  string `json:"clientId"`
	ItemID    string `json:"itemId"`
	State     string `json:"state"`
	Code      string `json:"code"`
	Reason    string `json:"reason,omitempty"`
	Review    bool   `json:"review"`
	Reconcile bool   `json:"reconcile"`
}

// UntrackedObservationPage is one cursor page of the restored review population
// plus its full total, so a caller surfaces rows past the first bounded read.
type UntrackedObservationPage struct {
	Observations []client.ItemObservation
	Cursor       int64
	Total        int64
	More         bool
}

// UntrackedObservations reads one cursor page of the latest observation of every
// client item the restored queue never tracked. A removed client item is not a
// review task. Cursor names the last observation of the page for the next read.
func (m *Machine) UntrackedObservations(ctx context.Context, afterID int64, limit int) (UntrackedObservationPage, error) {
	return m.untrackedObservations(ctx, afterID, limit, false)
}

// EnabledUntrackedObservations reads one cursor page of latest observations for
// client items the restored queue never tracked, restricted to configured
// clients that are enabled. Reconciliation never builds a driver for a disabled
// client. The returned cursor is the last observation id of the page, so a
// caller drains every page instead of stopping at the first bounded read.
func (m *Machine) EnabledUntrackedObservations(ctx context.Context, afterID int64, limit int) ([]client.ItemObservation, int64, error) {
	page, err := m.untrackedObservations(ctx, afterID, limit, true)
	return page.Observations, page.Cursor, err
}

func (m *Machine) untrackedObservations(ctx context.Context, afterID int64, limit int, enabledOnly bool) (UntrackedObservationPage, error) {
	var page UntrackedObservationPage
	if limit <= 0 {
		limit = 50
	}
	if limit > maxBlocklistPage {
		limit = maxBlocklistPage
	}
	if afterID < 0 {
		afterID = 0
	}
	enabled := ""
	if enabledOnly {
		enabled = " AND EXISTS (SELECT 1 FROM client_config c WHERE c.id = o.client_id AND c.enabled = 1)"
	}
	const from = `FROM download_observation o
		JOIN (SELECT client_id, item_id, MAX(id) AS id FROM download_observation GROUP BY client_id, item_id) latest
			ON latest.id = o.id
		WHERE o.state <> 'removed'
		  AND NOT EXISTS (SELECT 1 FROM download_item d WHERE d.client_id = o.client_id AND d.item_id = o.item_id)`
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) `+from+enabled).Scan(&page.Total); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT o.id, o.client_id, o.item_id, o.state, o.reason `+
			from+enabled+` AND o.id > ? ORDER BY o.id LIMIT ?`, afterID, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var ids []int64
		for rows.Next() {
			var id int64
			var observation client.ItemObservation
			var state string
			if err := rows.Scan(&id, &observation.ClientID, &observation.ItemID, &state, &observation.Reason); err != nil {
				return err
			}
			observation.State = client.ItemState(state)
			ids = append(ids, id)
			page.Observations = append(page.Observations, observation)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(page.Observations) > limit {
			page.Observations = page.Observations[:limit]
			page.More = true
		}
		if len(page.Observations) > 0 {
			page.Cursor = ids[len(page.Observations)-1]
		}
		return nil
	})
	return page, err
}

// Handoffs reads one keyset page of redacted handoff projections with
// ages computed against the machine clock.
func (m *Machine) Handoffs(ctx context.Context, after int64, limit int) ([]HandoffProjection, bool, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		return nil, false, fmt.Errorf("%w: page limit", ErrObservationInvalid)
	}
	var out []HandoffProjection
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, client_id, kind, state, downstream_state, reason, object_count, created_at
			FROM handoff WHERE id > ? ORDER BY id LIMIT ?`, after, limit+1)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var p HandoffProjection
			if err := rows.Scan(&p.ID, &p.ClientID, &p.Kind, &p.State, &p.DownstreamState, &p.Reason, &p.ObjectCount, &p.CreatedAt); err != nil {
				return err
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, false, err
	}
	more := false
	if len(out) > limit {
		out = out[:limit]
		more = true
	}
	now := m.now()
	for i := range out {
		if age := now - out[i].CreatedAt; age > 0 {
			out[i].AgeSeconds = age
		}
	}
	return out, more, nil
}

// Cleanups reads the typed cleanup consequence of completed works, bounded
// by the same page limit. Clientless works (no tracked item) report the
// no_client_cleanup variant; client-backed works join their waiting intent.
func (m *Machine) Cleanups(ctx context.Context, limit int) ([]CleanupProjection, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	var out []CleanupProjection
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT w.id,
			CASE WHEN d.id IS NULL THEN 'no_client_cleanup' ELSE 'waiting' END,
			COALESCE(i.state, ''), i.id, i.removal_operation_id, COALESCE(i.producer_digest, '')
			FROM selected_work w
			LEFT JOIN download_item d ON d.selected_work_id = w.id
			LEFT JOIN client_cleanup_intent i ON i.branch = 'completed' AND i.completion_id = w.id AND i.item_record_id = d.id
			WHERE w.state = 'completed' ORDER BY w.id LIMIT ?`, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var p CleanupProjection
			var intent, removal sql.NullInt64
			if err := rows.Scan(&p.SelectedWorkID, &p.Variant, &p.State, &intent, &removal, &p.ProducerDigest); err != nil {
				return err
			}
			p.CleanupIntentID = intPtr(intent)
			p.RemovalOperationID = intPtr(removal)
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, err
}

// Queue is the queue service read of one tracked item page.
func (m *Machine) Queue(ctx context.Context, after int64, limit int) (QueuePage, error) {
	items, total, more, err := m.ListItems(ctx, after, limit)
	if err != nil {
		return QueuePage{}, err
	}
	handoffs, handoffMore, err := m.Handoffs(ctx, 0, limit)
	if err != nil {
		return QueuePage{}, err
	}
	cleanups, err := m.Cleanups(ctx, limit)
	if err != nil {
		return QueuePage{}, err
	}
	return QueuePage{Items: items, Total: total, More: more, Handoffs: handoffs, HandoffMore: handoffMore, Cleanups: cleanups}, nil
}
