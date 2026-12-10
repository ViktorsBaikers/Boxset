package movieproof

import (
	"strings"
	"testing"
)

func TestMovieProofFixtureAcceptanceInternal(t *testing.T) {
	j := FixtureJourney()
	if err := Acceptance(j); err != nil {
		t.Fatal(err)
	}
	// Production acceptance of origin is separate: fixture mode never passes
	// the retained-reader origin predicate.
	id, _, _, term, err := FixtureSet()
	if err != nil {
		t.Fatal(err)
	}
	ident, err := DecodeIdentity(id)
	if err != nil || ident.Mode != ModeFixture {
		t.Fatalf("identity mode=%q err=%v", ident.Mode, err)
	}
	terminal, err := DecodeTerminal(term)
	if err != nil || terminal.Mode != ModeFixture {
		t.Fatalf("terminal mode=%q err=%v", terminal.Mode, err)
	}
	if err := SuccessTerminal(terminal); err != nil {
		t.Fatalf("fixture terminal shape must validate internally: %v", err)
	}
}

func TestMovieProofJourneyMutants(t *testing.T) {
	base := FixtureJourney()
	cases := map[string]func(*Journey){
		"remove component":   func(j *Journey) { j.Components = j.Components[:8] },
		"wrong domain":       func(j *Journey) { j.Components[0].ClockDomain = ProofDomain },
		"wrong phase":        func(j *Journey) { j.Components[1].EnclosingPhase = ImportPhase },
		"overlap component":  func(j *Journey) { j.Components[1].StartNS-- },
		"gap omitted":        func(j *Journey) { j.Gaps = j.Gaps[:8] },
		"active sum":         func(j *Journey) { j.Phases[2].ElapsedNS++ },
		"total perfect only": func(j *Journey) { j.Components[3].Assistance = "" },
		"missing receipt":    func(j *Journey) { j.Components[4].ReceiptID = "" },
		"bridge over 5s": func(j *Journey) {
			j.Bridge.TImportingNS = j.Bridge.TCompleteNS + MaxBridgeNS + 1
			j.Bridge.BridgeNS = MaxBridgeNS + 1
		},
		"bridge clock reset": func(j *Journey) { j.Bridge.TCompleteNS = j.Bridge.TImportingNS },
		"child cross domain": func(j *Journey) { j.ChildStages[0].ClockDomain = HostDomain },
		"failed component":   func(j *Journey) { j.Components[5].Outcome = "failed" },
		"loop receipt name":  func(j *Journey) { j.LoopReceipts[0] = "receipt.loop" },
		"phase order":        func(j *Journey) { j.Phases[0].Phase, j.Phases[1].Phase = j.Phases[1].Phase, j.Phases[0].Phase },
		"phase adjacency":    func(j *Journey) { j.Phases[1].StartNS++ },
		"phase end over max": func(j *Journey) {
			j.Phases[4].EndNS = MaxTotalNS + 1
			j.Phases[4].ElapsedNS = j.Phases[4].EndNS - j.Phases[4].StartNS
		},
		"total arithmetic":  func(j *Journey) { j.TotalNS++ },
		"gap boundary":      func(j *Journey) { j.Gaps[0].StartNS++ },
		"gap8 end":          func(j *Journey) { j.Gaps[8].EndNS++ },
		"compensated start": func(j *Journey) { j.Components[0].StartNS++; j.Components[0].ElapsedNS-- },
		"import composite":  func(j *Journey) { j.Components[8].StartNS++ },
		"child order": func(j *Journey) {
			j.ChildStages[0].Stage, j.ChildStages[1].Stage = j.ChildStages[1].Stage, j.ChildStages[0].Stage
		},
		"failed child":          func(j *Journey) { j.ChildStages[1].Outcome = "failed" },
		"bridge payload size":   func(j *Journey) { j.Bridge.PayloadSize = 0 },
		"bridge payload digest": func(j *Journey) { j.Bridge.PayloadSHA256 = "zz" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			j := FixtureJourney()
			_ = base
			mutate(&j)
			if err := Acceptance(j); err == nil {
				t.Fatalf("mutant %s accepted", name)
			}
		})
	}
}

func TestMovieProofStrictDecode(t *testing.T) {
	raw, err := Encode(FixtureJourney())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeJourney(raw); err != nil {
		t.Fatal(err)
	}
	dup := strings.Replace(string(raw), `"schema"`, `"schema":"x","schema"`, 1)
	if _, err := DecodeJourney([]byte(dup)); err == nil {
		t.Fatal("duplicate key accepted")
	}
	unknown := strings.Replace(string(raw), `"total_ns":525`, `"total_ns":525,"bogus":1`, 1)
	if _, err := DecodeJourney([]byte(unknown)); err == nil {
		t.Fatal("unknown field accepted")
	}
	if _, err := DecodeJourney(append(raw, '{', '}', '\n')); err == nil {
		t.Fatal("trailing accepted")
	}
}

