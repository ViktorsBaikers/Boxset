package main

import "testing"

func validRecord() Record {
	return Record{PairSeconds: 0.5, BlankMillis: 120, IdleSeconds: 12, MemoryBytes: 1 << 26, CPUCoreSeconds: 0.25, ProgressUnits: 4}
}

func TestArtworkBenchRoundTrip(t *testing.T) {
	data, err := Encode([]Record{validRecord()})
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != validRecord() {
		t.Fatalf("round trip = %+v", got)
	}
}

// Every AC-008 revisit bound refuses instead of passing.
func TestArtworkBenchBoundRefusals(t *testing.T) {
	cases := map[string]func(*Record){
		"pair over 1s":     func(r *Record) { r.PairSeconds = 1.5 },
		"blank over 300ms": func(r *Record) { r.BlankMillis = 400 },
		"idle over 30s":    func(r *Record) { r.IdleSeconds = 31 },
		"memory zero":      func(r *Record) { r.MemoryBytes = 0 },
		"no progress":      func(r *Record) { r.ProgressUnits = 0 },
		"negative cpu":     func(r *Record) { r.CPUCoreSeconds = -1 },
		"negative pair":    func(r *Record) { r.PairSeconds = -0.1 },
	}
	for name, mutate := range cases {
		rec := validRecord()
		mutate(&rec)
		if err := Validate([]Record{rec}); err == nil {
			t.Fatalf("%s: Validate passed, want refusal", name)
		}
	}
	if err := Validate(nil); err == nil {
		t.Fatal("empty records passed, want refusal")
	}
	if _, err := Decode([]byte(`[{"pairSeconds":2}]`)); err == nil {
		t.Fatal("over-bound decode passed, want refusal")
	}
	if _, err := Decode([]byte(`not json`)); err == nil {
		t.Fatal("malformed decode passed, want refusal")
	}
}
