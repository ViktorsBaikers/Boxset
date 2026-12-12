package library

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	reqCreateMovies = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	reqCreateKids   = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	reqCreate4K     = "cccccccccccccccccccccccccccccccc"
	reqCreateBad    = "dddddddddddddddddddddddddddddddd"
	reqConfigure    = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	reqConfigure2   = "ffffffffffffffffffffffffffffffff"
)

func m05Settings(name string) LibrarySettings {
	return LibrarySettings{
		Name: name,
		Templates: []VersionTemplate{
			{Key: "hd", Primary: true},
			{Key: "uhd"},
		},
		Defaults:     CreationDefaults{Monitored: true, ProfileName: "any", NamingLanguage: "en", SearchLanguage: "en"},
		Restrictions: []string{"idx-a"},
	}
}

// TestM05LibraryConfiguration proves AC-001..004 plus the P23/P24-adjacent
// domain witnesses: overlap converges on one canonical title, defaults seed
// only later slots, retained-versus-proposed comparison mutates nothing, and
// removing the last membership preserves slot, file, acquisition and the
// physical bytes at the recorded path.
func TestM05LibraryConfiguration(t *testing.T) {
	ctx := t.Context()
	w := newS2World(t)

	// Create Movies, Kids and 4K through the configuration writer.
	movies, status, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: reqCreateMovies, Settings: m05Settings("CfgMovies")})
	if err != nil {
		t.Fatalf("CreateLibrary Movies: %v", err)
	}
	if movies.ID <= 0 || movies.Revision != 1 || status != "created" {
		t.Fatalf("Movies = %+v status %q, want positive id revision 1 created", movies, status)
	}
	kids, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: reqCreateKids, Settings: m05Settings("CfgKids")})
	if err != nil {
		t.Fatalf("CreateLibrary Kids: %v", err)
	}
	fourk, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: reqCreate4K, Settings: m05Settings("Cfg4K")})
	if err != nil {
		t.Fatalf("CreateLibrary 4K: %v", err)
	}

	// Replay: same request and settings returns the original library, no new row.
	again, status, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: reqCreateMovies, Settings: m05Settings("CfgMovies")})
	if err != nil {
		t.Fatalf("replay CreateLibrary: %v", err)
	}
	if again.ID != movies.ID || status != "replayed" {
		t.Fatalf("replay = %+v %q, want original %d replayed", again, status, movies.ID)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM library`); got != 8 {
		t.Fatalf("libraries = %d, want 8 (5 fixture + 3 created)", got)
	}

	// Changed payload under the same request id refuses and changes nothing.
	changedSettings := m05Settings("CfgMovies")
	changedSettings.Defaults.ProfileName = "other"
	if _, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: reqCreateMovies, Settings: changedSettings}); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("changed replay err = %v, want ErrRequestConflict", err)
	}

	// Invalid configuration refuses before any write.
	bad := m05Settings("CfgBad")
	bad.Templates = []VersionTemplate{{Key: "hd", Primary: true}, {Key: "hd"}}
	if _, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: reqCreateBad, Settings: bad}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("invalid create err = %v, want ErrInvalidInput", err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM library`); got != 8 {
		t.Fatalf("libraries after invalid = %d, want 8", got)
	}

	// One title enrolled in all three overlapping libraries: one canonical
	// title row, slots reused by key across libraries.
	m1, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatalf("AddMembership Movies: %v", err)
	}
	m2, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: kids.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatalf("AddMembership Kids: %v", err)
	}
	m3, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: fourk.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatalf("AddMembership 4K: %v", err)
	}
	w.titles["tmdb:603"] = m1.TitleID
	if m2.TitleID != m1.TitleID || m3.TitleID != m1.TitleID {
		t.Fatalf("titles diverge: %d %d %d", m1.TitleID, m2.TitleID, m3.TitleID)
	}
	if !slices.Equal(m1.SlotIDs, m2.SlotIDs) || !slices.Equal(m1.SlotIDs, m3.SlotIDs) {
		t.Fatalf("slot sets diverge: %v %v %v", m1.SlotIDs, m2.SlotIDs, m3.SlotIDs)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM title WHERE metadata_id = 'tmdb:603'`); got != 1 {
		t.Fatalf("canonical titles = %d, want 1", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM library_title WHERE title_id = ?`, int64(m1.TitleID)); got != 3 {
		t.Fatalf("memberships = %d, want 3", got)
	}

	// Two source imports and the persona converge on the same slot: source
	// records for slot uhd from two instances and ApplyPersona for hd add no
	// duplicate title or slot.
	if err := w.lib.AddPersona(ctx, "uhd-user", "uhd"); err != nil {
		t.Fatalf("AddPersona: %v", err)
	}
	for _, inst := range []string{"instance-a", "instance-b"} {
		rec := SourceRecord{InstanceID: inst, SourceID: "42", LibraryID: fourk.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix", SlotKey: "uhd"}
		if _, err := w.lib.ImportSource(ctx, rec); err != nil {
			t.Fatalf("ImportSource %s: %v", inst, err)
		}
	}
	persona, err := w.lib.ApplyPersona(ctx, PersonaRequest{LibraryID: movies.ID, Persona: "uhd-user", MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatalf("ApplyPersona: %v", err)
	}
	if !slices.Contains(m1.SlotIDs, persona.SlotIDs[0]) {
		t.Fatalf("persona slot %v not in %v", persona.SlotIDs, m1.SlotIDs)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM slot WHERE title_id = ?`, int64(m1.TitleID)); got != 2 {
		t.Fatalf("slots = %d, want 2 (hd, uhd)", got)
	}

	// Physical witness: a real file at a recorded path for the uhd slot.
	root := t.TempDir()
	rel := "The Matrix/The.Matrix.2160p.mkv"
	abs := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("matrix-uhd-bytes")
	if err := os.WriteFile(abs, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	uhdSlot := m1.SlotIDs[1] // primary hd first, then uhd template order
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: uhdSlot, RootKey: "root-a", RelativePath: rel, SizeBytes: int64(len(payload))}); err != nil {
		t.Fatalf("RecordFile: %v", err)
	}
	// Acquisition/history witness on the same slot.
	if _, err := w.lib.RequestAcquisition(ctx, AcquisitionRequest{ClientID: "client-a", ReleaseKey: "rel-1", Slots: []SlotID{uhdSlot}}); err != nil {
		t.Fatalf("RequestAcquisition: %v", err)
	}
	before := w.slots("tmdb:603")

	// Change Movies creation defaults only. Existing slots keep their policy.
	newDefaults := CreationDefaults{Monitored: false, ProfileName: "kids-profile", NamingLanguage: "de", SearchLanguage: "de"}
	updated, _, err := w.lib.ConfigureLibrary(ctx, movies.ID, LibraryUpdate{
		RequestID: reqConfigure, ExpectedRevision: movies.Revision,
		Changes: LibraryChanges{Defaults: &newDefaults},
	})
	if err != nil {
		t.Fatalf("ConfigureLibrary: %v", err)
	}
	if updated.Revision != 2 || updated.Settings.Defaults != newDefaults {
		t.Fatalf("updated = %+v, want revision 2 with new defaults", updated)
	}
	// No-op change set refuses.
	if _, _, err := w.lib.ConfigureLibrary(ctx, movies.ID, LibraryUpdate{
		RequestID: reqConfigure2, ExpectedRevision: 2, Changes: LibraryChanges{},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("empty changes err = %v, want ErrInvalidInput", err)
	}
	// Stale revision refuses and changes nothing.
	staleName := "CfgMovies stale"
	if _, _, err := w.lib.ConfigureLibrary(ctx, movies.ID, LibraryUpdate{
		RequestID: reqConfigure2, ExpectedRevision: 1, Changes: LibraryChanges{Name: &staleName},
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale configure err = %v, want ErrRevisionConflict", err)
	}
	if got, err := w.lib.ReadLibraryConfiguration(ctx, movies.ID); err != nil || got.Settings.Name != "CfgMovies" || got.Revision != 2 {
		t.Fatalf("after stale = %+v err %v, want CfgMovies revision 2", got, err)
	}

	// Existing slot policy untouched by the defaults change.
	after := w.slots("tmdb:603")
	if len(after) != len(before) {
		t.Fatalf("slots changed count: %d -> %d", len(before), len(after))
	}
	for i := range before {
		if before[i] != after[i] {
			t.Errorf("slot %d changed by defaults edit:\n before %+v\n after  %+v", i, before[i], after[i])
		}
	}

	// Retained-versus-proposed comparison keys the same slots and mutates
	// nothing on either side.
	cmp, err := w.lib.CompareMembership(ctx, movies.ID, m1.TitleID)
	if err != nil {
		t.Fatalf("CompareMembership: %v", err)
	}
	if len(cmp) != 2 {
		t.Fatalf("comparisons = %d, want 2", len(cmp))
	}
	for _, c := range cmp {
		if c.LibraryRevision != 2 || len(c.Differences) == 0 {
			t.Fatalf("comparison = %+v, want library revision 2 with differences", c)
		}
		fields := map[string]bool{}
		for _, d := range c.Differences {
			if d.SlotID != c.SlotID {
				t.Fatalf("diff slot %d != comparison slot %d", d.SlotID, c.SlotID)
			}
			fields[d.Field] = true
		}
		for _, want := range []string{"profile", "monitored", "naming_language", "search_language"} {
			if !fields[want] {
				t.Errorf("comparison for slot %d missing field %q in %v", c.SlotID, want, fields)
			}
		}
	}
	if again := w.slots("tmdb:603"); !slices.EqualFunc(before, again, func(a, b Slot) bool { return a == b }) {
		t.Fatalf("CompareMembership mutated slots:\n before %+v\n after  %+v", before, again)
	}

	// A slot created later through Movies receives the new defaults.
	late, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: "tmdb:604", Kind: "movie", Name: "Reloaded"})
	if err != nil {
		t.Fatalf("late AddMembership: %v", err)
	}
	w.titles["tmdb:604"] = late.TitleID
	lateSlots := w.slots("tmdb:604")
	if len(lateSlots) != 2 {
		t.Fatalf("late slots = %d, want 2", len(lateSlots))
	}
	for _, s := range lateSlots {
		if s.Profile != "kids-profile" || s.Monitored || s.NamingLanguage != "de" || s.SearchLanguage != "de" {
			t.Errorf("later slot = %+v, want new defaults", s)
		}
	}
	_ = late

	// Remove every membership, including the last. Title, slots, file row,
	// acquisition and the physical bytes all remain.
	for _, lib := range []LibraryID{movies.ID, kids.ID, fourk.ID} {
		if err := w.lib.RemoveMembership(ctx, lib, m1.TitleID); err != nil {
			t.Fatalf("RemoveMembership %d: %v", lib, err)
		}
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM library_title WHERE title_id = ?`, int64(m1.TitleID)); got != 0 {
		t.Fatalf("memberships after removal = %d, want 0", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM title WHERE id = ?`, int64(m1.TitleID)); got != 1 {
		t.Fatalf("title rows = %d, want 1", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM slot WHERE title_id = ?`, int64(m1.TitleID)); got != 2 {
		t.Fatalf("slot rows = %d, want 2", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM file WHERE slot_id = ? AND root_key = 'root-a' AND relative_path = ?`, int64(uhdSlot), rel); got != 1 {
		t.Fatalf("file rows = %d, want 1", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM download_slot WHERE slot_id = ?`, int64(uhdSlot)); got != 1 {
		t.Fatalf("download_slot rows = %d, want 1", got)
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		t.Fatalf("physical witness read: %v", err)
	}
	if string(raw) != string(payload) || !strings.Contains(string(raw), "matrix") {
		t.Fatalf("physical witness bytes = %q, want untouched payload", raw)
	}
	// Second removal of the same membership is ErrNotFound, not a silent no-op.
	if err := w.lib.RemoveMembership(ctx, movies.ID, m1.TitleID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second RemoveMembership err = %v, want ErrNotFound", err)
	}
}
