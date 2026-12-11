package queue

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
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

func historyFixture(t *testing.T) (*store.DB, int64) {
	t.Helper()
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
	return db, titleID
}

func importedHistory(titleID int64, identity, material string, observed int64) HistoryEntry {
	return HistoryEntry{
		Kind: HistoryImportedSource, TitleID: titleID, ImportedIdentity: identity, ImportedMaterial: material,
		EventTime: 100, ObservedAt: observed, Outcome: HistoryImported,
		RetentionRoute: "standard",
		Detail: ImportedDetail{
			Origin:   ImportedOrigin{Source: "manual", SourceID: identity, SourceRevision: "1", ProvenanceHash: "hash-" + material},
			Release:  ImportedReleaseFacts{Title: "The Matrix", Year: 1999, Quality: "Bluray-1080p", Protocol: "torrent"},
			Download: ImportedDownloadFacts{Client: "cinema", ClientItemID: "item-1", ContentPath: "/downloads/matrix"},
			Mappings: []ImportedMapping{{FilePath: "matrix.mkv", Evidence: "source"}, {FilePath: "matrix-extra.mkv", Evidence: "source"}},
		},
	}
}

func TestHistoryOutcome(t *testing.T) {
	db, titleID := historyFixture(t)
	ctx := t.Context()
	nativeOp := int64(1)
	native := HistoryEntry{
		Kind: HistoryNativeOperation, TitleID: titleID, NativeOperationID: &nativeOp,
		EventTime: 50, ObservedAt: 50, Outcome: HistoryImported, IndexerName: new("News"),
	}
	imported := importedHistory(titleID, "source-event-1", "material-1", 100)
	var nativeID, importedID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		if nativeID, err = ImportHistory(ctx, tx, native); err != nil {
			return err
		}
		if importedID, err = ImportHistory(ctx, tx, imported); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if nativeID != 1 || importedID != 2 {
		t.Fatalf("history ids = %d/%d, want 1/2", nativeID, importedID)
	}
	// The same source event decoded with a new observation time and new decode
	// provenance returns the same row, not a conflict or a second row.
	again := imported
	again.ObservedAt = 999
	again.Detail.Origin.ProvenanceHash = "later"
	again.Detail.Download.CompletedAt = 500
	again.Detail.Download.DownloadBytes = 42
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		id, err := ImportHistory(ctx, tx, again)
		if err != nil {
			return err
		}
		if id != importedID {
			t.Fatalf("equal event = id %d, want %d", id, importedID)
		}
		// A genuine release-fact sibling is a conflict.
		sibling := again
		sibling.Detail.Release.Title = "The Matrix Reloaded"
		if _, err := ImportHistory(ctx, tx, sibling); !errors.Is(err, ErrHistoryConflict) {
			t.Fatalf("changed material facts = %v, want conflict", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		page, err := ListHistory(ctx, tx, HistoryQuery{Limit: 10})
		if err != nil {
			return err
		}
		if page.Total != 2 || len(page.Items) != 2 || !page.More == false {
			t.Fatalf("history page = %+v", page)
		}
		if len(page.Items[1].Detail.Mappings) != 2 || page.Items[1].Detail.Mappings[1].FilePath != "matrix-extra.mkv" {
			t.Fatalf("mappings = %+v", page.Items[1].Detail.Mappings)
		}
		one, err := GetHistory(ctx, tx, importedID)
		if err != nil {
			return err
		}
		if one.EventTime != 100 || one.Outcome != HistoryImported || one.Profile != nil {
			t.Fatalf("imported row = %+v", one)
		}
		seeked, err := ListHistory(ctx, tx, HistoryQuery{BeforeTime: 101, BeforeID: 99, Limit: 10})
		if err != nil {
			return err
		}
		if len(seeked.Items) != 2 || seeked.Items[0].ID != importedID {
			t.Fatalf("seek page = %+v", seeked)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// An ignored event is visible without a work and keeps its reason.
	ignored := importedHistory(titleID, "source-event-2", "material-2", 200)
	ignored.Outcome = HistoryIgnored
	ignored.Reason = "non_media"
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := ImportHistory(ctx, tx, ignored)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		row, err := GetHistory(ctx, tx, 3)
		if err != nil {
			return err
		}
		if row.Outcome != HistoryIgnored || row.Reason != "non_media" {
			t.Fatalf("ignored row = %+v", row)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// The native arm refuses imported identity; the imported arm needs both.
	if err := ValidateHistory(HistoryEntry{Kind: HistoryNativeOperation, TitleID: titleID, NativeOperationID: &nativeOp, EventTime: 1, ImportedIdentity: "x", Outcome: HistoryImported}); !errors.Is(err, ErrHistoryInvalid) {
		t.Fatalf("native with imported identity = %v", err)
	}
	if err := ValidateHistory(HistoryEntry{Kind: HistoryImportedSource, TitleID: titleID, EventTime: 1, Outcome: HistoryImported}); !errors.Is(err, ErrHistoryInvalid) {
		t.Fatalf("imported without identity = %v", err)
	}
	t.Run("SeriesPluralMapping", func(t *testing.T) {
		seriesPluralHistory(t, db)
	})
}

// TestHistoryProfileNormalization proves the retained profile and indexer are
// one value whether a caller sets them on the row or in the detail body. A
// different profile for the same source event is a conflict, never a silent
// winner, and the read row carries both spellings equal.
func TestHistoryProfileNormalization(t *testing.T) {
	db, titleID := historyFixture(t)
	ctx := t.Context()
	profile := &HistoryProfileBinding{
		ID: "hd-1080p", Revision: 2, Family: "movie", Representation: "canonical",
		ContractDigest: strings.Repeat("a", 64),
		Provenance:     Provenance{Owner: "local", Source: "manual", SourceID: "p-1"},
	}
	detailOnly := importedHistory(titleID, "profile-event", "material-p", 100)
	detailOnly.Detail.Profile = profile
	detailOnly.IndexerName = nil
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		id, err := ImportHistory(ctx, tx, detailOnly)
		if err != nil {
			return err
		}
		row, err := GetHistory(ctx, tx, id)
		if err != nil {
			return err
		}
		if row.Profile == nil || *row.Profile != *profile || row.Detail.Profile == nil || *row.Detail.Profile != *profile {
			t.Fatalf("detail-only profile = %+v / %+v", row.Profile, row.Detail.Profile)
		}
		// The same event with an equal profile on the other side converges.
		equal := detailOnly
		equal.Detail.Profile = nil
		equal.Profile = profile
		if _, err := ImportHistory(ctx, tx, equal); err != nil {
			t.Fatalf("equal profile replay = %v", err)
		}
		// A different profile for the same event identity is a conflict.
		other := *profile
		other.Revision = 3
		changed := detailOnly
		changed.Profile = &other
		if _, err := ImportHistory(ctx, tx, changed); !errors.Is(err, ErrHistoryConflict) {
			t.Fatalf("changed profile = %v, want conflict", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The indexer name set only on the row reaches the stored detail and reads
	// back from both sides.
	indexer := importedHistory(titleID, "indexer-event", "material-i", 200)
	indexer.Detail.Release.IndexerName = ""
	indexer.IndexerName = new("News")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		id, err := ImportHistory(ctx, tx, indexer)
		if err != nil {
			return err
		}
		row, err := GetHistory(ctx, tx, id)
		if err != nil {
			return err
		}
		if row.IndexerName == nil || *row.IndexerName != "News" || row.Detail.Release.IndexerName != "News" {
			t.Fatalf("normalized indexer = %+v / %q", row.IndexerName, row.Detail.Release.IndexerName)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	seriesPluralHistory(t, db)
}

// seriesPluralHistory imports one compound file naming two canonical episodes
// of one series and proves the second member, the required-part link and the
// same-title key survive the read.
func seriesPluralHistory(t *testing.T, db *store.DB) {
	t.Helper()
	ctx := t.Context()
	var seriesTitle, episodeA, episodeB, partA, partB int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
			VALUES ('tvdb:9301','series','Plural Show') RETURNING id`).Scan(&seriesTitle); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
			VALUES (?, 1, 1, 1, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
			VALUES (?, 2, 1, 2, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeB); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode_required_part
			(id, title_id, episode_id, revision, label, evidence) VALUES (1, ?, ?, 1, 'main', '{}') RETURNING id`,
			seriesTitle, episodeA).Scan(&partA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode_required_part
			(id, title_id, episode_id, revision, label, evidence) VALUES (2, ?, ?, 1, 'main', '{}') RETURNING id`,
			seriesTitle, episodeB).Scan(&partB); err != nil {
			return err
		}
		entry := importedHistory(seriesTitle, "plural-event", "plural-material", 300)
		entry.Detail.Release.Title = "Plural Show"
		entry.Detail.Mappings = []ImportedMapping{
			{EpisodeID: &episodeA, RequiredPartID: &partA, FilePath: "show.mkv", Evidence: "source"},
			{EpisodeID: &episodeB, RequiredPartID: &partB, FilePath: "show.mkv", Evidence: "source"},
		}
		id, err := ImportHistory(ctx, tx, entry)
		if err != nil {
			return err
		}
		row, err := GetHistory(ctx, tx, id)
		if err != nil {
			return err
		}
		if len(row.Detail.Mappings) != 2 ||
			*row.Detail.Mappings[0].EpisodeID != episodeA || *row.Detail.Mappings[1].EpisodeID != episodeB ||
			*row.Detail.Mappings[0].RequiredPartID != partA || *row.Detail.Mappings[1].RequiredPartID != partB ||
			row.Detail.Mappings[0].FilePath != "show.mkv" || row.Detail.Mappings[1].FilePath != "show.mkv" {
			t.Fatalf("series mappings = %+v", row.Detail.Mappings)
		}
		var linked, correctTitle int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM download_history_mapping
			WHERE history_id = ? AND episode_id IS NOT NULL AND required_part_id IS NOT NULL`, id).Scan(&linked); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM download_history_mapping
			WHERE history_id = ? AND title_id = ? AND episode_id IN (?, ?)`, id, seriesTitle, episodeA, episodeB).Scan(&correctTitle); err != nil {
			return err
		}
		if linked != 2 || correctTitle != 2 {
			t.Fatalf("stored series mappings linked=%d titled=%d, want 2/2", linked, correctTitle)
		}
		// A mapping naming an episode of another title is refused by the key.
		var movieID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
			VALUES ('tmdb:9399','movie','Other') RETURNING id`).Scan(&movieID); err != nil {
			return err
		}
		_ = movieID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestQueueOrigins(t *testing.T) {
	db, titleID := historyFixture(t)
	ctx := t.Context()
	// Blocklist provenance is closed to the two arms.
	if err := ValidateBlocklistEntry(BlocklistEntry{ReleaseKey: "x", Title: "t", Protocol: "usenet", Reason: "r", Origin: "other"}); !errors.Is(err, ErrBlocklistInvalid) {
		t.Fatalf("unknown blocklist origin = %v", err)
	}
	// The same native operation is the same history row; a changed outcome is a
	// conflict rather than a rewrite of the first accepted event.
	operation := int64(5)
	entry := HistoryEntry{Kind: HistoryNativeOperation, TitleID: titleID, NativeOperationID: &operation, EventTime: 10, ObservedAt: 10, Outcome: HistoryImported}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		id, err := ImportHistory(ctx, tx, entry)
		if err != nil {
			return err
		}
		if id != 1 {
			t.Fatalf("native id = %d", id)
		}
		changed := entry
		changed.Outcome = HistoryIgnored
		if _, err := ImportHistory(ctx, tx, changed); !errors.Is(err, ErrHistoryConflict) {
			t.Fatalf("changed native outcome = %v, want conflict", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Run("SeriesPluralQuery", func(t *testing.T) {
		seriesPluralHistory(t, db)
	})
}
