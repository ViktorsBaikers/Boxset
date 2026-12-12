package server

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestVersionDestinationServer proves the mounted Server surface resolves
// through the attached Library and root registry, and refusing before
// Attach is recovering rather than a fabricated binding.
func TestVersionDestinationServer(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib := library.New(db)
	libID, err := lib.AddLibrary(t.Context(), library.LibrarySpec{
		Name: "Movies", Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := lib.AddMembership(t.Context(), library.MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatal(err)
	}
	if err := lib.RecordFile(t.Context(), library.FileRecord{SlotID: res.SlotIDs[0], RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 1}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lib.BackfillVersions(t.Context()); err != nil {
		t.Fatal(err)
	}
	rootDir := filepath.Join(dir, "root")
	if err := os.MkdirAll(filepath.Join(rootDir, "Movies", "Film"), 0o755); err != nil {
		t.Fatal(err)
	}
	roots := fileplace.NewRegistry()
	if err := roots.Register("media", rootDir); err != nil {
		t.Fatal(err)
	}
	if _, err := roots.ObserveRoot(t.Context(), "media"); err != nil {
		t.Fatal(err)
	}

	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := srv.VersionDestination(t.Context(), res.SlotIDs[0]); err == nil {
		t.Fatal("unattached server resolved a destination, want recovering refusal")
	}
	srv.Attach(Backend{DB: db, Library: lib, Roots: roots, SchemaVersion: 4, Version: "test"})
	got, err := srv.VersionDestination(t.Context(), res.SlotIDs[0])
	if err != nil {
		t.Fatalf("VersionDestination: %v", err)
	}
	if got.State != "resolved" || got.TitleRelativeFolder != "Movies/Film" || got.RootID != "media" {
		t.Fatalf("binding = %+v, want resolved media Movies/Film", got)
	}
}
