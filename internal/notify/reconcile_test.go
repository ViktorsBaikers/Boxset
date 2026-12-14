package notify_test

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

// TestDeliveryReconcileRestart proves restart semantics: a restored
// in-flight attempt becomes unknown (never blindly replayed), pending
// work resumes with its attempt count intact, exhaustion survives, and
// unknowns resolve only through reconciliation before any redispatch.
func TestDeliveryReconcileRestart(t *testing.T) {
	data, err := os.ReadFile("testdata/delivery.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	snap, err := notify.UnmarshalDeliverySnapshot(data)
	if err != nil {
		t.Fatalf("UnmarshalDeliverySnapshot: %v", err)
	}

	sender := &fakeSender{}
	reconciler := &fakeReconciler{fn: func(intent notify.Intent, _ int) (string, error) {
		switch intent.Identity {
		case "restart-a":
			return notify.OutcomeDelivered, nil
		case "restart-d":
			return notify.OutcomeFailed, nil
		}
		return notify.OutcomeUnknown, nil
	}}
	d := newDispatcher(t, &fakeCommitter{}, sender, reconciler, 3)
	if err := d.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	ctx := context.Background()

	if got, _ := d.Get("restart-a"); got.State != notify.StateUnknown {
		t.Fatalf("restored in-flight: %+v, want unknown", got)
	}
	if got, _ := d.Get("restart-b"); got.State != notify.StatePending || got.Attempts != 2 {
		t.Fatalf("restored pending: %+v, want pending/2", got)
	}
	if got, _ := d.Get("restart-c"); got.State != notify.StateExhausted || got.NextAction() != "inspect_then_redrive" {
		t.Fatalf("restored exhausted: %+v, want exhausted with next action", got)
	}

	// Pending redispatches; unknowns and exhausted never resend.
	if _, err := d.Retry(ctx); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if n := sender.count("restart-a"); n != 0 {
		t.Fatalf("unknown restart-a resent %d times before reconcile", n)
	}
	if n := sender.count("restart-b"); n != 1 {
		t.Fatalf("pending restart-b sends = %d, want 1", n)
	}
	if got, _ := d.Get("restart-b"); got.State != notify.StateDelivered || got.Attempts != 3 {
		t.Fatalf("restart-b after retry: %+v, want delivered/3", got)
	}
	if n := sender.count("restart-c"); n != 0 {
		t.Fatalf("exhausted restart-c resent %d times after restart", n)
	}

	changed, err := d.ReconcileUnknown(ctx)
	if err != nil {
		t.Fatalf("ReconcileUnknown: %v", err)
	}
	if len(changed) != 2 {
		t.Fatalf("reconciled = %d, want 2 (restart-a, restart-d)", len(changed))
	}
	if got, _ := d.Get("restart-a"); got.State != notify.StateDelivered || got.Reason != "reconciled_delivered" {
		t.Fatalf("restart-a after reconcile: %+v, want delivered without resend", got)
	}
	if n := sender.count("restart-a"); n != 0 {
		t.Fatalf("restart-a resent by reconciliation: %d sends", n)
	}
	if got, _ := d.Get("restart-d"); got.State != notify.StatePending || got.Reason != "reconciled_not_delivered" {
		t.Fatalf("restart-d after reconcile: %+v, want pending/reconciled_not_delivered", got)
	}

	if _, err := d.Retry(ctx); err != nil {
		t.Fatalf("Retry reconciled: %v", err)
	}
	if got, _ := d.Get("restart-d"); got.State != notify.StateDelivered || sender.count("restart-d") != 1 {
		t.Fatalf("restart-d redispatch: %+v sends=%d, want delivered/1", got, sender.count("restart-d"))
	}
}

// TestDeliverySnapshotCapturesInFlight proves a snapshot taken while an
// attempt is live restores it as unknown, not as a fresh pending replay.
func TestDeliverySnapshotCapturesInFlight(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	sender := &fakeSender{fn: func(_ notify.Intent, _ int) (string, error) {
		once.Do(func() { close(entered) })
		<-release
		return notify.OutcomeDelivered, nil
	}}
	d := newDispatcher(t, &fakeCommitter{}, sender, nil, 3)
	ctx := context.Background()
	done := make(chan struct{})
	go func() {
		_, _ = d.Accept(ctx, intentOf("live", 7))
		close(done)
	}()
	<-entered

	snap := d.Snapshot()
	if len(snap.Attempts) != 1 || snap.Attempts[0].State != notify.StateInFlight {
		t.Fatalf("snapshot during send: %+v, want one in_flight attempt", snap.Attempts)
	}
	restored := newDispatcher(t, &fakeCommitter{}, &fakeSender{}, nil, 3)
	if err := restored.Restore(snap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if got, _ := restored.Get("live"); got.State != notify.StateUnknown || got.Attempts != 1 {
		t.Fatalf("restored live attempt: %+v, want unknown/1", got)
	}

	close(release)
	<-done
}
