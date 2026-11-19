package main

// The closure workload: one production composition, a fresh copy of the
// accepted fixture, the frozen 26-case query inventory, fifty admitted prune
// journeys, two background load leases and the process/container/store
// observations the wire records. The parent orchestrates the fixed twenty
// executions; every worker is a separately executed arm binary.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	storebench "github.com/ViktorsBaikers/Boxset/bench/store"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/server"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	closureSeedPassword  = "closure-synthetic-admin-password"
	closureWorkerBound   = 120 * time.Second
	closureJobPoll       = 250 * time.Microsecond
	closureJobWait       = 2 * time.Second
	closureLoadStartWait = 5 * time.Second
)

// closureWorkerReport is the private child-to-parent envelope; only Worker is
// wire, the job journeys are the execution-level array.
type closureWorkerReport struct {
	Worker closureWorker `json:"worker"`
	Jobs   []closureJob  `json:"jobs"`
}

// closureAcquisition is one run's orchestration input.
type closureAcquisition struct {
	inputs     benchprofile.ClosureInputs
	inputsRaw  []byte
	inputsPath string
	inputDir   string
	mode       string
	run        string
	out        string
	purpose    string
	rehearse   bool
	arm        string
	oracle     *closureOracle

	// placement binds the held assigned work root; workFD stays open for the
	// whole acquisition and reaches every worker as fd4. identityPath is the
	// existing seven-key transport whose attempt the header echoes and whose
	// run/attempt the literal must equal.
	placement    *closurePlacement
	workFD       int
	workRoot     string
	identityPath string
	planSHA256   string

	// testMountinfo injects the namespace mountinfo the placement checks
	// consume; production reads /proc/self/mountinfo.
	testMountinfo func() ([]byte, error)

	// testNow and testExecution are the test-only construction seam: they
	// inject a deterministic clock and one execution report without a fixture
	// or child process. Production leaves both nil.
	testNow       func() time.Time
	testExecution func(a *closureAcquisition, arm closureArm, pair, slot, start, end int64) (*closureExecution, error)

	// testPreparedHooks injects the prepared-reader's read/re-fstat seam;
	// production leaves it nil.
	testPreparedHooks *closurePreparedReaderHooks

	// testReadProcess and testReadContainer inject the execution's resource
	// readers; production leaves both nil and reads the real process/cgroup
	// windows.
	testReadProcess   func(int64) (closureProcess, error)
	testReadContainer func() (closureContainer, error)
}

// readClosureInputs strictly decodes the immutable input bundle.
func readClosureInputs(path string) (benchprofile.ClosureInputs, []byte, error) {
	data, err := readBounded(path, 1<<20)
	if err != nil {
		return benchprofile.ClosureInputs{}, nil, errors.New("inputs_unavailable")
	}
	c, err := benchprofile.DecodeClosureInputs(data)
	if err != nil {
		return benchprofile.ClosureInputs{}, nil, err
	}
	if filepath.Base(path) != "inputs.json" {
		return benchprofile.ClosureInputs{}, nil, benchprofile.Invalid("inputs_leaf")
	}
	return c, data, nil
}

// closurePreparedReaderHooks is the reader's one test seam: afterRead runs
// between the complete read and the unchanged re-fstat. Production passes nil.
type closurePreparedReaderHooks struct {
	afterRead func()
}

// closurePreparedReader is the race-safe prepared-bundle reader: one held
// directory descriptor, no-follow leaves, complete bounded read, independent
// digest and an unchanged re-fstat. It never lstat-then-opens a path.
func closurePreparedReader(dirfd int, digest string, hooks *closurePreparedReaderHooks) (benchprofile.ClosureInputs, []byte, error) {
	fd, err := syscall.Openat(dirfd, "inputs.json", syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return benchprofile.ClosureInputs{}, nil, errors.New("inputs_unavailable")
	}
	defer func() { _ = syscall.Close(fd) }()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return benchprofile.ClosureInputs{}, nil, errors.New("inputs_unavailable")
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 ||
		int(st.Uid) != os.Geteuid() || st.Mode&0o777 != 0o600 || st.Size < 0 || st.Size > 1<<20 {
		return benchprofile.ClosureInputs{}, nil, benchprofile.Invalid("inputs_metadata")
	}
	data := make([]byte, int(st.Size))
	for off := 0; off < len(data); {
		n, err := syscall.Pread(fd, data[off:], int64(off))
		if n > 0 {
			off += n
		}
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return benchprofile.ClosureInputs{}, nil, errors.New("inputs_unavailable")
		}
		if n == 0 {
			return benchprofile.ClosureInputs{}, nil, errors.New("inputs_unavailable")
		}
	}
	var extra [1]byte
	if n, err := syscall.Pread(fd, extra[:], int64(len(data))); n != 0 || err != nil && !errors.Is(err, io.EOF) {
		return benchprofile.ClosureInputs{}, nil, benchprofile.Invalid("inputs_metadata")
	}
	if digest != "" && sha256Hex(data) != digest {
		return benchprofile.ClosureInputs{}, nil, benchprofile.Invalid("inputs_digest")
	}
	c, err := benchprofile.DecodeClosureInputs(data)
	if err != nil {
		return benchprofile.ClosureInputs{}, nil, err
	}
	if hooks != nil && hooks.afterRead != nil {
		hooks.afterRead()
	}
	var after syscall.Stat_t
	if err := syscall.Fstat(fd, &after); err != nil {
		return benchprofile.ClosureInputs{}, nil, errors.New("inputs_unavailable")
	}
	if after.Dev != st.Dev || after.Ino != st.Ino || after.Mode != st.Mode ||
		after.Uid != st.Uid || after.Gid != st.Gid || after.Nlink != st.Nlink || after.Size != st.Size ||
		after.Mtim != st.Mtim || after.Ctim != st.Ctim {
		return benchprofile.ClosureInputs{}, nil, benchprofile.Invalid("inputs_changed")
	}
	return c, data, nil
}

// closureIdentity is the existing seven-key acquisition context the runner
// copies into the child; the header echoes its attempt and the placement
// literal must name the same run/attempt.
type closureIdentity struct {
	Run      string `json:"run"`
	Attempt  string `json:"attempt"`
	Image    string `json:"image"`
	Inputs   string `json:"inputs"`
	Protocol string `json:"protocol"`
	Fixture  string `json:"fixture"`
	Build    string `json:"build"`
}

func readClosureIdentity(path string) (closureIdentity, error) {
	var id closureIdentity
	data, err := readBounded(path, 4096)
	if err != nil {
		return id, errors.New("identity_unavailable")
	}
	if err := closureDecodeJSON(data, &id, reflect.TypeFor[closureIdentity](), 4096, "identity"); err != nil {
		return id, err
	}
	if !benchprofile.ValidRunName(id.Run) || !benchprofile.IsLowerHex(id.Attempt, 32) {
		return id, benchprofile.Invalid("identity_shape")
	}
	return id, nil
}

// closureAcquirePlacement consumes the runner-injected literal once, binds it
// to the caller-read identity and holds the validated work root. Every refusal
// precedes seed, copy, DB open and worker composition.
func closureAcquirePlacement(a *closureAcquisition, id closureIdentity) error {
	literal := os.Getenv("BOXSET_CLOSURE_PLACEMENT")
	if literal == "" {
		return nil
	}
	p, err := decodeClosurePlacement([]byte(literal))
	if err != nil {
		return err
	}
	if err := closurePlacementContext(p, id.Run, id.Attempt); err != nil {
		return err
	}
	if id.Run != a.run {
		return benchprofile.Invalid("placement_context")
	}
	target := os.Getenv("BOXSET_DATA_DIR")
	if target == "" {
		target = dataMount
	}
	mountinfo := closureReadMountinfo
	if a.testMountinfo != nil {
		mountinfo = a.testMountinfo
	}
	data, err := mountinfo()
	if err != nil {
		return err
	}
	fd, err := closureOpenWorkRoot(target, p, data)
	if err != nil {
		return err
	}
	a.placement = &p
	a.workFD = fd
	a.workRoot = target
	return nil
}

func closureArms(inputs benchprofile.ClosureInputs, mode string) ([]closureArm, error) {
	byRole := map[string]benchprofile.BuildArtifact{}
	for _, b := range inputs.Builds {
		byRole[b.Role] = b
	}
	arm := func(id, role, control string) (closureArm, error) {
		a, ok := byRole[role]
		if !ok {
			return closureArm{}, benchprofile.Invalid("artifact_missing")
		}
		return closureArm{
			ID: id, SourceSHA256: a.SourceSHA256, BinarySHA256: a.BinarySHA256,
			Build: a.Build, Control: control,
		}, nil
	}
	switch mode {
	case "aa":
		a1, err := arm("a1", "head", "none")
		if err != nil {
			return nil, err
		}
		a2, err := arm("a2", "head", "none")
		return []closureArm{a1, a2}, err
	case "compare":
		base, err := arm("base", "base", "none")
		if err != nil {
			return nil, err
		}
		head, err := arm("head", "head", "none")
		return []closureArm{base, head}, err
	case "query-slow":
		healthy, err := arm("healthy", "head", "none")
		if err != nil {
			return nil, err
		}
		control, err := arm("control", "query", "query-slow")
		return []closureArm{healthy, control}, err
	case "write-block":
		healthy, err := arm("healthy", "head", "none")
		if err != nil {
			return nil, err
		}
		control, err := arm("control", "head", "write-block")
		return []closureArm{healthy, control}, err
	}
	return nil, benchprofile.Invalid("mode")
}

