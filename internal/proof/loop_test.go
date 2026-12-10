package proof

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
)

// TestMovieBridgeContract: the completed-client clock starts before the
// real-byte bridge; the full delay (t_importing - t_complete) is reported and
// a >5s delay fails the healthy loop control. One observation is not a p95.
func TestMovieBridgeContract(t *testing.T) {
	payload := []byte("boxset synthetic movie payload")
	sum := sha256.Sum256(payload)
	j := movieproof.FixtureJourney()
	j.Bridge.PayloadSHA256 = hex.EncodeToString(sum[:])
	j.Bridge.PayloadSize = int64(len(payload))
	j.Bridge.TCompleteNS = 10_000_000_000
	j.Bridge.TImportingNS = j.Bridge.TCompleteNS + 2_000_000_000
	j.Bridge.BridgeNS = j.Bridge.TImportingNS - j.Bridge.TCompleteNS
	if err := movieproof.Acceptance(j); err != nil {
		t.Fatal(err)
	}
	// Planted >5s bridge delay fails healthy timing (no clock reset).
	j.Bridge.TImportingNS += movieproof.MaxBridgeNS
	j.Bridge.BridgeNS = j.Bridge.TImportingNS - j.Bridge.TCompleteNS
	if j.Bridge.BridgeNS <= movieproof.MaxBridgeNS {
		t.Fatal("planted delay not over bound")
	}
	if err := movieproof.Acceptance(j); err == nil {
		t.Fatal(">5s bridge accepted")
	}
	// Cross-domain subtraction is not a bridge: child-domain stamps only.
	j2 := movieproof.FixtureJourney()
	j2.Bridge.ClockDomain = movieproof.HostDomain
	if err := movieproof.Acceptance(j2); err == nil {
		t.Fatal("host-domain bridge accepted in proof_child receipt")
	}
}

// TestMovieProofControl is the fixed control-frame predicate the supervisor
// and child share: challenge + sequence + fixed receipt kind, nothing else.
// Wrong challenge or replayed sequence refuses; it grants no product action.
func TestMovieProofControl(t *testing.T) {
	chal := movieproof.FixtureChal
	f1 := ControlFrame{Challenge: chal, Seq: 1, Kind: "checkpoint-ack"}
	f2 := ControlFrame{Challenge: chal, Seq: 1, Kind: "checkpoint-ack"}
	if err := f1.Validate(chal, 0); err != nil {
		t.Fatal(err)
	}
	if err := f2.Validate(chal, 1); err == nil {
		t.Fatal("replayed sequence accepted")
	}
	bad := ControlFrame{Challenge: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", Seq: 2, Kind: "checkpoint-ack"}
	if err := bad.Validate(chal, 1); err == nil {
		t.Fatal("wrong challenge accepted")
	}
	badKind := ControlFrame{Challenge: chal, Seq: 2, Kind: "arbitrary-command"}
	if err := badKind.Validate(chal, 1); err == nil {
		t.Fatal("arbitrary command kind accepted")
	}
}

// ControlFrame is the test-only mirror of the fixed control vocabulary
// (readiness/checkpoint-ack/payload-receipt/final-ack). Production control
// transport lives with the MP-RUN supervisor, root-gated after this wave.
type ControlFrame struct {
	Challenge string
	Seq       int64
	Kind      string
}

func (f ControlFrame) Validate(challenge string, lastSeq int64) error {
	if f.Challenge != challenge || f.Seq <= lastSeq {
		return movieproof.ErrInvalid
	}
	switch f.Kind {
	case "readiness", "checkpoint-ack", "payload-receipt", "final-ack":
		return nil
	default:
		return movieproof.ErrInvalid
	}
}

// TestLoop produces the actual-shaped loop receipts through the sole codec:
// every required receipt present, bridge-inclusive import timing, distinct
// child stage seams. Fixture-shaped inputs here prove mechanics only; the
// MP-RUN actual loop remains root-gated and is not claimed by this test.
func TestLoop(t *testing.T) {
	j := movieproof.FixtureJourney()
	if err := movieproof.Acceptance(j); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range j.LoopReceipts {
		seen[r] = true
	}
	for _, r := range movieproof.RequiredLoopReceipts {
		if !seen[r] {
			t.Fatalf("missing loop receipt %s", r)
		}
	}
	// Import stage elapsed is inside the child domain and distinct from the
	// host import composite; no cross-domain arithmetic is performed here.
	if j.Bridge.BridgeNS != j.Bridge.TImportingNS-j.Bridge.TCompleteNS {
		t.Fatal("bridge arithmetic")
	}
	if j.Components[8].ElapsedNS != j.Phases[3].ElapsedNS+j.Phases[4].ElapsedNS {
		t.Fatal("host import composite")
	}
}
