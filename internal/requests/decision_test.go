package requests

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

func decisionRowCount(t *testing.T, ctx context.Context, f fixture, requestID int64) (decisions, charges int) {
	t.Helper()
	err := f.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT count(*) FROM request_decision WHERE request_id = ?`, requestID).Scan(&decisions); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT count(*) FROM limit_charge WHERE request_id = ?`, requestID).Scan(&charges)
	})
	if err != nil {
		t.Fatal(err)
	}
	return decisions, charges
}

func setPolicy(t *testing.T, ctx context.Context, f fixture, enabled, maxAdmissions int64) {
	t.Helper()
	err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO request_policy (id, revision, enabled, max_admissions, window_seconds)
			VALUES (1, 1, ?, ?, 3600) ON CONFLICT(id) DO UPDATE SET enabled = excluded.enabled, max_admissions = excluded.max_admissions, revision = revision + 1`,
			enabled, maxAdmissions)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func decideInput(id, revision int64) DecideInput {
	return DecideInput{
		ID: id, ExpectedRevision: revision, Decision: DecisionApproved,
		ClientRequestID: "admin-decision-1",
	}
}

// TestHouseholdManualDecision proves a current Admin commits one
// immutable approval or denial (mandatory private reason on denial),
// a stale revision or second decision refuses, and members/viewers
// gain nothing. Approval under an explicitly disabled policy admits
// and charges nothing.
func TestHouseholdManualDecision(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-decide-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range map[string]DecideInput{
		"deny_no_note":      {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionDenied, ClientRequestID: "d1"},
		"deny_blank_note":   {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionDenied, Note: "   ", ClientRequestID: "d2"},
		"deny_long_note":    {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionDenied, Note: strings.Repeat("x", 501), ClientRequestID: "d3"},
		"deny_control_note": {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionDenied, Note: "no\x00pe", ClientRequestID: "d4"},
		"approve_long_note": {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionApproved, Note: strings.Repeat("x", 501), ClientRequestID: "d5"},
		"bad_decision":      {ID: created.ID, ExpectedRevision: created.Revision, Decision: "maybe", ClientRequestID: "d6"},
		"no_client_key":     {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionApproved},
		"long_client_key":   {ID: created.ID, ExpectedRevision: created.Revision, Decision: DecisionApproved, ClientRequestID: strings.Repeat("k", 129)},
		"zero_revision":     {ID: created.ID, Decision: DecisionApproved, ClientRequestID: "d7"},
	} {
		if _, err := f.svc.DecideRequest(ctx, f.admin, in); !errors.Is(err, ErrDecisionInvalid) {
			t.Fatalf("%s: %v, want ErrDecisionInvalid", name, err)
		}
	}
	for name, actor := range map[string]auth.Actor{"member": f.alice, "viewer": f.viewer} {
		if _, err := f.svc.DecideRequest(ctx, actor, decideInput(created.ID, created.Revision)); !errors.Is(err, auth.ErrForbidden) {
			t.Fatalf("%s decide = %v, want ErrForbidden", name, err)
		}
	}
	if _, err := f.svc.DecideRequest(ctx, f.admin, decideInput(created.ID, created.Revision+1)); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("stale decide = %v, want ErrDecisionConflict", err)
	}
	if _, err := f.svc.DecideRequest(ctx, f.admin, decideInput(999999, 1)); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("missing decide = %v, want ErrRequestNotFound", err)
	}
	// No policy row yet: approval refuses (unknown, not disabled).
	if _, err := f.svc.DecideRequest(ctx, f.admin, decideInput(created.ID, created.Revision)); !errors.Is(err, ErrLimitPolicyMissing) {
		t.Fatalf("approve without policy = %v, want ErrLimitPolicyMissing", err)
	}
	setPolicy(t, ctx, f, 0, 0)
	approved, err := f.svc.DecideRequest(ctx, f.admin, decideInput(created.ID, created.Revision))
	if err != nil {
		t.Fatal(err)
	}
	if approved.Status != StatusApproved || approved.Decision != DecisionApproved || approved.Revision != created.Revision+1 {
		t.Fatalf("approved = %+v", approved)
	}
	if decisions, charges := decisionRowCount(t, ctx, f, created.ID); decisions != 1 || charges != 0 {
		t.Fatalf("decisions/charges = %d/%d, want 1/0 under disabled policy", decisions, charges)
	}
	// A second, different decision on the decided request refuses.
	second := decideInput(created.ID, approved.Revision)
	second.ClientRequestID = "admin-decision-2"
	if _, err := f.svc.DecideRequest(ctx, f.admin, second); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("second decide = %v, want ErrDecisionConflict", err)
	}
	// The decided slot is free: the same selection can be requested
	// again and denied with its mandatory reason visible to Alice.
	again, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-decide-2", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	deny := decideInput(again.ID, again.Revision)
	deny.Decision, deny.Note, deny.ClientRequestID = DecisionDenied, "Not available yet", "admin-decision-3"
	denied, err := f.svc.DecideRequest(ctx, f.admin, deny)
	if err != nil {
		t.Fatal(err)
	}
	if denied.Status != StatusDenied || denied.DecisionNote != "Not available yet" {
		t.Fatalf("denied = %+v", denied)
	}
	readBack, err := f.svc.Get(ctx, f.alice, again.ID)
	if err != nil {
		t.Fatal(err)
	}
	if readBack.Decision != DecisionDenied || readBack.DecisionNote != "Not available yet" {
		t.Fatalf("requester read-back = %+v", readBack)
	}
	if decisions, charges := decisionRowCount(t, ctx, f, again.ID); decisions != 1 || charges != 0 {
		t.Fatalf("deny decisions/charges = %d/%d, want 1/0", decisions, charges)
	}
}

// TestHouseholdDecisionReplay proves a repeated or lost-response
// decision converges on the recorded outcome: same client key and
// payload returns the same decision with no second decision row or
// charge, while the same key with a changed payload conflicts.
func TestHouseholdDecisionReplay(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	setPolicy(t, ctx, f, 1, 10)
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-decide-replay", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	in := decideInput(created.ID, created.Revision)
	first, err := f.svc.DecideRequest(ctx, f.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.svc.DecideRequest(ctx, f.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	if replay.ID != first.ID || replay.Revision != first.Revision || replay.Decision != first.Decision {
		t.Fatalf("replay = %+v, want %+v", replay, first)
	}
	if decisions, charges := decisionRowCount(t, ctx, f, created.ID); decisions != 1 || charges != 1 {
		t.Fatalf("decisions/charges after replay = %d/%d, want 1/1", decisions, charges)
	}
	changed := in
	changed.Note = "different note"
	if _, err := f.svc.DecideRequest(ctx, f.admin, changed); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("changed-payload replay = %v, want ErrDecisionConflict", err)
	}
	if decisions, charges := decisionRowCount(t, ctx, f, created.ID); decisions != 1 || charges != 1 {
		t.Fatalf("decisions/charges after conflict = %d/%d, want 1/1", decisions, charges)
	}
}
