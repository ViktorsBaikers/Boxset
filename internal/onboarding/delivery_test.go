package onboarding

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/delivery"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type deliverySender struct {
	calls   int
	lostAck bool
}

func (s *deliverySender) Send(context.Context, delivery.HandoffRef) error {
	s.calls++
	if s.lostAck {
		return fmt.Errorf("provider: %w", delivery.ErrAckLost)
	}
	return nil
}

func seedDeliveryIntent(t *testing.T, db *store.DB, adminID, reqID int64, now time.Time) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		digest := strings.Repeat("a", 64)
		if _, err := tx.Exec(`INSERT INTO household_operation (id, revision, installation_ref, subject_kind, subject_user_id, operation_code, resource_namespace, resource_id, request_id, payload_digest, state, created_at) VALUES (?,1,'inst','user',?, 'request_create','household_request',?,? ,?, 'completed', ?)`, reqID, adminID, reqID, fmt.Sprint(reqID), digest, now.Unix()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO title (id, metadata_id, kind, name) VALUES (?,?,'movie','T')`, reqID, fmt.Sprintf("tmdb:%d", reqID)); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language) VALUES (?,?,'default','default','default',1,'local',0,'en','en')`, reqID, reqID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO household_request (id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at) VALUES (?,1,?,?, 'requested','awaiting_admin_review','movie',?, ?, ?)`, reqID, reqID, reqID, adminID, now.Unix(), now.Unix()); err != nil {
			return err
		}
		_, err := delivery.AcceptLogical(t.Context(), tx, reqID, reqID, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestM14Delivery proves the bound producer behind the Settings delivery
// surface: one logical intent commits with acceptance, a handoff is
// delivered only on a recorded sender ack, a lost ack stays uncertain
// under the same intent (never a safe fresh send), an unconfigured
// intent aggregates to withheld rather than delivered, and a delivered
// handoff is never resent. The actual HTTPS origin and browser push
// recipient remain checkpoint-blocked outside this proof.
func TestM14Delivery(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	setup := auth.NewSetup(db, auth.NewHasher(), dir)
	if _, err := setup.Arm(t.Context(), "synthetic-delivery-setup"); err != nil {
		t.Fatal(err)
	}
	admin, err := setup.Create(t.Context(), auth.Verifier("synthetic-delivery-setup"), "owner", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	current := func(context.Context, *sql.Tx, int64, int64) (bool, error) { return true, nil }

	// No sender bound: no send, no fake ack.
	seedDeliveryIntent(t, db, admin.ID, 1, now)
	res, err := delivery.Deliver(t.Context(), db, nil, current, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 {
		t.Fatalf("results = %d, want 1 handoff for the one admin", len(res))
	}
	if res[0].Outcome == delivery.OutcomeDelivered {
		t.Fatalf("nil sender produced delivered: %+v", res[0])
	}

	// Lost ack: attempt counted, outcome uncertain, never delivered.
	lost := &deliverySender{lostAck: true}
	res, err = delivery.Deliver(t.Context(), db, lost, current, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Outcome != delivery.OutcomeUncertain || res[0].Handoff.Attempts != 1 {
		t.Fatalf("lost-ack handoff = %+v, want uncertain after 1 attempt", res[0])
	}

	// Acked redelivery on the same handoff delivers exactly once.
	acked := &deliverySender{}
	res, err = delivery.Deliver(t.Context(), db, acked, current, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Outcome != delivery.OutcomeDelivered || acked.calls != 1 {
		t.Fatalf("acked handoff = %+v calls=%d, want delivered on 1 send", res[0], acked.calls)
	}
	if _, err := delivery.Deliver(t.Context(), db, acked, current, 1); err != nil {
		t.Fatal(err)
	}
	if acked.calls != 1 {
		t.Fatalf("post-delivery sends = %d, want still 1", acked.calls)
	}

	// A withdrawn recipient is never sent to.
	seedDeliveryIntent(t, db, admin.ID, 2, now)
	withdrawn := func(context.Context, *sql.Tx, int64, int64) (bool, error) { return false, nil }
	res, err = delivery.Deliver(t.Context(), db, acked, withdrawn, 2)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Outcome != delivery.OutcomeWithheld || acked.calls != 1 {
		t.Fatalf("withdrawn handoff = %+v calls=%d, want withheld with no send", res[0], acked.calls)
	}

	// Unconfigured delivery (no handoffs) aggregates to withheld.
	if got := delivery.AggregateOutcome(nil); got != delivery.OutcomeWithheld {
		t.Fatalf("empty aggregate = %q, want withheld", got)
	}
	if got := delivery.AggregateOutcome([]string{delivery.OutcomeDelivered}); got != delivery.OutcomeDelivered {
		t.Fatalf("delivered aggregate = %q, want delivered", got)
	}

	// Duplicate logical intent for one request is refused.
	err = db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := delivery.AcceptLogical(t.Context(), tx, 1, 1, now)
		return err
	})
	if err == nil {
		t.Fatal("second intent for one request accepted, want refused")
	}
}
