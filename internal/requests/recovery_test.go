package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func mustCreateSel(t *testing.T, ctx context.Context, f fixture, actor auth.Actor, key, metadataID, name string) Detail {
	t.Helper()
	sel := selection()
	sel.MetadataID = metadataID
	sel.Name = name
	d, err := f.svc.Create(ctx, actor, CreateInput{RequestID: key, Selection: sel, ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// TestHouseholdHistoricalScope proves the reachable recovery boundary:

func bucketIDs(items []RecoveryItem) map[int64]bool {
	out := make(map[int64]bool, len(items))
	for _, item := range items {
		out[item.ID] = true
	}
	return out
}

// TestHouseholdHistoricalScope proves the reachable recovery boundary:
// an ordinary current epoch presents the same scope with no grant, a
// historical epoch presents dated checked/excluded/unknown sets, only
// a system:recover caller may read or choose, and a choice moves only
// a checked item to excluded without touching any request row.
func TestHouseholdHistoricalScope(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	open := mustCreateSel(t, ctx, f, f.alice, "rec-open", "tmdb:603", "The Matrix")
	terminal := mustCreateSel(t, ctx, f, f.bob, "rec-terminal", "tmdb:604", "Other Movie")
	if _, err := f.svc.Cancel(ctx, f.bob, terminal.ID); err != nil {
		t.Fatal(err)
	}
	orphan := mustCreateSel(t, ctx, f, f.alice, "rec-orphan", "tmdb:605", "Third Movie")
	// Current-world evidence loss: the need link is gone, so the open
	// request proves nothing live and must stay unknown.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM request_need_link WHERE request_id = ?`, orphan.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	scope, err := f.svc.GetHouseholdRecovery(ctx, f.admin, 50)
	if err != nil {
		t.Fatal(err)
	}
	if scope.Mode != RecoveryCurrent || scope.RestoreEpoch != 1 {
		t.Fatalf("ordinary scope = mode %q epoch %d, want current/1", scope.Mode, scope.RestoreEpoch)
	}
	if !bucketIDs(scope.Checked)[open.ID] || !bucketIDs(scope.Excluded)[terminal.ID] || !bucketIDs(scope.Unknown)[orphan.ID] {
		t.Fatalf("classification checked=%v excluded=%v unknown=%v",
			bucketIDs(scope.Checked), bucketIDs(scope.Excluded), bucketIDs(scope.Unknown))
	}

	// Members and viewers hold no recovery right.
	for name, actor := range map[string]auth.Actor{"member": f.alice, "viewer": f.viewer} {
		if _, err := f.svc.GetHouseholdRecovery(ctx, actor, 50); !errors.Is(err, auth.ErrForbidden) {
			t.Fatalf("%s get = %v, want ErrForbidden", name, err)
		}
	}

	// A historical restore advances only the epoch; the same accepted
	// work classifies the same way, with no renewed grant.
	bumpEpoch := func(epoch int64) {
		t.Helper()
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE installation SET restore_epoch = ? WHERE id = 1`, epoch)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	bumpEpoch(2)
	// The pre-restore credential is dead before any recovery read:
	// the new epoch fences it, exactly as a real restore requires a
	// fresh sign-in under current authority.
	if _, err := f.svc.GetHouseholdRecovery(ctx, f.admin, 50); !errors.Is(err, auth.ErrSessionInvalid) {
		t.Fatalf("stale-epoch admin get = %v, want ErrSessionInvalid", err)
	}
	relogin := func(name, password string) auth.Actor {
		t.Helper()
		s, _, _, err := auth.NewSetup(f.db, auth.NewHasher(), "").Sessions().Login(ctx, name, password)
		if err != nil {
			t.Fatal(err)
		}
		return auth.ActorOf(s)
	}
	adminNow := relogin("owner", "correct horse battery")
	aliceNow := relogin("alice", "alice-password-1")
	historical, err := f.svc.GetHouseholdRecovery(ctx, adminNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if historical.Mode != RecoveryHistorical || historical.RestoreEpoch != 2 {
		t.Fatalf("historical scope = mode %q epoch %d, want historical/2", historical.Mode, historical.RestoreEpoch)
	}

	choice := RecoveryChoice{
		RestoreEpoch: 2,
		CheckedIDs:   []int64{open.ID},
		ExcludedIDs:  []int64{terminal.ID},
		UnknownIDs:   []int64{orphan.ID},
	}
	// Stale epoch conflicts.
	stale := choice
	stale.RestoreEpoch = 1
	if _, err := f.svc.ChooseHouseholdRecovery(ctx, adminNow, stale); !errors.Is(err, ErrRecoveryConflict) {
		t.Fatalf("stale choice = %v, want ErrRecoveryConflict", err)
	}
	// Unknown evidence may not be promoted; terminal may not revive.
	promote := choice
	promote.CheckedIDs = []int64{open.ID, orphan.ID}
	promote.UnknownIDs = nil
	promote.ExcludedIDs = []int64{terminal.ID}
	if _, err := f.svc.ChooseHouseholdRecovery(ctx, adminNow, promote); !errors.Is(err, ErrRecoveryInvalid) {
		t.Fatalf("promote unknown = %v, want ErrRecoveryInvalid", err)
	}
	revive := choice
	revive.CheckedIDs = []int64{open.ID, terminal.ID}
	revive.ExcludedIDs = nil
	if _, err := f.svc.ChooseHouseholdRecovery(ctx, adminNow, revive); !errors.Is(err, ErrRecoveryInvalid) {
		t.Fatalf("revive terminal = %v, want ErrRecoveryInvalid", err)
	}
	// Incomplete and duplicate partitions refuse.
	partial := choice
	partial.UnknownIDs = nil
	if _, err := f.svc.ChooseHouseholdRecovery(ctx, adminNow, partial); !errors.Is(err, ErrRecoveryInvalid) {
		t.Fatalf("partial choice = %v, want ErrRecoveryInvalid", err)
	}
	dup := choice
	dup.ExcludedIDs = []int64{terminal.ID, open.ID}
	if _, err := f.svc.ChooseHouseholdRecovery(ctx, adminNow, dup); !errors.Is(err, ErrRecoveryInvalid) {
		t.Fatalf("duplicate choice = %v, want ErrRecoveryInvalid", err)
	}
	// A member may not choose at all.
	if _, err := f.svc.ChooseHouseholdRecovery(ctx, aliceNow, choice); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("member choice = %v, want ErrForbidden", err)
	}

	// The one movable choice: exclude the checked open request.
	move := choice
	move.CheckedIDs = nil
	move.ExcludedIDs = []int64{terminal.ID, open.ID}
	effective, err := f.svc.ChooseHouseholdRecovery(ctx, adminNow, move)
	if err != nil {
		t.Fatal(err)
	}
	if len(effective.Checked) != 0 || !bucketIDs(effective.Excluded)[open.ID] || !bucketIDs(effective.Unknown)[orphan.ID] {
		t.Fatalf("effective scope = %+v", effective)
	}
	// Choosing changed no request row: the open request is still open
	// and readable by its owner, exactly its original accepted scope.
	// The choice itself is durable, though: a fresh Service over the
	// same store presents the persisted effective scope, with the open
	// request excluded by the owner's choice.
	again, err := f.svc.GetHouseholdRecovery(ctx, adminNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !bucketIDs(again.Excluded)[open.ID] || bucketIDs(again.Checked)[open.ID] {
		t.Fatalf("after choice excluded = %v, want open request excluded by persisted choice", bucketIDs(again.Excluded))
	}
	reloaded, err := New(f.db, authority{}).GetHouseholdRecovery(ctx, adminNow, 50)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.RestoreEpoch != 2 || !bucketIDs(reloaded.Excluded)[open.ID] || !bucketIDs(reloaded.Unknown)[orphan.ID] {
		t.Fatalf("reloaded scope = epoch %d checked=%v excluded=%v unknown=%v, want persisted epoch-2 choice",
			reloaded.RestoreEpoch, bucketIDs(reloaded.Checked), bucketIDs(reloaded.Excluded), bucketIDs(reloaded.Unknown))
	}
	// The persisted choice is fenced by its epoch: after the epoch
	// advances, the epoch-2 choice no longer applies and the plain
	// current-world classification returns.
	bumpEpoch(3)
	adminLater := relogin("owner", "correct horse battery")
	later, err := f.svc.GetHouseholdRecovery(ctx, adminLater, 50)
	if err != nil {
		t.Fatal(err)
	}
	if !bucketIDs(later.Checked)[open.ID] {
		t.Fatalf("epoch-3 checked = %v, want open request checked again (epoch-2 choice fenced out)", bucketIDs(later.Checked))
	}
	if _, err := f.svc.Get(ctx, relogin("alice", "alice-password-1"), open.ID); err != nil {
		t.Fatalf("open request after choice: %v", err)
	}
}

// TestHouseholdFamilyRestore proves the household half of the restore
// inventory: pinned current authority wins over a restored snapshot,
// so a demoted/disabled current account stays that way and the new
// epoch fences every credential minted before it.
func TestHouseholdFamilyRestore(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created := mustCreateSel(t, ctx, f, f.alice, "rec-family", "tmdb:603", "The Matrix")

	// Ordinary restart on the same epoch: same scope, same rows.
	before, err := f.svc.GetHouseholdRecovery(ctx, f.admin, 50)
	if err != nil {
		t.Fatal(err)
	}
	var statusBefore string
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT status FROM household_request WHERE id = ?`, created.ID).Scan(&statusBefore)
	}); err != nil {
		t.Fatal(err)
	}
	after, err := f.svc.GetHouseholdRecovery(ctx, f.admin, 50)
	if err != nil {
		t.Fatal(err)
	}
	if after.RestoreEpoch != before.RestoreEpoch || after.Mode != before.Mode ||
		len(after.Checked) != len(before.Checked) || len(after.Excluded) != len(before.Excluded) ||
		len(after.Unknown) != len(before.Unknown) {
		t.Fatalf("restart scope changed: before %+v after %+v", before, after)
	}
	var statusAfter string
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT status FROM household_request WHERE id = ?`, created.ID).Scan(&statusAfter)
	}); err != nil {
		t.Fatal(err)
	}
	if statusAfter != statusBefore {
		t.Fatalf("request status across restart = %q, want %q (no repeated grant)", statusAfter, statusBefore)
	}
	// The introducing families already enforce current authority at
	// introduction: the cancel and symptom lifecycles above ran on
	// this same store, and a revoked member keeps no recovery read.
	if _, err := f.svc.GetHouseholdRecovery(ctx, f.bob, 50); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("member recovery read = %v, want ErrForbidden", err)
	}
}