// acquireClosure runs the fixed series and publishes the complete wire after
// every execution. A failed execution publishes nothing.
func acquireClosure(ctx context.Context, a closureAcquisition, stdout, stderr io.Writer) int {
	if !benchprofile.ValidRunName(a.run) {
		say(stderr, "bencheffects: closure run_invalid\n")
		return exitFail
	}
	var inputs benchprofile.ClosureInputs
	var raw []byte
	var err error
	if a.planSHA256 != "" {
		var dirfd int
		dirfd, err = syscall.Open(filepath.Dir(a.inputsPath), syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err == nil {
			inputs, raw, err = closurePreparedReader(dirfd, a.planSHA256, a.testPreparedHooks)
			_ = syscall.Close(dirfd)
		}
	} else {
		inputs, raw, err = readClosureInputs(a.inputsPath)
	}
	if err != nil {
		say(stderr, "bencheffects: closure %v\n", err)
		return exitFail
	}
	a.inputs, a.inputsRaw = inputs, raw
	a.inputDir = filepath.Dir(a.inputsPath)
	a.planSHA256 = sha256Hex(raw)
	id, err := readClosureIdentity(a.identityPath)
	if err != nil {
		say(stderr, "bencheffects: closure %v\n", err)
		return exitFail
	}
	if err := closureAcquirePlacement(&a, id); err != nil {
		say(stderr, "bencheffects: closure %v\n", err)
		return exitFail
	}
	if a.placement != nil {
		defer func() { _ = syscall.Close(a.workFD) }()
	}
	arms, err := closureArms(inputs, a.mode)
	if err != nil {
		say(stderr, "bencheffects: closure %v\n", err)
		return exitFail
	}
	binaries, err := closureBinaryPaths(inputs, a.inputDir, a.mode)
	if err != nil {
		say(stderr, "bencheffects: closure %v\n", err)
		return exitFail
	}
	runRoot := filepath.Dir(filepath.Dir(a.out))
	if !benchprofile.ValidRunName(filepath.Base(runRoot)) {
		say(stderr, "bencheffects: closure run_invalid\n")
		return exitFail
	}
	fixtureDir := filepath.Join(runRoot, "fixture")
	if a.workRoot != "" {
		fixtureDir = filepath.Join(a.workRoot, "fixture")
	}
	if !closureFixtureReady(fixtureDir) {
		if err := os.MkdirAll(fixtureDir, 0o755); err != nil {
			say(stderr, "bencheffects: closure fixture_dir\n")
			return exitFail
		}
		if _, err := seedClosureFixture(ctx, fixtureDir); err != nil {
			say(stderr, "bencheffects: closure seed_failed\n")
			return exitFail
		}
	}
	fixture, err := readClosureFixtureManifest(fixtureDir)
	if err != nil {
		say(stderr, "bencheffects: closure fixture_manifest\n")
		return exitFail
	}
	oracleDB, err := store.Open(ctx, filepath.Join(fixtureDir, closureSnapshotDB), store.Options{})
	if err != nil {
		say(stderr, "bencheffects: closure fixture_open\n")
		return exitFail
	}
	oracle, oracleErr := closureReadOracle(ctx, oracleDB)
	closeErr := oracleDB.Close()
	if oracleErr != nil || closeErr != nil {
		say(stderr, "bencheffects: closure oracle\n")
		return exitFail
	}
	a.oracle = oracle
	header := closureHeader{
		Schema: closureWireSchema, Type: "header", Run: a.run, Attempt: id.Attempt,
		Purpose: a.purpose, Mode: a.mode, Image: inputs.CaptureImage,
		Inputs: inputs.CaptureInputsSHA256, SourceInputs: sha256Hex(a.inputsRaw),
		Protocol: closureProtocol, ProtocolSHA256: inputs.ProtocolSHA256,
		FixtureRecipeSHA256: inputs.FixtureRecipeSHA256, FixtureLogicalSHA256: fixture.Digest,
		SchemaSHA256: inputs.SchemaSHA256, HarnessSHA256: inputs.HarnessSHA256,
		ToolchainSHA256: inputs.ToolchainSHA256, BenchstatSHA256: inputs.BenchstatSHA256,
		ProfileSHA256: inputs.ProfileSHA256, TimeUnit: "ns", ByteUnit: "B",
		CounterUnit: "count", CacheDefinition: "process-sqlite-cold/kernel-uncontrolled",
		Seed: closureSeed, Fixture: closureAcceptedPopulation, Arms: arms,
		Expected: closureAcceptedInventory,
	}
	if err := validateClosureHeader(&header); err != nil {
		say(stderr, "bencheffects: closure header %v\n", err)
		return exitFail
	}
	positions := []struct {
		pair, slot int64
		arm        string
	}{}
	if a.rehearse {
		idx := 0
		for i := range arms {
			if arms[i].ID == a.arm {
				idx = i
			}
		}
		positions = append(positions, struct {
			pair, slot int64
			arm        string
		}{1, int64(idx + 1), a.arm})
	} else {
		for pair := int64(1); pair <= header.Expected.Pairs; pair++ {
			first, second := arms[0].ID, arms[1].ID
			if pair%2 == 0 {
				first, second = second, first
			}
			positions = append(positions,
				struct {
					pair, slot int64
					arm        string
				}{pair, 1, first},
				struct {
					pair, slot int64
					arm        string
				}{pair, 2, second})
		}
	}
	parentStart := time.Now()
	set := &closureRecordSet{Header: header}
	for _, p := range positions {
		exec, err := closureExecutionOnce(ctx, a, armByID(arms, p.arm), binaries, p.pair, p.slot, fixture.Digest, parentStart)
		if err != nil {
			say(stderr, "bencheffects: closure execution %d/%d %v\n", p.pair, p.slot, err)
			return exitFail
		}
		set.Executions = append(set.Executions, *exec)
	}
	if len(set.Executions) == 0 {
		say(stderr, "bencheffects: closure execution_count\n")
		return exitFail
	}
	data, err := encodeClosureRecordSet(set)
	if err != nil {
		say(stderr, "bencheffects: closure encode %v\n", err)
		return exitFail
	}
	if _, err := decodeClosureRecordSet(data); err != nil {
		say(stderr, "bencheffects: closure verify %v\n", err)
		return exitFail
	}
	if err := closureWriteFile(a.out, data); err != nil {
		say(stderr, "bencheffects: closure write\n")
		return exitFail
	}
	counts := closureCountsOf(set)
	say(stdout, "CLOSURE-ACQUISITION-COMPLETE run=%s mode=%s purpose=%s executions=%d cold_workers=%d warm_workers=%d query_calls=%d jobs=%d bytes=%d\n",
		a.run, a.mode, a.purpose, len(set.Executions), counts.cold, counts.warm, counts.calls, counts.jobs, len(data))
	return exitPass
}

type closureObservedCounts struct{ cold, warm, calls, jobs int }

func closureCountsOf(set *closureRecordSet) closureObservedCounts {
	var c closureObservedCounts
	for _, e := range set.Executions {
		for _, w := range e.Workers {
			if w.Kind == "cold" {
				c.cold++
			} else {
				c.warm++
			}
			for _, q := range w.Queries {
				c.calls += len(q.Samples)
			}
		}
		c.jobs += len(e.Jobs)
	}
	return c
}

// closureExecutionOnce creates one exclusive store copy and runs the 130 cold
// workers followed by the one warm worker, then assembles the execution.
func closureExecutionOnce(ctx context.Context, a closureAcquisition, arm closureArm, binaries map[string]string, pair, slot int64, fixtureDigest string, runStart time.Time) (*closureExecution, error) {
	if a.testExecution != nil {
		now := time.Now
		if a.testNow != nil {
			now = a.testNow
		}
		testStart := now().Sub(runStart).Nanoseconds()
		testEnd := now().Sub(runStart).Nanoseconds()
		return a.testExecution(&a, arm, pair, slot, testStart, testEnd)
	}
	position := 2*(pair-1) + slot
	readProcess := closureReadProcess
	if a.testReadProcess != nil {
		readProcess = a.testReadProcess
	}
	readContainer := closureReadContainer
	if a.testReadContainer != nil {
		readContainer = a.testReadContainer
	}
	workRoot := filepath.Join(filepath.Dir(filepath.Dir(a.out)), "work")
	fixtureBase := filepath.Join(filepath.Dir(filepath.Dir(a.out)), "fixture")
	if a.workRoot != "" {
		workRoot = a.workRoot
		fixtureBase = filepath.Join(a.workRoot, "fixture")
	}
	dir := filepath.Join(workRoot, fmt.Sprintf("pair-%02d-slot-%d", pair, slot))
	if err := os.Mkdir(workRoot, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errors.New("work_create")
	}
	// Pre-existing work is refused, never reset: a reused installation could
	// carry another attempt's bytes.
	if err := os.Mkdir(dir, 0o700); err != nil {
		return nil, errors.New("work_exists")
	}
	snapshot := filepath.Join(fixtureBase, closureSnapshotDB)
	if err := copyClosureFile(snapshot, filepath.Join(dir, "boxset.db")); err != nil {
		return nil, fmt.Errorf("fixture_copy: execution %d: %w", position, err)
	}
	execCtx, cancel := context.WithTimeout(ctx, closureWorkerBound)
	defer cancel()
	start := time.Since(runStart).Nanoseconds()
	exec := &closureExecution{
		Schema: closureWireSchema, Type: "execution", Position: position,
		Pair: pair, Slot: slot, Arm: arm.ID, StartNS: start,
		FixtureLogicalSHA256: fixtureDigest,
	}
	binary := binaries[arm.ID]
	if err := closureVerifyBinary(binary, arm.BinarySHA256); err != nil {
		return nil, err
	}
	parentStart, err := readProcess(start)
	if err != nil {
		return nil, fmt.Errorf("parent_resources: execution %d: %w", position, err)
	}
	containerStart, err := readContainer()
	if err != nil {
		return nil, fmt.Errorf("container_resources: execution %d: %w", position, err)
	}
	for id := int64(1); id <= 130; id++ {
		worker, _, err := closureRunWorker(execCtx, a, arm, binary, dir, id, false, a.mode == "write-block" && arm.Control != "none", runStart)
		if err != nil {
			return nil, fmt.Errorf("cold=%d %w", id, err)
		}
		exec.Workers = append(exec.Workers, *worker)
	}
	worker, jobs, err := closureRunWorker(execCtx, a, arm, binary, dir, 131, true, a.mode == "write-block" && arm.Control != "none", runStart)
	if err != nil {
		return nil, fmt.Errorf("warm %w", err)
	}
	exec.Workers = append(exec.Workers, *worker)
	exec.Jobs = jobs
	for i := range exec.Workers {
		if err := closureCheckQueries(&exec.Workers[i], a.oracle); err != nil {
			return nil, err
		}
	}
	exec.EndNS = time.Since(runStart).Nanoseconds()
	exec.ElapsedNS = exec.EndNS - exec.StartNS
	parentEnd, err := readProcess(exec.EndNS)
	if err != nil {
		return nil, fmt.Errorf("parent_resources: execution %d: %w", position, err)
	}
	exec.Parent = parentEnd
	exec.Parent.RSSStartBytes = parentStart.RSSStartBytes
	exec.Parent.HeapStartBytes = parentStart.HeapStartBytes
	exec.Parent.GoSysStartBytes = parentStart.GoSysStartBytes
	exec.Parent.MallocsStart = parentStart.MallocsStart
	exec.Parent.AllocBytesStart = parentStart.AllocBytesStart
	exec.Parent.ReadBytesStart = parentStart.ReadBytesStart
	exec.Parent.WriteBytesStart = parentStart.WriteBytesStart
	exec.Parent.LocalStartNS = start
	exec.Parent.Operations = 131
	containerEnd, err := readContainer()
	if err != nil {
		return nil, fmt.Errorf("container_resources: execution %d: %w", position, err)
	}
	exec.Container = containerEnd
	exec.Container.CurrentStartBytes = containerStart.CurrentStartBytes
	exec.Container.PeakBytes = max64(containerStart.PeakBytes, containerEnd.PeakBytes)
	exec.Container.OOMStart = containerStart.OOMStart
	exec.Container.OOMEnd = max64(containerStart.OOMEnd, containerEnd.OOMEnd)
	exec.Container.OOMKillStart = containerStart.OOMKillStart
	exec.Container.OOMKillEnd = max64(containerStart.OOMKillEnd, containerEnd.OOMKillEnd)
	peak, err := closureDirBytes(dir)
	if err != nil {
		return nil, errors.New("work_peak")
	}
	exec.WorkPeakBytes = peak
	return exec, nil
}

func armByID(arms []closureArm, id string) closureArm {
	for _, a := range arms {
		if a.ID == id {
			return a
		}
	}
	return closureArm{}
}

// closureBinaryPaths resolves the selected arm's executable leaf from the
// immutable inputs, never from a caller label.
func closureBinaryPaths(inputs benchprofile.ClosureInputs, inputDir, mode string) (map[string]string, error) {
	rolePath := map[string]string{}
	for _, b := range inputs.Builds {
		rolePath[b.Role] = filepath.Join(inputDir, b.Leaf)
	}
	head, ok := rolePath["head"]
	if !ok {
		return nil, benchprofile.Invalid("artifact_missing")
	}
	byArm := map[string]string{"a1": head, "a2": head, "healthy": head, "control": head}
	if mode == "compare" {
		base, ok := rolePath["base"]
		if !ok {
			return nil, benchprofile.Invalid("artifact_missing")
		}
		byArm["base"] = base
	}
	if mode == "query-slow" {
		query, ok := rolePath["query"]
		if !ok {
			return nil, benchprofile.Invalid("artifact_missing")
		}
		byArm["control"] = query
	}
	return byArm, nil
}

func closureVerifyBinary(path, want string) error {
	data, err := readBounded(path, 32<<20)
	if err != nil {
		return errors.New("binary_unavailable")
	}
	if sha256Hex(data) != want {
		return benchprofile.Invalid("binary_identity")
	}
	return nil
}

func closureRunWorker(ctx context.Context, a closureAcquisition, arm closureArm, binary, dir string, id int64, warm, control bool, runStart time.Time) (*closureWorker, []closureJob, error) {
	kind := "cold"
	if warm {
		kind = "warm"
	}
	planPath := a.inputsPath
	if a.placement != nil {
		planPath = "inputs.json"
	}
	args := []string{
		"-closure-worker",
		"-worker-plan", planPath,
		"-worker-plan-sha256", a.planSHA256,
		"-worker-id", strconv.FormatInt(id, 10),
		"-worker-kind", kind,
		"-worker-arm", arm.ID,
		"-worker-dir", dir,
		"-worker-mode", a.mode,
	}
	if control {
		args = append(args, "-worker-control")
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), "GOMAXPROCS=4", "CGO_ENABLED=0", "GOTOOLCHAIN=local")
	cmd.Stderr = os.Stderr
	// fd3 is the read-only prepared plan; fd4 duplicates the held work root.
	// The parent keeps both roots until the worker completes, closing only
	// through the os.File owners so no finalizer outlives its fd number.
	planFD, err := syscall.Open(a.inputsPath, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, errors.New("worker_plan")
	}
	planFile := os.NewFile(uintptr(planFD), "prepared-plan")
	defer func() { _ = planFile.Close() }()
	cmd.ExtraFiles = []*os.File{planFile}
	if a.placement != nil {
		workFD, dupErr := syscall.Dup(a.workFD)
		if dupErr != nil {
			return nil, nil, errors.New("worker_root")
		}
		workFile := os.NewFile(uintptr(workFD), "held-work")
		defer func() { _ = workFile.Close() }()
		cmd.ExtraFiles = append(cmd.ExtraFiles, workFile)
	}
	launch := time.Since(runStart).Nanoseconds()
	out, err := cmd.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("worker_exit: %w", err)
	}
	var report closureWorkerReport
	if err := closureDecodeJSON(out, &report, reflect.TypeFor[closureWorkerReport](), 4<<20, "worker_report"); err != nil {
		return nil, nil, err
	}
	worker := &report.Worker
	exit := time.Since(runStart).Nanoseconds()
	if worker.ID != id || worker.Kind != kind {
		return nil, nil, benchprofile.Invalid("worker_identity")
	}
	worker.LaunchNS = launch
	worker.ExitNS = exit
	worker.LocalElapsedNS = exit - launch
	return worker, report.Jobs, nil
}

