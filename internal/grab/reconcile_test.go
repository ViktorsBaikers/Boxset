package grab

import (
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestReconcileCrashWindows reopens the store the way a killed process leaves
// it: one accepted intent and one unknown client add survive, and reconciliation
// through the client's own identity converges without a second add. A repeat
// reconcile after the submission is known never dials again.
func TestReconcileCrashWindows(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{addErr: &outbound.Error{Reason: "mutation_timeout", Unknown: true}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if !errors.Is(err, ErrUnknownOutcome) || receipt.State != "unknown" {
		t.Fatalf("grab = %+v, %v", receipt, err)
	}
	if driver.addCount() != 1 {
		t.Fatalf("adds before death = %d", driver.addCount())
	}
	if err := fx.db.Close(); err != nil {
		t.Fatal(err)
	}

	// A restarted process reads the same durable intent and submission.
	db, err := store.Open(t.Context(), fx.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	spool, err := OpenSpool(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = spool.Close() })
	restarted := New(db, Config{Spool: spool, Drivers: driverOf(driver), Current: fx.current,
		Now: func() time.Time { return time.Unix(2000, 0) }})
	driver.members = []client.SelectedMember{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "nzo-1"}, Name: "Dune 2021 1080p", SizeBytes: 10,
	}}
	reconciled, err := restarted.Reconcile(t.Context(), fx.actor, receipt.SelectedWorkID)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.State != "submitted" || reconciled.ItemID != "nzo-1" {
		t.Fatalf("reconcile = %+v", reconciled)
	}
	if driver.addCount() != 1 {
		t.Fatalf("reconcile resent the add: %d", driver.addCount())
	}
	if driver.lookupCount() != 1 {
		t.Fatalf("reconcile locates = %d", driver.lookupCount())
	}

	// The submission is now known: a second reconcile is a read of the same
	// receipt and makes no external call.
	again, err := restarted.Reconcile(t.Context(), fx.actor, receipt.SelectedWorkID)
	if err != nil {
		t.Fatal(err)
	}
	if again.State != "submitted" || again.ItemID != "nzo-1" || driver.addCount() != 1 || driver.lookupCount() != 1 {
		t.Fatalf("repeat reconcile = %+v adds=%d locates=%d", again, driver.addCount(), driver.lookupCount())
	}

	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		var intents, submissions, accepted int
		if err := tx.QueryRowContext(t.Context(), `SELECT
			(SELECT COUNT(*) FROM grab_intent),
			(SELECT COUNT(*) FROM grab_submission),
			(SELECT COUNT(*) FROM grab_submission WHERE state = 'submitted')`).Scan(&intents, &submissions, &accepted); err != nil {
			return err
		}
		if intents != 1 || submissions != 1 || accepted != 1 {
			t.Fatalf("durable intent = %d/%d/%d, want one accepted submission", intents, submissions, accepted)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestReconcileMissingItemStaysUnknown proves an absent client item never turns
// into a second add or a fabricated completion.
func TestReconcileMissingItemStaysUnknown(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{addErr: &outbound.Error{Reason: "mutation_timeout", Unknown: true}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if !errors.Is(err, ErrUnknownOutcome) {
		t.Fatalf("grab = %+v, %v", receipt, err)
	}
	reconciled, err := svc.Reconcile(t.Context(), fx.actor, receipt.SelectedWorkID)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.State != "unknown" || driver.addCount() != 1 || driver.lookupCount() != 1 {
		t.Fatalf("missing item reconcile = %+v adds=%d locates=%d", reconciled, driver.addCount(), driver.lookupCount())
	}
}

// TestGrabReconcileActorRefused proves reconciliation of an unknown
// submission by another principal is refused before the driver is touched,
// and leaves the submission unknown.
func TestGrabReconcileActorRefused(t *testing.T) {
	fx := newGrabFixture(t)
	driver := &fakeDriver{addErr: &outbound.Error{Reason: "mutation_timeout", Unknown: true}}
	svc := fx.service(t, &fakeFetcher{body: []byte(validNZB)}, driverOf(driver))
	receipt, err := svc.Grab(t.Context(), fx.actor, fx.request())
	if !errors.Is(err, ErrUnknownOutcome) || receipt.State != "unknown" {
		t.Fatalf("grab = %+v, %v", receipt, err)
	}
	if driver.addCount() != 1 || driver.lookupCount() != 0 {
		t.Fatalf("unknown grab adds=%d locates=%d, want 1/0", driver.addCount(), driver.lookupCount())
	}
	if _, err := svc.Reconcile(t.Context(), otherGrabActor(t, fx), receipt.SelectedWorkID); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("other-actor reconcile = %v, want ErrInvalidRequest", err)
	}
	if driver.addCount() != 1 || driver.lookupCount() != 0 {
		t.Fatalf("refused reconcile touched the driver adds=%d locates=%d, want 1/0", driver.addCount(), driver.lookupCount())
	}
	var state string
	if err := fx.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state FROM grab_submission`).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "unknown" {
		t.Fatalf("submission after refused reconcile = %q, want unknown", state)
	}
}
