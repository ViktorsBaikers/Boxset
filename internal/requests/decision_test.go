package requests

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
)

// decisionCounts snapshots the durable rows a decision must never
// duplicate or fabricate on the current schema.
func decisionCounts(t *testing.T, ctx context.Context, f fixture, requestID int64) (revision int64, status, reason string, links, intents, ops int) {
	t.Helper()
	err := f.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT revision, status, reason_code FROM household_request WHERE id = ?`, requestID).Scan(&revision, &status, &reason); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT count(*) FROM request_need_link WHERE request_id = ?`, requestID).Scan(&links); err != nil {
			return err
		}
		if err := tx.QueryRow(`SELECT count(*) FROM delivery_intent WHERE request_id = ?`, requestID).Scan(&intents); err != nil {
			return err
		}
		return tx.QueryRow(`SELECT count(*) FROM household_operation WHERE resource_id = ? AND resource_namespace = 'household_request'`, requestID).Scan(&ops)
	})
	if err != nil {
		t.Fatal(err)
	}
	return revision, status, reason, links, intents, ops
}

func decideInput(id, revision int64) DecideInput {
	return DecideInput{
		ID: id, ExpectedRevision: revision, Decision: DecisionApproved,
		ClientRequestID: "admin-decision-1",
	}
}

// TestHouseholdManualDecision proves the reachable half of 008 on the
// reduced 00043 schema: a current Admin's approve/deny input is fully
// validated and rechecked inside the writer transaction, a stale
// revision refuses, and members/viewers gain nothing — while the
// commit itself refuses without writing, because the schema stores
// no terminal status, decider, private-note column or decision
// operation code. Approval/denial semantics stay blocked until a
// forward migration adds that durable record; nothing here encodes
// a decision into reason_code or scope_text.
func TestHouseholdManualDecision(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-decide-1", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	rev0, status0, reason0, links0, intents0, ops0 := decisionCounts(t, ctx, f, created.ID)

	// Denial reason is mandatory, plain text, at most 500 bytes.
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

	// Member and Viewer cannot approve: the approve right is
	// rechecked against current authority, not the caller's claim.
	for name, actor := range map[string]auth.Actor{"member": f.alice, "viewer": f.viewer} {
		if _, err := f.svc.DecideRequest(ctx, actor, decideInput(created.ID, created.Revision)); !errors.Is(err, auth.ErrForbidden) {
			t.Fatalf("%s decide = %v, want ErrForbidden", name, err)
		}
	}

	// Stale revision refuses before any decision is considered.
	if _, err := f.svc.DecideRequest(ctx, f.admin, decideInput(created.ID, created.Revision+1)); !errors.Is(err, ErrDecisionConflict) {
		t.Fatalf("stale decide = %v, want ErrDecisionConflict", err)
	}
	// Unknown request stays opaque to everyone.
	if _, err := f.svc.DecideRequest(ctx, f.admin, decideInput(999999, 1)); !errors.Is(err, ErrRequestNotFound) {
		t.Fatalf("missing decide = %v, want ErrRequestNotFound", err)
	}

	// Valid approve and deny both refuse to commit on this schema,
	// and write nothing: no flipped status, no encoded reason, no
	// second intent, link or operation.
	if _, err := f.svc.DecideRequest(ctx, f.admin, decideInput(created.ID, created.Revision)); !errors.Is(err, ErrDecisionUnavailable) {
		t.Fatalf("approve = %v, want ErrDecisionUnavailable", err)
	}
	deny := decideInput(created.ID, created.Revision)
	deny.Decision, deny.Note, deny.ClientRequestID = DecisionDenied, "Not available yet", "admin-decision-2"
	if _, err := f.svc.DecideRequest(ctx, f.admin, deny); !errors.Is(err, ErrDecisionUnavailable) {
		t.Fatalf("deny = %v, want ErrDecisionUnavailable", err)
	}
	rev, status, reason, links, intents, ops := decisionCounts(t, ctx, f, created.ID)
	if rev != rev0 || status != status0 || reason != reason0 || links != links0 || intents != intents0 || ops != ops0 {
		t.Fatalf("row changed across refused decisions: rev %d->%d status %q->%q reason %q->%q links/intents/ops %d/%d/%d -> %d/%d/%d",
			rev0, rev, status0, status, reason0, reason, links0, intents0, ops0, links, intents, ops)
	}
}

// TestHouseholdDecisionReplay proves a repeated or lost-response
// decision converges on the current schema: the identical call
// returns the identical refusal and creates no second charge,
// event, intent or need.
func TestHouseholdDecisionReplay(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	created, err := f.svc.Create(ctx, f.alice, CreateInput{RequestID: "alice-decide-replay", Selection: selection(), ScopeText: "movie"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, links0, intents0, ops0 := decisionCounts(t, ctx, f, created.ID)
	in := decideInput(created.ID, created.Revision)
	for i := range 2 {
		if _, err := f.svc.DecideRequest(ctx, f.admin, in); !errors.Is(err, ErrDecisionUnavailable) {
			t.Fatalf("call %d = %v, want ErrDecisionUnavailable", i, err)
		}
	}
	_, _, _, links, intents, ops := decisionCounts(t, ctx, f, created.ID)
	if links != links0 || intents != intents0 || ops != ops0 {
		t.Fatalf("counts changed across replay: links/intents/ops %d/%d/%d -> %d/%d/%d", links0, intents0, ops0, links, intents, ops)
	}
}