// ---- worker ----------------------------------------------------------------

type closureWorkerConfig struct {
	planPath   string
	planSHA256 string
	armID      string
	mode       string
	dir        string
	id         int64
	kind       string
	control    bool

	// testMountinfo injects the namespace mountinfo; production reads
	// /proc/self/mountinfo. testPlanFD/testWorkFD override the inherited fd
	// numbers for in-process tests only; production uses the exec boundary's
	// fd3/fd4 and leaves both zero.
	testMountinfo func() ([]byte, error)
	testPlanFD    int
	testWorkFD    int
}

const (
	closureWorkerPlanFD = 3
	closureWorkerWorkFD = 4
)

// runClosureWorker is one separately executed arm: it starts the production
// composition, runs the fixed query/job/load inventory and prints its bounded
// report on stdout.
func runClosureWorker(ctx context.Context, cfg closureWorkerConfig, stdout io.Writer) int {
	if cfg.planSHA256 == "" || !closureDigest(cfg.planSHA256) {
		say(os.Stderr, "bencheffects: worker plan_digest\n")
		return exitFail
	}
	var inputs benchprofile.ClosureInputs
	var err error
	if os.Getenv("BOXSET_CLOSURE_PLACEMENT") != "" {
		if err := closureWorkerPlacement(cfg); err != nil {
			say(os.Stderr, "bencheffects: worker %v\n", err)
			return exitFail
		}
		planFD := closureWorkerPlanFD
		if cfg.testPlanFD != 0 {
			planFD = cfg.testPlanFD
		}
		inputs, _, err = closurePreparedReader(planFD, cfg.planSHA256, nil)
	} else {
		var raw []byte
		inputs, raw, err = readClosureInputs(cfg.planPath)
		if err == nil && sha256Hex(raw) != cfg.planSHA256 {
			err = benchprofile.Invalid("inputs_digest")
		}
	}
	if err != nil {
		say(os.Stderr, "bencheffects: worker %v\n", err)
		return exitFail
	}
	arms, err := closureArms(inputs, cfg.mode)
	if err != nil {
		say(os.Stderr, "bencheffects: worker %v\n", err)
		return exitFail
	}
	arm := armByID(arms, cfg.armID)
	if arm.ID == "" {
		say(os.Stderr, "bencheffects: worker arm\n")
		return exitFail
	}
	report, err := closureWorkerRun(ctx, cfg, arm)
	if err != nil {
		say(os.Stderr, "bencheffects: worker %v\n", err)
		return exitFail
	}
	canonicalizeWorkerReport(report)
	data, err := json.Marshal(report)
	if err != nil {
		say(os.Stderr, "bencheffects: worker encode\n")
		return exitFail
	}
	if _, err := stdout.Write(append(data, '\n')); err != nil {
		return exitFail
	}
	return exitPass
}

