package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestOpsHistoricalBin proves the durable historical-bin adoption
// projection: eligibility runs from the one persisted adoption
// origin (never media mtime), repeat adoption and reopen reuse it,
// the 24-hour pressure floor and seven-day normal retention stay
// distinct buckets, and an undated entry is a visible hold. Reads
// purge nothing and expose no purge affordance.
func TestOpsHistoricalBin(t *testing.T) {
	type rootSpec struct {
		ID    string `json:"id"`
		State string `json:"state"`
	}
	type entrySpec struct {
		RelativePath    string `json:"relativePath"`
		RootID          string `json:"rootID"`
		AdoptedAgeHours *int64 `json:"adoptedAgeHours"`
	}
	var fixture struct {
		Roots   []rootSpec  `json:"roots"`
		Entries []entrySpec `json:"entries"`
	}
	raw, err := os.ReadFile("testdata/ops-bin-origin.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	digest := strings.Repeat("a", 64)

	seed := func(t *testing.T, db *store.DB) {
		t.Helper()
		now := time.Now().UTC().Unix()
		err := db.Write(t.Context(), func(tx *sql.Tx) error {
			for _, root := range fixture.Roots {
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
					VALUES (?, ?, 1, ?, 1, 1)`, root.ID, t.TempDir(), root.State); err != nil {
					return err
				}
			}
			for _, entry := range fixture.Entries {
				var adopted any
				if entry.AdoptedAgeHours != nil {
					adopted = now - *entry.AdoptedAgeHours*3600
				}
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_bin_entry
					(revision, root_id, relative_path, original_path, size_bytes, sha256, origin, preserved_at, adopted_at, state)
					VALUES (1, ?, ?, 'orig.mkv', 3, ?, 'adopted', ?, ?, 'adopted')`,
					entry.RootID, entry.RelativePath, digest, now, adopted); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	t.Run("buckets_and_dating_hold_admin_only", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		seed(t, in.db)
		admin := cookie.Name + "=" + cookie.Value
		got, code, _ := recoveryGET(t, in, admin)
		if code != http.StatusOK || got.Bin == nil {
			t.Fatalf("admin GET = %d bin=%+v", code, got.Bin)
		}
		// protected: 1h + stranded 2h; pressure: 25h; eligible: 192h;
		// unknown origin: the undated entry, held for review.
		want := struct{ adopted, protected, pressure, eligible, unknown, unavailable int64 }{5, 2, 1, 1, 1, 1}
		b := got.Bin
		if b.Adopted != want.adopted || b.Protected != want.protected ||
			b.PressureEligible != want.pressure || b.Eligible != want.eligible ||
			b.UnknownOrigin != want.unknown || b.UnavailableRoots != want.unavailable {
			t.Fatalf("bin = %+v, want %+v", b, want)
		}
		if !got.ReviewRequired || got.OverallReady {
			t.Fatalf("undated entry must hold overall readiness: %+v", got)
		}

		if _, err := auth.CreateUser(t.Context(), in.db, auth.NewHasher(), "bin-member", password, auth.RoleMember); err != nil {
			t.Fatal(err)
		}
		w := request(in.h, "POST", "/api/v1/session", credentials("bin-member"))
		if w.Code != http.StatusCreated {
			t.Fatalf("member sign in = %d", w.Code)
		}
		member := w.Result().Cookies()[0].Name + "=" + w.Result().Cookies()[0].Value
		mgot, mcode, mbody := recoveryGET(t, in, member)
		if mcode != http.StatusOK || mgot.Bin != nil || strings.Contains(mbody, `"bin"`) {
			t.Fatalf("member bin leak: code=%d bin=%+v body=%s", mcode, mgot.Bin, mbody)
		}
	})

	t.Run("old_mtime_recent_origin_reused_on_repeat_and_reopen", func(t *testing.T) {
		ctx := t.Context()
		rootPath := t.TempDir()
		if err := os.MkdirAll(filepath.Join(rootPath, fileplace.BinDirectory), 0o700); err != nil {
			t.Fatal(err)
		}
		body := []byte("old bytes")
		media := filepath.Join(rootPath, fileplace.BinDirectory, "old-mtime.mkv")
		if err := os.WriteFile(media, body, 0o600); err != nil {
			t.Fatal(err)
		}
		adoptedAt := time.Now().UTC().Add(-25 * time.Hour)
		old := time.Now().UTC().Add(-30 * 24 * time.Hour)
		if err := os.Chtimes(media, old, old); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(body)
		entry := fileplace.RestoredBinEntry{
			RootPath: rootPath, RootID: "media",
			RelativePath: fileplace.BinDirectory + "/old-mtime.mkv",
			OriginalPath: "Old (2020)/old-mtime.mkv",
			SizeBytes:    int64(len(body)), SHA256: hex.EncodeToString(sum[:]),
		}
		dbPath := filepath.Join(t.TempDir(), "boxset.db")
		open := func() *store.DB {
			db, err := store.Open(ctx, dbPath, store.Options{})
			if err != nil {
				t.Fatal(err)
			}
			return db
		}
		var firstID, persistedAt int64
		db := open()
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
				VALUES ('media', ?, 1, 'available', 1, 1)`, rootPath)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		first, err := fileplace.AdoptRestoredBin(ctx, db, []fileplace.RestoredBinEntry{entry}, adoptedAt)
		if err != nil || len(first) != 1 || !first[0].Created {
			t.Fatalf("adoption = %+v err=%v", first, err)
		}
		firstID = first[0].ID
		if first[0].AdoptedAt != adoptedAt.Unix() {
			t.Fatalf("origin = %d, want adoption time %d (never the old mtime)", first[0].AdoptedAt, adoptedAt.Unix())
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		db = open()
		defer func() { _ = db.Close() }()
		again, err := fileplace.AdoptRestoredBin(ctx, db, []fileplace.RestoredBinEntry{entry}, time.Now().UTC())
		if err != nil || len(again) != 1 || again[0].Created || again[0].ID != firstID || again[0].AdoptedAt != adoptedAt.Unix() {
			t.Fatalf("reopen repeat = %+v err=%v, want same durable origin", again, err)
		}
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM fileplace_bin_entry`).Scan(&count); err != nil {
				return err
			}
			if count != 1 {
				t.Fatalf("bin rows = %d, want 1 reused origin row", count)
			}
			return tx.QueryRowContext(ctx, `SELECT adopted_at FROM fileplace_bin_entry WHERE id = ?`, firstID).Scan(&persistedAt)
		}); err != nil {
			t.Fatal(err)
		}
		if persistedAt != adoptedAt.Unix() {
			t.Fatalf("persisted origin = %d, want %d", persistedAt, adoptedAt.Unix())
		}
		// The same origin sits past the 24-hour floor but inside
		// normal seven-day retention: pressure-only, never normal.
		if !fileplace.BinPurgeEligible(adoptedAt, adoptedAt.Add(fileplace.BinRetention)) ||
			fileplace.BinPurgeEligible(adoptedAt, adoptedAt.Add(fileplace.BinFloor)) {
			t.Fatal("normal eligibility must run seven days from origin, not the 24h floor")
		}
	})
}
