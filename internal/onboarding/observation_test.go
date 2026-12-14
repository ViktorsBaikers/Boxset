package onboarding

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"testing"
)

var (
	observationActual = flag.String("m14-observation-actual", "", "test-only actual observation mode: p26 or p27")
	observationRoot   = flag.String("m14-observation-root", "", "test-only actual observation root")
)

type observationCase struct {
	Name    string `json:"name"`
	TotalNS uint64 `json:"totalNS"`
	Origin  string `json:"origin"`
	Want    string `json:"want"`
}

// TestObservationActualRecords is the offline ONE proof plus the
// fail-closed actual gate. An ordinary run judges only the bounded
// deterministic fixture cases: the ceiling boundaries pass solely for
// actual-unassisted totals, and fixture, scripted, assisted or
// unlabelled records are refused as actual evidence at any total. An
// explicit actual run (-m14-observation-actual=p26|p27 with
// -m14-observation-root=/m14-observation-input) never falls back to
// fixtures: until the original runner/input checkpoint is admitted
// the gate refuses and this test fails, leaving P26/P27 unproven.
func TestObservationActualRecords(t *testing.T) {
	if *observationActual != "" || *observationRoot != "" {
		if *observationActual == "" || *observationRoot == "" {
			t.Fatalf("actual observation needs both mode and root, got mode=%q root=%q", *observationActual, *observationRoot)
		}
		if err := RequireActualInput(*observationActual, *observationRoot); err != nil {
			t.Fatalf("actual observation blocked (fail-closed, P26/P27 unproven): %v", err)
		}
		t.Fatal("actual observation admitted without the runner/input checkpoint")
	}

	raw, err := os.ReadFile("testdata/observation-cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []observationCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) == 0 {
		t.Fatal("no observation cases")
	}
	for _, c := range cases {
		err := CheckObservation(c.TotalNS, c.Origin)
		switch c.Want {
		case "pass":
			if err != nil {
				t.Errorf("%s: got %v, want pass", c.Name, err)
			}
		case "ceiling":
			if !errors.Is(err, ErrObservationCeiling) {
				t.Errorf("%s: got %v, want ceiling refusal", c.Name, err)
			}
		case "not_actual":
			if !errors.Is(err, ErrObservationNotActual) {
				t.Errorf("%s: got %v, want not-actual refusal", c.Name, err)
			}
		default:
			t.Errorf("%s: unknown want %q", c.Name, c.Want)
		}
	}

	// The actual gate fails closed on every in-process invocation:
	// wrong mode, wrong root, and the correct pair while the input
	// checkpoint is unadmitted all refuse.
	for _, gate := range [][2]string{
		{"p26", ObservationActualRoot},
		{"p27", ObservationActualRoot},
		{"bogus", ObservationActualRoot},
		{"p26", "/tmp/elsewhere"},
		{"", ""},
	} {
		if err := RequireActualInput(gate[0], gate[1]); !errors.Is(err, ErrObservationBlocked) {
			t.Errorf("RequireActualInput(%q,%q) = %v, want blocked", gate[0], gate[1], err)
		}
	}
	if ObservationCeilingNS != 900_000_000_000 {
		t.Fatalf("ceiling = %d, want 900000000000", ObservationCeilingNS)
	}
}