// closureWorkerPlacement verifies the inherited held work descriptor fd4 and
// the local bind against the SAME immutable literal, then proves the selected
// installation lies below the held root. Every check precedes store open and
// startServing; mount IDs stay namespace-local.
func closureWorkerPlacement(cfg closureWorkerConfig) error {
	p, err := decodeClosurePlacement([]byte(os.Getenv("BOXSET_CLOSURE_PLACEMENT")))
	if err != nil {
		return err
	}
	workFD := closureWorkerWorkFD
	if cfg.testWorkFD != 0 {
		workFD = cfg.testWorkFD
	}
	held, err := syscall.Dup(workFD)
	if err != nil {
		return errors.New("worker_root")
	}
	defer func() { _ = syscall.Close(held) }()
	if err := p.validateRoot(held); err != nil {
		return err
	}
	target := os.Getenv("BOXSET_DATA_DIR")
	if target == "" {
		target = dataMount
	}
	local, err := syscall.Open(target, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Close(local) }()
	if err := p.validateRoot(local); err != nil {
		return err
	}
	mountinfo := closureReadMountinfo
	if cfg.testMountinfo != nil {
		mountinfo = cfg.testMountinfo
	}
	data, err := mountinfo()
	if err != nil {
		return err
	}
	if err := closureCheckMountinfo(data, target, p); err != nil {
		return err
	}
	return closureWorkerInstallation(workFD, target, cfg.dir)
}

// closureWorkerInstallation walks the selected installation relative to the
// held root, refusing escapes and any no-follow component that is not a real
// directory. Lookup custody only: no writable descriptor is inherited.
func closureWorkerInstallation(rootFD int, target, dir string) error {
	rel, err := filepath.Rel(target, dir)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return benchprofile.Invalid("placement_installation")
	}
	cur := rootFD
	for _, comp := range strings.Split(rel, string(filepath.Separator)) {
		if comp == "" || comp == "." || comp == ".." {
			return benchprofile.Invalid("placement_installation")
		}
		next, err := syscall.Openat(cur, comp, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		if err != nil {
			if cur != rootFD {
				_ = syscall.Close(cur)
			}
			return errors.New("worker_root")
		}
		if cur != rootFD {
			_ = syscall.Close(cur)
		}
		cur = next
	}
	if cur != rootFD {
		_ = syscall.Close(cur)
	}
	return nil
}

// canonicalizeWorkerReport fills every nil array in the report graph so the
// strict no-null decoder accepts an arm that observed no jobs.
func canonicalizeWorkerReport(report *closureWorkerReport) {
	worker := &report.Worker
	report.Jobs = canonicalArray(report.Jobs)
	worker.Queries = canonicalArray(worker.Queries)
	for i := range worker.Queries {
		worker.Queries[i].Samples = canonicalArray(worker.Queries[i].Samples)
	}
	load := &worker.Load
	load.AcquiredNS = nonNil(load.AcquiredNS)
	load.ReleasedNS = nonNil(load.ReleasedNS)
	load.Operations = nonNil(load.Operations)
	load.Commits = nonNil(load.Commits)
	load.IntervalOperations = canonicalArray(load.IntervalOperations)
	for i := range load.IntervalOperations {
		load.IntervalOperations[i] = nonNil(load.IntervalOperations[i])
	}
	worker.Store.Probes = canonicalArray(worker.Store.Probes)
}

