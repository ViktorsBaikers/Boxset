package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func standingSelection() library.RequestSelection {
	return library.RequestSelection{MetadataID: "tmdb:1400", Kind: "series", Name: "Standing Series", SlotKey: "default"}
}

func rowCounts(t *testing.T, ctx context.Context, f fixture, requestID int64) (links, jobs int) {
	t.Helper()
	err := f.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT count(*) FROM request_need_link WHERE request_id = ?`, requestID).Scan(&links); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT count(*) FROM job`).Scan(&jobs)
	})
	if err != nil {
		t.Fatal(err)
	}
	return links, jobs
}

// TestHouseholdStandingWaits proves the reachable standing contract
// on the current schema: an accepted selected-season demand keeps
// its exact scope, need and wait projection across reopen, a
// foreign member and a viewer learn nothing from it, expansion
// refuses without widening or duplicating demand, and an unrelated
// scope still progresses.
func TestHouseholdStandingWaits(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := CreateInput{RequestID: "alice-standing-1", Selection: standingSelection(), Scope: Scope{Season: new(3)}}
	created, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if created.Standing.Demand != DemandSelectedSeason || created.Standing.Wait != WaitAwaitingApproval ||
		created.Standing.MemberAction || created.Standing.Revision != created.Revision ||
		created.UpdatedAt.IsZero() {
		t.Fatalf("created standing = %+v updated %v", created.Standing, created.UpdatedAt)
	}
	// Reopen: a fresh service over the same store reads the same
	// accepted demand and wait, with the same need.
	reopened := New(f.db, authority{})
	got, err := reopened.Get(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ScopeText != created.ScopeText || got.NeedID != created.NeedID ||
		got.Standing != created.Standing {
		t.Fatalf("reopened = %+v want %+v", got, created)
	}
	// Foreign member gets the opaque denial; viewer gets none.
	if _, err := f.svc.Get(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob get = %v, want ErrRequestNotFound", err)
	}
	if _, err := f.svc.Get(ctx, f.viewer, created.ID); err == nil {
		t.Fatal("viewer get succeeded, want denial")
	}
	// Expansion refuses honestly and changes nothing, twice.
	links0, jobs0 := rowCounts(t, ctx, f, created.ID)
	if links0 != 1 {
		t.Fatalf("links before expansion = %d, want the one accepted link", links0)
	}
	for range 2 {
		if _, err := f.svc.ExpandStanding(ctx, f.alice, created.ID); !errors.Is(err, ErrExpansionUnavailable) {
			t.Fatalf("expand = %v, want ErrExpansionUnavailable", err)
		}
	}
	links1, jobs1 := rowCounts(t, ctx, f, created.ID)
	if links1 != links0 || jobs1 != jobs0 {
		t.Fatalf("counts after refused expansion = %d links/%d jobs, want %d/%d",
			links1, jobs1, links0, jobs0)
	}
	if got, err := f.svc.Get(ctx, f.alice, created.ID); err != nil ||
		got.ScopeText != created.ScopeText || got.NeedID != created.NeedID {
		t.Fatalf("after expand get = %+v, %v; demand must persist", got, err)
	}
	// Foreign and viewer expansion learn nothing and write nothing.
	if _, err := f.svc.ExpandStanding(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob expand = %v, want ErrRequestNotFound", err)
	}
	if _, err := f.svc.ExpandStanding(ctx, f.viewer, created.ID); err == nil {
		t.Fatal("viewer expand succeeded, want denial")
	}
	// Unrelated healthy scope progresses independently.
	bobReq, err := f.svc.Create(ctx, f.bob, CreateInput{
		RequestID: "bob-standing-control", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatalf("healthy control create = %v", err)
	}
	if bobReq.Standing.Demand != DemandTitle || bobReq.Standing.Wait != WaitAwaitingApproval {
		t.Fatalf("control standing = %+v", bobReq.Standing)
	}
	// An exact-episode demand is not standing demand.
	epIn := CreateInput{RequestID: "alice-standing-ep", Selection: seriesSelection(), Scope: exactScope()}
	ep, err := f.svc.Create(ctx, f.alice, epIn)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Standing.Demand != DemandExactEpisode {
		t.Fatalf("episode standing = %+v", ep.Standing)
	}
	if _, err := f.svc.ExpandStanding(ctx, f.alice, ep.ID); !errors.Is(err, ErrNotStanding) {
		t.Fatalf("expand episode = %v, want ErrNotStanding", err)
	}
	// An unrecognized stored reason never reads as a cleared wait.
	odd := standingOf(Detail{Status: StatusRequested, Reason: "future_reason", Revision: 7})
	if odd.Wait != WaitUnknown || odd.MemberAction {
		t.Fatalf("unknown-reason standing = %+v, want unknown wait, no member action", odd)
	}
}

// TestHouseholdExpandKindPrivacy records the blocked half of the
// request.expand checkpoint: on the current schema there is no
// request.expand job kind and no household job provenance, so
// expansion must enqueue nothing, leak no job or reason bytes to a
// foreign member, and leave the accepted demand intact. It does
// not prove the kind privacy path, which needs that producer.
func TestHouseholdExpandKindPrivacy(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-expand-privacy", Selection: standingSelection(), Scope: Scope{Season: new(4)}})
	if err != nil {
		t.Fatal(err)
	}
	var jobsBefore int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM job`).Scan(&jobsBefore)
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.ExpandStanding(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob expand = %v, want ErrRequestNotFound", err)
	}
	if _, err := f.svc.ExpandStanding(ctx, f.alice, created.ID); !errors.Is(err, ErrExpansionUnavailable) {
		t.Fatalf("alice expand = %v, want ErrExpansionUnavailable", err)
	}
	var jobsAfter int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM job`).Scan(&jobsAfter)
	}); err != nil {
		t.Fatal(err)
	}
	if jobsAfter != jobsBefore {
		t.Fatalf("jobs %d -> %d across refused expansion", jobsBefore, jobsAfter)
	}
}
