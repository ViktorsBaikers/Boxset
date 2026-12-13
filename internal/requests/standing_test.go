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
	// Expansion with no known episodes admits nothing, spends
	// nothing, and changes no link or job — twice (replay-safe).
	links0, jobs0 := rowCounts(t, ctx, f, created.ID)
	if links0 != 1 {
		t.Fatalf("links before expansion = %d, want the one accepted link", links0)
	}
	for range 2 {
		got, err := f.svc.ExpandStanding(ctx, f.alice, created.ID)
		if err != nil {
			t.Fatalf("expand = %v, want success with no known episodes", err)
		}
		if got.Standing.ExpansionTargets != 0 || got.Standing.ExpansionSpent != 0 || got.Standing.ExpansionCursor != 0 {
			t.Fatalf("empty expansion = %+v, want zero cursor/spent/targets", got.Standing)
		}
	}
	links1, jobs1 := rowCounts(t, ctx, f, created.ID)
	if links1 != links0 || jobs1 != jobs0 {
		t.Fatalf("counts after empty expansion = %d links/%d jobs, want %d/%d",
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

// TestHouseholdExpandKindPrivacy: expansion enqueues no job and
// leaks nothing to a foreign member. There is still no
// request.expand job kind on this schema, so the owner's own
// expansion admits only durable target membership and writes no
// job row; the foreign member learns only the opaque denial.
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
	if _, err := f.svc.ExpandStanding(ctx, f.alice, created.ID); err != nil {
		t.Fatalf("alice expand = %v, want success", err)
	}
	var jobsAfter int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM job`).Scan(&jobsAfter)
	}); err != nil {
		t.Fatal(err)
	}
	if jobsAfter != jobsBefore {
		t.Fatalf("jobs %d -> %d across expansion", jobsBefore, jobsAfter)
	}
}

func insertEpisodes(t *testing.T, ctx context.Context, f fixture, titleID int64, season int, count int) []int64 {
	t.Helper()
	var ids []int64
	err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var base int64
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),900) FROM episode`).Scan(&base); err != nil {
			return err
		}
		for i := 1; i <= count; i++ {
			id := base + int64(i)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (?, ?, ?, ?, ?, 'unknown')`,
				id, titleID, id, season, id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

// TestHouseholdStandingExpansion proves bounded expansion admission
// on the real store: pinned season cursor at creation, one atomic
// batch admits only that season's new episodes once, replay spends
// nothing and double-charges nothing, monotonic cursor admits the
// next new episode in a second batch, and other seasons never join.
func TestHouseholdStandingExpansion(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-expand-1", Selection: standingSelection(), Scope: Scope{Season: new(3)}})
	if err != nil {
		t.Fatal(err)
	}
	var pinned int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT pinned_season FROM request_expansion_cursor WHERE request_id = ?`, created.ID).Scan(&pinned)
	}); err != nil {
		t.Fatal(err)
	}
	if pinned != 3 {
		t.Fatalf("pinned season = %d, want 3 at creation", pinned)
	}
	ids := insertEpisodes(t, ctx, f, created.TitleID, 3, 3)
	insertEpisodes(t, ctx, f, created.TitleID, 4, 1)
	got, err := f.svc.ExpandStanding(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Standing.ExpansionTargets != 3 || got.Standing.ExpansionSpent != 1 || got.Standing.ExpansionCursor != ids[2] {
		t.Fatalf("first expansion = %+v, want 3 targets/1 spent/cursor %d", got.Standing, ids[2])
	}
	for range 2 {
		got, err = f.svc.ExpandStanding(ctx, f.alice, created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.Standing.ExpansionTargets != 3 || got.Standing.ExpansionSpent != 1 || got.Standing.ExpansionCursor != ids[2] {
			t.Fatalf("replay expansion = %+v, want no double/no refill", got.Standing)
		}
	}
	more := insertEpisodes(t, ctx, f, created.TitleID, 3, 1)
	// The new episode got a fresh id above the cursor only if base
	// grew monotonically; assert through the returned cursor.
	got, err = f.svc.ExpandStanding(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Standing.ExpansionTargets != 4 || got.Standing.ExpansionSpent != 2 || got.Standing.ExpansionCursor != more[0] {
		t.Fatalf("second expansion = %+v, want 4 targets/2 spent/cursor %d", got.Standing, more[0])
	}
	if _, err := f.svc.ExpandStanding(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob expand = %v, want ErrRequestNotFound", err)
	}
	var fk int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&fk)
	}); err != nil {
		t.Fatal(err)
	}
	if fk != 0 {
		t.Fatalf("foreign key violations = %d, want 0", fk)
	}
}

// TestHouseholdExpansionBatchBound proves one expansion admits at
// most MaxExpansionBatch targets; the remainder waits for the next
// batch behind the advanced cursor.
func TestHouseholdExpansionBatchBound(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-expand-bound", Selection: standingSelection(), Scope: Scope{Season: new(5)}})
	if err != nil {
		t.Fatal(err)
	}
	insertEpisodes(t, ctx, f, created.TitleID, 5, MaxExpansionBatch+1)
	got, err := f.svc.ExpandStanding(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Standing.ExpansionTargets != MaxExpansionBatch || got.Standing.ExpansionSpent != 1 {
		t.Fatalf("bounded batch = %+v, want %d targets/1 spent", got.Standing, MaxExpansionBatch)
	}
	got, err = f.svc.ExpandStanding(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Standing.ExpansionTargets != MaxExpansionBatch+1 || got.Standing.ExpansionSpent != 2 {
		t.Fatalf("remainder batch = %+v, want %d targets/2 spent", got.Standing, MaxExpansionBatch+1)
	}
}