// canonicalArray is nonNil for any array shape: encoded arrays are never null.
func canonicalArray[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func closureWorkerRun(ctx context.Context, cfg closureWorkerConfig, arm closureArm) (*closureWorkerReport, error) {
	epoch := time.Now()
	frames := newClosureJobFrames(epoch)
	id := closureBuildIdentity()
	if id.digest == "" {
		return nil, errors.New("build")
	}
	if err := closureVerifyBuild(arm, id); err != nil {
		return nil, err
	}
	initial, err := closureReadProcess(0)
	if err != nil {
		return nil, errors.New("worker_resources")
	}
	initial.LocalStartNS = 0
	port, err := freePort()
	if err != nil {
		return nil, errors.New("worker_port")
	}
	serving, err := startServing(ctx, cfg.dir, outbound.Config{}, port, frames.publish)
	if err != nil {
		return nil, errors.New("worker_start")
	}
	if serving.State != server.Ready {
		_ = stopServing(serving)
		return nil, errors.New("worker_ready")
	}
	if cfg.id == 131 {
		if err := closureSeedWorkerAdmin(ctx, serving); err != nil {
			_ = stopServing(serving)
			return nil, err
		}
	}
	if err := closureEnsureProbe(ctx, serving.Effects.DB); err != nil {
		_ = stopServing(serving)
		return nil, err
	}
	commitsStart := serving.Effects.DB.Commits()
	load, stopLoad, err := closureStartLoad(ctx, serving)
	if err != nil {
		_ = stopServing(serving)
		return nil, err
	}
	queries := []closureQuery{}
	evenID, err := closureEvenLibraryID(ctx, serving)
	if err != nil {
		stopLoad()
		_ = stopServing(serving)
		return nil, err
	}
	if cfg.kind == "cold" {
		query, err := closureColdQuery(ctx, serving, cfg.id, epoch, load, evenID)
		if err != nil {
			stopLoad()
			_ = stopServing(serving)
			return nil, err
		}
		queries = append(queries, *query)
	} else {
		queries, err = closureWarmQueries(ctx, serving, epoch, load, evenID)
		if err != nil {
			stopLoad()
			_ = stopServing(serving)
			return nil, err
		}
	}
	var jobList []closureJob
	if cfg.id == 131 {
		jobList, err = closureJobs(ctx, serving, cfg, epoch, frames, load)
		if err != nil {
			stopLoad()
			_ = stopServing(serving)
			return nil, err
		}
	}
	stopLoad()
	if err := closureLoadDiagnostic(os.Stderr, cfg.id, load); err != nil {
		_ = stopServing(serving)
		return nil, err
	}
	storeWindow, err := closureStoreWindow(ctx, serving.Effects.DB, cfg.dir, cfg.id == 131, commitsStart)
	if err != nil {
		_ = stopServing(serving)
		return nil, err
	}
	beforeStop := time.Since(epoch).Nanoseconds()
	if err := stopServing(serving); err != nil {
		return nil, errors.New("worker_stop")
	}
	final, err := closureReadProcess(time.Since(epoch).Nanoseconds())
	if err != nil {
		return nil, errors.New("worker_resources")
	}
	if final.LocalEndNS < beforeStop {
		final.LocalEndNS = beforeStop
	}
	final.Operations = int64(closureCallCount(queries) + len(jobList))
	worker := closureWorker{
		ID: cfg.id, Kind: cfg.kind, BinarySHA256: id.digest,
		BuildSHA256: closureBuildDigest(arm.Build), LaunchNS: 0,
		ExitNS: time.Since(epoch).Nanoseconds(), LocalElapsedNS: time.Since(epoch).Nanoseconds(),
		Resources: closureMergeProcess(initial, final),
		Queries:   queries, Load: *load, Store: *storeWindow,
	}
	worker.Resources.WriteBytesEnd = final.WriteBytesEnd
	worker.Resources.WriteBytesStart = initial.WriteBytesStart
	if worker.Resources.WriteBytesEnd < worker.Resources.WriteBytesStart {
		return nil, errors.New("worker_io")
	}
	worker.Store.WrittenBytes = worker.Resources.WriteBytesEnd - worker.Resources.WriteBytesStart
	return &closureWorkerReport{Worker: worker, Jobs: jobList}, nil
}

func closureCallCount(queries []closureQuery) int {
	n := 0
	for _, q := range queries {
		n += len(q.Samples)
	}
	return n
}

func closureMergeProcess(initial, final closureProcess) closureProcess {
	final.RSSStartBytes = initial.RSSStartBytes
	final.HeapStartBytes = initial.HeapStartBytes
	final.GoSysStartBytes = initial.GoSysStartBytes
	final.MallocsStart = initial.MallocsStart
	final.AllocBytesStart = initial.AllocBytesStart
	final.ReadBytesStart = initial.ReadBytesStart
	final.WriteBytesStart = initial.WriteBytesStart
	final.LocalStartNS = initial.LocalStartNS
	return final
}

// ---- oracle ---------------------------------------------------------------

type closureOracle struct {
	cases []closureOracleCase
}

type closureOracleCase struct {
	ids   []library.TitleID
	total int64
}

func closureReadOracle(ctx context.Context, db *store.DB) (*closureOracle, error) {
	o := &closureOracle{}
	var allID, evenID int64
	err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT id FROM library WHERE name = ?`, closureAllLibrary).Scan(&allID); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id FROM library WHERE name = ?`, closureEvenLibrary).Scan(&evenID)
	})
	if err != nil {
		return nil, errors.New("oracle_library")
	}
	members := map[int64]bool{}
	var ids []int64
	var kinds []string
	err = db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, kind FROM title ORDER BY id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			var kind string
			if err := rows.Scan(&id, &kind); err != nil {
				return err
			}
			ids = append(ids, id)
			kinds = append(kinds, kind)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, errors.New("oracle_titles")
	}
	err = db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT title_id FROM library_title WHERE library_id = ?`, evenID)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			members[id] = true
		}
		return rows.Err()
	})
	if err != nil {
		return nil, errors.New("oracle_memberships")
	}
	for _, c := range closureCases {
		if c.Search != "none" {
			continue
		}
		var selected []struct {
			id   int64
			kind string
		}
		for i, id := range ids {
			if c.Library == "second" && !members[id] {
				continue
			}
			if c.Kind != "all" && kinds[i] != c.Kind {
				continue
			}
			selected = append(selected, struct {
				id   int64
				kind string
			}{id, kinds[i]})
		}
		sort.SliceStable(selected, func(i, j int) bool {
			if c.Sort == "kind" && selected[i].kind != selected[j].kind {
				if c.Desc {
					return selected[i].kind > selected[j].kind
				}
				return selected[i].kind < selected[j].kind
			}
			if c.Desc {
				return selected[i].id > selected[j].id
			}
			return selected[i].id < selected[j].id
		})
		total := int64(len(selected))
		page := selected
		if int64(len(page)) > c.Limit {
			page = page[:c.Limit]
		}
		out := make([]library.TitleID, len(page))
		for i := range page {
			out[i] = library.TitleID(page[i].id)
		}
		o.cases = append(o.cases, closureOracleCase{ids: out, total: total})
	}
	for _, c := range closureCases {
		if c.Search == "none" {
			continue
		}
		term := closureUniqueAlias(2)
		if c.Search == "common-title" {
			term = closureSharedAlias
		}
		ids, err := closureSearchOracle(ctx, db, term, c.Limit)
		if err != nil {
			return nil, err
		}
		o.cases = append(o.cases, closureOracleCase{ids: ids, total: int64(len(ids))})
	}
	return o, nil
}

// closureSearchOracle derives one search expectation from the base tables: a
// title matches when its name or one of its visible aliases contains the term,
// the substring rule the trigram index implements. It never reads the index
// under test, so it answers the same before and after a replacement.
func closureSearchOracle(ctx context.Context, db *store.DB, term string, limit int64) ([]library.TitleID, error) {
	type named struct {
		id   int64
		name string
	}
	type aliased struct {
		title      int64
		alias      string
		generation sql.NullInt64
	}
	var names []named
	var aliases []aliased
	states := map[int64]string{}
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, name FROM title`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var n named
			if err := rows.Scan(&n.id, &n.name); err != nil {
				return err
			}
			names = append(names, n)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, errors.New("oracle_search")
	}
	err = db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, state FROM alias_generation`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id int64
			var state string
			if err := rows.Scan(&id, &state); err != nil {
				return err
			}
			states[id] = state
		}
		return rows.Err()
	})
	if err != nil {
		return nil, errors.New("oracle_search")
	}
	err = db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT title_id, alias, generation_id FROM title_alias`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var a aliased
			if err := rows.Scan(&a.title, &a.alias, &a.generation); err != nil {
				return err
			}
			aliases = append(aliases, a)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, errors.New("oracle_search")
	}
	want := strings.ToLower(term)
	matched := map[int64]bool{}
	for _, n := range names {
		if strings.Contains(strings.ToLower(n.name), want) {
			matched[n.id] = true
		}
	}
	for _, a := range aliases {
		if a.generation.Valid && states[a.generation.Int64] != "active" {
			continue
		}
		if strings.Contains(strings.ToLower(a.alias), want) {
			matched[a.title] = true
		}
	}
	ids := make([]int64, 0, len(matched))
	for id := range matched {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	if int64(len(ids)) > limit {
		ids = ids[:limit]
	}
	out := make([]library.TitleID, len(ids))
	for i := range ids {
		out[i] = library.TitleID(ids[i])
	}
	return out, nil
}

func (o *closureOracle) forCase(c closureCase) closureOracleCase {
	idx := int(c.ID)
	if c.Search != "none" {
		idx = 24 + boolIndex(c.Search == "common-title")
	}
	if idx < 0 || idx >= len(o.cases) {
		return closureOracleCase{}
	}
	return o.cases[idx]
}

// closureCheckQueries requires every recorded answer to equal the independent
// fixture oracle.
func closureCheckQueries(w *closureWorker, oracle *closureOracle) error {
	if oracle == nil {
		return benchprofile.Invalid("oracle_missing")
	}
	for i := range w.Queries {
		q := &w.Queries[i]
		want := oracle.forCase(q.Case)
		for _, c := range q.Samples {
			if c.ResultCount != int64(len(want.ids)) || c.ResultSHA256 != closureResultWitness(want.total, want.ids) {
				return benchprofile.Invalid("query_oracle")
			}
		}
	}
	return nil
}

func boolIndex(v bool) int {
	if v {
		return 1
	}
	return 0
}

// ---- queries ---------------------------------------------------------------

func closureColdQuery(ctx context.Context, serving *server.Serving, workerID int64, epoch time.Time, load *closureLoad, evenID library.LibraryID) (*closureQuery, error) {
	c := closureCases[(workerID-1)%26]
	return closureRunQuery(ctx, serving, c, "cold", 0, 1, epoch, load, evenID)
}

func closureWarmQueries(ctx context.Context, serving *server.Serving, epoch time.Time, load *closureLoad, evenID library.LibraryID) ([]closureQuery, error) {
	var out []closureQuery
	for i := range closureCases {
		q, err := closureRunQuery(ctx, serving, closureCases[i], "warm", 20, 100, epoch, load, evenID)
		if err != nil {
			return nil, err
		}
		out = append(out, *q)
	}
	return out, nil
}

func closureRunQuery(ctx context.Context, serving *server.Serving, c closureCase, cache string, warmups, samples int, epoch time.Time, load *closureLoad, evenID library.LibraryID) (*closureQuery, error) {
	q := &closureQuery{Case: c, Cache: cache, Warmups: int64(warmups)}
	for range warmups {
		if _, _, err := closureInvoke(ctx, serving, c, evenID); err != nil {
			return nil, err
		}
	}
	for i := range samples {
		before := closureLoadOperations(load)
		start := time.Since(epoch).Nanoseconds()
		ids, total, err := closureInvoke(ctx, serving, c, evenID)
		end := time.Since(epoch).Nanoseconds()
		after := closureLoadOperations(load)
		if err != nil {
			return nil, err
		}
		load.IntervalOperations = append(load.IntervalOperations, []int64{before, after})
		q.Samples = append(q.Samples, closureCall{
			Ordinal: int64(i + 1), StartNS: start, EndNS: end, ElapsedNS: end - start,
			ResultSHA256: closureResultWitness(total, ids), ResultCount: int64(len(ids)),
		})
	}
	return q, nil
}

