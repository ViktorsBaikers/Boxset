package library

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// bigID is 2^53+1: a JSON number cannot carry it exactly, so the wire form
// must be the decimal string.
const bigID = int64(9007199254740993)

func seedFulfillment(t *testing.T, db *store.DB) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:77', 'series', 'Night Court')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (9, 1, '1080p', '1080p', '1080p', 1, 'local', 1, 'en', 'en')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (?, 1, 1, 1, 2, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (?, 1, 2, 1, 3, 'unknown')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, ?, 1, 1, 1, 'on_disk')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, ?, 1, 2, 1, 'missing')`,
			`INSERT INTO series_wanted_projection (title_id, slot_id, episode_id, row_revision, air_precision, desired, available, remaining, state)
				VALUES (1, 9, ?, 7, 'unknown', 1, 1, 0, 'available')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence)
				VALUES (501, 1, ?, 1, 'main', '{}')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence)
				VALUES (502, 1, ?, 1, 'extra', '{}')`,
			`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes)
				VALUES (?, 9, 'root', 'Night Court S01E02.mkv', 0)`,
			`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes)
				VALUES (?, 9, 'root', 'Night Court S01E02.en.srt', 42)`,
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
				VALUES (?, 1, 501, 9, ?, 'receipt-1', 'member-1', 1, 1)`,
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
				VALUES (?, 1, 502, 9, ?, 'receipt-2', 'member-2', 1, 1)`,
			`INSERT INTO download_history (id, kind, title_id, slot_id, episode_id, required_part_id, imported_identity, event_key, event_time, observed_at, detail, created_at)
				VALUES (?, 'imported_source', 1, 9, ?, 501, 'evt-1', 'key-1', 1700000000, 1700000000, '{}', 1700000000)`,
			`INSERT INTO download_history (id, kind, title_id, slot_id, episode_id, required_part_id, imported_identity, event_key, event_time, observed_at, detail, created_at)
				VALUES (?, 'imported_source', 1, 9, ?, 501, 'evt-2', 'key-2', 1700000100, 1700000100, '{}', 1700000100)`,
			`INSERT INTO download_history_mapping (history_id, ordinal, title_id, episode_id, required_part_id, file_path)
				VALUES (?, 0, 1, ?, 501, 'Night Court S01E02.mkv')`,
			`INSERT INTO download_history_mapping (history_id, ordinal, title_id, episode_id, required_part_id, file_path)
				VALUES (?, 0, 1, ?, 501, 'Night Court S01E02.en.srt')`,
		}
		args := [][]any{
			{},
			{},
			{bigID},
			{bigID + 1},
			{bigID},
			{bigID + 1},
			{bigID},
			{bigID},
			{bigID},
			{bigID + 10},
			{bigID + 11},
			{bigID, bigID + 10},
			{bigID, bigID + 11},
			{bigID + 20, bigID, 501},
			{bigID + 21, bigID, 501},
			{bigID + 20, bigID},
			{bigID + 21, bigID},
		}
		for i, stmt := range stmts {
			if _, err := tx.ExecContext(t.Context(), stmt, args[i]...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSeriesImportPublicProjection(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	seedFulfillment(t, db)
	lib := New(db)

	page, err := lib.EpisodeFulfillment(t.Context(), 1, bigID, FulfillmentQuery{SlotID: 9, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.EpisodeID != "9007199254740993" || page.TitleID != "1" || page.SlotID != "9" {
		t.Fatalf("ids = %q/%q/%q, want exact decimal strings above 2^53", page.TitleID, page.SlotID, page.EpisodeID)
	}
	if !page.Desired || !page.Available || page.Remaining || page.State != "available" || page.CollectionRevision != 7 {
		t.Fatalf("wanted facts = %+v, want the projected available row at revision 7", page)
	}
	if page.Files == nil || page.History == nil {
		t.Fatal("files/history must be nonnil")
	}
	if len(page.Files) != 1 || page.Files[0].ID != "9007199254741003" || page.Files[0].SizeBytes != "0" {
		t.Fatalf("first file = %+v, want exact id and the real zero size as \"0\"", page.Files)
	}
	if page.Files[0].QualityState != "unknown" {
		t.Fatalf("quality = %+v, want the honest unknown fact", page.Files[0])
	}
	if page.TotalFiles != 2 || page.TotalHistory != 2 {
		t.Fatalf("totals = %d/%d, want 2/2", page.TotalFiles, page.TotalHistory)
	}
	if page.FilesNextCursor == nil || page.HistoryNextCursor == nil {
		t.Fatal("both independent cursors must continue")
	}

	// Advancing only the file cursor leaves history at its first page.
	next, err := lib.EpisodeFulfillment(t.Context(), 1, bigID, FulfillmentQuery{
		SlotID: 9, Limit: 1, FileCursor: *page.FilesNextCursor,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Files) != 1 || next.Files[0].ID != "9007199254741004" || next.Files[0].SizeBytes != "42" {
		t.Fatalf("second file page = %+v", next.Files)
	}
	if next.FilesNextCursor != nil {
		t.Fatalf("file cursor must terminate at the last file, got %q", *next.FilesNextCursor)
	}
	if len(next.History) != 1 || next.History[0].ID != "9007199254741013" {
		t.Fatalf("history must restart independently = %+v", next.History)
	}
	if next.HistoryNextCursor == nil {
		t.Fatal("history cursor must still continue after the file cursor terminated")
	}

	// A forged cursor is invalid; a cursor from another episode is stale.
	if _, err := lib.EpisodeFulfillment(t.Context(), 1, bigID, FulfillmentQuery{SlotID: 9, FileCursor: "not-a-cursor"}); !errors.Is(err, ErrFulfillmentCursorInvalid) {
		t.Fatalf("forged cursor err = %v, want ErrFulfillmentCursorInvalid", err)
	}
	if _, err := lib.EpisodeFulfillment(t.Context(), 1, bigID+1, FulfillmentQuery{SlotID: 9, FileCursor: *page.FilesNextCursor}); !errors.Is(err, ErrFulfillmentCursorStale) {
		t.Fatalf("cross-episode cursor err = %v, want ErrFulfillmentCursorStale", err)
	}
	// Unknown episode is a clean not-found, never an empty success.
	if _, err := lib.EpisodeFulfillment(t.Context(), 1, 424242, FulfillmentQuery{SlotID: 9}); !errors.Is(err, ErrFulfillmentNotFound) {
		t.Fatalf("unknown episode err = %v, want ErrFulfillmentNotFound", err)
	}
	// The sibling episode has no files: nonnil empty collections, no leak.
	sibling, err := lib.EpisodeFulfillment(t.Context(), 1, bigID+1, FulfillmentQuery{SlotID: 9})
	if err != nil {
		t.Fatal(err)
	}
	if sibling.Files == nil || sibling.History == nil || len(sibling.Files) != 0 || sibling.TotalFiles != 0 {
		t.Fatalf("sibling = %+v, want nonnil empty fulfillment", sibling)
	}
}
