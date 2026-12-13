package requests

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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

func userIDByName(t *testing.T, ctx context.Context, f fixture, name string) int64 {
	t.Helper()
	var id int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM "user" WHERE username = ?`, name).Scan(&id)
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func dimChargeCount(t *testing.T, ctx context.Context, f fixture, requestID int64) int {
	t.Helper()
	var n int
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM policy_dimension_charge WHERE request_id = ?`, requestID).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func configureWithRules(t *testing.T, ctx context.Context, f fixture, revision int64, rules []DimensionRule) LimitPolicy {
	t.Helper()
	p, err := f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{
		ExpectedRevision: revision, Enabled: true, MaxAdmissions: 100, WindowSeconds: 3600, Rules: rules,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestHouseholdDimensionAdmission proves per-dimension auto
// admission on the real store: missing policy refuses unknown,
// disabled singleton refuses auto (manual only), an enabled user
// rule charges only its member once and limits the next admission,
// non-members are unrestricted on that dimension, an enabled rule
// with an empty member set is unrestricted for its dimension, a
// disabled rule limits nothing, over-256 members refuse, and later
// policy changes preserve recorded dimension charges.
func TestHouseholdDimensionAdmission(t *testing.T) {
	ctx := t.Context()

	// Missing vs disabled singleton for auto admission.
	f := newFixture(t)
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-dim-0", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateAutoAdmission(ctx, tx, created.ID) }); !errors.Is(err, ErrLimitPolicyMissing) {
		t.Fatalf("auto evaluate without policy = %v, want ErrLimitPolicyMissing", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, created.ID) }); !errors.Is(err, ErrLimitPolicyMissing) {
		t.Fatalf("auto charge without policy = %v, want ErrLimitPolicyMissing", err)
	}
	if _, err := f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{Enabled: false, WindowSeconds: 3600}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateAutoAdmission(ctx, tx, created.ID) }); !errors.Is(err, ErrAutoAdmissionDisabled) {
		t.Fatalf("auto evaluate disabled = %v, want ErrAutoAdmissionDisabled", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateLimit(ctx, tx, created.ID) }); err != nil {
		t.Fatalf("manual evaluate disabled singleton = %v, want nil (manual only)", err)
	}

	// Enabled user rule, member scoped.
	f = newFixture(t)
	aliceID := userIDByName(t, ctx, f, "alice")
	p := configureWithRules(t, ctx, f, 0, []DimensionRule{{
		Dimension: PolicyDimensionUser, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600,
		Members: []string{fmt.Sprint(aliceID)},
	}})
	if len(p.Rules) != 1 || p.Rules[0].Members[0] != fmt.Sprint(aliceID) {
		t.Fatalf("configured rules = %+v", p.Rules)
	}
	first, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-dim-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, first.ID) }); err != nil {
			t.Fatalf("auto charge member = %v", err)
		}
	}
	if n := dimChargeCount(t, ctx, f, first.ID); n != 1 {
		t.Fatalf("member dimension charges = %d, want exactly 1 across replay", n)
	}
	second, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-dim-2", ScopeText: "movie",
		Selection: library.RequestSelection{MetadataID: "tmdb:605", Kind: "movie", Name: "Dim Two", SlotKey: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateAutoAdmission(ctx, tx, second.ID) }); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("auto evaluate over user dimension = %v, want ErrLimitExceeded", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, second.ID) }); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("auto charge over user dimension = %v, want ErrLimitExceeded", err)
	}
	if n := dimChargeCount(t, ctx, f, second.ID); n != 0 {
		t.Fatalf("over-dimension charges = %d, want 0", n)
	}
	// Non-member bob is unrestricted on the user dimension.
	bobReq, err := f.svc.Create(ctx, f.bob, CreateInput{
		RequestID: "bob-dim-1", ScopeText: "movie",
		Selection: library.RequestSelection{MetadataID: "tmdb:606", Kind: "movie", Name: "Dim Bob", SlotKey: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, bobReq.ID) }); err != nil {
		t.Fatalf("auto charge non-member = %v", err)
	}
	if n := dimChargeCount(t, ctx, f, bobReq.ID); n != 0 {
		t.Fatalf("non-member dimension charges = %d, want 0", n)
	}
	// Later policy change preserves the recorded dimension charge.
	configureWithRules(t, ctx, f, p.Revision, nil)
	if n := dimChargeCount(t, ctx, f, first.ID); n != 1 {
		t.Fatalf("dimension charges after later policy = %d, want 1 preserved", n)
	}

	// Enabled empty-member quality rule and disabled user rule:
	// both unrestricted on their dimension.
	f = newFixture(t)
	aliceID = userIDByName(t, ctx, f, "alice")
	configureWithRules(t, ctx, f, 0, []DimensionRule{
		{Dimension: PolicyDimensionQuality, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600},
		{Dimension: PolicyDimensionUser, Enabled: false, MaxAdmissions: 0, WindowSeconds: 3600, Members: []string{fmt.Sprint(aliceID)}},
	})
	for i, meta := range []string{"tmdb:607", "tmdb:608"} {
		req, err := f.svc.Create(ctx, f.alice, CreateInput{
			RequestID: fmt.Sprintf("alice-dim-empty-%d", i), ScopeText: "movie",
			Selection: library.RequestSelection{MetadataID: meta, Kind: "movie", Name: "Dim Empty", SlotKey: "default"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, req.ID) }); err != nil {
			t.Fatalf("auto charge unrestricted dimension %d = %v", i, err)
		}
		if n := dimChargeCount(t, ctx, f, req.ID); n != 0 {
			t.Fatalf("unrestricted dimension charges = %d, want 0", n)
		}
	}

	// Library dimension: only titles in the listed library count.
	f = newFixture(t)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile) VALUES (901, 'dimlib', 1, 'en', 'en', 'any')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	configureWithRules(t, ctx, f, 0, []DimensionRule{{
		Dimension: PolicyDimensionLibrary, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600, Members: []string{"901"},
	}})
	linkLibrary := func(titleID int64) {
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO library_title (library_id, title_id) VALUES (901, ?)`, titleID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	libFirst, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-dim-lib-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	linkLibrary(libFirst.TitleID)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, libFirst.ID) }); err != nil {
		t.Fatal(err)
	}
	if n := dimChargeCount(t, ctx, f, libFirst.ID); n != 1 {
		t.Fatalf("library dimension charges = %d, want 1", n)
	}
	libSecond, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-dim-lib-2", ScopeText: "movie",
		Selection: library.RequestSelection{MetadataID: "tmdb:609", Kind: "movie", Name: "Dim Lib Two", SlotKey: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	linkLibrary(libSecond.TitleID)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateAutoAdmission(ctx, tx, libSecond.ID) }); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("auto evaluate over library dimension = %v, want ErrLimitExceeded", err)
	}

	// Malformed rules refuse before any write.
	f = newFixture(t)
	many := make([]string, MaxPolicyMembers+1)
	for i := range many {
		many[i] = fmt.Sprint(i + 1)
	}
	if _, err := f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{
		Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600,
		Rules: []DimensionRule{{Dimension: PolicyDimensionUser, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600, Members: many}},
	}); !errors.Is(err, ErrPolicyInvalid) {
		t.Fatalf("257 members = %v, want ErrPolicyInvalid", err)
	}
	if _, err := f.svc.ConfigurePolicy(ctx, f.admin, ConfigurePolicyInput{
		Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600,
		Rules: []DimensionRule{{Dimension: "bogus", Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600}},
	}); !errors.Is(err, ErrPolicyInvalid) {
		t.Fatalf("bogus dimension = %v, want ErrPolicyInvalid", err)
	}
	pol, err := f.svc.GetRequestPolicy(ctx, f.admin)
	if err != nil {
		t.Fatal(err)
	}
	if pol.Configured {
		t.Fatalf("invalid configure wrote a policy: %+v", pol)
	}
}

// TestHouseholdApprovalLimits proves the cancellation side of the
// SAME limit provider: a missing policy refuses (unknown is never a
// guessed refund), a disabled policy refunds nothing because it
// charged nothing, an enabled charge refunds exactly once and frees
// the window for the next admission, overlapping cancels cannot
// refund twice, dimension charges refund with the singleton charge,
// another request's charge is untouched, and an enclosing rollback
// reopens the exact charge.
func TestHouseholdApprovalLimits(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-approvallimit-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	chargeCountLocal := func(ff fixture, requestID int64) int {
		var n int
		if err := ff.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM limit_charge WHERE request_id = ?`, requestID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// Unknown policy: refuse, never refund by guess.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, created.ID) }); !errors.Is(err, ErrLimitPolicyMissing) {
		t.Fatalf("cancel without policy = %v, want ErrLimitPolicyMissing", err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, 999999) }); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("cancel unknown request = %v, want ErrRequestNotFound", err)
	}
	// Explicitly disabled: known policy, nothing charged, refund no-ops.
	setPolicy(t, ctx, f, 0, 0)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, created.ID) }); err != nil {
		t.Fatalf("cancel under disabled policy = %v, want nil", err)
	}
	if n := chargeCountLocal(f, created.ID); n != 0 {
		t.Fatalf("disabled-policy charges = %d, want 0", n)
	}
	// Enabled maximum one: charge, refund once, window frees.
	setPolicy(t, ctx, f, 1, 1)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeLimit(ctx, tx, created.ID) }); err != nil {
		t.Fatal(err)
	}
	other, err := f.svc.Create(ctx, f.alice, CreateInput{
		RequestID: "alice-approvallimit-2", ScopeText: "movie",
		Selection: library.RequestSelection{MetadataID: "tmdb:606", Kind: "movie", Name: "Limit Two", SlotKey: "default"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateLimit(ctx, tx, other.ID) }); !errors.Is(err, ErrLimitExceeded) {
		t.Fatalf("evaluate over limit = %v, want ErrLimitExceeded", err)
	}
	// Enclosing rollback reopens the exact charge.
	boom := fmt.Errorf("boom")
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := CancelLimit(ctx, tx, created.ID); err != nil {
			return err
		}
		return boom
	}); !errors.Is(err, boom) {
		t.Fatalf("rolled-back cancel = %v, want boom", err)
	}
	if n := chargeCountLocal(f, created.ID); n != 1 {
		t.Fatalf("charges after rolled-back cancel = %d, want 1", n)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, created.ID) }); err != nil {
		t.Fatal(err)
	}
	if n := chargeCountLocal(f, created.ID); n != 0 {
		t.Fatalf("charges after refund = %d, want 0", n)
	}
	// Overlapping cancel cannot refund twice; cancelling the
	// uncharged other request touches nothing.
	for range 2 {
		if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, created.ID) }); err != nil {
			t.Fatalf("repeat cancel = %v, want nil", err)
		}
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, other.ID) }); err != nil {
		t.Fatalf("cancel uncharged = %v, want nil", err)
	}
	if n := chargeCountLocal(f, created.ID) + chargeCountLocal(f, other.ID); n != 0 {
		t.Fatalf("total charges after refunds = %d, want 0", n)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return EvaluateLimit(ctx, tx, other.ID) }); err != nil {
		t.Fatalf("evaluate after refund frees window = %v, want nil", err)
	}
	// Dimension charges refund with the singleton charge, once.
	f = newFixture(t)
	aliceID := userIDByName(t, ctx, f, "alice")
	configureWithRules(t, ctx, f, 0, []DimensionRule{{
		Dimension: PolicyDimensionUser, Enabled: true, MaxAdmissions: 1, WindowSeconds: 3600,
		Members: []string{fmt.Sprint(aliceID)},
	}})
	dimReq, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-approvallimit-3", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error { return ChargeAutoAdmission(ctx, tx, dimReq.ID) }); err != nil {
		t.Fatal(err)
	}
	if n := dimChargeCount(t, ctx, f, dimReq.ID); n != 1 {
		t.Fatalf("dimension charges before cancel = %d, want 1", n)
	}
	for range 2 {
		if err := f.db.Write(ctx, func(tx *sql.Tx) error { return CancelLimit(ctx, tx, dimReq.ID) }); err != nil {
			t.Fatal(err)
		}
	}
	if n := dimChargeCount(t, ctx, f, dimReq.ID); n != 0 {
		t.Fatalf("dimension charges after cancel = %d, want 0", n)
	}
	if n := chargeCountLocal(f, dimReq.ID); n != 0 {
		t.Fatalf("singleton charges after cancel = %d, want 0", n)
	}
}
