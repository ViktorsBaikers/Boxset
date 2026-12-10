// Retained movie-loop readers and fixture export for scripts/movie-proof.sh.
// Fixed read-only dispatch: check-journey / check-loop validate one retained
// original through the sole internal/movieproof codec and never write, build
// or invoke providers. "run" is the separately authorized acquisition entry;
// in this helper it always refuses (MP-RUN is root-gated, never offline).
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
)

const (
	movieExitOK        = 0
	movieExitUsage     = 2
	movieExitFixture   = 3
	movieExitInvalid   = 4
	movieExitAdmission = 9
)

func runMovie(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "movieproof: usage") // the exit status is the report
		return movieExitUsage
	}
	switch args[0] {
	case "run":
		if len(args) != 1 {
			return movieExitUsage
		}
		_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
		return movieExitAdmission
	case "export-fixture":
		if len(args) != 2 {
			return movieExitUsage
		}
		return movieExportFixture(args[1], stdout, stderr)
	case "check-journey", "check-loop":
		if len(args) != 3 || !movieproof.ValidRunID(args[2]) {
			_, _ = fmt.Fprintln(stderr, "movieproof: usage") // the exit status is the report
			return movieExitUsage
		}
		return movieCheck(args[0], args[1], args[2], stdout, stderr)
	default:
		_, _ = fmt.Fprintln(stderr, "movieproof: usage") // the exit status is the report
		return movieExitUsage
	}
}

func movieExportFixture(dest string, stdout, stderr io.Writer) int {
	identity, journal, journey, terminal, err := movieproof.FixtureSet()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "movieproof: invalid") // the exit status is the report
		return movieExitInvalid
	}
	dir := filepath.Join(dest, movieproof.FixtureRunID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		_, _ = fmt.Fprintln(stderr, "movieproof: invalid") // the exit status is the report
		return movieExitInvalid
	}
	files := map[string][]byte{
		"identity.json": identity, "oneshot.jsonl": journal,
		"journey.log": journey, "terminal.json": terminal,
	}
	for name, data := range files {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			_, _ = fmt.Fprintln(stderr, "movieproof: invalid") // the exit status is the report
			return movieExitInvalid
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "lock"), []byte("movieproof\n"), 0o600); err != nil {
		_, _ = fmt.Fprintln(stderr, "movieproof: invalid") // the exit status is the report
		return movieExitInvalid
	}
	_, _ = fmt.Fprintf(stdout, "movieproof fixture %s\n", movieproof.FixtureRunID) // the exit status is the report
	return movieExitOK
}

