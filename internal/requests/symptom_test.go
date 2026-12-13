package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func mustReport(t *testing.T, ctx context.Context, f fixture, actor auth.Actor, in ReportSymptomInput) Symptom {
	t.Helper()
	s, err := f.svc.ReportSymptom(ctx, actor, in)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// TestHouseholdUnknownSymptom proves the private report lifecycle:
// an unknown-copy report is readable only by its reporter (and an
// admin), a replay converges, a changed payload conflicts, and
// neither a verified publication nor a cancellation resolves it.
func TestHouseholdUnknownSymptom(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-symp-req", Selection: selection(), ScopeText: "movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	in := ReportSymptomInput{
		ClientRequestID: "alice-symp-1", TitleID: created.TitleID,
		RequestID: created.ID, Note: "picture stops halfway",
	}
	reported := mustReport(t, ctx, f, f.alice, in)
	if reported.Status != SymptomUnresolved || !reported.UnknownVersion() ||
		reported.RequestID != created.ID || reported.SlotID != created.SlotID {
		t.Fatalf("reported = %+v", reported)
	}
	replay := mustReport(t, ctx, f, f.alice, in)
	if replay.ID != reported.ID {
		t.Fatalf("replay = %+v, want %+v", replay, reported)
	}
	changed := in
	changed.Note = "different note"
	if _, err := f.svc.ReportSymptom(ctx, f.alice, changed); !errors.Is(err, ErrSymptomConflict) {
		t.Fatalf("changed payload = %v, want ErrSymptomConflict", err)
	}
	// Foreign and viewer visibility: nothing leaks.
	if _, err := f.svc.GetSymptom(ctx, f.bob, reported.ID); !errors.Is(err, ErrSymptomNotFound) {
		t.Fatalf("bob get = %v, want ErrSymptomNotFound", err)
	}
	if _, err := f.svc.SymptomHistory(ctx, f.bob, reported.ID); !errors.Is(err, ErrSymptomNotFound) {
		t.Fatalf("bob history = %v, want ErrSymptomNotFound", err)
	}
	list, err := f.svc.ListSymptoms(ctx, f.bob, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range list {
		if s.ID == reported.ID {
			t.Fatal("bob list contains alice's symptom")
		}
	}
	if _, err := f.svc.ReportSymptom(ctx, f.viewer, ReportSymptomInput{
		ClientRequestID: "vera-symp-1", TitleID: created.TitleID, Note: "viewer note",
	}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("viewer report = %v, want ErrForbidden", err)
	}
	if _, err := f.svc.GetSymptom(ctx, f.admin, reported.ID); err != nil {
		t.Fatalf("admin get: %v", err)
	}
	// A verified publication and a cancellation never resolve it.
	approveRequest(t, ctx, f, created, "symp-decide-1")
	pub := seedPublication(t, ctx, f, created.SlotID, []string{"en"}, "verified")
	if _, err := f.svc.ApplyCoverage(ctx, pub); err != nil {
		t.Fatal(err)
	}
	afterPub, err := f.svc.GetSymptom(ctx, f.alice, reported.ID)
	if err != nil || afterPub.Status != SymptomUnresolved {
		t.Fatalf("after publication = %+v, %v; want still unresolved", afterPub, err)
	}
	if _, err := f.svc.Cancel(ctx, f.alice, created.ID); err != nil {
		t.Fatal(err)
	}
	afterCancel, err := f.svc.GetSymptom(ctx, f.alice, reported.ID)
	if err != nil || afterCancel.Status != SymptomUnresolved {
		t.Fatalf("after cancel = %+v, %v; want still unresolved", afterCancel, err)
	}
}

// TestHouseholdSymptomResolution proves identification and explicit
// resolution are separate facts: only an admin identifies a real
// file for the title, only the reporter (or admin) resolves with
// the current revision, a lost-response replay converges, reopen
// preserves the identified fact, and history is immutable.
func TestHouseholdSymptomResolution(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-symp2-req", Selection: selection(), ScopeText: "movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	reported := mustReport(t, ctx, f, f.alice, ReportSymptomInput{
		ClientRequestID: "alice-symp2-1", TitleID: created.TitleID, Note: "wrong cut?",
	})
	if reported.RequestID != 0 || reported.SlotID != 0 {
		t.Fatalf("title-only report = %+v, want no request/slot", reported)
	}
	// A real file for the title's slot.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
			INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes)
			VALUES (77, ?, 'lib', 'Wrong Cut.mkv', 10)`, created.SlotID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	identify := SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: reported.Revision,
		FileID: 77, ClientRequestID: "admin-id-1",
	}
	if _, err := f.svc.IdentifySymptom(ctx, f.alice, identify); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("alice identify = %v, want ErrForbidden", err)
	}
	badFile := identify
	badFile.FileID = 999
	if _, err := f.svc.IdentifySymptom(ctx, f.admin, badFile); !errors.Is(err, ErrSymptomInvalid) {
		t.Fatalf("admin identify missing file = %v, want ErrSymptomInvalid", err)
	}
	identified, err := f.svc.IdentifySymptom(ctx, f.admin, identify)
	if err != nil {
		t.Fatal(err)
	}
	if identified.IdentifiedFileID != 77 || identified.UnknownVersion() ||
		identified.Status != SymptomUnresolved {
		t.Fatalf("identified = %+v, want file 77 still unresolved", identified)
	}
	// Resolve: foreign refused, stale revision refused, current works.
	resolve := SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: identified.Revision, ClientRequestID: "alice-res-1",
	}
	if _, err := f.svc.ResolveSymptom(ctx, f.bob, resolve); !errors.Is(err, ErrSymptomNotFound) {
		t.Fatalf("bob resolve = %v, want ErrSymptomNotFound", err)
	}
	stale := resolve
	stale.ExpectedRevision = reported.Revision
	if _, err := f.svc.ResolveSymptom(ctx, f.alice, stale); !errors.Is(err, ErrSymptomConflict) {
		t.Fatalf("stale resolve = %v, want ErrSymptomConflict", err)
	}
	resolved, err := f.svc.ResolveSymptom(ctx, f.alice, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Status != SymptomResolved {
		t.Fatalf("resolved = %+v", resolved)
	}
	// Lost-response replay with the same key and payload converges.
	replayed, err := f.svc.ResolveSymptom(ctx, f.alice, resolve)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ID != resolved.ID || replayed.Revision != resolved.Revision {
		t.Fatalf("resolve replay = %+v, want %+v", replayed, resolved)
	}
	changed := resolve
	changed.ExpectedRevision = resolved.Revision
	if _, err := f.svc.ResolveSymptom(ctx, f.alice, changed); !errors.Is(err, ErrSymptomConflict) {
		t.Fatalf("changed resolve replay = %v, want ErrSymptomConflict", err)
	}
	// Reopen keeps the identified fact and the whole history.
	reopened, err := f.svc.ReopenSymptom(ctx, f.alice, SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: resolved.Revision, ClientRequestID: "alice-reopen-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Status != SymptomUnresolved || reopened.IdentifiedFileID != 77 {
		t.Fatalf("reopened = %+v", reopened)
	}
	history, err := f.svc.SymptomHistory(ctx, f.alice, reported.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantActions := []string{SymptomReported, SymptomIdentified, "resolved", SymptomReopened}
	if len(history) != len(wantActions) {
		t.Fatalf("history = %+v, want %d entries", history, len(wantActions))
	}
	for i, want := range wantActions {
		if history[i].Action != want {
			t.Fatalf("history[%d].Action = %q, want %q (%+v)", i, history[i].Action, want, history)
		}
	}
	// History rows are immutable at the schema level.
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE request_symptom_history SET note = 'x' WHERE symptom_id = ?`, reported.ID)
		return err
	})
	if err == nil {
		t.Fatal("history update succeeded, want immutable-history refusal")
	}
	// Viewer cannot resolve either (no write right).
	if _, err := f.svc.ResolveSymptom(ctx, f.viewer, SymptomTransitionInput{
		ID: reported.ID, ExpectedRevision: reopened.Revision, ClientRequestID: "vera-res-1",
	}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("viewer resolve = %v, want ErrForbidden", err)
	}
}
