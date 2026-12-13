package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/delivery"
)

type countingSender struct{ calls int }

func (c *countingSender) Send(_ context.Context, _ delivery.HandoffRef) error {
	c.calls++
	return nil
}

func TestHouseholdLogicalDelivery(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := CreateInput{RequestID: "alice-notify-1", Selection: selection(), ScopeText: "movie"}
	created, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := f.svc.NotificationOutcome(ctx, f.alice, created.ID)
	if err != nil || outcome != delivery.OutcomePending {
		t.Fatalf("pre-delivery outcome = %q, %v; want pending", outcome, err)
	}
	// No physical sender bound: no send, no fake ack.
	res, err := f.svc.DeliverNotification(ctx, created.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Outcome == delivery.OutcomeDelivered {
			t.Fatalf("nil sender delivered: %+v", r)
		}
	}
	sender := &countingSender{}
	if _, err := f.svc.DeliverNotification(ctx, created.ID, sender, nil); err != nil {
		t.Fatal(err)
	}
	if sender.calls != 1 {
		t.Fatalf("physical sends = %d, want 1 (one admin handoff)", sender.calls)
	}
	outcome, err = f.svc.NotificationOutcome(ctx, f.alice, created.ID)
	if err != nil || outcome != delivery.OutcomeDelivered {
		t.Fatalf("post-delivery outcome = %q, %v; want delivered", outcome, err)
	}
	// Foreign member reads nothing, exactly as Get.
	if _, err := f.svc.NotificationOutcome(ctx, f.bob, created.ID); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("bob outcome err = %v, want ErrRequestNotFound", err)
	}
	// Delivered handoffs are never resent.
	if _, err := f.svc.DeliverNotification(ctx, created.ID, sender, nil); err != nil {
		t.Fatal(err)
	}
	if sender.calls != 1 {
		t.Fatalf("resends = %d, want still 1", sender.calls)
	}
}

func TestHouseholdRepeatedIntent(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := CreateInput{RequestID: "alice-repeat-1", Selection: selection(), ScopeText: "movie"}
	created, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Create(ctx, f.alice, in); err != nil {
		t.Fatal(err)
	}
	joinIn := CreateInput{RequestID: "bob-repeat-1", Selection: selection(), ScopeText: "movie"}
	if _, err := f.svc.Join(ctx, f.bob, joinIn); err != nil {
		t.Fatal(err)
	}
	var intents int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT count(*) FROM delivery_intent WHERE request_id = ?`, created.ID).Scan(&intents)
	}); err != nil {
		t.Fatal(err)
	}
	if intents != 1 {
		t.Fatalf("intents = %d, want 1 logical intent across create/replay/join", intents)
	}
	sender := &countingSender{}
	for range 2 {
		if _, err := f.svc.DeliverNotification(ctx, created.ID, sender, nil); err != nil {
			t.Fatal(err)
		}
	}
	if sender.calls != 1 {
		t.Fatalf("physical sends = %d, want 1 per handoff", sender.calls)
	}
}

func TestHouseholdLogicalDeliveryWithdrawnRecipient(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	in := CreateInput{RequestID: "alice-withdrawn-1", Selection: selection(), ScopeText: "movie"}
	created, err := f.svc.Create(ctx, f.alice, in)
	if err != nil {
		t.Fatal(err)
	}
	// Withdraw the sole admin recipient before any send.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE "user" SET disabled = 1 WHERE username = 'owner'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	sender := &countingSender{}
	res, err := f.svc.DeliverNotification(ctx, created.ID, sender, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Outcome != delivery.OutcomeWithheld {
			t.Fatalf("withdrawn outcome = %+v, want withheld", r)
		}
	}
	if sender.calls != 0 {
		t.Fatalf("withdrawn recipient sends = %d, want 0", sender.calls)
	}
	outcome, err := f.svc.NotificationOutcome(ctx, f.alice, created.ID)
	if err != nil || outcome != delivery.OutcomeWithheld {
		t.Fatalf("projected outcome = %q, %v; want withheld", outcome, err)
	}
}
