package media

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestArtworkMigration(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	var tables []string
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT name FROM sqlite_schema
			WHERE type = 'table' AND name LIKE 'artwork_%' ORDER BY name`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return err
			}
			tables = append(tables, name)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	want := []string{"artwork_clear_epoch", "artwork_current", "artwork_generation", "artwork_temporary", "artwork_variant"}
	if !slices.Equal(tables, want) {
		t.Fatalf("artwork tables = %v, want %v", tables, want)
	}
	var epoch, revision int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT epoch, revision FROM artwork_clear_epoch WHERE id = 1`).
			Scan(&epoch, &revision)
	}); err != nil {
		t.Fatal(err)
	}
	if epoch != 1 || revision != 1 {
		t.Fatalf("initial clear fence = %d/%d, want 1/1", epoch, revision)
	}
	// The generation and variant rows are immutable identities: a second insert
	// of the same pair is refused, and the current pointer references exactly one
	// generation.
	desc, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil {
		t.Fatal(err)
	}
	if desc.State != StateFinal {
		t.Fatalf("published state = %q", desc.State)
	}
	var generationID, generation, variantCount int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT g.id, g.generation FROM artwork_current c
			JOIN artwork_generation g ON g.id = c.generation_id
			WHERE c.title_id = 1 AND c.kind = 'poster'`).Scan(&generationID, &generation); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM artwork_variant
			WHERE generation_id = ?`, generationID).Scan(&variantCount)
	}); err != nil {
		t.Fatal(err)
	}
	if variantCount != 2 {
		t.Fatalf("published variants = %d, want 2", variantCount)
	}
	for _, statement := range []string{
		`UPDATE artwork_generation SET source_path = '/changed.jpg' WHERE id = ` + fmt.Sprint(generationID),
		`UPDATE artwork_variant SET byte_size = byte_size + 1 WHERE generation_id = ` + fmt.Sprint(generationID),
	} {
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), statement)
			return err
		}); err == nil {
			t.Fatalf("an immutable statement was accepted: %s", statement)
		}
	}
	if generation < generationEpochStride {
		t.Fatalf("generation %d does not carry the clear epoch block", generation)
	}
	// The same generation identity is refused even under a different row id.
	err = w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO artwork_generation
			(id, title_id, kind, generation, source_provider, source_id, source_revision, source_path,
			 source_sha256, source_width, recipe_version, clear_epoch, revision, created_at)
			VALUES (?, 1, 'poster', ?, 'tmdb', 'tmdb:603', '', '/matrix.jpg', ?, 500, 1, 1, 1, 0)`,
			generationID+100, generation, strings.Repeat("a", 64))
		return err
	})
	if err == nil {
		t.Fatal("a reused generation identity was accepted under another row id")
	}
	// A different title and kind may carry the same ordinal in its own block.
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, kind, name) VALUES (2, 'movie', 'Other')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO artwork_generation
			(id, title_id, kind, generation, source_provider, source_id, source_revision, source_path,
			 source_sha256, source_width, recipe_version, clear_epoch, revision, created_at)
			VALUES (?, 2, 'backdrop', ?, 'tmdb', '603', '', '/matrix.jpg', ?, 1280, 1, 1, 1, 0)`,
			generationID+200, generation, strings.Repeat("a", 64))
		return err
	}); err != nil {
		t.Fatalf("an independent title/kind generation was refused: %v", err)
	}
}

