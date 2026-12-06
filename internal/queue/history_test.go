package queue

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestBlocklistEntry(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	var titleID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603', 'movie', 'The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		return err
	}); err != nil {
		t.Fatal(err)
	}

	native := BlocklistEntry{
		TitleID: &titleID, ReleaseKey: "native-1", Title: "The Matrix", Protocol: "usenet",
		Reason: "wrong_movie", Origin: BlocklistNative, CreatedAt: 1,
	}
	imported := BlocklistEntry{
		TitleID: &titleID, ReleaseKey: "import-1", Title: "The Matrix", Protocol: "torrent",
		Reason: "rejected", Origin: BlocklistImported, CreatedAt: 2,
		ImportedIdentity: "source-a", ImportedMaterial: "material-1", ImportedResult: "accepted",
		ImportedRelationship: "linked", SourceHeader: "header-1",
	}

	var nativeID, importedID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if nativeID, err = InsertBlocklist(ctx, tx, native); err != nil {
			return err
		}
		if importedID, err = InsertBlocklist(ctx, tx, imported); err != nil {
			return err
		}
		if err := PutBlocklistChunk(ctx, tx, importedID, 0, []byte("one")); err != nil {
			return err
		}
		if err := PutBlocklistChunk(ctx, tx, importedID, 1, []byte("two")); err != nil {
			return err
		}
		have, err := BlocklistProgress(ctx, tx, importedID)
		if err != nil || have != 2 {
			t.Fatalf("progress = %d, %v; want 2", have, err)
		}
		return SealBlocklist(ctx, tx, importedID, 2)
	}); err != nil {
		t.Fatalf("write blocklist: %v", err)
	}

	// Ordinary pages, counts and matcher loads see active rows only.
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		page, total, more, err := ListBlocklist(ctx, tx, 0, 50)
		if err != nil || total != 2 || len(page) != 2 || more {
			t.Fatalf("active list = %+v total=%d more=%v err=%v", page, total, more, err)
		}
		if count, err := CountBlocklist(ctx, tx); err != nil || count != 2 {
			t.Fatalf("active count = %d, %v; want 2", count, err)
		}
		matched, err := MatchBlocklist(ctx, tx, "The Matrix", "usenet", "", 50)
		if err != nil || len(matched) != 1 || matched[0].ID != nativeID {
			t.Fatalf("native match = %+v, %v", matched, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The imported entry keeps its immutable identity, material and result across
	// removal, and removed rows leave every ordinary list, count and matcher path.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		return RemoveBlocklistImported(ctx, tx, importedID)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		page, total, _, err := ListBlocklist(ctx, tx, 0, 50)
		if err != nil || total != 1 || len(page) != 1 || page[0].ID != nativeID {
			t.Fatalf("list after removal = %+v total=%d err=%v", page, total, err)
		}
		if matched, err := MatchBlocklist(ctx, tx, "The Matrix", "torrent", "", 50); err != nil || len(matched) != 0 {
			t.Fatalf("removed row matched = %+v, %v", matched, err)
		}
		kept, err := ReadImportedBlocklist(ctx, tx, "source-a")
		if err != nil || kept.State != BlocklistRemoved || kept.ImportedMaterial != "material-1" ||
			kept.ImportedResult != "accepted" || kept.ImportedRelationship != "linked" {
			t.Fatalf("removed imported row = %+v, %v", kept, err)
		}
		chunks, err := ReadBlocklistChunks(ctx, tx, importedID)
		if err != nil || len(chunks) != 2 || string(chunks[0]) != "one" || string(chunks[1]) != "two" {
			t.Fatalf("chunks = %v, %v", chunks, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The codec round-trips the same typed entry.
	body, err := EncodeBlocklistEntry(imported)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeBlocklistEntry(body)
	if err != nil || decoded.ImportedIdentity != imported.ImportedIdentity || decoded.ImportedMaterial != imported.ImportedMaterial {
		t.Fatalf("decoded = %+v, %v", decoded, err)
	}
	// A body that omits "state" decodes to active, the same default the encoder
	// and the writer use, instead of an empty state no matcher recognizes.
	raw, err := DecodeBlocklistEntry([]byte(`{"releaseKey":"raw-1","title":"The Matrix","protocol":"usenet","reason":"wrong_movie","origin":"native","createdAt":1}`))
	if err != nil || raw.State != BlocklistActive {
		t.Fatalf("absent-state decode = %+v, %v; want active", raw, err)
	}

	// The arms and bounds are enforced.
	if err := ValidateBlocklistEntry(BlocklistEntry{ReleaseKey: "x", Title: "t", Protocol: "usenet", Reason: "r", Origin: BlocklistNative, ImportedIdentity: "source-z"}); !errors.Is(err, ErrBlocklistInvalid) {
		t.Fatalf("native with imported identity = %v, want invalid", err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := PutBlocklistChunk(ctx, tx, importedID, 2, []byte("three")); err == nil {
			t.Fatal("a sealed entry accepted another chunk")
		}
		return PutBlocklistChunk(ctx, tx, importedID, 3, make([]byte, maxBlocklistChunkBytes+1))
	}); err == nil || err.Error() != "queue: invalid blocklist entry: chunk bound" {
		t.Fatalf("oversize chunk = %v, want the chunk bound", err)
	}

	// Sealing is not idempotent and never reaches a native row: both match zero
	// rows and are refused instead of silently reporting success.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := SealBlocklist(ctx, tx, nativeID, 0); !errors.Is(err, ErrBlocklistInvalid) {
			t.Fatalf("sealing a native row = %v, want invalid", err)
		}
		if err := SealBlocklist(ctx, tx, importedID, 2); !errors.Is(err, ErrBlocklistInvalid) {
			t.Fatalf("re-sealing an imported row = %v, want invalid", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A same-identity replay cannot reactivate a removed row or create a second one.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := InsertBlocklist(ctx, tx, imported)
		return err
	}); err == nil {
		t.Fatal("a duplicate imported identity was accepted")
	}

	// The matcher narrows by indexer and has a bounded infohash lookup: a row
	// with one indexer never matches another, and an infohash names only its row.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := InsertBlocklist(ctx, tx, BlocklistEntry{
			TitleID: &titleID, ReleaseKey: "indexed-1", Title: "The Matrix", Protocol: "torrent",
			Indexer: "indexer-a", Infohash: "infohash-1", Reason: "wrong_movie", Origin: BlocklistNative, CreatedAt: 3,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if got, err := MatchBlocklist(ctx, tx, "The Matrix", "torrent", "indexer-a", 50); err != nil || len(got) != 1 || got[0].Indexer != "indexer-a" {
			t.Fatalf("indexer match = %+v, %v", got, err)
		}
		if got, err := MatchBlocklist(ctx, tx, "The Matrix", "torrent", "indexer-b", 50); err != nil || len(got) != 0 {
			t.Fatalf("other indexer matched = %+v, %v", got, err)
		}
		if got, err := MatchBlocklistInfohash(ctx, tx, "infohash-1", 50); err != nil || len(got) != 1 || got[0].Infohash != "infohash-1" {
			t.Fatalf("infohash match = %+v, %v", got, err)
		}
		if got, err := MatchBlocklistInfohash(ctx, tx, "missing", 50); err != nil || len(got) != 0 {
			t.Fatalf("unknown infohash matched = %+v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
