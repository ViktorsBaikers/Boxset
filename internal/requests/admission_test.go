package requests

import (
	"database/sql"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// TestRequestLimitTransaction proves the limit semantics inside the
// caller's own transaction: a missing policy refuses (never treated
// as disabled) and rolls back with the caller; an explicitly
// disabled policy admits and charges nothing; an enabled policy of
// one admission charges once, replays converge, and the next
// admission for the same requester exceeds.
func TestRequestLimitTransaction(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-limit-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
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
	err = f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE household_request SET revision = revision + 1 WHERE id = ?`, created.ID); err != nil {
			return err
		}
		return ChargeLimit(ctx, tx, created.ID)
	})
	if !errors.Is(err, ErrLimitPolicyMissing) {
		t.Fatalf("charge without policy = %v, want ErrLimitPolicyMissing", err)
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

	chargeCount := func(requestID int64) int {
		var n int
		if err := f.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM limit_charge WHERE request_id = ?`, requestID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Explicitly disabled: admit, charge nothing.
	setPolicy(t, ctx, f, 0, 0)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := EvaluateLimit(ctx, tx, created.ID); err != nil {
			return err
		}
		return ChargeLimit(ctx, tx, created.ID)
	}); err != nil {
		t.Fatal(err)
	}
	if n := chargeCount(created.ID); n != 0 {
		t.Fatalf("disabled-policy charges = %d, want 0", n)
	}

	// Enabled with one admission: charge once; replay converges.
	setPolicy(t, ctx, f, 1, 1)
	for i := range 2 {
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			return ChargeLimit(ctx, tx, created.ID)
		}); err != nil {
			t.Fatalf("charge %d = %v", i, err)
		}
	}
	if n := chargeCount(created.ID); n != 1 {
		t.Fatalf("enabled-policy charges = %d, want 1", n)
	}

	// The same requester's next request exceeds the window maximum.
	other, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-limit-2", ScopeText: "movie",
		Selection: library.RequestSelection{MetadataID: "tmdb:604", Kind: "movie", Name: "The Other Matrix", SlotKey: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return EvaluateLimit(ctx, tx, other.ID)
	}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("evaluate over limit = %v, want ErrLimitExceeded", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return ChargeLimit(ctx, tx, other.ID)
	}); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("charge over limit = %v, want ErrLimitExceeded", err)
	}
	if n := chargeCount(other.ID); n != 0 {
		t.Fatalf("over-limit charges = %d, want 0", n)
	}
}

// TestHouseholdConfiguredAdmission proves the singleton policy is
// configured only through the service: an absent row reads as
// unknown (never as disabled), only a current Admin with the
// approve right may read or write it, a stale expected revision
// refuses, invalid shapes refuse, and later policy changes keep
// charges already recorded.
func TestHouseholdConfiguredAdmission(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()

	p, err := f.svc.GetRequestPolicy(ctx, f.admin)
	if err != nil {
		t.Fatal(err)
	}
	if p.Configured {
		t.Fatalf("absent policy read as configured: %+v", p)
	}
	if _, err := f.svc.GetRequestPolicy(ctx, f.alice); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("member policy read = %v, want forbidden", err)
	}
	for name, in := range map[string]ConfigurePolicyInput{
		"enabled without maximum": {Enabled: true, MaxAdmissions: 0, WindowSeconds: 3600},
		"zero window":             {Enabled: true, MaxAdmissions: 1, WindowSeconds: 0},
		"negative maximum":        {Enabled: false, MaxAdmissions: -1, WindowSeconds: 3600},
	} {
		if _, err := f.svc.ConfigurePolicy(ctx, f.admin, in); !errors.Is(err, ErrPolicyInvalid) {
			t.Fatalf("%s = %v, want ErrPolicyInvalid", name, err)
		}
	}
	if _, err := f.svc.ConfigurePolicy(ctx, f.alice, ConfigurePolicyInput{Enabled: false, WindowSeconds: 3600}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("member configure = %v, want forbidden", err)
	}

	p, err = f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{Enabled: false, WindowSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Configured || p.Enabled || p.Revision != 1 {
		t.Fatalf("disabled policy = %+v, want configured disabled revision 1", p)
	}
	if _, err := f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{ExpectedRevision: 0, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600}); !errors.Is(err, ErrPolicyConflict) {
		t.Fatalf("stale configure = %v, want ErrPolicyConflict", err)
	}
	p, err = f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{ExpectedRevision: 1, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600})
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enabled || p.MaxAdmissions != 1 || p.WindowSeconds != 3600 || p.Revision != 2 {
		t.Fatalf("enabled policy = %+v", p)
	}

	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-configured-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeLimit(ctx, tx, created.ID) }); err != nil {
		t.Fatal(err)
	}
	p, err = f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{ExpectedRevision: 2, Enabled: false, WindowSeconds: 7200})
	if err != nil {
		t.Fatal(err)
	}
	if p.Revision != 3 || p.Enabled {
		t.Fatalf("reconfigured policy = %+v", p)
	}
	var charges int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM limit_charge WHERE request_id = ?`, created.ID).Scan(&charges)
	}); err != nil {
		t.Fatal(err)
	}
	if charges != 1 {
		t.Fatalf("charges after later policy change = %d, want 1 (preserved)", charges)
	}
}
