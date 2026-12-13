package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// TestHouseholdModuleStopOrders proves both stop-versus-accept
// orders at the caller-transaction seam: an acceptance that checked
// admission first commits and survives a later stop, while a
// transaction that checks after the stop refuses and writes
// nothing. Accepted rows and the recovery scope stay readable
// while stopped and after a restart-shaped new lifecycle.
func TestHouseholdModuleStopOrders(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	lc := NewDurableLifecycle(f.db)
	if err := lc.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if got := lc.State(); got.State != "enabled" || got.Revision != 1 {
		t.Fatalf("initial state = %+v, want enabled rev 1", got)
	}

	// Accepted first: admission inside the transaction, then a
	// real request created through the service, then stop.
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-stop-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return lc.CheckAdmission(ctx, tx)
	}); err != nil {
		t.Fatalf("admission before stop = %v, want nil", err)
	}
	stopped := lc.StopHousehold()
	if stopped.State != "disabled" {
		t.Fatalf("stopped state = %+v, want disabled", stopped)
	}
	if lc.Admitted() {
		t.Fatal("admitted while disabled")
	}

	// Stop first: the same caller-transaction check now refuses,
	// and the refused transaction writes nothing.
	before := requestCount(t, ctx, f)
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := lc.CheckAdmission(ctx, tx); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM household_request`).Scan(new(int64))
	})
	if !errors.Is(err, ErrHouseholdDisabled) {
		t.Fatalf("admission after stop = %v, want ErrHouseholdDisabled", err)
	}
	if got := requestCount(t, ctx, f); got != before {
		t.Fatalf("requests after refused admission = %d, want %d", got, before)
	}

	// Accepted work survives the stop: the request, its link and
	// the dated recovery scope are all still there, unchanged.
	scope, err := f.svc.GetHouseholdRecovery(ctx, f.admin, 50)
	if err != nil {
		t.Fatalf("recovery while stopped = %v, want nil", err)
	}
	found := false
	for _, item := range append(append(scope.Checked, scope.Excluded...), scope.Unknown...) {
		if item.ID == created.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("accepted request %d missing from recovery scope %+v", created.ID, scope)
	}
	var state string
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state FROM version_need WHERE id = ?`, created.NeedID).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "active" {
		t.Fatalf("need state after stop = %q, want active (stop is not retirement)", state)
	}

	// Restart shape: a fresh service and lifecycle over the same
	// store reconcile the same saved scope; nothing is granted by
	// the read and the accepted request is still present.
	restarted := New(f.db, authority{})
	again, err := restarted.GetHouseholdRecovery(ctx, f.admin, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Checked)+len(again.Excluded)+len(again.Unknown) != len(scope.Checked)+len(scope.Excluded)+len(scope.Unknown) {
		t.Fatalf("recovery after restart = %+v, want same partition as %+v", again, scope)
	}
	fresh := NewDurableLifecycle(f.db)
	if err := fresh.Install(ctx); err != nil {
		t.Fatal(err)
	}
	var moduleState ModuleState
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		moduleState, err = fresh.ReconcileSaved(ctx, tx)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if moduleState.State != "disabled" || moduleState.Revision != stopped.Revision {
		t.Fatalf("restarted module state = %+v, want disabled rev %d (durable row survives restart)", moduleState, stopped.Revision)
	}
	if fresh.Admitted() {
		t.Fatal("restarted lifecycle admits while durable state is disabled")
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return fresh.CheckAdmission(ctx, tx)
	}); !errors.Is(err, ErrHouseholdDisabled) {
		t.Fatalf("restarted admission = %v, want ErrHouseholdDisabled", err)
	}
}

