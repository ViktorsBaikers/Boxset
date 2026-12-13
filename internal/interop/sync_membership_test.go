package interop

import (
	"encoding/json"
	"os"
	"testing"
)

type membershipFixture struct {
	Baseline []MemberRow   `json:"baseline"`
	Local    []MemberLocal `json:"local"`
	Remote   []MemberRow   `json:"remote"`
}

func loadMembershipFixture(t *testing.T) membershipFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_membership.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx membershipFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func findDiff(t *testing.T, diffs []MembershipFieldDiff, source, field string) MembershipFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == source && d.FieldID == field {
			return d
		}
	}
	t.Fatalf("diff %s/%s missing in %+v", source, field, diffs)
	return MembershipFieldDiff{}
}

func TestPlanMembershipFourModes(t *testing.T) {
	fx := loadMembershipFixture(t)

	// Off: no action anywhere.
	diffs, err := PlanMembership("off", fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diffs {
		if d.Change != "unchanged" && d.Action != "skip_mode" {
			t.Fatalf("off planned %s for %+v", d.Action, d)
		}
	}

	// Pull: remote-only monitored change on mapped local slot pulls;
	// retired echo (source 3) cannot reacquire by pull.
	diffs, _ = PlanMembership("pull", fx.Baseline, fx.Local, fx.Remote)
	if d := findDiff(t, diffs, "1", FieldMonitored); d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("pull monitored = %+v", d)
	}
	if d := findDiff(t, diffs, "3", FieldMembership); d.Action != "blocked_retired_echo" {
		t.Fatalf("retired echo = %+v, want blocked_retired_echo", d)
	}

	// Push: source 2 is remote-owned and changed locally; automatic push
	// must be zero/blocked.
	diffs, _ = PlanMembership("push", fx.Baseline, fx.Local, fx.Remote)
	if d := findDiff(t, diffs, "2", FieldMonitored); d.Change != "local_only" || d.Action != "blocked_remote_owned" {
		t.Fatalf("remote-owned push = %+v, want blocked_remote_owned", d)
	}
	if d := findDiff(t, diffs, "1", FieldMonitored); d.Action != "skip_mode" {
		t.Fatalf("push mode pulled remote change: %+v", d)
	}

	// Two-way: pull for 1, blocked auto-push for 2.
	diffs, _ = PlanMembership("two_way", fx.Baseline, fx.Local, fx.Remote)
	if d := findDiff(t, diffs, "1", FieldMonitored); d.Action != "pull" {
		t.Fatalf("two_way 1 = %+v", d)
	}
	if d := findDiff(t, diffs, "2", FieldMonitored); d.Action != "blocked_remote_owned" {
		t.Fatalf("two_way 2 = %+v", d)
	}

	// Explicit mode required: empty mode refuses.
	if _, err := PlanMembership("", fx.Baseline, fx.Local, fx.Remote); err == nil {
		t.Fatal("empty mode admitted")
	}
}

func TestPlanMembershipConflictAndSoftDelete(t *testing.T) {
	baseline := []MemberRow{{SourceID: "1", Present: true, Monitored: false}}
	local := []MemberLocal{{SourceID: "1", Mapped: true, SlotID: 5, Owner: "local", Present: true, Monitored: false}}
	// Both sides move monitored to true is convergence (unchanged); make
	// local true while remote removes membership.
	remote := []MemberRow{}
	_ = local
	diffs, err := PlanMembership("two_way", baseline, []MemberLocal{{SourceID: "1", Mapped: true, SlotID: 5, Owner: "local", Present: true, Monitored: true}}, remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findDiff(t, diffs, "1", FieldMembership); d.Action != "needs_confirm_soft_delete" {
		t.Fatalf("membership removal = %+v, want needs_confirm_soft_delete", d)
	}
	if d := findDiff(t, diffs, "1", FieldMonitored); d.Change != "both_changed" || d.Action != "conflict" {
		t.Fatalf("monitored both-changed = %+v, want conflict", d)
	}
	// Unmapped pull blocks.
	diffs, _ = PlanMembership("pull", baseline, []MemberLocal{{SourceID: "1", Mapped: false, Owner: "local", Present: true, Monitored: false}}, []MemberRow{{SourceID: "1", Present: true, Monitored: true}})
	if d := findDiff(t, diffs, "1", FieldMonitored); d.Action != "blocked_unmapped" {
		t.Fatalf("unmapped pull = %+v, want blocked_unmapped", d)
	}
}
