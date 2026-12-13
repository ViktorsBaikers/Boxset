package library

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/profile"
)

func versionReq(n int) string { return fmt.Sprintf("%032x", n) }

// TestM05VersionPolicy proves AC-005/023/024 for the explicit version
// writer: stable id/key across add/relabel/patch, server allocation with
// replay, shared-revision CAS, profile-name derivation, no-op handling and
// the retirement guard refusing scope reduction before any mutation.
func TestM05VersionPolicy(t *testing.T) {
	ctx := t.Context()
	w := newS2World(t)

	movies, _, err := w.lib.CreateLibrary(ctx, LibraryCreate{RequestID: versionReq(1), Settings: m05Settings("VerMovies")})
	if err != nil {
		t.Fatalf("CreateLibrary: %v", err)
	}
	m1, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix"})
	if err != nil {
		t.Fatalf("AddMembership: %v", err)
	}
	if len(m1.SlotIDs) != 2 {
		t.Fatalf("slots = %d, want the 2 template slots", len(m1.SlotIDs))
	}
	slot1, slot2 := m1.SlotIDs[0], m1.SlotIDs[1]

	before2, err := w.lib.ReadVersion(ctx, slot2)
	if err != nil {
		t.Fatalf("ReadVersion slot2: %v", err)
	}
	if before2.Policy.Revision != 1 || before2.Policy.Profile.ID <= 0 || before2.Policy.Profile.Name != "any" {
		t.Fatalf("slot2 initial = %+v, want revision 1 with derived any profile", before2.Policy)
	}

	// Referenced work: a recorded file hangs off slot1 and must survive
	// every policy edit below.
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: slot1, RootKey: "media", RelativePath: "Movies/Matrix/Matrix.mkv", SizeBytes: 10}); err != nil {
		t.Fatalf("RecordFile: %v", err)
	}

	// Server allocation: a new explicit version at revision 1.
	edition := "Director's Cut"
	createIns := VersionCreate{
		RequestID: versionReq(2),
		Key:       "directors",
		Label:     "Director's",
		Policy:    CreationDefaults{Monitored: true, ProfileName: "HD-1080p", NamingLanguage: "en", SearchLanguage: "de"},
		Edition:   &Edition{State: "exact", Value: &edition},
	}
	created, status, err := w.lib.CreateVersion(ctx, m1.TitleID, createIns)
	if err != nil {
		t.Fatalf("CreateVersion: %v", err)
	}
	if status != "created" || created.Policy.Revision != 1 || created.Policy.SlotID <= 0 ||
		created.Policy.Key != "directors" || created.Policy.TitleID != m1.TitleID ||
		created.Policy.Edition.State != "exact" || created.Policy.Edition.Value == nil || *created.Policy.Edition.Value != edition ||
		created.Policy.Profile.Name != "HD-1080p" || created.Policy.ProfileName != "HD-1080p" {
		t.Fatalf("created = %+v status %q", created.Policy, status)
	}
	createdSlot := created.Policy.SlotID

	// Commit-before-response-loss: replaying the same request returns the
	// original allocation and creates nothing new.
	slotsBefore := queryInt(t, w.db, `SELECT count(*) FROM slot`)
	again, status, err := w.lib.CreateVersion(ctx, m1.TitleID, createIns)
	if err != nil {
		t.Fatalf("CreateVersion replay: %v", err)
	}
	if status != "replayed" || again.Policy.SlotID != createdSlot {
		t.Fatalf("replay = %+v %q, want original slot %d replayed", again.Policy, status, createdSlot)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM slot`); got != slotsBefore {
		t.Fatalf("slots after replay = %d, want %d", got, slotsBefore)
	}

	// Changed payload under the same request id refuses.
	changed := createIns
	changed.Label = "Other"
	if _, _, err := w.lib.CreateVersion(ctx, m1.TitleID, changed); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("changed create err = %v, want ErrRequestConflict", err)
	}
	// Duplicate key refuses as an identity conflict.
	dup := createIns
	dup.RequestID = versionReq(3)
	if _, _, err := w.lib.CreateVersion(ctx, m1.TitleID, dup); !errors.Is(err, ErrIdentityConflict) {
		t.Fatalf("duplicate key err = %v, want ErrIdentityConflict", err)
	}
	// Forged profile name refuses before allocation.
	forged := createIns
	forged.RequestID = versionReq(4)
	forged.Key = "forged"
	forged.Policy.ProfileName = "no-such-profile"
	if _, _, err := w.lib.CreateVersion(ctx, m1.TitleID, forged); !errors.Is(err, profile.ErrProfileNotFound) {
		t.Fatalf("forged profile err = %v, want ErrProfileNotFound", err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM slot`); got != slotsBefore {
		t.Fatalf("slots after refused creates = %d, want %d", got, slotsBefore)
	}

	// Sibling untouched by add/refusals.
	after2, err := w.lib.ReadVersion(ctx, slot2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before2, after2) {
		t.Fatalf("sibling changed:\nbefore %+v\nafter  %+v", before2.Policy, after2.Policy)
	}

	// Patch at the current revision: revision advances exactly once and the
	// profile reference is derived from the stored name, never copied from
	// a client id. Profile-name/ID inversion refuses: a numeric profile id
	// is not a name.
	hdID := queryInt(t, w.db, `SELECT id FROM profile WHERE name = 'HD-720p/SD'`)
	patched, status, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(10), ExpectedRevision: 1,
		Label: new("Main"), ProfileName: new("HD-720p/SD"),
	})
	if err != nil {
		t.Fatalf("PatchVersion: %v", err)
	}
	if status != "created" || patched.Policy.Revision != 2 || patched.Policy.Key != "hd" ||
		patched.Policy.Label != "Main" || patched.Policy.ProfileName != "HD-720p/SD" ||
		patched.Policy.Profile.Name != "HD-720p/SD" || patched.Policy.Profile.ID != int64(hdID) {
		t.Fatalf("patched = %+v status %q, want revision 2 derived HD-720p/SD id %d", patched.Policy, status, hdID)
	}
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(11), ExpectedRevision: 2, ProfileName: new(fmt.Sprintf("%d", hdID)),
	}); !errors.Is(err, profile.ErrProfileNotFound) {
		t.Fatalf("numeric profile name err = %v, want ErrProfileNotFound", err)
	}

	// Stale CAS refuses and changes nothing.
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(12), ExpectedRevision: 1, Label: new("Stale"),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("stale patch err = %v, want ErrRevisionConflict", err)
	}
	cur, err := w.lib.ReadVersion(ctx, slot1)
	if err != nil || cur.Policy.Revision != 2 || cur.Policy.Label != "Main" {
		t.Fatalf("after stale = %+v err %v, want revision 2 label Main", cur.Policy, err)
	}

	// No-op patch returns current state without advancing the revision.
	noop, status, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(13), ExpectedRevision: 2, Label: new("Main"),
	})
	if err != nil {
		t.Fatalf("no-op patch: %v", err)
	}
	if status != "no-op" || noop.Policy.Revision != 2 {
		t.Fatalf("no-op = %+v %q, want revision 2 no-op", noop.Policy, status)
	}
	// Replaying the no-op request returns the same outcome.
	noop2, status, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(13), ExpectedRevision: 2, Label: new("Main"),
	})
	if err != nil || status != "replayed" || noop2.Policy.Revision != 2 {
		t.Fatalf("no-op replay = %+v %q err %v", noop2.Policy, status, err)
	}

	// Ordinary unmonitor refuses before mutation.
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(14), ExpectedRevision: 2, Monitored: new(false),
	}); !errors.Is(err, ErrRetirementRequired) {
		t.Fatalf("unmonitor err = %v, want ErrRetirementRequired", err)
	}
	// Movie wanted-scope reduction refuses the same way.
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(15), ExpectedRevision: 2,
		Wanted: &WantedScope{Kind: "movie", Existing: false},
	}); !errors.Is(err, ErrRetirementRequired) {
		t.Fatalf("wanted reduction err = %v, want ErrRetirementRequired", err)
	}
	cur, err = w.lib.ReadVersion(ctx, slot1)
	if err != nil || cur.Policy.Revision != 2 || !cur.Policy.Monitored || !cur.Policy.Wanted.Existing {
		t.Fatalf("after refusals = %+v err %v, want unchanged revision 2 monitored existing", cur.Policy, err)
	}

	// Invalid patch shapes refuse before mutation.
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(16), ExpectedRevision: 2,
		Edition: &Edition{State: "exact"},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("exact-without-value err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: "short", ExpectedRevision: 2, Label: new("X"),
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad request id err = %v, want ErrInvalidInput", err)
	}
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(17), ExpectedRevision: 2,
	}); !errors.Is(err, ErrPatchEmpty) {
		t.Fatalf("empty patch err = %v, want ErrPatchEmpty", err)
	}

	// Concurrent identical requests converge on one committed result.
	var wg sync.WaitGroup
	results := make([]VersionSummary, 4)
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], _, errs[i] = w.lib.PatchVersion(ctx, slot1, VersionPatch{
				RequestID: versionReq(20), ExpectedRevision: 2, Label: new("Concurrent"),
			})
		}(i)
	}
	wg.Wait()
	for i := range 4 {
		if errs[i] != nil {
			t.Fatalf("concurrent %d err = %v", i, errs[i])
		}
		if !reflect.DeepEqual(results[i], results[0]) || results[i].Policy.Revision != 3 {
			t.Fatalf("concurrent %d = %+v, want revision 3 identical to %+v", i, results[i].Policy, results[0].Policy)
		}
	}
	// The same request id with a changed payload refuses.
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(20), ExpectedRevision: 2, Label: new("Changed"),
	}); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("changed concurrent replay err = %v, want ErrRequestConflict", err)
	}

	// RelabelSlot funnels through the same writer: it advances the shared
	// revision, so a patch CASed against the pre-relabel revision refuses.
	if err := w.lib.RelabelSlot(ctx, slot1, "Relabelled", "any"); err != nil {
		t.Fatalf("RelabelSlot: %v", err)
	}
	rel, err := w.lib.ReadVersion(ctx, slot1)
	if err != nil {
		t.Fatal(err)
	}
	if rel.Policy.Revision != 4 || rel.Policy.Label != "Relabelled" || rel.Policy.ProfileName != "any" || rel.Policy.Key != "hd" {
		t.Fatalf("after relabel = %+v, want revision 4 relabelled any key hd", rel.Policy)
	}
	if _, _, err := w.lib.PatchVersion(ctx, slot1, VersionPatch{
		RequestID: versionReq(21), ExpectedRevision: 3, Label: new("Stale after relabel"),
	}); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("post-relabel stale err = %v, want ErrRevisionConflict", err)
	}

	// Series scope starts existing+future (the stored CHECK reserves
	// existing-only for movies): restating it is a no-op, and the later
	// narrowing below refuses as retirement_required.
	s1, err := w.lib.AddMembership(ctx, MembershipRequest{LibraryID: movies.ID, MetadataID: "tvdb:1399", Kind: "series", Name: "A Show"})
	if err != nil {
		t.Fatalf("series membership: %v", err)
	}
	sslot := s1.SlotIDs[0]
	if _, _, err := w.lib.PatchVersion(ctx, sslot, VersionPatch{
		RequestID: versionReq(30), ExpectedRevision: 1,
		Wanted: &WantedScope{Kind: "episodes", Existing: true, Future: true},
	}); err != nil {
		t.Fatalf("restate series wanted: %v", err)
	}
	if _, _, err := w.lib.PatchVersion(ctx, sslot, VersionPatch{
		RequestID: versionReq(31), ExpectedRevision: 1,
		Wanted: &WantedScope{Kind: "episodes", Existing: true, Future: false},
	}); !errors.Is(err, ErrRetirementRequired) {
		t.Fatalf("series narrowing err = %v, want ErrRetirementRequired", err)
	}
	curS, err := w.lib.ReadVersion(ctx, sslot)
	if err != nil || curS.Policy.Revision != 1 || !curS.Policy.Wanted.Future {
		t.Fatalf("series after narrowing refusal = %+v err %v, want revision 1 future kept", curS.Policy, err)
	}

	// Referenced file and sibling identity survive every edit above.
	if got := queryInt(t, w.db, `SELECT count(*) FROM file WHERE slot_id = ?`, int64(slot1)); got != 1 {
		t.Fatalf("files on slot1 = %d, want 1 retained", got)
	}
	after2, err = w.lib.ReadVersion(ctx, slot2)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before2, after2) {
		t.Fatalf("sibling drifted:\nbefore %+v\nafter  %+v", before2.Policy, after2.Policy)
	}
	var slotKey string
	err = w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT slot_key FROM slot WHERE id = ?`, int64(slot1)).Scan(&slotKey)
	})
	if err != nil || slotKey != "hd" {
		t.Fatalf("slot1 key = %q err %v, want stable hd", slotKey, err)
	}
}
