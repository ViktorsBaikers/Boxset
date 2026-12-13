package delivery

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"fmt"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestAcceptLogicalOneIntentTwoHandoffs(t *testing.T) {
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
	second, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "owner-two", "second-admin-pass", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	err = db.Write(t.Context(), func(tx *sql.Tx) error {
		var opID, reqID int64
		digest := string(bytes64(1))
		if _, err := tx.Exec(`INSERT INTO household_operation (id, revision, installation_ref, subject_kind, subject_user_id, operation_code, resource_namespace, resource_id, request_id, payload_digest, state, created_at) VALUES (1,1,'inst','user',?, 'request_create','household_request',1,'r1',?, 'completed', ?)`, admin.ID, digest, now.Unix()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO title (id, metadata_id, kind, name) VALUES (1,'tmdb:1','movie','T')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language) VALUES (1,1,'default','default','default',1,'local',0,'en','en')`); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO household_request (id, revision, title_id, slot_id, status, reason_code, scope_text, created_by, created_at, updated_at) VALUES (1,1,1,1,'requested','awaiting_admin_review','movie',?, ?, ?)`, admin.ID, now.Unix(), now.Unix()); err != nil {
			return err
		}
		opID, reqID = 1, 1
		ref, err := AcceptLogical(t.Context(), tx, reqID, opID, now)
		if err != nil {
			return err
		}
		if ref.Handoffs != 2 {
			t.Fatalf("handoffs = %d, want 2 (one per active admin)", ref.Handoffs)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = second
}

func bytes64(b byte) []byte {
	out := make([]byte, 64)
	for i := range out {
		out[i] = 'a'
	}
	return out
}

type fakeSender struct {
	calls     map[int64]int
	failFirst map[int64]int
}

func (f *fakeSender) Send(_ context.Context, h HandoffRef) error {
	f.calls[h.RecipientUserID]++
	if f.calls[h.RecipientUserID] <= f.failFirst[h.RecipientUserID] {
		return fmt.Errorf("provider: %w", ErrAckLost)
	}
	return nil
}

func seedIntent(t *testing.T, db *store.DB, adminID, reqID int64, now time.Time) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		digest := string(bytes64(byte(reqID)))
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
		_, err := AcceptLogical(t.Context(), tx, reqID, reqID, now)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLogicalRequestDelivery(t *testing.T) {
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
	second, err := auth.CreateUser(t.Context(), db, auth.NewHasher(), "owner-two", "second-admin-pass", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	seedIntent(t, db, admin.ID, 1, now)

	withdrawn := second.ID
	check := func(_ context.Context, _ *sql.Tx, _, recipientID int64) (bool, error) {
		return recipientID != withdrawn, nil
	}
	sender := &fakeSender{calls: map[int64]int{}, failFirst: map[int64]int{admin.ID: 1}}
	res, err := Deliver(t.Context(), db, sender, check, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("results = %d, want 2 handoffs under one intent", len(res))
	}
	byRecipient := map[int64]DeliveryResult{}
	for _, r := range res {
		byRecipient[r.Handoff.RecipientUserID] = r
	}
	if got := byRecipient[admin.ID]; got.Outcome != OutcomeUncertain || got.Handoff.Attempts != 1 {
		t.Fatalf("lost-ack handoff = %+v, want uncertain after 1 attempt", got)
	}
	if got := byRecipient[second.ID]; got.Outcome != OutcomeWithheld {
		t.Fatalf("withdrawn handoff = %+v, want withheld", got)
	}
	if sender.calls[second.ID] != 0 {
		t.Fatalf("withdrawn recipient sends = %d, want 0", sender.calls[second.ID])
	}
	res, err = Deliver(t.Context(), db, sender, check, 1)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Outcome != OutcomeDelivered || sender.calls[admin.ID] != 2 {
		t.Fatalf("redelivery = %+v calls=%d, want delivered on same handoff", res[0], sender.calls[admin.ID])
	}
	if _, err := Deliver(t.Context(), db, sender, check, 1); err != nil {
		t.Fatal(err)
	}
	if sender.calls[admin.ID] != 2 {
		t.Fatalf("post-delivery sends = %d, want 2", sender.calls[admin.ID])
	}

	seedIntent(t, db, admin.ID, 2, now)
	res, err = Deliver(t.Context(), db, nil, check, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if r.Outcome == OutcomeDelivered {
			t.Fatalf("nil sender produced delivered: %+v", r)
		}
	}

	seedIntent(t, db, admin.ID, 3, now)
	alwaysLost := &fakeSender{calls: map[int64]int{}, failFirst: map[int64]int{admin.ID: 99, second.ID: 99}}
	allCurrent := func(_ context.Context, _ *sql.Tx, _, _ int64) (bool, error) { return true, nil }
	for range MaxHandoffAttempts + 2 {
		res, err = Deliver(t.Context(), db, alwaysLost, allCurrent, 3)
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range res {
		if r.Outcome != OutcomeExhausted {
			t.Fatalf("exhausted handoff = %+v, want exhausted", r)
		}
	}
	if alwaysLost.calls[admin.ID] != MaxHandoffAttempts || alwaysLost.calls[second.ID] != MaxHandoffAttempts {
		t.Fatalf("physical calls = %v, want %d per handoff", alwaysLost.calls, MaxHandoffAttempts)
	}

	if AggregateOutcome(nil) != OutcomeWithheld {
		t.Fatal("empty aggregate must be withheld")
	}
	if AggregateOutcome([]string{OutcomeDelivered, OutcomeDelivered}) != OutcomeDelivered {
		t.Fatal("all-delivered aggregate must be delivered")
	}
}
