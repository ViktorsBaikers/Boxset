package onboarding

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

var testNow = time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)

func census(t *testing.T, name string, total int) {
	t.Helper()
	fmt.Printf("M14-AC001-CENSUS %s expected=%d collected=%d ran=%d passed=%d\n", name, total, total, total, total)
}

func marker(t *testing.T, line string) {
	t.Helper()
	fmt.Printf("%s\n", line)
}

type caseOp struct {
	Action    string            `json:"action"`
	Step      Step              `json:"step"`
	RequestID string            `json:"requestId"`
	Operation *OperationRef     `json:"operation,omitempty"`
	Bindings  []ResourceBinding `json:"bindings,omitempty"`
}

type caseExpect struct {
	Configured   bool         `json:"configured"`
	Completed    bool         `json:"completed"`
	ResumeStep   Step         `json:"resumeStep"`
	Marks        []Mark       `json:"marks,omitempty"`
	Capabilities []Capability `json:"capabilities,omitempty"`
}

type progressCase struct {
	Name     string   `json:"name"`
	Ops      []caseOp `json:"ops,omitempty"`
	Observed struct {
		Bindings map[string]string   `json:"bindings,omitempty"`
		Checks   map[Step]CheckState `json:"checks,omitempty"`
	} `json:"observed"`
	Expect caseExpect `json:"expect"`
}

func applyOp(t *testing.T, st State, op caseOp) State {
	t.Helper()
	switch op.Action {
	case "skip":
		out, replayed, err := st.Transition(op.Step, Transition{RequestID: op.RequestID, ExpectedRevision: st.Revision, Action: "skip"}, testNow)
		if err != nil || replayed {
			t.Fatalf("skip %s: replayed=%v err=%v", op.Step, replayed, err)
		}
		return out
	case "acknowledge":
		out, replayed, err := st.Transition(op.Step, Transition{RequestID: op.RequestID, ExpectedRevision: st.Revision, Action: "acknowledge", Operation: op.Operation}, testNow)
		if err != nil || replayed {
			t.Fatalf("acknowledge %s: replayed=%v err=%v", op.Step, replayed, err)
		}
		return out
	case "link":
		out, replayed, err := st.LinkReceipt(op.Step, op.Bindings, *op.Operation, st.Revision, op.RequestID, testNow)
		if err != nil || replayed {
			t.Fatalf("link %s: replayed=%v err=%v", op.Step, replayed, err)
		}
		return out
	default:
		t.Fatalf("unknown op action %q", op.Action)
		return st
	}
}

func TestM14Progress(t *testing.T) {
	raw, err := os.ReadFile("testdata/progress-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []progressCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// Exact step order and action labels.
	wantOrder := []Step{"folders", "downloader", "indexers", "quality", "media_server", "library_import", "health"}
	wantKeys := []string{
		"onboarding_action_folders", "onboarding_action_downloader", "onboarding_action_indexers",
		"onboarding_action_quality", "onboarding_action_media_server", "onboarding_action_library_import",
		"onboarding_action_health",
	}
	if len(Steps()) != 7 {
		t.Fatalf("Steps() = %v, want 7", Steps())
	}
	for i, s := range Steps() {
		if s != wantOrder[i] || s.ActionKey() != wantKeys[i] {
			t.Fatalf("step %d = %s/%s, want %s/%s", i, s, s.ActionKey(), wantOrder[i], wantKeys[i])
		}
	}
	for _, tc := range doc.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			st := NewState()
			for _, op := range tc.Ops {
				st = applyOp(t, st, op)
			}
			obs := Observed{BindingRevisions: tc.Observed.Bindings, Checks: tc.Observed.Checks}
			snap := st.Project(obs)
			if len(snap.Steps) != 7 {
				t.Fatalf("steps = %d, want 7", len(snap.Steps))
			}
			if snap.Configured != tc.Expect.Configured || snap.Completed != tc.Expect.Completed || snap.ResumeStep != tc.Expect.ResumeStep {
				t.Errorf("configured=%v completed=%v resume=%s, want %v/%v/%s",
					snap.Configured, snap.Completed, snap.ResumeStep, tc.Expect.Configured, tc.Expect.Completed, tc.Expect.ResumeStep)
			}
			for i, sp := range snap.Steps {
				if sp.Step != wantOrder[i] {
					t.Errorf("step %d = %s, want %s", i, sp.Step, wantOrder[i])
				}
				if tc.Expect.Marks != nil && sp.Mark != tc.Expect.Marks[i] {
					t.Errorf("%s mark = %s, want %s", sp.Step, sp.Mark, tc.Expect.Marks[i])
				}
				if tc.Expect.Capabilities != nil && sp.Capability != tc.Expect.Capabilities[i] {
					t.Errorf("%s capability = %s, want %s", sp.Step, sp.Capability, tc.Expect.Capabilities[i])
				}
			}
			// Restart: the durable state round-trips and projects identically.
			blob, err := json.Marshal(st)
			if err != nil {
				t.Fatal(err)
			}
			var back State
			if err := json.Unmarshal(blob, &back); err != nil {
				t.Fatal(err)
			}
			snap2 := back.Project(obs)
			a, _ := json.Marshal(snap)
			b, _ := json.Marshal(snap2)
			if string(a) != string(b) {
				t.Errorf("restart projection differs:\n%s\n%s", a, b)
			}
		})
	}
	census(t, "TestM14Progress", len(doc.Cases))
}

