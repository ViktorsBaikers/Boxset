package files

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// TestM07Retention proves the files consumer binds restored-bin retention to
// the sole fileplace adoption producer: adoption persists one trustworthy
// origin, a later poll reuses that origin instead of extending it, the
// deadline is seven days from adoption (never the media timestamp), and the
// entry stays purge-ineligible inside the window. Pressure shortening is a
// separate gate.
func TestM07Retention(t *testing.T) {
	ctx := t.Context()
	_, db, dir := catalogueTestService(t)
	root := filepath.Join(dir, "media")
	binPath := filepath.Join(root, ".boxset-recycle", "old.mkv")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatal(err)
	}
	body := []byte("restored bin bytes")
	if err := os.WriteFile(binPath, body, 0o644); err != nil {
		t.Fatal(err)
	}
	// An old media timestamp must not pull the retention deadline earlier:
	// the window runs from the recorded adoption instant.
	mtime := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(binPath, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, root)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	entry := fileplace.RestoredBinEntry{
		RootPath: root, RootID: "media", RelativePath: ".boxset-recycle/old.mkv",
		OriginalPath: "Old (2020)/old.mkv", SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(sum[:]),
	}
	now := time.Unix(1_700_000_000, 0).UTC()
	first, err := fileplace.AdoptRestoredBin(ctx, db, []fileplace.RestoredBinEntry{entry}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || !first[0].Created || first[0].AdoptedAt != now.Unix() {
		t.Fatalf("adoption = %+v", first)
	}
	if want := now.Add(fileplace.BinRetention).Unix(); first[0].RetainUntil != want {
		t.Fatalf("retain until = %d, want %d (7 days from adoption, not media mtime)", first[0].RetainUntil, want)
	}
	// Adoption is read-only over the media: the bin file keeps its bytes and
	// its old timestamp.
	info, err := os.Stat(binPath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(mtime) {
		t.Fatalf("media mtime changed by adoption: %v", info.ModTime())
	}

	// A restart/poll reuses the persisted origin; it never extends the window.
	later := now.Add(48 * time.Hour)
	again, err := fileplace.AdoptRestoredBin(ctx, db, []fileplace.RestoredBinEntry{entry}, later)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 || again[0].Created || again[0].ID != first[0].ID {
		t.Fatalf("repeat adoption = %+v, want the same row", again)
	}
	if again[0].AdoptedAt != first[0].AdoptedAt || again[0].RetainUntil != first[0].RetainUntil {
		t.Fatalf("repeat adoption moved the origin: %+v vs %+v", again[0], first[0])
	}

	// Inside the window the entry is never purge-eligible; at the deadline
	// measured from the original adoption it becomes eligible.
	if fileplace.BinPurgeEligible(time.Unix(first[0].AdoptedAt, 0), now.Add(6*24*time.Hour)) {
		t.Fatal("entry purge-eligible inside the retention window")
	}
	if !fileplace.BinPurgeEligible(time.Unix(first[0].AdoptedAt, 0), now.Add(fileplace.BinRetention)) {
		t.Fatal("entry still retained at the original deadline")
	}
}
