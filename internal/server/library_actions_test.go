package server

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestLibraryActionsServer proves the mounted Server delegates for the
// explicit version writer: refusing before Attach, then movie patch,
// version read/list and the bulk retirement guard through the same owner.
func TestLibraryActionsServer(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib := library.New(db)
	libID, err := lib.AddLibrary(ctx, library.LibrarySpec{
		Name:     "Movies",
		Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "any"},
		Template: []library.TemplateSlot{{Key: "hd", Primary: true}, {Key: "uhd"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	res, err := lib.AddMembership(ctx, library.MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatal(err)
	}

	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	unmonitored := false
	if _, _, err := srv.PatchMovie(ctx, int64(res.TitleID), library.MoviePatch{
		RequestID: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", ExpectedRevision: 1, Monitored: &unmonitored,
	}); err == nil {
		t.Fatal("unattached PatchMovie succeeded, want recovering refusal")
	}
	srv.Attach(Backend{DB: db, Library: lib, SchemaVersion: 4, Version: "test"})

	patched, status, err := srv.PatchMovie(ctx, int64(res.TitleID), library.MoviePatch{
		RequestID: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", ExpectedRevision: 1, Label: new("Main"),
	})
	if err != nil {
		t.Fatalf("PatchMovie: %v", err)
	}
	if status != "created" || patched.Policy.Revision != 2 || patched.Policy.Label != "Main" {
		t.Fatalf("patched = %+v %q", patched.Policy, status)
	}

	// Bulk unmonitor refuses whole through the server delegate.
	_, err = srv.PatchVersions(ctx, []library.VersionPatchItem{
		{SlotID: res.SlotIDs[1], Patch: library.VersionPatch{RequestID: "cccccccccccccccccccccccccccccccc", ExpectedRevision: 1, Monitored: &unmonitored}},
	})
	if !errors.Is(err, library.ErrRetirementRequired) {
		t.Fatalf("bulk unmonitor err = %v, want ErrRetirementRequired", err)
	}

	versions, err := srv.ListTitleVersions(ctx, res.TitleID)
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 || versions[0].Policy.Revision != 2 || versions[1].Policy.Revision != 1 {
		t.Fatalf("versions = %+v, want slot revisions 2 and 1", versions)
	}
	got, err := srv.ReadVersion(ctx, res.SlotIDs[0])
	if err != nil || got.Policy.Label != "Main" {
		t.Fatalf("ReadVersion = %+v %v", got.Policy, err)
	}
}
