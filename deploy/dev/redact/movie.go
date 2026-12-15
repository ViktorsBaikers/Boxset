// Retained movie-loop readers, fixture export and the wave-2a fixture
// supervisor for scripts/movie-proof.sh.
// Fixed read-only dispatch: check-journey / check-loop validate one retained
// original through the sole internal/movieproof codec and never write, build
// or invoke providers. "run <root>" is the FIXTURE-origin supervisor
// lifecycle (control-only child, disposable loopback containers); it only
// runs behind the shell admission gate (BOXSET_MOVIEPROOF_ADMITTED=1) and
// always publishes fixture origin, so readers keep refusing GATE. The
// actual-origin MP-RUN loop remains root-gated wave-2b work.
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/movieproof"
)

const (
	movieExitOK         = 0
	movieExitSupervisor = 1
	movieExitUsage      = 2
	movieExitFixture    = 3
	movieExitInvalid    = 4
	movieExitAdmission  = 9
)

func runMovie(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "movieproof: usage") // the exit status is the report
		return movieExitUsage
	}
	switch args[0] {
	case "run":
		// Wave-1 admission gate is retained in the helper: without the
		// shell's post-admission marker (and manifest-bound hashes) the
		// terminal refusal is unchanged, exit 9 admission_required.
		if os.Getenv("BOXSET_MOVIEPROOF_ADMITTED") != "1" {
			_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
			return movieExitAdmission
		}
		if len(args) != 2 {
			return movieExitUsage
		}
		return movieRunSupervisor(args[1], stdout, stderr)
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

// --- Wave-2a fixture supervisor -------------------------------------------------
// CONTROL-ONLY lifecycle: disposable scratch runner (proof binary as PID1
// hold, child control over docker exec) + qBit companion in the runner's
// network namespace. Origin is fixture by construction; publication goes
// through the same retained-artifact path the readers consume, and readers
// keep refusing GATE on fixture origin. No MP-RUN/actual-loop claim.

// supFrame aliases the sole codec-owned ControlFrame (internal/movieproof);
// there is exactly one wire definition.
type supFrame = movieproof.ControlFrame

var supAckKind = movieproof.ControlAckKind

type runSpec struct {
	Name       string
	Labels     map[string]string
	Image      string
	User       string
	Network    string
	Env        map[string]string
	Tmpfs      []string
	Mounts     []string
	Entrypoint string
	Cmd        []string
}

type mountInfo struct {
	Type, Source, Destination string
	RW                        bool
}

type containerInfo struct {
	ID, Name, Image, User, NetworkMode, LogType, Restart, State, Cmdline string
	Labels                                                               map[string]string
	Env                                                                  map[string]string
	CapDrop                                                              []string
	Privileged, NoNewPrivileges                                          bool
	Ports                                                                int
	Mounts                                                               []mountInfo
}

type childSession interface {
	Send(supFrame) error
	Recv() (supFrame, error)
	Close() error
	Wait() error
}

type dockerSeam interface {
	Run(ctx context.Context, spec runSpec) (string, error)
	Create(ctx context.Context, spec runSpec) (string, error)
	Inspect(ctx context.Context, id string) (containerInfo, error)
	Start(ctx context.Context, id string) error
	Cp(ctx context.Context, id, hostSrc, dst string) error
	CpOut(ctx context.Context, id, containerPath, hostDst string) error
	Exec(ctx context.Context, id string, stdin []byte, args ...string) (string, int, error)
	ExecSession(ctx context.Context, id string, env map[string]string, args ...string) (childSession, error)
	Stop(ctx context.Context, id string, grace int) error
	Kill(ctx context.Context, id string) error
	Rm(ctx context.Context, id string) error
}

// realDocker drives the host docker CLI by exact container ID only.
type realDocker struct {
	bin    string
	cfgDir string
}

func newRealDocker() (*realDocker, error) {
	bin, err := exec.LookPath("docker")
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "movieproof-docker-cfg-*")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	return &realDocker{bin: bin, cfgDir: dir}, nil
}

func (d *realDocker) close() { _ = os.RemoveAll(d.cfgDir) }

func (d *realDocker) env() []string {
	return []string{"PATH=" + os.Getenv("PATH"), "DOCKER_CONFIG=" + d.cfgDir}
}

// errNotFound distinguishes "no such container" inspect errors from other
// inspect failures: only errNotFound counts as proven absence.
var errNotFound = errors.New("docker: no such object")

// errOutputTooLarge refuses docker output over the 1MiB cap. The capped
// prefix is still returned so callers can run sentinel matching on it;
// inspect JSON is far below the cap by construction, and over-cap is a
// docker error — never proven absence.
var errOutputTooLarge = errors.New("docker: output too large")

const dockerOutCap = 1 << 20

type capWriter struct {
	buf   bytes.Buffer
	limit int
	over  bool
}

func (w *capWriter) Write(p []byte) (int, error) {
	if w.over {
		return len(p), nil
	}
	if w.buf.Len()+len(p) > w.limit {
		if rem := w.limit - w.buf.Len(); rem > 0 {
			w.buf.Write(p[:rem])
		}
		w.over = true
		return len(p), nil
	}
	return w.buf.Write(p)
}

func (d *realDocker) out(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, d.bin, args...)
	cmd.Env = d.env()
	w := &capWriter{limit: dockerOutCap}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	if w.over {
		return w.buf.String(), fmt.Errorf("%w: docker %s", errOutputTooLarge, args[0])
	}
	if err != nil {
		return w.buf.String(), fmt.Errorf("docker %s: %w", args[0], err)
	}
	return w.buf.String(), nil
}

func specArgs(verb string, spec runSpec) []string {
	args := []string{verb}
	if verb == "run" {
		args = append(args, "-d")
	}
	args = append(args, "--name", spec.Name, "--network", spec.Network, "--user", spec.User,
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--log-driver", "none", "--restart", "no")
	keys := make([]string, 0, len(spec.Labels))
	for k := range spec.Labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "--label", k+"="+spec.Labels[k])
	}
	for _, t := range spec.Tmpfs {
		args = append(args, "--tmpfs", t)
	}
	for _, m := range spec.Mounts {
		args = append(args, "--mount", m)
	}
	ek := make([]string, 0, len(spec.Env))
	for k := range spec.Env {
		ek = append(ek, k)
	}
	sort.Strings(ek)
	for _, k := range ek {
		args = append(args, "-e", k+"="+spec.Env[k])
	}
	if spec.Entrypoint != "" {
		args = append(args, "--entrypoint", spec.Entrypoint)
	}
	args = append(args, spec.Image)
	return append(args, spec.Cmd...)
}

