package notify_test

import (
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

// TestNotifyRestartWindow proves an unfinished deadline survives a
// restart byte-for-byte: snapshot at 12:02, restore, and the window
// still flushes at the stored 12:05, not five minutes after restore.
func TestNotifyRestartWindow(t *testing.T) {
	en := notify.New()
	ev := opEvent("r1", at(12, 0))
	if _, err := en.Add(ev, at(12, 0)); err != nil {
		t.Fatal(err)
	}
	data, err := notify.MarshalSnapshot(en.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	snap, err := notify.UnmarshalSnapshot(data)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := notify.Restore(snap)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := notify.BatchKey(ev)
	if deadline, ok := restored.Pending(key); !ok || !deadline.Equal(at(12, 5)) {
		t.Fatalf("restored deadline = %v ok=%v, want stored 12:05", deadline, ok)
	}
	if msgs := restored.FlushDue(at(12, 4).Add(59 * time.Second)); len(msgs) != 0 {
		t.Fatalf("restored window flushed early: %v", msgs)
	}
	msgs := restored.FlushDue(at(12, 5))
	if len(msgs) != 1 || msgs[0].Kind != notify.MessagePartial || len(msgs[0].Identities) != 1 {
		t.Fatalf("restored flush at stored deadline: %+v", msgs)
	}
	// Accepted identity survives too: a replay after restore is ignored.
	if msgs, _ := restored.Add(opEvent("r1", at(12, 6)), at(12, 6)); len(msgs) != 0 {
		t.Fatalf("post-restart replay emitted: %v", msgs)
	}
	if _, ok := restored.Pending(key); ok {
		t.Fatal("post-restart replay reopened the window")
	}
	// A corrupt snapshot refuses rather than inventing deadlines.
	if _, err := notify.UnmarshalSnapshot([]byte("{")); err == nil {
		t.Fatal("corrupt snapshot accepted")
	}
	bad := notify.Snapshot{Batches: []notify.BatchSnapshot{{Key: "k"}}}
	if _, err := notify.Restore(bad); err == nil {
		t.Fatal("empty stored batch accepted")
	}
}
