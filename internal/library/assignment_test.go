package library

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// twoVersionWorld builds one title with two slots (libraries converge on
// the same title) whose stored destinations both resolve to Movies/Film.
func twoVersionWorld(t *testing.T) (*Library, *store.DB, SlotID, SlotID, *fileplace.Registry, string) {
	t.Helper()
	lib, db, slotA := m05World(t)
	roots, dir := m05Root(t)
	libID, err := lib.AddLibrary(t.Context(), LibrarySpec{
		Name: "Other", Defaults: LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "uhd"},
		Template: []TemplateSlot{{Key: "uhd", Primary: true}},
	})
	if err != nil {
		t.Fatalf("AddLibrary: %v", err)
	}
	res, err := lib.AddMembership(t.Context(), MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	var slotB SlotID
	for _, id := range res.SlotIDs {
		if id != slotA {
			slotB = id
		}
	}
	if slotB == 0 {
		t.Fatalf("second slot missing in %v", res.SlotIDs)
	}
	for _, rel := range []string{"Movies/Film/FilmHD.mkv", "Movies/Film/Film.srt"} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/FilmHD.mkv", SizeBytes: 1}); err != nil {
		t.Fatalf("RecordFile A: %v", err)
	}
	if err := lib.RecordFile(t.Context(), FileRecord{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/Film.srt", SizeBytes: 1}); err != nil {
		t.Fatalf("RecordFile B: %v", err)
	}
	if _, _, err := lib.BackfillVersions(t.Context()); err != nil {
		t.Fatalf("BackfillVersions: %v", err)
	}
	return lib, db, slotA, slotB, roots, dir
}

