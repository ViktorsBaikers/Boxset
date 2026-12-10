// Retained movie-loop readers and fixture export for scripts/movie-proof.sh.
// Fixed read-only dispatch: check-journey / check-loop validate one retained
// original through the sole internal/movieproof codec and never write, build
// or invoke providers. "run" is the separately authorized acquisition entry;
// in this helper it always refuses (MP-RUN is root-gated, never offline).
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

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

// probe-check (K02/H09): symlink-resolved testdata/import input, whole-input
// playlist sniff before exec, pinned asset hashed and exec'd via its one
// open fd (/dev/fd/3), input probed over inherited fd (/dev/fd/4).
const (
	probeMaxInput  = 1 << 20
	probeMaxAsset  = 512 << 20
	probeOutCap    = 64 << 10
	probePinPath   = "internal/proof/ffprobe.pin"
	probeTimeout   = 30 * time.Second
	movieExitProbe = 5
)

type ffprobePin struct{ path, version, sha256 string }

func runProbeCheck(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		_, _ = fmt.Fprintln(stderr, "movieproof: usage")
		return movieExitUsage
	}
	return probeCheck(probePinPath, args[0], stdout, stderr)
}

func probeRefuse(stderr io.Writer, token string) int {
	_, _ = fmt.Fprintf(stderr, "movieproof: %s\n", token)
	return movieExitProbe
}

func parseFFprobePin(data []byte) (ffprobePin, bool) {
	var p ffprobePin
	s := strings.TrimSuffix(string(data), "\n")
	if s == "" || strings.ContainsRune(s, '\r') {
		return p, false
	}
	lines := strings.Split(s, "\n")
	if len(lines) != 3 {
		return p, false
	}
	seen := map[string]bool{}
	for _, ln := range lines {
		k, v, ok := strings.Cut(ln, "=")
		if !ok || v == "" || strings.ContainsAny(v, " \t=") || seen[k] {
			return p, false
		}
		seen[k] = true
		switch k {
		case "path":
			if !filepath.IsAbs(v) {
				return p, false
			}
			p.path = v
		case "version":
			p.version = v
		case "sha256":
			if len(v) != 64 {
				return p, false
			}
			for _, c := range v {
				if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
					return p, false
				}
			}
			p.sha256 = v
		default:
			return p, false
		}
	}
	return p, p.path != "" && p.version != "" && p.sha256 != ""
}

// sniffPlaylist scans the whole input (already capped at probeMaxInput):
// case-insensitive <mpd or #EXTM3U anywhere, or an ffconcat document.
func sniffPlaylist(full []byte) bool {
	lower := bytes.ToLower(full)
	if bytes.Contains(lower, []byte("<mpd")) || bytes.Contains(lower, []byte("#extm3u")) {
		return true
	}
	b := bytes.TrimPrefix(full, []byte{0xef, 0xbb, 0xbf})
	b = bytes.TrimLeft(b, " \t\r\n")
	return bytes.HasPrefix(b, []byte("ffconcat"))
}

type cappedBuffer struct {
	buf      bytes.Buffer
	overflow bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() >= probeOutCap {
		c.overflow = true
		return len(p), nil
	}
	if len(p) > probeOutCap-c.buf.Len() {
		c.buf.Write(p[:probeOutCap-c.buf.Len()])
		c.overflow = true
		return len(p), nil
	}
	return c.buf.Write(p)
}

// probeExecFD execs the already-open asset fd as /dev/fd/3 (no pathname
// re-exec); extra files follow as fd 4,5,… Seek both to 0 beforehand.
func probeExecFD(asset *os.File, args []string, extras []*os.File) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), probeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/dev/fd/3", args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "TZ=UTC", "LANG=C"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	var out cappedBuffer
	cmd.Stdout = &out
	cmd.Stderr = &cappedBuffer{}
	cmd.ExtraFiles = append([]*os.File{asset}, extras...)
	if err := cmd.Run(); err != nil || out.overflow {
		return nil, false
	}
	return out.buf.Bytes(), true
}

