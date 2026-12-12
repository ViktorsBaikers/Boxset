package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

// sourceFacts is the stored source state one publication is fenced by. The
// publisher captures it before any fetch and compares it again under the
// activation writer.
type sourceFacts struct {
	TitleRevision int64
	MetadataID    string
	PosterPath    string
	// BackdropPath is the stored backdrop representation. No column carries
	// it in this schema yet, so the read leaves it empty and backdrop
	// publication stays pending until the parent metadata schema lands
	// the fact; the field exists so candidate selection is fact-driven
	// the moment that column exists, never poster-derived.
	BackdropPath   string
	SourceRevision string
	ClearEpoch     int64
}

// generationRow is one stored final generation and its current pointer.
type generationRow struct {
	ID            int64
	TitleID       int64
	Kind          Kind
	Generation    int64
	Source        DescriptorSource
	SourcePath    string
	SourceSHA256  string
	SourceWidth   int
	RecipeVersion uint32
	ClearEpoch    int64
	Revision      int64
	Variants      []variantRow
}

// variantRow is one verified output of a generation.
type variantRow struct {
	Ordinal       int
	Width         uint32
	Height        uint32
	Codec         Codec
	RecipeVersion uint32
	ContentSHA256 string
	RelativePath  string
	ByteSize      int64
}

// temporaryRow is one short-lived provider JPEG identity.
type temporaryRow struct {
	TitleID       int64
	Kind          Kind
	ContentSHA256 string
	Source        DescriptorSource
	SourcePath    string
	ClearEpoch    int64
	Width         uint32
	Height        uint32
	RelativePath  string
	ByteSize      int64
	Revision      int64
	ExpiresAt     int64
}

type publicationRecord struct {
	TitleID       int64
	Kind          Kind
	Generation    int64
	Source        DescriptorSource
	SourcePath    string
	SourceSHA256  string
	SourceWidth   int
	RecipeVersion uint32
	ClearEpoch    int64
	Variants      []variantRow
}

// readSourceFacts reads the title projection and the clear fence in one read.
func (p *Publisher) readSourceFacts(ctx context.Context, titleID int64) (sourceFacts, error) {
	var facts sourceFacts
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		return readSourceFactsTx(ctx, tx, titleID, &facts)
	})
	if err != nil {
		return sourceFacts{}, err
	}
	return facts, nil
}

func readSourceFactsTx(ctx context.Context, tx *sql.Tx, titleID int64, facts *sourceFacts) error {
	err := tx.QueryRowContext(ctx, `SELECT t.revision, COALESCE(t.metadata_id, ''), t.poster_path,
			COALESCE((SELECT source_revision FROM metadata_movie_observation
				WHERE title_id = t.id ORDER BY id DESC LIMIT 1), ''),
			e.epoch
		FROM title t, artwork_clear_epoch e
		WHERE t.id = ? AND t.kind = 'movie' AND e.id = 1`, titleID).
		Scan(&facts.TitleRevision, &facts.MetadataID, &facts.PosterPath, &facts.SourceRevision, &facts.ClearEpoch)
	if errors.Is(err, sql.ErrNoRows) {
		return &ArtworkError{Reason: ReasonArtworkNotFound}
	}
	return err
}

// readCurrent reads the served generation of a title and kind, or false when
// none was activated.
func (p *Publisher) readCurrent(ctx context.Context, titleID int64, kind Kind) (generationRow, bool, error) {
	var row generationRow
	found := false
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		row, found, err = readCurrentTx(ctx, tx, titleID, kind)
		return err
	})
	return row, found, err
}

func readCurrentTx(ctx context.Context, tx *sql.Tx, titleID int64, kind Kind) (generationRow, bool, error) {
	var row generationRow
	var kindName string
	err := tx.QueryRowContext(ctx, `SELECT g.id, g.title_id, g.kind, g.generation,
			g.source_provider, g.source_id, g.source_revision, g.source_path, g.source_sha256,
			g.source_width, g.recipe_version, g.clear_epoch, c.revision
		FROM artwork_current c JOIN artwork_generation g ON g.id = c.generation_id
		WHERE c.title_id = ? AND c.kind = ?`, titleID, KindName(kind)).
		Scan(&row.ID, &row.TitleID, &kindName, &row.Generation,
			&row.Source.Provider, &row.Source.ProviderID, &row.Source.SourceRevision,
			&row.SourcePath, &row.SourceSHA256, &row.SourceWidth, &row.RecipeVersion,
			&row.ClearEpoch, &row.Revision)
	if err == nil {
		row.Kind, _ = ParseKind(kindName)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return generationRow{}, false, nil
	}
	if err != nil {
		return generationRow{}, false, err
	}
	variants, err := readVariantsTx(ctx, tx, row.ID)
	if err != nil {
		return generationRow{}, false, err
	}
	row.Variants = variants
	return row, true, nil
}

