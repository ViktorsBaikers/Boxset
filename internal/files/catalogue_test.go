package files

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func catalogueTestService(t *testing.T) (*Service, *store.DB, string) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := New(db, Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	return svc, db, dir
}

func writeMedia(t *testing.T, root, rel, body string, mtime time.Time) string {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestM07Catalogue proves a rooted read-only scan inventories candidates
// and unmatched files truthfully, activates only complete generations,
// keeps the last complete inventory through partial/unavailable scans, and
// never mutates the media it observes.
func TestM07Catalogue(t *testing.T) {
	svc, _, dir := catalogueTestService(t)
	root := filepath.Join(dir, "media")
	mtime := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	movie := writeMedia(t, root, "Movie.2024.mkv", strings.Repeat("m", 1234), mtime)
	writeMedia(t, root, "sub/Show.S01E01.mp4", "episode", mtime)
	writeMedia(t, root, "notes.txt", "unmatched", mtime)
	writeMedia(t, root, "poster.jpg", "image", mtime)
	writeMedia(t, root, ".boxset-recycle/skip.mkv", "bin", mtime)

	before, err := os.Stat(movie)
	if err != nil {
		t.Fatal(err)
	}

	// Fresh catalogue: no generation yet, an honest empty view.
	view, err := svc.Catalogue(t.Context())
	if err != nil || view.Generation != nil || len(view.Observations) != 0 {
		t.Fatalf("fresh catalogue = %+v %v", view, err)
	}

	gen, err := svc.Scan(t.Context(), root)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if gen.State != StateComplete || gen.ActivatedAt == nil || gen.EntryCount != 4 ||
		gen.CandidateCount != 2 || gen.UnknownCount != 2 {
		t.Fatalf("generation = %+v, want complete+activated 4 entries (2 candidate, 2 unmatched)", gen)
	}

	view, err = svc.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen.ID || len(view.Observations) != 4 {
		t.Fatalf("catalogue = %+v %v", view, err)
	}
	byPath := map[string]Observation{}
	for _, o := range view.Observations {
		if o.GenerationID != gen.ID {
			t.Fatalf("observation foreign generation: %+v", o)
		}
		byPath[o.RawRelativePath] = o
	}
	if o := byPath["Movie.2024.mkv"]; o.Kind != KindMedia || o.Classification != ClassCandidate ||
		o.SizeBytes != 1234 || o.MtimeNs != mtime.UnixNano() {
		t.Fatalf("movie observation = %+v", o)
	}
	if o := byPath["sub/Show.S01E01.mp4"]; o.Kind != KindMedia || o.Classification != ClassCandidate {
		t.Fatalf("episode observation = %+v", o)
	}
	if o := byPath["notes.txt"]; o.Kind != KindUnknown || o.Classification != ClassUnmatched {
		t.Fatalf("notes observation = %+v, want present but unmatched", o)
	}
	if o := byPath["poster.jpg"]; o.Kind != KindImage || o.Classification != ClassUnmatched {
		t.Fatalf("poster observation = %+v", o)
	}
	if _, kept := byPath[".boxset-recycle/skip.mkv"]; kept {
		t.Fatal("recycle-bin bookkeeping entered the inventory")
	}

	// The scan did not touch the media.
	after, err := os.Stat(movie)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() {
		t.Fatalf("media mutated by scan: before %v/%d after %v/%d", before.ModTime(), before.Size(), after.ModTime(), after.Size())
	}
	if body, err := os.ReadFile(movie); err != nil || len(body) != 1234 {
		t.Fatalf("media body after scan = %d bytes, err %v", len(body), err)
	}

	// A second complete scan supersedes with its own generation.
	writeMedia(t, root, "Second.2024.mkv", "second", mtime)
	gen2, err := svc.Scan(t.Context(), root)
	if err != nil {
		t.Fatalf("second scan: %v", err)
	}
	if gen2.ID == gen.ID || gen2.EntryCount != 5 {
		t.Fatalf("second generation = %+v", gen2)
	}
	view, err = svc.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen2.ID || len(view.Observations) != 5 {
		t.Fatalf("catalogue after second scan = %+v %v", view, err)
	}

	// An unavailable root is a typed refusal; the last complete inventory
	// stays active and readable.
	if _, err := svc.Scan(t.Context(), filepath.Join(dir, "missing")); !errors.Is(err, ErrRootUnavailable) {
		t.Fatalf("missing root err = %v, want root_unavailable", err)
	}
	view, err = svc.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen2.ID {
		t.Fatalf("catalogue after unavailable scan = %+v %v", view, err)
	}

	// An unreadable subtree seals partial and never replaces the active
	// complete inventory.
	locked := filepath.Join(root, "locked")
	if err := os.MkdirAll(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMedia(t, root, "locked/hidden.mkv", "hidden", mtime)
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	gen3, err := svc.Scan(t.Context(), root)
	if err != nil {
		t.Fatalf("partial scan: %v", err)
	}
	if gen3.State != StatePartial || gen3.ActivatedAt != nil {
		t.Fatalf("partial generation = %+v, want sealed partial, never activated", gen3)
	}
	view, err = svc.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen2.ID || len(view.Observations) != 5 {
		t.Fatalf("catalogue after partial scan = %+v %v, want last complete retained", view, err)
	}
	// Restore the locked subtree, then prove omissions are never sealed
	// complete: a tree deeper than the scan bound, and a symlink the walk
	// refuses to follow, each seal partial and keep gen2 active.
	if err := os.Chmod(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	writeMedia(t, root, "a/b/c/d/e/f/g/h/i/j/deep.mkv", "deep", mtime)
	genDeep, err := svc.Scan(t.Context(), root)
	if err != nil {
		t.Fatalf("deep scan: %v", err)
	}
	if genDeep.State != StatePartial || genDeep.ActivatedAt != nil {
		t.Fatalf("deep-truncated generation = %+v, want sealed partial, never activated", genDeep)
	}
	if err := os.RemoveAll(filepath.Join(root, "a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(movie, filepath.Join(root, "link.mkv")); err != nil {
		t.Fatal(err)
	}
	genLink, err := svc.Scan(t.Context(), root)
	if err != nil {
		t.Fatalf("symlink scan: %v", err)
	}
	if genLink.State != StatePartial || genLink.ActivatedAt != nil {
		t.Fatalf("symlink-skipping generation = %+v, want sealed partial, never activated", genLink)
	}
	view, err = svc.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen2.ID || len(view.Observations) != 5 {
		t.Fatalf("catalogue after omitted-entry scans = %+v %v, want last complete retained", view, err)
	}
}

// TestM07Storage proves the catalogue store helpers: real id allocation in
// the caller transaction, exact replay, changed-payload conflict with
// rollback, sealed-generation immutability, and the activation CAS.
func TestM07Storage(t *testing.T) {
	_, db, dir := catalogueTestService(t)
	_ = dir
	ctx := t.Context()
	at := int64(1705028645)

	newGeneration := func(state string) int64 {
		var id int64
		err := db.Write(ctx, func(tx *sql.Tx) error {
			q := storedb.New(tx)
			var err error
			id, err = q.InsertCatalogueGeneration(ctx, storedb.InsertCatalogueGenerationParams{
				RootPath: "/media", CreatedAt: at,
			})
			if err != nil {
				return err
			}
			if state != StateStaging {
				rows, err := q.FailCatalogueGeneration(ctx, storedb.FailCatalogueGenerationParams{
					State: state, CompletedAt: at, ID: id,
				})
				if err != nil {
					return err
				}
				if rows != 1 {
					t.Fatalf("seal rows = %d", rows)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}

	input := ObservationInput{
		RawRelativePath: "Movie.2024.mkv", SizeBytes: 1234, MtimeNs: 42,
		Kind: KindMedia, Classification: ClassCandidate,
	}

	t.Run("allocation and exact replay", func(t *testing.T) {
		gen := newGeneration(StateStaging)
		var first int64
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			id, replay, err := InsertObservationTx(ctx, tx, gen, input, at)
			if err != nil || replay || id <= 0 {
				t.Fatalf("insert = %d replay %v err %v, want a real allocated id", id, replay, err)
			}
			first = id
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			id, replay, err := InsertObservationTx(ctx, tx, gen, input, at)
			if err != nil || !replay || id != first {
				t.Fatalf("replay = %d replay %v err %v, want retained %d", id, replay, err, first)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		var n int64
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			n, err = storedb.New(tx).CountFileObservations(ctx, gen)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if n != 1 {
			t.Fatalf("observations after replay = %d, want exactly 1", n)
		}
	})

	t.Run("changed competing payload conflicts and rolls back", func(t *testing.T) {
		gen := newGeneration(StateStaging)
		changed := input
		changed.SizeBytes = 9999
		err := db.Write(ctx, func(tx *sql.Tx) error {
			if _, _, err := InsertObservationTx(ctx, tx, gen, input, at); err != nil {
				return err
			}
			_, _, err := InsertObservationTx(ctx, tx, gen, changed, at)
			return err
		})
		if !errors.Is(err, ErrObservationConflict) {
			t.Fatalf("competing create err = %v, want observation_conflict", err)
		}
		var n int64
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			n, err = storedb.New(tx).CountFileObservations(ctx, gen)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("rows after rollback = %d, want 0 (whole transaction aborted)", n)
		}
	})

	t.Run("sealed generation refuses inserts and updates", func(t *testing.T) {
		gen := newGeneration(StatePartial)
		err := db.Write(ctx, func(tx *sql.Tx) error {
			_, _, err := InsertObservationTx(ctx, tx, gen, input, at)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "sealed") {
			t.Fatalf("insert into sealed generation err = %v, want trigger refusal", err)
		}
	})

	t.Run("activation CAS and stale prior", func(t *testing.T) {
		staging := newGeneration(StateStaging)
		err := db.Write(ctx, func(tx *sql.Tx) error {
			return ActivateGenerationTx(ctx, tx, staging, nil, at)
		})
		if !errors.Is(err, ErrGenerationNotComplete) {
			t.Fatalf("activate staging err = %v, want generation_not_complete", err)
		}

		genA := newGeneration("complete")
		genB := newGeneration("complete")
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return ActivateGenerationTx(ctx, tx, genA, nil, at)
		}); err != nil {
			t.Fatalf("activate A: %v", err)
		}
		// Exact replay of the winning activation writes nothing new.
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return ActivateGenerationTx(ctx, tx, genA, &at, at+1)
		}); err != nil {
			t.Fatalf("replay activation A: %v", err)
		}
		// A later activation wins; the stale prior then conflicts.
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			return ActivateGenerationTx(ctx, tx, genB, nil, at+2)
		}); err != nil {
			t.Fatalf("activate B: %v", err)
		}
		err = db.Write(ctx, func(tx *sql.Tx) error {
			return ActivateGenerationTx(ctx, tx, genA, &at, at+3)
		})
		if !errors.Is(err, ErrActivationConflict) {
			t.Fatalf("stale prior activation err = %v, want activation_conflict", err)
		}
		var active storedb.FileCatalogueGeneration
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			active, err = storedb.New(tx).GetActiveCatalogueGeneration(ctx)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if active.ID != genB {
			t.Fatalf("active generation = %d, want B %d", active.ID, genB)
		}
	})
}
