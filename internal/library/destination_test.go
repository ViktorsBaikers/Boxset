package library

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// m05World builds a store with one library and one movie title/slot.
func m05World(t *testing.T) (*Library, *store.DB, SlotID) {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	lib := New(db)
	libID, err := lib.AddLibrary(t.Context(), LibrarySpec{
		Name: "Movies", Defaults: LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
		Template: []TemplateSlot{{Key: "hd", Primary: true}},
	})
	if err != nil {
		t.Fatalf("AddLibrary: %v", err)
	}
	res, err := lib.AddMembership(t.Context(), MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	if len(res.SlotIDs) != 1 {
		t.Fatalf("slots = %v, want 1", res.SlotIDs)
	}
	return lib, db, res.SlotIDs[0]
}

func m05Root(t *testing.T) (*fileplace.Registry, string) {
	t.Helper()
	dir := t.TempDir()
	roots := fileplace.NewRegistry()
	if err := roots.Register("media", dir); err != nil {
		t.Fatalf("Register: %v", err)
	}
	if _, err := roots.ObserveRoot(t.Context(), "media"); err != nil {
		t.Fatalf("ObserveRoot: %v", err)
	}
	return roots, dir
}

func TestM05Destination(t *testing.T) {
	t.Run("resolved already-in-place file", func(t *testing.T) {
		lib, _, slotID := m05World(t)
		roots, dir := m05Root(t)
		folder := filepath.Join(dir, "Movies", "Film")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "Film.mkv"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotID, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 1}); err != nil {
			t.Fatalf("RecordFile: %v", err)
		}
		got, err := lib.VersionDestination(t.Context(), roots, slotID)
		if err != nil {
			t.Fatalf("VersionDestination: %v", err)
		}
		if got.State != "resolved" || got.Reason != "" {
			t.Fatalf("binding = %+v, want resolved with no reason", got)
		}
		if got.TitleRelativeFolder != "Movies/Film" || got.RootID != "media" || got.RootRevision != 1 {
			t.Fatalf("binding = %+v, want media/1 Movies/Film", got)
		}
		key, ok := roots.PathKey("media", "Movies/Film")
		if !ok {
			t.Fatal("no path key")
		}
		sum := sha256.Sum256(key)
		if got.PathKeyDigest != hex.EncodeToString(sum[:]) {
			t.Fatalf("digest = %q, want probed key digest %q", got.PathKeyDigest, hex.EncodeToString(sum[:]))
		}
	})

	t.Run("unavailable root retains stored folder", func(t *testing.T) {
		lib, db, slotID := m05World(t)
		roots, _ := m05Root(t)
		if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotID, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 1}); err != nil {
			t.Fatal(err)
		}
		_, _, err := lib.BackfillVersions(t.Context())
		if err != nil {
			t.Fatalf("BackfillVersions: %v", err)
		}
		// Stored row under an unregistered root keeps its folder verbatim.
		err = db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(),
				`UPDATE version_destination SET root_id='gone', title_relative_folder='Movies/Film' WHERE slot_id=?`, slotID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := lib.VersionDestination(t.Context(), roots, slotID)
		if err != nil {
			t.Fatalf("VersionDestination: %v", err)
		}
		if got.State != "unavailable" || got.Reason != "root_unavailable" {
			t.Fatalf("binding = %+v, want unavailable/root_unavailable", got)
		}
		if got.TitleRelativeFolder != "Movies/Film" || got.RootID != "gone" {
			t.Fatalf("binding = %+v, stored folder must be retained", got)
		}
	})

	t.Run("changed root revision", func(t *testing.T) {
		lib, db, slotID := m05World(t)
		roots, _ := m05Root(t)
		if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotID, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 1}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := lib.BackfillVersions(t.Context()); err != nil {
			t.Fatal(err)
		}
		err := db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(),
				`UPDATE version_destination SET root_id='media', root_revision=99, title_relative_folder='Movies/Film' WHERE slot_id=?`, slotID)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := lib.VersionDestination(t.Context(), roots, slotID)
		if err != nil {
			t.Fatalf("VersionDestination: %v", err)
		}
		if got.State != "changed" || got.Reason != "root_changed" || got.RootRevision != 99 {
			t.Fatalf("binding = %+v, want changed/root_changed at revision 99", got)
		}
	})

	t.Run("equivalent path collision refused, distinct hardlink allowed", func(t *testing.T) {
		lib, db, slotID := m05World(t)
		roots, dir := m05Root(t)
		// Second slot on the same title via a second library template key.
		libID, err := lib.AddLibrary(t.Context(), LibrarySpec{
			Name: "Other", Defaults: LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "uhd"},
			Template: []TemplateSlot{{Key: "uhd", Primary: true}},
		})
		if err != nil {
			t.Fatal(err)
		}
		// Same title identity: add membership through the other library
		// reuses the title and creates its uhd slot.
		res, err := lib.AddMembership(t.Context(), MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
		if err != nil {
			t.Fatal(err)
		}
		var other SlotID
		for _, id := range res.SlotIDs {
			if id != slotID {
				other = id
			}
		}
		if other == 0 {
			res2, err := lib.AddMembership(t.Context(), MembershipRequest{LibraryID: libID, MetadataID: "tmdb:2", Kind: "movie", Name: "Other Film"})
			if err != nil || len(res2.SlotIDs) != 1 {
				t.Fatalf("second title: %v %v", res2, err)
			}
			other = res2.SlotIDs[0]
		}
		if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotID, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: 1}); err != nil {
			t.Fatal(err)
		}
		if err := lib.RecordFile(t.Context(), FileRecord{SlotID: other, RootKey: "media", RelativePath: "Movies/Film 4K/Film.mkv", SizeBytes: 1}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := lib.BackfillVersions(t.Context()); err != nil {
			t.Fatal(err)
		}
		err = db.Write(t.Context(), func(tx *sql.Tx) error {
			for _, id := range []SlotID{slotID, other} {
				_, err := tx.ExecContext(t.Context(),
					`UPDATE version_destination SET root_id='media', root_revision=1, title_relative_folder='Movies/Film', state='resolved' WHERE slot_id=?`, id)
				if err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err := lib.VersionDestination(t.Context(), roots, other)
		if err != nil {
			t.Fatalf("VersionDestination: %v", err)
		}
		if got.State != "review" || got.Reason != "destination_collision" {
			t.Fatalf("binding = %+v, want review/destination_collision", got)
		}

		// Distinct hardlink paths sharing one inode are not a collision.
		folderA := filepath.Join(dir, "Movies", "Film")
		folderB := filepath.Join(dir, "Movies", "Film 4K")
		for _, f := range []string{folderA, folderB} {
			if err := os.MkdirAll(f, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		fileA := filepath.Join(folderA, "Film.mkv")
		if err := os.WriteFile(fileA, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(fileA, filepath.Join(folderB, "Film.mkv")); err != nil {
			t.Fatal(err)
		}
		err = db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(),
				`UPDATE version_destination SET title_relative_folder='Movies/Film 4K' WHERE slot_id=?`, other)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		got, err = lib.VersionDestination(t.Context(), roots, other)
		if err != nil {
			t.Fatalf("VersionDestination: %v", err)
		}
		if got.State != "resolved" {
			t.Fatalf("binding = %+v, want resolved for distinct hardlink path", got)
		}
	})

	t.Run("unknown slot and no destination row", func(t *testing.T) {
		lib, _, slotID := m05World(t)
		roots, _ := m05Root(t)
		if _, err := lib.VersionDestination(t.Context(), roots, SlotID(999999)); err != ErrNotFound {
			t.Fatalf("err = %v, want ErrNotFound", err)
		}
		got, err := lib.VersionDestination(t.Context(), roots, slotID)
		if err != nil {
			t.Fatalf("VersionDestination: %v", err)
		}
		if got.State != "review" || got.Reason != "destination_unknown" || got.RootID != "" {
			t.Fatalf("binding = %+v, want review/destination_unknown with no fabricated root", got)
		}
	})
}