func requestCount(t *testing.T, ctx context.Context, f fixture) int64 {
	t.Helper()
	var n int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM household_request`).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestHouseholdModuleReenableRevivesNothing proves re-enable is not
// a grant revival: a demand cancelled before the stop still refuses
// its retained root recheck after stop and re-enable, while the
// other member's independent need still rechecks.
func TestHouseholdModuleReenableRevivesNothing(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-revive-1", Selection: selection(), Scope: Scope{AudioLanguage: "en"}})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-revive-1", Selection: selection(), Scope: Scope{AudioLanguage: "en"}})
	if err != nil {
		t.Fatal(err)
	}
	approved := approveRequest(t, ctx, f, created, "revive-decide-1")
	aliceID := userIDByName(t, ctx, f, "alice")

	aliceRoot := created
	aliceRoot.Revision = approved.Revision
	ref := requestRootRef(t, ctx, f, aliceRoot)
	recheck := func(r auth.RequestRootRef) error {
		var out error
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			out = f.svc.RecheckRequestAuthority(ctx, tx, r, RequestBindingFor(r, 1), time.Unix(2000, 0))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if err := recheck(ref); err != nil {
		t.Fatalf("root before cancel = %v, want nil", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CancelRequesterNeed(ctx, tx, created.ID, aliceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := recheck(ref); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("root after cancel = %v, want ErrRequestRootDenied", err)
	}

	lc := NewLifecycle()
	lc.StopHousehold()
	enabled := lc.EnableHousehold()
	if enabled.State != "enabled" {
		t.Fatalf("re-enabled state = %+v, want enabled", enabled)
	}
	if err := recheck(ref); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("cancelled root after re-enable = %v, want ErrRequestRootDenied (re-enable revives nothing)", err)
	}

	bobRoot := joined
	bobRoot.Revision = approved.Revision
	bobRef := requestRootRef(t, ctx, f, bobRoot)
	if err := recheck(bobRef); err != nil {
		t.Fatalf("bob root after alice cancel + stop/enable = %v, want nil", err)
	}
}

// TestHouseholdModuleStateSurvivesRestart proves the durable row is
// the restart truth: a stop persisted by one Lifecycle is loaded by
// a new Lifecycle over the same store, the acting user is recorded
// on a caller-transaction transition, and a stale participant loses
// its revision CAS and reloads instead of resurrecting enabled.
func TestHouseholdModuleStateSurvivesRestart(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	aliceID := userIDByName(t, ctx, f, "alice")

	first := NewDurableLifecycle(f.db)
	if err := first.Install(ctx); err != nil {
		t.Fatal(err)
	}
	stopped := first.StopHousehold()
	if stopped.State != "disabled" || stopped.Revision != 3 {
		t.Fatalf("stopped = %+v, want disabled rev 3 (enabled -> stopping -> disabled)", stopped)
	}

	restarted := NewDurableLifecycle(f.db)
	if err := restarted.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if got := restarted.State(); got.State != "disabled" || got.Revision != 3 {
		t.Fatalf("restarted state = %+v, want disabled rev 3", got)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return restarted.CheckAdmission(ctx, tx)
	}); !errors.Is(err, ErrHouseholdDisabled) {
		t.Fatalf("restarted admission = %v, want ErrHouseholdDisabled", err)
	}

	var enabled ModuleState
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		enabled, err = restarted.EnableHouseholdTx(ctx, tx, aliceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if enabled.State != "enabled" || enabled.Revision != 4 {
		t.Fatalf("enabled = %+v, want enabled rev 4", enabled)
	}
	var rowState string
	var rowRevision, rowBy int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state, revision, updated_by FROM household_module_state WHERE module_key = 'household'`).Scan(&rowState, &rowRevision, &rowBy)
	}); err != nil {
		t.Fatal(err)
	}
	if rowState != "enabled" || rowRevision != 4 || rowBy != aliceID {
		t.Fatalf("durable row = %q rev %d by %d, want enabled rev 4 by alice %d", rowState, rowRevision, rowBy, aliceID)
	}

	again := NewDurableLifecycle(f.db)
	if err := again.Install(ctx); err != nil {
		t.Fatal(err)
	}
	if got := again.State(); got.State != "enabled" || got.Revision != 4 {
		t.Fatalf("re-restarted state = %+v, want enabled rev 4", got)
	}

	stale := NewDurableLifecycle(f.db)
	if err := stale.Install(ctx); err != nil {
		t.Fatal(err)
	}
	again.StopHousehold()
	if got := stale.EnableHousehold(); got.State != "disabled" {
		t.Fatalf("stale enable = %+v, want disabled (lost CAS reloads the durable row)", got)
	}
}
