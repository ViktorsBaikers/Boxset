package onboarding

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// adoptionWorld builds one store, one media root, two libraries converging
// on one movie (two version slots), and a nested existing-media tree. The
// tree is never written by the producers under test: a scan inventories it
// and a verified assignment only records ownership in place.
func adoptionWorld(t *testing.T) (*store.DB, *library.Library, *files.Service, *fileplace.Registry, string, library.SlotID, library.SlotID) {
	t.Helper()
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
		t.Fatalf("AddLibrary: %v", err)
	}
	res, err := lib.AddMembership(t.Context(), library.MembershipRequest{LibraryID: libID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	slotA := res.SlotIDs[0]
	otherID, err := lib.AddLibrary(t.Context(), library.LibrarySpec{
		Name: "Other", Defaults: library.LibraryDefaults{Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "uhd"},
		Template: []library.TemplateSlot{{Key: "uhd", Primary: true}},
	})
	if err != nil {
		t.Fatalf("AddLibrary other: %v", err)
	}
	resB, err := lib.AddMembership(t.Context(), library.MembershipRequest{LibraryID: otherID, MetadataID: "tmdb:1", Kind: "movie", Name: "Film"})
	if err != nil {
		t.Fatalf("AddMembership other: %v", err)
	}
	var slotB library.SlotID
	for _, id := range resB.SlotIDs {
		if id != slotA {
			slotB = id
		}
	}
	if slotB == 0 {
		t.Fatalf("second slot missing in %v", resB.SlotIDs)
	}

	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	roots := fileplace.NewRegistry()
	if err := roots.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := roots.ObserveRoot(t.Context(), "media"); err != nil {
		t.Fatal(err)
	}
	svc := files.New(db, files.Config{Now: func() time.Time { return time.Unix(1705028645, 0) }})
	return db, lib, svc, roots, root, slotA, slotB
}

func adoptionWrite(t *testing.T, root, rel, body string) (string, int64) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, int64(len(body))
}

