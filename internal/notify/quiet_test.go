package notify_test

import (
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

func nonOpEvent(id, subject string) notify.Event {
	return notify.Event{
		Identity: id, EventKind: "health.restored",
		Destination: notify.Destination{ID: 9, Kind: "ntfy"},
		Scope:       notify.Scope{Recipient: "owner", Source: "health", Config: "cfg-1"},
		Subject:     subject, SubjectKnown: subject != "",
		SummaryCapable: true,
	}
}

// TestNotifyQuietWindow proves quiet behaviour: non-operation events are
// ready at commit outside quiet (no five-minute delay, no invented
// operation scope), ready work is retained during quiet, and release
// neither flushes nor resets an unfinished window.
func TestNotifyQuietWindow(t *testing.T) {
	en := notify.New()
	msgs, err := en.Add(nonOpEvent("h1", "disk"), at(12, 0))
	if err != nil || len(msgs) != 1 || msgs[0].Kind != notify.MessageEvent {
		t.Fatalf("non-operation outside quiet must be ready at commit: %+v err=%v", msgs, err)
	}
	if msgs[0].TitleKnown || msgs[0].Subject != "disk" {
		t.Fatalf("invented or lost subject: %+v", msgs[0])
	}
	en.SetQuiet(true, at(12, 1))
	if _, err := en.Add(nonOpEvent("h2", "disk"), at(12, 2)); err != nil {
		t.Fatal(err)
	}
	if msgs := en.FlushDue(at(12, 30)); len(msgs) != 0 {
		t.Fatalf("quiet flush emitted: %v", msgs)
	}
	// An operation window opened during quiet keeps its deadline across
	// release at 12:06 (before its 12:08 deadline).
	op := opEvent("q1", at(12, 3))
	op.Destination = notify.Destination{ID: 7, Kind: "webhook"}
	if _, err := en.Add(op, at(12, 3)); err != nil {
		t.Fatal(err)
	}
	msgs = en.SetQuiet(false, at(12, 6))
	for _, m := range msgs {
		if len(m.Identities) == 1 && m.Identities[0] == "q1" {
			t.Fatalf("release flushed an unfinished window: %+v", m)
		}
	}
	key, _ := notify.BatchKey(op)
	if deadline, ok := en.Pending(key); !ok || !deadline.Equal(at(12, 8)) {
		t.Fatalf("unfinished window after release = %v ok=%v, want stored 12:08", deadline, ok)
	}
	if msgs := en.FlushDue(at(12, 8)); len(msgs) != 1 || msgs[0].Identities[0] != "q1" {
		t.Fatalf("unfinished window at its deadline: %+v", msgs)
	}
}

// TestNotifyDigestMerge proves quiet release merges only compatible
// summary-capable groups: two ready operation batches of one group yield
// one digest, an incompatible scope never merges, a per-event wire stays
// per-event, and an unknown identity never merges as confirmed.
func TestNotifyDigestMerge(t *testing.T) {
	en := notify.New()
	en.SetQuiet(true, at(12, 0))
	a := opEvent("d1", at(12, 0))
	a.Completed, a.Remaining = 3, 7
	b := opEvent("d2", at(12, 6)) // later window, same digest group
	b.Completed, b.Remaining = 4, 3
	c := opEvent("d3", at(12, 0))
	c.Scope.Config = "cfg-2" // incompatible scope
	d := opEvent("d4", at(12, 0))
	d.TitleKnown = false // unknown identity
	d.PerEvent = true
	e := opEvent("d5", at(12, 0))
	e.PerEvent = true // required per-event wire, known title
	for _, ev := range []notify.Event{a, c, d, e} {
		if _, err := en.Add(ev, at(12, 0)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := en.Add(b, at(12, 6)); err != nil {
		t.Fatal(err)
	}
	if _, err := en.Add(nonOpEvent("n1", "disk"), at(12, 1)); err != nil {
		t.Fatal(err)
	}
	if _, err := en.Add(nonOpEvent("n2", "disk"), at(12, 2)); err != nil {
		t.Fatal(err)
	}
	msgs := en.SetQuiet(false, at(12, 20))
	var digests []notify.Message
	byIdentity := map[string]notify.Message{}
	for _, m := range msgs {
		if m.Kind == notify.MessageDigest {
			digests = append(digests, m)
		}
		for _, id := range m.Identities {
			byIdentity[id] = m
		}
	}
	// a+b merge into one digest; c (cfg-2) and n1+n2 (health) digest
	// separately: three digests total.
	if len(digests) != 3 {
		t.Fatalf("digests = %d, want 3: %+v", len(digests), msgs)
	}
	ab, ok := byIdentity["d1"]
	if !ok || len(ab.Identities) != 2 || ab.Completed != 7 || ab.Remaining != 10 {
		t.Fatalf("merged digest counts: %+v", ab)
	}
	if byIdentity["d2"].Kind != notify.MessageDigest || byIdentity["d2"].TitleID != ab.TitleID {
		t.Fatalf("d2 not in the merged digest: %+v", byIdentity["d2"])
	}
	if m := byIdentity["d3"]; m.Kind != notify.MessageDigest || len(m.Identities) != 1 {
		t.Fatalf("incompatible scope merged or lost: %+v", m)
	}
	if m := byIdentity["n1"]; m.Kind != notify.MessageDigest || len(m.Identities) != 2 {
		t.Fatalf("compatible non-operation digest: %+v", m)
	}
	if m := byIdentity["d4"]; m.Kind == notify.MessageDigest {
		t.Fatalf("unknown/per-event identity digested as confirmed: %+v", m)
	}
	if m := byIdentity["d5"]; m.Kind == notify.MessageDigest {
		t.Fatalf("per-event wire digested: %+v", m)
	}
	if len(msgs) != 5 {
		t.Fatalf("messages = %d, want 5 (3 digests + 2 per-event): %+v", len(msgs), msgs)
	}
}
