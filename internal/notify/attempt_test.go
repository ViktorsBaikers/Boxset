package notify_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

// TestDeliveryExhaustionVisible proves attempts are bounded per
// destination: exhaustion stops sending, stays visible with a next
// action, and an operator redrive is the only way back. The other
// destination keeps delivering throughout.
func TestDeliveryExhaustionVisible(t *testing.T) {
	var healed atomic.Bool
	sender := &fakeSender{fn: func(intent notify.Intent, _ int) (string, error) {
		if intent.Message.Destination.ID == 7 && !healed.Load() {
			return notify.OutcomeFailed, nil
		}
		return notify.OutcomeDelivered, nil
	}}
	d := newDispatcher(t, &fakeCommitter{}, sender, nil, 3)
	ctx := context.Background()

	got, err := d.Accept(ctx, intentOf("flaky", 7))
	if err != nil {
		t.Fatalf("Accept flaky: %v", err)
	}
	if got.State != notify.StatePending || got.Attempts != 1 {
		t.Fatalf("after first failure: %+v, want pending/1", got)
	}
	other, err := d.Accept(ctx, intentOf("steady", 8))
	if err != nil {
		t.Fatalf("Accept steady: %v", err)
	}
	if other.State != notify.StateDelivered {
		t.Fatalf("independent destination blocked by failing one: %+v", other)
	}

	for range 5 {
		if _, err := d.Retry(ctx); err != nil {
			t.Fatalf("Retry: %v", err)
		}
	}
	got, _ = d.Get("flaky")
	if got.State != notify.StateExhausted || got.Attempts != 3 || got.Reason != "attempts_exhausted" {
		t.Fatalf("after bound: %+v, want exhausted/3/attempts_exhausted", got)
	}
	if got.NextAction() != "inspect_then_redrive" {
		t.Fatalf("NextAction = %q, want inspect_then_redrive", got.NextAction())
	}
	if n := sender.count("flaky"); n != 3 {
		t.Fatalf("exhausted attempt kept sending: sends = %d, want 3", n)
	}

	if _, err := d.Redrive("flaky"); err != nil {
		t.Fatalf("Redrive: %v", err)
	}
	healed.Store(true)
	if _, err := d.Retry(ctx); err != nil {
		t.Fatalf("Retry after redrive: %v", err)
	}
	got, _ = d.Get("flaky")
	if got.State != notify.StateDelivered {
		t.Fatalf("redriven attempt: %+v, want delivered", got)
	}
}
