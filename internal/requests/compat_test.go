package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func compatSelection() library.RequestSelection {
	return library.RequestSelection{MetadataID: "tmdb:1399", Kind: "series", Name: "Example Series", SlotKey: "default"}
}

func compatScope(season, episode int) Scope {
	return Scope{Season: &season, Episode: &episode, Edition: "directors-cut", AudioLanguage: "en", SubtitleLanguage: "de"}
}

func requestRowCount(t *testing.T, ctx context.Context, f fixture) int {
	t.Helper()
	var n int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM household_request`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestCompatRequestBinding proves the reachable native side of the
// compatibility bridge: canonical create/join/decision/read calls
// under the current actor land on the same native rows, exact scope
// and retained replay as the native flow, a changed or foreign
// actor is refused, and no view produced here claims availability
// without a verified publication. The wire half (TestHousehold-
// CompatibleClient over the M11 package) is blocked on CP-COMPAT:
// boxset-m11-compat SLICE-001/002 are unbuilt, so no route, schema
// or capture exists to bind.
func TestCompatRequestBinding(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	// Unknown operations create nothing: no generic forwarder.
	for _, op := range []string{"", "upsert", "available"} {
		if _, err := f.svc.CompatCreate(ctx, f.alice, CompatCreateInput{
			Operation: op, RequestID: "alice-compat-bad", Selection: compatSelection(), Scope: compatScope(2, 5),
		}); !errors.Is(err, ErrCompatInvalid) {
			t.Fatalf("op %q: %v, want ErrCompatInvalid", op, err)
		}
	}
	if n := requestRowCount(t, ctx, f); n != 0 {
		t.Fatalf("refused operations created %d requests, want 0", n)
	}

	// Alice creates the exact scoped demand through the bridge.
	created, err := f.svc.CompatCreate(ctx, f.alice, CompatCreateInput{
		Operation: CompatCreateOp, RequestID: "alice-compat-1", Selection: compatSelection(), Scope: compatScope(2, 5),
	})
	if err != nil {
		t.Fatal(err)
	}
	if created.Scope.Season == nil || *created.Scope.Season != 2 || created.Scope.Episode == nil || *created.Scope.Episode != 5 ||
		created.Scope.Edition != "directors-cut" || created.Scope.AudioLanguage != "en" || created.Scope.SubtitleLanguage != "de" {
		t.Fatalf("created scope = %+v, want exact S2E5/directors-cut/en/de", created.Scope)
	}
	// Retained replay: same client key and actor, same acceptance.
	replay, err := f.svc.CompatCreate(ctx, f.alice, CompatCreateInput{
		Operation: CompatCreateOp, RequestID: "alice-compat-1", Selection: compatSelection(), Scope: compatScope(2, 5),
	})
	if err != nil {
		t.Fatal(err)
	}
	if replay.ID != created.ID || replay.NeedID != created.NeedID {
		t.Fatalf("replay = %+v, want same as %+v", replay, created)
	}

	// Changed actor: bob has no link, so the bridge read refuses
	// exactly as native Get does; a client key is not authority.
	if _, err := f.svc.CompatGet(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("foreign compat get = %v, want ErrRequestNotFound", err)
	}
	// Viewer cannot create through the bridge either.
	if _, err := f.svc.CompatCreate(ctx, f.viewer, CompatCreateInput{
		Operation: CompatCreateOp, RequestID: "vera-compat-1", Selection: compatSelection(), Scope: compatScope(2, 5),
	}); err == nil {
		t.Fatal("viewer compat create succeeded, want refusal")
	}

	// Bob joins with the identical exact scope: same request, his
	// own distinct need. A widened or different scope refuses.
	if _, err := f.svc.CompatCreate(ctx, f.bob, CompatCreateInput{
		Operation: CompatJoinOp, RequestID: "bob-compat-1", Selection: compatSelection(), Scope: compatScope(2, 6),
	}); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("bob wrong-scope join = %v, want ErrScopeConflict", err)
	}
	joined, err := f.svc.CompatCreate(ctx, f.bob, CompatCreateInput{
		Operation: CompatJoinOp, RequestID: "bob-compat-1", Selection: compatSelection(), Scope: compatScope(2, 5),
	})
	if err != nil {
		t.Fatal(err)
	}
	if joined.ID != created.ID || joined.NeedID == created.NeedID || joined.Linked != LinkedJoined {
		t.Fatalf("join = %+v (created %+v)", joined, created)
	}

	// The bridge read reflects the same row and exact scope for a
	// linked member, and native Get agrees row for row.
	view, err := f.svc.CompatGet(ctx, f.bob, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	native, err := f.svc.Get(ctx, f.bob, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.ID != native.ID || view.NeedID != native.NeedID || view.Status != native.Status || view.Revision != native.Revision {
		t.Fatalf("compat view = %+v, native = %+v", view.Detail, native)
	}
	if view.Fulfillment.State == "available" {
		t.Fatalf("pre-publication view claims available: %+v", view.Fulfillment)
	}

	setPolicy(t, ctx, f, 0, 0)
	// A member cannot decide through the bridge; an admin can, and
	// the replayed decision converges on the one native row.
	if _, err := f.svc.CompatDecide(ctx, f.alice, DecideInput{
		ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionApproved, ClientRequestID: "alice-compat-decide",
	}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("member compat decide = %v, want ErrForbidden", err)
	}
	decide := DecideInput{
		ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionApproved, ClientRequestID: "admin-compat-decide",
	}
	approved, err := f.svc.CompatDecide(ctx, f.admin, decide)
	if err != nil {
		t.Fatal(err)
	}
	if approved.Status != StatusApproved || approved.ID != created.ID {
		t.Fatalf("approved = %+v", approved)
	}
	replayed, err := f.svc.CompatDecide(ctx, f.admin, decide)
	if err != nil {
		t.Fatal(err)
	}
	if replayed.ID != approved.ID || replayed.Revision != approved.Revision {
		t.Fatalf("decision replay = %+v, want %+v", replayed, approved)
	}
	if decisions, _ := decisionRowCount(t, ctx, f, created.ID); decisions != 1 {
		t.Fatalf("decision rows = %d, want 1", decisions)
	}

	// Approval alone is not availability: only a verified coverage
	// witness (014 publication) may produce that state.
	view, err = f.svc.CompatGet(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if view.Fulfillment.State == "available" || view.Fulfillment.Reason == ReasonSatisfied {
		t.Fatalf("approved-without-publication view = %+v, want not available", view.Fulfillment)
	}
	if got, err := f.svc.Get(ctx, f.alice, created.ID); err != nil || got.Status != StatusApproved {
		t.Fatalf("native get after compat decide = %+v, %v", got, err)
	}
}