func assignmentFileCount(t *testing.T, db *store.DB, rootKey, rel string) (int64, SlotID, int64) {
	t.Helper()
	var id, size int64
	var owner SlotID
	err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT id, slot_id, size_bytes FROM file WHERE root_key = ? AND relative_path = ?`, rootKey, rel).
			Scan(&id, &owner, &size)
	})
	if err == sql.ErrNoRows {
		return 0, 0, 0
	}
	if err != nil {
		t.Fatalf("file lookup: %v", err)
	}
	return id, owner, size
}

func TestM05Assignment(t *testing.T) {
	t.Run("two versions same folder assigned and replayed", func(t *testing.T) {
		lib, db, slotA, slotB, roots, dir := twoVersionWorld(t)
		uhdPath := filepath.Join(dir, "Movies", "Film", "FilmUHD.mkv")
		if err := os.WriteFile(uhdPath, []byte("uu"), 0o644); err != nil {
			t.Fatal(err)
		}
		cands := []AssignmentCandidate{
			{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/FilmHD.mkv", SizeBytes: 1, CorrespondenceRef: "sel:hd"},
			{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/FilmUHD.mkv", SizeBytes: 2, CorrespondenceRef: "sel:uhd"},
		}
		out, err := lib.AssignVersions(t.Context(), roots, cands)
		if err != nil {
			t.Fatalf("AssignVersions: %v", err)
		}
		if len(out) != 2 || out[0].State != "assigned" || out[1].State != "assigned" {
			t.Fatalf("outcomes = %+v, want both assigned", out)
		}
		if out[0].FileID == 0 || out[1].FileID == 0 || out[0].Receipt == "" || out[1].Receipt == "" || out[0].Receipt == out[1].Receipt {
			t.Fatalf("receipts = %+v, want distinct real receipts", out)
		}
		again, err := lib.AssignVersions(t.Context(), roots, cands)
		if err != nil {
			t.Fatalf("replay: %v", err)
		}
		if again[0].FileID != out[0].FileID || again[1].FileID != out[1].FileID || again[0].Receipt != out[0].Receipt || again[1].Receipt != out[1].Receipt {
			t.Fatalf("replay = %+v, want same ids/receipts as %+v", again, out)
		}
		// Media bytes and sibling ownership are untouched.
		for rel, want := range map[string]string{
			"Movies/Film/FilmHD.mkv": "x", "Movies/Film/FilmUHD.mkv": "uu", "Movies/Film/Film.srt": "x",
		} {
			b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
			if err != nil || string(b) != want {
				t.Fatalf("%s bytes = %q err %v, want %q", rel, b, err, want)
			}
		}
		if _, owner, _ := assignmentFileCount(t, db, "media", "Movies/Film/FilmHD.mkv"); owner != slotA {
			t.Fatalf("HD owner = %d, want %d", owner, slotA)
		}
		if _, owner, _ := assignmentFileCount(t, db, "media", "Movies/Film/FilmUHD.mkv"); owner != slotB {
			t.Fatalf("UHD owner = %d, want %d", owner, slotB)
		}
	})

	t.Run("ownership theft, guessed correspondence and duplicates refuse", func(t *testing.T) {
		lib, db, slotA, slotB, roots, _ := twoVersionWorld(t)
		out, err := lib.AssignVersions(t.Context(), roots, []AssignmentCandidate{
			{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/FilmHD.mkv", SizeBytes: 1, CorrespondenceRef: "sel:steal"},
			{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/Guessed.mkv", SizeBytes: 1},
			{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/Dupe.mkv", SizeBytes: 1, CorrespondenceRef: "sel:d1"},
			{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/Dupe.mkv", SizeBytes: 1, CorrespondenceRef: "sel:d2"},
		})
		if err != nil {
			t.Fatalf("AssignVersions: %v", err)
		}
		want := [][2]string{
			{"ambiguous", assignmentOwnershipConflict},
			{"ambiguous", assignmentAmbiguousCorrespondence},
			{"ambiguous", assignmentDuplicateClaim},
			{"ambiguous", assignmentDuplicateClaim},
		}
		for i, w := range want {
			if out[i].State != w[0] || out[i].Reason != w[1] || out[i].Receipt != "" {
				t.Fatalf("outcome %d = %+v, want %s/%s with no receipt", i, out[i], w[0], w[1])
			}
		}
		if id, owner, _ := assignmentFileCount(t, db, "media", "Movies/Film/FilmHD.mkv"); id == 0 || owner != slotA {
			t.Fatalf("HD file disturbed: id=%d owner=%d want slotA %d", id, owner, slotA)
		}
		for _, rel := range []string{"Movies/Film/Guessed.mkv", "Movies/Film/Dupe.mkv"} {
			if id, _, _ := assignmentFileCount(t, db, "media", rel); id != 0 {
				t.Fatalf("%s recorded despite refusal (id %d)", rel, id)
			}
		}
	})

	t.Run("unavailable root blocks new assignment", func(t *testing.T) {
		lib, db, slotA, _, _, _ := twoVersionWorld(t)
		out, err := lib.AssignVersions(t.Context(), nil, []AssignmentCandidate{
			{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/New.mkv", SizeBytes: 1, CorrespondenceRef: "sel:new"},
		})
		if err != nil {
			t.Fatalf("AssignVersions: %v", err)
		}
		if out[0].State != "blocked" || out[0].Reason != destinationReasonRootUnavailable {
			t.Fatalf("outcome = %+v, want blocked/root_unavailable", out[0])
		}
		if id, _, _ := assignmentFileCount(t, db, "media", "Movies/Film/New.mkv"); id != 0 {
			t.Fatalf("blocked assignment recorded file id %d", id)
		}
	})

	t.Run("distinct hardlink paths in same folder both assign", func(t *testing.T) {
		lib, _, slotA, slotB, roots, dir := twoVersionWorld(t)
		a := filepath.Join(dir, "Movies", "Film", "LinkA.mkv")
		b := filepath.Join(dir, "Movies", "Film", "LinkB.mkv")
		if err := os.WriteFile(a, []byte("z"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Link(a, b); err != nil {
			t.Fatal(err)
		}
		out, err := lib.AssignVersions(t.Context(), roots, []AssignmentCandidate{
			{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/LinkA.mkv", SizeBytes: 1, CorrespondenceRef: "sel:linka"},
			{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/LinkB.mkv", SizeBytes: 1, CorrespondenceRef: "sel:linkb"},
		})
		if err != nil {
			t.Fatalf("AssignVersions: %v", err)
		}
		if out[0].State != "assigned" || out[1].State != "assigned" {
			t.Fatalf("outcomes = %+v, want both assigned for distinct hardlink paths", out)
		}
	})

	t.Run("compound targets resolve completely or refuse whole file", func(t *testing.T) {
		db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
		if err != nil {
			t.Fatalf("store.Open: %v", err)
		}
		t.Cleanup(func() { _ = db.Close() })
		lib := New(db)
		dir := t.TempDir()
		roots := fileplace.NewRegistry()
		if err := roots.Register("media", dir); err != nil {
			t.Fatal(err)
		}
		if _, err := roots.ObserveRoot(t.Context(), "media"); err != nil {
			t.Fatal(err)
		}
		folder := filepath.Join(dir, "Series", "Show")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"ep2.mkv", "ep2e3.mkv"} {
			if err := os.WriteFile(filepath.Join(folder, name), []byte("c"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		err = db.Write(t.Context(), func(tx *sql.Tx) error {
			stmts := []string{
				`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:77', 'series', 'Show')`,
				`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
					VALUES (9, 1, '1080p', '1080p', '1080p', 1, 'local', 1, 'en', 'en')`,
				`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (21, 1, 1, 1, 2, 'unknown')`,
				`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (22, 1, 2, 1, 3, 'unknown')`,
				`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 21, 1, 1, 1, 'on_disk')`,
				`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 22, 1, 2, 1, 'missing')`,
				`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (501, 1, 21, 1, 'main', '{}')`,
				`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (503, 1, 22, 1, 'main', '{}')`,
				`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes) VALUES (71, 9, 'media', 'Series/Show/ep2.mkv', 1)`,
			}
			for _, s := range stmts {
				if _, err := tx.ExecContext(t.Context(), s); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("seed: %v", err)
		}
		good := AssignmentCandidate{SlotID: 9, RootKey: "media", RelativePath: "Series/Show/ep2e3.mkv", SizeBytes: 1,
			CorrespondenceRef: "sel:compound", Targets: []AssignmentTarget{{EpisodeID: 21, RequiredPartID: 501}, {EpisodeID: 22, RequiredPartID: 503}}}
		out, err := lib.AssignVersions(t.Context(), roots, []AssignmentCandidate{good})
		if err != nil {
			t.Fatalf("AssignVersions: %v", err)
		}
		if out[0].State != "assigned" || out[0].FileID == 0 || out[0].Receipt == "" {
			t.Fatalf("compound outcome = %+v, want assigned with receipt", out[0])
		}
		bad := good
		bad.RelativePath = "Series/Show/bad.mkv"
		bad.CorrespondenceRef = "sel:bad"
		bad.Targets = []AssignmentTarget{{EpisodeID: 21, RequiredPartID: 501}, {EpisodeID: 22, RequiredPartID: 501}}
		out, err = lib.AssignVersions(t.Context(), roots, []AssignmentCandidate{bad})
		if err != nil {
			t.Fatalf("AssignVersions bad: %v", err)
		}
		if out[0].State != "unsupported" || out[0].Reason != assignmentUnsupportedTarget || out[0].Receipt != "" {
			t.Fatalf("bad compound = %+v, want unsupported/%s", out[0], assignmentUnsupportedTarget)
		}
		if id, _, _ := assignmentFileCount(t, db, "media", "Series/Show/bad.mkv"); id != 0 {
			t.Fatalf("unsupported compound recorded file id %d", id)
		}
	})
}