func readVariantsTx(ctx context.Context, tx *sql.Tx, generationID int64) ([]variantRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT ordinal, width, height, codec, recipe_version,
			content_sha256, relative_path, byte_size
		FROM artwork_variant WHERE generation_id = ? ORDER BY ordinal`, generationID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []variantRow
	for rows.Next() {
		var v variantRow
		var codec string
		if err := rows.Scan(&v.Ordinal, &v.Width, &v.Height, &codec, &v.RecipeVersion,
			&v.ContentSHA256, &v.RelativePath, &v.ByteSize); err != nil {
			return nil, err
		}
		v.Codec = codecFromName(codec)
		out = append(out, v)
	}
	return out, rows.Err()
}

func codecFromName(name string) Codec {
	if name == "jpeg" {
		return CodecJPEG
	}
	return CodecAVIF
}

func codecName(codec Codec) string {
	if codec == CodecJPEG {
		return "jpeg"
	}
	return "avif"
}

// generationEpochStride reserves one block per clear epoch, so a generation
// ordinal is never reused after Clear or restore even when its rows are gone.
const generationEpochStride int64 = 1 << 32

// nextGeneration is the immutable ordinal of the next complete generation.
func (p *Publisher) nextGeneration(ctx context.Context, titleID int64, kind Kind, clearEpoch int64) (int64, error) {
	if clearEpoch < 1 || clearEpoch > (1<<31)-1 {
		return 0, fmt.Errorf("%w: clear epoch", ErrArtworkStale)
	}
	next := clearEpoch * generationEpochStride
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		var highest sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT MAX(generation) FROM artwork_generation
			WHERE title_id = ? AND kind = ?`, titleID, KindName(kind)).Scan(&highest); err != nil {
			return err
		}
		if highest.Valid && highest.Int64 >= next {
			next = highest.Int64 + 1
		}
		return nil
	})
	return next, err
}

// activate publishes a complete generation and advances the current pointer in
// one transaction. A clear epoch or source identity that moved since the
// capture refuses the activation, so stale bytes never become current.
func (p *Publisher) activate(ctx context.Context, record publicationRecord, captured sourceFacts) (int64, int64, error) {
	var generation, revision int64
	err := p.db.Write(ctx, func(tx *sql.Tx) error {
		var current sourceFacts
		if err := readSourceFactsTx(ctx, tx, record.TitleID, &current); err != nil {
			return err
		}
		if current.ClearEpoch != captured.ClearEpoch || current.MetadataID != captured.MetadataID ||
			current.PosterPath != captured.PosterPath || current.SourceRevision != captured.SourceRevision {
			return fmt.Errorf("%w: source moved", ErrArtworkStale)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO artwork_generation
			(title_id, kind, generation, source_provider, source_id, source_revision, source_path,
			 source_sha256, source_width, recipe_version, clear_epoch, revision, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)`,
			record.TitleID, KindName(record.Kind), record.Generation, record.Source.Provider,
			record.Source.ProviderID, record.Source.SourceRevision, record.SourcePath,
			record.SourceSHA256, record.SourceWidth, record.RecipeVersion, record.ClearEpoch,
			time.Now().Unix())
		if err != nil {
			return err
		}
		id, err := res.LastInsertId()
		if err != nil {
			return err
		}
		for _, v := range record.Variants {
			if _, err := tx.ExecContext(ctx, `INSERT INTO artwork_variant
				(generation_id, ordinal, width, height, codec, recipe_version, content_sha256, relative_path, byte_size)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, v.Ordinal, v.Width, v.Height, codecName(v.Codec), v.RecipeVersion,
				v.ContentSHA256, v.RelativePath, v.ByteSize); err != nil {
				return err
			}
		}
		pinned := 0
		if record.Kind == KindPoster {
			pinned = 1
		}
		var previousRevision int64
		err = tx.QueryRowContext(ctx, `SELECT revision FROM artwork_current WHERE title_id = ? AND kind = ?`,
			record.TitleID, KindName(record.Kind)).Scan(&previousRevision)
		if errors.Is(err, sql.ErrNoRows) {
			previousRevision = 0
		} else if err != nil {
			return err
		}
		revision = previousRevision + 1
		if _, err := tx.ExecContext(ctx, `INSERT INTO artwork_current
			(title_id, kind, generation_id, revision, pinned, updated_at)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (title_id, kind) DO UPDATE SET
				generation_id = excluded.generation_id, revision = excluded.revision,
				pinned = excluded.pinned, updated_at = excluded.updated_at`,
			record.TitleID, KindName(record.Kind), id, revision, pinned, time.Now().Unix()); err != nil {
			return err
		}
		generation = record.Generation
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return generation, revision, nil
}

// saveTemporary records the short-lived provider JPEG identity. Re-publishing
// the same digest refreshes its window instead of wedging on the primary key,
// and a bounded sweep returns expired owned files for deletion after commit.
func (p *Publisher) saveTemporary(ctx context.Context, row temporaryRow) ([]string, error) {
	var expired []string
	err := p.db.Write(ctx, func(tx *sql.Tx) error {
		var revision int64
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(revision), 0) + 1 FROM artwork_temporary
			WHERE title_id = ? AND kind = ?`, row.TitleID, KindName(row.Kind)).Scan(&revision)
		if err != nil {
			return err
		}
		if revision < 1 {
			revision = 1
		}
		rows, err := tx.QueryContext(ctx, `SELECT content_sha256, relative_path FROM artwork_temporary
			WHERE expires_at <= ? AND relative_path <> ? ORDER BY expires_at LIMIT 32`,
			row.ExpiresAt-int64(p.temporaryTTL()/time.Second), row.RelativePath)
		if err != nil {
			return err
		}
		for rows.Next() {
			var digest, relative string
			if err := rows.Scan(&digest, &relative); err != nil {
				_ = rows.Close()
				return err
			}
			expired = append(expired, relative)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		for _, relative := range expired {
			if _, err := tx.ExecContext(ctx, `DELETE FROM artwork_temporary WHERE relative_path = ?`, relative); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO artwork_temporary
			(title_id, kind, content_sha256, source_provider, source_id, source_revision, source_path,
			 clear_epoch, width, height, relative_path, byte_size, revision, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (title_id, kind, content_sha256) DO UPDATE SET
				source_provider = excluded.source_provider, source_id = excluded.source_id,
				source_revision = excluded.source_revision, source_path = excluded.source_path,
				clear_epoch = excluded.clear_epoch, width = excluded.width, height = excluded.height,
				relative_path = excluded.relative_path, byte_size = excluded.byte_size,
				revision = excluded.revision, expires_at = excluded.expires_at`,
			row.TitleID, KindName(row.Kind), row.ContentSHA256, row.Source.Provider, row.Source.ProviderID,
			row.Source.SourceRevision, row.SourcePath, row.ClearEpoch, row.Width, row.Height,
			row.RelativePath, row.ByteSize, revision, row.ExpiresAt)
		return err
	})
	return expired, err
}