func TestMovieProofStrictDecodeNested(t *testing.T) {
	raw, err := Encode(FixtureJourney())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeJourney(append(raw, ' ', '\t', '\n')); err != nil {
		t.Fatalf("whitespace trailing rejected: %v", err)
	}
	if _, err := DecodeJourney(append(raw, []byte("xyz")...)); err == nil {
		t.Fatal("trailing garbage accepted")
	}
	dup := strings.Replace(string(raw), `"phase":"prerequisite_acquisition"`, `"phase":"prerequisite_acquisition","phase":"x"`, 1)
	if _, err := DecodeJourney([]byte(dup)); err == nil {
		t.Fatal("nested duplicate key accepted")
	}
	unk := strings.Replace(string(raw), `"phase":"prerequisite_acquisition"`, `"phase":"prerequisite_acquisition","bogus":1`, 1)
	if _, err := DecodeJourney([]byte(unk)); err == nil {
		t.Fatal("nested unknown field accepted")
	}
	dupB := strings.Replace(string(raw), `"clock_domain":"proof_child","t_complete_ns"`, `"clock_domain":"proof_child","clock_domain":"x","t_complete_ns"`, 1)
	if dupB == string(raw) {
		t.Fatal("bridge dup fixture string missing")
	}
	if _, err := DecodeJourney([]byte(dupB)); err == nil {
		t.Fatal("bridge nested duplicate accepted")
	}
}

func TestMovieProofJournalMutants(t *testing.T) {
	enc := func(recs []JournalRecord) []byte {
		var b []byte
		for _, r := range recs {
			line, err := Encode(r)
			if err != nil {
				t.Fatal(err)
			}
			b = append(b, line...)
		}
		return b
	}
	good := []JournalRecord{
		{Seq: 1, BoundaryID: "movie.loop.add.effect", Reason: "observed", Effect: "write", PrimarySeq: 1},
		{Seq: 2, BoundaryID: "movie.loop.import.timing", Reason: "observed", Effect: "write", PrimarySeq: 1},
	}
	if _, err := DecodeJournal(enc(good)); err != nil {
		t.Fatalf("good journal rejected: %v", err)
	}
	cases := map[string][]JournalRecord{
		"seq gap":          {{Seq: 1, BoundaryID: "movie.loop.add.effect", PrimarySeq: 1}, {Seq: 3, BoundaryID: "movie.loop.import.timing", PrimarySeq: 1}},
		"seq duplicate":    {{Seq: 1, BoundaryID: "movie.loop.add.effect", PrimarySeq: 1}, {Seq: 1, BoundaryID: "movie.loop.import.timing", PrimarySeq: 1}},
		"boundary unknown": {{Seq: 1, BoundaryID: "movie.loop.bogus.nope", PrimarySeq: 1}},
	}
	for name, recs := range cases {
		if _, err := DecodeJournal(enc(recs)); err == nil {
			t.Fatalf("journal mutant %s accepted", name)
		}
	}
	var many []JournalRecord
	for i := 1; i <= MaxJournalRec+1; i++ {
		many = append(many, JournalRecord{Seq: int64(i), BoundaryID: "movie.loop.add.effect", PrimarySeq: 1})
	}
	if _, err := DecodeJournal(enc(many)); err == nil {
		t.Fatal("journal over cap accepted")
	}
}

func TestMovieProofEmitMapFinite(t *testing.T) {
	leaves := EmitLeaves()
	if len(leaves) < 80 {
		t.Fatalf("emit leaves = %d, want >=80", len(leaves))
	}
	seen := map[string]bool{}
	for _, l := range leaves {
		if seen[l.ID] {
			t.Fatalf("duplicate leaf %s", l.ID)
		}
		seen[l.ID] = true
		if l.ID != "movie."+l.Seam+"."+l.Checks {
			t.Fatalf("leaf id mismatch %s", l.ID)
		}
	}
	for _, id := range []string{"movie.grab.add.effect", "movie.grab.locate.effect", "movie.loop.rename.effect", "movie.loop.rename.assertion", "movie.client.absent.query"} {
		if _, ok := LookupEmit(id); !ok {
			t.Fatalf("missing leaf %s", id)
		}
	}
	// Collision mutants: a seam/check pair that is not a planned leaf fails.
	for _, id := range []string{"movie.grab.add.assertion", "movie.loop.rename.bogus", "movie.client.remove.query"} {
		if _, ok := LookupEmit(id); ok {
			t.Fatalf("unplanned leaf %s accepted", id)
		}
	}
	if MapDigest() == "" || len(MapDigest()) != 64 {
		t.Fatal("map digest")
	}
}

func TestMovieProofOriginMismatch(t *testing.T) {
	idB, _, _, termB, err := FixtureSet()
	if err != nil {
		t.Fatal(err)
	}
	term, err := DecodeTerminal(termB)
	if err != nil {
		t.Fatal(err)
	}
	term.Mode = ModeActual
	if err := term.Valid(); err == nil {
		t.Fatal("terminal mode relabel accepted")
	}
	ident, err := DecodeIdentity(idB)
	if err != nil {
		t.Fatal(err)
	}
	ident.Origin.Mode = ModeActual
	if err := ident.Valid(); err == nil {
		t.Fatal("identity relabel accepted")
	}
}
