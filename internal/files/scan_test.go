package files

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// TestM07Scan proves bounded complete verification: full enumeration/stat
// regardless of parent mtimes, probe skipping only for unchanged stats,
// in-place and nested change detection, missing inferred only on a
// complete pass, partial passes retaining the last complete inventory,
// and resume of a staging generation (P12 cohorts; P20 SSD/HDD timing is
// separately admitted and not claimed here).
func TestM07Scan(t *testing.T) {
	svc, db, dir := catalogueTestService(t)
	ctx := t.Context()
	root := filepath.Join(dir, "media")
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	write := func(rel, body string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	write("Movie.2024.mkv", strings2(100))
	write("sub/Show.S01E01.mp4", strings2(50))
	write("notes.txt", "n")
	write("poster.jpg", "p")

	t.Run("initial complete verification enumerates and stats everything", func(t *testing.T) {
		d, err := svc.Verify(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if d.State != ScanStateComplete || !d.CoverageComplete || d.Generation.State != StateComplete {
			t.Fatalf("delta = %+v", d)
		}
		if d.Enumerated != 4 || d.Statted != 4 || d.Probed != 4 || d.ProbeSkipped != 0 {
			t.Fatalf("counts enum %d stat %d probed %d skipped %d, want 4/4/4/0", d.Enumerated, d.Statted, d.Probed, d.ProbeSkipped)
		}
		if len(d.Added) != 4 || len(d.Changed) != 0 || len(d.Missing) != 0 {
			t.Fatalf("added %v changed %v missing %v", d.Added, d.Changed, d.Missing)
		}
	})

	t.Run("unchanged re-verify stats all, probes none, parent mtimes ignored", func(t *testing.T) {
		// Backdate every directory: a parent-mtime shortcut would skip
		// these subtrees; enumeration must still see all four files.
		for _, sub := range []string{root, filepath.Join(root, "sub")} {
			if err := os.Chtimes(sub, old, old); err != nil {
				t.Fatal(err)
			}
		}
		d, err := svc.Verify(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if d.Enumerated != 4 || d.Statted != 4 || d.Probed != 0 || d.ProbeSkipped != 4 || d.Unchanged != 4 {
			t.Fatalf("counts enum %d stat %d probed %d skipped %d unchanged %d", d.Enumerated, d.Statted, d.Probed, d.ProbeSkipped, d.Unchanged)
		}
		if len(d.Added) != 0 || len(d.Changed) != 0 || len(d.Missing) != 0 {
			t.Fatalf("added %v changed %v missing %v, want all empty", d.Added, d.Changed, d.Missing)
		}
	})

	t.Run("in-place change and nested addition are detected", func(t *testing.T) {
		write("Movie.2024.mkv", strings2(200))
		write("sub/Show.S01E02.mp4", strings2(60))
		// Restore the parent dir mtime so only full enumeration can see it.
		if err := os.Chtimes(filepath.Join(root, "sub"), old, old); err != nil {
			t.Fatal(err)
		}
		d, err := svc.Verify(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if d.Enumerated != 5 || d.Probed != 2 || d.ProbeSkipped != 3 {
			t.Fatalf("counts enum %d probed %d skipped %d, want 5/2/3", d.Enumerated, d.Probed, d.ProbeSkipped)
		}
		if len(d.Changed) != 1 || d.Changed[0] != "Movie.2024.mkv" {
			t.Fatalf("changed = %v", d.Changed)
		}
		if len(d.Added) != 1 || d.Added[0] != "sub/Show.S01E02.mp4" {
			t.Fatalf("added = %v", d.Added)
		}
	})

	t.Run("missing is inferred only from a complete pass", func(t *testing.T) {
		if err := os.Remove(filepath.Join(root, "notes.txt")); err != nil {
			t.Fatal(err)
		}
		d, err := svc.Verify(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if !d.CoverageComplete || len(d.Missing) != 1 || d.Missing[0] != "notes.txt" {
			t.Fatalf("missing = %v complete %v", d.Missing, d.CoverageComplete)
		}
	})

	t.Run("partial pass seals partial and retains the last complete inventory", func(t *testing.T) {
		locked := filepath.Join(root, "locked")
		write("locked/hidden.mkv", "h")
		// Restore a visible file first so the retained view has content.
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		before, err := svc.Catalogue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		d, err := svc.Verify(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if d.State != ScanStatePartial || d.CoverageComplete || len(d.Missing) != 0 {
			t.Fatalf("partial delta = %+v, want partial with no missing inference", d)
		}
		after, err := svc.Catalogue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if after.Generation == nil || before.Generation == nil || after.Generation.ID != before.Generation.ID {
			t.Fatalf("active generation changed under partial: before %+v after %+v", before.Generation, after.Generation)
		}
	})

	t.Run("resume completes the same staging generation", func(t *testing.T) {
		var genID int64
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			genID, err = storedb.New(tx).InsertCatalogueGeneration(ctx, storedb.InsertCatalogueGenerationParams{
				RootPath: root, CreatedAt: 1705028645,
			})
			if err != nil {
				return err
			}
			_, _, err = InsertObservationTx(ctx, tx, genID, ObservationInput{
				RawRelativePath: "Movie.2024.mkv", SizeBytes: 200,
				MtimeNs: old.UnixNano(), Kind: KindMedia, Classification: ClassCandidate,
			}, 1705028645)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(filepath.Join(root, "locked"), 0o755); err != nil {
			t.Fatal(err)
		}
		d, err := svc.Verify(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if d.Generation.ID != genID || d.State != ScanStateComplete {
			t.Fatalf("resumed delta generation = %d state %q, want same staging %d complete", d.Generation.ID, d.State, genID)
		}
		view, err := svc.Catalogue(ctx)
		if err != nil || view.Generation == nil || view.Generation.ID != genID {
			t.Fatalf("catalogue after resume = %+v %v", view.Generation, err)
		}
	})

	t.Run("reopen retains the verified generation", func(t *testing.T) {
		before, err := svc.Catalogue(ctx)
		if err != nil || before.Generation == nil {
			t.Fatalf("before reopen = %+v %v", before.Generation, err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := store.Open(ctx, filepath.Join(dir, "store.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = reopened.Close() })
		fresh := New(reopened, Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
		after, err := fresh.Catalogue(ctx)
		if err != nil || after.Generation == nil || after.Generation.ID != before.Generation.ID {
			t.Fatalf("after reopen generation = %+v %v, want retained %d", after.Generation, err, before.Generation.ID)
		}
	})
}

func strings2(n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = 'x'
	}
	return string(b)
}