// currentClearEpoch reads the live clear fence.
func (p *Publisher) currentClearEpoch(ctx context.Context) (int64, error) {
	var epoch int64
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT epoch FROM artwork_clear_epoch WHERE id = 1`).Scan(&epoch)
	})
	return epoch, err
}

// readTemporary reads the newest live provider JPEG of a title and kind.
func (p *Publisher) readTemporary(ctx context.Context, titleID int64, kind Kind, now int64) (temporaryRow, bool, error) {
	var row temporaryRow
	found := false
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		var kindName, digest string
		err := tx.QueryRowContext(ctx, `SELECT title_id, kind, content_sha256, source_provider, source_id,
				source_revision, source_path, clear_epoch, width, height, relative_path, byte_size, revision, expires_at
			FROM artwork_temporary WHERE title_id = ? AND kind = ? AND expires_at > ?
			ORDER BY revision DESC LIMIT 1`, titleID, KindName(kind), now).
			Scan(&row.TitleID, &kindName, &digest, &row.Source.Provider, &row.Source.ProviderID,
				&row.Source.SourceRevision, &row.SourcePath, &row.ClearEpoch, &row.Width, &row.Height,
				&row.RelativePath, &row.ByteSize, &row.Revision, &row.ExpiresAt)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		row.Kind, _ = ParseKind(kindName)
		row.ContentSHA256 = digest
		found = true
		return nil
	})
	return row, found, err
}

// readVariant reads one stored output by its immutable content digest and width.
func (p *Publisher) readVariant(ctx context.Context, titleID int64, kind Kind, digest string, width uint32, codec Codec) (generationRow, variantRow, error) {
	var record generationRow
	var variant variantRow
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		var kindName, codecText string
		err := tx.QueryRowContext(ctx, `SELECT g.id, g.title_id, g.kind, g.generation,
				g.source_provider, g.source_id, g.source_revision, g.source_path, g.source_sha256,
				g.source_width, g.recipe_version, g.clear_epoch,
				v.ordinal, v.width, v.height, v.codec, v.recipe_version, v.content_sha256, v.relative_path, v.byte_size
			FROM artwork_variant v JOIN artwork_generation g ON g.id = v.generation_id
			WHERE g.title_id = ? AND g.kind = ? AND v.content_sha256 = ? AND v.width = ? AND v.codec = ?`,
			titleID, KindName(kind), digest, width, codecName(codec)).
			Scan(&record.ID, &record.TitleID, &kindName, &record.Generation,
				&record.Source.Provider, &record.Source.ProviderID, &record.Source.SourceRevision,
				&record.SourcePath, &record.SourceSHA256, &record.SourceWidth, &record.RecipeVersion,
				&record.ClearEpoch, &variant.Ordinal, &variant.Width, &variant.Height, &codecText,
				&variant.RecipeVersion, &variant.ContentSHA256, &variant.RelativePath, &variant.ByteSize)
		if errors.Is(err, sql.ErrNoRows) {
			return &ArtworkError{Reason: ReasonArtworkNotFound}
		}
		if err != nil {
			return err
		}
		record.Kind, _ = ParseKind(kindName)
		variant.Codec = codecFromName(codecText)
		return nil
	})
	return record, variant, err
}

// readTemporaryByName reads one temporary identity by its URL digest segment.
func (p *Publisher) readTemporaryByName(ctx context.Context, titleID int64, kind Kind, digest string) (temporaryRow, error) {
	var row temporaryRow
	var kindName string
	err := p.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT title_id, kind, content_sha256, source_provider, source_id,
				source_revision, source_path, clear_epoch, width, height, relative_path, byte_size, revision, expires_at
			FROM artwork_temporary WHERE title_id = ? AND kind = ? AND content_sha256 = ?`,
			titleID, KindName(kind), digest).
			Scan(&row.TitleID, &kindName, &row.ContentSHA256, &row.Source.Provider, &row.Source.ProviderID,
				&row.Source.SourceRevision, &row.SourcePath, &row.ClearEpoch, &row.Width, &row.Height,
				&row.RelativePath, &row.ByteSize, &row.Revision, &row.ExpiresAt)
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return temporaryRow{}, &ArtworkError{Reason: ReasonArtworkNotFound}
		}
		return temporaryRow{}, err
	}
	row.Kind, _ = ParseKind(kindName)
	return row, nil
}