func readBoundedFile(dir, name string, cap int64) ([]byte, error) {
	p := filepath.Join(dir, name)
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // read-only cleanup
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0 || st.Size() > cap || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, fmt.Errorf("shape")
	}
	if st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("mode")
	}
	data := make([]byte, 0, st.Size()+1)
	buf := make([]byte, 4096)
	for {
		n, rerr := f.Read(buf)
		data = append(data, buf[:n]...)
		if int64(len(data)) > cap {
			return nil, fmt.Errorf("cap")
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	return data, nil
}

func movieCheck(mode, root, id string, stdout, stderr io.Writer) int {
	refuse := func(code int, word string) int {
		_, _ = fmt.Fprintf(stderr, "movieproof: %s\n", word) // the exit status is the report
		return code
	}
	dir := filepath.Join(root, "docs", "spikes", "movie-proof", id)
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || st.Mode().Perm()&0o077 != 0 {
		return refuse(movieExitInvalid, "invalid")
	}
	// No uncommitted part may survive a successful verdict.
	entries, err := os.ReadDir(dir)
	if err != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			return refuse(movieExitInvalid, "invalid")
		}
	}
	lockF, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	defer func() { _ = lockF.Close() }() // read-only cleanup
	lst, err := lockF.Stat()
	if err != nil || !lst.Mode().IsRegular() || lst.Size() > 256 || lst.Mode().Perm()&0o077 != 0 || lst.Sys().(*syscall.Stat_t).Nlink != 1 {
		return refuse(movieExitInvalid, "invalid")
	}
	if err := syscall.Flock(int(lockF.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	defer func() { _ = syscall.Flock(int(lockF.Fd()), syscall.LOCK_UN) }()

	identityRaw, err1 := readBoundedFile(dir, "identity.json", movieproof.MaxIdentity)
	journalRaw, err2 := readBoundedFile(dir, "oneshot.jsonl", movieproof.MaxJournal)
	journeyRaw, err3 := readBoundedFile(dir, "journey.log", movieproof.MaxJourney)
	terminalRaw, err4 := readBoundedFile(dir, "terminal.json", movieproof.MaxTerminal)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	total := int64(len(identityRaw) + len(journalRaw) + len(journeyRaw) + len(terminalRaw))
	if total > movieproof.MaxAggregate {
		return refuse(movieExitInvalid, "invalid")
	}
	identity, err := movieproof.DecodeIdentity(identityRaw)
	if err != nil || identity.RunID != id {
		return refuse(movieExitInvalid, "invalid")
	}
	journey, err := movieproof.DecodeJourney(journeyRaw)
	if err != nil || journey.RunID != id || journey.Challenge != identity.Challenge {
		return refuse(movieExitInvalid, "invalid")
	}
	records, err := movieproof.DecodeJournal(journalRaw)
	if err != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	terminal, err := movieproof.DecodeTerminal(terminalRaw)
	if err != nil || terminal.RunID != id {
		return refuse(movieExitInvalid, "invalid")
	}
	if terminal.IdentitySHA256 != movieproof.Digest(identityRaw) ||
		terminal.JournalSHA256 != movieproof.Digest(journalRaw) ||
		terminal.JourneySHA256 != movieproof.Digest(journeyRaw) ||
		terminal.JourneyBytes != int64(len(journeyRaw)) ||
		terminal.IdentityBytes != int64(len(identityRaw)) {
		return refuse(movieExitInvalid, "invalid")
	}
	if terminal.Origin != identity.Origin {
		return refuse(movieExitInvalid, "invalid")
	}
	if int64(len(records)) != terminal.JournalRecords {
		return refuse(movieExitInvalid, "invalid")
	}
	primarySeen := false
	for i, r := range records {
		if r.PrimarySeq != terminal.PrimarySeq {
			return refuse(movieExitInvalid, "invalid")
		}
		if r.CleanupOf != 0 {
			found := false
			for _, earlier := range records[:i] {
				if earlier.Seq == r.CleanupOf {
					found = true
				}
			}
			if !found {
				return refuse(movieExitInvalid, "invalid")
			}
		}
		if r.Seq == terminal.PrimarySeq {
			primarySeen = true
		}
	}
	if !primarySeen {
		return refuse(movieExitInvalid, "invalid")
	}
	// Origin barrier: content-based, never mode-string-only. Fixture
	// mechanics never print a native GATE, even relabeled actual.
	// These readers prove custody-trusted form and hash-binding only
	// (0600/0700 same-owner custody, manifest-bound hashes), NOT execution
	// provenance: a fully synthetic coherent set passes form checks by
	// design (test fixture) and must never be cited as MP-RUN or original-
	// loop evidence. A supervisor-held signature is future MP-RUN work.
	if identity.Mode != movieproof.ModeActual || terminal.Mode != movieproof.ModeActual ||
		movieproof.IsFixtureIdentity(identity) || movieproof.IsFixtureOrigin(terminal.Origin) {
		return refuse(movieExitFixture, "fixture_origin")
	}
	// Shell-passed manifest binding: helper/source hashes were verified by
	// movie-proof.sh against the actual helper/codec files; map binds this
	// binary's finite emit map.
	helperSHA := os.Getenv("BOXSET_MOVIEPROOF_HELPER_SHA256")
	sourceSHA := os.Getenv("BOXSET_MOVIEPROOF_SOURCE_SHA256")
	if helperSHA == "" || sourceSHA == "" ||
		identity.Origin.HelperSHA256 != helperSHA ||
		identity.Origin.SourceSHA256 != sourceSHA ||
		identity.Origin.MapSHA256 != movieproof.MapDigest() {
		return refuse(movieExitFixture, "fixture_origin")
	}
	gate := "AC-022"
	if mode == "check-loop" {
		gate = "AC-023"
	}
	if err := movieproof.SuccessTerminal(terminal); err != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	if err := movieproof.Acceptance(journey); err != nil {
		return refuse(movieExitInvalid, "invalid")
	}
	_, _ = fmt.Fprintf(stdout, "movieproof actual %s %s GATE\n", id, gate) // the exit status is the report
	return movieExitOK
}
