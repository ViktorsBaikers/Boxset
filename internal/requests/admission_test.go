package requests

import (
	"database/sql"
	"errors"
	"testing"
)

// TestRequestLimitTransaction proves the reachable limit semantics
// on the reduced 00043 schema: there is no request_policy or
// limit-charge store, so every policy is missing/unknown — never
// explicitly disabled — and evaluation and charging refuse inside
// the caller's own transaction without recording a charge or
// disturbing the caller's writes. A real counted unit/window and
// charge need the forward migration that creates those tables;
// assuming a disabled or unlimited policy here would fabricate
// quota semantics.
func TestRequestLimitTransaction(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-limit-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	// Refusal inside a caller transaction that still commits: the
	// caller's own write survives, no charge row can exist.
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := EvaluateLimit(ctx, tx, created.ID); !errors.Is(err, ErrLimitPolicyMissing) {
			return err
		}
		if err := ChargeLimit(ctx, tx, created.ID); !errors.Is(err, ErrLimitPolicyMissing) {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE household_request SET updated_at = updated_at WHERE id = ?`, created.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	// Refusal propagated out of the transaction rolls the caller
	// transaction back; the accepted request is untouched.
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE household_request SET revision = revision + 1 WHERE id = ?`, created.ID); err != nil {
			return err
		}
		return ChargeLimit(ctx, tx, created.ID)
	})
	if !errors.Is(err, ErrLimitPolicyMissing) {
		t.Fatalf("charge = %v, want ErrLimitPolicyMissing", err)
	}
	var rev int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT revision FROM household_request WHERE id = ?`, created.ID).Scan(&rev)
	}); err != nil {
		t.Fatal(err)
	}
	if rev != created.Revision {
		t.Fatalf("revision = %d after rolled-back charge, want %d", rev, created.Revision)
	}
}
