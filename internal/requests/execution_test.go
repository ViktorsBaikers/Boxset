package requests

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func requestRootRef(t *testing.T, ctx context.Context, f fixture, d Detail) auth.RequestRootRef {
	t.Helper()
	ref := auth.RequestRootRef{ScopeNamespace: auth.RequestRootNamespace}
	err := f.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT restore_epoch FROM installation WHERE id = 1`).Scan(&ref.RestoreEpoch); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `
			SELECT u.id FROM request_need_link l JOIN "user" u ON u.id = l.user_id
			WHERE l.request_id = ? AND l.need_id = ?`, d.ID, d.NeedID).Scan(&ref.UserID); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT id FROM request_decision WHERE request_id = ?`, d.ID).Scan(&ref.DecisionID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT revision FROM version_need WHERE id = ?`, d.NeedID).Scan(&ref.NeedRevision)
	})
	if err != nil {
		t.Fatal(err)
	}
	ref.RequestID = d.ID
	ref.RequestRevision = d.Revision
	ref.NeedID = d.NeedID
	ref.TitleID = d.TitleID
	ref.SlotID = d.SlotID
	return ref
}

// TestRecheckRequestAuthority proves the retained request root
// revalidates in-tx: exact ref and binding pass, a stale revision,
// a wrong binding digest, a foreign epoch and a disabled member
// each refuse without touching accepted work.
func TestRecheckRequestAuthority(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-root-1", Selection: selection(), ScopeText: "movie",
	})
	if err != nil {
		t.Fatal(err)
	}
	approved := approveRequest(t, ctx, f, created, "root-decide-1")
	approved.NeedID = created.NeedID
	ref := requestRootRef(t, ctx, f, approved)
	now := time.Unix(2000, 0)

	recheck := func(r auth.RequestRootRef, b auth.ExecutionBinding) error {
		var out error
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			out = f.svc.RecheckRequestAuthority(ctx, tx, r, b, now)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	if err := recheck(ref, RequestBindingFor(ref, 1)); err != nil {
		t.Fatalf("exact root recheck = %v, want nil", err)
	}
	stale := ref
	stale.RequestRevision++
	if err := recheck(stale, RequestBindingFor(stale, 1)); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("stale revision = %v, want ErrRequestRootDenied", err)
	}
	foreign := ref
	foreign.RestoreEpoch++
	if err := recheck(foreign, RequestBindingFor(foreign, 1)); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("foreign epoch = %v, want ErrRequestRootDenied", err)
	}
	bad := RequestBindingFor(ref, 1)
	bad.PayloadSHA256 = bad.PayloadSHA256[:63] + "0"
	if bad.PayloadSHA256 == RequestBindingFor(ref, 1).PayloadSHA256 {
		bad.PayloadSHA256 = bad.PayloadSHA256[:63] + "1"
	}
	if err := recheck(ref, bad); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("wrong binding = %v, want ErrRequestRootDenied", err)
	}
	if err := ref.Validate(); err != nil {
		t.Fatalf("valid ref = %v", err)
	}
	zero := ref
	zero.NeedID = 0
	if err := zero.Validate(); !errors.Is(err, auth.ErrAutomationDenied) {
		t.Fatalf("zero need validate = %v, want ErrAutomationDenied", err)
	}

	// Disabling the member after acceptance revokes new effects:
	// the same retained root now refuses.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE "user" SET disabled = 1 WHERE id = ?`, ref.UserID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := recheck(ref, RequestBindingFor(ref, 1)); !errors.Is(err, ErrRequestRootDenied) {
		t.Fatalf("disabled member = %v, want ErrRequestRootDenied", err)
	}
}