func adoptionFileOwner(t *testing.T, db *store.DB, rel string) (int64, library.SlotID, bool) {
	t.Helper()
	var id, size int64
	var owner library.SlotID
	err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT id, slot_id, size_bytes FROM file WHERE root_key = 'media' AND relative_path = ?`, rel).
			Scan(&id, &owner, &size)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, 0, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return id, owner, true
}

// TestM14Adoption proves the reachable nested-adoption chain end to end:
// the original catalogue scan previews the nested tree read-only, a
// verified confirmation records ownership in place with a real receipt
// (replay returns the same receipt, so a lost acknowledgement recovers
// without a second effect), and guessed, duplicated, stolen or drifted
// candidates refuse writing nothing. Originals, sidecars, keeps in the
// bin and unrelated media stay byte-identical throughout; an unavailable
// root leaves the last complete inventory active instead of reading empty.
func TestM14Adoption(t *testing.T) {
	db, lib, svc, roots, root, slotA, slotB := adoptionWorld(t)

	filmPath, filmSize := adoptionWrite(t, root, "Movies/Film/Film.mkv", "movie-bytes")
	subPath, subSize := adoptionWrite(t, root, "Movies/Film/Film.srt", "subtitle-bytes")
	posterPath, _ := adoptionWrite(t, root, "Movies/Film/poster.jpg", "poster-bytes")
	unrelatedPath, unrelatedSize := adoptionWrite(t, root, "Other/Unrelated.mkv", "unrelated-bytes")
	binPath, _ := adoptionWrite(t, root, ".boxset-recycle/kept.mkv", "kept-bytes")
	originals := map[string]string{
		filmPath: "movie-bytes", subPath: "subtitle-bytes", posterPath: "poster-bytes",
		unrelatedPath: "unrelated-bytes", binPath: "kept-bytes",
	}
	before := map[string]time.Time{}
	for path := range originals {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		before[path] = st.ModTime()
	}

	// The slot already owns its subtitle sidecar in place; that record is
	// what resolves the slot's folder for the verified assignment below.
	if err := lib.RecordFile(t.Context(), library.FileRecord{
		SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/Film.srt", SizeBytes: subSize,
	}); err != nil {
		t.Fatalf("RecordFile sidecar: %v", err)
	}

	// Preview: the nested scan inventories candidates (media and its
	// subtitle sidecar, plus unrelated media elsewhere in the tree),
	// records the poster as present-but-unmatched, and never enters the
	// recycle bin into the inventory.
	gen, err := svc.Scan(t.Context(), root)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if gen.State != files.StateComplete || gen.ActivatedAt == nil {
		t.Fatalf("generation = %+v, want complete+activated", gen)
	}
	view, err := svc.Catalogue(t.Context())
	if err != nil || view.Generation == nil || view.Generation.ID != gen.ID {
		t.Fatalf("catalogue = %+v err %v", view.Generation, err)
	}
	byPath := map[string]files.Observation{}
	for _, o := range view.Observations {
		byPath[o.RawRelativePath] = o
	}
	if o := byPath["Movies/Film/Film.mkv"]; o.Kind != files.KindMedia || o.Classification != files.ClassCandidate || o.SizeBytes != filmSize {
		t.Fatalf("film observation = %+v", o)
	}
	if o := byPath["Movies/Film/Film.srt"]; o.Kind != files.KindSubtitle || o.Classification != files.ClassCandidate {
		t.Fatalf("sidecar observation = %+v, want subtitle candidate", o)
	}
	if o := byPath["Movies/Film/poster.jpg"]; o.Classification != files.ClassUnmatched {
		t.Fatalf("poster observation = %+v, want unmatched", o)
	}
	if _, kept := byPath[".boxset-recycle/kept.mkv"]; kept {
		t.Fatal("recycle-bin keep entered the inventory")
	}
	if len(view.Observations) != 4 {
		t.Fatalf("observations = %d, want 4 (bin excluded)", len(view.Observations))
	}

	// Root drift: an unavailable root is unknown, never an empty tree —
	// the last complete inventory stays active and readable.
	if _, err := svc.Scan(t.Context(), filepath.Join(root, "gone")); !errors.Is(err, files.ErrRootUnavailable) {
		t.Fatalf("scan missing root err = %v, want ErrRootUnavailable", err)
	}
	after, err := svc.Catalogue(t.Context())
	if err != nil || after.Generation == nil || after.Generation.ID != gen.ID || len(after.Observations) != 4 {
		t.Fatalf("catalogue after unavailable root = %+v err %v, want previous complete inventory", after.Generation, err)
	}

	// Confirmation: a verified correspondence records the nested file in
	// place and returns the real receipt; replaying (the lost-ack path)
	// returns the same file id and receipt with no second effect.
	confirmed := []library.AssignmentCandidate{
		{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: filmSize, CorrespondenceRef: "sel:film"},
	}
	out, err := lib.AssignVersions(t.Context(), roots, confirmed)
	if err != nil {
		t.Fatalf("AssignVersions: %v", err)
	}
	if len(out) != 1 || out[0].State != "assigned" || out[0].FileID == 0 || out[0].Receipt == "" {
		t.Fatalf("outcomes = %+v, want one assigned receipt", out)
	}
	again, err := lib.AssignVersions(t.Context(), roots, confirmed)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	if again[0].State != "assigned" || again[0].FileID != out[0].FileID || again[0].Receipt != out[0].Receipt {
		t.Fatalf("replay = %+v, want same receipt as %+v", again, out)
	}
	if _, owner, ok := adoptionFileOwner(t, db, "Movies/Film/Film.mkv"); !ok || owner != slotA {
		t.Fatalf("film owner = %d ok %v, want slot %d", owner, ok, slotA)
	}

	// Ambiguous identity refuses the affected acceptance only: a guessed
	// correspondence, a correspondence claimed twice, and an ownership
	// theft each write nothing and carry no receipt, while the confirmed
	// sibling record is untouched.
	refused, err := lib.AssignVersions(t.Context(), roots, []library.AssignmentCandidate{
		{SlotID: slotA, RootKey: "media", RelativePath: "Other/Unrelated.mkv", SizeBytes: unrelatedSize},
		{SlotID: slotA, RootKey: "media", RelativePath: "Other/A.mkv", SizeBytes: 1, CorrespondenceRef: "sel:dup"},
		{SlotID: slotB, RootKey: "media", RelativePath: "Other/B.mkv", SizeBytes: 1, CorrespondenceRef: "sel:dup"},
		{SlotID: slotB, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: filmSize, CorrespondenceRef: "sel:steal"},
	})
	if err != nil {
		t.Fatalf("AssignVersions refused batch: %v", err)
	}
	want := [][2]string{
		{"ambiguous", "correspondence_unverified"},
		{"ambiguous", "duplicate_correspondence"},
		{"ambiguous", "duplicate_correspondence"},
		{"ambiguous", "ownership_conflict"},
	}
	if len(refused) != len(want) {
		t.Fatalf("refused = %+v, want %d outcomes", refused, len(want))
	}
	for i, w := range want {
		if refused[i].State != w[0] || refused[i].Reason != w[1] || refused[i].Receipt != "" {
			t.Fatalf("refused[%d] = %+v, want %s/%s with no receipt", i, refused[i], w[0], w[1])
		}
	}
	for _, rel := range []string{"Other/Unrelated.mkv", "Other/A.mkv", "Other/B.mkv"} {
		if _, _, ok := adoptionFileOwner(t, db, rel); ok {
			t.Fatalf("%s recorded despite refusal", rel)
		}
	}
	if _, owner, ok := adoptionFileOwner(t, db, "Movies/Film/Film.mkv"); !ok || owner != slotA {
		t.Fatalf("film owner after refusals = %d ok %v, want %d", owner, ok, slotA)
	}

	// Drift refuses: the same path under a changed size (identity drift)
	// and a file outside the slot's folder (destination drift) both block
	// with no receipt, and the confirmed record keeps its original size.
	drifted, err := lib.AssignVersions(t.Context(), roots, []library.AssignmentCandidate{
		{SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: filmSize + 1, CorrespondenceRef: "sel:drift"},
		{SlotID: slotA, RootKey: "media", RelativePath: "Other/Unrelated.mkv", SizeBytes: unrelatedSize, CorrespondenceRef: "sel:wrong-folder"},
	})
	if err != nil {
		t.Fatalf("AssignVersions drift batch: %v", err)
	}
	if drifted[0].State != "blocked" || drifted[0].Reason != "file_identity_changed" || drifted[0].Receipt != "" {
		t.Fatalf("identity drift = %+v, want blocked/file_identity_changed", drifted[0])
	}
	if drifted[1].State != "blocked" || drifted[1].Reason != "destination_mismatch" || drifted[1].Receipt != "" {
		t.Fatalf("folder drift = %+v, want blocked/destination_mismatch", drifted[1])
	}
	if _, _, ok := adoptionFileOwner(t, db, "Other/Unrelated.mkv"); ok {
		t.Fatal("unrelated media recorded despite destination drift")
	}

	// Preservation: every original byte and mtime is untouched — the
	// scan and the assignment never move, copy, rename or delete media,
	// and the bin keep and unrelated media remain exactly as found.
	for path, wantBody := range originals {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != wantBody {
			t.Fatalf("%s bytes = %q err %v, want %q", path, body, err, wantBody)
		}
		st, err := os.Stat(path)
		if err != nil || !st.ModTime().Equal(before[path]) {
			t.Fatalf("%s mtime changed: %v err %v", path, st.ModTime(), err)
		}
	}
	marker(t, "M14-I1-PASS")
}
