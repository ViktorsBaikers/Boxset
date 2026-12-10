package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
