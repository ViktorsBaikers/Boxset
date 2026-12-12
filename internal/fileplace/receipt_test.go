package fileplace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func binFixture(t *testing.T) (dir, rootPath string) {
	t.Helper()
	rootPath = t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootPath, BinDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	return rootPath, rootPath
}

func writeBinFile(t *testing.T, rootPath, name string) (string, int64) {
	t.Helper()
	body := []byte("restored bin bytes " + name)
	if err := os.WriteFile(filepath.Join(rootPath, BinDirectory, name), body, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:]), int64(len(body))
}

func TestRestoreBinAdoption(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rootPath, _ := binFixture(t)
	digest, size := writeBinFile(t, rootPath, "old.mkv")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, rootPath)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1_000_000, 0).UTC()
	entry := RestoredBinEntry{
		RootPath: rootPath, RootID: "media", RelativePath: BinDirectory + "/old.mkv",
		OriginalPath: "Old (2020)/old.mkv", SizeBytes: size, SHA256: digest,
	}
	first, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{entry}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(first) != 1 || !first[0].Created {
		t.Fatalf("adoption = %+v", first)
	}
	if first[0].RetainUntil != now.Add(BinRetention).Unix() {
		t.Fatalf("retention = %d", first[0].RetainUntil)
	}

	// A repeated restore converges on the same durable row.
	later := now.Add(2 * time.Hour)
	again, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{entry}, later)
	if err != nil {
		t.Fatal(err)
	}
	if len(again) != 1 || again[0].ID != first[0].ID || again[0].Created || again[0].AdoptedAt != first[0].AdoptedAt {
		t.Fatalf("repeat adoption = %+v first=%+v", again, first)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_bin_entry`).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("bin rows = %d, want 1", count)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// The 24-hour floor prevents an old adoption from becoming purgeable early.
	old := now.Add(-6 * 24 * time.Hour)
	if BinPurgeEligible(old, now) {
		t.Fatal("an old adoption inside the retention window became purgeable")
	}
	// The window runs from adoption, so seven days plus an epsilon is eligible
	// and a later observation never extends it.
	if !BinPurgeEligible(now, now.Add(BinRetention+time.Second)) {
		t.Fatal("an adoption older than seven days stayed retained")
	}
	if BinPurgeEligible(now, now.Add(BinRetention-time.Second)) {
		t.Fatal("an adoption inside seven days became purgeable")
	}
}

func TestRestoreBinAdoptionRefusesChangedAndHostileEntries(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rootPath, _ := binFixture(t)
	digest, size := writeBinFile(t, rootPath, "old.mkv")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, rootPath)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(2_000_000, 0).UTC()
	base := RestoredBinEntry{
		RootPath: rootPath, RootID: "media", RelativePath: BinDirectory + "/old.mkv",
		OriginalPath: "Old (2020)/old.mkv", SizeBytes: size, SHA256: digest,
	}
	if _, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{base}, now); err != nil {
		t.Fatal(err)
	}

	changed := base
	changed.SizeBytes++
	if _, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{changed}, now); err == nil {
		t.Fatal("a changed size was adopted over the recovered row")
	}
	changed = base
	changed.SHA256 = strings.Repeat("b", 64)
	if _, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{changed}, now); err == nil {
		t.Fatal("changed bytes were adopted over the recovered row")
	}

	// A preserved row that already owns these exact bytes is known evidence: the
	// restore keeps it as it is and never adopts over it.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE fileplace_bin_entry SET origin = 'preserved', state = 'present'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	kept, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{base}, now)
	if err != nil {
		t.Fatalf("an exact preserved row refused the restore: %v", err)
	}
	if len(kept) != 1 || kept[0].Created {
		t.Fatalf("preserved-row adoption = %+v", kept)
	}
	// A purged row with the same exact bytes is equally known and never rewritten.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE fileplace_bin_entry SET origin = 'adopted', state = 'purged'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	kept, err = AdoptRestoredBin(ctx, db, []RestoredBinEntry{base}, now)
	if err != nil {
		t.Fatalf("an exact purged row refused the restore: %v", err)
	}
	if len(kept) != 1 || kept[0].Created {
		t.Fatalf("purged-row adoption = %+v", kept)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var count int
		var origin, state string
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), origin, state FROM fileplace_bin_entry`).Scan(&count, &origin, &state); err != nil {
			return err
		}
		if count != 1 || origin != "adopted" || state != "purged" {
			t.Fatalf("preserved/purged row was overwritten: %d/%s/%s", count, origin, state)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A path outside the bin never reaches the store: absolute, parent traversal
	// and a live-media path all refuse under os.Root.
	live := []byte("not a bin entry")
	if err := os.WriteFile(filepath.Join(rootPath, "live.mkv"), live, 0o600); err != nil {
		t.Fatal(err)
	}
	liveSum := sha256.Sum256(live)
	for _, hostile := range []RestoredBinEntry{
		{RootPath: rootPath, RootID: "media", RelativePath: "/etc/passwd", OriginalPath: "x", SizeBytes: 1, SHA256: digest},
		{RootPath: rootPath, RootID: "media", RelativePath: "../old.mkv", OriginalPath: "x", SizeBytes: size, SHA256: digest},
		{RootPath: rootPath, RootID: "media", RelativePath: "live.mkv", OriginalPath: "x", SizeBytes: int64(len(live)), SHA256: hex.EncodeToString(liveSum[:])},
	} {
		if _, err := AdoptRestoredBin(ctx, db, []RestoredBinEntry{hostile}, now); err == nil {
			t.Fatalf("hostile bin path %q was adopted", hostile.RelativePath)
		}
	}
}