func TestArtworkBackupRestore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "boxset.db")
	buildV19Store(t, path)
	marker := filepath.Join(dir, "cache", "artwork", "generations", "marker.avif")
	if err := os.MkdirAll(filepath.Dir(marker), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("cache bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	snapshot := filepath.Join(t.TempDir(), "snapshot.db")
	var pending store.Pending
	db, err := store.Open(t.Context(), path, store.Options{BeforeMigrate: func(ctx context.Context, p store.Pending) error {
		pending = p
		return p.SnapshotInto(ctx, snapshot)
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	// The pending range ends at the newest embedded migration, the same
	// directory loadMigrations reads in production; derive it so new
	// migrations do not stale this expectation.
	entries, err := os.ReadDir(filepath.Join("..", "store", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	var latest int64
	for _, entry := range entries {
		var version int64
		if _, err := fmt.Sscanf(entry.Name(), "%05d_", &version); err == nil && version > latest {
			latest = version
		}
	}
	if pending.From != 19 || pending.To != latest || latest <= pending.From {
		t.Fatalf("pending migration = %d->%d, want 19->%d", pending.From, pending.To, latest)
	}
	var tables []string
	snap, err := sql.Open("sqlite", snapshot)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := snap.QueryContext(t.Context(), `SELECT name FROM sqlite_schema
		WHERE type = 'table' AND name LIKE 'artwork_%' ORDER BY name`)
	if err != nil {
		_ = snap.Close()
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			_ = rows.Close()
			_ = snap.Close()
			t.Fatal(err)
		}
		tables = append(tables, name)
	}
	if err := rows.Close(); err != nil {
		_ = snap.Close()
		t.Fatal(err)
	}
	var titles int64
	if err := snap.QueryRowContext(t.Context(), `SELECT count(*) FROM title`).Scan(&titles); err != nil {
		_ = snap.Close()
		t.Fatal(err)
	}
	_ = snap.Close()
	if len(tables) != 0 || titles != 1 {
		t.Fatalf("snapshot tables = %v titles = %d, want the pre-00020 title only", tables, titles)
	}
	// The snapshot is the database file only: the owned cache root is excluded.
	if _, err := os.Stat(filepath.Join(filepath.Dir(snapshot), "cache")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("snapshot directory holds cache bytes: %v", err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatalf("the owned cache marker was touched: %v", err)
	}
	// After migration, restoring the pre-clear index beside an empty cache root
	// cannot serve bytes; a later miss is refused rather than fabricated.
	rights := &rightsFixture{eligible: true, posterPath: "/matrix.jpg"}
	source := &artworkSourceFixture{err: errors.New("source unavailable")}
	pub, err := NewPublisher(db, filepath.Join(dir, "cache", "artwork"), "", rights, source, &batchFixture{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pub.Close() })
	desc, err := pub.Descriptor(t.Context(), 1, KindPoster)
	if err != nil || desc.State != StatePending || len(desc.Variants) != 0 {
		t.Fatalf("restored source-less descriptor = %+v %v", desc, err)
	}
	// An expired temporary row restored with the database cannot serve bytes
	// that are absent from the cache root.
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `UPDATE title SET metadata_id = 'tmdb:603',
			poster_path = '/matrix.jpg', metadata_state = 'known' WHERE id = 1`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO artwork_temporary
			(title_id, kind, content_sha256, source_provider, source_id, source_revision, source_path,
			 clear_epoch, width, height, relative_path, byte_size, revision, expires_at)
			VALUES (1, 'poster', ?, 'tmdb', '603', '', '/matrix.jpg', 1, 500, 750, ?, 10, 1, 1)`,
			strings.Repeat("a", 64), "temporary/1/poster/"+strings.Repeat("a", 64)+".jpg")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	expired, err := pub.Descriptor(t.Context(), 1, KindPoster)
	if err == nil && expired.State == StateTemporary {
		t.Fatalf("an expired temporary restore was served: %+v", expired)
	}
}

// buildV19Store writes a complete version-19 installation fixture with the
// recorded hashes of every applied migration.
func buildV19Store(t *testing.T, path string) {
	t.Helper()
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	raw.SetMaxOpenConns(1)
	if _, err := raw.ExecContext(t.Context(), "PRAGMA auto_vacuum=INCREMENTAL; PRAGMA journal_mode=WAL"); err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, raw,
		os.DirFS(filepath.Join("..", "store", "migrations")), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(t.Context(), 19); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(filepath.Join("..", "store", "migrations"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		var version int
		if _, err := fmt.Sscanf(entry.Name(), "%05d_", &version); err != nil || version < 1 || version > 19 {
			continue
		}
		body, err := os.ReadFile(filepath.Join("..", "store", "migrations", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		if _, err := raw.ExecContext(t.Context(),
			`INSERT INTO boxset_schema_hash (version, sha256) VALUES (?, ?)`, version, hex.EncodeToString(sum[:])); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.ExecContext(t.Context(), `INSERT INTO title (id, kind, name) VALUES (1, 'movie', 'Pre Artwork')`); err != nil {
		t.Fatal(err)
	}
	if err := provider.Close(); err != nil {
		t.Fatal(err)
	}
	if err := raw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestArtworkRecovery(t *testing.T) {
	t.Run("stale_bump_keeps_old_usable_generation", func(t *testing.T) {
		w := newArtworkWorld(t, testJPEG(t))
		first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
		if err != nil {
			t.Fatal(err)
		}
		var generationBefore int64
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT generation FROM artwork_generation g
				JOIN artwork_current c ON c.generation_id = g.id WHERE c.title_id = 1 AND c.kind = 'poster'`).
				Scan(&generationBefore)
		}); err != nil {
			t.Fatal(err)
		}
		// The next representation moves the clear fence while its encode runs.
		w.rights.posterPath = "/matrix-2.jpg"
		w.source.data = altJPEG(t)
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE title SET poster_path = '/matrix-2.jpg' WHERE id = 1`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		ran := false
		w.encoder.after = func() {
			ran = true
			if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
				_, err := tx.ExecContext(t.Context(), `UPDATE artwork_clear_epoch
					SET epoch = epoch + 1, revision = revision + 1 WHERE id = 1`)
				return err
			}); err != nil {
				t.Errorf("bump clear epoch: %v", err)
			}
			w.encoder.after = nil
		}
		desc, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
		if err != nil {
			t.Fatalf("stale publication: %v", err)
		}
		if desc.State != StateFinal || desc.Variants[0].URL != first.Variants[0].URL || desc.ClearEpoch != first.ClearEpoch {
			t.Fatalf("stale publication replaced usable bytes: %+v (first %+v)", desc, first)
		}
		var currentGeneration int64
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT generation FROM artwork_generation g
				JOIN artwork_current c ON c.generation_id = g.id WHERE c.title_id = 1 AND c.kind = 'poster'`).
				Scan(&currentGeneration)
		}); err != nil {
			t.Fatal(err)
		}
		if currentGeneration != generationBefore {
			t.Fatalf("stale encode advanced the current generation from %d to %d", generationBefore, currentGeneration)
		}
		if !ran {
			t.Fatal("the stale encode did not run its clear-fence hook")
		}
		var epoch int64
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT epoch FROM artwork_clear_epoch WHERE id = 1`).Scan(&epoch)
		}); err != nil || epoch != 2 {
			t.Fatalf("clear epoch = %d (%v), want the advanced 2", epoch, err)
		}
	})

	t.Run("missing_bytes_are_not_final_and_republish", func(t *testing.T) {
		w := newArtworkWorld(t, testJPEG(t))
		first, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
		if err != nil {
			t.Fatal(err)
		}
		name := first.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]
		missing := filepath.Join(w.dir, "cache", "artwork", variantRelativePath(t, w, first.Variants[0].ContentSHA256, 200))
		if err := os.Remove(missing); err != nil {
			t.Fatal(err)
		}
		if _, err := w.pub.Serve(t.Context(), 1, KindPoster, name); err == nil {
			t.Fatal("a missing variant file was served")
		}
		recovered, err := w.pub.Descriptor(t.Context(), 1, KindPoster)
		if err != nil {
			t.Fatal(err)
		}
		if recovered.State != StateFinal {
			t.Fatalf("recovery descriptor = %+v", recovered)
		}
		if _, err := os.Stat(missing); err != nil {
			t.Fatalf("recovery did not restore the owned bytes: %v", err)
		}
		if w.encoder.calls.Load() != 2 {
			t.Fatalf("recovery encodes = %d, want a fresh complete generation", w.encoder.calls.Load())
		}
	})
}
