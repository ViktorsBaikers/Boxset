package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func linkCount(t *testing.T, ctx context.Context, f fixture, requestID, userID int64) int {
	t.Helper()
	var n int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM request_need_link WHERE request_id = ? AND user_id = ?`, requestID, userID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func needState(t *testing.T, ctx context.Context, f fixture, needID int64) string {
	t.Helper()
	var state string
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state FROM version_need WHERE id = ?`, needID).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	return state
}

// TestHouseholdScopedCancel proves scoped cancellation: only the
// caller's own link goes, the other member's need/link and the shared
// request survive, no need is retired, a later verified publication
// satisfies only the remaining member, the cancelled member's retained
// root no longer rechecks for new effects, and foreign or repeated
// cancels refuse without deleting anything.
func TestHouseholdScopedCancel(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-cancel-1", Selection: selection(), Scope: Scope{AudioLanguage: "en"}})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-cancel-1", Selection: selection(), Scope: Scope{AudioLanguage: "en"}})
	if err != nil {
		t.Fatal(err)
	}
	approved := approveRequest(t, ctx, f, created, "cancel-decide-1")
	aliceID := userIDByName(t, ctx, f, "alice")
	bobID := userIDByName(t, ctx, f, "bob")
	veraID := userIDByName(t, ctx, f, "vera")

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

	// Foreign member with no link: refused, nothing deleted.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CancelRequesterNeed(ctx, tx, created.ID, veraID)
		return err
	}); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("foreign cancel = %v, want ErrRequestNotFound", err)
	}
	if linkCount(t, ctx, f, created.ID, aliceID) != 1 || linkCount(t, ctx, f, created.ID, bobID) != 1 {
		t.Fatal("foreign cancel deleted a link")
	}

	var needID int64
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		needID, err = CancelRequesterNeed(ctx, tx, created.ID, aliceID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if needID != created.NeedID {
		t.Fatalf("cancelled need = %d, want %d", needID, created.NeedID)
	}
	if linkCount(t, ctx, f, created.ID, aliceID) != 0 {
		t.Fatal("alice link survived cancel")
	}
	if linkCount(t, ctx, f, created.ID, bobID) != 1 {
		t.Fatal("bob link lost by alice cancel")
	}
	// No retirement: both need rows remain active, request untouched.
	if got := needState(t, ctx, f, created.NeedID); got != "active" {
		t.Fatalf("alice need state = %q, want active (cancel is not retirement)", got)
	}
	if got := needState(t, ctx, f, joined.NeedID); got != "active" {
		t.Fatalf("bob need state = %q, want active", got)
	}
	var status string
	var revision int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT status, revision FROM household_request WHERE id = ?`, created.ID).Scan(&status, &revision)
	}); err != nil {
		t.Fatal(err)
	}
	if status != StatusApproved || revision != approved.Revision {
		t.Fatalf("request after scoped cancel = %s rev %d, want approved rev %d", status, revision, approved.Revision)
	}

	// Replay: the cancelled member cancelling again refuses.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := CancelRequesterNeed(ctx, tx, created.ID, aliceID)
		return err
	}); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("repeat cancel = %v, want ErrRequestNotFound", err)
	}

	// A verified publication now satisfies only bob's remaining need.
	pub := seedPublication(t, ctx, f, created.SlotID, []string{"en"}, "verified")
	res, err := f.svc.ApplyCoverage(ctx, pub)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Satisfied) != 1 || res.Satisfied[0].UserID != bobID || res.Satisfied[0].NeedID != joined.NeedID {
		t.Fatalf("coverage after cancel = %+v, want only bob satisfied", res)
	}
	for _, r := range res.Refused {
		if r.NeedID == created.NeedID {
			t.Fatalf("cancelled need reported refused = %+v, want absent", r)
		}
	}

	// The cancelled member's retained root grants no new effect;
	// bob's independent root still rechecks.
	if err := recheck(ref); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("cancelled root recheck = %v, want ErrRequestRootDenied", err)
	}
	bobDetail := joined
	bobDetail.Revision = approved.Revision
	bobRef := requestRootRef(t, ctx, f, bobDetail)
	if err := recheck(bobRef); err != nil {
		t.Fatalf("remaining member root recheck = %v, want nil", err)
	}
}

// TestCancelSameTransactionRollback proves the enclosing transaction
// boundary: cancel, charge and limit refund either all commit
// together or all roll back, reopening the exact prior link and
// charge state.
func TestCancelSameTransactionRollback(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-cancel-2", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	joined, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-cancel-2", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	_ = joined
	aliceID := userIDByName(t, ctx, f, "alice")
	bobID := userIDByName(t, ctx, f, "bob")
	setPolicy(t, ctx, f, 1, 100)

	boom := errors.New("boom")
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := ChargeLimit(ctx, tx, created.ID); err != nil {
			return err
		}
		if _, err := CancelRequesterNeed(ctx, tx, created.ID, aliceID); err != nil {
			return err
		}
		if err := CancelLimit(ctx, tx, created.ID); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("rolled-back cancel tx = %v, want boom", err)
	}
	if linkCount(t, ctx, f, created.ID, aliceID) != 1 {
		t.Fatal("alice link lost despite rollback")
	}
	var charges int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM limit_charge WHERE request_id = ?`, created.ID).Scan(&charges)
	}); err != nil {
		t.Fatal(err)
	}
	if charges != 0 {
		t.Fatalf("charges after rollback = %d, want 0 (charge never committed)", charges)
	}

	// Committed together: charge, scoped cancel and refund share one tx.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := ChargeLimit(ctx, tx, created.ID); err != nil {
			return err
		}
		if _, err := CancelRequesterNeed(ctx, tx, created.ID, aliceID); err != nil {
			return err
		}
		return CancelLimit(ctx, tx, created.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if linkCount(t, ctx, f, created.ID, aliceID) != 0 || linkCount(t, ctx, f, created.ID, bobID) != 1 {
		t.Fatal("committed cancel links wrong")
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM limit_charge WHERE request_id = ?`, created.ID).Scan(&charges)
	}); err != nil {
		t.Fatal(err)
	}
	if charges != 0 {
		t.Fatalf("charges after committed refund = %d, want 0", charges)
	}
}

// TestServiceCancel proves the durable path: the sole linked member's
// cancel unlinks, refunds the exact charge and marks the shared
// request cancelled in one transaction, the creator still reads it
// as cancelled through Get and List, a foreign member cannot cancel,
// a repeat refuses, and a multi-member cancel leaves the shared
// request and the remaining member untouched.
func TestServiceCancel(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-cancel-3", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	setPolicy(t, ctx, f, 1, 100)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeLimit(ctx, tx, created.ID) }); err != nil {
		t.Fatal(err)
	}
	if err := func() error {
		_, err := f.svc.Cancel(ctx, f.bob, created.ID)
		return err
	}(); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("foreign service cancel = %v, want ErrRequestNotFound", err)
	}
	if linkCount(t, ctx, f, created.ID, userIDByName(t, ctx, f, "alice")) != 1 {
		t.Fatal("foreign cancel unlinked alice")
	}
	cancelled, err := f.svc.Cancel(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != StatusCancelled || cancelled.Reason != ReasonCancelled || cancelled.Revision != created.Revision+1 {
		t.Fatalf("cancelled = %+v, want cancelled rev %d", cancelled, created.Revision+1)
	}
	if got := needState(t, ctx, f, created.NeedID); got != "active" {
		t.Fatalf("need state after cancel = %q, want active", got)
	}
	var charges int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM limit_charge WHERE request_id = ?`, created.ID).Scan(&charges)
	}); err != nil {
		t.Fatal(err)
	}
	if charges != 0 {
		t.Fatalf("charges after service cancel = %d, want refunded 0", charges)
	}
	var ops int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM household_operation WHERE operation_code = 'request_cancel' AND resource_id = ?`, created.ID).Scan(&ops)
	}); err != nil {
		t.Fatal(err)
	}
	if ops != 1 {
		t.Fatalf("request_cancel operations = %d, want 1", ops)
	}
	got, err := f.svc.Get(ctx, f.alice, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusCancelled {
		t.Fatalf("creator get after cancel = %+v, want cancelled", got)
	}
	list, err := f.svc.List(ctx, f.alice, 50)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range list {
		if d.ID == created.ID && d.Status == StatusCancelled {
			found = true
		}
	}
	if !found {
		t.Fatalf("creator list after cancel = %+v, want cancelled row", list)
	}
	if _, err := f.svc.Get(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("foreign get of cancelled = %v, want ErrRequestNotFound", err)
	}
	if _, err := f.svc.Cancel(ctx, f.alice, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("repeat service cancel = %v, want ErrRequestNotFound", err)
	}

	// Multi-member: creator cancels, joiner and shared request stand.
	second, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-cancel-4", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Join(ctx, f.bob, CreateInput{RequestID: "bob-cancel-4", Selection: selection(), ScopeText: "movie"}); err != nil {
		t.Fatal(err)
	}
	scoped, err := f.svc.Cancel(ctx, f.alice, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if scoped.Status != StatusRequested {
		t.Fatalf("scoped cancel status = %q, want %q", scoped.Status, StatusRequested)
	}
	bobGot, err := f.svc.Get(ctx, f.bob, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if bobGot.Status != StatusRequested || bobGot.NeedID == 0 {
		t.Fatalf("remaining member get = %+v, want open with own need", bobGot)
	}
	if _, err := f.svc.Get(ctx, f.alice, second.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("cancelled creator get of live shared request = %v, want ErrRequestNotFound", err)
	}
	list, err = f.svc.List(ctx, f.alice, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		if d.ID == second.ID {
			t.Fatalf("cancelled creator list still shows live shared request %+v", d)
		}
	}
}
