package notify_test

import (
	"encoding/json"
	"os"
	"testing"
	"time"
	_ "time/tzdata"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

func at(hour, min int) time.Time {
	return time.Date(2026, 11, 8, hour, min, 0, 0, time.UTC)
}

func opEvent(id string, when time.Time) notify.Event {
	return notify.Event{
		Identity: id, EventKind: "import.progress",
		Destination: notify.Destination{ID: 7, Kind: "webhook"},
		Scope:       notify.Scope{Recipient: "owner", Source: "files", Config: "cfg-1", Representation: "plain"},
		Operation:   true, OperationID: "op-1",
		TitleKnown: true, TitleID: 42,
		SummaryCapable: true,
		Selected:       10, Completed: 4, Skipped: 1, Remaining: 5,
	}
}

// TestNotifyBatchDeadline proves the worked-example cadence: first event
// 12:00, partial 12:05, progress 12:06+12:07 joins a fresh fixed window,
// follow-up 12:11, settlement 12:20 — and no later event slides a
// deadline, no empty follow-up fires, and a replay never double-counts.
func TestNotifyBatchDeadline(t *testing.T) {
	en := notify.New()
	first := opEvent("e1", at(12, 0))
	if msgs, err := en.Add(first, at(12, 0)); err != nil || len(msgs) != 0 {
		t.Fatalf("first add: msgs=%v err=%v", msgs, err)
	}
	if msgs, _ := en.Add(opEvent("e2", at(12, 3)), at(12, 3)); len(msgs) != 0 {
		t.Fatalf("later event must not flush early: %v", msgs)
	}
	key, err := notify.BatchKey(first)
	if err != nil {
		t.Fatal(err)
	}
	if deadline, ok := en.Pending(key); !ok || !deadline.Equal(at(12, 5)) {
		t.Fatalf("deadline slid or missing: %v %v", deadline, ok)
	}
	if msgs := en.FlushDue(at(12, 4)); len(msgs) != 0 {
		t.Fatalf("flush before deadline: %v", msgs)
	}
	msgs := en.FlushDue(at(12, 5))
	if len(msgs) != 1 || msgs[0].Kind != notify.MessagePartial {
		t.Fatalf("partial at 12:05: %+v", msgs)
	}
	if len(msgs[0].Identities) != 2 || msgs[0].Selected != 20 || msgs[0].Completed != 8 {
		t.Fatalf("partial counts: %+v", msgs[0])
	}
	// No new progress: no empty follow-up at the would-be next window.
	if msgs := en.FlushDue(at(12, 11)); len(msgs) != 0 {
		t.Fatalf("empty follow-up emitted: %v", msgs)
	}
	// Progress at 12:06 and 12:07 starts one fresh fixed window to 12:11.
	for _, id := range []string{"e3", "e4"} {
		when := at(12, 6)
		if id == "e4" {
			when = at(12, 7)
		}
		if _, err := en.Add(opEvent(id, when), when); err != nil {
			t.Fatal(err)
		}
	}
	if deadline, _ := en.Pending(key); !deadline.Equal(at(12, 11)) {
		t.Fatalf("follow-up deadline = %v, want 12:11", deadline)
	}
	msgs = en.FlushDue(at(12, 11))
	if len(msgs) != 1 || msgs[0].Kind != notify.MessageFollowUp || len(msgs[0].Identities) != 2 {
		t.Fatalf("follow-up at 12:11: %+v", msgs)
	}
	// Settlement flushes immediately, ahead of any window.
	settle := opEvent("e5", at(12, 20))
	settle.Settlement = true
	settle.Remaining = 0
	msgs, err = en.Add(settle, at(12, 20))
	if err != nil || len(msgs) != 1 || msgs[0].Kind != notify.MessageSettlement || msgs[0].Remaining != 0 {
		t.Fatalf("settlement: %+v err=%v", msgs, err)
	}
	// Replay of an accepted identity changes nothing.
	if msgs, _ := en.Add(opEvent("e3", at(12, 21)), at(12, 21)); len(msgs) != 0 {
		t.Fatalf("replay emitted: %v", msgs)
	}
	if _, ok := en.Pending(key); ok {
		t.Fatal("replay reopened a window")
	}
	// The nine declared kinds each route to their own group.
	data, err := os.ReadFile("testdata/groups.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Kinds []string `json:"kinds"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Kinds) != 9 {
		t.Fatalf("fixture kinds = %d, want 9", len(fixture.Kinds))
	}
	keys := map[string]bool{}
	for _, kind := range fixture.Kinds {
		if !notify.ValidKind(kind) {
			t.Fatalf("engine refuses declared kind %q", kind)
		}
		ev := opEvent("kind-"+kind, at(12, 0))
		ev.Destination.Kind = kind
		k, err := notify.BatchKey(ev)
		if err != nil {
			t.Fatal(err)
		}
		if keys[k] {
			t.Fatalf("kind %q shares a group key", kind)
		}
		keys[k] = true
	}
	bad := opEvent("bad", at(12, 0))
	bad.Destination.Kind = "carrier-pigeon"
	if _, err := en.Add(bad, at(12, 0)); err == nil {
		t.Fatal("unknown destination kind accepted")
	}
	// DST: five elapsed minutes across the spring-forward gap, never six
	// wall minutes and never a recomputed local deadline.
	loc, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 8, 1, 59, 0, 0, loc) // EST, minutes before the gap
	dst := notify.New()
	dv := opEvent("dst1", start)
	if _, err := dst.Add(dv, start); err != nil {
		t.Fatal(err)
	}
	dkey, _ := notify.BatchKey(dv)
	deadline, _ := dst.Pending(dkey)
	if deadline.Sub(start) != 5*time.Minute {
		t.Fatalf("DST elapsed = %v, want 5m0s (deadline %v)", deadline.Sub(start), deadline)
	}
}