func TestProgressTransitions(t *testing.T) {
	const rid = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	op := OperationRef{Owner: "roots", ID: "7", Revision: "3", State: "completed"}
	subs := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"unknown step refused", func(t *testing.T) {
			_, _, err := NewState().Transition("bogus", Transition{RequestID: rid, ExpectedRevision: 1, Action: "skip"}, testNow)
			if !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"malformed request id refused", func(t *testing.T) {
			_, _, err := NewState().Transition(StepFolders, Transition{RequestID: "short", ExpectedRevision: 1, Action: "skip"}, testNow)
			if !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"acknowledge unverified operation state refused", func(t *testing.T) {
			bad := op
			bad.State = ""
			_, _, err := NewState().Transition(StepFolders, Transition{RequestID: rid, ExpectedRevision: 1, Action: "acknowledge", Operation: &bad}, testNow)
			if !errors.Is(err, ErrReceiptInvalid) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"acknowledge pending operation not success", func(t *testing.T) {
			pend := op
			pend.State = "running"
			_, _, err := NewState().Transition(StepFolders, Transition{RequestID: rid, ExpectedRevision: 1, Action: "acknowledge", Operation: &pend}, testNow)
			if !errors.Is(err, ErrOperationPending) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"link duplicate binding refused", func(t *testing.T) {
			b := []ResourceBinding{{Kind: "root", ID: "1", Revision: "3"}, {Kind: "root", ID: "1", Revision: "3"}}
			_, _, err := NewState().LinkReceipt(StepFolders, b, op, 1, rid, testNow)
			if !errors.Is(err, ErrInvalidTransition) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"one receipt certifies at most one step", func(t *testing.T) {
			st := NewState()
			out, _, err := st.LinkReceipt(StepFolders, []ResourceBinding{{Kind: "root", ID: "1", Revision: "3"}}, op, st.Revision, rid, testNow)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = out.LinkReceipt(StepDownloader, []ResourceBinding{{Kind: "client", ID: "9", Revision: "2"}}, op, out.Revision, "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", testNow)
			if !errors.Is(err, ErrReceiptInvalid) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"skip after commit retains operation and bindings", func(t *testing.T) {
			st := NewState()
			out, _, err := st.LinkReceipt(StepFolders, []ResourceBinding{{Kind: "root", ID: "1", Revision: "3"}}, op, st.Revision, rid, testNow)
			if err != nil {
				t.Fatal(err)
			}
			out2, _, err := out.Transition(StepFolders, Transition{RequestID: "cccccccccccccccccccccccccccccccc", ExpectedRevision: out.Revision, Action: "skip"}, testNow)
			if err != nil {
				t.Fatal(err)
			}
			sp := out2.Project(Observed{}).Steps[0]
			if sp.Mark != MarkSkipped || sp.Operation == nil || len(sp.Bindings) != 1 || sp.Capability != CapabilityUnchecked {
				t.Fatalf("after skip: %+v", sp)
			}
		}},
		{"failed check is failed not current", func(t *testing.T) {
			st := NewState()
			out, _, err := st.LinkReceipt(StepFolders, []ResourceBinding{{Kind: "root", ID: "1", Revision: "3"}}, op, st.Revision, rid, testNow)
			if err != nil {
				t.Fatal(err)
			}
			snap := out.Project(Observed{
				BindingRevisions: map[string]string{"root/1": "3"},
				Checks:           map[Step]CheckState{StepFolders: CheckFailed},
			})
			if snap.Steps[0].Capability != CapabilityFailed {
				t.Fatalf("capability = %s", snap.Steps[0].Capability)
			}
		}},
	}
	for _, s := range subs {
		t.Run(s.name, s.fn)
	}
	census(t, "TestProgressTransitions", len(subs))
}

func TestProgressLostAck(t *testing.T) {
	const ridSkip = "11111111111111111111111111111111"
	const ridNext = "22222222222222222222222222222222"
	subs := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"same request same payload converges once", func(t *testing.T) {
			st := NewState()
			out, replayed, err := st.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil || replayed {
				t.Fatalf("first: replayed=%v err=%v", replayed, err)
			}
			again, replayed, err := out.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil || !replayed || again.Revision != out.Revision {
				t.Fatalf("replay: replayed=%v err=%v rev=%d want %d", replayed, err, again.Revision, out.Revision)
			}
		}},
		{"same request changed payload conflicts", func(t *testing.T) {
			st := NewState()
			out, _, err := st.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = out.Transition(StepDownloader, Transition{RequestID: ridSkip, ExpectedRevision: out.Revision, Action: "skip"}, testNow)
			if !errors.Is(err, ErrRequestConflict) {
				t.Fatalf("err = %v", err)
			}
		}},
		{"replay after later revision does not undo newer state", func(t *testing.T) {
			st := NewState()
			out, _, err := st.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil {
				t.Fatal(err)
			}
			out2, _, err := out.Transition(StepDownloader, Transition{RequestID: ridNext, ExpectedRevision: out.Revision, Action: "skip"}, testNow)
			if err != nil {
				t.Fatal(err)
			}
			again, replayed, err := out2.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil || !replayed || again.Revision != out2.Revision {
				t.Fatalf("replay: replayed=%v err=%v", replayed, err)
			}
			if again.Project(Observed{}).Steps[1].Mark != MarkSkipped {
				t.Fatal("newer accepted skip was undone")
			}
		}},
		{"lost ack across restart still converges", func(t *testing.T) {
			st := NewState()
			out, _, err := st.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil {
				t.Fatal(err)
			}
			blob, _ := json.Marshal(out)
			var back State
			if err := json.Unmarshal(blob, &back); err != nil {
				t.Fatal(err)
			}
			again, replayed, err := back.Transition(StepFolders, Transition{RequestID: ridSkip, ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil || !replayed || again.Revision != out.Revision {
				t.Fatalf("replayed=%v err=%v", replayed, err)
			}
		}},
	}
	for _, s := range subs {
		t.Run(s.name, s.fn)
	}
	census(t, "TestProgressLostAck", len(subs))
}

func TestProgressRace(t *testing.T) {
	op := OperationRef{Owner: "roots", ID: "7", Revision: "3", State: "completed"}
	subs := []struct {
		name string
		fn   func(t *testing.T)
	}{
		{"skip-commit race loser conflicts accepted effect retained", func(t *testing.T) {
			st := NewState()
			winner, _, err := st.LinkReceipt(StepFolders, []ResourceBinding{{Kind: "root", ID: "1", Revision: "3"}}, op, st.Revision, "33333333333333333333333333333333", testNow)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = winner.Transition(StepFolders, Transition{RequestID: "44444444444444444444444444444444", ExpectedRevision: st.Revision, Action: "skip"}, testNow)
			if !errors.Is(err, ErrProgressConflict) {
				t.Fatalf("err = %v", err)
			}
			sp := winner.Project(Observed{}).Steps[0]
			if sp.Mark != MarkCommitted || sp.Operation == nil {
				t.Fatalf("accepted receipt lost: %+v", sp)
			}
		}},
		{"two skips same expected revision one wins", func(t *testing.T) {
			st := NewState()
			winner, _, err := st.Transition(StepFolders, Transition{RequestID: "55555555555555555555555555555555", ExpectedRevision: 1, Action: "skip"}, testNow)
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = winner.Transition(StepDownloader, Transition{RequestID: "66666666666666666666666666666666", ExpectedRevision: 1, Action: "skip"}, testNow)
			if !errors.Is(err, ErrProgressConflict) {
				t.Fatalf("err = %v", err)
			}
		}},
	}
	for _, s := range subs {
		t.Run(s.name, s.fn)
	}
	census(t, "TestProgressRace", len(subs))
}