// closureEvenLibrary resolves the second fixture library once, before any
// measured call.
func closureEvenLibraryID(ctx context.Context, serving *server.Serving) (library.LibraryID, error) {
	var id int64
	err := serving.Effects.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM library WHERE name = ?`, closureEvenLibrary).Scan(&id)
	})
	if err != nil {
		return 0, errors.New("library_second")
	}
	return library.LibraryID(id), nil
}

func closureInvoke(ctx context.Context, serving *server.Serving, c closureCase, evenID library.LibraryID) ([]library.TitleID, int64, error) {
	if c.Search != "none" {
		term := closureUniqueAlias(2)
		if c.Search == "common-title" {
			term = closureSharedAlias
		}
		ids, err := serving.Effects.Library.Search(ctx, term, int(c.Limit))
		return ids, int64(len(ids)), err
	}
	q := library.ListQuery{Limit: int(c.Limit), Kind: c.Kind, Sort: c.Sort, Desc: c.Desc}
	if c.Kind == "all" {
		q.Kind = ""
	}
	if c.Sort != "id" && c.Sort != "kind" {
		q.Sort = "id"
	}
	if c.Library == "second" {
		q.LibraryID = evenID
	}
	page, err := serving.Effects.Library.List(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	ids := make([]library.TitleID, len(page.Items))
	for i := range page.Items {
		ids[i] = page.Items[i].ID
	}
	return ids, page.Total, nil
}

func closureResultWitness(total int64, ids []library.TitleID) string {
	h := sha256.New()
	writeDigestString(h, "closure-result")
	writeDigestString(h, strconv.FormatInt(total, 10))
	for _, id := range ids {
		writeDigestString(h, strconv.FormatInt(int64(id), 10))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// ---- jobs ----------------------------------------------------------------

// closureJobFrames records the committed transitions the job journeys measure:
// the first running frame and the finishing frame, per job id, on the epoch the
// other samples use. The composition publishes both, so a job that finishes
// between two reads still has a start to sample.
type closureJobFrames struct {
	epoch    time.Time
	mu       sync.Mutex
	starts   map[int64]int64
	finishes map[int64]int64
}

func newClosureJobFrames(epoch time.Time) *closureJobFrames {
	return &closureJobFrames{epoch: epoch, starts: map[int64]int64{}, finishes: map[int64]int64{}}
}

func (f *closureJobFrames) publish(ev jobs.Event) {
	at := time.Since(f.epoch).Nanoseconds()
	f.mu.Lock()
	defer f.mu.Unlock()
	switch ev.State {
	case store.JobRunning:
		if _, ok := f.starts[ev.JobID]; !ok {
			f.starts[ev.JobID] = at
		}
	case store.JobSucceeded:
		if _, ok := f.finishes[ev.JobID]; !ok {
			f.finishes[ev.JobID] = at
		}
	}
}

func (f *closureJobFrames) start(id int64) (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	at, ok := f.starts[id]
	return at, ok
}

func (f *closureJobFrames) finish(id int64) (int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	at, ok := f.finishes[id]
	return at, ok
}

func closureJobs(ctx context.Context, serving *server.Serving, cfg closureWorkerConfig, epoch time.Time, frames *closureJobFrames, load *closureLoad) ([]closureJob, error) {
	var adminID int64
	err := serving.Effects.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM user WHERE username = 'closure-admin'`).Scan(&adminID)
	})
	if err != nil {
		return nil, benchprofile.Invalid("admin_missing")
	}
	var out []closureJob
	for i := int64(1); i <= 50; i++ {
		beforeOps := closureLoadOperations(load)
		job, hold, commits, err := closureJourney(ctx, serving, cfg, adminID, epoch, frames, i)
		if err != nil {
			return nil, err
		}
		afterOps := closureLoadOperations(load)
		load.IntervalOperations = append(load.IntervalOperations, []int64{beforeOps, afterOps})
		job.ControlHoldNS = hold
		job.BulkCommits = commits
		out = append(out, job)
	}
	return out, nil
}

func closureJourney(ctx context.Context, serving *server.Serving, cfg closureWorkerConfig, adminID int64, epoch time.Time, frames *closureJobFrames, ordinal int64) (closureJob, int64, int64, error) {
	var hold int64
	var blockerErr error
	release := func() {}
	var commitsStart int64
	if cfg.control {
		state := make(chan struct{})
		done := make(chan int64, 1)
		commitsStart = serving.Effects.DB.Commits()
		holdCtx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		go func() {
			start := time.Since(epoch)
			err := serving.Effects.DB.Write(holdCtx, func(tx *sql.Tx) error {
				if _, err := tx.ExecContext(holdCtx, `UPDATE bench_probe SET n = n + 1 WHERE id = 1`); err != nil {
					return err
				}
				close(state)
				time.Sleep(time.Duration(closureControlHold))
				return nil
			})
			if err != nil {
				blockerErr = err
			}
			done <- time.Since(epoch).Nanoseconds() - start.Nanoseconds()
		}()
		<-state
		release = func() {
			if v := <-done; v > 0 {
				atomic.StoreInt64(&hold, v)
			}
		}
	}
	acceptStart := time.Since(epoch).Nanoseconds()
	job, err := serving.Effects.Jobs.Accept(ctx, jobs.Caller{UserID: adminID}, jobs.KindJobsPrune)
	if err != nil {
		release()
		return closureJob{}, 0, 0, err
	}
	acceptEnd := time.Since(epoch).Nanoseconds()
	release()
	if blockerErr != nil {
		return closureJob{}, 0, 0, benchprofile.Invalid("control_writer")
	}
	running, succeeded, err := closureAwaitJob(ctx, job.ID, frames, acceptEnd, func(ctx context.Context) (store.Job, error) {
		return serving.Effects.DB.ReadJob(ctx, job.ID)
	})
	if err != nil {
		return closureJob{}, 0, 0, err
	}
	if job.ID <= 0 {
		return closureJob{}, 0, 0, benchprofile.Invalid("job_identity")
	}
	commits := int64(0)
	if cfg.control {
		commits = serving.Effects.DB.Commits() - commitsStart
	}
	return closureJob{
		Ordinal: ordinal, Worker: 131, JobID: job.ID,
		AcceptStartNS: acceptStart, AcceptEndNS: acceptEnd, RunningNS: running,
		SucceededNS: succeeded, StartNS: running - acceptStart,
		PostAcceptNS: running - acceptEnd, WriterWaitNS: acceptEnd - acceptStart,
	}, atomic.LoadInt64(&hold), commits, nil
}

// closureAwaitJob waits for one job's published start and finish frames. The row
// read only detects a job that failed or never appeared, so a job that finished
// between two reads keeps the start its claim published.
func closureAwaitJob(ctx context.Context, id int64, frames *closureJobFrames, acceptEnd int64, read func(context.Context) (store.Job, error)) (running, succeeded int64, err error) {
	deadline := time.Now().Add(closureJobWait)
	for {
		row, err := read(ctx)
		if err != nil {
			return 0, 0, err
		}
		running, started := frames.start(id)
		finished, done := frames.finish(id)
		switch row.State {
		case store.JobSucceeded:
			if !started {
				return 0, 0, benchprofile.Invalid("job_running")
			}
			if done {
				// The claim can publish before Accept returns: a start the
				// accept end precedes is a zero post-accept sample, and the
				// finish cannot precede the start it follows.
				if running < acceptEnd {
					running = acceptEnd
					if finished < running {
						finished = running
					}
				}
				return running, finished, nil
			}
		case store.JobFailed, store.JobReview, store.JobExpired:
			return 0, 0, benchprofile.Invalid("job_terminal")
		}
		if time.Now().After(deadline) {
			return 0, 0, benchprofile.Invalid("job_terminal")
		}
		time.Sleep(closureJobPoll)
	}
}

// ---- load ----------------------------------------------------------------

// closureSlotLoad is one background load; publish carries each operation as it
// lands and the totals come back when the context ends.
type closureSlotLoad func(ctx context.Context, publish func(operations, commits int64)) (operations, commits int64, err error)

// closureStartLoad opens both background leases and returns only once each has
// written its first operation: a slot can hold its lease and still be starved
// before its first write, and a window opened on that slot measures nothing.
func closureStartLoad(ctx context.Context, serving *server.Serving) (*closureLoad, func(), error) {
	return closureStartLoadWith(ctx, serving, time.After(closureLoadStartWait), [2]closureSlotLoad{
		func(ctx context.Context, publish func(int64, int64)) (int64, int64, error) {
			return closureStoreLoad(ctx, serving.Effects.DB, publish)
		},
		func(ctx context.Context, publish func(int64, int64)) (int64, int64, error) {
			return closureIngestLoad(ctx, publish), 0, nil
		},
	})
}