func insideDir(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func probeCheck(pinPath, arg string, stdout, stderr io.Writer) int {
	cwd, err := os.Getwd()
	if err != nil {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	dir := filepath.Join(root, "testdata", "import")
	resDir, err := filepath.EvalSymlinks(dir)
	if err != nil || resDir != dir {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	p := arg
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	p = filepath.Clean(p)
	if !insideDir(dir, p) {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	if lst, lerr := os.Lstat(p); lerr != nil || lst.Mode()&os.ModeSymlink != 0 {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	resP, err := filepath.EvalSymlinks(p)
	if err != nil || !insideDir(resDir, resP) {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	// Open the resolved path (no swap-symlink TOCTOU); O_NONBLOCK first so
	// a FIFO cannot hang the open; regular check next.
	f, err := os.OpenFile(resP, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > probeMaxInput {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	if err := syscall.SetNonblock(int(f.Fd()), false); err != nil {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	full, err := io.ReadAll(io.LimitReader(f, probeMaxInput+1))
	if err != nil || len(full) > probeMaxInput {
		return probeRefuse(stderr, "probe_path_rejected")
	}
	if sniffPlaylist(full) {
		return probeRefuse(stderr, "playlist_rejected")
	}
	// Pin verified (capped read) before any asset exec.
	pf, err := os.Open(pinPath)
	if err != nil {
		if os.IsNotExist(err) {
			return probeRefuse(stderr, "ffprobe_pin_missing")
		}
		return probeRefuse(stderr, "ffprobe_pin_malformed")
	}
	pinData, rerr := io.ReadAll(io.LimitReader(pf, 4097))
	_ = pf.Close()
	if rerr != nil || len(pinData) > 4096 {
		return probeRefuse(stderr, "ffprobe_pin_malformed")
	}
	pin, ok := parseFFprobePin(pinData)
	if !ok {
		return probeRefuse(stderr, "ffprobe_pin_malformed")
	}
	// Asset opened once; hashed, versioned and probed via the same fd.
	af, err := os.Open(pin.path)
	if err != nil {
		return probeRefuse(stderr, "ffprobe_asset_missing")
	}
	defer func() { _ = af.Close() }()
	ast, err := af.Stat()
	if err != nil || !ast.Mode().IsRegular() {
		return probeRefuse(stderr, "ffprobe_asset_missing")
	}
	if ast.Size() > probeMaxAsset || ast.Mode().Perm()&0o111 == 0 {
		return probeRefuse(stderr, "ffprobe_asset_mismatch")
	}
	h := sha256.New()
	nHash, herr := io.Copy(h, io.LimitReader(af, probeMaxAsset+1))
	if herr != nil || nHash > probeMaxAsset || hex.EncodeToString(h.Sum(nil)) != pin.sha256 {
		return probeRefuse(stderr, "ffprobe_asset_mismatch")
	}
	if _, err := af.Seek(0, io.SeekStart); err != nil {
		return probeRefuse(stderr, "ffprobe_asset_mismatch")
	}
	vout, vok := probeExecFD(af, []string{"-version"}, nil)
	ver := ""
	if vok {
		if fields := strings.Fields(string(vout)); len(fields) >= 3 && fields[0] == "ffprobe" && fields[1] == "version" {
			ver = fields[2]
		}
	}
	if ver != pin.version {
		return probeRefuse(stderr, "ffprobe_asset_mismatch")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return probeRefuse(stderr, "invalid_media")
	}
	if _, err := af.Seek(0, io.SeekStart); err != nil {
		return probeRefuse(stderr, "invalid_media")
	}
	out, pok := probeExecFD(af, []string{
		"-v", "error", "-protocol_whitelist", "file",
		"-show_entries", "format=format_name", "-of", "default=noprint_wrappers=1",
		"/dev/fd/4",
	}, []*os.File{f})
	if !pok {
		return probeRefuse(stderr, "invalid_media")
	}
	format := ""
	for _, ln := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(ln, "format_name=") {
			if format != "" {
				return probeRefuse(stderr, "invalid_media")
			}
			format = strings.TrimPrefix(ln, "format_name=")
		}
	}
	if format == "" {
		return probeRefuse(stderr, "invalid_media")
	}
	for _, c := range format {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != ',' && c != '/' && c != '-' {
			return probeRefuse(stderr, "invalid_media")
		}
	}
	if probeFormatDenied(format) {
		return probeRefuse(stderr, "playlist_rejected")
	}
	_, _ = fmt.Fprintf(stdout, "movieproof probe ok format=%s\n", format)
	return movieExitOK
}

// probeFormatDenied is the post-exec defense-in-depth denylist: a probed
// playlist-family format is never probe-ok even if sniffing missed it.
func probeFormatDenied(format string) bool {
	for _, tok := range strings.Split(format, ",") {
		switch tok {
		case "dash", "hls", "concat", "sdp":
			return true
		}
	}
	return false
}
