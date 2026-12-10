//go:build integration

package proof

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
)

// TestMovieProofChildControl is the CONTROL-ONLY fixture child executed by
// the wave-2a supervisor inside the disposable runner container. It reads
// newline-JSON ControlFrames on stdin and writes ack frames on stdout;
// stderr is unused. Kinds: readiness, checkpoint, payload (receipt
// validation against the bridged inbox file), final (ack + exit 0). Wrong
// challenge or replayed sequence exits nonzero with no ack for that frame.
// Bounded: at most 64 frames, each line at most 4 KiB. No network, no
// product API. Environment: BOXSET_PROOF_CHALLENGE only (plus
// BOXSET_PROOF_HOLD=1, which makes it block forever as runner PID1).
// Skipped in ordinary runs (no challenge), so the compiled test binary is
// inert until the supervisor drives it.
func TestMovieProofChildControl(t *testing.T) {
	if os.Getenv("BOXSET_PROOF_HOLD") == "1" {
		for { // runner PID1 hold: supervisor SIGTERMs the container
			time.Sleep(time.Hour)
		}
	}
	chal := os.Getenv("BOXSET_PROOF_CHALLENGE")
	if chal == "" {
		t.Skip("no BOXSET_PROOF_CHALLENGE: fixture child entry only")
	}
	if err := runChildControl(os.Stdin, os.Stdout, chal, childInboxPath); err != nil {
		os.Exit(3)
	}
}

const (
	childInboxPath  = "/tmp/inbox/movie.mp4"
	childMaxFrames  = 64
	childMaxLine    = 4096
	childMaxPayload = movieproof.MaxPayloadBytes
)

var errChildFrame = errors.New("proof child: frame refused")

// runChildControl is the frame loop, factored for in-process tests.
func runChildControl(rd io.Reader, wr io.Writer, challenge, inbox string) error {
	sc := bufio.NewScanner(rd)
	sc.Buffer(make([]byte, 0, childMaxLine), childMaxLine)
	enc := json.NewEncoder(wr)
	var lastSeq int64
	for frames := 0; ; frames++ {
		if frames >= childMaxFrames {
			return errChildFrame
		}
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				return errChildFrame
			}
			return errChildFrame // EOF before final: no ack, nonzero
		}
		line := sc.Bytes()
		if len(line) == 0 || len(line) > childMaxLine {
			return errChildFrame
		}
		var f ControlFrame
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return errChildFrame
		}
		ackKind := ControlAckKind(f.Kind)
		if ackKind == "" || f.Validate(challenge, lastSeq) != nil {
			return errChildFrame
		}
		if f.Kind == "payload" {
			if err := validateChildPayload(f, inbox); err != nil {
				return err
			}
		}
		lastSeq = f.Seq
		ack := ControlFrame{Challenge: challenge, Seq: f.Seq, Kind: ackKind}
		if f.Kind == "payload" {
			ack.Name, ack.SHA256, ack.Size = f.Name, f.SHA256, f.Size
		}
		if err := enc.Encode(ack); err != nil {
			return errChildFrame
		}
		if f.Kind == "final" {
			return nil
		}
	}
}

func validateChildPayload(f ControlFrame, inbox string) error {
	if f.Name != movieproof.PayloadName || !movieproof.ValidDigest(f.SHA256) ||
		f.Size <= 0 || f.Size > childMaxPayload {
		return errChildFrame
	}
	data, err := readChildPayload(inbox)
	if err != nil {
		return errChildFrame
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != f.Size || hex.EncodeToString(sum[:]) != f.SHA256 {
		return errChildFrame
	}
	return nil
}

func readChildPayload(path string) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > childMaxPayload {
		return nil, errChildFrame
	}
	return os.ReadFile(filepath.Clean(path))
}

// TestChildControlFramesHandler exercises the frame loop in-process: happy
// path orders acks, and bad challenge / replayed seq / payload mismatch
// refuse with no ack for the offending frame.
func TestChildControlFramesHandler(t *testing.T) {
	chal := strings.Repeat("cd", 32)
	payload := []byte("boxset synthetic bridge payload")
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	inbox := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(inbox, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	frame := func(seq int64, kind, name, sha string, size int64) string {
		b, _ := json.Marshal(ControlFrame{Challenge: chal, Seq: seq, Kind: kind, Name: name, SHA256: sha, Size: size})
		return string(b) + "\n"
	}
	// Happy path: readiness, checkpoint, payload, final in order.
	var out bytes.Buffer
	in := frame(1, "readiness", "", "", 0) + frame(2, "checkpoint", "", "", 0) +
		frame(3, "payload", movieproof.PayloadName, digest, int64(len(payload))) +
		frame(4, "final", "", "", 0)
	if err := runChildControl(strings.NewReader(in), &out, chal, inbox); err != nil {
		t.Fatalf("happy path: %v", err)
	}
	var acks []ControlFrame
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var a ControlFrame
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("ack decode: %v", err)
		}
		acks = append(acks, a)
	}
	want := []string{"readiness-ack", "checkpoint-ack", "payload-receipt", "final-ack"}
	if len(acks) != len(want) {
		t.Fatalf("acks=%d, want %d (%s)", len(acks), len(want), out.String())
	}
	for i, a := range acks {
		if a.Kind != want[i] || a.Seq != int64(i)+1 || a.Challenge != chal {
			t.Fatalf("ack %d = %+v", i, a)
		}
	}
	if acks[2].SHA256 != digest || acks[2].Size != int64(len(payload)) {
		t.Fatalf("payload ack receipt = %+v", acks[2])
	}
	// Bad challenge: no ack for the offending frame, nonzero exit.
	badChal := frame(1, "readiness", "", "", 0)
	badChal = strings.Replace(badChal, chal, strings.Repeat("ee", 32), 1)
	var out2 bytes.Buffer
	if err := runChildControl(strings.NewReader(badChal), &out2, chal, inbox); err == nil {
		t.Fatal("wrong challenge accepted")
	}
	if out2.Len() != 0 {
		t.Fatalf("wrong challenge acked: %s", out2.String())
	}
	// Replayed seq: first ack stands, replay gets no ack.
	out.Reset()
	in = frame(1, "checkpoint", "", "", 0) + frame(1, "checkpoint", "", "", 0)
	if err := runChildControl(strings.NewReader(in), &out, chal, inbox); err == nil {
		t.Fatal("replayed seq accepted")
	}
	if strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("replay acks=%q, want exactly 1", out.String())
	}
	// Payload mismatch (size/name/sha) refuses before ack.
	for i, bad := range []string{
		frame(1, "payload", movieproof.PayloadName, digest, int64(len(payload))+1),
		frame(1, "payload", "other.mp4", digest, int64(len(payload))),
		frame(1, "payload", movieproof.PayloadName, strings.Repeat("00", 32), int64(len(payload))),
	} {
		out.Reset()
		if err := runChildControl(strings.NewReader(bad), &out, chal, inbox); err == nil {
			t.Fatalf("payload mismatch %d accepted", i)
		}
		if out.Len() != 0 {
			t.Fatalf("payload mismatch %d acked", i)
		}
	}
	// EOF before final refuses (no fabricated completion).
	out.Reset()
	if err := runChildControl(strings.NewReader(frame(1, "readiness", "", "", 0)), &out, chal, inbox); err == nil {
		t.Fatal("EOF before final accepted")
	}
}