// closureStartLoadWith takes the deadline as a signal so a test fires the
// refusal as a controlled event, never a wall-clock bound.
func closureStartLoadWith(ctx context.Context, serving *server.Serving, timeout <-chan time.Time, slots [2]closureSlotLoad) (*closureLoad, func(), error) {
	load := &closureLoad{
		Slots: 2, AcquiredNS: make([]int64, 2), ReleasedNS: make([]int64, 2),
		Operations: make([]int64, 2), Commits: make([]int64, 2), live: &closureLiveState{},
	}
	epoch := time.Now()
	ctx, cancel := context.WithCancel(ctx)
	ready := make(chan int, 2)
	done := make(chan closureSlotState, 2)
	for i := range slots {
		go func() {
			release, err := serving.Effects.Jobs.Slot(ctx)
			if err != nil {
				done <- closureSlotState{index: i, err: err}
				return
			}
			defer release()
			state := closureSlotState{index: i, acquired: time.Since(epoch).Nanoseconds()}
			ready <- i
			state.operations, state.commits, state.err = slots[i](ctx, func(operations, commits int64) {
				load.live.ops[i].Store(operations)
				load.live.commits[i].Store(commits)
			})
			state.released = time.Since(epoch).Nanoseconds()
			done <- state
		}()
	}
	for range slots {
		select {
		case <-ready:
		case <-ctx.Done():
		}
	}
	poll := time.NewTicker(closureJobPoll)
	defer poll.Stop()
	for {
		dead := closureLoadDeadSlot(load)
		if dead < 0 {
			break
		}
		if err := ctx.Err(); err != nil {
			cancel()
			closureStopLoad(ctx, load, done)
			return nil, nil, err
		}
		select {
		case <-timeout:
			cancel()
			closureStopLoad(ctx, load, done)
			return nil, nil, fmt.Errorf("load_start: slot %d", dead)
		case <-poll.C:
		}
	}
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			closureStopLoad(ctx, load, done)
		})
	}
	return load, stop, nil
}

// closureLoadDeadSlot is the first slot without a live operation, or -1 when
// every slot has written one.
func closureLoadDeadSlot(load *closureLoad) int {
	for i := range load.live.ops {
		if load.live.ops[i].Load() < 1 {
			return i
		}
	}
	return -1
}

// closureSlotState is one background lease's own final record; the slot index
// travels with it so arrival order never decides attribution.
type closureSlotState struct {
	index               int
	acquired, released  int64
	operations, commits int64
	err                 error
}

// closureStopLoad drains both leases and records each at its own index. A slot
// that ended with no operation and no error measured no load, so the failure
// names the slot and what its lease observed. The first failure by slot index
// is kept; a later slot never replaces it.
func closureStopLoad(ctx context.Context, load *closureLoad, done <-chan closureSlotState) {
	var states [2]closureSlotState
	for range states {
		state := <-done
		states[state.index] = state
	}
	for i, state := range states {
		load.AcquiredNS[i] = state.acquired
		load.ReleasedNS[i] = state.released
		load.Operations[i] = state.operations
		load.Commits[i] = state.commits
		if load.failure != nil {
			continue
		}
		switch {
		case state.err != nil:
			load.failure = state.err
		case state.operations < 1:
			load.failure = fmt.Errorf("slot %d: acquired=%d released=%d ctx=%v: %w", i,
				boolIndex(state.acquired > 0), state.released-state.acquired, ctx.Err(), benchprofile.Invalid("load_witness"))
		}
	}
}

// closureLoadDiagnostic is the per-worker load line: it prints only for a load
// that failed, so a clean series stays inside the runner's child-output cap.
func closureLoadDiagnostic(w io.Writer, id int64, load *closureLoad) error {
	if load.failure == nil {
		return nil
	}
	say(w, "bencheffects: worker load id=%d ops=%d,%d commits=%d,%d acquired_ns=%d,%d released_ns=%d,%d failure=%v\n",
		id, load.Operations[0], load.Operations[1], load.Commits[0], load.Commits[1],
		load.AcquiredNS[0], load.AcquiredNS[1], load.ReleasedNS[0], load.ReleasedNS[1], load.failure)
	return load.failure
}

// closureStoreLoad keeps one bounded writer busy through the measured window,
// publishing each committed write so the window never opens on a starved slot.
func closureStoreLoad(ctx context.Context, db *store.DB, publish func(operations, commits int64)) (operations, commits int64, err error) {
	var writeErr error
	for ctx.Err() == nil {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE bench_probe SET n = n + 1 WHERE id = 1`)
			return err
		}); err != nil {
			if ctx.Err() == nil { // our own cancel ends the window; it names no cause
				writeErr = err
			}
			break
		}
		operations++
		commits++
		publish(operations, commits)
	}
	if operations < 1 || commits < 1 {
		if writeErr != nil {
			return 0, 0, fmt.Errorf("%w: store_write: %w", benchprofile.Invalid("load_witness"), writeErr)
		}
		return 0, 0, benchprofile.Invalid("load_witness")
	}
	if writeErr != nil {
		return operations, commits, fmt.Errorf("store_write: %w", writeErr)
	}
	return operations, commits, nil
}

// closureIngestLoad exercises the parse/encode path the ingest load stands in
// for; it makes no store write and claims no commit.
func closureIngestLoad(ctx context.Context, publish func(operations, commits int64)) (operations int64) {
	for ctx.Err() == nil {
		record := map[string]any{"kind": "closure-load", "n": operations}
		data, err := json.Marshal(record)
		if err == nil {
			var back map[string]any
			if json.Unmarshal(data, &back) == nil {
				operations++
				publish(operations, 0)
			}
		}
	}
	return operations
}

func closureLoadOperations(load *closureLoad) int64 {
	return load.live.ops[0].Load() + load.live.ops[1].Load()
}

// ---- store and resources --------------------------------------------------

func closureSeedWorkerAdmin(ctx context.Context, serving *server.Serving) error {
	var revision int64
	if err := serving.Effects.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'users'`).Scan(&revision)
	}); err != nil {
		return errors.New("worker_admin_revision")
	}
	hasher := auth.NewHasher()
	if _, err := auth.CreateUser(ctx, serving.Effects.DB, hasher, "closure-admin", closureSeedPassword, auth.RoleAdmin); err != nil {
		return errors.New("worker_admin")
	}
	if err := serving.Effects.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE collection_revision SET revision = ? WHERE name = 'users'`, revision)
		return err
	}); err != nil {
		return errors.New("worker_admin_revision")
	}
	return nil
}

// closureEnsureProbe creates the row a store load writes, tolerating a store
// that already carries it.
func closureEnsureProbe(ctx context.Context, db *store.DB) error {
	var present int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'bench_probe'`).Scan(&present)
	}); err != nil {
		return errors.New("worker_probe")
	}
	if present > 0 {
		return nil
	}
	if err := storebench.CreateProbe(ctx, db); err != nil {
		return errors.New("worker_probe")
	}
	return nil
}

func closureStoreWindow(ctx context.Context, db *store.DB, dir string, warm bool, commitsStart int64) (*closureStore, error) {
	policy := db.Policy()
	stats := db.Stats()
	window := &closureStore{
		Settings: closureSettings{
			Writer: policyJSON(policy.Writer), Reader: policyJSON(policy.Reader),
			ReaderCount: int64(stats.Reader.MaxOpenConnections), WriterMaxOpen: int64(stats.Writer.MaxOpenConnections),
			ReaderMaxOpen: int64(stats.Reader.MaxOpenConnections),
		},
		ConnectsWriter: stats.WriterConnects, ConnectsReader: stats.ReaderConnects,
		CommitsStart: commitsStart, CommitsEnd: db.Commits(),
	}
	if warm {
		probes, err := closureProbeWindow(ctx, db)
		if err != nil {
			return nil, err
		}
		window.Probes = probes
	} else {
		window.Probes = []closureProbe{}
	}
	path, err := closureStorePath(dir)
	if err != nil {
		return nil, err
	}
	wal, err := closureWALWindow(ctx, db, path)
	if err != nil {
		return nil, err
	}
	window.WAL = wal
	return window, nil
}

func policyJSON(p store.ConnPolicy) closurePolicy {
	return closurePolicy{
		ForeignKeys: p.ForeignKeys, BusyTimeoutMS: p.BusyTimeoutMS, CacheSize: p.CacheSize,
		MmapSize: p.MmapSize, JournalSizeLimit: p.JournalSizeLimit, JournalMode: p.JournalMode,
		Synchronous: p.Synchronous, QueryOnly: p.QueryOnly, AutoVacuum: p.AutoVacuum,
		FullFsync: p.FullFsync, CheckpointFullFsync: p.CheckpointFullFsync,
	}
}

func closureProbeWindow(ctx context.Context, db *store.DB) ([]closureProbe, error) {
	var probes []closureProbe
	for i := 0; i < 3; i++ {
		wait, commit, err := storebench.Probe(ctx, time.Now, time.Since, db.Write)
		if err != nil {
			return nil, errors.New("probe")
		}
		probes = append(probes, closureProbe{WaitNS: wait.Nanoseconds(), CommitNS: commit.Nanoseconds(), Ordinal: int64(i + 1)})
	}
	return probes, nil
}

