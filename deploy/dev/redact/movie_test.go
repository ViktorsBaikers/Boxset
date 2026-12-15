package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
	"syscall"
)

// writeFixtureSet materializes one retained fixture original under root and
// returns its dir. Production fixture construction consumes the sole codec.
func writeFixtureSet(t *testing.T, root string) string {
	t.Helper()
	var out, errb bytes.Buffer
	if code := runMovie([]string{"export-fixture", filepath.Join(root, "docs", "spikes", "movie-proof", ".host", "entry-fixture")}, &out, &errb); code != 0 {
		t.Fatalf("export-fixture code=%d err=%s", code, errb.String())
	}
	// The retained-reader root is the repo root; place the same set at the
	// fixed evidence path for the run id.
	src := filepath.Join(root, "docs", "spikes", "movie-proof", ".host", "entry-fixture", movieproof.FixtureRunID)
	dst := filepath.Join(root, "docs", "spikes", "movie-proof", movieproof.FixtureRunID)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(src, dst); err != nil {
		t.Fatal(err)
	}
	return dst
}

func runCheck(t *testing.T, mode, root, id string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runMovie([]string{mode, root, id}, &out, &errb)
	return code, out.String(), errb.String()
}

func TestMovieProofHostEntry(t *testing.T) {
	root := t.TempDir()
	dir := writeFixtureSet(t, root)
	for _, name := range []string{"identity.json", "oneshot.jsonl", "journey.log", "terminal.json", "lock"} {
		st, err := os.Stat(filepath.Join(dir, name))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode=%v err=%v", name, st, err)
		}
	}
	// Compile-time proof: the exported fixture bytes decode through the sole codec.
	journeyRaw, err := os.ReadFile(filepath.Join(dir, "journey.log"))
	if err != nil {
		t.Fatal(err)
	}
	j, err := movieproof.DecodeJourney(journeyRaw)
	if err != nil {
		t.Fatal(err)
	}
	if err := movieproof.Acceptance(j); err != nil {
		t.Fatal(err)
	}
}

func TestMovieProofReadOnlyEntry(t *testing.T) {
	root := t.TempDir()
	writeFixtureSet(t, root)
	before := map[string]string{}
	dir := filepath.Join(root, "docs", "spikes", "movie-proof", movieproof.FixtureRunID)
	for _, n := range []string{"identity.json", "oneshot.jsonl", "journey.log", "terminal.json"} {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		before[n] = movieproof.Digest(b)
	}
	for _, mode := range []string{"check-journey", "check-loop"} {
		code, out, errOut := runCheck(t, mode, root, movieproof.FixtureRunID)
		if code != movieExitFixture || !strings.Contains(errOut, "fixture_origin") || strings.Contains(out, "GATE") {
			t.Fatalf("%s code=%d out=%q err=%q, want fixture_origin refusal, no GATE", mode, code, out, errOut)
		}
	}
	for n, d := range before {
		b, _ := os.ReadFile(filepath.Join(dir, n))
		if movieproof.Digest(b) != d {
			t.Fatalf("reader mutated %s", n)
		}
	}
	// Accepted-actual synthetic: relabeling fixture bytes as actual must fail
	// origin/digest reconciliation, never print GATE.
	for _, bad := range []string{"../escape", "AAAA", "", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/extra"} {
		code, out, _ := runCheck(t, "check-journey", root, bad)
		if code == 0 || strings.Contains(out, "GATE") {
			t.Fatalf("bad id %q accepted", bad)
		}
	}
	var out, errb bytes.Buffer
	if code := runMovie([]string{"run"}, &out, &errb); code != movieExitAdmission {
		t.Fatalf("run code=%d, want admission refusal", code)
	}
	if code := runMovie([]string{"bogus"}, &out, &errb); code != movieExitUsage {
		t.Fatalf("bogus code=%d", code)
	}
}