func TestAdoptRestoredBinsScansOnlyTheRootBin(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rootPath, _ := binFixture(t)
	digest, size := writeBinFile(t, rootPath, "old.mkv")
	if err := os.WriteFile(filepath.Join(rootPath, "live.mkv"), []byte("live"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, rootPath)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	adoptions, err := AdoptRestoredBins(ctx, db, time.Unix(3_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(adoptions) != 1 || adoptions[0].RelativePath != BinDirectory+"/old.mkv" {
		t.Fatalf("adoptions = %+v", adoptions)
	}
	var stored int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_bin_entry`).Scan(&stored); err != nil {
			return err
		}
		var storedSize int64
		var storedDigest string
		if err := tx.QueryRowContext(ctx, `SELECT size_bytes, sha256 FROM fileplace_bin_entry`).Scan(&storedSize, &storedDigest); err != nil {
			return err
		}
		if storedSize != size || storedDigest != digest {
			t.Fatalf("stored bin entry = %d/%s", storedSize, storedDigest)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if stored != 1 {
		t.Fatalf("stored rows = %d", stored)
	}
}

// TestRestoreBinScanKeepsExactPreservedAndPurgedRows proves the scan
// composition treats a pre-existing preserved or purged row whose bytes match
// exactly as known: the restore succeeds, adds no second row and never rewrites
// the evidence it already owns.
func TestRestoreBinScanKeepsExactPreservedAndPurgedRows(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	rootPath, _ := binFixture(t)
	digest, size := writeBinFile(t, rootPath, "kept.mkv")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, rootPath); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_bin_entry
			(revision, root_id, relative_path, original_path, file_id, slot_id, size_bytes, sha256,
			 origin, preserved_at, adopted_at, state)
			VALUES (1, 'media', ?, 'Old (2020)/old.mkv', NULL, NULL, ?, ?, 'preserved', 1, NULL, 'present')`,
			BinDirectory+"/kept.mkv", size, digest)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	adoptions, err := AdoptRestoredBins(ctx, db, time.Unix(5_000_000, 0))
	if err != nil {
		t.Fatalf("scan over an exact preserved row: %v", err)
	}
	if len(adoptions) != 1 || adoptions[0].Created {
		t.Fatalf("adoptions = %+v", adoptions)
	}
	check := func(origin, state string) {
		t.Helper()
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var count int
			var storedOrigin, storedState string
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), origin, state FROM fileplace_bin_entry`).
				Scan(&count, &storedOrigin, &storedState); err != nil {
				return err
			}
			if count != 1 || storedOrigin != origin || storedState != state {
				t.Fatalf("bin row = %d/%s/%s, want 1/%s/%s", count, storedOrigin, storedState, origin, state)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check("preserved", "present")

	// A purged row with the same exact bytes is known too.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE fileplace_bin_entry SET origin = 'adopted', state = 'purged'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	adoptions, err = AdoptRestoredBins(ctx, db, time.Unix(5_000_001, 0))
	if err != nil {
		t.Fatalf("scan over an exact purged row: %v", err)
	}
	if len(adoptions) != 1 || adoptions[0].Created {
		t.Fatalf("purged scan adoptions = %+v", adoptions)
	}
	check("adopted", "purged")
}

// TestAdoptRestoredBinsSkipsUnavailableAndChangedRoots proves a root whose
// probe did not report available is deferred, while an available root whose
// path is not mounted refuses instead of counting an empty bin.
func TestAdoptRestoredBinsSkipsUnavailableAndChangedRoots(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	available, _ := binFixture(t)
	writeBinFile(t, available, "adopted.mkv")
	changed, _ := binFixture(t)
	writeBinFile(t, changed, "changed.mkv")
	missing := filepath.Join(t.TempDir(), "unmounted")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, root := range []struct{ id, path, state string }{
			{"media", available, "available"},
			{"changed", changed, "changed"},
			{"missing", missing, "unavailable"},
		} {
			if _, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
				VALUES (?, ?, 1, ?, 1, 1)`, root.id, root.path, root.state); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	adoptions, err := AdoptRestoredBins(ctx, db, time.Unix(4_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if len(adoptions) != 1 || adoptions[0].RootID != "media" {
		t.Fatalf("adoptions = %+v", adoptions)
	}

	// An available root that is no longer mounted is not an empty bin.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE fileplace_root SET path = ? WHERE id = 'media'`, missing)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AdoptRestoredBins(ctx, db, time.Unix(4_000_001, 0)); err == nil {
		t.Fatal("a missing available root was treated as an empty bin")
	}
}

// TestHandoffReceipt proves the immutable local handoff receipt reads back
// by exact handoff identity, a foreign identity refuses, and the widened
// handoff work kind is admitted by the applied schema.
func TestHandoffReceipt(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	digest := strings.Repeat("a", 64)
	subjectKey := strings.Repeat("b", 64)
	receiptSHA := strings.Repeat("c", 64)
	err = db.Write(ctx, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('hole', 1, 'torrent_blackhole', 'Hole', 1, 'torrent', 5, 'torrent_blackhole', '1', '1',
				'https', 'blackhole.invalid', 443, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (2, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (3, 2, NULL, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (4, 'magnet', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 2, 3, 'rel-1', 5, 'torrent', 'Dune', 4, '{"title":"Dune","protocol":"torrent"}', 1)`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Dune')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (1, 1, 'primary', 'Dune', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (6, 'aaaaaaaaaaaa', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + subjectKey + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + digest + `', '` + digest + `', 999999999, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'hole', 1, 6, 'aaaaaaaaaaaa', 'user', '` + subjectKey + `', 'torrent', 'rel-1', 'accepted', 1, 1, 1)`,
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (1, 1, 'hole', 1, 5, 2, 3, 4, 6, 'torrent', 'magnet', 'Dune', '` + digest + `', '` + digest + `', 'pending', 1, 1, 1)`,
			`INSERT INTO fileplace_file_operation (id, revision, work_kind, state, authority_id, source_root, source_path,
				destination_root, destination_path, created_at, updated_at)
			 VALUES (1, 1, 'handoff', 'accepted', 6, 'hole', 'magnet', 'hole', 'object.magnet', 1, 1)`,
			`INSERT INTO handoff (id, revision, submission_intent_id, operation_id, execution_id, client_id, kind,
				payload_digest, state, downstream_state, object_count, reason, created_at, updated_at)
			 VALUES (1, 1, 1, 1, 6, 'hole', 'magnet', '` + digest + `', 'handed_off', 'unknown', 1, 'downstream_unknown', 1, 1)`,
			`INSERT INTO handoff_receipt (id, handoff_id, operation_id, sha256, state, committed_at)
			 VALUES (1, 1, 1, '` + receiptSHA + `', 'verified', 2)`,
		} {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	placer := &Placer{DB: db}
	ref, err := placer.ReadHandoffReceipt(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if ref.ID != 1 || ref.HandoffID != 1 || ref.OperationID != 1 || ref.SHA256 != receiptSHA || ref.State != "verified" || ref.CommittedAt != 2 {
		t.Fatalf("receipt = %+v", ref)
	}
	if _, err := placer.ReadHandoffReceipt(ctx, 999); !errors.Is(err, ErrHandoffReceiptNotFound) {
		t.Fatalf("foreign receipt err = %v, want ErrHandoffReceiptNotFound", err)
	}
}
