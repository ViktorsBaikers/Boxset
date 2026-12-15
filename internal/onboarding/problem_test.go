package onboarding

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestM14Problem proves the reachable problem-report chain behind
// the onboarding step: a member's unknown-copy report stays unknown
// and unresolved, a separate admin identification names the real
// copy without resolving or removing anything, cancellation never
// auto-closes the report, and only the reporter's explicit resolve
// at the current revision closes it — while other needs and the
// media file row survive untouched. Foreign members and viewers
// learn only not-found/refusal, and history stays immutable.
func TestM14Problem(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-problem-setup"); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Create(t.Context(), auth.Verifier("synthetic-problem-setup"), "owner", "correct horse battery"); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := auth.ReconcileCurrentConfiguration(t.Context(), tx, auth.BypassConfig{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sessions := setup.Sessions()
	login := func(name, password string) auth.Actor {
		t.Helper()
		s, _, _, err := sessions.Login(t.Context(), name, password)
		if err != nil {
			t.Fatal(err)
		}
		return auth.ActorOf(s)
	}
	for _, u := range []struct {
		name, password, role string
	}{
		{"alice", "alice-problem-11", auth.RoleMember},
		{"bob", "bob-problem-1111", auth.RoleMember},
		{"vera", "vera-problem-111", auth.RoleViewer},
	} {
		if _, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), u.name, u.password, u.role); err != nil {
			t.Fatal(err)
		}
	}
	svc := requests.New(db, householdAuthority{})
	ctx := t.Context()
	admin := login("owner", "correct horse battery")
	alice := login("alice", "alice-problem-11")
	bob := login("bob", "bob-problem-1111")
	viewer := login("vera", "vera-problem-111")

	created, err := svc.Create(ctx, alice, requests.CreateInput{
		RequestID: "alice-problem-req",
		Selection: library.RequestSelection{MetadataID: "tmdb:603", Kind: "movie", Name: "The Matrix", SlotKey: "default"},
		ScopeText: "movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Bob's unrelated need: it must survive every step below.
	sibling, err := svc.Create(ctx, bob, requests.CreateInput{
		RequestID: "bob-problem-req",
		Selection: library.RequestSelection{MetadataID: "tmdb:604", Kind: "movie", Name: "Another Film", SlotKey: "default"},
		ScopeText: "movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	// A real media file for Alice's slot, present before the report.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes)
			VALUES (77, ?, 'lib', 'The Matrix.mkv', 10)`, created.SlotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	fileCount := func() int64 {
		var n int64
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM file WHERE id = 77`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if fileCount() != 1 {
		t.Fatal("media file missing before report")
	}

	// Unknown-copy report: unresolved, no copy identified, linked
	// to Alice's own request; replay converges, changed payload
	// conflicts, and the media row is untouched.
	reportIn := requests.ReportSymptomInput{
		ClientRequestID: "alice-problem-1", TitleID: created.TitleID,
		RequestID: created.ID, Note: "picture stops halfway",
	}
	reported, err := svc.ReportSymptom(ctx, alice, reportIn)
	if err != nil {
		t.Fatal(err)
	}
	if reported.Status != requests.SymptomUnresolved || !reported.UnknownVersion() ||
		reported.IdentifiedFileID != 0 || reported.RequestID != created.ID {
		t.Fatalf("reported = %+v, want unresolved unknown linked report", reported)
	}
	if replay, err := svc.ReportSymptom(ctx, alice, reportIn); err != nil || replay.ID != reported.ID {
		t.Fatalf("report replay = %+v, %v, want %+v", replay, err, reported)
	}
	changed := reportIn
	changed.Note = "different note"
	if _, err := svc.ReportSymptom(ctx, alice, changed); !errors.Is(err, requests.ErrSymptomConflict) {
		t.Fatalf("changed report = %v, want ErrSymptomConflict", err)
	}
	if fileCount() != 1 {
		t.Fatal("report changed media")
	}

	// Foreign and viewer visibility: nothing leaks, and a viewer
	// cannot report at all.
	if _, err := svc.GetSymptom(ctx, bob, reported.ID); !errors.Is(err, requests.ErrSymptomNotFound) {
		t.Fatalf("bob get = %v, want ErrSymptomNotFound", err)
	}
	if _, err := svc.SymptomHistory(ctx, bob, reported.ID); !errors.Is(err, requests.ErrSymptomNotFound) {
		t.Fatalf("bob history = %v, want ErrSymptomNotFound", err)
	}
	if _, err := svc.ReportSymptom(ctx, viewer, requests.ReportSymptomInput{
		ClientRequestID: "vera-problem-1", TitleID: created.TitleID, Note: "viewer note",
	}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("viewer report = %v, want ErrForbidden", err)
	}
	if mine, err := svc.ListSymptoms(ctx, bob, 50); err != nil || len(mine) != 0 {
		t.Fatalf("bob symptom list = %v, %v, want empty", mine, err)
	}

	// Identification is a separate admin fact: the reporter cannot
	// identify, a missing file is invalid, and a real identification
	// leaves the report unresolved and the file in place.
	identify := requests.SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: reported.Revision,
		FileID: 77, ClientRequestID: "admin-problem-id-1",
	}
	if _, err := svc.IdentifySymptom(ctx, alice, identify); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("alice identify = %v, want ErrForbidden", err)
	}
	badFile := identify
	badFile.FileID = 999
	if _, err := svc.IdentifySymptom(ctx, admin, badFile); !errors.Is(err, requests.ErrSymptomInvalid) {
		t.Fatalf("admin identify missing file = %v, want ErrSymptomInvalid", err)
	}
	identified, err := svc.IdentifySymptom(ctx, admin, identify)
	if err != nil {
		t.Fatal(err)
	}
	if identified.IdentifiedFileID != 77 || identified.UnknownVersion() ||
		identified.Status != requests.SymptomUnresolved {
		t.Fatalf("identified = %+v, want file 77 still unresolved", identified)
	}
	if fileCount() != 1 {
		t.Fatal("identification removed media")
	}

	// Cancellation never auto-closes the report.
	if _, err := svc.Cancel(ctx, alice, created.ID); err != nil {
		t.Fatal(err)
	}
	afterCancel, err := svc.GetSymptom(ctx, alice, reported.ID)
	if err != nil || afterCancel.Status != requests.SymptomUnresolved {
		t.Fatalf("after cancel = %+v, %v, want still unresolved", afterCancel, err)
	}

	// Only explicit resolution at the current revision closes it:
	// foreign resolve is not-found, stale revision conflicts,
	// replay converges, and the identified fact survives reopen.
	resolve := requests.SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: identified.Revision, ClientRequestID: "alice-problem-res-1",
	}
	if _, err := svc.ResolveSymptom(ctx, bob, resolve); !errors.Is(err, requests.ErrSymptomNotFound) {
		t.Fatalf("bob resolve = %v, want ErrSymptomNotFound", err)
	}
	stale := resolve
	stale.ExpectedRevision = reported.Revision
	if _, err := svc.ResolveSymptom(ctx, alice, stale); !errors.Is(err, requests.ErrSymptomConflict) {
		t.Fatalf("stale resolve = %v, want ErrSymptomConflict", err)
	}
	resolved, err := svc.ResolveSymptom(ctx, alice, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Status != requests.SymptomResolved {
		t.Fatalf("resolved = %+v, want resolved", resolved)
	}
	if replay, err := svc.ResolveSymptom(ctx, alice, resolve); err != nil ||
		replay.ID != resolved.ID || replay.Revision != resolved.Revision {
		t.Fatalf("resolve replay = %+v, %v, want %+v", replay, err, resolved)
	}
	reopened, err := svc.ReopenSymptom(ctx, alice, requests.SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: resolved.Revision, ClientRequestID: "alice-problem-reopen-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status != requests.SymptomUnresolved || reopened.IdentifiedFileID != 77 {
		t.Fatalf("reopened = %+v, want unresolved with identified copy kept", reopened)
	}

	// History is the whole immutable lifecycle, in order.
	history, err := svc.SymptomHistory(ctx, alice, reported.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantActions := []string{
		requests.SymptomReported, requests.SymptomIdentified,
		requests.SymptomResolvedOp, requests.SymptomReopened,
	}
	if len(history) != len(wantActions) {
		t.Fatalf("history = %+v, want %d entries", history, len(wantActions))
	}
	for i, want := range wantActions {
		if history[i].Action != want {
			t.Fatalf("history[%d].Action = %q, want %q (%+v)", i, history[i].Action, want, history)
		}
	}

	// Unrelated state survives: Bob's need still reads as his own
	// waiting request and the media file row is still there.
	stillSibling, err := svc.Get(ctx, bob, sibling.ID)
	if err != nil || stillSibling.Status != requests.StatusRequested {
		t.Fatalf("sibling after symptom lifecycle = %+v, %v, want untouched waiting request", stillSibling, err)
	}
	if fileCount() != 1 {
		t.Fatal("media file did not survive symptom lifecycle")
	}
	marker(t, "M14-P1-PASS")
}