func TestMovieProofRetainedOrigin(t *testing.T) {
	root := t.TempDir()
	dir := writeFixtureSet(t, root)
	// Relabel identity+terminal mode to actual: origin mismatch/digest breaks.
	for _, name := range []string{"identity.json", "terminal.json"} {
		p := filepath.Join(dir, name)
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		b = bytes.ReplaceAll(b, []byte(`"mode":"fixture"`), []byte(`"mode":"actual"`))
		// Origin object also carries mode fixture once per file (nested) — replace all.
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, out, _ := runCheck(t, "check-journey", root, movieproof.FixtureRunID)
	if code == 0 || strings.Contains(out, "GATE") {
		t.Fatalf("relabeled fixture accepted code=%d out=%q", code, out)
	}
}

func TestMovieProofRetainedJourney(t *testing.T) {
	root := t.TempDir()
	dir := writeFixtureSet(t, root)
	// Missing one timing component (perfect aggregate preserved) must refuse.
	p := filepath.Join(dir, "journey.log")
	j, err := movieproof.DecodeJourney(mustRead(t, p))
	if err != nil {
		t.Fatal(err)
	}
	j.Components[2].Assistance = ""
	b, err := movieproof.Encode(j)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	rehashTerminal(t, dir)
	code, out, _ := runCheck(t, "check-journey", root, movieproof.FixtureRunID)
	if code == 0 || strings.Contains(out, "GATE") {
		t.Fatalf("component-missing journey accepted")
	}
	// Wrong dispatch: check-loop on the same broken journey also refuses.
	code, out, _ = runCheck(t, "check-loop", root, movieproof.FixtureRunID)
	if code == 0 || strings.Contains(out, "AC-023") {
		t.Fatalf("check-loop accepted broken journey")
	}
}

func TestMovieProofRetainedLoop(t *testing.T) {
	root := t.TempDir()
	dir := writeFixtureSet(t, root)
	p := filepath.Join(dir, "journey.log")
	j, err := movieproof.DecodeJourney(mustRead(t, p))
	if err != nil {
		t.Fatal(err)
	}
	j.Bridge.TImportingNS = j.Bridge.TCompleteNS + movieproof.MaxBridgeNS + 1
	j.Bridge.BridgeNS = movieproof.MaxBridgeNS + 1
	b, err := movieproof.Encode(j)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	rehashTerminal(t, dir)
	code, out, _ := runCheck(t, "check-loop", root, movieproof.FixtureRunID)
	if code == 0 || strings.Contains(out, "GATE") {
		t.Fatalf("over-5s bridge accepted by check-loop")
	}
}

func TestMovieBoundaryRetainedInput(t *testing.T) {
	root := t.TempDir()
	dir := writeFixtureSet(t, root)
	// Uncommitted part-file presence refuses untouched verdict.
	part := filepath.Join(dir, "terminal.part")
	if err := os.WriteFile(part, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, _ := runCheck(t, "check-journey", root, movieproof.FixtureRunID)
	if code == 0 || strings.Contains(out, "GATE") {
		t.Fatalf("part-file retained set accepted")
	}
	if err := os.Remove(part); err != nil {
		t.Fatal(err)
	}
	// Wrong owner/mode: widen a file, reader must refuse.
	jp := filepath.Join(dir, "journey.log")
	if err := os.Chmod(jp, 0o644); err != nil {
		t.Fatal(err)
	}
	code, out, _ = runCheck(t, "check-loop", root, movieproof.FixtureRunID)
	if code == 0 || strings.Contains(out, "GATE") {
		t.Fatalf("world-readable retained input accepted")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

const actualRunID = "11111111111111111111111111111111"

func actualOrigin() movieproof.Origin {
	return movieproof.Origin{
		Mode: movieproof.ModeActual, RunID: actualRunID, Challenge: movieproof.Digest([]byte("boxset-actual-challenge")),
		SourceSHA256: movieproof.Digest([]byte("boxset-actual-source")), HelperSHA256: movieproof.Digest([]byte("boxset-actual-helper")),
		MapSHA256: movieproof.MapDigest(), FixtureSHA256: movieproof.Digest([]byte("boxset-actual-fixture")),
		ToolSHA256: movieproof.Digest([]byte("boxset-actual-tool")),
		ImageRef:   "example.invalid/boxset-proof@sha256:" + movieproof.Digest([]byte("actual-image")),
		RunnerID:   movieproof.Digest([]byte("actual-runner")), CompanionID: movieproof.Digest([]byte("actual-companion")),
	}
}

func setActualEnv(t *testing.T) {
	t.Helper()
	o := actualOrigin()
	t.Setenv("BOXSET_MOVIEPROOF_HELPER_SHA256", o.HelperSHA256)
	t.Setenv("BOXSET_MOVIEPROOF_SOURCE_SHA256", o.SourceSHA256)
}

func writeActualSet(t *testing.T, root string) string {
	t.Helper()
	setActualEnv(t)
	origin := actualOrigin()
	j := movieproof.FixtureJourney()
	j.RunID, j.Challenge = actualRunID, origin.Challenge
	journeyRaw, err := movieproof.Encode(j)
	if err != nil {
		t.Fatal(err)
	}
	identityRaw, err := movieproof.Encode(movieproof.Identity{Schema: movieproof.Schema, RunID: actualRunID, Mode: movieproof.ModeActual, Challenge: origin.Challenge, Origin: origin})
	if err != nil {
		t.Fatal(err)
	}
	var journalRaw []byte
	for _, r := range []movieproof.JournalRecord{
		{Seq: 1, BoundaryID: "movie.loop.add.effect", Reason: "observed", Effect: "write", PrimarySeq: 1},
		{Seq: 2, BoundaryID: "movie.loop.import.timing", Reason: "observed", Effect: "write", PrimarySeq: 1},
	} {
		b, err := movieproof.Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		journalRaw = append(journalRaw, b...)
	}
	term := movieproof.Terminal{
		Schema: movieproof.Schema, RunID: actualRunID, Mode: movieproof.ModeActual, State: "completed", Origin: origin,
		IdentitySHA256: movieproof.Digest(identityRaw), JournalSHA256: movieproof.Digest(journalRaw), JourneySHA256: movieproof.Digest(journeyRaw),
		JournalRecords: 2, JourneyBytes: int64(len(journeyRaw)), IdentityBytes: int64(len(identityRaw)),
		AssertExpected: 12, AssertCollected: 12, AssertPassed: 12, ProducerStatus: "ok", SinkStatus: "ok", CleanupStatus: "ok", AckStatus: "ok", PrimarySeq: 1,
	}
	terminalRaw, err := movieproof.Encode(term)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "docs", "spikes", "movie-proof", actualRunID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"identity.json": identityRaw, "oneshot.jsonl": journalRaw, "journey.log": journeyRaw, "terminal.json": terminalRaw, "lock": []byte("movieproof\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func rehashTerminal(t *testing.T, dir string) {
	t.Helper()
	identityRaw := mustRead(t, filepath.Join(dir, "identity.json"))
	journalRaw := mustRead(t, filepath.Join(dir, "oneshot.jsonl"))
	journeyRaw := mustRead(t, filepath.Join(dir, "journey.log"))
	term, err := movieproof.DecodeTerminal(mustRead(t, filepath.Join(dir, "terminal.json")))
	if err != nil {
		t.Fatal(err)
	}
	term.IdentitySHA256 = movieproof.Digest(identityRaw)
	term.JournalSHA256 = movieproof.Digest(journalRaw)
	term.JourneySHA256 = movieproof.Digest(journeyRaw)
	term.JourneyBytes = int64(len(journeyRaw))
	term.IdentityBytes = int64(len(identityRaw))
	b, err := movieproof.Encode(term)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "terminal.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func rewriteJourney(t *testing.T, dir string, mutate func(*movieproof.Journey)) {
	t.Helper()
	j, err := movieproof.DecodeJourney(mustRead(t, filepath.Join(dir, "journey.log")))
	if err != nil {
		t.Fatal(err)
	}
	mutate(&j)
	b, err := movieproof.Encode(j)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "journey.log"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	rehashTerminal(t, dir)
}

func rewriteTerminal(t *testing.T, dir string, mutate func(*movieproof.Terminal)) {
	t.Helper()
	term, err := movieproof.DecodeTerminal(mustRead(t, filepath.Join(dir, "terminal.json")))
	if err != nil {
		t.Fatal(err)
	}
	mutate(&term)
	b, err := movieproof.Encode(term)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "terminal.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func expectRefuse(t *testing.T, mode, root, id string, want int) {
	t.Helper()
	code, out, _ := runCheck(t, mode, root, id)
	if code != want || strings.Contains(out, "GATE") {
		t.Fatalf("%s code=%d out=%q want code=%d no GATE", mode, code, out, want)
	}
}

func TestMovieProofActualSyntheticGreen(t *testing.T) {
	root := t.TempDir()
	writeActualSet(t, root)
	code, out, errOut := runCheck(t, "check-journey", root, actualRunID)
	if code != 0 || !strings.Contains(out, "AC-022 GATE") {
		t.Fatalf("check-journey code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, errOut = runCheck(t, "check-loop", root, actualRunID)
	if code != 0 || !strings.Contains(out, "AC-023 GATE") {
		t.Fatalf("check-loop code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestMovieProofRelabelRehashRefused(t *testing.T) {
	root := t.TempDir()
	dir := writeFixtureSet(t, root)
	ident, err := movieproof.DecodeIdentity(mustRead(t, filepath.Join(dir, "identity.json")))
	if err != nil {
		t.Fatal(err)
	}
	ident.Mode = movieproof.ModeActual
	ident.Origin.Mode = movieproof.ModeActual
	b, err := movieproof.Encode(ident)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	rewriteTerminal(t, dir, func(term *movieproof.Terminal) {
		term.Mode = movieproof.ModeActual
		term.Origin.Mode = movieproof.ModeActual
	})
	rehashTerminal(t, dir)
	expectRefuse(t, "check-journey", root, movieproof.FixtureRunID, movieExitFixture)
	expectRefuse(t, "check-loop", root, movieproof.FixtureRunID, movieExitFixture)
}

func TestMovieProofActualJourneyMutants(t *testing.T) {
	cases := map[string]func(*movieproof.Journey){
		"phase order": func(j *movieproof.Journey) {
			j.Phases[0].Phase, j.Phases[1].Phase = j.Phases[1].Phase, j.Phases[0].Phase
		},
		"phase adjacency": func(j *movieproof.Journey) { j.Phases[1].StartNS++ },
		"phase end over max": func(j *movieproof.Journey) {
			j.Phases[4].EndNS = movieproof.MaxTotalNS + 1
			j.Phases[4].ElapsedNS = j.Phases[4].EndNS - j.Phases[4].StartNS
		},
		"total arithmetic":  func(j *movieproof.Journey) { j.TotalNS++ },
		"gap boundary":      func(j *movieproof.Journey) { j.Gaps[0].StartNS++ },
		"gap8 end":          func(j *movieproof.Journey) { j.Gaps[8].EndNS++ },
		"compensated start": func(j *movieproof.Journey) { j.Components[0].StartNS++; j.Components[0].ElapsedNS-- },
		"import composite":  func(j *movieproof.Journey) { j.Components[8].StartNS++ },
		"child order": func(j *movieproof.Journey) {
			j.ChildStages[0].Stage, j.ChildStages[1].Stage = j.ChildStages[1].Stage, j.ChildStages[0].Stage
		},
		"failed child":                func(j *movieproof.Journey) { j.ChildStages[1].Outcome = "failed" },
		"failed component":            func(j *movieproof.Journey) { j.Components[3].Outcome = "failed" },
		"bridge payload size":         func(j *movieproof.Journey) { j.Bridge.PayloadSize = 0 },
		"bridge payload digest shape": func(j *movieproof.Journey) { j.Bridge.PayloadSHA256 = "zz" },
		"bridge over 5s": func(j *movieproof.Journey) {
			j.Bridge.TImportingNS = j.Bridge.TCompleteNS + movieproof.MaxBridgeNS + 1
			j.Bridge.BridgeNS = movieproof.MaxBridgeNS + 1
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := writeActualSet(t, root)
			rewriteJourney(t, dir, mutate)
			expectRefuse(t, "check-journey", root, actualRunID, movieExitInvalid)
			expectRefuse(t, "check-loop", root, actualRunID, movieExitInvalid)
		})
	}
}

func TestMovieProofActualTerminalAndJournalMutants(t *testing.T) {
	termCases := map[string]func(*movieproof.Terminal){
		"assert failed":        func(term *movieproof.Terminal) { term.AssertFailed = 1 },
		"status not ok":        func(term *movieproof.Terminal) { term.ProducerStatus = "failed" },
		"journal records":      func(term *movieproof.Terminal) { term.JournalRecords = 99 },
		"primary missing":      func(term *movieproof.Terminal) { term.PrimarySeq = 99 },
		"assert not collected": func(term *movieproof.Terminal) { term.AssertCollected = 11 },
	}
	for name, mutate := range termCases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := writeActualSet(t, root)
			rewriteTerminal(t, dir, mutate)
			expectRefuse(t, "check-journey", root, actualRunID, movieExitInvalid)
			expectRefuse(t, "check-loop", root, actualRunID, movieExitInvalid)
		})
	}
	root := t.TempDir()
	dir := writeActualSet(t, root)
	recs := []movieproof.JournalRecord{
		{Seq: 1, BoundaryID: "movie.loop.add.effect", Reason: "observed", Effect: "write", PrimarySeq: 1},
		{Seq: 3, BoundaryID: "movie.loop.import.timing", Reason: "observed", Effect: "write", PrimarySeq: 1},
	}
	var jb []byte
	for _, r := range recs {
		b, err := movieproof.Encode(r)
		if err != nil {
			t.Fatal(err)
		}
		jb = append(jb, b...)
	}
	if err := os.WriteFile(filepath.Join(dir, "oneshot.jsonl"), jb, 0o600); err != nil {
		t.Fatal(err)
	}
	rehashTerminal(t, dir)
	expectRefuse(t, "check-journey", root, actualRunID, movieExitInvalid)
	expectRefuse(t, "check-loop", root, actualRunID, movieExitInvalid)
	for name, mutate := range map[string]func([]movieproof.JournalRecord){
		"record primary_seq": func(recs []movieproof.JournalRecord) { recs[1].PrimarySeq = 999 },
		"record cleanup_of":  func(recs []movieproof.JournalRecord) { recs[1].CleanupOf = 999 },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dir := writeActualSet(t, root)
			recs, err := movieproof.DecodeJournal(mustRead(t, filepath.Join(dir, "oneshot.jsonl")))
			if err != nil {
				t.Fatal(err)
			}
			mutate(recs)
			var jb []byte
			for _, r := range recs {
				b, err := movieproof.Encode(r)
				if err != nil {
					t.Fatal(err)
				}
				jb = append(jb, b...)
			}
			if err := os.WriteFile(filepath.Join(dir, "oneshot.jsonl"), jb, 0o600); err != nil {
				t.Fatal(err)
			}
			rehashTerminal(t, dir)
			expectRefuse(t, "check-journey", root, actualRunID, movieExitInvalid)
			expectRefuse(t, "check-loop", root, actualRunID, movieExitInvalid)
		})
	}
}

func TestMovieProofActualContainmentMutants(t *testing.T) {
	for _, part := range []string{"identity.part", "terminal.part", "journey.part", "journal.part"} {
		root := t.TempDir()
		dir := writeActualSet(t, root)
		if err := os.WriteFile(filepath.Join(dir, part), []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		expectRefuse(t, "check-journey", root, actualRunID, movieExitInvalid)
	}
	root := t.TempDir()
	dir := writeActualSet(t, root)
	target := filepath.Join(t.TempDir(), "journey-target.log")
	if err := os.WriteFile(target, mustRead(t, filepath.Join(dir, "journey.log")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "journey.log")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(dir, "journey.log")); err != nil {
		t.Fatal(err)
	}
	expectRefuse(t, "check-journey", root, actualRunID, movieExitInvalid)
	root2 := t.TempDir()
	dir2 := writeActualSet(t, root2)
	real := dir2 + "-real"
	if err := os.Rename(dir2, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, dir2); err != nil {
		t.Fatal(err)
	}
	expectRefuse(t, "check-loop", root2, actualRunID, movieExitInvalid)
	root3 := t.TempDir()
	dir3 := writeActualSet(t, root3)
	lf, err := os.OpenFile(filepath.Join(dir3, "lock"), os.O_RDONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lf.Close() }() // read-only cleanup
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	expectRefuse(t, "check-journey", root3, actualRunID, movieExitInvalid)
	root4 := t.TempDir()
	dir4 := writeActualSet(t, root4)
	p := filepath.Join(dir4, "journey.log")
	big := append(mustRead(t, p), bytes.Repeat([]byte(" "), int(movieproof.MaxJourney))...)
	if err := os.WriteFile(p, big, 0o600); err != nil {
		t.Fatal(err)
	}
	expectRefuse(t, "check-journey", root4, actualRunID, movieExitInvalid)
	root5 := t.TempDir()
	dir5 := writeActualSet(t, root5)
	if err := os.Link(filepath.Join(dir5, "journey.log"), filepath.Join(root5, "journey-hard.log")); err != nil {
		t.Fatal(err)
	}
	expectRefuse(t, "check-journey", root5, actualRunID, movieExitInvalid)
	root6 := t.TempDir()
	dir6 := writeActualSet(t, root6)
	if err := os.WriteFile(filepath.Join(dir6, "lock"), bytes.Repeat([]byte("x"), 257), 0o600); err != nil {
		t.Fatal(err)
	}
	expectRefuse(t, "check-journey", root6, actualRunID, movieExitInvalid)
	expectRefuse(t, "check-loop", root6, actualRunID, movieExitInvalid)
}

func probeRoot(t *testing.T, files map[string][]byte, pin string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "testdata", "import")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if pin != "" {
		pd := filepath.Join(root, "internal", "identify")
		if err := os.MkdirAll(pd, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pd, "ffprobe.pin"), []byte(pin), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Chdir(root)
	return root
}

func runProbe(t *testing.T, arg string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := runProbeCheck([]string{arg}, &out, &errb)
	return code, out.String(), errb.String()
}

func TestProbeCheckPlaylistAndPin(t *testing.T) {
	padded := append([]byte("<?xml version=\"1.0\"?><!--"), bytes.Repeat([]byte("x"), 70<<10)...)
	padded = append(padded, []byte("--><MPD></MPD>")...)
	probeRoot(t, map[string][]byte{
		"evil.m3u8":    []byte("#EXTM3U\n#EXTINF:0,\n/etc/passwd\n"),
		"evil.mpd":     []byte(`<?xml version="1.0"?><MPD></MPD>`),
		"lower.mpd":    []byte(`<mpd><period/></mpd>`),
		"padded.mpd":   padded,
		"concat.txt":   []byte("ffconcat version 1.0\nfile '/etc/passwd'\n"),
		"late.m3u8":    append(bytes.Repeat([]byte(" "), 70<<10), []byte("#EXTM3U\n")...),
		"movie.mp4":    []byte("not media"),
		"oversize.bin": bytes.Repeat([]byte("x"), (1<<20)+1),
	}, "")
	for _, name := range []string{"evil.m3u8", "evil.mpd", "lower.mpd", "padded.mpd", "concat.txt", "late.m3u8"} {
		code, out, errOut := runProbe(t, "testdata/import/"+name)
		if code == 0 || !strings.Contains(errOut, "playlist_rejected") || strings.Contains(out, "probe ok") {
			t.Fatalf("%s code=%d out=%q err=%q", name, code, out, errOut)
		}
	}
	code, _, errOut := runProbe(t, "testdata/import/movie.mp4")
	if code == 0 || !strings.Contains(errOut, "ffprobe_pin_missing") {
		t.Fatalf("pin missing code=%d err=%q", code, errOut)
	}
	code, _, errOut = runProbe(t, "../escape.mp4")
	if code == 0 || !strings.Contains(errOut, "probe_path_rejected") {
		t.Fatalf("outside code=%d err=%q", code, errOut)
	}
	code, _, errOut = runProbe(t, "testdata/import/oversize.bin")
	if code != movieExitProbe || !strings.Contains(errOut, "probe_path_rejected") {
		t.Fatalf("oversize code=%d err=%q", code, errOut)
	}
}

func TestParseFFprobePinStrict(t *testing.T) {
	good := "path=/usr/bin/ffprobe\nversion=7.1.5-0+deb13u1\nsha256=" + strings.Repeat("a", 64) + "\n"
	if _, ok := parseFFprobePin([]byte(good)); !ok {
		t.Fatal("good pin rejected")
	}
	for name, bad := range map[string]string{
		"dup":       good + "path=/usr/bin/ffprobe\n",
		"unknown":   strings.Replace(good, "version=", "bogus=", 1),
		"trailing":  good + "\n",
		"short sha": strings.Replace(good, strings.Repeat("a", 64), "aa", 1),
		"relative":  strings.Replace(good, "/usr/bin/ffprobe", "ffprobe", 1),
	} {
		if _, ok := parseFFprobePin([]byte(bad)); ok {
			t.Fatalf("%s accepted", name)
		}
	}
}

func realPinForAsset(t *testing.T) string {
	t.Helper()
	asset := "/usr/bin/ffprobe"
	f, err := os.Open(asset)
	if err != nil {
		t.Skip("pinned asset absent")
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	out, ok := probeExecFD(f, []string{"-version"}, nil)
	if !ok {
		t.Skip("asset -version unavailable")
	}
	fields := strings.Fields(string(out))
	if len(fields) < 3 || fields[1] != "version" {
		t.Skip("asset version unparseable")
	}
	return "path=" + asset + "\nversion=" + fields[2] + "\nsha256=" + hex.EncodeToString(h.Sum(nil)) + "\n"
}

func TestProbeCheckAssetPaths(t *testing.T) {
	pin := realPinForAsset(t)
	probeRoot(t, map[string][]byte{
		"movie.mp4": []byte{0, 0, 0, 0x18, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'},
	}, pin)
	code, out, errOut := runProbe(t, "testdata/import/movie.mp4")
	if code == 0 || !strings.Contains(errOut, "invalid_media") || strings.Contains(out, "probe ok") {
		t.Fatalf("stub code=%d out=%q err=%q", code, out, errOut)
	}
	// Tampered declared sha must mismatch before probe exec.
	lines := strings.Split(strings.TrimSuffix(pin, "\n"), "\n")
	lines[2] = "sha256=" + strings.Repeat("0", 64)
	if err := os.WriteFile("internal/identify/ffprobe.pin", []byte(strings.Join(lines, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runProbe(t, "testdata/import/movie.mp4")
	if code == 0 || !strings.Contains(errOut, "ffprobe_asset_mismatch") {
		t.Fatalf("tamper code=%d err=%q", code, errOut)
	}
	// Restore pin; valid-media probe_ok when ffmpeg can mint a tiny mp4.
	if err := os.WriteFile("internal/identify/ffprobe.pin", []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	ff, err := os.Stat("/usr/bin/ffmpeg")
	if err != nil || ff.IsDir() {
		t.Skip("ffmpeg absent for valid-media fixture")
	}
	fff, err := os.Open("/usr/bin/ffmpeg")
	if err != nil {
		t.Skip("ffmpeg absent for valid-media fixture")
	}
	defer func() { _ = fff.Close() }()
	vout, vok := probeExecFD(fff, []string{"-y", "-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1", "-frames:v", "1", "-c:v", "libx264", "testdata/import/valid.mp4"}, nil)
	_ = vout
	if !vok {
		t.Skip("ffmpeg could not mint valid media")
	}
	code, out, errOut = runProbe(t, "testdata/import/valid.mp4")
	if code != 0 || !strings.Contains(out, "movieproof probe ok format=") {
		t.Fatalf("valid code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestProbeCheckConfinementAndFIFO(t *testing.T) {
	root := probeRoot(t, map[string][]byte{"movie.mp4": []byte("not media")}, "")
	outside := filepath.Join(root, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "valid.mp4"), []byte("outside-media"), 0o644); err != nil {
		t.Fatal(err)
	}
	imp := filepath.Join(root, "testdata", "import")
	if err := os.Symlink(outside, filepath.Join(imp, "linkdir")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "valid.mp4"), filepath.Join(imp, "esc.mp4")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("movie.mp4", filepath.Join(imp, "inlink.mp4")); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{
		"testdata/import/linkdir/valid.mp4",
		"testdata/import/esc.mp4",
		"testdata/import/inlink.mp4",
		filepath.Join(outside, "valid.mp4"),
	} {
		code, out, errOut := runProbe(t, arg)
		if code != movieExitProbe || !strings.Contains(errOut, "probe_path_rejected") || strings.Contains(out, "probe ok") {
			t.Fatalf("%s code=%d out=%q err=%q", arg, code, out, errOut)
		}
	}
	// FIFO must refuse promptly (O_NONBLOCK open), never hang.
	if err := syscall.Mkfifo(filepath.Join(imp, "fifo.mp4"), 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	done := make(chan string, 1)
	go func() {
		_, _, e := runProbe(t, "testdata/import/fifo.mp4")
		done <- e
	}()
	select {
	case e := <-done:
		if !strings.Contains(e, "probe_path_rejected") {
			t.Fatalf("fifo err=%q", e)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("fifo probe hung")
	}
	for _, f := range []string{"dash", "hls", "concat", "sdp", "mov,mp4", "mp3"} {
		denied := probeFormatDenied(f)
		want := f == "dash" || f == "hls" || f == "concat" || f == "sdp"
		if denied != want {
			t.Fatalf("format %q denied=%v want %v", f, denied, want)
		}
	}
	if !probeFormatDenied("mov,dash") {
		t.Fatal("mixed dash not denied")
	}
}

// Whole-import-dir symlink escape: testdata/import itself links outside,
// holding a valid mp4 that would probe-ok without the resDir anchor.
func TestProbeCheckWholeImportSymlink(t *testing.T) {
	pin := realPinForAsset(t)
	root := t.TempDir()
	outside := filepath.Join(root, "outside-import")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "testdata"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "testdata", "import")); err != nil {
		t.Fatal(err)
	}
	pd := filepath.Join(root, "internal", "identify")
	if err := os.MkdirAll(pd, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pd, "ffprobe.pin"), []byte(pin), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	fff, err := os.Open("/usr/bin/ffmpeg")
	if err != nil {
		t.Skip("ffmpeg absent for valid-media fixture")
	}
	defer func() { _ = fff.Close() }()
	if _, vok := probeExecFD(fff, []string{"-y", "-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1", "-frames:v", "1", "-c:v", "libx264", filepath.Join(outside, "valid.mp4")}, nil); !vok {
		t.Skip("ffmpeg could not mint valid media")
	}
	code, out, errOut := runProbe(t, "testdata/import/valid.mp4")
	if code != movieExitProbe || !strings.Contains(errOut, "probe_path_rejected") || strings.Contains(out, "probe ok") {
		t.Fatalf("whole-import escape code=%d out=%q err=%q", code, out, errOut)
	}
}

// --- Wave-2a supervisor vs fake docker seam -----------------------------------

type fakeSession struct {
	docker *fakeDocker
	acks   []supFrame
	head   int
}

func (s *fakeSession) Send(f supFrame) error {
	s.docker.events = append(s.docker.events, "send:"+f.Kind+":"+fmt.Sprint(f.Seq))
	if s.docker.scriptHead < len(s.docker.script) {
		batch := s.docker.script[s.docker.scriptHead]
		s.docker.scriptHead++
		seq := f.Seq
		for _, cf := range batch {
			seq++
			cf.Challenge, cf.Seq = f.Challenge, seq
			if cf.Kind == "payload-receipt" {
				cf.Name, cf.SHA256, cf.Size = f.Name, f.SHA256, f.Size
			}
			s.acks = append(s.acks, cf)
		}
		return nil
	}
	ack := supFrame{Challenge: f.Challenge, Seq: f.Seq, Kind: supAckKind(f.Kind)}
	if f.Kind == "payload" {
		ack.Name, ack.SHA256, ack.Size = f.Name, f.SHA256, f.Size
	}
	if s.docker.ackMutate != nil {
		s.docker.ackMutate(f, &ack)
	}
	s.acks = append(s.acks, ack)
	return nil
}

func (s *fakeSession) Recv() (supFrame, error) {
	if s.head >= len(s.acks) {
		return supFrame{}, errors.New("no ack")
	}
	a := s.acks[s.head]
	s.head++
	return a, nil
}

func (s *fakeSession) Close() error { return nil }
func (s *fakeSession) Wait() error  { return nil }

type fakeDocker struct {
	seq           int
	specs         map[string]runSpec
	states        map[string]string
	removed       map[string]bool
	events        []string
	inspectMutate func(info *containerInfo, spec runSpec)
	ackMutate     func(sent supFrame, ack *supFrame)
	forcePresent  map[string]bool
	script        [][]supFrame
	scriptHead    int
	cpOutData     []byte
}

func newFakeDocker() *fakeDocker {
	return &fakeDocker{
		specs: map[string]runSpec{}, states: map[string]string{},
		removed: map[string]bool{}, forcePresent: map[string]bool{},
	}
}

func (f *fakeDocker) nextID() string {
	f.seq++
	return fmt.Sprintf("%064x", f.seq)
}

func (f *fakeDocker) roleID(role string) string {
	for id, sp := range f.specs {
		if sp.Labels["boxset.movieproof.role"] == role {
			return id
		}
	}
	return ""
}

func (f *fakeDocker) Run(_ context.Context, spec runSpec) (string, error) {
	id := f.nextID()
	f.specs[id] = spec
	f.states[id] = "running"
	f.events = append(f.events, "run:"+spec.Name+":"+id)
	return id, nil
}

func (f *fakeDocker) Create(_ context.Context, spec runSpec) (string, error) {
	id := f.nextID()
	f.specs[id] = spec
	f.states[id] = "created"
	f.events = append(f.events, "create:"+spec.Name+":"+id)
	return id, nil
}

func parseBindMount(s string) mountInfo {
	m := mountInfo{Type: "bind", RW: true}
	for _, kv := range strings.Split(s, ",")[1:] {
		if kv == "readonly" {
			m.RW = false
			continue
		}
		k, v, _ := strings.Cut(kv, "=")
		if k == "src" {
			m.Source = v
		}
		if k == "dst" {
			m.Destination = v
		}
	}
	return m
}

func (f *fakeDocker) Inspect(_ context.Context, id string) (containerInfo, error) {
	spec, ok := f.specs[id]
	if !ok {
		return containerInfo{}, errNotFound
	}
	role := spec.Labels["boxset.movieproof.role"]
	if f.removed[id] && !f.forcePresent[role] {
		return containerInfo{}, errNotFound
	}
	labels := make(map[string]string, len(spec.Labels))
	for k, v := range spec.Labels {
		labels[k] = v
	}
	env := make(map[string]string, len(spec.Env))
	for k, v := range spec.Env {
		env[k] = v
	}
	img := spec.Image
	if di := strings.LastIndex(spec.Image, "@sha256:"); di >= 0 {
		img = "sha256:" + spec.Image[di+8:]
	}
	info := containerInfo{
		ID: id, Name: "/" + spec.Name, Image: img, User: spec.User,
		NetworkMode: spec.Network, Labels: labels, Env: env,
		CapDrop: []string{"ALL"}, NoNewPrivileges: true, LogType: "none",
		Restart: "no", State: f.states[id],
		Cmdline: strings.TrimSpace(spec.Entrypoint + " " + strings.Join(spec.Cmd, " ")),
	}
	if f.removed[id] && f.forcePresent[role] {
		info.State = "running"
	}
	for _, t := range spec.Tmpfs {
		info.Mounts = append(info.Mounts, mountInfo{Type: "tmpfs", Destination: t})
	}
	for _, m := range spec.Mounts {
		info.Mounts = append(info.Mounts, parseBindMount(m))
	}
	if f.inspectMutate != nil {
		f.inspectMutate(&info, spec)
	}
	return info, nil
}

func (f *fakeDocker) Start(_ context.Context, id string) error {
	f.states[id] = "running"
	f.events = append(f.events, "start:"+id)
	return nil
}

func (f *fakeDocker) Cp(_ context.Context, id, _, dst string) error {
	f.events = append(f.events, "cp:"+id+":"+dst)
	return nil
}

func (f *fakeDocker) CpOut(_ context.Context, id, containerPath, hostDst string) error {
	f.events = append(f.events, "cpout:"+id+":"+containerPath)
	data := f.cpOutData
	if data == nil {
		data = []byte("fake-proof-payload")
	}
	return os.WriteFile(hostDst, data, 0o600)
}

func (f *fakeDocker) Exec(_ context.Context, id string, _ []byte, args ...string) (string, int, error) {
	joined := strings.Join(args, " ")
	f.events = append(f.events, "exec:"+joined)
	switch {
	case strings.Contains(joined, "shutdown"):
		f.states[id] = "exited"
		return "200", 0, nil
	case strings.Contains(joined, "auth/login"):
		return "204", 0, nil
	}
	return "", 1, errors.New("unexpected exec")
}

func (f *fakeDocker) ExecSession(_ context.Context, id string, _ map[string]string, _ ...string) (childSession, error) {
	f.events = append(f.events, "session:"+id)
	return &fakeSession{docker: f}, nil
}

func (f *fakeDocker) Stop(_ context.Context, id string, _ int) error {
	f.states[id] = "exited"
	f.events = append(f.events, "stop:"+id)
	return nil
}

func (f *fakeDocker) Kill(_ context.Context, id string) error {
	f.states[id] = "exited"
	f.events = append(f.events, "kill:"+id)
	return nil
}

func (f *fakeDocker) Rm(_ context.Context, id string) error {
	f.removed[id] = true
	f.events = append(f.events, "rm:"+id)
	return nil
}

func supTestCfg(t *testing.T, root string, d dockerSeam) supConfig {
	t.Helper()
	bin := filepath.Join(root, "movie-proof.test")
	if err := os.WriteFile(bin, []byte("fake proof binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return supConfig{
		root: root, binaryPath: bin, imageRef: movieproof.FixtureOrigin().ImageRef,
		helperSHA: movieproof.Digest([]byte("test-helper")),
		sourceSHA: movieproof.Digest([]byte("test-source")),
		docker:    d,
	}
}

func supRun(t *testing.T, cfg supConfig) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := movieSupervise(cfg, &out, &errb)
	return code, out.String(), errb.String()
}

func supEvidence(t *testing.T, root, out string) (string, movieproof.Terminal, []movieproof.JournalRecord) {
	t.Helper()
	i := strings.Index(out, "run_id=")
	if i < 0 {
		t.Fatalf("no run_id in %q", out)
	}
	id := strings.TrimSpace(out[i+len("run_id="):])
	dir := filepath.Join(root, "docs", "spikes", "movie-proof", id)
	termRaw := mustRead(t, filepath.Join(dir, "terminal.json"))
	term, err := movieproof.DecodeTerminal(termRaw)
	if err != nil {
		t.Fatal(err)
	}
	recs, err := movieproof.DecodeJournal(mustRead(t, filepath.Join(dir, "oneshot.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	return dir, term, recs
}

func supRunEvidenceID(t *testing.T, root string) string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(root, "docs", "spikes", "movie-proof"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if movieproof.ValidRunID(e.Name()) {
			return e.Name()
		}
	}
	t.Fatal("no evidence run dir")
	return ""
}

func eventIndex(events []string, sub string) int {
	for i, e := range events {
		if strings.Contains(e, sub) {
			return i
		}
	}
	return -1
}

func TestMovieSupervisorFakeLifecycle(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	code, out, errOut := supRun(t, supTestCfg(t, root, fd))
	if code != movieExitOK || !strings.Contains(out, "supervisor_ok origin=fixture") ||
		strings.Contains(out, "GATE") || strings.Contains(errOut, "GATE") {
		t.Fatalf("code=%d out=%q err=%q events=%v", code, out, errOut, fd.events)
	}
	dir, term, recs := supEvidence(t, root, out)
	if term.State != "completed" || term.CleanupStatus != "ok" || term.Mode != movieproof.ModeFixture {
		t.Fatalf("terminal=%+v", term)
	}
	for _, r := range recs {
		if r.PrimarySeq != 1 {
			t.Fatalf("reader invariant: record %+v PrimarySeq != 1", r)
		}
	}
	journey, err := movieproof.DecodeJourney(mustRead(t, filepath.Join(dir, "journey.log")))
	if err != nil {
		t.Fatalf("published journey invalid: %v", err)
	}
	if err := movieproof.Acceptance(journey); err != nil {
		t.Fatalf("published journey not acceptable: %v", err)
	}
	if eventIndex(fd.events, "shutdown") > eventIndex(fd.events, "send:final") || eventIndex(fd.events, "shutdown") < 0 {
		t.Fatalf("shutdown not before final: %v", fd.events)
	}
	if fd.roleID("companion") == "" || !fd.removed[fd.roleID("companion")] || !fd.removed[fd.roleID("runner")] {
		t.Fatalf("containers not removed: %v", fd.events)
	}
	i := strings.Index(out, "run_id=")
	id := strings.TrimSpace(out[i+len("run_id="):])
	for _, mode := range []string{"check-journey", "check-loop"} {
		c, o, e := runCheck(t, mode, root, id)
		if c != movieExitFixture || !strings.Contains(e, "fixture_origin") || strings.Contains(o, "GATE") {
			t.Fatalf("%s code=%d out=%q err=%q, want fixture_origin refusal", mode, c, o, e)
		}
	}
}

func TestMovieSupervisorBindingMismatch(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	fd.inspectMutate = func(info *containerInfo, spec runSpec) {
		if spec.Labels["boxset.movieproof.role"] == "runner" {
			info.Labels["boxset.movieproof.role"] = "bogus"
		}
	}
	code, out, errOut := supRun(t, supTestCfg(t, root, fd))
	if code == 0 || !strings.Contains(errOut, "movie.runner.identity.label") || strings.Contains(out, "GATE") {
		t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
	}
	if eventIndex(fd.events, "create:") >= 0 {
		t.Fatalf("companion created after binding mismatch: %v", fd.events)
	}
	// Verify-before-op: a binding-mismatched runner is never mutated; it
	// is retained as a bound residual (cleanup unknown), not removed.
	rid := fd.roleID("runner")
	if rid == "" || fd.removed[rid] {
		t.Fatalf("mismatched runner must be retained, not removed: %v", fd.events)
	}
	_, term, _ := supEvidence(t, root, "run_id="+supRunEvidenceID(t, root))
	if term.CleanupStatus != "unknown" {
		t.Fatalf("terminal cleanup=%q, want unknown (retained residual)", term.CleanupStatus)
	}
}

func TestMovieSupervisorCompanionPolicyMismatch(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	fd.inspectMutate = func(info *containerInfo, spec runSpec) {
		if spec.Labels["boxset.movieproof.role"] == "companion" {
			info.Mounts = append(info.Mounts, mountInfo{Type: "bind", Source: "/host", Destination: "/host", RW: true})
		}
	}
	code, _, errOut := supRun(t, supTestCfg(t, root, fd))
	if code == 0 || !strings.Contains(errOut, "movie.client.policy.mounts") {
		t.Fatalf("code=%d err=%q events=%v", code, errOut, fd.events)
	}
	cid := fd.roleID("companion")
	if cid == "" || eventIndex(fd.events, "start:"+cid) >= 0 {
		t.Fatalf("companion started despite policy mismatch: %v", fd.events)
	}
	// Verify-before-op: mismatched companion is retained, never started
	// or removed; the verified runner is still cleaned up.
	if fd.removed[cid] {
		t.Fatalf("mismatched companion must be retained, not removed: %v", fd.events)
	}
	if !fd.removed[fd.roleID("runner")] {
		t.Fatalf("verified runner not removed: %v", fd.events)
	}
}

func TestMovieSupervisorFrameReplay(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	fd.ackMutate = func(sent supFrame, ack *supFrame) {
		if sent.Kind == "payload" {
			ack.Seq = sent.Seq - 1
		}
	}
	code, _, errOut := supRun(t, supTestCfg(t, root, fd))
	if code == 0 || !strings.Contains(errOut, "movie.child.protocol.sequence") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	_, _, recs := supEvidence(t, root, "run_id="+supRunEvidenceID(t, root))
	var failSeq int64
	for _, r := range recs {
		if r.BoundaryID == "movie.child.protocol.sequence" {
			failSeq = r.Seq
		}
	}
	if failSeq == 0 {
		t.Fatalf("no sequence failure record in %v", recs)
	}
	found := false
	for _, r := range recs {
		if r.CleanupOf == failSeq && strings.HasPrefix(r.BoundaryID, "movie.client.") {
			found = true
		}
	}
	if !found {
		t.Fatalf("cleanup does not reference primary failure seq %d: %v", failSeq, recs)
	}
}

func TestMovieSupervisorCleanupUnknownPreservesPrimary(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	fd.ackMutate = func(sent supFrame, ack *supFrame) {
		if sent.Kind == "payload" {
			ack.Seq = sent.Seq - 1
		}
	}
	fd.forcePresent["companion"] = true
	code, _, errOut := supRun(t, supTestCfg(t, root, fd))
	if code == 0 || !strings.Contains(errOut, "movie.child.protocol.sequence") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	_, term, recs := supEvidence(t, root, "run_id="+supRunEvidenceID(t, root))
	if term.State != "failed" || term.CleanupStatus != "unknown" || term.PrimarySeq != 1 {
		t.Fatalf("terminal=%+v", term)
	}
	var failSeq int64
	for _, r := range recs {
		if r.BoundaryID == "movie.child.protocol.sequence" {
			failSeq = r.Seq
		}
		if r.PrimarySeq != 1 {
			t.Fatalf("primary overwritten by cleanup: %+v", r)
		}
	}
	if failSeq == 0 {
		t.Fatalf("primary failure record lost: %v", recs)
	}
	foundAbsent := false
	for _, r := range recs {
		if r.BoundaryID == "movie.client.absent.present" && r.CleanupOf == failSeq {
			foundAbsent = true
		}
	}
	if !foundAbsent {
		t.Fatalf("unknown cleanup not bound to primary: %v", recs)
	}
}

func TestMovieSupervisorEvidenceSyncRefusal(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	cfg := supTestCfg(t, root, fd)
	cfg.syncFile = func(*os.File) error { return errors.New("sync refused") }
	code, _, errOut := supRun(t, cfg)
	if code == 0 || !strings.Contains(errOut, "evidence") {
		t.Fatalf("code=%d err=%q", code, errOut)
	}
	if len(fd.events) != 0 {
		t.Fatalf("docker effects after sync refusal: %v", fd.events)
	}
}

func TestMovieSupervisorPayloadArchiveStrict(t *testing.T) {
	payload := supPayload()
	valid, err := canonicalArchive(payload)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(payload)
	digest := hex.EncodeToString(sum[:])
	if _, err := strictSingleMember(valid, movieproof.PayloadName, digest, int64(len(payload))); err != nil {
		t.Fatalf("canonical archive refused: %v", err)
	}
	makeTar := func(hdr *tar.Header, data []byte) []byte {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(data) > 0 {
			if _, err := tw.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	base := func() *tar.Header {
		return &tar.Header{
			Name: movieproof.PayloadName, Mode: 0o600, Uid: 1000, Gid: 1000,
			Size: int64(len(payload)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR,
			ModTime: time.Unix(0, 0).UTC(),
		}
	}
	if _, err := strictSingleMember(append(append([]byte(nil), valid...), []byte("garbage")...), movieproof.PayloadName, digest, int64(len(payload))); err == nil {
		t.Fatal("trailing garbage accepted")
	}
	if _, err := strictSingleMember(valid, movieproof.PayloadName, strings.Repeat("00", 32), int64(len(payload))); err == nil {
		t.Fatal("wrong digest accepted")
	}
	h := base()
	h.Typeflag = tar.TypeSymlink
	h.Linkname = "/etc/passwd"
	h.Size = 0
	if _, err := strictSingleMember(makeTar(h, nil), movieproof.PayloadName, digest, int64(len(payload))); err == nil {
		t.Fatal("symlink member accepted")
	}
	h = base()
	h.Name = "../movie.mp4"
	if _, err := strictSingleMember(makeTar(h, payload), movieproof.PayloadName, digest, int64(len(payload))); err == nil {
		t.Fatal("traversal name accepted")
	}
	h = base()
	h.Uid = 0
	if _, err := strictSingleMember(makeTar(h, payload), movieproof.PayloadName, digest, int64(len(payload))); err == nil {
		t.Fatal("wrong uid accepted")
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := 0; i < 2; i++ {
		hh := base()
		if i == 1 {
			hh.Name = "extra.txt"
		}
		if err := tw.WriteHeader(hh); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := strictSingleMember(buf.Bytes(), movieproof.PayloadName, digest, int64(len(payload))); err == nil {
		t.Fatal("extra member accepted")
	}
	_ = io.Discard
}

// --- Repair-wave mutants -------------------------------------------------------

func validRunnerInfo() containerInfo {
	return containerInfo{
		ID: strings.Repeat("a1", 32), Name: "/boxset-mp-runner",
		Labels:          map[string]string{"boxset.movieproof.run": "runid", "boxset.movieproof.role": "runner"},
		Image:           supRunnerImage,
		Cmdline:         supRunnerCmdline,
		Env:             map[string]string{"BOXSET_PROOF_CHALLENGE": "chal"},
		User:            "1000:1000",
		NetworkMode:     "none",
		CapDrop:         []string{"ALL"},
		NoNewPrivileges: true,
		LogType:         "none",
		Restart:         "no",
	}
}

func TestVerifyRunnerBranches(t *testing.T) {
	id := strings.Repeat("a1", 32)
	if leaf := verifyRunner(validRunnerInfo(), id, "boxset-mp-runner", "runid", "chal", supRunnerImage); leaf != "" {
		t.Fatalf("valid runner refused: %s", leaf)
	}
	cases := map[string]struct {
		mutate func(*containerInfo)
		want   string
	}{
		"full_id":    {func(i *containerInfo) { i.ID = strings.Repeat("b2", 32) }, "movie.runner.identity.full_id"},
		"name":       {func(i *containerInfo) { i.Name = "/other" }, "movie.runner.identity.name"},
		"label":      {func(i *containerInfo) { i.Labels["boxset.movieproof.role"] = "bogus" }, "movie.runner.identity.label"},
		"image":      {func(i *containerInfo) { i.Image = supRunnerImage + ":other" }, "movie.runner.identity.image"},
		"command":    {func(i *containerInfo) { i.Cmdline += " --extra" }, "movie.runner.identity.command"},
		"challenge":  {func(i *containerInfo) { i.Env["BOXSET_PROOF_CHALLENGE"] = "wrong" }, "movie.runner.identity.challenge"},
		"policy":     {func(i *containerInfo) { i.User = "0:0" }, "movie.runner.identity.policy"},
		"mounts":     {func(i *containerInfo) { i.Mounts = []mountInfo{{Type: "tmpfs", Destination: "/tmp/inbox"}} }, "movie.runner.identity.policy"},
		"ports":      {func(i *containerInfo) { i.Ports = 1 }, "movie.runner.identity.policy"},
		"privileged": {func(i *containerInfo) { i.Privileged = true }, "movie.runner.identity.policy"},
	}
	for name, tc := range cases {
		info := validRunnerInfo()
		tc.mutate(&info)
		if leaf := verifyRunner(info, id, "boxset-mp-runner", "runid", "chal", supRunnerImage); leaf != tc.want {
			t.Fatalf("%s leaf=%q, want %q", name, leaf, tc.want)
		}
	}
	// Pinned image ID: tag alone must not pass when an ID is expected.
	pinned := "sha256:" + strings.Repeat("c3", 32)
	if leaf := verifyRunner(validRunnerInfo(), id, "boxset-mp-runner", "runid", "chal", pinned); leaf != "movie.runner.identity.image" {
		t.Fatalf("pinned-id bypass leaf=%q", leaf)
	}
	info := validRunnerInfo()
	info.Image = pinned
	if leaf := verifyRunner(info, id, "boxset-mp-runner", "runid", "chal", pinned); leaf != "" {
		t.Fatalf("pinned-id valid refused: %s", leaf)
	}
}

func TestVerifyCompanionBranches(t *testing.T) {
	id := strings.Repeat("d4", 32)
	runner := strings.Repeat("e5", 32)
	img := movieproof.FixtureOrigin().ImageRef
	base := func() containerInfo {
		return containerInfo{
			ID: id, Name: "/boxset-mp-companion",
			Labels:          map[string]string{"boxset.movieproof.run": "runid", "boxset.movieproof.role": "companion"},
			Image:           "sha256:" + img[strings.LastIndex(img, "@sha256:")+8:],
			Cmdline:         "sh -c " + companionScript,
			User:            "1000:1000",
			NetworkMode:     "container:" + runner,
			CapDrop:         []string{"ALL"},
			NoNewPrivileges: true,
			LogType:         "none",
			Restart:         "no",
			Mounts:          []mountInfo{{Type: "tmpfs", Destination: "/tmp"}},
		}
	}
	if leaf := verifyCompanion(base(), id, "boxset-mp-companion", "runid", runner, img); leaf != "" {
		t.Fatalf("valid companion refused: %s", leaf)
	}
	cases := map[string]struct {
		mutate func(*containerInfo)
		want   string
	}{
		"namespace": {func(i *containerInfo) { i.NetworkMode = "none" }, "movie.client.policy.namespace"},
		"mounts": {func(i *containerInfo) {
			i.Mounts = append(i.Mounts, mountInfo{Type: "bind", Source: "/h", Destination: "/h"})
		}, "movie.client.policy.mounts"},
		"command": {func(i *containerInfo) { i.Cmdline = "qbittorrent-nox" }, "movie.client.identity.command"},
		"image":   {func(i *containerInfo) { i.Image = "other:latest" }, "movie.client.identity.image"},
		"label":   {func(i *containerInfo) { i.Labels["boxset.movieproof.role"] = "bogus" }, "movie.client.identity.label"},
		"user":    {func(i *containerInfo) { i.User = "0:0" }, "movie.client.policy.user"},
		"caps":    {func(i *containerInfo) { i.CapDrop = nil }, "movie.client.policy.caps"},
		"logging": {func(i *containerInfo) { i.LogType = "json-file" }, "movie.client.policy.logging"},
	}
	for name, tc := range cases {
		info := base()
		tc.mutate(&info)
		if leaf := verifyCompanion(info, id, "boxset-mp-companion", "runid", runner, img); leaf != tc.want {
			t.Fatalf("%s leaf=%q, want %q", name, leaf, tc.want)
		}
	}
}

func TestMovieSupervisorAckMutants(t *testing.T) {
	cases := map[string]struct {
		mutate func(sent supFrame, ack *supFrame)
		want   string
	}{
		"challenge": {func(_ supFrame, ack *supFrame) { ack.Challenge = strings.Repeat("ee", 32) }, "movie.child.protocol.decode"},
		"kind":      {func(sent supFrame, ack *supFrame) { ack.Kind = "checkpoint-ack"; _ = sent }, "movie.child.protocol.ack"},
		"receipt": {func(sent supFrame, ack *supFrame) {
			if sent.Kind == "payload" {
				ack.SHA256 = strings.Repeat("00", 32)
			}
		}, "movie.payload.import.receipt"},
	}
	for name, tc := range cases {
		root := t.TempDir()
		fd := newFakeDocker()
		fd.ackMutate = tc.mutate
		code, out, errOut := supRun(t, supTestCfg(t, root, fd))
		if code == 0 || !strings.Contains(errOut, tc.want) || strings.Contains(out, "supervisor_ok") {
			t.Fatalf("%s code=%d out=%q err=%q, want %s", name, code, out, errOut, tc.want)
		}
	}
}

func TestMovieSupervisorFrameWireCrossing(t *testing.T) {
	// Supervisor supFrame JSON must decode as the child-side
	// movieproof.ControlFrame strict shape and validate consecutively.
	chal := strings.Repeat("ab", 32)
	req := supFrame{Challenge: chal, Seq: 3, Kind: "payload", Name: movieproof.PayloadName, SHA256: strings.Repeat("cd", 32), Size: 42}
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var decoded movieproof.ControlFrame
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		t.Fatalf("child decode of supervisor frame: %v", err)
	}
	if decoded != req {
		t.Fatalf("wire mismatch: %+v != %+v", decoded, req)
	}
	if err := decoded.Validate(chal, 2); err != nil {
		t.Fatalf("consecutive validate: %v", err)
	}
	if err := decoded.Validate(chal, 1); err == nil {
		t.Fatal("sequence gap accepted by child validate")
	}
	if got := movieproof.ControlAckKind(decoded.Kind); got != "payload-receipt" {
		t.Fatalf("ack kind=%q", got)
	}
	ack := supFrame{Challenge: chal, Seq: 3, Kind: supAckKind("payload"), Name: req.Name, SHA256: req.SHA256, Size: req.Size}
	raw, _ = json.Marshal(ack)
	var ackDecoded movieproof.ControlFrame
	if err := json.Unmarshal(raw, &ackDecoded); err != nil {
		t.Fatal(err)
	}
	if ackDecoded.Kind != "payload-receipt" {
		t.Fatalf("ack wire kind=%q", ackDecoded.Kind)
	}
}

func TestMovieSupervisorTerminalPublishFailure(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	cfg := supTestCfg(t, root, fd)
	cfg.publishHook = func(name string) bool { return name == "terminal.json" }
	code, out, errOut := supRun(t, cfg)
	if code == 0 || strings.Contains(out, "supervisor_ok") || !strings.Contains(errOut, "movie.evidence.terminal.publish") {
		t.Fatalf("code=%d out=%q err=%q, want terminal publish refusal, never supervisor_ok", code, out, errOut)
	}
}

func TestMovieSupervisorEvidenceBadStillCleansUp(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	cfg := supTestCfg(t, root, fd)
	journalSyncs := 0
	cfg.syncFile = func(f *os.File) error {
		if filepath.Base(f.Name()) == "oneshot.jsonl" {
			journalSyncs++
			if journalSyncs > 2 {
				return errors.New("journal sync refused")
			}
		}
		return defaultSync(f)
	}
	code, _, errOut := supRun(t, cfg)
	if code == 0 || !strings.Contains(errOut, "evidence.journal.sync") {
		t.Fatalf("code=%d err=%q, want journal sync failure", code, errOut)
	}
	rid := fd.roleID("runner")
	if rid == "" || !fd.removed[rid] {
		t.Fatalf("runner cleanup skipped under evidenceBad: %v", fd.events)
	}
	if eventIndex(fd.events, "stop:"+rid) < 0 {
		t.Fatalf("runner stop not attempted under evidenceBad: %v", fd.events)
	}
}

func TestMovieSupervisorRunsRunnerByImageID(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	cfg := supTestCfg(t, root, fd)
	pinned := "sha256:" + strings.Repeat("f6", 32)
	cfg.runnerImageID = pinned
	code, _, errOut := supRun(t, cfg)
	if code != movieExitOK {
		t.Fatalf("code=%d err=%q events=%v", code, errOut, fd.events)
	}
	rid := fd.roleID("runner")
	if got := fd.specs[rid].Image; got != pinned {
		t.Fatalf("runner spec image=%q, want pinned ID %q (run-by-ID, not mutable tag)", got, pinned)
	}
}

func TestCapWriterBoundsDockerOutput(t *testing.T) {
	w := &capWriter{limit: 8}
	if _, err := w.Write([]byte("12345678")); err != nil {
		t.Fatal(err)
	}
	if w.over || w.buf.String() != "12345678" {
		t.Fatalf("at-limit write: over=%v buf=%q", w.over, w.buf.String())
	}
	if _, err := w.Write([]byte("overflow")); err != nil {
		t.Fatal(err)
	}
	if !w.over || w.buf.String() != "12345678" {
		t.Fatalf("over-cap write: over=%v buf=%q", w.over, w.buf.String())
	}
	// Single oversize write keeps exactly the capped prefix (sentinel
	// strings in the prefix remain matchable by Inspect).
	w2 := &capWriter{limit: 8}
	_, _ = w2.Write([]byte("no such object and more"))
	if !w2.over || w2.buf.String() != "no such " {
		t.Fatalf("oversize prefix: over=%v buf=%q", w2.over, w2.buf.String())
	}
}

// --- Wave-2b actual journey supervisor -------------------------------------

func TestMovieSupervisorActualJourney(t *testing.T) {
	root := t.TempDir()
	fd := newFakeDocker()
	payload := []byte("fake-proof-payload-actual")
	fd.cpOutData = payload
	var stages []movieproof.ChildStage
	tt := int64(1000)
	for _, st := range movieproof.ChildStages {
		stages = append(stages, movieproof.ChildStage{Stage: st, ClockDomain: movieproof.ProofDomain, StartNS: tt, EndNS: tt + 100, ElapsedNS: 100, Outcome: movieproof.OutcomeDone, Assistance: "scripted"})
		tt += 100
	}
	report := movieproof.ChildReport{
		Stages: stages,
		Bridge: movieproof.BridgeReceipt{
			ClockDomain: movieproof.ProofDomain, TCompleteNS: 1000, TImportingNS: 1500, BridgeNS: 500,
			PayloadSHA256: movieproof.Digest(payload), PayloadSize: int64(len(payload)), SampleCount: 1, Outcome: movieproof.OutcomeDone,
		},
		Absent: []string{"sse_correction"},
	}
	raw, err := movieproof.Encode(report)
	if err != nil {
		t.Fatal(err)
	}
	var comps []supFrame
	for _, id := range movieproof.ComponentIDs[:8] {
		comps = append(comps, supFrame{Kind: "component", Component: id})
	}
	fd.script = [][]supFrame{
		{{Kind: "readiness-ack"}},
		{{Kind: "checkpoint-ack"}},
		append([]supFrame{{Kind: "journey-start-ack"}}, append(comps, supFrame{Kind: "payload-ready", Name: movieproof.PayloadName, Size: int64(len(payload))})...),
		{{Kind: "payload-receipt"}, {Kind: "done", Data: strings.TrimSpace(string(raw))}},
		{{Kind: "final-ack"}},
	}
	cfg := supTestCfg(t, root, fd)
	cfg.actual = true
	code, out, errOut := supRun(t, cfg)
	if code != movieExitOK || !strings.Contains(out, "supervisor_ok origin=actual") {
		t.Fatalf("code=%d out=%q err=%q events=%v", code, out, errOut, fd.events)
	}
	dir, term, _ := supEvidence(t, root, out)
	if term.Mode != movieproof.ModeActual || term.State != "completed" {
		t.Fatalf("terminal=%+v", term)
	}
	if term.Origin.RunnerID != fd.roleID("runner") || term.Origin.CompanionID != fd.roleID("companion") {
		t.Fatalf("origin ids runner=%q companion=%q want %q/%q", term.Origin.RunnerID, term.Origin.CompanionID, fd.roleID("runner"), fd.roleID("companion"))
	}
	if movieproof.IsFixtureOrigin(term.Origin) {
		t.Fatalf("actual origin trips fixture barrier: %+v", term.Origin)
	}
	journey, err := movieproof.DecodeJourney(mustRead(t, filepath.Join(dir, "journey.log")))
	if err != nil {
		t.Fatalf("journey: %v", err)
	}
	if err := movieproof.Acceptance(journey); err != nil {
		t.Fatalf("acceptance: %v", err)
	}
	if journey.Bridge.PayloadSHA256 != movieproof.Digest(payload) {
		t.Fatalf("bridge sha = %s", journey.Bridge.PayloadSHA256)
	}
	mut := func(name string, fn func(j *movieproof.Journey)) {
		j := journey
		j.Components = append([]movieproof.ComponentTiming(nil), journey.Components...)
		j.Gaps = append([]movieproof.GapTiming(nil), journey.Gaps...)
		j.ChildStages = append([]movieproof.ChildStage(nil), journey.ChildStages...)
		fn(&j)
		if err := movieproof.Acceptance(j); err == nil {
			t.Fatalf("mutant %s accepted", name)
		}
	}
	mut("missing-component", func(j *movieproof.Journey) { j.Components[3].Outcome = "blocked" })
	mut("overlap", func(j *movieproof.Journey) { j.Components[2].StartNS = j.Components[1].StartNS })
	mut("gap-omission", func(j *movieproof.Journey) { j.Gaps = append(j.Gaps[:2], j.Gaps[3:]...) })
	mut("wrong-domain", func(j *movieproof.Journey) { j.Components[0].ClockDomain = movieproof.ProofDomain })
	mut("bridge-over-5s", func(j *movieproof.Journey) {
		j.Bridge.TImportingNS += movieproof.MaxBridgeNS + 1
		j.Bridge.BridgeNS = j.Bridge.TImportingNS - j.Bridge.TCompleteNS
	})
	mut("missing-report-stage", func(j *movieproof.Journey) { j.ChildStages = j.ChildStages[:4] })
}
