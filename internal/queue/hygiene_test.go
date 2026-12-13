package queue

import (
	"database/sql"
	"errors"
	"testing"
)

func hygienePolicy() HygienePolicy {
	return HygienePolicy{
		StalledSeconds: 100, SlowBytesPerSecond: 1000, SlowSeconds: 50,
		MetadataSeconds: 200, Strikes: 2, Action: "notice",
	}
}

func stalledEvidence(seq uint64, at int64) HygieneEvidence {
	return HygieneEvidence{
		ItemRecordID: 1, Condition: HygieneStalled, SessionGeneration: "sess-1",
		Sequence: seq, ObservationID: int64(seq) + 10, ObservationRevision: 1, ObservedAt: at,
	}
}

func TestHygiene(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	insertItem(t, f)
	ev := func(seq uint64, at int64) HygieneEvidence { return stalledEvidence(seq, at) }

	run := func(e HygieneEvidence) (HygieneState, error) {
		var state HygieneState
		err := f.db.Write(ctx, func(tx *sql.Tx) error {
			var err error
			state, err = RecordHygiene(ctx, tx, e)
			return err
		})
		return state, err
	}

	// No configured policy: thresholds are never invented defaults.
	if _, err := run(ev(1, 1000)); !errors.Is(err, ErrHygieneUnconfigured) {
		t.Fatalf("unconfigured err = %v", err)
	}

	var saved HygienePolicy
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		saved, err = SaveHygienePolicy(ctx, tx, hygienePolicy(), 900)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if saved.Revision != 1 || saved.ProvenanceDigest != HygieneProvenanceDigest(saved) {
		t.Fatalf("saved = %+v", saved)
	}
	// Stale CAS revision is refused, never a silent overwrite.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := SaveHygienePolicy(ctx, tx, HygienePolicy{
			Revision: 99, StalledSeconds: 100, SlowBytesPerSecond: 1000, SlowSeconds: 50,
			MetadataSeconds: 200, Strikes: 2, Action: "notice",
		}, 950)
		return err
	}); !errors.Is(err, ErrHygieneConflict) {
		t.Fatalf("stale save err = %v", err)
	}

	state, err := run(ev(1, 1000))
	if err != nil {
		t.Fatal(err)
	}
	if state.State != HygieneWatching || state.Strikes != 0 {
		t.Fatalf("first evidence = %+v", state)
	}
	state, err = run(ev(2, 1050))
	if err != nil || state.State != HygieneWatching || state.Strikes != 0 {
		t.Fatalf("below threshold = %+v err=%v", state, err)
	}
	state, err = run(ev(3, 1100))
	if err != nil || state.Strikes != 1 || state.State != HygieneNotice {
		t.Fatalf("threshold crossing = %+v err=%v", state, err)
	}
	revisionAtCrossing := state.Revision
	state, err = run(ev(4, 1300))
	if err != nil || state.Strikes != 1 {
		t.Fatalf("same episode must not restrike = %+v err=%v", state, err)
	}
	// Stale sequence in the same session returns the retained row unchanged.
	stale, err := run(ev(3, 1105))
	if err != nil {
		t.Fatal(err)
	}
	if stale.Strikes != 1 || stale.Sequence != 4 {
		t.Fatalf("stale evidence overwrote row = %+v", stale)
	}
	// Deliberate waits strike zero and write nothing, whatever the token:
	// pausing is the owner's choice, not a release failure.
	before := countRows(t, f, `SELECT COUNT(*) FROM client_hygiene_state`)
	deliberate := ev(9, 1400)
	deliberate.Deliberate = true
	deliberate.Condition = ""
	deliberate.Reason = "paused"
	state, err = run(deliberate)
	if err != nil || !state.Deliberate || state.Strikes != 0 {
		t.Fatalf("deliberate = %+v err=%v", state, err)
	}
	if after := countRows(t, f, `SELECT COUNT(*) FROM client_hygiene_state`); after != before {
		t.Fatalf("deliberate wait wrote a hygiene row: %d -> %d", before, after)
	}
	// An arbitrary reason cannot claim deliberate immunity.
	bogus := ev(10, 1410)
	bogus.Deliberate = true
	bogus.Reason = "stalledDL"
	if _, err := run(bogus); !errors.Is(err, ErrHygieneInvalid) {
		t.Fatalf("bogus deliberate err = %v", err)
	}
	// Resolution closes the episode without refunding the retained strike;
	// a second crossing reaches the configured strike count.
	resolved := ev(5, 1500)
	resolved.Resolved = true
	state, err = run(resolved)
	if err != nil || state.State != HygieneResolved || state.Strikes != 1 {
		t.Fatalf("resolved = %+v err=%v", state, err)
	}
	if _, err := run(ev(6, 1550)); err != nil {
		t.Fatal(err)
	}
	state, err = run(ev(7, 1650))
	if err != nil || state.Strikes != 2 || state.State != HygieneActionPending {
		t.Fatalf("second crossing = %+v err=%v", state, err)
	}
	if state.HandlingOperationID != nil {
		t.Fatalf("hygiene parked a handling operation = %+v", state)
	}
	_ = revisionAtCrossing

	// Slow evidence without its observed rate proves nothing.
	slow := HygieneEvidence{
		ItemRecordID: 1, Condition: HygieneSlow, SessionGeneration: "sess-1",
		Sequence: 20, ObservationID: 30, ObservationRevision: 1, ObservedAt: 1700,
	}
	if _, err := run(slow); !errors.Is(err, ErrHygieneInvalid) {
		t.Fatalf("slow without rate err = %v", err)
	}
	rate := int64(5000)
	slow.RateBytesPerSecond = &rate
	slow.Sequence = 21
	state, err = run(slow)
	if err != nil || state.Strikes != 0 {
		t.Fatalf("fast enough must not strike = %+v err=%v", state, err)
	}
	if n := countRows(t, f, `SELECT COUNT(*) FROM client_hygiene_state WHERE condition = 'slow'`); n != 0 {
		t.Fatalf("fast transfer opened a slow episode: %d rows", n)
	}
	// A new session generation restarts the window but keeps strikes.
	nextSession := ev(1, 2000)
	nextSession.SessionGeneration = "sess-2"
	nextSession.ObservationID = 90
	state, err = run(nextSession)
	if err != nil || state.Strikes != 2 || state.Sequence != 1 {
		t.Fatalf("new session = %+v err=%v", state, err)
	}
}

// TestHygienePolicyValidation pins the no-defaults bounds: an unconfigured
// or out-of-bounds policy is refused, never clamped into a guessed limit.
func TestHygienePolicyValidation(t *testing.T) {
	p := hygienePolicy()
	if err := ValidateHygienePolicy(p); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*HygienePolicy){
		"zero stall":     func(p *HygienePolicy) { p.StalledSeconds = 0 },
		"zero strikes":   func(p *HygienePolicy) { p.Strikes = 0 },
		"eleven strikes": func(p *HygienePolicy) { p.Strikes = 11 },
		"bad action":     func(p *HygienePolicy) { p.Action = "explode" },
		"negative rate":  func(p *HygienePolicy) { p.SlowBytesPerSecond = -1 },
	} {
		bad := p
		mutate(&bad)
		if err := ValidateHygienePolicy(bad); !errors.Is(err, ErrHygieneInvalid) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	if DeliberateWait("stalledDL") || DeliberateWait("error") {
		t.Fatal("genuine failure tokens claimed deliberate immunity")
	}
	for _, token := range []string{"pausedUP", "checking", "moving", "metadata_fetch", "seeding"} {
		if !DeliberateWait(token) {
			t.Fatalf("%q should be a deliberate wait", token)
		}
	}
}