func closureStorePath(dir string) (string, error) {
	path := filepath.Join(dir, "boxset.db")
	if _, err := os.Stat(path); err != nil {
		return "", errors.New("store_path")
	}
	return path, nil
}

func closureWALWindow(ctx context.Context, db *store.DB, path string) (closureWAL, error) {
	var w closureWAL
	err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `PRAGMA page_size`).Scan(&w.PageSize); err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`)
		return row.Scan(&w.CheckpointBusy, &w.LogFrames, &w.Checkpointed)
	})
	if err != nil {
		return w, errors.New("wal_read")
	}
	info, err := os.Stat(path)
	if err != nil {
		return w, errors.New("wal_db")
	}
	w.DBBytes = info.Size()
	if walInfo, err := os.Stat(path + "-wal"); err == nil {
		w.FileBytes = walInfo.Size()
	}
	return w, nil
}

// closureReadProcess snapshots one process window. A missing reading is an
// error, never zero.
func closureReadProcess(end int64) (closureProcess, error) {
	var p closureProcess
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	rss, hwm, err := closureProcMemory()
	if err != nil {
		return p, err
	}
	rchar, wchar, err := closureProcIO()
	if err != nil {
		return p, err
	}
	p.RSSStartBytes = rss
	p.RSSEndBytes = rss
	p.HWMBytes = hwm
	p.HeapStartBytes = int64(ms.HeapAlloc)
	p.HeapEndBytes = int64(ms.HeapAlloc)
	p.GoSysStartBytes = int64(ms.Sys)
	p.GoSysEndBytes = int64(ms.Sys)
	p.MallocsStart = int64(ms.Mallocs)
	p.MallocsEnd = int64(ms.Mallocs)
	p.AllocBytesStart = int64(ms.TotalAlloc)
	p.AllocBytesEnd = int64(ms.TotalAlloc)
	p.ReadBytesStart = rchar
	p.ReadBytesEnd = rchar
	p.WriteBytesStart = wchar
	p.WriteBytesEnd = wchar
	p.LocalEndNS = end
	return p, nil
}

func closureProcMemory() (rss, hwm int64, err error) {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0, 0, errors.New("proc_status")
	}
	seen := 0
	for line := range strings.Lines(string(data)) {
		switch {
		case strings.HasPrefix(line, "VmRSS:"):
			if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "VmRSS:")), "%d", &rss); err != nil {
				return 0, 0, errors.New("proc_rss")
			}
			rss *= 1024
			seen++
		case strings.HasPrefix(line, "VmHWM:"):
			if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "VmHWM:")), "%d", &hwm); err != nil {
				return 0, 0, errors.New("proc_hwm")
			}
			hwm *= 1024
			seen++
		}
	}
	if seen != 2 {
		return 0, 0, errors.New("proc_memory")
	}
	return rss, hwm, nil
}

func closureProcIO() (rchar, wchar int64, err error) {
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		return 0, 0, errors.New("proc_io")
	}
	var haveR, haveW bool
	for line := range strings.Lines(string(data)) {
		switch {
		case strings.HasPrefix(line, "rchar:"):
			if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "rchar:")), "%d", &rchar); err != nil {
				return 0, 0, errors.New("proc_rchar")
			}
			haveR = true
		case strings.HasPrefix(line, "wchar:"):
			if _, err := fmt.Sscanf(strings.TrimSpace(strings.TrimPrefix(line, "wchar:")), "%d", &wchar); err != nil {
				return 0, 0, errors.New("proc_wchar")
			}
			haveW = true
		}
	}
	if !haveR || !haveW || rchar < 0 || wchar < 0 || rchar > closureMaxCounter || wchar > closureMaxCounter {
		return 0, 0, errors.New("proc_io_shape")
	}
	return rchar, wchar, nil
}

func closureReadContainer() (closureContainer, error) {
	var c closureContainer
	current, err := closureReadCgroupInt("memory.current")
	if err != nil {
		return c, errors.New("memory_current")
	}
	peak, err := closureReadCgroupInt("memory.peak")
	if err != nil {
		return c, errors.New("memory_peak")
	}
	currentEnd, err := closureReadCgroupInt("memory.current")
	if err != nil {
		return c, errors.New("memory_current")
	}
	events, err := closureOOMEvents()
	if err != nil {
		return c, err
	}
	return closureContainer{
		CurrentStartBytes: current, CurrentEndBytes: currentEnd, PeakBytes: peak,
		OOMStart: events[0], OOMEnd: events[0], OOMKillStart: events[1], OOMKillEnd: events[1],
	}, nil
}

func closureReadCgroupInt(name string) (int64, error) {
	return readCgroupInt(name)
}

func closureOOMEvents() ([2]int64, error) {
	var out [2]int64
	data, err := os.ReadFile(filepath.Join(cgroupDir(), "memory.events"))
	if err != nil {
		return out, errors.New("memory_events")
	}
	haveOOM, haveKill := false, false
	for line := range strings.Lines(string(data)) {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || value < 0 {
			return out, errors.New("memory_events_shape")
		}
		switch fields[0] {
		case "oom":
			out[0], haveOOM = value, true
		case "oom_kill":
			out[1], haveKill = value, true
		}
	}
	if !haveOOM || !haveKill {
		return out, errors.New("memory_events_missing")
	}
	return out, nil
}

func closureDirBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			total += info.Size()
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}

func max64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// ---- build identity -------------------------------------------------------

func closureBuildIdentity() identity {
	return buildIdentityFromDebug()
}

func buildIdentityFromDebug() identity {
	bi, ok := debug.ReadBuildInfo()
	id := identity{digest: "", version: runtime.Version()}
	if !ok {
		return id
	}
	self, err := os.Executable()
	if err == nil {
		if data, err := readBounded(self, 32<<20); err == nil {
			id.digest = sha256Hex(data)
		}
	}
	id.tags = buildSetting("-tags")
	id.cgo = orDefault(buildSetting("CGO_ENABLED"), "true")
	id.trimpath = buildSetting("-trimpath") == "true"
	id.race = orDefault(buildSetting("-race"), "false")
	id.cover = buildSetting("-covermode")
	id.goos = runtime.GOOS
	id.goarch = runtime.GOARCH
	id.version = bi.GoVersion
	return id
}

func closureVerifyBuild(arm closureArm, id identity) error {
	build := closureCurrentBuild()
	if !reflect.DeepEqual(build, arm.Build) {
		return benchprofile.Invalid("build_identity")
	}
	_ = id
	return nil
}

// closureCurrentBuild is the executed binary's canonical build identity.
func closureCurrentBuild() benchprofile.Build {
	id := closureBuildIdentity()
	build := benchprofile.Build{
		GoVersion: id.version, GOOS: id.goos, GOARCH: id.goarch,
		Compiler: "gc", CGOEnabled: id.cgo != "false" && id.cgo != "0",
		Trimpath: id.trimpath, Race: id.race == "true", Coverage: id.cover != "",
		GOMAXPROCS: int64(runtime.GOMAXPROCS(0)),
	}
	build.Tags = closureBuildTags(id.tags)
	if build.Tags == nil {
		build.Tags = []string{}
	}
	build.Modules = closureModules()
	canonical, err := json.Marshal(build.Modules)
	if err != nil {
		build.Modules = []benchprofile.Module{}
		canonical, _ = json.Marshal(build.Modules)
	}
	build.ModulesHash = sha256Hex(canonical)
	return build
}

func closureBuildTags(raw string) []string {
	var tags []string
	for _, t := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
		if t == "benchqueryslow" {
			tags = append(tags, t)
		}
	}
	sort.Strings(tags)
	return tags
}

func closureModules() []benchprofile.Module {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return []benchprofile.Module{}
	}
	out := make([]benchprofile.Module, 0, len(bi.Deps))
	for _, dep := range bi.Deps {
		if dep.Replace != nil {
			continue
		}
		out = append(out, benchprofile.Module{Path: dep.Path, Version: dep.Version, Sum: dep.Sum})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func closureBuildDigest(b benchprofile.Build) string {
	data, err := json.Marshal(b)
	if err != nil {
		return ""
	}
	return sha256Hex(data)
}

// ---- small helpers --------------------------------------------------------

func readClosureFixtureManifest(dir string) (closureFixtureManifest, error) {
	data, err := readBounded(filepath.Join(dir, closureManifest), 1<<20)
	if err != nil {
		return closureFixtureManifest{}, err
	}
	var m closureFixtureManifest
	if err := json.Unmarshal(data, &m); err != nil || !closureManifestIsRecipe(m) || !closureDigest(m.Digest) {
		return closureFixtureManifest{}, errors.New("fixture_manifest")
	}
	return m, nil
}

func closureWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".samples-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, writeErr := tmp.Write(data)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	if closeErr := tmp.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		writeErr = os.Rename(name, path)
	}
	if writeErr != nil {
		_ = os.Remove(name)
	}
	return writeErr
}