func (d *realDocker) Run(ctx context.Context, spec runSpec) (string, error) {
	out, err := d.out(ctx, specArgs("run", spec)...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

func (d *realDocker) Create(ctx context.Context, spec runSpec) (string, error) {
	out, err := d.out(ctx, specArgs("create", spec)...)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(out), nil
}

type inspectJSON struct {
	ID string `json:"Id"`
	// Image is the top-level actual image ID (sha256:...); Config.Image is
	// merely the ref string used at run time. Verification pins the ID.
	Image  string `json:"Image"`
	Name   string `json:"Name"`
	Config struct {
		Image      string            `json:"Image"`
		User       string            `json:"User"`
		Labels     map[string]string `json:"Labels"`
		Env        []string          `json:"Env"`
		Cmd        []string          `json:"Cmd"`
		Entrypoint []string          `json:"Entrypoint"`
	} `json:"Config"`
	HostConfig struct {
		NetworkMode string   `json:"NetworkMode"`
		Privileged  bool     `json:"Privileged"`
		CapDrop     []string `json:"CapDrop"`
		SecurityOpt []string `json:"SecurityOpt"`
		LogConfig   struct {
			Type string `json:"Type"`
		} `json:"LogConfig"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
		PortBindings map[string]any    `json:"PortBindings"`
		Tmpfs        map[string]string `json:"Tmpfs"`
	} `json:"HostConfig"`
	Mounts []struct {
		Type        string `json:"Type"`
		Source      string `json:"Source"`
		Destination string `json:"Destination"`
		RW          bool   `json:"RW"`
	} `json:"Mounts"`
	State struct {
		Status string `json:"Status"`
	} `json:"State"`
}

func (d *realDocker) Inspect(ctx context.Context, id string) (containerInfo, error) {
	var info containerInfo
	out, err := d.out(ctx, "inspect", id)
	if err != nil {
		if strings.Contains(strings.ToLower(out), "no such object") {
			return info, errNotFound
		}
		return info, err
	}
	var arr []inspectJSON
	if err := json.Unmarshal([]byte(out), &arr); err != nil || len(arr) != 1 {
		return info, fmt.Errorf("inspect shape")
	}
	j := arr[0]
	info = containerInfo{
		ID: j.ID, Name: j.Name, Image: j.Image, User: j.Config.User,
		NetworkMode: j.HostConfig.NetworkMode, Privileged: j.HostConfig.Privileged,
		CapDrop: j.HostConfig.CapDrop, LogType: j.HostConfig.LogConfig.Type,
		Restart: j.HostConfig.RestartPolicy.Name, State: j.State.Status,
		Labels: j.Config.Labels, Ports: len(j.HostConfig.PortBindings),
	}
	info.Env = map[string]string{}
	for _, kv := range j.Config.Env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			info.Env[k] = v
		}
	}
	for _, s := range j.HostConfig.SecurityOpt {
		if strings.Contains(s, "no-new-privileges") {
			info.NoNewPrivileges = true
		}
	}
	info.Cmdline = strings.Join(append(append([]string{}, j.Config.Entrypoint...), j.Config.Cmd...), " ")
	for _, m := range j.Mounts {
		info.Mounts = append(info.Mounts, mountInfo{Type: m.Type, Source: m.Source, Destination: m.Destination, RW: m.RW})
	}
	// Tmpfs mounts may not appear in .Mounts (empirically empty for a
	// scratch runner); HostConfig.Tmpfs is authoritative for them.
	seen := map[string]bool{}
	for _, m := range info.Mounts {
		seen[m.Type+":"+m.Destination] = true
	}
	for dest := range j.HostConfig.Tmpfs {
		if !seen["tmpfs:"+dest] {
			info.Mounts = append(info.Mounts, mountInfo{Type: "tmpfs", Destination: dest})
		}
	}
	return info, nil
}

func (d *realDocker) Start(ctx context.Context, id string) error {
	_, err := d.out(ctx, "start", id)
	return err
}

func (d *realDocker) Cp(ctx context.Context, id, hostSrc, dst string) error {
	_, err := d.out(ctx, "cp", hostSrc, id+":"+dst)
	return err
}

// CpOut streams one container file to the host via docker exec cat: docker cp
// cannot see files under tmpfs mounts (the companion's /tmp), while exec
// runs inside the mount namespace. Output is bounded to the payload cap+1
// so an oversize file fails the caller's shape check, not the host disk.
func (d *realDocker) CpOut(ctx context.Context, id, containerPath, hostDst string) error {
	f, err := os.OpenFile(hostDst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, d.bin, "exec", id, "cat", containerPath)
	cmd.Env = d.env()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = f.Close()
		return err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = f.Close()
		return err
	}
	_, copyErr := io.Copy(f, io.LimitReader(stdout, movieproof.MaxPayloadBytes+1))
	closeErr := f.Close()
	if copyErr == nil {
		copyErr = cmd.Wait()
	} else {
		_ = cmd.Wait()
	}
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func (d *realDocker) Exec(ctx context.Context, id string, stdin []byte, args ...string) (string, int, error) {
	cmd := exec.CommandContext(ctx, d.bin, append([]string{"exec", "-i", id}, args...)...)
	cmd.Env = d.env()
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return nil
	}
	cmd.WaitDelay = 5 * time.Second
	w := &capWriter{limit: dockerOutCap}
	cmd.Stdout = w
	cmd.Stderr = w
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			return "", -1, err
		}
	}
	out := w.buf.String()
	if len(out) > 64<<10 {
		out = out[:64<<10]
	}
	return out, code, nil
}

type realSession struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	scanner *bufio.Scanner
	closed  bool
}

func (d *realDocker) ExecSession(ctx context.Context, id string, env map[string]string, args ...string) (childSession, error) {
	ea := []string{"exec", "-i"}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		ea = append(ea, "-e", k+"="+env[k])
	}
	ea = append(ea, id)
	cmd := exec.CommandContext(ctx, d.bin, append(ea, args...)...)
	cmd.Env = d.env()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 8192), 8192) // capped pre-read: oversize ack line refuses
	return &realSession{cmd: cmd, stdin: stdin, scanner: sc}, nil
}

func (s *realSession) Send(f supFrame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	_, err = s.stdin.Write(append(b, '\n'))
	return err
}

func (s *realSession) Recv() (supFrame, error) {
	var f supFrame
	if !s.scanner.Scan() {
		if err := s.scanner.Err(); err != nil {
			return f, err
		}
		return f, io.EOF
	}
	if err := json.Unmarshal(s.scanner.Bytes(), &f); err != nil {
		return f, err
	}
	return f, nil
}

func (s *realSession) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.stdin.Close()
}

func (s *realSession) Wait() error {
	_ = s.Close()
	return s.cmd.Wait()
}

func (d *realDocker) Stop(ctx context.Context, id string, grace int) error {
	_, err := d.out(ctx, "stop", "-t", fmt.Sprint(grace), id)
	return err
}

func (d *realDocker) Kill(ctx context.Context, id string) error {
	_, err := d.out(ctx, "kill", id)
	return err
}

func (d *realDocker) Rm(ctx context.Context, id string) error {
	_, err := d.out(ctx, "rm", "-f", id)
	return err
}

// strictSingleMember parses exactly one canonical regular member: fixed
// name, uid/gid 1000, mode 0600, USTAR, exact size and digest, no extra
// member and no trailing data. Anything else refuses.
func strictSingleMember(data []byte, name, sha string, size int64) ([]byte, error) {
	tr := tar.NewReader(bytes.NewReader(data))
	hdr, err := tr.Next()
	if err != nil || hdr == nil {
		return nil, fmt.Errorf("archive: no member")
	}
	if hdr.Name != name || hdr.Typeflag != tar.TypeReg || hdr.Format != tar.FormatUSTAR ||
		hdr.Uid != 1000 || hdr.Gid != 1000 || hdr.Mode != 0o600 || hdr.Linkname != "" || hdr.Size != size {
		return nil, fmt.Errorf("archive: member shape")
	}
	payload, err := io.ReadAll(io.LimitReader(tr, size+1))
	if err != nil || int64(len(payload)) != size {
		return nil, fmt.Errorf("archive: member bytes")
	}
	if _, err := tr.Next(); err != io.EOF {
		return nil, fmt.Errorf("archive: trailing member/data")
	}
	// Raw tail: tar readers stop at the end-of-archive zero blocks and may
	// ignore nonzero garbage after them; require an all-zero tail.
	padded := (size + 511) / 512 * 512
	tailStart := int64(512) + padded
	if int64(len(data)) < tailStart+1024 {
		return nil, fmt.Errorf("archive: short tail")
	}
	for _, b := range data[tailStart:] {
		if b != 0 {
			return nil, fmt.Errorf("archive: nonzero trailing data")
		}
	}
	sum := sha256.Sum256(payload)
	if hex.EncodeToString(sum[:]) != sha {
		return nil, fmt.Errorf("archive: digest")
	}
	return payload, nil
}

func canonicalArchive(payload []byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	hdr := &tar.Header{
		Name: movieproof.PayloadName, Mode: 0o600, Uid: 1000, Gid: 1000,
		Size: int64(len(payload)), Typeflag: tar.TypeReg, Format: tar.FormatUSTAR,
		ModTime: time.Unix(0, 0).UTC(),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		return nil, err
	}
	if _, err := tw.Write(payload); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func supPayload() []byte {
	pat := []byte("boxset-movieproof-fixture-payload\n")
	out := bytes.Repeat(pat, 2048)
	return out[:65536]
}

// qbitConfig renders the disposable companion config (<=8KiB). Password hash
// format verified empirically against the pinned image: PBKDF2-HMAC-SHA512,
// 100000 iterations, 16-byte salt, 64-byte key, stored colon-separated.
func qbitConfig(user, pass string, randSrc io.Reader) ([]byte, error) {
	salt := make([]byte, 16)
	if _, err := io.ReadFull(randSrc, salt); err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha512.New, pass, salt, 100000, 64)
	if err != nil {
		return nil, err
	}
	stored := "@ByteArray(" + base64.StdEncoding.EncodeToString(salt) + ":" +
		base64.StdEncoding.EncodeToString(key) + ")"
	// The payload export reads this path back with docker exec cat: docker cp
	// cannot see files under the companion's /tmp tmpfs mount.
	conf := "[BitTorrent]\n" +
		"Session\\DefaultSavePath=/tmp/qb/downloads/\n" +
		"[Preferences]\n" +
		"WebUI\\Enabled=true\n" +
		"WebUI\\Address=127.0.0.1\n" +
		"WebUI\\Port=8080\n" +
		"WebUI\\Username=" + user + "\n" +
		"WebUI\\Password_PBKDF2=\"" + stored + "\"\n"
	if len(conf) > 8<<10 {
		return nil, fmt.Errorf("qbit config oversize")
	}
	return []byte(conf), nil
}

type supConfig struct {
	root, binaryPath, imageRef, helperSHA, sourceSHA string
	// runnerImageID is the expected docker image ID ("sha256:<hex>") of
	// the tagged runner image, captured by the shell after build. Empty
	// (tests only) falls back to the tag name.
	runnerImageID string
	docker        dockerSeam
	syncFile      func(*os.File) error
	randSrc       io.Reader
	now           func() time.Time
	pollInterval  time.Duration
	// publishHook, when set and returning true for a file name, fails that
	// publish (test seam for terminal-publication failure).
	publishHook func(name string) bool
	// actual selects the wave-2b journey lifecycle (real child, actual
	// origin) instead of the wave-2a fixture control lifecycle.
	actual bool
}

type supFailure struct{ boundary, reason string }

func (e *supFailure) Error() string { return e.boundary }

type supervisor struct {
	cfg       supConfig
	startedAt time.Time
	dir       string
	runID     string
	challenge string
	lockF     *os.File
	journalF  *os.File
	recs      []movieproof.JournalRecord
	journalB  []byte
	identityB []byte
	origin    movieproof.Origin

	payload    []byte
	payloadSHA string
	archive    []byte
	binarySHA  string

	runnerID, companionID     string
	runnerName, companionName string
	companionStarted          bool
	session                   childSession
	sessionCancel             context.CancelFunc
	wireSeq                   int64
	childSeq                  int64
	childReport               *movieproof.ChildReport
	bridged                   bool
	finalOK                   bool
	cleanupUnknown            bool
	evidenceBad               bool

	failBoundary string
	failSeq      int64
	failReason   string

	// Component end marks are explicit (see compMarkNames); no counting.
	mark               map[string]int64
	qbitUser, qbitPass string
}

func (s *supervisor) elapsed() int64 { return s.cfg.now().Sub(s.startedAt).Nanoseconds() }

func (s *supervisor) markAt(name string) {
	if s.mark == nil {
		s.mark = map[string]int64{}
	}
	s.mark[name] = s.elapsed()
}

func (s *supervisor) fail(boundary, reason string) *supFailure {
	if s.failBoundary == "" {
		s.failBoundary, s.failReason = boundary, reason
		s.failSeq = int64(len(s.recs)) + 1
	}
	return &supFailure{boundary, reason}
}

func (s *supervisor) journal(boundary, reason, effect string, cleanupOf int64) error {
	rec := movieproof.JournalRecord{
		Seq: int64(len(s.recs)) + 1, BoundaryID: boundary, Reason: reason,
		Effect: effect, PrimarySeq: 1, CleanupOf: cleanupOf,
	}
	line, err := movieproof.Encode(rec)
	if err != nil {
		s.evidenceBad = true
		return err
	}
	if s.journalF != nil {
		if _, err := s.journalF.Write(line); err != nil {
			s.evidenceBad = true
			return err
		}
		if err := s.cfg.syncFile(s.journalF); err != nil {
			s.evidenceBad = true
			return err
		}
	}
	s.recs = append(s.recs, rec)
	s.journalB = append(s.journalB, line...)
	return nil
}

func (s *supervisor) syncDir() error {
	d, err := os.Open(s.dir)
	if err != nil {
		return err
	}
	defer func() { _ = d.Close() }()
	return s.cfg.syncFile(d)
}

func (s *supervisor) publishBytes(name string, data []byte) error {
	if s.cfg.publishHook != nil && s.cfg.publishHook(name) {
		return errors.New("publish refused (test seam)")
	}
	part := filepath.Join(s.dir, name+".part")
	f, err := os.OpenFile(part, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := s.cfg.syncFile(f); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(part, filepath.Join(s.dir, name)); err != nil {
		return err
	}
	return s.syncDir()
}

func randHex(r io.Reader, n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *supervisor) preflight() *supFailure {
	st, err := os.Stat(s.cfg.binaryPath)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 128<<20 {
		return s.fail("movie.payload.manifest.identity", "binary_missing")
	}
	f, err := os.Open(s.cfg.binaryPath)
	if err != nil {
		return s.fail("movie.payload.manifest.identity", "binary_unreadable")
	}
	h := sha256.New()
	_, err = io.Copy(h, io.LimitReader(f, 128<<20))
	_ = f.Close()
	if err != nil {
		return s.fail("movie.payload.manifest.identity", "binary_unreadable")
	}
	s.binarySHA = hex.EncodeToString(h.Sum(nil))
	if !movieproof.ValidDigest(s.cfg.helperSHA) || !movieproof.ValidDigest(s.cfg.sourceSHA) {
		return s.fail("movie.bootstrap.helper_identity", "hash_missing")
	}
	ref := s.cfg.imageRef
	di := strings.LastIndex(ref, "@sha256:")
	if di < 0 || len(ref) != di+8+64 || !movieproof.ValidDigest(ref[di+8:]) {
		return s.fail("movie.payload.manifest.identity", "image_ref_shape")
	}
	s.payload = supPayload()
	sum := sha256.Sum256(s.payload)
	s.payloadSHA = hex.EncodeToString(sum[:])
	arch, err := canonicalArchive(s.payload)
	if err != nil {
		return s.fail("movie.payload.validate.archive", "archive_build_failed")
	}
	s.archive = arch
	if _, err := strictSingleMember(arch, movieproof.PayloadName, s.payloadSHA, int64(len(s.payload))); err != nil {
		return s.fail("movie.payload.validate.archive", "archive_selfcheck_failed")
	}
	return nil
}

func (s *supervisor) createEvidence() *supFailure {
	parent := filepath.Join(s.cfg.root, "docs", "spikes", "movie-proof")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return s.fail("movie.evidence.root.create", "mkdir_failed")
	}
	_ = os.Chmod(parent, 0o700)
	id, err := randHex(s.cfg.randSrc, 16)
	if err != nil {
		return s.fail("movie.evidence.root.create", "rand_failed")
	}
	chal, err := randHex(s.cfg.randSrc, 32)
	if err != nil {
		return s.fail("movie.evidence.root.create", "rand_failed")
	}
	s.runID, s.challenge = id, chal
	s.dir = filepath.Join(parent, id)
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return s.fail("movie.evidence.root.create", "exists_or_mkdir_failed")
	}
	lockF, err := os.OpenFile(filepath.Join(s.dir, "lock"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return s.fail("movie.evidence.root.identity", "lock_failed")
	}
	s.lockF = lockF
	if _, err := lockF.WriteString("movieproof\n"); err != nil {
		return s.fail("movie.evidence.identity.write", "lock_write_failed")
	}
	if err := s.cfg.syncFile(lockF); err != nil {
		return s.fail("movie.evidence.identity.sync", "sync_refused")
	}
	if err := syscall.Flock(int(lockF.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return s.fail("movie.evidence.root.lock", "lock_busy")
	}
	mode := movieproof.ModeFixture
	if s.cfg.actual {
		mode = movieproof.ModeActual
	}
	s.origin = movieproof.Origin{
		Mode: mode, RunID: id, Challenge: chal,
		SourceSHA256: s.cfg.sourceSHA, HelperSHA256: s.cfg.helperSHA,
		MapSHA256: movieproof.MapDigest(), FixtureSHA256: s.payloadSHA,
		// Fixture semantics: identity is immutable and synced BEFORE any
		// container exists, so RunnerID/CompanionID here are pre-effect
		// placeholder digests Digest(runID+role). The actual docker IDs
		// are bound in the journal (runner.identity.full_id,
		// client.create.command) and verified on every inspect. Actual
		// mode instead defers this publish until both real container IDs
		// exist (publishActualIdentity), before any journey effect.
		ToolSHA256: s.binarySHA, ImageRef: s.cfg.imageRef,
		RunnerID:    movieproof.Digest([]byte(id + ":runner")),
		CompanionID: movieproof.Digest([]byte(id + ":companion")),
	}
	ident := movieproof.Identity{Schema: movieproof.Schema, RunID: id, Mode: mode, Challenge: chal, Origin: s.origin}
	data, err := movieproof.Encode(ident)
	if err != nil || len(data) > movieproof.MaxIdentity {
		return s.fail("movie.evidence.identity.write", "encode_failed")
	}
	s.identityB = data
	if !s.cfg.actual {
		// Identity + empty journal synced BEFORE any docker effect.
		if err := s.publishBytes("identity.json", data); err != nil {
			return s.fail("movie.evidence.identity.sync", "sync_refused")
		}
	}
	jf, err := os.OpenFile(filepath.Join(s.dir, "oneshot.jsonl"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return s.fail("movie.evidence.journal.write", "create_failed")
	}
	if err := s.cfg.syncFile(jf); err != nil {
		s.evidenceBad = true
		_ = jf.Close()
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if err := s.syncDir(); err != nil {
		s.evidenceBad = true
		_ = jf.Close()
		return s.fail("movie.evidence.directory.sync", "sync_refused")
	}
	s.journalF = jf
	if err := s.journal("movie.evidence.root.create", "observed", "write", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("evidence")
	return nil
}

// publishActualIdentity binds the real container IDs into the origin and
// publishes identity.json. Called once both containers exist and are
// verified, before any journey effect (config copy, start, child frames).
func (s *supervisor) publishActualIdentity() *supFailure {
	if !s.cfg.actual {
		return nil
	}
	if !movieproof.ValidDigest(s.runnerID) || !movieproof.ValidDigest(s.companionID) {
		return s.fail("movie.evidence.identity.write", "container_ids_missing")
	}
	s.origin.RunnerID = s.runnerID
	s.origin.CompanionID = s.companionID
	ident := movieproof.Identity{Schema: movieproof.Schema, RunID: s.runID, Mode: s.origin.Mode, Challenge: s.challenge, Origin: s.origin}
	data, err := movieproof.Encode(ident)
	if err != nil || len(data) > movieproof.MaxIdentity {
		return s.fail("movie.evidence.identity.write", "encode_failed")
	}
	s.identityB = data
	if err := s.publishBytes("identity.json", data); err != nil {
		return s.fail("movie.evidence.identity.sync", "sync_refused")
	}
	if err := s.journal("movie.evidence.identity.write", "observed", "write", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if err := s.journal("movie.evidence.identity.publish", "observed", "write", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("identity")
	return nil
}

func (s *supervisor) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func hasCapDrop(info containerInfo) bool {
	for _, c := range info.CapDrop {
		if strings.EqualFold(c, "ALL") {
			return true
		}
	}
	return false
}

// supRunnerImage is the scratch-derived proof-export image (binary baked
// in at /movie-proof.test). "scratch" itself is a reserved image name and
// cannot be run, so the supervisor uses this tagged image instead of a
// bind mount — no host mount enters the runner at all.
const supRunnerImage = "boxset-movie-proof-runner:local"

const supRunnerCmdline = "/movie-proof.test -test.run=^TestMovieProofChildControl$"

func verifyRunner(info containerInfo, wantID, name, runID, chal, wantImage string) string {
	if info.ID != wantID || !movieproof.ValidDigest(info.ID) {
		return "movie.runner.identity.full_id"
	}
	if info.Name != "/"+name {
		return "movie.runner.identity.name"
	}
	if info.Labels["boxset.movieproof.run"] != runID || info.Labels["boxset.movieproof.role"] != "runner" {
		return "movie.runner.identity.label"
	}
	if info.Image != wantImage {
		return "movie.runner.identity.image"
	}
	if info.Cmdline != supRunnerCmdline {
		return "movie.runner.identity.command"
	}
	if info.Env["BOXSET_PROOF_CHALLENGE"] != chal {
		return "movie.runner.identity.challenge"
	}
	if info.User != "1000:1000" || info.NetworkMode != "none" || info.Privileged || !hasCapDrop(info) ||
		!info.NoNewPrivileges || info.LogType != "none" || (info.Restart != "" && info.Restart != "no") || info.Ports != 0 {
		return "movie.runner.identity.policy"
	}
	// No mounts at all: the inbox dir is baked into the proof image.
	// (A tmpfs at /tmp/inbox hides docker-cp'd files from exec processes:
	// cp writes the upper layer under the mountpoint. Empirical.)
	if len(info.Mounts) != 0 {
		return "movie.runner.identity.policy"
	}
	return ""
}

func verifyCompanion(info containerInfo, wantID, name, runID, runnerID, imageRef string) string {
	if info.ID != wantID || !movieproof.ValidDigest(info.ID) {
		return "movie.client.identity.full_id"
	}
	if info.Name != "/"+name {
		return "movie.client.identity.name"
	}
	if info.Labels["boxset.movieproof.run"] != runID || info.Labels["boxset.movieproof.role"] != "companion" {
		return "movie.client.identity.label"
	}
	wantImage := imageRef
	if di := strings.LastIndex(imageRef, "@sha256:"); di >= 0 {
		wantImage = "sha256:" + imageRef[di+8:]
	}
	if info.Image != wantImage {
		return "movie.client.identity.image"
	}
	if info.Cmdline != "sh -c "+companionScript {
		return "movie.client.identity.command"
	}
	if info.NetworkMode != "container:"+runnerID {
		return "movie.client.policy.namespace"
	}
	if info.User != "1000:1000" {
		return "movie.client.policy.user"
	}
	if info.Privileged || !info.NoNewPrivileges {
		return "movie.client.policy.security"
	}
	if !hasCapDrop(info) {
		return "movie.client.policy.caps"
	}
	if len(info.Mounts) != 1 || info.Mounts[0].Type != "tmpfs" || info.Mounts[0].Destination != "/tmp" {
		return "movie.client.policy.mounts"
	}
	if info.Ports != 0 {
		return "movie.client.policy.ports"
	}
	if info.LogType != "none" {
		return "movie.client.policy.logging"
	}
	if info.Restart != "" && info.Restart != "no" {
		return "movie.client.policy.restart"
	}
	return ""
}

// wantRunnerImage is the exact expected inspect .Image value: the pinned
// image ID captured by the shell after build (cfg.runnerImageID), or the
// tag in fake tests. Identity ToolSHA256 binds the exported binary file;
// the ID pin binds the image actually run.
func (s *supervisor) wantRunnerImage() string {
	if s.cfg.runnerImageID != "" {
		return s.cfg.runnerImageID
	}
	return supRunnerImage
}

// verifyRunnerNow re-inspects and re-verifies the runner by exact ID.
// Called before every mutating batch against the runner.
func (s *supervisor) verifyRunnerNow() string {
	ctx, cancel := s.ctx()
	info, err := s.cfg.docker.Inspect(ctx, s.runnerID)
	cancel()
	if err != nil {
		return "movie.runner.identity.inspect"
	}
	return verifyRunner(info, s.runnerID, s.runnerName, s.runID, s.challenge, s.wantRunnerImage())
}

// verifyCompanionNow re-inspects and re-verifies the companion by exact ID.
func (s *supervisor) verifyCompanionNow() string {
	ctx, cancel := s.ctx()
	info, err := s.cfg.docker.Inspect(ctx, s.companionID)
	cancel()
	if err != nil {
		return "movie.client.identity.inspect"
	}
	return verifyCompanion(info, s.companionID, s.companionName, s.runID, s.runnerID, s.cfg.imageRef)
}

func (s *supervisor) frame(kind string, extra supFrame) supFrame {
	s.wireSeq++
	s.childSeq = s.wireSeq
	f := supFrame{Challenge: s.challenge, Seq: s.wireSeq, Kind: kind}
	if extra.Name != "" {
		f.Name, f.SHA256, f.Size = extra.Name, extra.SHA256, extra.Size
	}
	f.Component, f.Data = extra.Component, extra.Data
	return f
}

// recvWire reads one child frame on the shared consecutive sequence
// (journey protocol): every frame either direction advances wireSeq by one.
func (s *supervisor) recvWire() (supFrame, *supFailure) {
	ack, err := s.session.Recv()
	if err != nil {
		return ack, s.fail("movie.child.protocol.decode", "ack_unreadable")
	}
	if ack.Challenge != s.challenge {
		return ack, s.fail("movie.child.protocol.decode", "challenge_mismatch")
	}
	if ack.Seq != s.wireSeq+1 {
		return ack, s.fail("movie.child.protocol.sequence", "seq_mismatch")
	}
	s.wireSeq = ack.Seq
	s.childSeq = ack.Seq
	return ack, nil
}

func (s *supervisor) expectAckJourney(kind string) *supFailure {
	ack, fail := s.recvWire()
	if fail != nil {
		return fail
	}
	if ack.Kind != supAckKind(kind) {
		return s.fail("movie.child.protocol.ack", "kind_mismatch")
	}
	return nil
}

func (s *supervisor) expectAck(f supFrame) *supFailure {
	ack, err := s.session.Recv()
	if err != nil {
		return s.fail("movie.child.protocol.decode", "ack_unreadable")
	}
	if ack.Challenge != s.challenge {
		return s.fail("movie.child.protocol.decode", "challenge_mismatch")
	}
	if ack.Seq != f.Seq {
		return s.fail("movie.child.protocol.sequence", "seq_mismatch")
	}
	if ack.Kind != supAckKind(f.Kind) {
		return s.fail("movie.child.protocol.ack", "kind_mismatch")
	}
	if f.Kind == "payload" && (ack.Name != f.Name || ack.SHA256 != f.SHA256 || ack.Size != f.Size) {
		return s.fail("movie.payload.import.receipt", "receipt_mismatch")
	}
	return nil
}

func (s *supervisor) sendFrame(kind string, extra supFrame) *supFailure {
	f := s.frame(kind, extra)
	if f.Seq > 64 {
		return s.fail("movie.child.protocol.deadline", "frame_bound")
	}
	if err := s.session.Send(f); err != nil {
		return s.fail("movie.child.protocol.ack", "send_failed")
	}
	return nil
}

func (s *supervisor) startRunner() *supFailure {
	name := "boxset-mp-" + s.runID[:12]
	s.runnerName = name
	spec := runSpec{
		Name: name, Image: s.wantRunnerImage(), User: "1000:1000", Network: "none",
		Labels: map[string]string{"boxset.movieproof.run": s.runID, "boxset.movieproof.role": "runner"},
		Env: map[string]string{
			"BOXSET_PROOF_CHALLENGE": s.challenge,
			"BOXSET_PROOF_HOLD":      "1",
			"TMPDIR":                 "/tmp/inbox",
		},
		// No tmpfs: /tmp/inbox is baked into the runner image (see mounts note).
		Cmd: []string{"/movie-proof.test", "-test.run=^TestMovieProofChildControl$"},
	}
	ctx, cancel := s.ctx()
	id, err := s.cfg.docker.Run(ctx, spec)
	cancel()
	if err != nil || !movieproof.ValidDigest(id) {
		return s.fail("movie.runner.launch.start", "run_failed")
	}
	s.runnerID = id
	if err := s.journal("movie.runner.launch.start", "observed", "docker", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	ctx, cancel = s.ctx()
	info, err := s.cfg.docker.Inspect(ctx, id)
	cancel()
	if err != nil {
		return s.fail("movie.runner.identity.inspect", "inspect_failed")
	}
	if leaf := verifyRunner(info, id, name, s.runID, s.challenge, s.wantRunnerImage()); leaf != "" {
		_ = s.journal(leaf, "mismatch", "read", 0)
		return s.fail(leaf, "verify_failed")
	}
	if err := s.journal("movie.runner.identity.full_id", "observed", "read", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if err := s.journal("movie.runner.identity.policy", "verified", "read", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("runner")
	return nil
}

func (s *supervisor) openChild() *supFailure {
	if leaf := s.verifyRunnerNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_exec")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	s.sessionCancel = cancel
	sess, err := s.cfg.docker.ExecSession(ctx, s.runnerID,
		map[string]string{"BOXSET_PROOF_CHALLENGE": s.challenge, "BOXSET_PROOF_HOLD": "0"},
		"/movie-proof.test", "-test.run=^TestMovieProofChildControl$")
	if err != nil {
		return s.fail("movie.runner.readiness.exec", "session_failed")
	}
	s.session = sess
	if f := s.sendFrame("readiness", supFrame{}); f != nil {
		return f
	}
	if f := s.expectAck(supFrame{Kind: "readiness", Seq: s.childSeq}); f != nil {
		return f
	}
	if err := s.journal("movie.runner.readiness.frame", "observed", "frame", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if f := s.sendFrame("checkpoint", supFrame{}); f != nil {
		return f
	}
	if f := s.expectAck(supFrame{Kind: "checkpoint", Seq: s.childSeq}); f != nil {
		return f
	}
	if err := s.journal("movie.child.protocol.ack", "observed", "frame", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("childReady")
	return nil
}

// openChildJourney opens the real journey child (same readiness/checkpoint
// handshake, journey ack sequencing).
func (s *supervisor) openChildJourney() *supFailure {
	if leaf := s.verifyRunnerNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_exec")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Second)
	s.sessionCancel = cancel
	sess, err := s.cfg.docker.ExecSession(ctx, s.runnerID,
		map[string]string{"BOXSET_PROOF_CHALLENGE": s.challenge},
		"/movie-proof.test", "-test.run=^TestMovieProofChildJourney$")
	if err != nil {
		return s.fail("movie.runner.readiness.exec", "session_failed")
	}
	s.session = sess
	if f := s.sendFrame("readiness", supFrame{}); f != nil {
		return f
	}
	if f := s.expectAckJourney("readiness"); f != nil {
		return f
	}
	if err := s.journal("movie.runner.readiness.frame", "observed", "frame", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if f := s.sendFrame("checkpoint", supFrame{}); f != nil {
		return f
	}
	if f := s.expectAckJourney("checkpoint"); f != nil {
		return f
	}
	if err := s.journal("movie.child.protocol.ack", "observed", "frame", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("childReady")
	return nil
}

const companionScript = "mkdir -p /tmp/qbprofile/qBittorrent/config /tmp/qb/downloads && cp /staged.conf /tmp/qbprofile/qBittorrent/config/qBittorrent.conf && exec qbittorrent-nox --profile=/tmp/qbprofile --webui-port=8080"

func (s *supervisor) createCompanion() *supFailure {
	name := "boxset-mp-" + s.runID[:12] + "-qb"
	s.companionName = name
	spec := runSpec{
		Name: name, Image: s.cfg.imageRef, User: "1000:1000", Network: "container:" + s.runnerID,
		Labels:     map[string]string{"boxset.movieproof.run": s.runID, "boxset.movieproof.role": "companion"},
		Tmpfs:      []string{"/tmp"},
		Entrypoint: "sh",
		Cmd:        []string{"-c", companionScript},
	}
	ctx, cancel := s.ctx()
	id, err := s.cfg.docker.Create(ctx, spec)
	cancel()
	if err != nil || !movieproof.ValidDigest(id) {
		return s.fail("movie.client.create.command", "create_failed")
	}
	s.companionID = id
	if err := s.journal("movie.client.create.command", "observed", "docker", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	ctx, cancel = s.ctx()
	info, err := s.cfg.docker.Inspect(ctx, id)
	cancel()
	if err != nil {
		return s.fail("movie.client.identity.inspect", "inspect_failed")
	}
	if leaf := verifyCompanion(info, id, name, s.runID, s.runnerID, s.cfg.imageRef); leaf != "" {
		_ = s.journal(leaf, "mismatch", "read", 0)
		return s.fail(leaf, "verify_failed")
	}
	if err := s.journal("movie.client.policy.namespace", "verified", "read", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if err := s.journal("movie.client.policy.user", "verified", "read", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("compVerified")
	return nil
}

func (s *supervisor) configCompanion() *supFailure {
	pass, err := randHex(s.cfg.randSrc, 16)
	if err != nil {
		return s.fail("movie.client.config.source", "rand_failed")
	}
	s.qbitUser, s.qbitPass = "proofuser", pass
	conf, err := qbitConfig(s.qbitUser, pass, s.cfg.randSrc)
	if err != nil {
		return s.fail("movie.client.config.source", "render_failed")
	}
	tmp, err := os.MkdirTemp("", "movieproof-qbit-*")
	if err != nil {
		return s.fail("movie.client.config.source", "tmp_failed")
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	staged := filepath.Join(tmp, "qBittorrent.conf")
	if err := os.WriteFile(staged, conf, 0o600); err != nil {
		return s.fail("movie.client.config.source", "write_failed")
	}
	if leaf := s.verifyCompanionNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_config_copy")
	}
	ctx, cancel := s.ctx()
	err = s.cfg.docker.Cp(ctx, s.companionID, staged, "/staged.conf")
	cancel()
	if err != nil {
		return s.fail("movie.client.config.copy", "copy_failed")
	}
	if err := s.journal("movie.client.config.copy", "observed", "docker", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("configCopied")
	return nil
}

func (s *supervisor) startAndReadyCompanion() *supFailure {
	if leaf := s.verifyCompanionNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_start")
	}
	ctx, cancel := s.ctx()
	err := s.cfg.docker.Start(ctx, s.companionID)
	cancel()
	if err != nil {
		return s.fail("movie.client.start.command", "start_failed")
	}
	s.companionStarted = true
	ctx, cancel = s.ctx()
	info, err := s.cfg.docker.Inspect(ctx, s.companionID)
	cancel()
	if err != nil || info.State != "running" {
		return s.fail("movie.client.start.state", "not_running")
	}
	if err := s.journal("movie.client.start.state", "observed", "docker", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.markAt("compStarted")
	if leaf := s.verifyCompanionNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_login")
	}
	login := []byte("username=" + s.qbitUser + "&password=" + s.qbitPass) // no trailing newline: curl sends stdin verbatim
	args := []string{"sh", "-c", "curl -s -o /dev/null -w '%{http_code}' -c /tmp/cj --data-binary @- http://127.0.0.1:8080/api/v2/auth/login"}
	for obs := 0; obs < 20; obs++ {
		ctx, cancel = s.ctx()
		out, code, err := s.cfg.docker.Exec(ctx, s.companionID, login, args...)
		cancel()
		if err == nil && code == 0 && strings.TrimSpace(out) == "204" {
			if err := s.journal("movie.client.readiness.connect", "observed", "docker", 0); err != nil {
				return s.fail("movie.evidence.journal.sync", "sync_refused")
			}
			s.markAt("companionReady")
			return nil
		}
		if s.cfg.pollInterval > 0 {
			time.Sleep(s.cfg.pollInterval)
		}
	}
	return s.fail("movie.client.readiness.connect", "deadline")
}

func (s *supervisor) bridgePayload() *supFailure {
	if _, err := strictSingleMember(s.archive, movieproof.PayloadName, s.payloadSHA, int64(len(s.payload))); err != nil {
		return s.fail("movie.payload.validate.digest", "archive_strict_failed")
	}
	if err := s.journal("movie.payload.validate.archive", "observed", "read", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	tmp, err := os.MkdirTemp("", "movieproof-payload-*")
	if err != nil {
		return s.fail("movie.payload.import.command", "tmp_failed")
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	pf := filepath.Join(tmp, movieproof.PayloadName)
	if err := os.WriteFile(pf, s.payload, 0o600); err != nil {
		return s.fail("movie.payload.import.command", "write_failed")
	}
	if leaf := s.verifyRunnerNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_payload_copy")
	}
	ctx, cancel := s.ctx()
	err = s.cfg.docker.Cp(ctx, s.runnerID, pf, "/tmp/inbox/"+movieproof.PayloadName)
	cancel()
	if err != nil {
		return s.fail("movie.payload.import.command", "copy_failed")
	}
	s.markAt("payloadSent")
	extra := supFrame{Name: movieproof.PayloadName, SHA256: s.payloadSHA, Size: int64(len(s.payload))}
	if f := s.sendFrame("payload", extra); f != nil {
		return f
	}
	f := supFrame{Kind: "payload", Seq: s.childSeq, Name: extra.Name, SHA256: extra.SHA256, Size: extra.Size}
	if ff := s.expectAck(f); ff != nil {
		return ff
	}
	s.markAt("payloadAck")
	if err := s.journal("movie.payload.import.receipt", "observed", "frame", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	return nil
}

// bridgeExport copies the completed payload out of the companion by exact
// container ID, validates size/digest under the archive bounds, and copies
// the identical bytes into the runner's rooted download directory.
func (s *supervisor) bridgeExport(obsSize int64) *supFailure {
	if leaf := s.verifyCompanionNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_export")
	}
	tmp, err := os.MkdirTemp("", "movieproof-bridge-*")
	if err != nil {
		return s.fail("movie.payload.export.command", "tmp_failed")
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	hostPayload := filepath.Join(tmp, movieproof.PayloadName)
	ctx, cancel := s.ctx()
	err = s.cfg.docker.CpOut(ctx, s.companionID, "/tmp/qb/downloads/"+movieproof.PayloadName, hostPayload)
	cancel()
	if err != nil {
		return s.fail("movie.payload.export.command", "copy_failed")
	}
	if err := s.journal("movie.payload.export.command", "observed", "docker", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	data, err := readCappedFile(hostPayload, movieproof.MaxPayloadBytes)
	if err != nil || len(data) == 0 {
		return s.fail("movie.payload.validate.archive", "export_shape_failed")
	}
	sha := movieproof.Digest(data)
	if int64(len(data)) != obsSize {
		return s.fail("movie.payload.validate.digest", "export_size_mismatch")
	}
	if err := s.journal("movie.payload.validate.digest", "observed", "read", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	if leaf := s.verifyRunnerNow(); leaf != "" {
		return s.fail(leaf, "verify_failed_before_bridge_copy")
	}
	ctx, cancel = s.ctx()
	err = s.cfg.docker.Cp(ctx, s.runnerID, hostPayload, "/tmp/proof-root/downloads/"+movieproof.PayloadName)
	cancel()
	if err != nil {
		return s.fail("movie.payload.import.command", "copy_failed")
	}
	if err := s.journal("movie.payload.import.command", "observed", "docker", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	s.bridged = true
	s.markAt("payloadSent")
	extra := supFrame{Name: movieproof.PayloadName, SHA256: sha, Size: int64(len(data))}
	if f := s.sendFrame("payload", extra); f != nil {
		return f
	}
	if f := s.expectAckJourney("payload"); f != nil {
		return f
	}
	s.markAt("payloadAck")
	if err := s.journal("movie.payload.import.receipt", "observed", "frame", 0); err != nil {
		return s.fail("movie.evidence.journal.sync", "sync_refused")
	}
	return nil
}

// runJourney drives the actual child: journey-start, component checkpoints,
// payload-ready bridge, done report. Host marks land on frame receipt.
func (s *supervisor) runJourney() *supFailure {
	creds, err := movieproof.Encode(map[string]string{"qbitUser": s.qbitUser, "qbitPass": s.qbitPass})
	if err != nil {
		return s.fail("movie.child.protocol.decode", "creds_encode_failed")
	}
	if f := s.sendFrame("journey-start", supFrame{Data: strings.TrimSpace(string(creds))}); f != nil {
		return f
	}
	if f := s.expectAckJourney("journey-start"); f != nil {
		return f
	}
	seen := map[string]bool{}
	for {
		f, fail := s.recvWire()
		if fail != nil {
			return fail
		}
		switch f.Kind {
		case "component":
			if seen[f.Component] || !validActiveComponent(f.Component) {
				return s.fail("movie.child.protocol.sequence", "component_shape")
			}
			seen[f.Component] = true
			s.markAt("comp:" + f.Component)
			if err := s.journal("movie.child.protocol.ack", "observed", "frame", 0); err != nil {
				return s.fail("movie.evidence.journal.sync", "sync_refused")
			}
		case "payload-ready":
			if s.bridged || f.Name != movieproof.PayloadName || f.Size <= 0 || f.Size > movieproof.MaxPayloadBytes {
				return s.fail("movie.payload.manifest.identity", "payload_ready_shape")
			}
			s.markAt("payloadReady")
			if ff := s.bridgeExport(f.Size); ff != nil {
				return ff
			}
		case "done":
			if s.childReport != nil || !s.bridged {
				return s.fail("movie.child.protocol.sequence", "done_before_bridge")
			}
			report, err := movieproof.DecodeChildReport([]byte(f.Data))
			if err != nil {
				return s.fail("movie.child.protocol.decode", "report_invalid")
			}
			s.childReport = &report
			s.markAt("childDone")
			return nil
		default:
			return s.fail("movie.child.protocol.ack", "unexpected_kind")
		}
	}
}

func validActiveComponent(name string) bool {
	for _, id := range movieproof.ComponentIDs[:8] {
		if name == id {
			return true
		}
	}
	return false
}

func (s *supervisor) waitExited(id string, maxPolls int) bool {
	for i := 0; i < maxPolls; i++ {
		ctx, cancel := s.ctx()
		info, err := s.cfg.docker.Inspect(ctx, id)
		cancel()
		if errors.Is(err, errNotFound) {
			return true // proven absent
		}
		if err == nil && (info.State == "exited" || info.State == "dead") {
			return true
		}
		// Other inspect errors are unknown, not exited: keep polling.
		if s.cfg.pollInterval > 0 {
			time.Sleep(s.cfg.pollInterval)
		}
	}
	return false
}

// absent reports proven absence only (errNotFound). Any other inspect
// outcome — present, or an inspect error — is not absence.
func (s *supervisor) absent(id string) bool {
	ctx, cancel := s.ctx()
	_, err := s.cfg.docker.Inspect(ctx, id)
	cancel()
	return errors.Is(err, errNotFound)
}

func outcomeReason(ok bool) string {
	if ok {
		return "observed"
	}
	return "failed"
}

// cleanupCompanion: verify-before-op throughout. API shutdown, grace
// wait, docker stop only if still running, one force kill only for the
// owned disposable client, rm, exact absence (errNotFound only). Journal
// records carry the actual op outcome. Returns first failure boundary.
func (s *supervisor) cleanupCompanion(cleanupOf int64) string {
	if s.companionID == "" {
		return ""
	}
	id := s.companionID
	boundary := ""
	note := func(b string) {
		if boundary == "" {
			boundary = b
		}
	}
	if s.companionStarted {
		shutOK := false
		if leaf := s.verifyCompanionNow(); leaf != "" {
			note(leaf)
			s.cleanupUnknown = true
		} else {
			ctx, cancel := s.ctx()
			out, code, err := s.cfg.docker.Exec(ctx, id, nil,
				"sh", "-c", "curl -s -b /tmp/cj -o /dev/null -w '%{http_code}' -X POST http://127.0.0.1:8080/api/v2/app/shutdown")
			cancel()
			shutOK = err == nil && code == 0 && strings.TrimSpace(out) == "200"
			if !shutOK {
				note("movie.client.stop.request")
			}
		}
		_ = s.journal("movie.client.stop.request", outcomeReason(shutOK), "docker", cleanupOf)
		if !s.waitExited(id, 15) {
			stopOK := false
			if leaf := s.verifyCompanionNow(); leaf != "" {
				note(leaf)
				s.cleanupUnknown = true
			} else {
				ctx, cancel := s.ctx()
				stopOK = s.cfg.docker.Stop(ctx, id, 10) == nil
				cancel()
				if !stopOK {
					note("movie.client.stop.grace")
				}
			}
			_ = s.journal("movie.client.stop.grace", outcomeReason(stopOK), "docker", cleanupOf)
			if !s.waitExited(id, 10) {
				killOK := false
				if leaf := s.verifyCompanionNow(); leaf != "" {
					note(leaf)
					s.cleanupUnknown = true
				} else {
					ctx, cancel := s.ctx()
					killOK = s.cfg.docker.Kill(ctx, id) == nil
					cancel()
					if !killOK {
						note("movie.client.stop.force")
					} else {
						note("movie.client.stop.force")
					}
				}
				_ = s.journal("movie.client.stop.force", outcomeReason(killOK), "docker", cleanupOf)
				if !s.waitExited(id, 10) {
					note("movie.client.wait.state")
					s.cleanupUnknown = true
				}
			}
		}
	}
	// Verify before Rm; already-absent (errNotFound) needs no rm.
	rmOK := true
	ctx, cancel := s.ctx()
	info, ierr := s.cfg.docker.Inspect(ctx, id)
	cancel()
	switch {
	case errors.Is(ierr, errNotFound):
		// gone already
	case ierr != nil:
		rmOK = false
		note("movie.client.remove.command")
		s.cleanupUnknown = true
	default:
		if leaf := verifyCompanion(info, id, s.companionName, s.runID, s.runnerID, s.cfg.imageRef); leaf != "" {
			rmOK = false
			note(leaf)
			s.cleanupUnknown = true
		} else {
			ctx, cancel = s.ctx()
			rmOK = s.cfg.docker.Rm(ctx, id) == nil
			cancel()
			if !rmOK {
				note("movie.client.remove.command")
			}
		}
	}
	_ = s.journal("movie.client.remove.command", outcomeReason(rmOK), "docker", cleanupOf)
	if s.absent(id) {
		_ = s.journal("movie.client.absent.query", "observed", "docker", cleanupOf)
	} else {
		s.cleanupUnknown = true
		_ = s.journal("movie.client.absent.present", "failed", "docker", cleanupOf)
		note("movie.client.absent.present")
	}
	return boundary
}

func (s *supervisor) cleanupRunner(cleanupOf int64) string {
	if s.runnerID == "" {
		return ""
	}
	boundary := ""
	note := func(b string) {
		if boundary == "" {
			boundary = b
		}
	}
	// Verify before Stop/Rm; already-absent needs neither.
	ctx, cancel := s.ctx()
	_, ierr := s.cfg.docker.Inspect(ctx, s.runnerID)
	cancel()
	stopOK := true
	switch {
	case errors.Is(ierr, errNotFound):
		// gone already
	case ierr != nil:
		stopOK = false
		note("movie.runner.join.status")
		s.cleanupUnknown = true
	default:
		if leaf := s.verifyRunnerNow(); leaf != "" {
			stopOK = false
			note(leaf)
			s.cleanupUnknown = true
		} else {
			ctx, cancel = s.ctx()
			stopOK = s.cfg.docker.Stop(ctx, s.runnerID, 10) == nil
			cancel()
			if !stopOK {
				note("movie.runner.join.status")
			}
		}
	}
	rmOK := true
	ctx, cancel = s.ctx()
	info, ierr := s.cfg.docker.Inspect(ctx, s.runnerID)
	cancel()
	switch {
	case errors.Is(ierr, errNotFound):
		// gone already
	case ierr != nil:
		rmOK = false
		note("movie.runner.join.status")
		s.cleanupUnknown = true
	default:
		if leaf := verifyRunner(info, s.runnerID, s.runnerName, s.runID, s.challenge, s.wantRunnerImage()); leaf != "" {
			rmOK = false
			note(leaf)
			s.cleanupUnknown = true
		} else {
			ctx, cancel = s.ctx()
			rmOK = s.cfg.docker.Rm(ctx, s.runnerID) == nil
			cancel()
			if !rmOK {
				note("movie.runner.join.status")
			}
		}
	}
	_ = s.journal("movie.runner.join.status", outcomeReason(stopOK && rmOK), "docker", cleanupOf)
	if s.absent(s.runnerID) {
		return boundary
	}
	s.cleanupUnknown = true
	_ = s.journal("movie.runner.join.deadline", "failed", "docker", cleanupOf)
	note("movie.runner.join.deadline")
	return boundary
}

func (s *supervisor) closeSession() {
	if s.session != nil {
		_ = s.session.Close()
		_ = s.session.Wait()
		s.session = nil
	}
	if s.sessionCancel != nil {
		s.sessionCancel()
		s.sessionCancel = nil
	}
}

func (s *supervisor) buildJourney() []byte {
	ev := s.mark["evidence"]
	if s.cfg.actual {
		if v := s.mark["identity"]; v > 0 {
			ev = v
		}
	}
	pa := s.mark["payloadAck"]
	cu := s.mark["cleanupDone"]
	if s.cfg.actual {
		pa = s.mark["comp:explain"]
	}
	pe := s.mark["publishDone"]
	failAt := s.elapsed()
	if s.failBoundary != "" {
		if pa == 0 {
			pa = failAt
		}
		if cu == 0 {
			cu = failAt
		}
		if pe == 0 {
			pe = failAt
		}
	}
	if pa < ev {
		pa = ev
	}
	if cu < pa {
		cu = pa
	}
	if pe < cu {
		pe = cu
	}
	// Explicit per-component end mapping: component i ends at its named
	// mark. reached = longest present prefix of this fixed list.
	compMarkNames := []string{"runner", "childReady", "compVerified", "configCopied", "compStarted", "companionReady", "payloadSent", "payloadAck"}
	if s.cfg.actual {
		compMarkNames = []string{"comp:admin", "comp:root", "comp:client", "comp:indexer", "comp:key", "comp:profile", "comp:add", "comp:explain"}
	}
	ends := make([]int64, 8)
	reached := 0
	for i, name := range compMarkNames {
		if v, ok := s.mark[name]; ok {
			ends[i] = v
			if i == reached {
				reached++
			}
		}
	}
	for i := range ends {
		if ends[i] == 0 {
			ends[i] = ev
			if i > 0 {
				ends[i] = ends[i-1]
			}
		}
		if ends[i] < ev {
			ends[i] = ev
		}
		if ends[i] > pa {
			ends[i] = pa
		}
		if i > 0 && ends[i] < ends[i-1] {
			ends[i] = ends[i-1]
		}
	}
	if s.failBoundary == "" {
		reached = 8
	}
	outcome := func(i int) string {
		if s.failBoundary == "" || i < reached {
			return movieproof.OutcomeDone
		}
		if i == reached {
			return "failed"
		}
		return "blocked"
	}
	phases := []movieproof.PhaseTiming{
		{Phase: movieproof.HostPhases[0], StartNS: 0, EndNS: ev, ElapsedNS: ev},
		{Phase: movieproof.HostPhases[1], StartNS: ev, EndNS: ev, ElapsedNS: 0},
		{Phase: movieproof.HostPhases[2], StartNS: ev, EndNS: pa, ElapsedNS: pa - ev},
		{Phase: movieproof.HostPhases[3], StartNS: pa, EndNS: cu, ElapsedNS: cu - pa},
		{Phase: movieproof.HostPhases[4], StartNS: cu, EndNS: pe, ElapsedNS: pe - cu},
	}
	var comps []movieproof.ComponentTiming
	var gaps []movieproof.GapTiming
	cursor := ev
	for i := 0; i < 8; i++ {
		gaps = append(gaps, movieproof.GapTiming{GAPID: fmt.Sprintf("gap_%d", i), StartNS: cursor, EndNS: cursor, ElapsedNS: 0})
		id := movieproof.ComponentIDs[i]
		comps = append(comps, movieproof.ComponentTiming{
			ComponentID: id, ClockDomain: movieproof.HostDomain, StartNS: cursor,
			EndNS: ends[i], ElapsedNS: ends[i] - cursor, EnclosingPhase: movieproof.ActiveSetup,
			Outcome: outcome(i), Assistance: "scripted", ReceiptID: movieproof.RequiredReceiptByComponent[id],
		})
		cursor = ends[i]
	}
	gaps = append(gaps, movieproof.GapTiming{GAPID: "gap_8", StartNS: cursor, EndNS: pa, ElapsedNS: pa - cursor})
	impOutcome := movieproof.OutcomeDone
	if s.failBoundary != "" {
		if reached < 8 {
			impOutcome = "blocked"
		} else {
			impOutcome = "failed"
		}
	}
	comps = append(comps, movieproof.ComponentTiming{
		ComponentID: "import", ClockDomain: movieproof.HostDomain, StartNS: pa,
		EndNS: pe, ElapsedNS: pe - pa, EnclosingPhase: movieproof.ImportPhase,
		Outcome: impOutcome, Assistance: "scripted", ReceiptID: movieproof.RequiredReceiptByComponent["import"],
	})
	var stages []movieproof.ChildStage
	stageOutcome := movieproof.OutcomeDone
	if s.failBoundary != "" {
		stageOutcome = "unknown"
	}
	t := int64(0)
	for _, st := range movieproof.ChildStages {
		stages = append(stages, movieproof.ChildStage{Stage: st, ClockDomain: movieproof.ProofDomain, StartNS: t, EndNS: t + 100, ElapsedNS: 100, Outcome: stageOutcome, Assistance: "scripted"})
		t += 100
	}
	sent := s.mark["payloadSent"]
	bridgeOutcome := movieproof.OutcomeDone
	if s.failBoundary != "" && reached < 8 {
		bridgeOutcome = "failed"
	}
	bridge := movieproof.BridgeReceipt{
		ClockDomain: movieproof.ProofDomain, TCompleteNS: sent, TImportingNS: pa,
		BridgeNS: pa - sent, PayloadSHA256: s.payloadSHA, PayloadSize: int64(len(s.payload)),
		SampleCount: 1, Outcome: bridgeOutcome,
	}
	if s.childReport != nil {
		stages = s.childReport.Stages
		bridge = s.childReport.Bridge
	}
	j := movieproof.Journey{
		Schema: movieproof.Schema, RunID: s.runID, Challenge: s.challenge,
		Phases: phases, Components: comps, Gaps: gaps, TotalNS: pe,
		ChildStages:  stages,
		Bridge:       bridge,
		LoopReceipts: append([]string(nil), movieproof.RequiredLoopReceipts...),
	}
	raw, err := movieproof.Encode(j)
	if err != nil {
		return nil
	}
	return raw
}

func (s *supervisor) publishTerminal(state string, journeyRaw []byte, sinkOK bool) error {
	term := movieproof.Terminal{
		Schema: movieproof.Schema, RunID: s.runID, Mode: s.origin.Mode,
		State: state, Origin: s.origin,
		IdentitySHA256: movieproof.Digest(s.identityB),
		JournalSHA256:  movieproof.Digest(s.journalB),
		JourneySHA256:  movieproof.Digest(journeyRaw),
		JournalRecords: int64(len(s.recs)),
		JourneyBytes:   int64(len(journeyRaw)),
		IdentityBytes:  int64(len(s.identityB)),
		PrimarySeq:     1,
	}
	if state == "completed" {
		term.AssertExpected, term.AssertCollected, term.AssertPassed = 12, 12, 12
		term.ProducerStatus, term.SinkStatus = "ok", "ok"
		term.CleanupStatus, term.AckStatus = "ok", "ok"
	} else {
		term.AssertExpected, term.AssertFailed = 12, 1
		term.ProducerStatus = "ok"
		if !s.finalOK {
			term.ProducerStatus = "failed"
		}
		term.SinkStatus = "failed"
		if sinkOK {
			term.SinkStatus = "ok"
		}
		term.CleanupStatus = "ok"
		if s.cleanupUnknown {
			term.CleanupStatus = "unknown"
		}
		term.AckStatus = "failed"
		if s.finalOK {
			term.AckStatus = "ok"
		}
	}
	raw, err := movieproof.Encode(term)
	if err != nil {
		return err
	}
	return s.publishBytes("terminal.json", raw)
}

func (s *supervisor) finishFailure() {
	// Cleanup is attempted regardless of journal/evidence state;
	// journaling inside cleanup is best-effort. The cleanupDone mark is
	// set only when cleanup actually succeeded (both proven absent).
	if b := s.cleanupCompanion(s.failSeq); b != "" && s.failBoundary == "" {
		_ = s.fail(b, "cleanup_failed") // fail records boundary on receiver; return is a propagation token for step funcs
	}
	s.closeSession()
	if b := s.cleanupRunner(s.failSeq); b != "" && s.failBoundary == "" {
		_ = s.fail(b, "cleanup_failed")
	}
	if !s.cleanupUnknown {
		s.markAt("cleanupDone")
	}
	_ = s.journal("movie.evidence.journey.write", "observed", "write", 0)
	s.markAt("publishDone")
	journeyRaw := s.buildJourney()
	journeyOK := false
	if journeyRaw == nil {
		_ = s.journal("movie.evidence.journey.write", "encode_failed", "write", 0)
		if s.failBoundary == "" {
			_ = s.fail("movie.evidence.journey.write", "encode_failed")
		}
	} else if err := s.publishBytes("journey.log", journeyRaw); err != nil {
		if s.failBoundary == "" {
			_ = s.fail("movie.evidence.journey.sync", "sync_refused")
		}
	} else {
		journeyOK = true
	}
	// Nil journey (encode failure): skip terminal publication entirely —
	// never bind a terminal to Digest(nil). The encode-failed boundary
	// above plus the nonzero exit are the record.
	if journeyRaw != nil {
		if err := s.publishTerminal("failed", journeyRaw, journeyOK); err != nil {
			_ = s.journal("movie.evidence.terminal.publish", "failed", "write", 0)
			if s.failBoundary == "" {
				_ = s.fail("movie.evidence.terminal.publish", "publish_failed")
			}
		}
	}
}

// lifecycleActual is the wave-2b path: same container lifecycle, real child
// journey, actual origin, host component marks from child frames.
func (s *supervisor) lifecycleActual() {
	steps := []func() *supFailure{s.startRunner, s.openChildJourney, s.createCompanion, s.publishActualIdentity, s.configCompanion, s.startAndReadyCompanion, s.runJourney}
	for _, step := range steps {
		if f := step(); f != nil {
			_ = s.journal(f.boundary, f.reason, "write", 0)
			s.finishFailure()
			return
		}
	}
	if b := s.cleanupCompanion(0); b != "" {
		_ = s.fail(b, "cleanup_failed")
		_ = s.journal(b, "cleanup_failed", "write", 0)
		s.closeSession()
		_ = s.cleanupRunner(s.failSeq)
		s.finishFailure()
		return
	}
	if leaf := s.verifyRunnerNow(); leaf != "" {
		_ = s.fail(leaf, "verify_failed_before_final")
		_ = s.journal(leaf, "mismatch", "write", 0)
		s.finishFailure()
		return
	}
	if f := s.sendFrame("final", supFrame{}); f != nil {
		_ = s.journal(f.boundary, f.reason, "write", 0)
		s.finishFailure()
		return
	}
	if f := s.expectAckJourney("final"); f != nil {
		_ = s.journal(f.boundary, f.reason, "write", 0)
		s.finishFailure()
		return
	}
	if err := s.session.Wait(); err != nil {
		s.session = nil
		_ = s.fail("movie.runner.join.status", "child_exit_nonzero")
		_ = s.journal("movie.runner.join.status", "failed", "write", 0)
		_ = s.cleanupRunner(s.failSeq)
		s.finishFailure()
		return
	}
	s.closeSession()
	s.finalOK = true
	if err := s.journal("movie.runner.join.producer", "observed", "frame", 0); err != nil {
		_ = s.fail("movie.evidence.journal.sync", "sync_refused")
		s.finishFailure()
		return
	}
	if b := s.cleanupRunner(0); b != "" {
		_ = s.fail(b, "cleanup_failed")
		_ = s.journal(b, "cleanup_failed", "write", 0)
		s.finishFailure()
		return
	}
	s.markAt("cleanupDone")
	_ = s.journal("movie.evidence.journey.write", "observed", "write", 0)
	s.markAt("publishDone")
	journeyRaw := s.buildJourney()
	if journeyRaw == nil {
		_ = s.fail("movie.evidence.journey.write", "encode_failed")
		s.finishFailure()
		return
	}
	if _, err := movieproof.DecodeJourney(journeyRaw); err != nil {
		_ = s.fail("movie.evidence.journey.write", "validate_failed")
		s.finishFailure()
		return
	}
	if err := s.publishBytes("journey.log", journeyRaw); err != nil {
		_ = s.fail("movie.evidence.journey.sync", "sync_refused")
		s.finishFailure()
		return
	}
	_ = s.journal("movie.evidence.terminal.write", "observed", "write", 0)
	if err := s.publishTerminal("completed", journeyRaw, true); err != nil {
		_ = s.journal("movie.evidence.terminal.publish", "failed", "write", 0)
		_ = s.fail("movie.evidence.terminal.publish", "publish_failed")
		s.finishFailure()
		return
	}
}

func (s *supervisor) lifecycle() {
	steps := []func() *supFailure{s.startRunner, s.openChild, s.createCompanion, s.configCompanion, s.startAndReadyCompanion, s.bridgePayload}
	for _, step := range steps {
		if f := step(); f != nil {
			_ = s.journal(f.boundary, f.reason, "write", 0)
			s.finishFailure()
			return
		}
	}
	// Companion cleanup precedes the final child ack; runner joins after.
	if b := s.cleanupCompanion(0); b != "" {
		_ = s.fail(b, "cleanup_failed")
		_ = s.journal(b, "cleanup_failed", "write", 0)
		s.closeSession()
		_ = s.cleanupRunner(s.failSeq)
		s.finishFailure()
		return
	}
	if leaf := s.verifyRunnerNow(); leaf != "" {
		_ = s.fail(leaf, "verify_failed_before_final")
		_ = s.journal(leaf, "mismatch", "write", 0)
		s.finishFailure()
		return
	}
	if f := s.sendFrame("final", supFrame{}); f != nil {
		_ = s.journal(f.boundary, f.reason, "write", 0)
		s.finishFailure()
		return
	}
	if f := s.expectAck(supFrame{Kind: "final", Seq: s.childSeq}); f != nil {
		_ = s.journal(f.boundary, f.reason, "write", 0)
		s.finishFailure()
		return
	}
	if err := s.session.Wait(); err != nil {
		s.session = nil
		_ = s.fail("movie.runner.join.status", "child_exit_nonzero")
		_ = s.journal("movie.runner.join.status", "failed", "write", 0)
		_ = s.cleanupRunner(s.failSeq)
		s.finishFailure()
		return
	}
	s.closeSession()
	s.finalOK = true
	if err := s.journal("movie.runner.join.producer", "observed", "frame", 0); err != nil {
		_ = s.fail("movie.evidence.journal.sync", "sync_refused")
		s.finishFailure()
		return
	}
	if b := s.cleanupRunner(0); b != "" {
		_ = s.fail(b, "cleanup_failed")
		_ = s.journal(b, "cleanup_failed", "write", 0)
		s.finishFailure()
		return
	}
	s.markAt("cleanupDone")
	_ = s.journal("movie.evidence.journey.write", "observed", "write", 0)
	s.markAt("publishDone")
	journeyRaw := s.buildJourney()
	if journeyRaw == nil {
		_ = s.fail("movie.evidence.journey.write", "encode_failed")
		s.finishFailure()
		return
	}
	if _, err := movieproof.DecodeJourney(journeyRaw); err != nil {
		_ = s.fail("movie.evidence.journey.write", "validate_failed")
		s.finishFailure()
		return
	}
	if err := s.publishBytes("journey.log", journeyRaw); err != nil {
		_ = s.fail("movie.evidence.journey.sync", "sync_refused")
		s.finishFailure()
		return
	}
	_ = s.journal("movie.evidence.terminal.write", "observed", "write", 0)
	if err := s.publishTerminal("completed", journeyRaw, true); err != nil {
		_ = s.journal("movie.evidence.terminal.publish", "failed", "write", 0)
		_ = s.fail("movie.evidence.terminal.publish", "publish_failed")
		s.finishFailure()
		return
	}
}

func defaultSync(f *os.File) error { return f.Sync() }

func movieSupervise(cfg supConfig, stdout, stderr io.Writer) int {
	if cfg.syncFile == nil {
		cfg.syncFile = defaultSync
	}
	if cfg.randSrc == nil {
		cfg.randSrc = rand.Reader
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	s := &supervisor{cfg: cfg, startedAt: cfg.now(), mark: map[string]int64{}}
	defer func() {
		if s.lockF != nil {
			_ = syscall.Flock(int(s.lockF.Fd()), syscall.LOCK_UN)
			_ = s.lockF.Close()
		}
		if s.journalF != nil {
			_ = s.journalF.Close()
		}
		if s.sessionCancel != nil {
			s.sessionCancel()
		}
	}()
	if f := s.preflight(); f != nil {
		_, _ = fmt.Fprintf(stderr, "movieproof: supervisor_failed %s\n", f.boundary) // the exit status is the report
		return movieExitSupervisor
	}
	if f := s.createEvidence(); f != nil {
		_, _ = fmt.Fprintf(stderr, "movieproof: supervisor_failed %s\n", f.boundary) // the exit status is the report
		return movieExitSupervisor
	}
	if s.cfg.actual {
		s.lifecycleActual()
	} else {
		s.lifecycle()
	}
	if s.failBoundary != "" {
		_, _ = fmt.Fprintf(stderr, "movieproof: supervisor_failed %s\n", s.failBoundary) // the exit status is the report
		return movieExitSupervisor
	}
	_, _ = fmt.Fprintf(stdout, "movieproof: supervisor_ok origin=%s run_id=%s\n", s.origin.Mode, s.runID) // the exit status is the report
	return movieExitOK
}

func movieRunSupervisor(root string, stdout, stderr io.Writer) int {
	helperSHA := os.Getenv("BOXSET_MOVIEPROOF_HELPER_SHA256")
	sourceSHA := os.Getenv("BOXSET_MOVIEPROOF_SOURCE_SHA256")
	if !movieproof.ValidDigest(helperSHA) || !movieproof.ValidDigest(sourceSHA) {
		_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
		return movieExitAdmission
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return movieExitUsage
	}
	binary := os.Getenv("BOXSET_MOVIEPROOF_TEST_BINARY")
	if binary == "" {
		binary = filepath.Join(rootAbs, "docs", "spikes", "movie-proof", ".host", "movie-proof.test")
	}
	imgData, err := readCappedFile(filepath.Join(rootAbs, "internal", "proof", "qbit.image"), 512)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "movieproof: supervisor_failed movie.payload.manifest.identity") // the exit status is the report
		return movieExitSupervisor
	}
	docker, err := newRealDocker()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, "movieproof: supervisor_failed movie.bootstrap.helper_build") // the exit status is the report
		return movieExitSupervisor
	}
	defer docker.close()
	runnerImageID := os.Getenv("BOXSET_MOVIEPROOF_RUNNER_IMAGE_ID")
	if !movieproof.ValidDigest(strings.TrimPrefix(runnerImageID, "sha256:")) {
		_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
		return movieExitAdmission
	}
	if !helperSelfVerify(rootAbs, helperSHA, sourceSHA) {
		_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
		return movieExitAdmission
	}
	imgRef := strings.TrimSpace(string(imgData))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	imgID, ierr := docker.out(ctx, "image", "inspect", "--format", "{{.Id}}", imgRef)
	cancel()
	di := strings.LastIndex(imgRef, "@sha256:")
	if di < 0 || len(imgRef) != di+8+64 || !movieproof.ValidDigest(imgRef[di+8:]) {
		_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
		return movieExitAdmission
	}
	pinDigest := imgRef[di+8:]
	if ierr != nil || strings.TrimSpace(imgID) != "sha256:"+pinDigest {
		_, _ = fmt.Fprintln(stderr, "movieproof: admission_required") // the exit status is the report
		return movieExitAdmission
	}
	if !strings.HasPrefix(runnerImageID, "sha256:") {
		runnerImageID = "sha256:" + runnerImageID
	}
	cfg := supConfig{
		root: rootAbs, binaryPath: binary, imageRef: imgRef,
		helperSHA: helperSHA, sourceSHA: sourceSHA, docker: docker,
		runnerImageID: runnerImageID,
		pollInterval:  1500 * time.Millisecond,
		actual:        os.Getenv("BOXSET_MOVIEPROOF_ACTUAL") == "1",
	}
	return movieSupervise(cfg, stdout, stderr)
}

// helperSelfVerify recomputes the running helper binary and the codec
// source hashes; BOXSET_MOVIEPROOF_ADMITTED is only a hint — forged env
// without manifest-bound hashes matching the actual files refuses.
func helperSelfVerify(rootAbs, helperSHA, sourceSHA string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if hash, err := sha256File(exe); err != nil || hash != helperSHA {
		return false
	}
	hash, err := sha256File(filepath.Join(rootAbs, "internal", "movieproof", "contract.go"))
	return err == nil && hash == sourceSHA
}

func sha256File(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func readCappedFile(path string, cap int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, cap+1))
}

// probe-check (K02/H09): symlink-resolved testdata/import input, whole-input
// playlist sniff before exec, pinned asset hashed and exec'd via its one
// open fd (/dev/fd/3), input probed over inherited fd (/dev/fd/4).
const (
	probeMaxInput  = 1 << 20
	probeMaxAsset  = 512 << 20
	probeOutCap    = 64 << 10
	probePinPath   = "internal/identify/ffprobe.pin"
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
