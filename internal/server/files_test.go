package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestM07CatalogueServer proves the mounted Server catalogue surface: the
// service lazy-builds from the attached store, scans a rooted tree, and
// the reopened installation still serves the same active inventory.
func TestM07CatalogueServer(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Movie.2024.mkv"), []byte("movie"), 0o644); err != nil {
		t.Fatal(err)
	}

	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	srv.Attach(Backend{DB: db, SchemaVersion: 4, Version: "test"})
	if srv.backend.Load().Files == nil {
		t.Fatal("Attach did not build the catalogue service from the store")
	}
	gen, err := srv.ScanCatalogue(t.Context(), root)
	if err != nil || gen.State != "complete" || gen.EntryCount != 1 {
		t.Fatalf("scan = %+v %v", gen, err)
	}
	report, err := srv.DiagnosePath(t.Context(), root)
	if err != nil || report.State != "available" || report.Case != "sensitive" || report.RootDigest == "" {
		t.Fatalf("diagnose = %+v %v", report, err)
	}
	if missing, err := srv.DiagnosePath(t.Context(), filepath.Join(dir, "missing")); err != nil || missing.State != "unavailable" {
		t.Fatalf("missing diagnose = %+v %v, want an unavailable report", missing, err)
	}
	view, err := srv.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen.ID || len(view.Observations) != 1 ||
		view.Observations[0].RawRelativePath != "Movie.2024.mkv" {
		t.Fatalf("catalogue = %+v %v", view, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	restarted.Attach(Backend{DB: reopened, SchemaVersion: 4, Version: "test"})
	afterRestart, err := restarted.Catalogue(t.Context())
	if err != nil || afterRestart.Generation == nil || afterRestart.Generation.ID != gen.ID ||
		len(afterRestart.Observations) != 1 {
		t.Fatalf("reopened catalogue = %+v %v", afterRestart, err)
	}
}