// writeOwnedFile writes one immutable file beneath the owned cache root with
// complete flush and an exclusive final name. It never replaces bytes.
func (p *Publisher) writeOwnedFile(relative string, data []byte) error {
	dir := path.Dir(relative)
	if err := p.root.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp := relative + ".tmp"
	f, err := p.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = p.root.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = p.root.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = p.root.Remove(tmp)
		return err
	}
	if existing, err := p.root.ReadFile(relative); err == nil {
		_ = p.root.Remove(tmp)
		if bytes.Equal(existing, data) {
			return nil
		}
		return fs.ErrExist
	}
	if err := p.root.Rename(tmp, relative); err != nil {
		_ = p.root.Remove(tmp)
		return err
	}
	if d, err := p.root.Open(path.Dir(relative)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// readOwnedFile reads one file beneath the owned root and proves its digest.
func (p *Publisher) readOwnedFile(relative, expected string) ([]byte, error) {
	data, err := p.root.ReadFile(relative)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, &ArtworkError{Reason: ReasonArtworkNotFound, Params: map[string]string{"reason": "bytes_missing"}}
		}
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != expected {
		return nil, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"reason": "digest_mismatch"}}
	}
	return data, nil
}

func publishedVariantName(epoch int64, digest string, width uint32, codec Codec) string {
	return "e" + strconv.FormatInt(epoch, 10) + "-" + digest + "-" +
		strconv.FormatUint(uint64(width), 10) + codec.extension()
}

func parsePublishedVariantName(name string) (epoch int64, digest string, width uint32, codec Codec, ok bool) {
	base, extension, cut := strings.Cut(name, ".")
	if !cut {
		return 0, "", 0, 0, false
	}
	switch extension {
	case "avif":
		codec = CodecAVIF
	case "jpg":
		codec = CodecJPEG
	default:
		return 0, "", 0, 0, false
	}
	epochText, rest, cut := strings.Cut(base, "-")
	if !cut || !strings.HasPrefix(epochText, "e") {
		return 0, "", 0, 0, false
	}
	epoch, err := strconv.ParseInt(strings.TrimPrefix(epochText, "e"), 10, 64)
	if err != nil || epoch < 1 {
		return 0, "", 0, 0, false
	}
	digest, widthText, cut := strings.Cut(rest, "-")
	if !cut || len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
		return 0, "", 0, 0, false
	}
	w, err := strconv.ParseUint(widthText, 10, 32)
	if err != nil || w < 1 {
		return 0, "", 0, 0, false
	}
	return epoch, digest, uint32(w), codec, true
}
