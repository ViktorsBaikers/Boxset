package main

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

func retentionNativeOutputOps(t *testing.T, target int, output io.Writer) retainOps {
	t.Helper()
	ops := realRetainOps()
	ops.nativeWrite = func(fd int, data []byte) (int, error) {
		if fd != target {
			t.Fatalf("native write reached foreign output %d, want %d", fd, target)
		}
		return output.Write(data)
	}
	return ops
}

func retentionOriginalNativeState() string {
	const limits = `[["0","18446744073709551615","18446744073709551615"],["1","18446744073709551615","18446744073709551615"],["2","18446744073709551615","18446744073709551615"],["3","8388608","18446744073709551615"],["4","0","18446744073709551615"],["5","18446744073709551615","18446744073709551615"],["6","4096","4096"],["8","8388608","8388608"],["9","18446744073709551615","18446744073709551615"],["10","18446744073709551615","18446744073709551615"],["11","4096","4096"],["12","819200","819200"],["13","0","0"],["14","0","0"],["15","18446744073709551615","18446744073709551615"]]`
	const root = `[["0","0","0","0"],["0","0","0","0"],[],["0000000000000000","00000000a80425fb","00000000a80425fb","00000000a80425fb","0000000000000000"],"0","2","1","0","0022",["0","1","2","3"],"init","init","/src"]`
	const shell = `[["1000","1000","1000","1000"],["1000","1000","1000","1000"],[],["0000000000000000","0000000000000000","0000000000000000","00000000a80425fb","0000000000000000"],"0","2","1","0","0022",["0","1","2","3"],"init","init","/src"]`
	const measured = `[["1000","1000","1000","1000"],["1000","1000","1000","1000"],[],["0000000000000000","0000000000000000","0000000000000000","0000000000000000","0000000000000000"],"1","2","1","0","0022",["0","1","2","3"],"init","init","/src"]`
	var out strings.Builder
	out.WriteString(`{"restore":["4093","16384","0000000000000000","0000000000000000"],"limits":`)
	out.WriteString(limits)
	out.WriteString(`,"variants":[`)
	for i, key := range []string{"pcapture1", "psource1", "pshell1", "parm1_head", "parm1_query", "parm1_base",
		"policy1_000", "policy1_001", "policy1_010", "policy1_011", "policy1_100", "policy1_101", "policy1_110", "policy1_111"} {
		if i != 0 {
			out.WriteByte(',')
		}
		out.WriteString(`["` + key + `",`)
		switch {
		case i == 2:
			out.WriteString(shell)
		case i < 6:
			out.WriteString(root)
		default:
			out.WriteString(measured)
		}
		out.WriteByte(']')
	}
	out.WriteString(`]}`)
	return out.String()
}

func init() {
	// Managed fixtures reexecute this binary before testing parses private arguments.
	if handled, status := child.Enter(os.Args[1:]); handled {
		os.Exit(status)
	}
	if len(os.Args) > 1 && os.Args[1] == "-bench-retain" {
		os.Exit(runRetain(os.Args[2:], os.Environ(), os.Stdin, os.Stdout, os.Stderr))
	}
}

func retentionRun(t *testing.T, env []string, expected retainExpectedPublication, args ...string) (int, string) {
	t.Helper()
	if len(args) > 0 && args[0] == "-bench-retain" {
		args = args[1:]
	}
	var out, errb bytes.Buffer
	status := runRetain(args, retentionFixtureEnvironment(expected, env), nil, &out, &errb)
	return status, out.String()
}

func retentionIdentityFixture(attempt string) retainIdentity {
	return retainIdentity{Schema: 1, Run: "bench-20261031T120000Z", Attempt: attempt,
		Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64),
		Protocol: strings.Repeat("c", 64), Fixture: strings.Repeat("d", 64), Build: strings.Repeat("e", 64)}
}

func retentionExpectedFixture(t *testing.T, original retainIdentity) retainExpectedPublication {
	t.Helper()
	a := fmt.Sprintf(`{"run":%q,"attempt":%q,"image":%q,"inputs":%q,"protocol":%q,"fixture":%q,"build":%q}`,
		original.Run, original.Attempt, original.Image, original.Inputs, original.Protocol, original.Fixture, original.Build)
	expected, err := parseRetainExpectedPublication(string(encodeJSON([2]any{a, nil})))
	if err != nil {
		t.Fatal(err)
	}
	return expected
}

func retentionActionFixture(t *testing.T, ops retainOps, expected retainExpectedPublication) *retainHeldInput {
	t.Helper()
	budget, err := newRetainBudget("10000", "5000", func() (int64, int64, error) { return 0, 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	return &retainHeldInput{ops: ops, budget: budget,
		owner: retainOwnerInput{expected: expected, context: expected.context}}
}

func retentionFixtureEnvironment(expected retainExpectedPublication, env []string) []string {
	return append(append([]string(nil), env...), "BOXSET_BENCH_ORIGINAL_CONTEXT7="+expected.raw,
		retainBudgetEnv+"=99999999999:500")
}

func retentionIdentityArgs(dir, attempt string) []string {
	identity := retentionIdentityFixture(attempt)
	return []string{"init", "-dir", dir, "-run", identity.Run, "-attempt", identity.Attempt,
		"-image", identity.Image, "-inputs", identity.Inputs, "-protocol", identity.Protocol,
		"-fixture", identity.Fixture, "-build", identity.Build}
}

func retentionHeldFixture(t *testing.T) (*retainHeldInput, [14]*os.File, *os.File) {
	t.Helper()
	h := &retainHeldInput{ops: realRetainOps()}
	var originals [14]*os.File
	dir := t.TempDir()
	for i, name := range retainObjectNames() {
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		h.files[i], originals[i] = file, file
		t.Cleanup(func() { _ = file.Close() }) // fixture cleanup
	}
	path := filepath.Join(dir, "checker")
	if err := os.WriteFile(path, []byte("owned checker reference"), 0500); err != nil {
		t.Fatal(err)
	}
	caller, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = caller.Close() }) // fixture cleanup
	fd, err := retainFcntl(caller.Fd(), syscall.F_DUPFD_CLOEXEC, 0, h.ops)
	if err != nil {
		t.Fatal(err)
	}
	h.checker = os.NewFile(fd, "checker-copy")
	originals[13] = h.checker
	t.Cleanup(func() { _ = originals[13].Close() }) // fixture cleanup
	return h, originals, caller
}

func retentionQFixture(t *testing.T) (*retainHeldInput, *retainBudget, [19]int64) {
	t.Helper()
	root := t.TempDir()
	directory, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	h := &retainHeldInput{ops: realRetainOps()}
	h.files[3] = directory
	h.owner.roots[2] = root
	h.owner.launch.origin = strings.Repeat("a", 32)
	h.owner.expected = retentionExpectedFixture(t, retentionIdentityFixture(strings.Repeat("1", 32)))
	budget, err := newRetainBudget("10000", "5000", func() (int64, int64, error) { return 0, 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	h.budget = budget
	t.Cleanup(func() {
		h.ops = realRetainOps()
		if err := h.close(budget); err != nil {
			t.Errorf("Q fixture release: %v", err)
		}
	})
	if err := h.createQNamespace(budget); err != nil {
		t.Fatal(err)
	}
	limits := [19]int64{3, 3, 3, 3, 3, 3, 3, 4, 5, 4, 3, 2, 4096, 4096, 4096, 4096, 262144, 262144, 8192}
	if err := h.validateQNamespace(limits, budget); err != nil {
		t.Fatal(err)
	}
	return h, budget, limits
}

func readTerminalBytes(t *testing.T, dir string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "terminal.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestBenchRetentionQSlotWriteFailure(t *testing.T) {
	h, budget, _ := retentionQFixture(t)
	h.owner.launch.purpose = "acquire"
	call, err := decodeRetainQCall(`["qcall1","diagnostic","main","1",null,["` +
		strings.Repeat("3", 64) + `","5000"],["0","after","before_begin",null,"0","5000"]]`)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.bindQCall(call, budget, 6000, false); err != nil {
		t.Fatal(err)
	}
	writes, closes := 0, 0
	h.ops.write = func(file *os.File, data []byte) (int, error) {
		writes++
		n, err := file.Write(data[:1])
		if err != nil {
			return n, err
		}
		return n, syscall.EIO
	}
	h.ops.close = func(file *os.File) error {
		if file == h.qWriters[9] {
			closes++
			return errors.Join(file.Close(), syscall.ENOSPC)
		}
		return file.Close()
	}
	failure := h.writeQSlot("dseen", []byte("ran\n"), budget)
	if retainReachedLeaf(failure) != "BD-QCONTROL:diagnostic:control_slots:write:complete_record:write" ||
		!errors.Is(failure, syscall.EIO) || !errors.Is(failure, syscall.ENOSPC) || writes != 1 || closes != 1 {
		t.Fatalf("actual partial writer and Close = %v, writes=%d closes=%d", failure, writes, closes)
	}
	var report bytes.Buffer
	if err := reportRetainFailure(&report, failure); err != nil {
		t.Fatal(err)
	}
	if report.String() != "retention: BD-QCONTROL:diagnostic:control_slots:write:complete_record:write\n"+
		"retention: BD-QCONTROL:diagnostic:control_slots:close:written_slot:status\n" {
		t.Fatalf("primary/cleanup relation = %q", report.String())
	}
	h.ops = realRetainOps()
	if err := h.writeQSlot("dseen", []byte("ran\n"), budget); retainReachedLeaf(err) !=
		"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
		t.Fatalf("partial original claim was reusable: %v", err)
	}
	prefix, err := h.readQRecord(9, 4, budget)
	if err != nil || string(prefix) != "r" {
		t.Fatalf("surviving original claim prefix = %q, %v", prefix, err)
	}
}

func TestBenchRetentionQMetadataFinalAdmission(t *testing.T) {
	directory, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = directory.Close() }() // read-only cleanup
	now := int64(0)
	budget, err := newRetainBudget("10000", "5000", func() (int64, int64, error) {
		return now / 100, now % 100 * 10000000, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	held := &retainHeldInput{ops: realRetainOps(), budget: budget}
	first, forbidden := 0, 0
	held.ops.fstat = func(fd int, value *syscall.Stat_t) error {
		first++
		err := syscall.Fstat(fd, value)
		now = budget.phaseEnd
		return err
	}
	value, err := held.qStat(int(directory.Fd()), budget)
	if err != nil || first != 1 || value.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		t.Fatalf("already-admitted late metadata = %#v, %v, calls=%d", value, err, first)
	}
	held.ops.fstat = func(int, *syscall.Stat_t) error { forbidden++; return syscall.EIO }
	held.ops.fstatAt = func(int, string, *syscall.Stat_t) error { forbidden++; return syscall.EIO }
	held.ops.fcntl = func(uintptr, int, int) (uintptr, error) { forbidden++; return 0, syscall.EIO }
	held.ops.openAt = func(int, string, int, os.FileMode) (*os.File, error) {
		forbidden++
		return nil, syscall.EIO
	}
	_, statErr := held.qStat(int(directory.Fd()), budget)
	statAtErr := held.qStatAt(int(directory.Fd()), ".", &value, budget)
	_, flagsErr := held.qFlags(int(directory.Fd()), budget)
	_, openErr := held.qOpen(int(directory.Fd()), ".", syscall.O_RDONLY|syscall.O_DIRECTORY, 0, budget)
	for _, err := range []error{statErr, statAtErr, flagsErr, openErr} {
		if retainReachedLeaf(err) != "BD-AUTHORITY:prepare:budget:check:original_lifetime:status" {
			t.Fatalf("new metadata admission after endpoint = %v", err)
		}
	}
	if forbidden != 0 || !held.frozen.Load() {
		t.Fatalf("post-endpoint metadata calls=%d frozen=%v", forbidden, held.frozen.Load())
	}
}

func TestBenchRetentionQSlotLease(t *testing.T) {
	h, budget, _ := retentionQFixture(t)
	h.owner.launch.purpose = "acquire"
	raw := `["qcall1","diagnostic","main","1",null,["` + strings.Repeat("3", 64) + `","5000"],["0","after","before_begin",null,"0","5000"]]`
	call, err := decodeRetainQCall(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.bindQCall(call, budget, 6000, false); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []string{"why", "seen", "rs", "callback", "../dseen"} {
		if err := h.writeQSlot(slot, []byte("ran\n"), budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:q_call:validate:operation:shape" {
			t.Fatalf("unregistered slot %q = %v", slot, err)
		}
	}
	if err := h.writeQSlot("envelope", []byte("{}"), budget); retainReachedLeaf(err) !=
		"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
		t.Fatalf("payload before callback claim = %v", err)
	}
	if err := h.writeQSlot("dwhy", []byte("type\n"), budget); err != nil {
		t.Fatal(err)
	}
	if err := h.writeQSlot("dseen", []byte("ran\n"), budget); retainReachedLeaf(err) !=
		"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
		t.Fatalf("callback claim after original shape refusal = %v", err)
	}
	refused, err := h.readQRecord(8, 5, budget)
	if err != nil || string(refused) != "type\n" {
		t.Fatalf("original refusal was overwritten: %q, %v", refused, err)
	}
	next, nextBudget, _ := retentionQFixture(t)
	next.owner.launch.purpose = "acquire"
	if err := next.bindQCall(call, nextBudget, 6000, false); err != nil {
		t.Fatal(err)
	}
	h, budget = next, nextBudget
	if err := h.writeQSlot("dseen", []byte("ran\n"), budget); err != nil {
		t.Fatal(err)
	}
	if err := h.writeQSlot("dseen", []byte("ran\n"), budget); retainReachedLeaf(err) !=
		"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
		t.Fatalf("duplicate original claim = %v", err)
	}
	if err := h.writeQSlot("dwhy", []byte("size\n"), budget); retainReachedLeaf(err) !=
		"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
		t.Fatalf("shape branch after callback claim = %v", err)
	}
	if err := h.writeQSlot("drs", []byte("255\n"), budget); err != nil {
		t.Fatal(err)
	}
	if err := h.writeQSlot("drs", []byte("256\n"), budget); retainReachedLeaf(err) !=
		"BD-QCONTROL:diagnostic:q_call:validate:operation:shape" {
		t.Fatalf("non-original redactor result = %v", err)
	}
	if err := h.writeQSlot("envelope", []byte("{}"), budget); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		index int
		want  string
	}{{7, "255\n"}, {8, ""}, {9, "ran\n"}, {18, "{}"}} {
		got, err := h.readQRecord(test.index, h.owner.expected.qSlotLimit(test.index), budget)
		if err != nil || string(got) != test.want {
			t.Fatalf("original slot %d = %q, %v; want %q", test.index, got, err, test.want)
		}
	}
}

func TestBenchRetentionObservationOutcome(t *testing.T) {
	for _, test := range []struct{ boundary, check, selected, want string }{
		{"BD-AUTHORITY:prepare:budget:read:monotonic_clock:read", "read", "failed", "unavailable"},
		{"BD-PUBLISH:publish:run:sync:published_directory:sync", "sync", "failed", "unavailable"},
		{"BD-AUTHORITY:prepare:budget:check:original_lifetime:status", "status", "unavailable", "failed"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:tar:single_regular:shape", "shape", "failed", "failed"},
		{"BD-AUTHORITY:prepare:budget:read:monotonic_clock:read", "read", "ineligible", "ineligible"},
		{"BD-PUBLISH:publish:run:sync:published_directory:sync", "sync", "ineligible", "ineligible"},
		{"BD-AUTHORITY:prepare:budget:check:original_lifetime:status", "status", "ineligible", "ineligible"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status", "status", "unavailable", "unavailable"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status", "status", "failed", "failed"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status", "status", "ineligible", "ineligible"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:read", "read", "failed", "unavailable"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:redact:stream:status", "status", "unavailable", "failed"},
	} {
		if got := retainObservationOutcome(test.boundary, test.check, test.selected); got != test.want {
			t.Fatalf("%s %s/%s outcome = %s; want %s", test.boundary, test.check, test.selected, got, test.want)
		}
	}
	for _, test := range []struct{ boundary, selected, want string }{
		{"BD-AUTHORITY:prepare:budget:read:monotonic_clock:read", "failed", "unavailable"},
		{"BD-AUTHORITY:prepare:budget:read:monotonic_clock:read", "ineligible", "ineligible"},
		{"BD-AUTHORITY:prepare:budget:check:original_lifetime:status", "unavailable", "failed"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status", "unavailable", "unavailable"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status", "failed", "failed"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:read", "failed", "unavailable"},
		{"BD-CHILD-DIAG:diagnostic:child_envelope:redact:stream:status", "unavailable", "failed"},
	} {
		t.Run(test.want, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			identity := retentionIdentityFixture(strings.Repeat("1", 32))
			expected := retentionExpectedFixture(t, identity)
			if status, output := retentionRun(t, nil, expected, retentionIdentityArgs(dir, identity.Attempt)...); status != 0 {
				t.Fatalf("original init = %d, %q", status, output)
			}
			if status, output := retentionRun(t, nil, expected, "event", "-dir", dir,
				"-boundary", test.boundary, "-family", "observation_auto", "-outcome", test.selected,
				"-reason", "observation_failed"); status != 0 {
				t.Fatalf("typed observation event = %d, %q", status, output)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Count(raw, []byte{'\n'}) != 1 || !bytes.HasSuffix(raw, []byte{'\n'}) {
				t.Fatalf("event framing = %q", raw)
			}
			event, sourceOrder, err := decodeEvent(bytes.TrimSuffix(raw, []byte{'\n'}), identity, expected)
			if err != nil || sourceOrder != 0 || event.BoundaryID != test.boundary ||
				event.Family != "observation" || event.Outcome != test.want ||
				event.Reason != "observation_failed" || event.OriginalExit.Unavailable || event.OriginalExit.Value != 0 {
				t.Fatalf("retained classified original event = %#v, source=%d, %v", event, sourceOrder, err)
			}
		})
	}
}

func TestBenchRetentionChildDiagUnavailableRelation(t *testing.T) {
	const childDiagTransfer = "BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status"
	t.Run("unavailable is non-actionable and completes with primary none", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		identity := retentionIdentityFixture(strings.Repeat("1", 32))
		expected := retentionExpectedFixture(t, identity)
		if status, output := retentionRun(t, nil, expected, retentionIdentityArgs(dir, identity.Attempt)...); status != 0 {
			t.Fatalf("init = %d, %q", status, output)
		}
		if status, output := retentionRun(t, nil, expected, "event", "-dir", dir,
			"-boundary", childDiagTransfer, "-family", "observation_auto", "-outcome", "unavailable",
			"-reason", "observation_failed"); status != 0 {
			t.Fatalf("unavailable event = %d, %q", status, output)
		}
		raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		event, sourceOrder, err := decodeEvent(bytes.TrimSuffix(raw, []byte{'\n'}), identity, expected)
		if err != nil || sourceOrder != 0 || event.BoundaryID != childDiagTransfer ||
			event.Family != "observation" || event.Outcome != "unavailable" || event.Check != "status" ||
			event.Reason != "observation_failed" {
			t.Fatalf("retained unavailable event = %#v, source=%d, %v", event, sourceOrder, err)
		}
		if status, output := retentionRun(t, nil, expected, "recount", "-dir", dir); status != 0 || output != "1 none diagnostic\n" {
			t.Fatalf("recount = %d, %q; want 1 none diagnostic", status, output)
		}
		if status, output := retentionRun(t, nil, expected, "terminal", "-dir", dir,
			"-state", "complete", "-generation", "1", "-primary", "none",
			"-last-stage", "diagnostic", "-last-operation", "1", "-child-exit", "0",
			"-artifact-state", "durable", "-work-state", "private_retained",
			"-published=true", "-event-count", "1"); status != 0 {
			t.Fatalf("complete terminal with primary none = %d, %q", status, output)
		}
		term, err := decodeTerminal(readTerminalBytes(t, dir), identity, expected)
		if err != nil || term.State != "complete" || string(term.Primary) != `"none"` {
			t.Fatalf("complete terminal = %+v, %v", term, err)
		}
	})
	t.Run("failed child-diag stays actionable and rejects complete", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		identity := retentionIdentityFixture(strings.Repeat("2", 32))
		expected := retentionExpectedFixture(t, identity)
		if status, output := retentionRun(t, nil, expected, retentionIdentityArgs(dir, identity.Attempt)...); status != 0 {
			t.Fatalf("init = %d, %q", status, output)
		}
		if status, output := retentionRun(t, nil, expected, "event", "-dir", dir,
			"-boundary", childDiagTransfer, "-family", "observation_auto", "-outcome", "failed",
			"-reason", "observation_failed"); status != 0 {
			t.Fatalf("failed event = %d, %q", status, output)
		}
		if status, output := retentionRun(t, nil, expected, "recount", "-dir", dir); status != 0 || output != "1 1 diagnostic\n" {
			t.Fatalf("recount = %d, %q; want 1 1 diagnostic", status, output)
		}
		before := readTerminalBytes(t, dir)
		if status, _ := retentionRun(t, nil, expected, "terminal", "-dir", dir,
			"-state", "complete", "-generation", "1", "-primary", "1",
			"-last-stage", "diagnostic", "-last-operation", "1", "-child-exit", "0",
			"-artifact-state", "durable", "-work-state", "private_retained",
			"-published=true", "-event-count", "1"); status == 0 {
			t.Fatal("complete terminal with an actionable child-diag primary was accepted")
		}
		if !bytes.Equal(before, readTerminalBytes(t, dir)) {
			t.Fatal("rejected complete terminal changed the previous terminal")
		}
		if status, output := retentionRun(t, nil, expected, "terminal", "-dir", dir,
			"-state", "failed", "-generation", "1", "-primary", "1",
			"-last-stage", "diagnostic", "-last-operation", "1", "-child-exit", "0",
			"-artifact-state", "durable", "-work-state", "private_retained",
			"-published=false", "-event-count", "1"); status != 0 {
			t.Fatalf("failed terminal = %d, %q", status, output)
		}
	})
	t.Run("unavailable on another boundary stays actionable", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		identity := retentionIdentityFixture(strings.Repeat("3", 32))
		expected := retentionExpectedFixture(t, identity)
		if status, output := retentionRun(t, nil, expected, retentionIdentityArgs(dir, identity.Attempt)...); status != 0 {
			t.Fatalf("init = %d, %q", status, output)
		}
		if status, output := retentionRun(t, nil, expected, "event", "-dir", dir,
			"-boundary", "BD-AUTHORITY:prepare:budget:read:monotonic_clock:read",
			"-family", "observation_auto", "-outcome", "failed",
			"-reason", "observation_failed"); status != 0 {
			t.Fatalf("read observation event = %d, %q", status, output)
		}
		if status, output := retentionRun(t, nil, expected, "recount", "-dir", dir); status != 0 || output != "1 1 prepare\n" {
			t.Fatalf("recount = %d, %q; want 1 1 prepare", status, output)
		}
	})
}

func TestBenchRetentionProtocol(t *testing.T) {
	t.Run("original publication ingress requires canonical explicit pair", func(t *testing.T) {
		a := `{"run":"bench-20261031T120000Z","attempt":"11111111111111111111111111111111","image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","inputs":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","protocol":"56f25580d210ddc76388c5f2bbe7c0953d0b87998f8ee69ad6c327fa4ac7f42b","fixture":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd","build":"eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"}`
		p := []string{"sha256:" + strings.Repeat("a", 64), strings.Repeat("b", 64),
			"56f25580d210ddc76388c5f2bbe7c0953d0b87998f8ee69ad6c327fa4ac7f42b",
			strings.Repeat("d", 64), strings.Repeat("e", 64)}
		base := string(encodeJSON([]any{a, nil}))
		expected, err := parseRetainExpectedPublication(base)
		if err != nil || expected.kind != retainExpectedAcquire || expected.m06() || expected.context != a {
			t.Fatalf("explicit absent publication = %+v, %v", expected, err)
		}
		qualified := string(encodeJSON([]any{a, p}))
		expected, err = parseRetainExpectedPublication(qualified)
		if err != nil || !expected.m06() || expected.raw != qualified || expected.context != a {
			t.Fatalf("test-owner publication projection = %+v, %v", expected, err)
		}
		for _, bad := range []string{a, string(encodeJSON(a)), "null", `[]`, `["x",null]`,
			base + "\n", " " + base, "[" + string(encodeJSON(a)) + "]",
			"[" + string(encodeJSON(a)) + ",false]", qualified + ",null", strings.Repeat(" ", 1025)} {
			if _, err := parseRetainExpectedPublication(bad); retainReachedLeaf(err) !=
				"BD-AUTHORITY:prepare:context:validate:original_record:shape" {
				t.Fatalf("original malformed pair %q = %v", bad, err)
			}
		}
		for index := range p {
			changed := append([]string(nil), p...)
			if index == 0 {
				changed[index] = "sha256:" + strings.Repeat("f", 64)
			} else {
				changed[index] = strings.Repeat("f", 64)
			}
			_, err := parseRetainExpectedPublication(string(encodeJSON([]any{a, changed})))
			if retainReachedLeaf(err) != "BD-AUTHORITY:prepare:context:validate:publication_binding:identity" {
				t.Fatalf("opposed original publication field %d = %v", index, err)
			}
		}
		if _, err := retainExpectedEnvironment([]string{
			"BOXSET_BENCH_ORIGINAL_CONTEXT7=" + base, "BOXSET_BENCH_ORIGINAL_CONTEXT7=" + base}); err == nil {
			t.Fatal("duplicate original expected context accepted")
		}
		if _, err := retainExpectedEnvironment(nil); err == nil {
			t.Fatal("missing original expected context became base")
		}
		id := expected.identity
		id.Attempt = strings.Repeat("2", 32)
		if err := expected.matches(id); retainReachedLeaf(err) !=
			"BD-AUTHORITY:prepare:context:validate:actual_binding:identity" {
			t.Fatalf("opposed held acquisition = %v", err)
		}
	})
	t.Run("Q namespace collision keeps original references and completed prefix", func(t *testing.T) {
		h, budget, limits := retentionQFixture(t)
		if err := h.writeQRecord(0, 3, []byte("123"), budget); err != nil {
			t.Fatal(err)
		}
		original := h.q
		if err := h.createQNamespace(budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:open:control_roots:read" {
			t.Fatalf("original namespace collision = %v", err)
		}
		if h.q != original {
			t.Fatal("collision discarded or replaced original references")
		}
		if err := h.validateQNamespace(limits, budget); err != nil {
			t.Fatal(err)
		}
		data, err := h.readQRecord(0, 3, budget)
		if err != nil || string(data) != "123" {
			t.Fatalf("collision changed completed prefix = %q, %v", data, err)
		}
	})
	t.Run("Q directory substitution refuses without following alias", func(t *testing.T) {
		h, budget, limits := retentionQFixture(t)
		if err := h.writeQRecord(15, 4096, []byte("original"), budget); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(h.qPath, "f")
		if err := os.Rename(path, path+".survivor"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(path+".survivor", path); err != nil {
			t.Fatal(err)
		}
		if err := h.validateQNamespace(limits, budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity" {
			t.Fatalf("aliased original directory = %v", err)
		}
		data, err := os.ReadFile(filepath.Join(path+".survivor", "terr"))
		if err != nil || string(data) != "original" {
			t.Fatalf("directory refusal changed retained bytes = %q, %v", data, err)
		}
	})
	t.Run("Q hardlink collision cannot reset either original name", func(t *testing.T) {
		h, budget, limits := retentionQFixture(t)
		if err := h.writeQRecord(0, 3, []byte("255"), budget); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(h.qPath, "st")
		alias := filepath.Join(h.qPath, "foreign")
		if err := os.Link(path, alias); err != nil {
			t.Fatal(err)
		}
		if err := h.validateQNamespace(limits, budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity" {
			t.Fatalf("linked retained namespace = %v", err)
		}
		if err := h.writeQRecord(0, 3, []byte("0"), budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity" {
			t.Fatalf("linked original writer = %v", err)
		}
		for _, name := range []string{path, alias} {
			data, err := os.ReadFile(name)
			if err != nil || string(data) != "255" {
				t.Fatalf("link refusal changed retained prefix = %q, %v", data, err)
			}
		}
	})
	t.Run("Q call preserves exact typed source operands", func(t *testing.T) {
		raw := `["qcall1","encode","main","1",null,["before",["4","4","1","0","1","4294967296","0","true","true","0"],"1001"],["0","before","before_begin",null,"1","1000"]]`
		call, err := decodeRetainQCall(raw)
		if err != nil || call.operation != "encode" || call.generation != 1 ||
			call.stage != "before" || call.facts[5] != "4294967296" ||
			call.end != 1001 || call.source.start != 1 || call.source.allowance != 1000 {
			t.Fatalf("original call = %+v, %v", call, err)
		}
		for _, bad := range []string{
			raw + "\n", " " + raw, strings.Replace(raw, `"main"`, `"sampler"`, 1),
			strings.Replace(raw, `"1",null`, `"0",null`, 1),
			strings.Replace(raw, `"1",null`, `"01",null`, 1),
			strings.Replace(raw, `"1",null`, `"2",null`, 1),
			strings.Replace(raw, `"true","true"`, `"1","true"`, 1),
			strings.Replace(raw, `"before_begin",null`, `"after_begin",null`, 1),
			strings.Replace(raw, `"before_begin"`, `"unknown_phase"`, 1),
			strings.Replace(raw, `"1001"]`, `"1001","extra"]`, 1),
		} {
			if _, err := decodeRetainQCall(bad); err == nil {
				t.Fatalf("accepted malformed original call %q", bad)
			}
		}
	})
	t.Run("Q role environments replace poisoned values without cross-role exports", func(t *testing.T) {
		raw := `["qcall1","encode","main","1",null,["before",["4","4","1","0","1","4294967296","0","true","true","0"],"1001"],["0","before","before_begin",null,"1","1000"]]`
		call, err := decodeRetainQCall(raw)
		if err != nil {
			t.Fatal(err)
		}
		h := &retainHeldInput{qPath: t.TempDir()}
		id := retentionIdentityFixture(strings.Repeat("1", 32))
		h.owner.expected = retentionExpectedFixture(t, id)
		common := "BOXSET_BENCH_ORIGINAL_CONTEXT7=" + h.owner.expected.raw
		h.owner.launch.raw = strings.Join([]string{"launch1", "acquire", strings.Repeat("a", 64),
			strings.Repeat("b", 64), strings.Repeat("c", 64), "epoch", "owner",
			strings.Repeat("d", 64), strings.Repeat("e", 64), strings.Repeat("f", 64),
			strings.Repeat("0", 64), "W1", "slot", id.Run, id.Attempt, strings.Repeat("2", 32)}, ":")
		if _, err := parseRetainLaunch(h.owner.launch.raw); err != nil {
			t.Fatal(err)
		}
		base := []string{"PATH=/usr/bin:/bin", "HOME=/fixture"}
		for _, name := range []string{"T", "STAGE", "RUNID", "IMG", "INPUTS", "HAVE_BENCHDATA",
			"TOPO_CPUS", "TOPO_CORES", "TOPO_TPC", "TOPO_SIBOUT", "TOPO_NUMA",
			"FACT_MEM", "FACT_SWAP", "FACT_CPUSET", "FACT_RO", "BENCHLIST", "TOPO_SIBLIST",
			"CID", "PROCROOT", "SYSROOT", "BOXSET_BENCH_Q_CALL", "BOXSET_BENCH_Q_LAUNCH",
			retainBudgetEnv, "DR_NAME", "DR_CAP", "DR_R", "DR_WHY", "DR_SEEN", "DR_RS", "DR_OUT",
			"TAR_FILETYPE", "TAR_REALNAME", "TAR_SIZE", "BOXSET_BENCH_ORIGINAL_CONTEXT7"} {
			base = append(base, name+"=poison-one", name+"=poison-two")
		}
		checkConsumer := func(role string, source retainQCall, projected []string, name string) {
			t.Helper()
			env := append([]string(nil), projected...)
			wantGNU := retainGNUValues{}
			if role == "callback" {
				env = append(env, "TAR_FILETYPE=f", "TAR_REALNAME="+name, "TAR_SIZE=00017")
				wantGNU = retainGNUValues{fileType: "f", name: name, size: "00017"}
			}
			got, err := h.validateRoleEnvironment(role, source, env, "1001", "1000")
			if err != nil || got != wantGNU {
				t.Fatalf("%s consumer = %#v, %v; want %#v", role, got, err, wantGNU)
			}
			for i, entry := range env {
				key, _, _ := strings.Cut(entry, "=")
				if !retainRoleKey(key) && key != "BOXSET_BENCH_ORIGINAL_CONTEXT7" {
					continue
				}
				missing := append([]string(nil), env[:i]...)
				missing = append(missing, env[i+1:]...)
				if _, err := h.validateRoleEnvironment(role, source, missing, "1001", "1000"); err == nil {
					t.Fatalf("%s consumer accepted missing %s", role, key)
				}
				duplicate := append(append([]string(nil), env...), entry)
				if _, err := h.validateRoleEnvironment(role, source, duplicate, "1001", "1000"); err == nil {
					t.Fatalf("%s consumer accepted duplicate %s", role, key)
				}
				if strings.HasPrefix(key, "TAR_") {
					continue
				}
				opposed := append([]string(nil), env...)
				opposed[i] = key + "=opposed"
				if _, err := h.validateRoleEnvironment(role, source, opposed, "1001", "1000"); err == nil {
					t.Fatalf("%s consumer accepted opposed %s", role, key)
				}
			}
			for _, poison := range []string{"DR_UNSELECTED=poison", "CID=poison",
				"BOXSET_BENCH_Q_CALL", "BOXSET_BENCH_ORIGINAL_CONTEXT7"} {
				bad := append(append([]string(nil), env...), poison)
				if _, err := h.validateRoleEnvironment(role, source, bad, "1001", "1000"); err == nil {
					t.Fatalf("%s consumer accepted unselected or malformed entry %q", role, poison)
				}
			}
			if role != "callback" {
				bad := append(append([]string(nil), env...), "TAR_FILETYPE=f")
				if _, err := h.validateRoleEnvironment(role, source, bad, "1001", "1000"); err == nil {
					t.Fatalf("%s consumer accepted callback-only GNU metadata", role)
				}
				return
			}
			for _, raw := range []string{"TAR_FILETYPE=", "TAR_FILETYPE=d", "TAR_REALNAME=",
				"TAR_REALNAME=unselected", "TAR_SIZE=", "TAR_SIZE=-1", "TAR_SIZE=not_digits"} {
				key, value, _ := strings.Cut(raw, "=")
				bad := append([]string(nil), env...)
				for i, entry := range bad {
					if strings.HasPrefix(entry, key+"=") {
						bad[i] = raw
					}
				}
				want := wantGNU
				switch key {
				case "TAR_FILETYPE":
					want.fileType = value
				case "TAR_REALNAME":
					want.name = value
				case "TAR_SIZE":
					want.size = value
				}
				got, err := h.validateRoleEnvironment(role, source, bad, "1001", "1000")
				if err != nil || got != want {
					t.Fatalf("present GNU input %q did not reach its original predicate: %#v, %v", raw, got, err)
				}
			}
			auxiliary := append(append([]string(nil), env...), "TAR_CTIME=123.000")
			if got, err := h.validateRoleEnvironment(role, source, auxiliary, "1001", "1000"); err != nil || got != wantGNU {
				t.Fatalf("unconsumed GNU metadata changed original inputs: %#v, %v", got, err)
			}
		}
		env, err := h.roleEnvironment("encode-awk", call, id, base, "1001", "1000", 8192)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{"PATH=/usr/bin:/bin", "HOME=/fixture", common, "T=" + h.qPath,
			"STAGE=before", "RUNID=bench-20261031T120000Z", "IMG=sha256:" + strings.Repeat("a", 64),
			"INPUTS=" + strings.Repeat("b", 64), "HAVE_BENCHDATA=0",
			"TOPO_CPUS=4", "TOPO_CORES=4", "TOPO_TPC=1", "TOPO_SIBOUT=0", "TOPO_NUMA=1",
			"FACT_MEM=4294967296", "FACT_SWAP=0", "FACT_CPUSET=true", "FACT_RO=true"}
		if strings.Join(env, "\x00") != strings.Join(want, "\x00") {
			t.Fatalf("encode role environment = %q", env)
		}
		checkConsumer("encode-awk", call, env, "")
		if _, err := h.roleEnvironment("callback", call, id, base, "1001", "1000", 8192); err == nil {
			t.Fatal("encode call qualified callback role")
		}
		diagnostic := `["qcall1","diagnostic","main","1",null,["` + strings.Repeat("3", 64) + `","1001"],["0","after","before_begin",null,"1","1000"]]`
		call, err = decodeRetainQCall(diagnostic)
		if err != nil {
			t.Fatal(err)
		}
		listing, err := h.roleEnvironment("listing", call, id, base, "1001", "1000", 8192)
		if err != nil || strings.Join(listing, "\x00") !=
			strings.Join([]string{"PATH=/usr/bin:/bin", "HOME=/fixture", common, "DR_NAME=closure-diagnostic.json"}, "\x00") {
			t.Fatalf("listing role context = %q, %v", listing, err)
		}
		checkConsumer("listing", call, listing, "")
		callback, err := h.roleEnvironment("callback", call, id, base, "1001", "1000", 8192)
		if err != nil {
			t.Fatal(err)
		}
		expected := []string{"PATH=/usr/bin:/bin", "HOME=/fixture", common, "DR_NAME=closure-diagnostic.json",
			"BOXSET_BENCH_Q_CALL=" + diagnostic, "BOXSET_BENCH_Q_LAUNCH=" + h.owner.launch.raw,
			"BOXSET_BENCH_ORIGINAL_BUDGET_CS=1001:1000", "DR_CAP=8192", "DR_R=/proc/self/fd/4",
			"DR_WHY=" + h.qPath + "/dwhy", "DR_SEEN=" + h.qPath + "/dseen", "DR_RS=" + h.qPath + "/drs",
			"DR_OUT=" + h.qPath + "/diag/envelope"}
		if strings.Join(callback, "\x00") != strings.Join(expected, "\x00") {
			t.Fatalf("callback original context = %q", callback)
		}
		checkConsumer("callback", call, callback, "closure-diagnostic.json")
		for _, cap := range []int64{0, 8193, 974847, 974848, 2097152} {
			if _, err := h.roleEnvironment("callback", call, id, base, "1001", "1000", cap); err == nil {
				t.Fatalf("accepted unqualified envelope budget %d", cap)
			}
		}
		overlap := `["qcall1","overlap","sampler","1",null,["during_live"," 0 1 2 3"," 4 5","` +
			strings.Repeat("3", 64) + `","/proc","/sys","1001"],["1","during_live","before_begin",null,"1","1000"]]`
		call, err = decodeRetainQCall(overlap)
		if err != nil {
			t.Fatal(err)
		}
		projected, err := h.roleEnvironment("overlap-awk", call, id, base, "1001", "1000", 8192)
		expected = []string{"PATH=/usr/bin:/bin", "HOME=/fixture", common, "T=" + h.qPath,
			"BENCHLIST= 0 1 2 3", "TOPO_SIBLIST= 4 5", "CID=" + strings.Repeat("3", 64),
			"PROCROOT=/proc", "SYSROOT=/sys"}
		if err != nil || strings.Join(projected, "\x00") != strings.Join(expected, "\x00") {
			t.Fatalf("overlap original spelling or role isolation = %q, %v", projected, err)
		}
		checkConsumer("overlap-awk", call, projected, "")
		sample := `["qcall1","sample","main","1",null,["docs/spikes/issue-drafts","2","` +
			strings.Repeat("3", 64) + `","1001"],["0","after","before_begin",null,"1","1000"]]`
		call, err = decodeRetainQCall(sample)
		if err != nil {
			t.Fatal(err)
		}
		projected, err = h.roleEnvironment("listing", call, id, base, "1001", "1000", 8192)
		if err != nil || strings.Join(projected, "\x00") !=
			strings.Join([]string{"PATH=/usr/bin:/bin", "HOME=/fixture", common, "DR_NAME=s5-tools.md"}, "\x00") {
			t.Fatalf("sample listing selection = %q, %v", projected, err)
		}
		checkConsumer("listing", call, projected, "")
		projected, err = h.roleEnvironment("callback", call, id, base, "1001", "1000", 8192)
		expected = []string{"PATH=/usr/bin:/bin", "HOME=/fixture", common, "DR_NAME=s5-tools.md",
			"BOXSET_BENCH_Q_CALL=" + sample, "BOXSET_BENCH_Q_LAUNCH=" + h.owner.launch.raw,
			"BOXSET_BENCH_ORIGINAL_BUDGET_CS=1001:1000", "DR_CAP=65536", "DR_R=/proc/self/fd/4",
			"DR_WHY=" + h.qPath + "/dwhy", "DR_SEEN=" + h.qPath + "/dseen", "DR_RS=" + h.qPath + "/drs",
			"DR_OUT=" + h.qPath + "/p/s5-tools.md"}
		if err != nil || strings.Join(projected, "\x00") != strings.Join(expected, "\x00") {
			t.Fatalf("sample callback projection = %q, %v", projected, err)
		}
		checkConsumer("callback", call, projected, "s5-tools.md")
	})
	t.Run("Q active original writer cannot be replaced or consumed as a status", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		original, err := h.openQWriter(0, 3, budget)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.writeQRecord(0, 3, []byte("0"), budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
			t.Fatalf("active original writer replacement = %v", err)
		}
		data, err := h.readQRecord(0, 3, budget)
		if data != nil || retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
			t.Fatalf("active original writer consumed as a result = %q, %v", data, err)
		}
		if h.qWriters[0] != original {
			t.Fatal("failed contender replaced original owned writer")
		}
		if _, err := original.Write([]byte("7")); err != nil {
			t.Fatalf("failed contender closed original owned writer: %v", err)
		}
		if err := h.closeQWriter(0); err != nil {
			t.Fatal(err)
		}
		data, err = h.readQRecord(0, 3, budget)
		if err != nil || string(data) != "7" {
			t.Fatalf("original writer last-use result = %q, %v", data, err)
		}
	})
	t.Run("Q rooted read preserves original offset and empty bytes", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		data, err := h.readQRecord(0, 3, budget)
		if err != nil || len(data) != 0 {
			t.Fatalf("initial retained bytes = %q, %v", data, err)
		}
		if err := h.writeQRecord(0, 3, []byte("255"), budget); err != nil {
			t.Fatal(err)
		}
		if _, err := h.q[3].Seek(2, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		data, err = h.readQRecord(0, 3, budget)
		if err != nil || string(data) != "255" {
			t.Fatalf("complete original read = %q, %v", data, err)
		}
		offset, err := h.q[3].Seek(0, io.SeekCurrent)
		if err != nil || offset != 2 {
			t.Fatalf("borrowed pin offset changed = %d, %v", offset, err)
		}
	})
	t.Run("Q short nonprogress read cannot become a complete status", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		if err := h.writeQRecord(0, 3, []byte("255"), budget); err != nil {
			t.Fatal(err)
		}
		h.ops.pread = func(fd int, data []byte, offset int64) (int, error) {
			if offset == 0 {
				return syscall.Pread(fd, data[:1], offset)
			}
			return 0, nil
		}
		data, err := h.readQRecord(0, 3, budget)
		if data != nil || retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:read:bounded_input:read" {
			t.Fatalf("incomplete original read = %q, %v", data, err)
		}
		surviving, readErr := os.ReadFile(filepath.Join(h.qPath, "st"))
		if readErr != nil || string(surviving) != "255" {
			t.Fatalf("read refusal changed retained bytes = %q, %v", surviving, readErr)
		}
	})
	t.Run("Q read rejects replacement and overbound retained source", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		path := filepath.Join(h.qPath, "st")
		if err := os.WriteFile(path, []byte("1000"), 0600); err != nil {
			t.Fatal(err)
		}
		data, err := h.readQRecord(0, 3, budget)
		if data != nil || retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:retained_bytes:bounds" {
			t.Fatalf("overbound retained read = %q, %v", data, err)
		}
		if err := os.Rename(path, path+".survivor"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("0"), 0600); err != nil {
			t.Fatal(err)
		}
		data, err = h.readQRecord(0, 3, budget)
		if data != nil || retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity" {
			t.Fatalf("replaced retained read = %q, %v", data, err)
		}
	})
	t.Run("Q actual slot and directory releases keep distinct outcomes and bytes", func(t *testing.T) {
		for _, item := range []struct {
			index int
			leaf  string
		}{{3, "BD-QCONTROL:diagnostic:control_slots:close:held_slot:status"},
			{0, "BD-QCONTROL:diagnostic:control_slots:close:control_roots:status"}} {
			t.Run(strconv.Itoa(item.index), func(t *testing.T) {
				h, budget, _ := retentionQFixture(t)
				path := filepath.Join(h.qPath, "st")
				if err := h.writeQRecord(0, 3, []byte("0"), budget); err != nil {
					t.Fatal(err)
				}
				target, calls := h.q[item.index], 0
				h.ops.close = func(file *os.File) error {
					if err := file.Close(); err != nil {
						return err
					}
					if file == target {
						calls++
						return syscall.EIO
					}
					return nil
				}
				if err := h.closeQ(budget); retainReachedLeaf(err) != item.leaf {
					t.Fatalf("actual Q release result = %v", err)
				}
				if err := h.closeQ(budget); err != nil || calls != 1 {
					t.Fatalf("release retried: calls=%d error=%v", calls, err)
				}
				for index, file := range h.q {
					if file != nil {
						t.Fatalf("returned release retained owned reference %d", index)
					}
				}
				data, err := os.ReadFile(path)
				if err != nil || string(data) != "0" {
					t.Fatalf("failed release erased completed original bytes = %q, %v", data, err)
				}
			})
		}
	})
	t.Run("Q original work duplicate and Close errors never release caller", func(t *testing.T) {
		caller, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = caller.Close() }() // read-only cleanup
		ops := realRetainOps()
		ops.fcntl = func(fd uintptr, operation, value int) (uintptr, error) {
			if fd != caller.Fd() || operation != syscall.F_DUPFD_CLOEXEC || value != 0 {
				t.Fatalf("different original relay operation: %d/%d/%d", fd, operation, value)
			}
			return 0, syscall.EMFILE
		}
		budget, err := newRetainBudget("10000", "5000", func() (int64, int64, error) { return 0, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		h := &retainHeldInput{ops: ops}
		if err := h.relayWork(int(caller.Fd()), budget); retainReachedLeaf(err) !=
			"BD-AUTHORITY:execution:work:dup:relay_copy:status" || h.workRelay != nil {
			t.Fatalf("failed original duplicate disposition = %v", err)
		}
		h.ops = realRetainOps()
		if err := h.relayWork(int(caller.Fd()), budget); err != nil {
			t.Fatal(err)
		}
		target, calls := h.workRelay, 0
		h.ops.close = func(file *os.File) error {
			if file != target {
				t.Fatal("relay release targeted original caller")
			}
			calls++
			if err := file.Close(); err != nil {
				return err
			}
			return syscall.EIO
		}
		if err := h.close(budget); retainReachedLeaf(err) !=
			"BD-AUTHORITY:execution:work:close:relay_copy:status" {
			t.Fatalf("actual relay Close = %v", err)
		}
		if err := h.close(budget); err != nil || h.workRelay != nil || calls != 1 {
			t.Fatalf("consumed relay retried: calls=%d error=%v", calls, err)
		}
		if _, err := caller.Stat(); err != nil {
			t.Fatalf("caller was consumed: %v", err)
		}
	})
	t.Run("Q retained slot exact cap preserves inode and rejects excess before reset", func(t *testing.T) {
		h, budget, limits := retentionQFixture(t)
		path := filepath.Join(h.qPath, "st")
		before, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.writeQRecord(0, 3, []byte("123"), budget); err != nil {
			t.Fatal(err)
		}
		if err := h.writeQRecord(0, 3, []byte("1000"), budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:retained_bytes:bounds" {
			t.Fatalf("overbound original record = %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "123" {
			t.Fatalf("overbound changed original prefix = %q, %v", data, err)
		}
		if err := h.writeQRecord(0, 3, []byte("0"), budget); err != nil {
			t.Fatal(err)
		}
		after, err := os.Stat(path)
		if err != nil || !os.SameFile(before, after) {
			t.Fatalf("reset replaced retained inode: %v", err)
		}
		if err := h.validateQNamespace(limits, budget); err != nil {
			t.Fatal(err)
		}
		for _, file := range h.q[3:] {
			fd, err := retainFileFD(file)
			if err != nil {
				t.Fatal(err)
			}
			flags, err := retainFcntl(uintptr(fd), syscall.F_GETFL, 0, h.ops)
			if err != nil || flags&syscall.O_ACCMODE != syscall.O_RDONLY {
				t.Fatalf("retained reference is writable: %x, %v", flags, err)
			}
		}
	})
	t.Run("Q independent writer lease refuses without truncating", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		if err := h.writeQRecord(0, 3, []byte("123"), budget); err != nil {
			t.Fatal(err)
		}
		holder, err := os.OpenFile(filepath.Join(h.qPath, "st"), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = holder.Close() }() // lease cleanup
		if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		if err := h.writeQRecord(0, 3, []byte("0"), budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:lock:sole_writer:status" {
			t.Fatalf("contended original writer = %v", err)
		}
		data, err := os.ReadFile(filepath.Join(h.qPath, "st"))
		if err != nil || string(data) != "123" {
			t.Fatalf("lease refusal destroyed prefix = %q, %v", data, err)
		}
	})
	t.Run("Q replaced name cannot redirect original writer", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		path := filepath.Join(h.qPath, "st")
		if err := h.writeQRecord(0, 3, []byte("123"), budget); err != nil {
			t.Fatal(err)
		}
		old := path + ".survivor"
		if err := os.Rename(path, old); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("77"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := h.writeQRecord(0, 3, []byte("0"), budget); retainReachedLeaf(err) !=
			"BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity" {
			t.Fatalf("redirected original writer = %v", err)
		}
		for name, want := range map[string]string{path: "77", old: "123"} {
			data, err := os.ReadFile(name)
			if err != nil || string(data) != want {
				t.Fatalf("identity refusal changed %s = %q, %v", filepath.Base(name), data, err)
			}
		}
	})
	t.Run("Q write and actual cleanup failures stay distinct", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		h.ops.write = func(file *os.File, data []byte) (int, error) {
			n, err := file.Write(data[:1])
			if err != nil {
				return n, err
			}
			return n, syscall.ENOSPC
		}
		h.ops.close = func(file *os.File) error {
			err := file.Close()
			if err != nil {
				return err
			}
			return syscall.EIO
		}
		err := h.writeQRecord(0, 3, []byte("255"), budget)
		var report bytes.Buffer
		if reportErr := reportRetainFailure(&report, err); reportErr != nil {
			t.Fatal(reportErr)
		}
		want := "retention: BD-QCONTROL:diagnostic:control_slots:write:complete_record:write\n" +
			"retention: BD-QCONTROL:diagnostic:control_slots:close:written_slot:status\n"
		if report.String() != want {
			t.Fatalf("original write/Close relation = %q", report.String())
		}
		data, readErr := os.ReadFile(filepath.Join(h.qPath, "st"))
		if readErr != nil || string(data) != "2" {
			t.Fatalf("actual partial prefix = %q, %v", data, readErr)
		}
		if h.qWriters[0] != nil {
			t.Fatal("returned Close result did not consume its sole owned reference")
		}
	})
	t.Run("Q original work relay preserves caller and shared description", func(t *testing.T) {
		work, err := os.Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = work.Close() }() // read-only cleanup
		if err := syscall.Flock(int(work.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		budget, err := newRetainBudget("1000", "500", func() (int64, int64, error) { return 0, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		ops := realRetainOps()
		h := &retainHeldInput{ops: ops}
		if err := h.relayWork(int(work.Fd()), budget); err != nil {
			t.Fatal(err)
		}
		relayFD, err := retainFileFD(h.workRelay)
		if err != nil || relayFD == int(work.Fd()) {
			t.Fatalf("relay is not separately owned: %d, %v", relayFD, err)
		}
		if _, err := syscall.Seek(int(work.Fd()), 0, 0); err != nil {
			t.Fatal(err)
		}
		if err := h.close(budget); err != nil {
			t.Fatal(err)
		}
		var metadata syscall.Stat_t
		if err := syscall.Fstat(int(work.Fd()), &metadata); err != nil {
			t.Fatalf("relay release consumed caller: %v", err)
		}
		independent, err := os.Open(work.Name())
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = independent.Close() }() // read-only cleanup
		if err := syscall.Flock(int(independent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
			t.Fatalf("relay release unlocked original shared description: %v", err)
		}
	})
	t.Run("settled owner releases originals once and preserves caller", func(t *testing.T) {
		h, originals, caller := retentionHeldFixture(t)
		budget, err := newRetainBudget("1000", "500", func() (int64, int64, error) { return 0, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		disposition, err := h.release(budget)
		if disposition != retainSettled || err != nil {
			t.Fatalf("settled release = %d, %v", disposition, err)
		}
		for i, file := range originals {
			if _, err := file.Stat(); !errors.Is(err, os.ErrClosed) {
				t.Fatalf("original %d not released: %v", i, err)
			}
		}
		if _, err := caller.Stat(); err != nil {
			t.Fatalf("caller original released: %v", err)
		}
		if disposition, err := h.release(budget); disposition != retainSettled || err != nil {
			t.Fatalf("consumed release changed result: %d, %v", disposition, err)
		}
	})
	t.Run("pending original read keeps every input through frozen completion", func(t *testing.T) {
		h, originals, caller := retentionHeldFixture(t)
		reader, writer := io.Pipe()
		defer func() { _ = reader.Close() }() // io.Pipe Close never fails
		defer func() { _ = writer.Close() }() // io.Pipe Close never fails
		entered := make(chan struct{})
		now := int64(0)
		budget, err := newRetainBudget("100", "100", func() (int64, int64, error) { return now, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		if err := h.begin(retainStdin, budget, true, func() retainActionResult {
			close(entered)
			data, err := retainReadBounded(reader, 1)
			return retainActionResult{data: data, err: err}
		}); err != nil {
			t.Fatal(err)
		}
		<-entered
		now = 1
		disposition, result := h.await(retainStdin, budget, true)
		if disposition != retainHeldUntilExit || !errors.Is(result.err, errRetainDeadline) ||
			!h.actions[retainStdin].pending || !h.frozen.Load() {
			t.Fatalf("pending disposition = %d, %+v", disposition, result)
		}
		if err := h.close(budget); err == nil {
			t.Fatal("pending owner accepted release")
		}
		for i, file := range originals {
			if _, err := file.Stat(); err != nil {
				t.Fatalf("original %d closed during borrowed read: %v", i, err)
			}
		}
		if err := writer.Close(); err != nil {
			t.Fatal(err)
		}
		operation := &h.actions[retainStdin]
		operation.result = <-operation.done
		operation.pending = false
		if operation.result.err != nil || len(operation.result.data) != 0 ||
			h.disposition() != retainHeldUntilExit {
			t.Fatalf("late original result rewrote frozen disposition: %+v", operation.result)
		}
		if err := h.close(budget); !errors.Is(err, errRetainDeadline) {
			t.Fatalf("late completion enabled release: %v", err)
		}
		for i, file := range originals {
			if _, err := file.Stat(); err != nil {
				t.Fatalf("original %d lost before actual exit: %v", i, err)
			}
		}
		if _, err := caller.Stat(); err != nil {
			t.Fatalf("borrowed caller lost: %v", err)
		}
	})
	t.Run("blocked original capture exits through retention entry", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		sec, nsec, err := clockGettime()
		if err != nil {
			t.Fatal(err)
		}
		deadline := strconv.FormatInt(sec*100+nsec/10000000+100, 10)
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = read.Close() }()  // already closed on the success path
		defer func() { _ = write.Close() }() // cleanup after the child exited
		var stdout, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, os.Args[0], "-bench-retain", "owner-input", deadline, "10")
		cmd.Env = []string{"PATH=/bin", "LC_ALL=C"}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = read, &stdout, &stderr
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		if err := read.Close(); err != nil {
			t.Fatal(err)
		}
		err = cmd.Wait()
		var exited *exec.ExitError
		if ctx.Err() != nil || !errors.As(err, &exited) || exited.ExitCode() != 1 || stdout.Len() != 0 {
			t.Fatalf("original capture exit = %v, context=%v stdout=%q stderr=%q",
				err, ctx.Err(), stdout.String(), stderr.String())
		}
	})
	t.Run("nonreaping observation preserves sole original exit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "exit 7")
		cmd.Env = []string{"PATH=/bin", "LC_ALL=C"}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		waited := false
		defer func() {
			if !waited {
				_ = cmd.Process.Kill() // the child may have exited already
				_ = cmd.Wait()         // reap only; the test already failed
			}
		}()
		for {
			var info retainRunnerSiginfo
			if err := retainRunnerWaitid(cmd.Process.Pid, &info); err != nil {
				t.Fatal(err)
			}
			terminal, err := retainRunnerTerminal(&info, cmd.Process.Pid)
			if err != nil {
				t.Fatal(err)
			}
			if terminal {
				if info.code != 1 || info.status != 7 {
					t.Fatalf("original observation = %+v", info)
				}
				break
			}
			select {
			case <-ctx.Done():
				t.Fatal("original child did not become waitable")
			case <-time.After(time.Millisecond):
			}
		}
		var repeated retainRunnerSiginfo
		if err := retainRunnerWaitid(cmd.Process.Pid, &repeated); err != nil || repeated.status != 7 {
			t.Fatalf("wait observation reaped original: %+v, %v", repeated, err)
		}
		err := cmd.Wait()
		waited = true
		var exited *exec.ExitError
		if !errors.As(err, &exited) || exited.ExitCode() != 7 || procStatus(cmd.ProcessState, err) != 7 {
			t.Fatalf("known original exit became unavailable: %v", err)
		}
		var gone retainRunnerSiginfo
		if err := retainRunnerWaitid(cmd.Process.Pid, &gone); !errors.Is(err, syscall.ECHILD) {
			t.Fatalf("sole final Wait did not consume original: %v", err)
		}
	})
	t.Run("diagnostic sink and safe reporter preserve separate actual failures", func(t *testing.T) {
		read, write, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = read.Close() }()  // already closed on the success path
		defer func() { _ = write.Close() }() // cleanup; the sink assertions already ran
		sink := retainDiagnosticSink{writer: write}
		if n, err := sink.Write([]byte("diagnostic")); err != nil || n != 10 || sink.err != nil {
			t.Fatalf("healthy original sink = %d, %v/%v", n, err, sink.err)
		}
		var got [10]byte
		if _, err := io.ReadFull(read, got[:]); err != nil || string(got[:]) != "diagnostic" {
			t.Fatalf("original sink bytes = %q, %v", got, err)
		}
		if err := read.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := sink.Write([]byte("x")); !errors.Is(err, syscall.EPIPE) ||
			retainReachedLeaf(sink.err) != "BD-AUTHORITY:execution:runner:write:diagnostic_sink:write" {
			t.Fatalf("original sink loss = %v/%v", err, sink.err)
		}
		original := retainLeaf("BD-QRECOUNT:retention:events:read:bounded_prefix:read", syscall.EIO)
		if err := reportRetainFailure(write, original); !errors.Is(err, syscall.EPIPE) ||
			retainReachedLeaf(err) != "BD-AUTHORITY:retention:result:write:failure_report:write" {
			t.Fatalf("original safe report loss = %v", err)
		}
	})
	t.Run("physical archive framing keeps payload and proves EOF", func(t *testing.T) {
		payload := bytes.Repeat([]byte("x"), 8192)
		for _, pax := range []bool{false, true} {
			var source bytes.Buffer
			writer := tar.NewWriter(&source)
			header := &tar.Header{Name: "closure-diagnostic.json", Mode: 0600, Size: int64(len(payload))}
			if pax {
				header.Format = tar.FormatPAX
				header.Uid = 3000000
				header.PAXRecords = map[string]string{"SCHILY.xattr.security.capability": "a\x00b\nc"}
			}
			if err := writer.WriteHeader(header); err != nil {
				t.Fatal(err)
			}
			if _, err := writer.Write(payload); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			raw := append([]byte(nil), source.Bytes()...)
			for _, fault := range []string{"none", "trailing", "missing EOF", "checksum", "wrong name", "payload cap", "source read", "sink write"} {
				t.Run(fmt.Sprintf("pax=%t/%s", pax, fault), func(t *testing.T) {
					wire := append([]byte(nil), raw...)
					name, limit := "closure-diagnostic.json", int64(8192)
					var input io.Reader
					var output io.Writer
					var normalized bytes.Buffer
					switch fault {
					case "trailing":
						wire = append(wire, 0)
					case "missing EOF":
						wire = wire[:len(wire)-1]
					case "checksum":
						wire[0] ^= 1
					case "wrong name":
						name = "samples.jsonl"
					case "payload cap":
						limit--
					}
					input, output = bytes.NewReader(wire), &normalized
					if fault == "source read" {
						input = &errReader{}
					}
					if fault == "sink write" {
						output = &retentionOutput{fault: "write"}
					}
					result := retainFrameArchive(input, output, name, limit)
					switch fault {
					case "none":
						if result.read != nil || result.write != nil || result.shape || result.bounds ||
							normalized.Len() != 9728 {
							t.Fatalf("framing = %+v bytes=%d", result, normalized.Len())
						}
						reader := tar.NewReader(&normalized)
						header, err := reader.Next()
						if err != nil || header.Name != name || header.Size != 8192 || len(header.PAXRecords) != 0 {
							t.Fatalf("normalized header = %+v, %v", header, err)
						}
						got, err := io.ReadAll(reader)
						if err != nil || !bytes.Equal(got, payload) {
							t.Fatalf("payload = %d bytes, %v", len(got), err)
						}
						if _, err := reader.Next(); err != io.EOF {
							t.Fatalf("normalized end = %v", err)
						}
					case "source read":
						if result.read == nil || result.shape || result.bounds || result.write != nil {
							t.Fatalf("source result = %+v", result)
						}
					case "sink write":
						if !errors.Is(result.write, syscall.EIO) || result.read != nil || result.shape || result.bounds {
							t.Fatalf("sink result = %+v", result)
						}
					case "payload cap":
						if !result.bounds || normalized.Len() != 0 {
							t.Fatalf("payload bound = %+v bytes=%d", result, normalized.Len())
						}
					default:
						if !result.shape || result.bounds || result.write != nil {
							t.Fatalf("physical %s = %+v", fault, result)
						}
					}
				})
			}
		}
	})
	t.Run("historical removed work remains readable only", func(t *testing.T) {
		identity := retentionIdentityFixture(strings.Repeat("1", 32))
		current := retainTerminal{Schema: 1, Attempt: identity.Attempt, Generation: 1, State: "complete",
			Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "prepare",
			ChildExit: exitValue{Value: 0}, ArtifactState: "durable", WorkState: "private_retained", Published: true}
		if err := current.valid(); err != nil {
			t.Fatal(err)
		}
		historical := current
		historical.WorkState = "removed_after_success"
		if err := historical.valid(); err == nil {
			t.Fatal("current producer accepted retired erasing success")
		}
		raw := encodeJSON(historical)
		decoded, err := decodeTerminal(raw, identity, retentionExpectedFixture(t, identity))
		if err != nil || decoded.WorkState != "removed_after_success" || !bytes.Equal(encodeJSON(decoded), raw) {
			t.Fatalf("historical decode = %+v, %v", decoded, err)
		}
		for _, fault := range []string{"failed child", "unpublished", "incomplete artifact", "foreign attempt"} {
			opposed := historical
			switch fault {
			case "failed child":
				opposed.ChildExit.Value = 7
			case "unpublished":
				opposed.Published = false
			case "incomplete artifact":
				opposed.ArtifactState = "incomplete"
			case "foreign attempt":
				opposed.Attempt = strings.Repeat("2", 32)
			}
			if _, err := decodeTerminal(encodeJSON(opposed), identity, retentionExpectedFixture(t, identity)); err == nil {
				t.Fatalf("historical %s accepted", fault)
			}
		}
	})
	t.Run("inventory ingress preserves empty EOF and constructor boundary", func(t *testing.T) {
		zero := strings.Repeat("0", 64)
		launch := strings.Join([]string{"launch1", "acquire", zero, zero, zero, "fixture", "owner",
			zero, zero, zero, zero, "W1", "i1", "bench-20261031T120000Z",
			strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		context := `{"run":"bench-20261031T120000Z","attempt":"` + strings.Repeat("1", 32) +
			`","image":"sha256:` + strings.Repeat("a", 64) + `","inputs":"` + strings.Repeat("b", 64) +
			`","protocol":"` + strings.Repeat("c", 64) + `","fixture":"` + strings.Repeat("d", 64) +
			`","build":"` + strings.Repeat("e", 64) + `"}`
		roots := []string{"/fixture/p", "/fixture/h", "/fixture/q", "/fixture/r", "/fixture/w1", "/fixture/w2",
			"/fixture/w3", "/fixture/w4", "/fixture/w5", "/fixture/w6", "/fixture/w7"}
		owner := string(encodeJSON([]any{"owner-input1", launch, "/fixture/manifest", roots, "/fixture/runner",
			json.RawMessage(encodeJSON([2]any{context, nil}))}))
		if _, err := parseRetainOwnerInput([]byte(owner)); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			name, declaration, want, decision string
			reader                            io.Reader
			dups                              int
		}{
			{"nonempty", owner, "BD-PURGE:purge:inventory:validate:empty_stdin:shape", "protocol", strings.NewReader("x"), 0},
			{"overbound", owner, "BD-PURGE:purge:inventory:validate:empty_stdin:shape", "protocol", strings.NewReader("xx"), 0},
			{"unknown EOF", owner, "BD-PURGE:purge:inventory:read:empty_stdin:read", "access", &errReader{}, 0},
			{"noncanonical declaration", owner + "\n", "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", "protocol", strings.NewReader(""), 0},
			{"empty reaches original constructor", owner, "BD-AUTHORITY:prepare:checker:dup:qualified_copy:status", "access", strings.NewReader(""), 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				opens, dups, closes := 0, 0, 0
				ops := realRetainOps()
				ops.open = func(string, int, os.FileMode) (*os.File, error) {
					opens++
					return nil, syscall.EACCES
				}
				ops.fcntl = func(fd uintptr, command, argument int) (uintptr, error) {
					dups++
					if fd != 4 || command != syscall.F_DUPFD_CLOEXEC || argument != 0 {
						t.Fatalf("foreign constructor request = %d/%d/%d", fd, command, argument)
					}
					return 0, syscall.EACCES
				}
				ops.close = func(file *os.File) error {
					closes++
					return file.Close()
				}
				var stdout, stderr bytes.Buffer
				status := runRetainWithOps([]string{"inventory", "99999999999", "500", tc.declaration},
					nil, tc.reader, &stdout, &stderr, ops, "", retentionExpectedFixture(t, retentionIdentityFixture(strings.Repeat("1", 32))))
				leaf, known := lookupRetention(tc.want)
				if status != 1 || stdout.Len() != 0 || stderr.String() != "retention: "+tc.want+"\n" ||
					opens != 0 || dups != tc.dups || closes != 0 || !known || leaf.Decision != tc.decision {
					t.Fatalf("ingress = %d/%q/%q opens=%d dups=%d closes=%d leaf=%+v/%v",
						status, stdout.String(), stderr.String(), opens, dups, closes, leaf, known)
				}
			})
		}
	})

	t.Run("inventory probes refuse links and FIFO without data opens", func(t *testing.T) {
		path := t.TempDir()
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "original"), []byte("unrelated bytes"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("original", filepath.Join(path, "link")); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(filepath.Join(path, "fifo"), 0600); err != nil {
			t.Fatal(err)
		}
		root, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := root.Close(); err != nil {
				t.Error(err)
			}
		}()
		for _, name := range []string{"link", "fifo"} {
			t.Run(name, func(t *testing.T) {
				probes := 0
				ops := realRetainOps()
				ops.close = func(file *os.File) error {
					if file.Name() == name {
						probes++
						fd, err := retainFileFD(file)
						if err != nil {
							t.Fatal(err)
						}
						flags, err := retainFcntl(uintptr(fd), syscall.F_GETFL, 0, realRetainOps())
						if err != nil || flags&0x200000 == 0 {
							t.Fatalf("special object received data-open flags = %x/%v", flags, err)
						}
					}
					return file.Close()
				}
				file, err := retainWalkOpen(root, name, ops)
				if file != nil || probes != 1 || retainReachedLeaf(err) != "BD-PURGE:purge:work:validate:ownership:identity" {
					t.Fatalf("special probe = %v/%v, probes=%d", file, err, probes)
				}
			})
		}
		body, err := os.ReadFile(filepath.Join(path, "original"))
		if err != nil || string(body) != "unrelated bytes" {
			t.Fatalf("probe followed link or changed bytes = %q/%v", body, err)
		}
	})

	t.Run("work-root refusal releases each acquired owner", func(t *testing.T) {
		for _, fault := range []string{"missing work", "wrong work mode", "shared holder"} {
			t.Run(fault, func(t *testing.T) {
				domainPath := t.TempDir()
				if err := os.Chmod(domainPath, 0700); err != nil {
					t.Fatal(err)
				}
				const run = "bench-20261031T120000Z"
				runPath := filepath.Join(domainPath, run)
				if err := os.Mkdir(runPath, 0700); err != nil {
					t.Fatal(err)
				}
				if fault != "missing work" {
					if err := os.Mkdir(filepath.Join(runPath, "work"), 0700); err != nil {
						t.Fatal(err)
					}
				}
				if fault == "wrong work mode" {
					if err := os.Chmod(filepath.Join(runPath, "work"), 0755); err != nil {
						t.Fatal(err)
					}
				}
				domain, err := os.Open(domainPath)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := domain.Close(); err != nil {
						t.Error(err)
					}
				}()
				if fault == "shared holder" {
					holder, err := os.Open(filepath.Join(runPath, "work"))
					if err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := holder.Close(); err != nil {
							t.Error(err)
						}
					}()
					if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
						t.Fatal(err)
					}
				}
				parents, roots := 0, 0
				ops := realRetainOps()
				ops.close = func(file *os.File) error {
					switch file.Name() {
					case "run":
						parents++
					case "work":
						roots++
					default:
						t.Fatalf("released borrowed or unknown object: %q", file.Name())
					}
					return errors.Join(file.Close(), syscall.EIO)
				}
				held := retainHeldInput{ops: ops, owner: retainOwnerInput{launch: retainLaunch{purpose: "acquire", role: "W1", run: run}}}
				held.files[5] = domain
				budget, err := newRetainBudget("500", "500", func() (int64, int64, error) { return 0, 0, nil })
				if err != nil {
					t.Fatal(err)
				}
				parent, work, err := retainWorkRoot(&held, budget)
				wantRoots := 1
				if fault == "missing work" {
					wantRoots = 0
				}
				if parent != nil || work != nil || !errors.Is(err, syscall.EIO) || parents != 1 || roots != wantRoots ||
					!strings.Contains(err.Error(), "BD-PURGE:purge:work:close:parent_handle:status") {
					t.Fatalf("construction refusal = %v/%v/%v closes=%d/%d", parent, work, err, parents, roots)
				}
				if roots == 1 && !strings.Contains(err.Error(), "BD-PURGE:purge:work:close:root_handle:status") {
					t.Fatalf("lost root cleanup: %v", err)
				}
				switch fault {
				case "missing work":
					if !errors.Is(err, syscall.ENOENT) || retainReachedLeaf(err) != "BD-PURGE:purge:work:open:rooted_object:status" {
						t.Fatalf("lost original open failure: %v", err)
					}
				case "wrong work mode":
					if retainReachedLeaf(err) != "BD-PURGE:purge:work:validate:ownership:identity" {
						t.Fatalf("lost original metadata opposition: %v", err)
					}
				case "shared holder":
					if retainReachedLeaf(err) != "BD-PURGE:purge:work:lock:lifecycle:status" {
						t.Fatalf("shared description did not block EX ownership: %v", err)
					}
				}
			})
		}
	})

	t.Run("ordinary placement borrows work description", func(t *testing.T) {
		for _, fault := range []string{"healthy", "metadata", "named metadata", "work mode", "sibling", "link", "parent change", "exclusive holder"} {
			t.Run(fault, func(t *testing.T) {
				const run = "bench-20261031T120000Z"
				rootPath := t.TempDir()
				runPath := filepath.Join(rootPath, run)
				workPath := filepath.Join(runPath, "work")
				if err := os.Chmod(rootPath, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(runPath, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(workPath, 0700); err != nil {
					t.Fatal(err)
				}
				root, err := os.Open(rootPath)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := root.Close(); err != nil {
						t.Error(err)
					}
				}()
				work, err := os.Open(workPath)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if work != nil {
						if err := work.Close(); err != nil {
							t.Error(err)
						}
					}
				}()
				var originalRoot, originalWork syscall.Stat_t
				if err := syscall.Fstat(int(root.Fd()), &originalRoot); err != nil {
					t.Fatal(err)
				}
				if err := syscall.Fstat(int(work.Fd()), &originalWork); err != nil {
					t.Fatal(err)
				}
				workFD := int(work.Fd())
				held := retainHeldInput{ops: realRetainOps(),
					owner: retainOwnerInput{launch: retainLaunch{purpose: "acquire", role: "W1", slot: "i1", run: run,
						manifest: strings.Repeat("a", 64), epoch: "epoch", attempt: strings.Repeat("b", 32)}},
					domains: make([]retainDomain, 11)}
				held.files[5] = root
				held.domains[4] = retainDomain{role: "W1", root: [7]string{"8", "1", fmt.Sprint(originalRoot.Ino)}}
				held.domains[4].fs[8], held.domains[4].fs[9] = "91", "92"
				held.manifest.Recipe.Slots = []string{"i1", "i2", "i3", "i4", "i5", "i6", "i7"}
				held.ops.close = func(*os.File) error {
					t.Fatal("placement attempted to close a borrowed descriptor")
					return syscall.EIO
				}
				want := ""
				switch fault {
				case "metadata":
					held.ops.fstat = func(int, *syscall.Stat_t) error { return syscall.EIO }
					want = "BC-PLACEMENT:prepare:parent_root:fstat:metadata:read"
				case "named metadata":
					held.ops.fstatAt = func(int, string, *syscall.Stat_t) error { return syscall.EIO }
					want = "BC-PLACEMENT:prepare:parent_root:fstat:metadata:read"
				case "work mode":
					if err := os.Chmod(workPath, 0755); err != nil {
						t.Fatal(err)
					}
					want = "BC-PLACEMENT:prepare:parent_root:validate:object:identity"
				case "sibling":
					sibling := filepath.Join(runPath, "sibling")
					if err := os.Mkdir(sibling, 0700); err != nil {
						t.Fatal(err)
					}
					other, err := os.Open(sibling)
					if err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := other.Close(); err != nil {
							t.Error(err)
						}
					}()
					workFD = int(other.Fd())
					want = "BC-PLACEMENT:prepare:parent_root:validate:object:identity"
				case "link":
					if err := os.Rename(workPath, filepath.Join(runPath, "saved")); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink("saved", workPath); err != nil {
						t.Fatal(err)
					}
					want = "BC-PLACEMENT:prepare:parent_root:validate:object:identity"
				case "parent change":
					calls := 0
					held.ops.fstatAt = func(fd int, path string, st *syscall.Stat_t) error {
						calls++
						if calls == 3 {
							if err := os.Chmod(runPath, 0755); err != nil {
								return err
							}
						}
						return retainFstatAt(fd, path, st, retainOps{})
					}
					want = "BC-PLACEMENT:prepare:parent_root:validate:object:identity"
				case "exclusive holder":
					holder, err := os.Open(workPath)
					if err != nil {
						t.Fatal(err)
					}
					defer func() {
						if err := holder.Close(); err != nil {
							t.Error(err)
						}
					}()
					if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
						t.Fatal(err)
					}
					want = "BD-AUTHORITY:execution:work:flock:shared_holder:status"
				}
				budget, err := newRetainBudget("500", "500", func() (int64, int64, error) { return 0, 0, nil })
				if err != nil {
					t.Fatal(err)
				}
				data, err := retainPlacementValue(&held, workFD, budget)
				if want != "" {
					leaf, ok := lookupRetention(want)
					if err == nil || retainReachedLeaf(err) != want || !ok || len(data) != 0 ||
						leaf.Decision != "retain" && leaf.Decision != "access" {
						t.Fatalf("original placement refusal = %q/%v/%+v", data, err, leaf)
					}
					return
				}
				expected := fmt.Sprintf(`["placement1","%s","epoch","W1","i1","%s","%s","8","1","%d","%d","91","92"]`,
					strings.Repeat("a", 64), run, strings.Repeat("b", 32), originalRoot.Ino, originalWork.Ino)
				if err != nil || string(data) != expected {
					t.Fatalf("literal placement = %q/%v; want %s", data, err, expected)
				}
				independent, err := os.Open(workPath)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := independent.Close(); err != nil {
						t.Error(err)
					}
				}()
				if err := syscall.Flock(int(independent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); !errors.Is(err, syscall.EWOULDBLOCK) {
					t.Fatalf("helper return released original shared ownership: %v", err)
				}
				err = work.Close()
				work = nil
				if err != nil {
					t.Fatal(err)
				}
				if err := syscall.Flock(int(independent.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					t.Fatalf("fixture lifetime owner did not release shared ownership: %v", err)
				}
			})
		}
	})

	t.Run("inventory independent limits", func(t *testing.T) {
		zero := strings.Repeat("0", 64)
		launch := strings.Join([]string{"launch1", "acquire", zero, zero, zero, "fixture", "owner",
			zero, zero, zero, zero, "W1", "i1", "bench-20261031T120000Z",
			strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		for _, kind := range []string{"count", "bytes", "depth", "path"} {
			t.Run(kind, func(t *testing.T) {
				path := t.TempDir()
				if err := os.Chmod(path, 0700); err != nil {
					t.Fatal(err)
				}
				root, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := root.Close(); err != nil {
						t.Error(err)
					}
				}()
				var overflow func()
				switch kind {
				case "count":
					for i := range 4095 {
						if err := os.WriteFile(filepath.Join(path, fmt.Sprintf("%04d", i)), nil, 0600); err != nil {
							t.Fatal(err)
						}
					}
					overflow = func() {
						if err := os.WriteFile(filepath.Join(path, "4095"), nil, 0600); err != nil {
							t.Fatal(err)
						}
					}
				case "bytes":
					prefix := strings.Repeat(strings.Repeat("d", 63)+"/", 30) + strings.Repeat("d", 63)
					if err := os.MkdirAll(filepath.Join(path, prefix), 0700); err != nil {
						t.Fatal(err)
					}
					for i := range 436 {
						name := fmt.Sprintf("%04d", i) + strings.Repeat("a", 251)
						if err := os.WriteFile(filepath.Join(path, prefix, name), nil, 0600); err != nil {
							t.Fatal(err)
						}
					}
					short := "0436" + strings.Repeat("a", 60)
					if err := os.WriteFile(filepath.Join(path, prefix, short), nil, 0600); err != nil {
						t.Fatal(err)
					}
					overflow = func() {
						if err := os.Rename(filepath.Join(path, prefix, short), filepath.Join(path, prefix, short+"a")); err != nil {
							t.Fatal(err)
						}
					}
				case "depth", "path":
					var held *os.File
					defer func() {
						if held != nil {
							if err := held.Close(); err != nil {
								t.Error(err)
							}
						}
					}()
					var parentPath strings.Builder
					for i := range 64 {
						component := "d"
						if kind == "path" {
							component = strings.Repeat("b", 63)
							if i == 0 {
								component = strings.Repeat("a", 64)
							}
						}
						fd := int(root.Fd())
						if held != nil {
							fd = int(held.Fd())
						}
						if err := syscall.Mkdirat(fd, component, 0700); err != nil {
							t.Fatal(err)
						}
						next, err := syscall.Openat(fd, component, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
						if err != nil {
							t.Fatal(err)
						}
						if held != nil {
							if err := held.Close(); err != nil {
								t.Fatal(err)
							}
						}
						held = os.NewFile(uintptr(next), component)
						if i < 63 {
							if i != 0 {
								parentPath.WriteByte('/')
							}
							parentPath.WriteString(component)
						}
					}
					if kind == "depth" {
						overflow = func() {
							if err := syscall.Mkdirat(int(held.Fd()), "d", 0700); err != nil {
								t.Fatal(err)
							}
						}
					} else {
						overflow = func() {
							parent, err := retainWalkOpen(root, parentPath.String(), realRetainOps())
							if err != nil {
								t.Fatal(err)
							}
							mkdirErr := syscall.Mkdirat(int(parent.Fd()), strings.Repeat("b", 64), 0700)
							closeErr := parent.Close()
							if mkdirErr != nil || closeErr != nil {
								t.Fatalf("path boundary setup = %v/%v", mkdirErr, closeErr)
							}
						}
					}
				}
				budget, err := newRetainBudget("500", "500", func() (int64, int64, error) { return 0, 0, nil })
				if err != nil {
					t.Fatal(err)
				}
				entries, err := retainInventoryPass(root, launch, budget, nil, false, realRetainOps())
				if err != nil {
					t.Fatalf("exact %s limit = %v", kind, err)
				}
				if _, err := retainInventoryPass(root, launch, budget, entries, true, realRetainOps()); err != nil {
					t.Fatalf("exact %s recheck = %v", kind, err)
				}
				encoded := 43 + len(launch)
				for _, entry := range entries {
					encoded += 81 + len(entry.path)
				}
				switch kind {
				case "count":
					if len(entries) != 4096 {
						t.Fatalf("count fixture = %d", len(entries))
					}
				case "bytes":
					if len(entries) != 469 || encoded != 1048576 {
						t.Fatalf("byte fixture = %d entries, %d bytes", len(entries), encoded)
					}
				case "depth":
					if len(entries) != 65 || strings.Count(entries[64].path, "/")+1 != 64 {
						t.Fatalf("depth fixture = %d/%q", len(entries), entries[len(entries)-1].path)
					}
				case "path":
					if len(entries) != 65 || len(entries[64].path) != 4096 {
						t.Fatalf("path fixture = %d/%d", len(entries), len(entries[len(entries)-1].path))
					}
				}
				if _, err := retainInventoryDigest(launch, entries); err != nil {
					t.Fatalf("exact %s codec = %v", kind, err)
				}
				overflow()
				if _, err := retainInventoryPass(root, launch, budget, nil, false, realRetainOps()); retainReachedLeaf(err) != "BD-PURGE:purge:work:validate:inventory:bounds" {
					t.Fatalf("%s +1 = %v", kind, err)
				}
			})
		}
	})

	t.Run("inventory deletion preserves unrelated bytes and secondary Close", func(t *testing.T) {
		for _, failSync := range []bool{false, true} {
			t.Run(fmt.Sprint(failSync), func(t *testing.T) {
				path := t.TempDir()
				workPath := filepath.Join(path, "work")
				if err := os.MkdirAll(filepath.Join(workPath, "sub"), 0700); err != nil {
					t.Fatal(err)
				}
				for name, body := range map[string]string{"keep": "unrelated evidence", "work/early": "untouched until its turn", "work/sub/payload": "synthetic payload"} {
					if err := os.WriteFile(filepath.Join(path, name), []byte(body), 0600); err != nil {
						t.Fatal(err)
					}
				}
				parent, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := parent.Close(); err != nil {
						t.Error(err)
					}
				}()
				work, err := os.Open(workPath)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := work.Close(); err != nil {
						t.Error(err)
					}
				}()
				zero := strings.Repeat("0", 64)
				launch := strings.Join([]string{"launch1", "acquire", zero, zero, zero, "fixture", "owner",
					zero, zero, zero, zero, "W1", "i1", "bench-20261031T120000Z",
					strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
				budget, err := newRetainBudget("500", "500", func() (int64, int64, error) { return 0, 0, nil })
				if err != nil {
					t.Fatal(err)
				}
				entries, err := retainInventoryPass(work, launch, budget, nil, false, realRetainOps())
				if err != nil {
					t.Fatal(err)
				}
				if _, err := retainInventoryPass(work, launch, budget, entries, true, realRetainOps()); err != nil {
					t.Fatal(err)
				}
				ops := realRetainOps()
				failed, secondaryCloses := false, 0
				ops.sync = func(file *os.File) error {
					if failSync {
						failed = true
						return syscall.EIO
					}
					return file.Sync()
				}
				ops.close = func(file *os.File) error {
					closeErr := file.Close()
					if failed {
						secondaryCloses++
						return errors.Join(closeErr, syscall.ENOSPC)
					}
					return closeErr
				}
				err = retainDeleteInventory(parent, work, entries, budget, ops)
				if failSync {
					if !errors.Is(err, syscall.EIO) || !errors.Is(err, syscall.ENOSPC) || secondaryCloses != 1 ||
						!strings.Contains(err.Error(), "BD-PURGE:purge:work:sync:directory:sync") ||
						!strings.Contains(err.Error(), "BD-PURGE:purge:work:close:walk_handle:status") {
						t.Fatalf("mutation primary/cleanup = %v, closes=%d", err, secondaryCloses)
					}
					body, err := os.ReadFile(filepath.Join(workPath, "early"))
					if err != nil || string(body) != "untouched until its turn" {
						t.Fatalf("partial failure erased untouched work = %q/%v", body, err)
					}
					if _, err := os.Stat(filepath.Join(workPath, "sub")); err != nil {
						t.Fatalf("failed Sync removed directory: %v", err)
					}
					if _, err := os.Stat(filepath.Join(workPath, "sub/payload")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("original successful unlink lost = %v", err)
					}
				} else {
					if err != nil {
						t.Fatal(err)
					}
					if _, err := os.Stat(workPath); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("work absence = %v", err)
					}
				}
				body, err := os.ReadFile(filepath.Join(path, "keep"))
				if err != nil || string(body) != "unrelated evidence" {
					t.Fatalf("unrelated evidence changed = %q/%v", body, err)
				}
			})
		}
	})
	t.Run("inventory synthetic dirent offsets", func(t *testing.T) {
		path := t.TempDir()
		workPath := filepath.Join(path, "work")
		if err := os.MkdirAll(workPath, 0700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"alpha", "beta"} {
			if err := os.WriteFile(filepath.Join(workPath, name), []byte("payload"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		root, err := os.Open(workPath)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := root.Close(); err != nil {
				t.Error(err)
			}
		}()
		zero := strings.Repeat("0", 64)
		launch := strings.Join([]string{"launch1", "acquire", zero, zero, zero, "fixture", "owner",
			zero, zero, zero, zero, "W1", "i1", "bench-20261031T120000Z",
			strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		budget, err := newRetainBudget("500", "500", func() (int64, int64, error) { return 0, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		// Odd record lengths leave every follower at an unaligned offset>0,
		// the layout the interior-pointer Reclen conversion straddled under checkptr.
		record := func(name string, kind byte, reclen int) []byte {
			rec := make([]byte, reclen)
			binary.LittleEndian.PutUint16(rec[16:18], uint16(reclen))
			rec[18] = kind
			copy(rec[19:], name)
			return rec
		}
		var buffer []byte
		for _, rec := range [][]byte{
			record(".", syscall.DT_DIR, 21),
			record("beta", syscall.DT_REG, 25),
			record("..", syscall.DT_DIR, 22),
			record("alpha", syscall.DT_REG, 26),
		} {
			buffer = append(buffer, rec...)
		}
		syntheticOps := func(data []byte) retainOps {
			ops := realRetainOps()
			calls := 0
			ops.dirent = func(fd int, out []byte) (int, error) {
				calls++
				if calls > 1 {
					return 0, nil
				}
				return copy(out, data), nil
			}
			return ops
		}
		want, err := retainInventoryPass(root, launch, budget, nil, false, realRetainOps())
		if err != nil {
			t.Fatal(err)
		}
		got, err := retainInventoryPass(root, launch, budget, nil, false, syntheticOps(buffer))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(want) || len(got) != 3 || got[1].path != "alpha" || got[2].path != "beta" {
			t.Fatalf("synthetic inventory = %+v; want %+v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("synthetic entry %d = %+v; want %+v", i, got[i], want[i])
			}
		}
		if _, err := retainInventoryPass(root, launch, budget, got, true, syntheticOps(buffer)); err != nil {
			t.Fatalf("synthetic recheck = %v", err)
		}
		gotDigest, err := retainInventoryDigest(launch, got)
		if err != nil {
			t.Fatal(err)
		}
		wantDigest, err := retainInventoryDigest(launch, want)
		if err != nil || gotDigest != wantDigest {
			t.Fatalf("synthetic digest = %q/%v; want %q", gotDigest, err, wantDigest)
		}
		if err := retainParentNamespace(root, "", want, make([]bool, len(want)), budget, syntheticOps(buffer)); err != nil {
			t.Fatalf("synthetic parent namespace = %v", err)
		}
		patched := func(reclen uint16) []byte {
			out := append([]byte{}, buffer...)
			binary.LittleEndian.PutUint16(out[21+16:21+18], reclen)
			return out
		}
		for _, tc := range []struct {
			name string
			data []byte
		}{
			{"reclen below minimum", patched(19)},
			{"reclen beyond remainder", patched(4096)},
			{"truncated final record", buffer[:68+19]},
		} {
			t.Run(tc.name, func(t *testing.T) {
				const leaf = "BD-PURGE:purge:work:enumerate:bounded_tree:read"
				if _, err := retainInventoryPass(root, launch, budget, nil, false, syntheticOps(tc.data)); retainReachedLeaf(err) != leaf || !errors.Is(err, errRetainIdentity) {
					t.Fatalf("synthetic inventory refusal = %v; want %s", err, leaf)
				}
				if err := retainParentNamespace(root, "", want, make([]bool, len(want)), budget, syntheticOps(tc.data)); retainReachedLeaf(err) != leaf || !errors.Is(err, errRetainIdentity) {
					t.Fatalf("synthetic namespace refusal = %v; want %s", err, leaf)
				}
			})
		}
	})

	t.Run("inventory literal binary preimages", func(t *testing.T) {
		const zero = "0000000000000000000000000000000000000000000000000000000000000000"
		const launch = "launch1:acquire:" + zero + ":" + zero + ":" + zero + ":fixture:owner:" +
			zero + ":" + zero + ":" + zero + ":" + zero +
			":W1:i1:bench-20261031T120000Z:11111111111111111111111111111111:22222222222222222222222222222222"
		const rootHex = "0000000000000000000000000100000000000000020000000000000003000041c0000003e8000003e800000000000000020000000000001000ffffffffffffffff3b9ac9ff000000000000000000000000"
		const fileHex = "00000004617f80ff0100000000000000010000000000000002000000000000000400008180000003e8000003e800000000000000010000000000000007fffffffffffffffe0000000000000000000000013b9ac9ff"
		root := retainInventoryEntry{"", syscall.Stat_t{Dev: 258, Ino: 3, Mode: 0x41c0, Uid: 1000, Gid: 1000,
			Nlink: 2, Size: 4096, Mtim: syscall.Timespec{Sec: -1, Nsec: 999999999}}}
		file := retainInventoryEntry{"a\x7f\x80\xff", syscall.Stat_t{Dev: 258, Ino: 4, Mode: 0x8180, Uid: 1000, Gid: 1000,
			Nlink: 1, Size: 7, Mtim: syscall.Timespec{Sec: -2}, Ctim: syscall.Timespec{Sec: 1, Nsec: 999999999}}}
		for _, tc := range []struct {
			name, count, entriesHex, digest string
			entries                         []retainInventoryEntry
		}{
			{"root", "\x00\x00\x00\x01", rootHex, "5470780012d44bb56123c38b85db8a89682f6fccf3137413cab7dae32a09a7b3", []retainInventoryEntry{root}},
			{"raw path", "\x00\x00\x00\x02", rootHex + fileHex, "9ac7c0ba9df1ad0b67c92c89fa34a3ef8faaaec1600128cf5bb0b1161efac64c", []retainInventoryEntry{root, file}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				raw, err := hex.DecodeString(tc.entriesHex)
				if err != nil {
					t.Fatal(err)
				}
				preimage := append([]byte("Boxset synthetic-work inventory v1\x00\x00\x00\x02\x43"+launch+tc.count), raw...)
				if got := fmt.Sprintf("%x", sha256.Sum256(preimage)); got != tc.digest {
					t.Fatalf("literal preimage drifted = %s, want %s", got, tc.digest)
				}
				got, err := retainInventoryDigest(launch, tc.entries)
				if err != nil || got != tc.digest {
					t.Fatalf("metadata codec = %s/%v, want %s", got, err, tc.digest)
				}
			})
		}
		for _, change := range []func(*syscall.Stat_t){
			func(st *syscall.Stat_t) { st.Ino++ },
			func(st *syscall.Stat_t) { st.Dev++ },
			func(st *syscall.Stat_t) { st.Mode = 0x4140 },
			func(st *syscall.Stat_t) { st.Nlink++ },
			func(st *syscall.Stat_t) { st.Size++ },
			func(st *syscall.Stat_t) { st.Mtim.Sec++ },
			func(st *syscall.Stat_t) { st.Mtim.Nsec-- },
			func(st *syscall.Stat_t) { st.Ctim.Sec-- },
			func(st *syscall.Stat_t) { st.Ctim.Nsec++ },
		} {
			opposed := root
			change(&opposed.stat)
			got, err := retainInventoryDigest(launch, []retainInventoryEntry{opposed})
			if err != nil || got == "5470780012d44bb56123c38b85db8a89682f6fccf3137413cab7dae32a09a7b3" {
				t.Fatalf("included metadata omitted = %s/%v, %+v", got, err, opposed.stat)
			}
		}
		for _, change := range []func(*syscall.Stat_t){
			func(st *syscall.Stat_t) { st.Uid = 1001 },
			func(st *syscall.Stat_t) { st.Gid = 1001 },
			func(st *syscall.Stat_t) { st.Nlink = 0 },
			func(st *syscall.Stat_t) { st.Size = -1 },
			func(st *syscall.Stat_t) { st.Mtim.Nsec = -1 },
			func(st *syscall.Stat_t) { st.Ctim.Nsec = 1000000000 },
			func(st *syscall.Stat_t) { st.Mode = syscall.S_IFLNK | 0700 },
		} {
			opposed := root
			change(&opposed.stat)
			if got, err := retainInventoryDigest(launch, []retainInventoryEntry{opposed}); err == nil || got != "" {
				t.Fatalf("unsupported metadata encoded = %s/%v, %+v", got, err, opposed.stat)
			}
		}
		ignored := root
		ignored.stat.Atim, ignored.stat.Blocks, ignored.stat.Rdev = syscall.Timespec{Sec: 123}, 900, 999
		if got, err := retainInventoryDigest(launch, []retainInventoryEntry{ignored}); err != nil ||
			got != "5470780012d44bb56123c38b85db8a89682f6fccf3137413cab7dae32a09a7b3" {
			t.Fatalf("excluded metadata entered codec = %s/%v", got, err)
		}
	})

	t.Run("rooted inventory rejects changed namespace and preserves cleanup", func(t *testing.T) {
		path := t.TempDir()
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "original"), []byte("retained bytes"), 0600); err != nil {
			t.Fatal(err)
		}
		root, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := root.Close(); err != nil {
				t.Error(err)
			}
		}()
		zero := strings.Repeat("0", 64)
		launch := strings.Join([]string{"launch1", "acquire", zero, zero, zero, "fixture", "owner",
			zero, zero, zero, zero, "W1", "i1", "bench-20261031T120000Z",
			strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		budget, err := newRetainBudget("500", "500", func() (int64, int64, error) { return 0, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		entries, err := retainInventoryPass(root, launch, budget, nil, false, realRetainOps())
		if err != nil || len(entries) != 2 || entries[0].path != "" || entries[1].path != "original" {
			t.Fatalf("complete inventory = %+v/%v", entries, err)
		}
		before, err := retainInventoryDigest(launch, entries)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := retainInventoryPass(root, launch, budget, entries, true, realRetainOps()); err != nil {
			t.Fatal(err)
		}
		after, err := retainInventoryDigest(launch, entries)
		if err != nil || before != after {
			t.Fatalf("readonly recheck changed digest = %s/%s/%v", before, after, err)
		}
		if err := os.WriteFile(filepath.Join(path, "late"), []byte("foreign bytes"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := retainInventoryPass(root, launch, budget, entries, true, realRetainOps()); retainReachedLeaf(err) != "BD-PURGE:purge:work:validate:ownership:identity" {
			t.Fatalf("changed namespace accepted: %v", err)
		}
		for _, name := range []string{"../original", "/original", "original/", "a//b", "./original", "a/../original"} {
			file, err := retainWalkOpen(root, name, realRetainOps())
			if file != nil || retainReachedLeaf(err) != "BD-PURGE:purge:work:validate:inventory:bounds" {
				t.Fatalf("unsafe raw path %q = %v/%v", name, file, err)
			}
		}
		closes := 0
		ops := realRetainOps()
		ops.close = func(file *os.File) error {
			closes++
			return errors.Join(file.Close(), syscall.EIO)
		}
		file, err := retainWalkOpen(root, "absent/child", ops)
		if file != nil || closes != 1 || !errors.Is(err, syscall.ENOENT) || !errors.Is(err, syscall.EIO) ||
			!strings.Contains(err.Error(), "BD-PURGE:purge:work:open:rooted_object:status") ||
			!strings.Contains(err.Error(), "BD-PURGE:purge:work:close:walk_handle:status") {
			t.Fatalf("open primary/Close cleanup = %v/%v, releases=%d", file, err, closes)
		}
		body, err := os.ReadFile(filepath.Join(path, "original"))
		if err != nil || string(body) != "retained bytes" {
			t.Fatalf("refusal changed retained bytes = %q/%v", body, err)
		}
	})

	t.Run("physical source projection excludes native sources", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, "source")
		if err := os.WriteFile(path, []byte("original source\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, source := range []string{"boot_id", "init_stat", "init_status", "init_limits", "pidfd_info", "sys_size"} {
			t.Run(source, func(t *testing.T) {
				ordinary, physical, closes := 0, 0, 0
				ops := realRetainOps()
				ops.open = func(name string, flags int, mode os.FileMode) (*os.File, error) {
					ordinary++
					return os.OpenFile(name, flags, mode)
				}
				ops.physicalOpen = func(name string, flags int, mode os.FileMode) (*os.File, error) {
					physical++
					if source != "sys_size" || name != path {
						t.Fatalf("foreign physical source = %s/%s", source, name)
					}
					return os.OpenFile(name, flags, mode)
				}
				ops.close = func(file *os.File) error {
					closes++
					return file.Close()
				}
				data, err := retainSourceRead(path, source, ops)
				wantPhysical := 0
				if source == "sys_size" {
					wantPhysical = 1
				}
				if err != nil || string(data) != "original source\n" ||
					physical != wantPhysical || ordinary != 1-wantPhysical || closes != 1 {
					t.Fatalf("source = %q/%v, opens=%d/%d close=%d", data, err, ordinary, physical, closes)
				}
			})
		}
	})

	t.Run("real client start preserves original status", func(t *testing.T) {
		cmd := exec.Command("/bin/sh", "-c", "exit 7")
		cmd.Env = []string{"PATH=/bin"}
		pid, err := realRetainOps().startClient(cmd)
		if err != nil {
			t.Fatal(err)
		}
		if pid <= 0 || cmd.Process == nil || pid != cmd.Process.Pid || len(cmd.Env) != 1 || cmd.Env[0] != "PATH=/bin" {
			t.Fatalf("original Start = %d/%v env=%q", pid, cmd.Process, cmd.Env)
		}
		err = cmd.Wait()
		if err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 7 {
			t.Fatalf("original Wait = %v/%v", cmd.ProcessState, err)
		}
		failed := exec.Command(filepath.Join(t.TempDir(), "absent"))
		pid, err = realRetainOps().startClient(failed)
		if err == nil || pid != 0 || failed.Process != nil || failed.ProcessState != nil {
			t.Fatalf("failed Start invented process = %d/%v/%v", pid, failed.Process, err)
		}
	})

	t.Run("native writer faults precede qualification", func(t *testing.T) {
		for _, tc := range []struct {
			token          string
			command, calls int
		}{
			{"", -1, 3},
			{"wfl", syscall.F_GETFL, 1},
			{"wfd", syscall.F_GETFD, 2},
			{"wcap", 1032, 3},
		} {
			t.Run(tc.token, func(t *testing.T) {
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := reader.Close(); err != nil {
						t.Error(err)
					}
					if err := writer.Close(); err != nil {
						t.Error(err)
					}
				}()
				fd, err := retainFileFD(writer)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := retainFcntl(uintptr(fd), syscall.F_SETFL, syscall.O_NONBLOCK, realRetainOps()); err != nil {
					t.Fatal(err)
				}
				if _, err := retainFcntl(uintptr(fd), 1031, 4096, realRetainOps()); err != nil {
					t.Fatal(err)
				}
				var expected syscall.Stat_t
				if err := syscall.Fstat(fd, &expected); err != nil {
					t.Fatal(err)
				}
				calls := 0
				ops := realRetainOps()
				ops.fcntl = func(actual uintptr, command, argument int) (uintptr, error) {
					calls++
					if actual != uintptr(fd) || argument != 0 {
						t.Fatalf("foreign writer request = %d/%d/%d", actual, command, argument)
					}
					if command == tc.command {
						return 0, syscall.EIO
					}
					return retainFcntl(actual, command, argument, realRetainOps())
				}
				failure := retainNativeWriter(fd, expected, ops)
				if failure.token != tc.token || calls != tc.calls {
					t.Fatalf("writer = %+v, calls=%d", failure, calls)
				}
				if tc.token == "" {
					return
				}
				var attached bytes.Buffer
				status := retainNativeReport(-1, "fail1", "0123456789abcdef", failure,
					retentionNativeOutputOps(t, 1, &attached))
				if status != 125 || attached.String() != "fail1:0123456789abcdef:"+tc.token+":5:none:0\n" {
					t.Fatalf("pre-ready failure = %d/%q", status, attached.String())
				}
			})
		}
	})

	t.Run("physical projection preserves owned object metadata", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		file, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := file.Close(); err != nil {
				t.Error(err)
			}
		}()
		var original syscall.Stat_t
		if err := syscall.Fstat(int(file.Fd()), &original); err != nil {
			t.Fatal(err)
		}
		domain := retainDomain{
			root:      [7]string{"259", "1", fmt.Sprint(original.Ino), "1001", "2001", fmt.Sprint(original.Uid), "0700"},
			fs:        [10]string{"", "", "", "", "4096", "25", "100", "", "1", "2"},
			occupancy: [8]string{"", "", "8192", "99"},
		}
		deviceCalls, statfsCalls, mountCalls := 0, 0, 0
		ops := realRetainOps()
		owned := func(fd int) error {
			var current syscall.Stat_t
			if err := syscall.Fstat(fd, &current); err != nil {
				return err
			}
			if fd != int(file.Fd()) || current.Dev != original.Dev || current.Ino != original.Ino {
				return syscall.ESTALE
			}
			return nil
		}
		ops.physicalDevice = func(fd int, raw uint64) (uint64, error) {
			deviceCalls++
			if err := owned(fd); err != nil {
				return 0, err
			}
			if raw != uint64(original.Dev) {
				t.Fatalf("raw device changed: %d", raw)
			}
			return 66305, nil
		}
		ops.physicalStatfs = func(fd int, fs *syscall.Statfs_t) error {
			statfsCalls++
			if err := owned(fd); err != nil {
				return err
			}
			*fs = syscall.Statfs_t{Type: 0xef53, Bsize: 4096, Blocks: 25, Bavail: 24, Files: 100, Ffree: 99}
			fs.Fsid.X__val = [2]int32{1, 2}
			return nil
		}
		ops.physicalMountID = func(fd int, unique bool) (uint64, error) {
			mountCalls++
			if err := owned(fd); err != nil {
				return 0, err
			}
			if unique {
				return 2001, nil
			}
			return 1001, nil
		}
		if err := retainStatDomain(int(file.Fd()), domain, ops); err != nil ||
			deviceCalls != 1 || statfsCalls != 1 || mountCalls != 2 {
			t.Fatalf("physical observation = %v, calls=%d/%d/%d", err, deviceCalls, statfsCalls, mountCalls)
		}
		var after syscall.Stat_t
		if err := syscall.Fstat(int(file.Fd()), &after); err != nil || after.Dev != original.Dev || after.Ino != original.Ino {
			t.Fatalf("real object changed: %+v/%v", after, err)
		}
		opposed := domain
		opposed.root[2] = fmt.Sprint(original.Ino + 1)
		if err := retainStatDomain(int(file.Fd()), opposed, ops); retainReachedLeaf(err) !=
			"BD-DOMAIN:prepare:domain:root:object:identity" {
			t.Fatalf("modeled device hid actual inode opposition: %v", err)
		}
		if err := os.Chmod(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := retainStatDomain(int(file.Fd()), domain, ops); retainReachedLeaf(err) !=
			"BD-DOMAIN:prepare:domain:root:owner:identity" {
			t.Fatalf("modeled physical facts hid actual permissions: %v", err)
		}
	})

	t.Run("native restoration operation failures", func(t *testing.T) {
		for _, tc := range []struct {
			name, token             string
			ordinal, actions, masks int
		}{
			{"healthy", "", 0, 124, 2},
			{"nofileset", "nofileset", 1, 0, 0},
			{"nofileget", "nofileget", 1, 0, 0},
			{"first ignore read", "ignget", 1, 1, 0},
			{"second ignore read", "ignget", 2, 2, 0},
			{"first mask read", "maskget", 1, 124, 1},
			{"second mask read", "maskget", 2, 124, 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				sets, gets, actions, masks := 0, 0, 0, 0
				ops := realRetainOps()
				ops.setrlimit = func(resource int, limit *syscall.Rlimit) error {
					sets++
					if resource != syscall.RLIMIT_NOFILE || *limit != (syscall.Rlimit{Cur: 4093, Max: 16384}) {
						t.Fatalf("restore input = %d/%+v", resource, limit)
					}
					if tc.token == "nofileset" {
						return syscall.EIO
					}
					return nil
				}
				ops.getrlimit = func(resource int, limit *syscall.Rlimit) error {
					gets++
					if resource != syscall.RLIMIT_NOFILE || sets != 1 {
						t.Fatalf("readback predecessor = %d/%d", resource, sets)
					}
					if tc.token == "nofileget" {
						return syscall.EIO
					}
					*limit = syscall.Rlimit{Cur: 4093, Max: 16384}
					return nil
				}
				ops.signalAction = func(signal int, input, output *retainNativeAction) error {
					actions++
					if input != nil || output == nil || signal == 9 || signal == 19 {
						t.Fatalf("unexpected disposition operation = %d/%v/%v", signal, input, output)
					}
					if tc.token == "ignget" && actions == tc.ordinal {
						return syscall.EIO
					}
					*output = retainNativeAction{}
					return nil
				}
				ops.signalMask = func(mask *uint64, write bool) error {
					masks++
					if write {
						t.Fatal("unchanged mask invoked setter")
					}
					if tc.token == "maskget" && masks == tc.ordinal {
						return syscall.EIO
					}
					*mask = 0
					return nil
				}
				failure := retainNativeRestore(retainNativeState{nofile: syscall.Rlimit{Cur: 4093, Max: 16384}}, ops)
				wantGets := 1
				if tc.token == "nofileset" {
					wantGets = 0
				}
				if sets != 1 || gets != wantGets || actions != tc.actions || masks != tc.masks ||
					failure.token != tc.token || failure.cleanup != "" || failure.closeErr != 0 {
					t.Fatalf("restore = %+v, calls=%d/%d/%d/%d", failure, sets, gets, actions, masks)
				}
				if tc.token == "" {
					if failure.errno != 0 {
						t.Fatalf("healthy errno = %d", failure.errno)
					}
					return
				}
				var output bytes.Buffer
				status := retainNativeReport(7, "execerr1", "0123456789abcdef", failure,
					retentionNativeOutputOps(t, 7, &output))
				if failure.errno != syscall.EIO || status != 125 ||
					output.String() != "execerr1:0123456789abcdef:"+tc.token+":5:none:0\n" {
					t.Fatalf("original failure = %+v/%d/%q", failure, status, output.String())
				}
			})
		}
	})

	t.Run("native error record source and cleanup", func(t *testing.T) {
		reader, writer, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if reader != nil {
				if err := reader.Close(); err != nil {
					t.Error(err)
				}
			}
			if writer != nil {
				if err := writer.Close(); err != nil {
					t.Error(err)
				}
			}
		}()
		fd, err := retainFileFD(writer)
		if err != nil {
			t.Fatal(err)
		}
		var workloadOutput bytes.Buffer
		reportOps := realRetainOps()
		reportOps.nativeWrite = func(target int, data []byte) (int, error) {
			if target == 1 {
				return workloadOutput.Write(data)
			}
			if target != fd {
				t.Fatalf("report wrote foreign descriptor %d", target)
			}
			return syscall.Write(target, data)
		}
		status := retainNativeReport(fd, "execerr1", "0123456789abcdef",
			retainNativeError{token: "exec", errno: syscall.ENOENT, cleanup: "nullclose", closeErr: syscall.EIO}, reportOps)
		closeErr := writer.Close()
		writer = nil
		if closeErr != nil {
			t.Fatal(closeErr)
		}
		record, readErr := io.ReadAll(io.LimitReader(reader, 65))
		closeErr = reader.Close()
		reader = nil
		if status != 125 || readErr != nil || closeErr != nil || workloadOutput.Len() != 0 ||
			string(record) != "execerr1:0123456789abcdef:exec:2:nullclose:5\n" {
			t.Fatalf("original native record = status:%d bytes:%q workload:%q read:%v close:%v",
				status, record, workloadOutput.String(), readErr, closeErr)
		}
	})

	t.Run("native reporting loss has no fallback", func(t *testing.T) {
		if status := retainNativeReport(-1, "fail1", "0123456789abcdef", retainNativeError{token: "meta"},
			retentionNativeOutputOps(t, 1, failWriter{})); status != 126 {
			t.Fatalf("failed metadata report = %d", status)
		}
		var output bytes.Buffer
		if status := retainNativeReport(-1, "fail1", "0123456789abcdef",
			retainNativeError{token: "wopen", errno: syscall.Errno(4096)}, retentionNativeOutputOps(t, 1, &output)); status != 126 || output.Len() != 0 {
			t.Fatalf("unrepresentable report = %d/%q", status, output.String())
		}
		if status := retainNativeReport(-1, "fail1", "foreign", retainNativeError{token: "meta"},
			retentionNativeOutputOps(t, 1, &output)); status != 125 || output.Len() != 0 {
			t.Fatalf("invalid identity report = %d/%q", status, output.String())
		}
	})

	t.Run("ordinary runner wait observation", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			exit   int
			signal syscall.Signal
		}{{name: "zero"}, {name: "nonzero", exit: 7}, {name: "signal", signal: syscall.SIGTERM}} {
			t.Run(tc.name, func(t *testing.T) {
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if reader != nil {
						if err := reader.Close(); err != nil {
							t.Error(err)
						}
					}
					if writer != nil {
						if err := writer.Close(); err != nil {
							t.Error(err)
						}
					}
				}()
				cmd := exec.Command("/bin/sh", "-c", "IFS= read -r value; exit "+strconv.Itoa(tc.exit))
				cmd.Stdin = reader
				cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				waited := false
				defer func() {
					if !waited {
						if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
							t.Error(err)
						}
						if err := cmd.Wait(); err != nil {
							var exited *exec.ExitError
							if !errors.As(err, &exited) {
								t.Error(err)
							}
						}
					}
				}()
				err = reader.Close()
				reader = nil
				if err != nil {
					t.Fatal(err)
				}
				info := retainRunnerSiginfo{signo: 99, code: 99, pid: 99, status: 99}
				if err := retainRunnerWaitid(cmd.Process.Pid, &info); err != nil {
					t.Fatal(err)
				}
				if terminal, err := retainRunnerTerminal(&info, cmd.Process.Pid); err != nil || terminal ||
					info != (retainRunnerSiginfo{}) || cmd.ProcessState != nil {
					t.Fatalf("live child observed as reaped/terminal: %+v/%v/%v", info, terminal, err)
				}
				if tc.signal != 0 {
					if err := syscall.Kill(-cmd.Process.Pid, tc.signal); err != nil {
						t.Fatal(err)
					}
				} else if _, err := writer.Write([]byte("\n")); err != nil {
					t.Fatal(err)
				}
				err = writer.Close()
				writer = nil
				if err != nil {
					t.Fatal(err)
				}
				deadline := time.Now().Add(5 * time.Second)
				for {
					if err := retainRunnerWaitid(cmd.Process.Pid, &info); err != nil {
						t.Fatal(err)
					}
					terminal, err := retainRunnerTerminal(&info, cmd.Process.Pid)
					if err != nil {
						t.Fatal(err)
					}
					if terminal {
						break
					}
					if !time.Now().Before(deadline) {
						t.Fatal("original child remained nonterminal")
					}
					time.Sleep(time.Millisecond)
				}
				if cmd.ProcessState != nil || info.pid != int32(cmd.Process.Pid) ||
					tc.signal == 0 && (info.code != 1 || info.status != int32(tc.exit)) ||
					tc.signal != 0 && (info.code != 2 || info.status != int32(tc.signal)) {
					t.Fatalf("original non-reaping observation = %+v/%v", info, cmd.ProcessState)
				}
				var repeated retainRunnerSiginfo
				if err := retainRunnerWaitid(cmd.Process.Pid, &repeated); err != nil ||
					repeated.pid != info.pid || repeated.code != info.code || repeated.status != info.status {
					t.Fatalf("terminal observation consumed original Wait: %+v/%v", repeated, err)
				}
				err = cmd.Wait()
				waited = true
				want := tc.exit
				if tc.signal != 0 {
					want = 128 + int(tc.signal)
				}
				if got := procStatus(cmd.ProcessState, err); got != want {
					t.Fatalf("original direct Wait status = %d/%v, want %d", got, err, want)
				}
			})
		}
		var info retainRunnerSiginfo
		if err := retainRunnerWaitid(os.Getpid(), &info); !errors.Is(err, syscall.ECHILD) {
			t.Fatalf("actual non-child observation = %+v/%v", info, err)
		}
		for _, info := range []retainRunnerSiginfo{
			{pid: 1}, {signo: int32(syscall.SIGCHLD), pid: 1, code: 4},
			{signo: int32(syscall.SIGCHLD), pid: 2, code: 1},
			{signo: int32(syscall.SIGCHLD), pid: 1, code: 1, status: 256},
			{signo: int32(syscall.SIGCHLD), pid: 1, code: 2},
		} {
			if _, err := retainRunnerTerminal(&info, 1); err == nil {
				t.Fatalf("invalid terminal observation accepted: %+v", info)
			}
		}
	})

	t.Run("native proc source grammar", func(t *testing.T) {
		const stat = "7 (worker ) name) S" +
			" 1 1 1 0 -1 4194304 10 0 0 0" +
			" 12 13 0 0 20 0 2 0 12345" +
			" 1000 4 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0" +
			" 17 3 0 0 0 0 0 0" +
			" 0 0 0 0 0 0 0\n"
		want := retainNativeStatValues{pid: 7, group: 1, session: 1, start: 12345}
		if got, ok := retainNativeStat([]byte(stat)); !ok || got != want {
			t.Fatalf("literal stat = %+v/%v, want %+v", got, ok, want)
		}
		for _, raw := range []string{
			strings.TrimSuffix(stat, "\n"), stat + "\n", stat + "0\n",
			strings.Replace(stat, " S ", " ? ", 1),
			strings.Replace(stat, " 12345 ", " 0 ", 1),
			strings.Replace(stat, " 12345 ", " 18446744073709551616 ", 1),
			strings.Replace(stat, " 10 ", " -10 ", 1),
			strings.Replace(stat, " -1 ", " -0 ", 1),
			strings.Replace(stat, " -1 ", " -9223372036854775809 ", 1),
			strings.Replace(stat, " 20 ", " 9223372036854775808 ", 1),
			strings.Replace(stat, " 1000 ", "  1000 ", 1),
			stat[:strings.Index(stat, " 1000 ")] + "\n",
		} {
			if got, ok := retainNativeStat([]byte(raw)); ok {
				t.Fatalf("malformed stat accepted: %q: %+v", raw, got)
			}
		}
		foreign := strings.Replace(stat, "7 (", "8 (", 1)
		if got, ok := retainNativeStat([]byte(foreign)); !ok || got.pid != 8 {
			t.Fatalf("valid foreign identity lost before binding: %+v/%v", got, ok)
		}
		const status = "Name:\tredact\nTgid:\t1\nPid:\t7\nUid:\t1000\t1000\t1000\t1000\n"
		if pid, tgid, ok := retainNativeStatusIDs([]byte(status)); !ok || pid != 7 || tgid != 1 {
			t.Fatalf("literal status IDs = %d/%d/%v", pid, tgid, ok)
		}
		for _, raw := range []string{
			"", strings.TrimSuffix(status, "\n"), status + "Pid:\t7\n",
			strings.Replace(status, "Pid:\t7\n", "", 1),
			strings.Replace(status, "Tgid:\t1\n", "", 1),
			strings.Replace(status, "Pid:\t7", "Pid:\t07", 1),
			strings.Replace(status, "Pid:\t7", "Pid:\t0", 1),
			strings.Replace(status, "Pid:\t7", "Pid:\t2147483648", 1),
		} {
			if pid, tgid, ok := retainNativeStatusIDs([]byte(raw)); ok {
				t.Fatalf("malformed status accepted: %q: %d/%d", raw, pid, tgid)
			}
		}
	})

	t.Run("native error record finite grammar", func(t *testing.T) {
		const run = "0123456789abcdef"
		for _, record := range []string{
			"fail1:0123456789abcdef:meta:0:none:0\n",
			"fail1:0123456789abcdef:wfl:5:none:0\n",
			"execerr1:0123456789abcdef:nofileget:5:none:0\n",
			"execerr1:0123456789abcdef:exec:2:nullclose:5\n",
			"execerr1:0123456789abcdef:cwf:5:cwc:9\n",
		} {
			prefix, _, _ := strings.Cut(record, ":")
			failure, err := decodeRetainNativeFailure([]byte(record), prefix, run)
			if err != nil {
				t.Fatalf("literal record rejected: %q: %v", record, err)
			}
			fd, target := 7, 7
			if prefix == "fail1" {
				fd, target = -1, 1
			}
			var output bytes.Buffer
			calls := 0
			ops := retentionNativeOutputOps(t, target, &output)
			write := ops.nativeWrite
			ops.nativeWrite = func(fd int, data []byte) (int, error) {
				calls++
				return write(fd, data)
			}
			if status := retainNativeReport(fd, prefix, run, failure, ops); status != 125 ||
				output.String() != record || calls != 1 {
				t.Fatalf("raw report = %d/%q/%d, want %q", status, output.String(), calls, record)
			}
		}
		for _, record := range []string{
			"execerr1:0123456789abcdef:exec:0:none:0\n",
			"execerr1:0123456789abcdef:exec:02:none:0\n",
			"execerr1:0123456789abcdef:exec:4096:none:0\n",
			"execerr1:0123456789abcdef:exec:2:none:5\n",
			"execerr1:0123456789abcdef:exec:2:nullclose:0\n",
			"execerr1:0123456789abcdef:exec:2:cwf:5\n",
			"execerr1:0123456789abcdef:cwc:5:sxc:9\n",
			"execerr1:0123456789abcdef:statebind:5:none:0\n",
			"execerr1:0123456789abcdef:meta:0:none:0\n",
			"fail1:0123456789abcdef:exec:2:none:0\n",
			"execerr1:0123456789abcdef:exv:5:none:0\n",
			"execerr1:0123456789abcdef:cwl:5:none:0\n",
			"execerr1:0123456789abcdef:nxb:0:none:0\n",
			"execerr1:0123456789abcdef:exec:2:none:0",
			"execerr1:0123456789abcdef:exec:2:none:0\n\n",
			"execerr1:0123456789abcdef:exec:2:none:0:extra\n",
			"execerr1:0123456789abcdee:exec:2:none:0\n",
		} {
			prefix, _, _ := strings.Cut(record, ":")
			if _, err := decodeRetainNativeFailure([]byte(record), prefix, run); err == nil {
				t.Fatalf("invalid literal record accepted: %q", record)
			}
		}
		var output bytes.Buffer
		if status := retainNativeReport(-1, "execerr1", run, retainNativeError{token: "exec", errno: syscall.EIO},
			retentionNativeOutputOps(t, 1, &output)); status != 126 || output.Len() != 0 {
			t.Fatalf("dedicated failure fell back to stdout: %d/%q", status, output.String())
		}
	})

	t.Run("independent manifest native state binding", func(t *testing.T) {
		const manifestHash = "c2adac825ae86b3c1b60467e90383358ef25e090c4987a11d50bde283e746e63"
		const sourceHash = "870b0ceb4de8a5560ae7cdf551d77ea64acb42d0d9036ac7696562df2a1de4e3"
		const hostHash = "37bdf9f6cf8699d2111b7b52e35cc8fa5cd150c680744edd058c3002000ca915"
		const rootsHash = "ff462072f58219172a543874b4cc601536c143950e41ca2950c771c41539c5cb"
		originalState := retentionOriginalNativeState()
		zero := strings.Repeat("0", 64)
		originalLaunch := strings.Join([]string{"launch1", "prepare", zero, zero, manifestHash, "fixture", "owner",
			zero, hostHash, rootsHash, sourceHash, "Q", "preparation", "bench-20261031T120000Z",
			strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		launch, err := parseRetainLaunch(originalLaunch)
		if err != nil {
			t.Fatal(err)
		}
		var artifacts strings.Builder
		for i, role := range []string{"runner", "checker", "daemon", "runtime", "client", "receiver", "dockerfile",
			"frontend", "graph", "image", "inputs", "head", "query", "base", "source_dossiers", "configuration", "source_freeze"} {
			if i != 0 {
				artifacts.WriteByte(',')
			}
			fmt.Fprintf(&artifacts, `["%s","%s"]`, role, zero)
		}
		historicalSource := `{"pins":["moby29.4.0","buildkit0.29.0","containerd2.2.2","go-runc1.1.0","runc1.3.5","linux6.18","fsutil-a2aa163d723f","go1.27.2"],"artifacts":[` +
			artifacts.String() + `],"exclusions":["rootless","snapshotter","host-network","extra-exec","hooks","cdi","privileged","secrets","ssh","tmpfs-mount","cache-mount","plugins","volumes","emulation","external-journal","mmp","resize"],"native_state":` + originalState + `}`
		source := `{"pins":["moby29.9.1","buildkit0.34.0","containerd2.4.2","go-runc1.2.1","runc1.5.2","linux7.2.11-tkg-eevdf","fsutil-83cac42c1c52","go1.27.2"],"artifacts":[` +
			artifacts.String() + `],"exclusions":["rootless","host-network","extra-exec","hooks","cdi","privileged","secrets","ssh","tmpfs-mount","cache-mount","plugins","volumes","emulation","external-journal","mmp","resize"],"native_state":` + originalState + `}`
		var domainBytes strings.Builder
		for i, role := range []string{"P", "H", "Q", "R", "W1", "W2", "W3", "W4", "W5", "W6", "W7"} {
			if i != 0 {
				domainBytes.WriteByte(',')
			}
			n := i + 1
			fmt.Fprintf(&domainBytes, `["%s",%d,["259","%d","2","%d","%d","1000","0700"],["00000000-0000-0000-0000-%012d","0","0","0","4096","25","100","8","%d","%d"],["%d","%d","200","2200","1"],["1","synthetic-model","synthetic-serial","synthetic-fw","pcie","0000:00:00.0"],["4096","1","98304","99","4096","1","4096","1"],["owner","maintained-no-reuse"]]`,
				role, n+5, n, n, n+100, n, n, n, n, 200*i)
		}
		manifestBytes := func(profile, kernel, source string) []byte {
			return []byte(`{"schema":1,"profile":"` + profile + `","epoch":"fixture","owner_binding":{"record":"owner","reserved_bytes":"1126400","reserved_inodes":"1100","exclusion":"` +
				zero + `"},"host_binding":{"host":"host","boot":"00000000-0000-0000-0000-000000000001","kernel":"` + kernel + `","mntns":"1","root":["1","1"]},"source_binding":` +
				source + `,"domains":[` + domainBytes.String() + `],"routes":[["daemon","P"],["buildkit","P"],["runtime","H"],["daemon_temp","P"],["client","Q"],["preparation","Q"],["published","R"],["checkpoint","Wi"],["envelope","Q"],["work","Wi"],["ipc","MEM"],["network_payload","P"],["network_runtime","H"],["incidental","H"]],"actors":["daemon","builder","runtime","client","receiver","preparer","acquisition","worker","retainer","network","kernel","incidental"],"consumers":{"required":["children","execution","commit","cache_save","samples","provenance","history_complete","image","receive","intended_bytes","sync","removal","ack","admission"],"auxiliary":["trace","optimization_insert","incidental_log","network_release","ref_release","kernel_release"]},"recipe":{"slots":["i1","i2","i3","i4","i5","i6","i7"],"prepare":["host-redact","work"],"positions":"20","workers":"131","window_seconds":"120","timed_calls":"54600","warmups":"10400","jobs":"1000","demands":"` +
				zero + `"}}`)
		}
		historical := manifestBytes("native-classic-overlay2-v1", "6.18", historicalSource)
		if len(historical) != 10502 ||
			retainHash(historical) != "66af24ca823c98c77ddcf270380d83e0ee0326a81c70990fd0ef35ceda4cc218" ||
			retainHash([]byte(historicalSource)) != "9df13324fc5bac609f4757ca5db6480dc05c18f61f7d8e010858163bd1520c54" {
			t.Fatal("historical manifest bytes changed")
		}
		if _, _, err := decodeRetainManifest(historical, launch); retainReachedLeaf(err) != "BD-DOMAIN:prepare:profile:manifest:closed:shape" {
			t.Fatalf("historical profile admitted as current: %v", err)
		}
		data := manifestBytes("native-containerd-overlayfs-v1", "7.2.11-tkg-eevdf", source)
		if retainHash(data) != manifestHash || retainHash([]byte(source)) != sourceHash {
			t.Fatal("current independently declared manifest hashes disagree")
		}
		for _, purpose := range []string{"prepare", "acquire"} {
			t.Run(purpose, func(t *testing.T) {
				expected := launch
				if purpose == "acquire" {
					expected.purpose, expected.role, expected.slot = purpose, "W1", "i1"
				}
				manifest, domains, err := decodeRetainManifest(data, expected)
				if err != nil || len(domains) != 11 ||
					manifest.SourceBinding.NativeState.Restore != [4]string{"4093", "16384", "0000000000000000", "0000000000000000"} ||
					len(data) != 10516 {
					t.Fatalf("original grammar fixture = %+v, domains=%d, %v", manifest.SourceBinding, len(domains), err)
				}
			})
		}
		reordered := strings.Replace(source, `{"pins":`, `{"native_state":`+originalState+`,"pins":`, 1)
		reordered = strings.Replace(reordered, `,"native_state":`+originalState+`}`, `}`, 1)
		for _, tc := range []struct {
			name string
			data []byte
		}{
			{"old three key source", bytes.Replace(data, []byte(`,"native_state":`+originalState), nil, 1)},
			{"null state", bytes.Replace(data, []byte(originalState), []byte(`null`), 1)},
			{"short state", bytes.Replace(data, []byte(originalState), []byte(`["4093","16384","0000000000000000"]`), 1)},
			{"numeric limit", bytes.Replace(data, []byte(originalState), []byte(`[4093,"16384","0000000000000000","0000000000000000"]`), 1)},
			{"reordered source", bytes.Replace(data, []byte(source), []byte(reordered), 1)},
			{"duplicate state", bytes.Replace(data, []byte(`"native_state":`), []byte(`"native_state":`+originalState+`,"native_state":`), 1)},
			{"trailing bytes", append(append([]byte(nil), data...), ' ')},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, _, err := decodeRetainManifest(tc.data, launch)
				if retainReachedLeaf(err) != "BD-DOMAIN:prepare:profile:manifest:closed:shape" {
					t.Fatalf("native source grammar = %v", err)
				}
			})
		}
		for _, tc := range []struct {
			name, want string
		}{
			{"source hash", "BD-AUTHORITY:prepare:launch:validate:expected:identity"},
			{"whole manifest hash", "BD-DOMAIN:prepare:manifest:hash:bytes:identity"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				expected := launch
				if tc.name == "source hash" {
					expected.source = zero
				} else {
					expected.manifest = zero
				}
				_, _, err := decodeRetainManifest(data, expected)
				if retainReachedLeaf(err) != tc.want {
					t.Fatalf("independent hash refusal = %v; want %s", err, tc.want)
				}
			})
		}
		for _, change := range []struct{ name, from, to string }{
			{"other limit", `["6","4096","4096"]`, `["6","4095","4096"]`},
			{"root credentials", `[["0","0","0","0"]`, `[["1","0","0","0"]`},
			{"affinity tail", `["0","1","2","3"]`, `["0","1","2","4"]`},
			{"cap bounding", `"00000000a80425fb","0000000000000000"]`, `"00000000a80425fa","0000000000000000"]`},
		} {
			t.Run(change.name+" complete hash coverage", func(t *testing.T) {
				changedSource := strings.Replace(source, change.from, change.to, 1)
				changed := bytes.Replace(data, []byte(source), []byte(changedSource), 1)
				if bytes.Equal(changed, data) {
					t.Fatal("independent input opposition did not change source")
				}
				expected := launch
				expected.manifest = retainHash(changed)
				_, _, err := decodeRetainManifest(changed, expected)
				if retainReachedLeaf(err) != "BD-AUTHORITY:prepare:launch:validate:expected:identity" {
					t.Fatalf("partial native source hash accepted: %v", err)
				}
				expected = launch
				expected.source = retainHash([]byte(changedSource))
				_, _, err = decodeRetainManifest(changed, expected)
				if retainReachedLeaf(err) != "BD-DOMAIN:prepare:manifest:hash:bytes:identity" {
					t.Fatalf("partial manifest hash accepted: %v", err)
				}
			})
		}
	})

	t.Run("original native metadata", func(t *testing.T) {
		run := "0123456789abcdef"
		original := []string{"PATH=/bin", "HOSTNAME=111111111111", "HOME=/home/boxset", "GODEBUG=gctrace=1\n"}
		safe := []string{"PATH=/bin", "HOSTNAME=111111111111", "HOME=/home/boxset"}
		literal := []string{"-bench-retain", "native-bootstrap", "nb1", run, "4", "1", "3", "GODEBUG", "gctrace=1\n",
			"8", "1", "40", "41", "1000", "1000", "4093", "16384", "0000000000000000", "0000000000000000", "1", "--", "/bin/true"}
		command, err := retainNativeCommand(run, original, [6]string{"8", "1", "40", "41", "1000", "1000"},
			[4]string{"4093", "16384", "0000000000000000", "0000000000000000"}, []string{"/bin/true"})
		if err != nil || !bytes.Equal(encodeJSON(command), encodeJSON(literal)) {
			t.Fatalf("native Cmd = %q, %v; want independent literal %q", command, err, literal)
		}
		metadata, err := decodeRetainNativeMetadata(literal[2:], safe)
		if err != nil || metadata.run != run || metadata.directory != 40 || metadata.fifo.Ino != 41 ||
			metadata.fifo.Uid != 1000 || metadata.fifo.Gid != 1000 ||
			metadata.state.nofile != (syscall.Rlimit{Cur: 4093, Max: 16384}) ||
			!bytes.Equal(encodeJSON(metadata.environment), encodeJSON(original)) ||
			len(metadata.argv) != 1 || metadata.argv[0] != "/bin/true" {
			t.Fatalf("native metadata = %+v, %v", metadata, err)
		}
		for _, tc := range []struct {
			name  string
			index int
			value string
		}{
			{"version", 2, "nb2"}, {"run", 3, "0123456789abcdeg"},
			{"count", 4, "04"}, {"environment count", 4, "5"}, {"insertion count", 5, "6"},
			{"insertion index", 6, "4"}, {"insertion key", 7, "OUT"},
			{"device", 9, "-1"}, {"uid API bound", 13, "4294967296"},
			{"soft range", 15, "16385"}, {"hard decimal", 16, "016384"},
			{"mask", 17, "000000000000000A"}, {"ignore", 18, "0000000000000100"},
			{"argc", 19, "2"}, {"delimiter", 20, "env"}, {"empty command", 21, ""},
			{"dot command", 21, "."}, {"parent command", 21, ".."},
			{"NUL command", 21, "/bin/true\x00"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				bad := append([]string(nil), literal...)
				bad[tc.index] = tc.value
				if _, err := decodeRetainNativeMetadata(bad[2:], safe); err == nil {
					t.Fatal("malformed native metadata accepted")
				}
				var output bytes.Buffer
				status := runRetainWithOps(bad[1:], safe, strings.NewReader(""), &output, io.Discard,
					retentionNativeOutputOps(t, 1, &output), "", retainExpectedPublication{kind: retainExpectedNotApplicable})
				if status == 0 {
					t.Fatal("malformed native invocation succeeded")
				}
				if tc.name != "run" && output.String() != "fail1:"+run+":meta:0:none:0\n" {
					t.Fatalf("native metadata refusal = %d/%q", status, output.String())
				}
				if tc.name == "run" && output.Len() != 0 {
					t.Fatal("foreign invalid RUNID echoed")
				}
			})
		}
		for _, bad := range [][]string{literal[2:21], append(append([]string(nil), literal[2:]...), "extra")} {
			if _, err := decodeRetainNativeMetadata(bad, safe); err == nil {
				t.Fatal("wrong native arity accepted")
			}
		}
		for _, bad := range [][]string{
			{"PATH=/bin", "HOME=/home/boxset", "GODEBUG="},
			{"PATH=/bin", "PATH=/bin", "HOME=/home/boxset"},
			{"PATH=/bin", "=empty-name", "HOME=/home/boxset"},
		} {
			if _, err := decodeRetainNativeMetadata(literal[2:], bad); err == nil {
				t.Fatalf("invalid safe bootstrap environment accepted: %q", bad)
			}
		}
	})

	t.Run("original native state grammar", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			raw  string
			ok   bool
		}{
			{"original", `["4093","16384","0000000000000000","0000000000000000"]`, true},
			{"zero soft", `["0","16384","0000000000000000","0000000000000000"]`, true},
			{"equal limits", `["4093","4093","0000000000000000","0000000000000000"]`, true},
			{"missing", `null`, false},
			{"short", `["4093","16384","0000000000000000"]`, false},
			{"extra", `["4093","16384","0000000000000000","0000000000000000","0"]`, false},
			{"numeric", `[4093,"16384","0000000000000000","0000000000000000"]`, false},
			{"negative", `["-1","16384","0000000000000000","0000000000000000"]`, false},
			{"signed", `["+1","16384","0000000000000000","0000000000000000"]`, false},
			{"leading zero", `["04093","16384","0000000000000000","0000000000000000"]`, false},
			{"overflow", `["18446744073709551616","18446744073709551616","0000000000000000","0000000000000000"]`, false},
			{"opposed limits", `["16384","4093","0000000000000000","0000000000000000"]`, false},
			{"short mask", `["4093","16384","000000000000000","0000000000000000"]`, false},
			{"uppercase mask", `["4093","16384","000000000000000A","0000000000000000"]`, false},
			{"nonhex mask", `["4093","16384","000000000000000g","0000000000000000"]`, false},
			{"unkillable mask", `["4093","16384","0000000000000100","0000000000000000"]`, false},
			{"unstoppable ignore", `["4093","16384","0000000000000000","0000000000040000"]`, false},
			{"escaped decimal", `["\u0034093","16384","0000000000000000","0000000000000000"]`, false},
			{"trailing", `["4093","16384","0000000000000000","0000000000000000"] `, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var fields [4]string
				err := retainStringTuple([]byte(tc.raw), fields[:])
				var state retainNativeState
				if err == nil {
					state, err = retainNativeValues(fields)
				}
				if (err == nil) != tc.ok {
					t.Fatalf("native state = %+v, %v; accepted=%v", state, err, tc.ok)
				}
				if tc.name == "original" && (state.nofile != (syscall.Rlimit{Cur: 4093, Max: 16384}) ||
					state.mask != 0 || state.ignore != 0) {
					t.Fatalf("original state changed: %+v", state)
				}
			})
		}
	})

	t.Run("full original native state grammar", func(t *testing.T) {
		raw := retentionOriginalNativeState()
		original, err := decodeRetainNativeState([]byte(raw))
		if err != nil || original.restore.nofile != (syscall.Rlimit{Cur: 4093, Max: 16384}) ||
			original.limits[6] != (syscall.Rlimit{Cur: 4096, Max: 4096}) ||
			original.limits[8] != (syscall.Rlimit{Cur: 8388608, Max: 8388608}) ||
			original.variants[0].uids != [4]uint32{} ||
			original.variants[2].uids != [4]uint32{1000, 1000, 1000, 1000} ||
			original.variants[6].nnp != 1 || original.variants[0].caps[3] != 0xa80425fb {
			t.Fatalf("complete independent state = %+v / %v", original, err)
		}
		for _, tc := range []struct{ name, from, to string }{
			{"obsolete tuple", raw, `["4093","16384","0000000000000000","0000000000000000"]`},
			{"limit resource order", `["6","4096","4096"]`, `["7","4096","4096"]`},
			{"infinity spelling", `"18446744073709551615"`, `"unlimited"`},
			{"limit opposition", `["6","4096","4096"]`, `["6","4097","4096"]`},
			{"credential range", `[["0","0","0","0"]`, `[["4294967295","0","0","0"]`},
			{"credential count", `[["0","0","0","0"]`, `[["0","0","0"]`},
			{"unsorted groups", `,[],[`, `,["2","1"],[`},
			{"duplicate groups", `,[],[`, `,["1","1"],[`},
			{"cap width", `"00000000a80425fb"`, `"00000200a80425fb"`},
			{"NNP range", `"0","2","1","0","0022"`, `"2","2","1","0","0022"`},
			{"seccomp range", `"0","2","1","0","0022"`, `"0","3","1","0","0022"`},
			{"personality range", `"0","2","1","0","0022"`, `"0","2","1","4294967296","0022"`},
			{"escaped scalar", `"0","2","1","0","0022"`, `"\u0030","2","1","0","0022"`},
			{"umask width", `"0022"`, `"022"`},
			{"umask digit", `"0022"`, `"0082"`},
			{"affinity empty", `["0","1","2","3"]`, `[]`},
			{"affinity tail range", `["0","1","2","3"]`, `["0","1","2","8192"]`},
			{"affinity duplicate", `["0","1","2","3"]`, `["0","1","2","2"]`},
			{"session", `"init","init","/src"`, `"0","init","/src"`},
			{"cwd", `"init","init","/src"`, `"init","init","/tmp"`},
			{"variant order", `"pcapture1"`, `"psource1"`},
			{"missing variant", `,["policy1_111"`, `,["policy1_112"`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				bad := strings.Replace(raw, tc.from, tc.to, 1)
				if bad == raw {
					t.Fatal("fault fixture left original unchanged")
				}
				if _, err := decodeRetainNativeState([]byte(bad)); err == nil {
					t.Fatal("malformed full original state accepted")
				}
			})
		}
	})

	t.Run("literal host root observation", func(t *testing.T) {
		for _, tc := range []struct {
			name     string
			device   uint64
			inode    uint64
			source   error
			want     string
			decision string
		}{
			{"prepare matching", 2049, 2, nil, "", ""},
			{"acquire matching", 2049, 2, nil, "", ""},
			{"device opposition", 2050, 2, nil, "BD-DOMAIN:prepare:profile:manifest:epoch:identity", "access"},
			{"inode opposition", 2049, 3, nil, "BD-DOMAIN:prepare:profile:manifest:epoch:identity", "access"},
			{"source denied", 2049, 2, syscall.EACCES, "BD-DOMAIN:prepare:host_root:stat:metadata:read", "access"},
			{"source unavailable", 2049, 2, syscall.EIO, "BD-DOMAIN:prepare:host_root:stat:metadata:read", "access"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls, releases := 0, 0
				ops := realRetainOps()
				ops.stat = func(path string, st *syscall.Stat_t) error {
					calls++
					if path != "/" {
						t.Fatalf("host-root source = %q", path)
					}
					st.Dev, st.Ino = tc.device, tc.inode
					return tc.source
				}
				ops.close = func(*os.File) error {
					releases++
					return syscall.EBADF
				}
				err := retainHostRoot(retainHostBinding{Root: [2]string{"2049", "2"}}, ops)
				if calls != 1 || releases != 0 {
					t.Fatalf("stat/owned release = %d/%d", calls, releases)
				}
				if tc.want == "" {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				leaf, known := lookupRetention(tc.want)
				if err == nil || retainReachedLeaf(err) != tc.want || !known || leaf.Decision != tc.decision ||
					tc.source != nil && !errors.Is(err, tc.source) {
					t.Fatalf("host root = %v, registration %+v/%v; want %s/%s", err, leaf, known, tc.want, tc.decision)
				}
				var stderr bytes.Buffer
				_ = reportRetainFailure(&stderr, err) // bytes.Buffer write cannot fail; the report bytes are asserted below
				if stderr.String() != "retention: "+tc.want+"\n" {
					t.Fatalf("early source report = %q", stderr.String())
				}
				dir := t.TempDir()
				if err := os.Chmod(dir, 0700); err != nil {
					t.Fatal(err)
				}
				id := retentionIdentityFixture(strings.Repeat("1", 32))
				if err := retentionActionFixture(t, realRetainOps(), retentionExpectedFixture(t, id)).initRetention(dir, id); err != nil {
					t.Fatal(err)
				}
				event := retainEvent{Schema: 1, BoundaryID: tc.want, Stage: leaf.Stage, Resource: leaf.Resource,
					Emitter: leaf.Emitter, Predicate: leaf.Predicate, Check: leaf.Check,
					Family: "preparation", Outcome: "failed", OriginalExit: exitValue{Value: 1},
					ProducerExit: exitValue{Unavailable: true}, SinkExit: exitValue{Unavailable: true},
					Reason: "host_root_unavailable"}
				if err := retentionActionFixture(t, realRetainOps(), retentionExpectedFixture(t, id)).appendRetention(dir, event, nil); err != nil {
					t.Fatal(err)
				}
				store, err := retentionActionFixture(t, realRetainOps(), retentionExpectedFixture(t, id)).openRetainStore(dir)
				if err != nil {
					t.Fatal(err)
				}
				var reopened retainEvent
				journal, readErr := store.walkEvents(func(event retainEvent) { reopened = event })
				closeErr := store.close()
				if readErr != nil || closeErr != nil || journal.incomplete || journal.count != 1 ||
					reopened.BoundaryID != tc.want || reopened.OriginalExit != (exitValue{Value: 1}) {
					t.Fatalf("reopened source = %+v, %v/%v, journal=%+v", reopened, readErr, closeErr, journal)
				}
			})
		}
	})

	t.Run("host source ownership and independence", func(t *testing.T) {
		for _, tc := range []struct {
			name, want, decision string
			closes               int
		}{
			{"healthy", "", "", 2},
			{"root read", "BD-DOMAIN:prepare:host_root:stat:metadata:read", "access", 0},
			{"root opposition", "BD-DOMAIN:prepare:profile:manifest:epoch:identity", "access", 0},
			{"boot open", "BD-DOMAIN:prepare:boot_id:open:source:read", "access", 0},
			{"boot read", "BD-DOMAIN:prepare:boot_id:read:source:read", "access", 1},
			{"boot shape", "BD-DOMAIN:prepare:boot_id:decode:source:shape", "protocol", 1},
			{"boot opposition", "BD-DOMAIN:prepare:profile:manifest:epoch:identity", "access", 1},
			{"boot close", "BD-DOMAIN:prepare:boot_id:close:source:status", "retain", 1},
			{"namespace link read", "BD-DOMAIN:prepare:host_ns:readlink:target:read", "access", 1},
			{"namespace link shape", "BD-DOMAIN:prepare:host_ns:decode:target:shape", "protocol", 1},
			{"namespace open", "BD-DOMAIN:prepare:host_ns:open:descriptor:read", "access", 1},
			{"namespace metadata", "BD-DOMAIN:prepare:host_ns:fstat:descriptor:read", "access", 2},
			{"namespace opposition", "BD-DOMAIN:prepare:profile:manifest:epoch:identity", "access", 2},
			{"namespace close", "BD-DOMAIN:prepare:host_ns:close:held_descriptor:status", "retain", 2},
			{"metadata and close", "BD-DOMAIN:prepare:host_ns:fstat:descriptor:read", "access", 2},
		} {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				boot := "00000000-0000-0000-0000-000000000001\n"
				switch tc.name {
				case "boot shape":
					boot = "not-a-uuid\n"
				case "boot opposition":
					boot = "00000000-0000-0000-0000-000000000002\n"
				}
				if err := os.WriteFile(filepath.Join(root, "boot"), []byte(boot), 0600); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "namespace"), []byte("namespace"), 0600); err != nil {
					t.Fatal(err)
				}
				ops := realRetainOps()
				statCalls, closes := 0, 0
				ops.stat = func(path string, st *syscall.Stat_t) error {
					statCalls++
					if path != "/" {
						t.Fatalf("wrong root observation %q", path)
					}
					st.Dev, st.Ino = 2049, 2
					if tc.name == "root read" {
						return syscall.EIO
					}
					if tc.name == "root opposition" {
						st.Ino = 3
					}
					return nil
				}
				ops.open = func(path string, flags int, mode os.FileMode) (*os.File, error) {
					switch path {
					case "/proc/sys/kernel/random/boot_id":
						if tc.name == "boot open" {
							return nil, syscall.EACCES
						}
						return os.OpenFile(filepath.Join(root, "boot"), flags, mode)
					case "/proc/self/ns/mnt":
						if flags != os.O_RDONLY|syscall.O_CLOEXEC || mode != 0 {
							t.Fatalf("namespace flags = %x/%o", flags, mode)
						}
						if tc.name == "namespace open" {
							return nil, syscall.EACCES
						}
						return os.OpenFile(filepath.Join(root, "namespace"), flags, mode)
					default:
						t.Fatalf("unqualified source %q", path)
						return nil, syscall.EINVAL
					}
				}
				ops.read = func(file *os.File, data []byte) (int, error) {
					n, err := file.Read(data)
					if tc.name == "boot read" {
						err = syscall.EIO
					}
					return n, err
				}
				ops.readlink = func(path string, data []byte) (int, error) {
					if path != "/proc/self/ns/mnt" || len(data) != 129 {
						t.Fatalf("namespace link source %q/%d", path, len(data))
					}
					if tc.name == "namespace link read" {
						return 0, syscall.EIO
					}
					if tc.name == "namespace link shape" {
						return copy(data, "mnt:[017]"), nil
					}
					return copy(data, "mnt:[17]"), nil
				}
				ops.fstat = func(fd int, st *syscall.Stat_t) error {
					if err := syscall.Fstat(fd, st); err != nil {
						return err
					}
					if tc.name == "namespace metadata" || tc.name == "metadata and close" {
						return syscall.EIO
					}
					st.Ino = 17
					if tc.name == "namespace opposition" {
						st.Ino = 18
					}
					return nil
				}
				ops.close = func(file *os.File) error {
					closes++
					err := file.Close()
					if tc.name == "boot close" || filepath.Base(file.Name()) == "namespace" &&
						(tc.name == "namespace close" || tc.name == "metadata and close") {
						err = errors.Join(err, syscall.ENOSPC)
					}
					return err
				}
				err := retainHostObservations(retainHostBinding{Root: [2]string{"2049", "2"},
					Boot: "00000000-0000-0000-0000-000000000001", Mntns: "17"}, ops)
				if statCalls != 1 || closes != tc.closes {
					t.Fatalf("observation lifetime = %d/%d, want 1/%d", statCalls, closes, tc.closes)
				}
				if tc.want == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					leaf, known := lookupRetention(tc.want)
					if retainReachedLeaf(err) != tc.want || !known || leaf.Decision != tc.decision {
						t.Fatalf("host source = %v, %+v/%v; want %s/%s", err, leaf, known, tc.want, tc.decision)
					}
				}
				if tc.name == "metadata and close" && (!errors.Is(err, syscall.EIO) || !errors.Is(err, syscall.ENOSPC) ||
					!strings.Contains(err.Error(), "BD-DOMAIN:prepare:host_ns:close:held_descriptor:status")) {
					t.Fatalf("source primary/cleanup lost: %v", err)
				}
			})
		}
	})

	t.Run("held runner source routes", func(t *testing.T) {
		for _, tc := range []struct {
			name, want, decision string
		}{
			{"healthy", "", ""},
			{"metadata read", "BD-AUTHORITY:prepare:launch:fstat:descriptor:read", "access"},
			{"checksum read", "BD-AUTHORITY:prepare:runner:pread:bytes:read", "access"},
			{"metadata shape", "BD-AUTHORITY:prepare:launch:decode:metadata:shape", "protocol"},
			{"owner opposition", "BD-AUTHORITY:prepare:launch:validate:owner:identity", "access"},
			{"checksum opposition", "BD-AUTHORITY:prepare:launch:validate:expected:identity", "retain"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "runner")
				if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
					t.Fatal(err)
				}
				file, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := file.Close(); err != nil {
						t.Error(err)
					}
				}()
				if _, err := file.Seek(1, io.SeekStart); err != nil {
					t.Fatal(err)
				}
				ops := realRetainOps()
				ops.fstat = func(fd int, st *syscall.Stat_t) error {
					if tc.name == "metadata read" {
						return syscall.EIO
					}
					if err := syscall.Fstat(fd, st); err != nil {
						return err
					}
					if tc.name == "owner opposition" {
						st.Mode |= 0040
					}
					return nil
				}
				ops.pread = func(fd int, data []byte, offset int64) (int, error) {
					if tc.name == "checksum read" {
						return 0, syscall.EIO
					}
					return syscall.Pread(fd, data, offset)
				}
				cap := int64(1048576)
				if tc.name == "metadata shape" {
					cap = 2
				}
				digest := "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
				if tc.name == "checksum opposition" {
					digest = strings.Repeat("0", 64)
				}
				_, err = retainReadHeld(int(file.Fd()), cap, 0600, digest, "runner", ops)
				if tc.want == "" {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					leaf, known := lookupRetention(tc.want)
					if retainReachedLeaf(err) != tc.want || !known || leaf.Decision != tc.decision {
						t.Fatalf("runner source = %v, %+v/%v; want %s/%s", err, leaf, known, tc.want, tc.decision)
					}
				}
				offset, seekErr := file.Seek(0, io.SeekCurrent)
				if seekErr != nil || offset != 1 {
					t.Fatalf("borrowed offset changed = %d/%v", offset, seekErr)
				}
				data, readErr := os.ReadFile(path)
				if readErr != nil || string(data) != "abc" {
					t.Fatalf("runner source changed = %q/%v", data, readErr)
				}
			})
		}
	})

	t.Run("owner capture canonical boundary", func(t *testing.T) {
		digest := strings.Repeat("0", 64)
		launch := strings.Join([]string{"launch1", "prepare", digest, digest, digest, "epoch", "owner", digest,
			digest, digest, digest, "Q", "preparation", "bench-20261031T120000Z", strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		original := []byte(`["owner-input1","` + launch + `","/fixture/manifest",["/fixture/P","/fixture/H","/fixture/Q","/fixture/R","/fixture/W1","/fixture/W2","/fixture/W3","/fixture/W4","/fixture/W5","/fixture/W6","/fixture/W7"],"/fixture/runner",null]`)
		acquireLaunch := strings.Replace(strings.Replace(launch, "launch1:prepare:", "launch1:acquire:", 1), ":Q:preparation:", ":W1:slot:", 1)
		context := `{"run":"bench-20261031T120000Z","attempt":"` + strings.Repeat("1", 32) + `","image":"sha256:` +
			strings.Repeat("a", 64) + `","inputs":"` + strings.Repeat("b", 64) + `","protocol":"` +
			strings.Repeat("c", 64) + `","fixture":"` + strings.Repeat("d", 64) + `","build":"` + strings.Repeat("e", 64) + `"}`
		acquire := bytes.Replace(bytes.Replace(original, []byte(launch), []byte(acquireLaunch), 1), []byte(`,null]`),
			[]byte(fmt.Sprintf(",%s]", encodeJSON([2]any{context, nil}))), 1)
		for _, tc := range []struct {
			name string
			body []byte
			want string
		}{
			{"exact", original, ""},
			{"acquisition original context", acquire, ""},
			{"legacy bare acquisition context", bytes.Replace(bytes.Replace(original, []byte(launch), []byte(acquireLaunch), 1),
				[]byte(`,null]`), []byte(fmt.Sprintf(",%q]", context)), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"noncanonical escape", bytes.Replace(original, []byte(`/fixture/P`), []byte(`/fixture/\u0050`), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"invalid UTF8", bytes.Replace(original, []byte(`/fixture/P`), []byte("/fixture/\xff"), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"newline", append(append([]byte{}, original...), '\n'), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"nul", append(append([]byte{}, original...), 0), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"unknown field", bytes.Replace(original, []byte(`,null]`), []byte(`,null,0]`), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"null root", bytes.Replace(original, []byte(`"/fixture/P"`), []byte(`null`), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"relative root", bytes.Replace(original, []byte(`"/fixture/P"`), []byte(`"fixture/P"`), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"empty", nil, "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"acquisition missing context", bytes.Replace(bytes.Replace(bytes.Replace(original,
				[]byte(`launch1:prepare:`), []byte(`launch1:acquire:`), 1),
				[]byte(`:Q:preparation:`), []byte(`:W1:slot:`), 1),
				[]byte(`,null]`), []byte(`,""]`), 1), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
			{"over cap", bytes.Repeat([]byte("x"), 65537), "BD-AUTHORITY:prepare:owner_input:validate:canonical:shape"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				status := runRetain([]string{"owner-input", "99999999999", "500"}, nil, bytes.NewReader(tc.body), &stdout, &stderr)
				if tc.want == "" {
					if status != 0 || !bytes.Equal(stdout.Bytes(), tc.body) || stderr.Len() != 0 {
						t.Fatalf("capture = %d, %q, %q", status, stdout.Bytes(), stderr.String())
					}
				} else if status == 0 || stdout.Len() != 0 || stderr.String() != "retention: "+tc.want+"\n" {
					t.Fatalf("refusal = %d, %q, %q; want %s", status, stdout.Bytes(), stderr.String(), tc.want)
				}
			})
		}
		for _, tc := range []struct {
			name   string
			reader io.Reader
			writer io.Writer
			want   string
		}{
			{"failed original EOF", &errReader{data: original}, io.Discard, "BD-AUTHORITY:prepare:owner_input:read:bounded_record:read"},
			{"failed original output", bytes.NewReader(original), failWriter{}, "BD-AUTHORITY:prepare:owner_input:write:validated_record:write"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var stderr bytes.Buffer
				status := runRetain([]string{"owner-input", "99999999999", "500"}, nil, tc.reader, tc.writer, &stderr)
				leaf, known := lookupRetention(tc.want)
				if status == 0 || stderr.String() != "retention: "+tc.want+"\n" || !known ||
					(tc.name == "failed original EOF" && leaf.Decision != "access") ||
					(tc.name == "failed original output" && leaf.Decision != "retain") {
					t.Fatalf("original I/O = %d, %q, %+v/%v", status, stderr.String(), leaf, known)
				}
			})
		}
		for _, fault := range []string{"healthy", "write", "close", "write_close", "nonprogress", "short"} {
			t.Run("output release/"+fault, func(t *testing.T) {
				sink := &retentionOutput{fault: fault}
				var stderr bytes.Buffer
				status := runRetain([]string{"owner-input", "99999999999", "500"}, nil, bytes.NewReader(original), sink, &stderr)
				want := ""
				if fault == "write" || fault == "write_close" || fault == "nonprogress" || fault == "short" {
					want += "retention: BD-AUTHORITY:prepare:owner_input:write:validated_record:write\n"
				}
				if fault == "close" || fault == "write_close" {
					want += "retention: BD-AUTHORITY:prepare:owner_input:close:validated_record:status\n"
				}
				if (status == 0) != (fault == "healthy") || stderr.String() != want || sink.writes != 1 || sink.closes != 1 {
					t.Fatalf("capture output = %d, %q, writes=%d closes=%d", status, stderr.String(), sink.writes, sink.closes)
				}
				if fault == "healthy" || fault == "close" {
					if !bytes.Equal(sink.Bytes(), original) {
						t.Fatal("surviving original output changed")
					}
				} else if fault == "short" {
					if !bytes.Equal(sink.Bytes(), original[:1]) {
						t.Fatal("partial original output lost")
					}
				} else if sink.Len() != 0 {
					t.Fatal("failed output fabricated declaration")
				}
			})
		}
	})

	t.Run("original context comparison", func(t *testing.T) {
		digest := strings.Repeat("0", 64)
		launch := strings.Join([]string{"launch1", "acquire", digest, digest, digest, "epoch", "owner", digest,
			digest, digest, digest, "W1", "slot", "bench-20261031T120000Z", strings.Repeat("1", 32), strings.Repeat("2", 32)}, ":")
		original := `{"run":"bench-20261031T120000Z","attempt":"` + strings.Repeat("1", 32) + `","image":"sha256:` +
			strings.Repeat("a", 64) + `","inputs":"` + strings.Repeat("b", 64) + `","protocol":"` +
			strings.Repeat("c", 64) + `","fixture":"` + strings.Repeat("d", 64) + `","build":"` + strings.Repeat("e", 64) + `"}`
		expectedPair := string(encodeJSON([2]any{original, nil}))
		for _, tc := range []struct {
			name, actual, pair, want string
		}{
			{"same original", original, "99999999999:500", ""},
			{"opposed image", strings.Replace(original, strings.Repeat("a", 64), strings.Repeat("f", 64), 1), "99999999999:500",
				"BD-AUTHORITY:prepare:context:validate:actual_binding:identity"},
			{"noncanonical actual", original + "\n", "99999999999:500",
				"BD-AUTHORITY:prepare:context:validate:original_record:shape"},
			{"missing original pair", original, "", "BD-AUTHORITY:prepare:budget:validate:runner_pair:shape"},
			{"opposed original pair", original, "99999999999:499", "BD-AUTHORITY:prepare:budget:validate:original_pair:identity"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var stdout, stderr bytes.Buffer
				env := []string{retainBudgetEnv + "=" + tc.pair, "BOXSET_BENCH_ORIGINAL_CONTEXT7=" + expectedPair}
				status := runRetain([]string{"context", "99999999999", "500", launch, expectedPair, tc.actual}, env, nil, &stdout, &stderr)
				wantDiagnostic := ""
				if tc.want != "" {
					wantDiagnostic = "retention: " + tc.want + "\n"
				}
				if stdout.Len() != 0 || (status == 0) != (tc.want == "") || stderr.String() != wantDiagnostic {
					t.Fatalf("context = %d, %q, %q; want %s", status, stdout.Bytes(), stderr.String(), tc.want)
				}
			})
		}
	})

	t.Run("owned textual source releases", func(t *testing.T) {
		for _, source := range []struct {
			stage, name string
			directory   bool
		}{
			{"prepare", "mountinfo", false}, {"prepare", "boot_id", false},
			{"prepare", "sys_dev", false}, {"prepare", "sys_partition", false},
			{"prepare", "sys_start", false}, {"prepare", "sys_size", false},
			{"prepare", "sys_parent_size", false}, {"prepare", "sys_diskseq", false},
			{"prepare", "sys_namespace", false}, {"prepare", "sys_model", false},
			{"prepare", "sys_serial", false}, {"prepare", "sys_firmware", false},
			{"prepare", "sys_transport", false}, {"prepare", "sys_pci", false},
			{"prepare", "sys_holders", true}, {"prepare", "sys_slaves", true},
			{"execution", "init_stat", false}, {"execution", "init_status", false},
			{"execution", "pidfd_info", false}, {"execution", "init_limits", false},
		} {
			faults := []string{"healthy", "open", "read", "close", "read_close"}
			if !source.directory {
				faults = append(faults, "cap", "cap_close")
			}
			for _, fault := range faults {
				t.Run(source.name+"/"+fault, func(t *testing.T) {
					root := t.TempDir()
					path := filepath.Join(root, "source")
					body := []byte("42\n")
					if source.directory {
						if err := os.Mkdir(path, 0700); err != nil {
							t.Fatal(err)
						}
					} else {
						if fault == "cap" || fault == "cap_close" {
							limit := 65536
							if source.name == "mountinfo" {
								limit = 1048576
							}
							body = bytes.Repeat([]byte("z"), limit+1)
						}
						if err := os.WriteFile(path, body, 0600); err != nil {
							t.Fatal(err)
						}
					}
					ops := realRetainOps()
					opens, reads, closes, observedBytes := 0, 0, 0, 0
					ops.open = func(name string, flags int, mode os.FileMode) (*os.File, error) {
						opens++
						want := os.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
						if source.directory {
							want |= syscall.O_DIRECTORY
						}
						if name != path || flags != want || mode != 0 {
							t.Fatalf("source open = %q/%x/%o; want %q/%x/0", name, flags, mode, path, want)
						}
						if fault == "open" {
							name = filepath.Join(root, "absent")
						}
						return os.OpenFile(name, flags, mode)
					}
					ops.read = func(file *os.File, data []byte) (int, error) {
						n, err := file.Read(data)
						reads++
						observedBytes += n
						if fault == "read" || fault == "read_close" {
							err = errors.Join(err, syscall.EIO)
						}
						return n, err
					}
					ops.dirent = func(fd int, data []byte) (int, error) {
						n, err := syscall.ReadDirent(fd, data)
						reads++
						observedBytes += n
						if fault == "read" || fault == "read_close" {
							err = errors.Join(err, syscall.EIO)
						}
						return n, err
					}
					ops.close = func(file *os.File) error {
						closes++
						err := file.Close()
						if fault == "close" || fault == "read_close" || fault == "cap_close" {
							err = errors.Join(err, syscall.ENOSPC)
						}
						return err
					}
					got, err := retainSourceRead(path, source.name, ops)
					prefix := "BD-DOMAIN:" + source.stage + ":" + source.name
					closeID := prefix + ":close:source:status"
					want, decision := "", ""
					switch fault {
					case "open":
						want, decision = prefix+":open:source:read", "access"
					case "read", "read_close":
						want, decision = prefix+":read:source:read", "access"
					case "close":
						want, decision = closeID, "retain"
					case "cap", "cap_close":
						want, decision = prefix+":decode:source:shape", "protocol"
					}
					if want == "" {
						if err != nil {
							t.Fatal(err)
						}
						if !source.directory && !bytes.Equal(got, body) {
							t.Fatalf("original source bytes changed: %q", got)
						}
						if source.directory {
							var names []string
							for offset := 0; offset < len(got); {
								if len(got)-offset < 20 {
									t.Fatal("short original directory record")
								}
								size := int(binary.LittleEndian.Uint16(got[offset+16 : offset+18]))
								if size < 20 || size > len(got)-offset {
									t.Fatal("invalid original directory record")
								}
								raw := got[offset+19 : offset+size]
								end := bytes.IndexByte(raw, 0)
								if end < 1 {
									t.Fatal("missing original directory name")
								}
								names = append(names, string(raw[:end]))
								offset += size
							}
							if len(names) != 2 || names[0] == names[1] || (names[0] != "." && names[0] != "..") || (names[1] != "." && names[1] != "..") {
								t.Fatalf("original empty directory entries = %q", names)
							}
						}
					} else {
						leaf, known := lookupRetention(want)
						if err == nil || retainReachedLeaf(err) != want || !known || leaf.Decision != decision {
							t.Fatalf("source refusal = %v, registration %+v/%v; want %s/%s", err, leaf, known, want, decision)
						}
					}
					wantCloses := 1
					if fault == "open" {
						wantCloses = 0
					}
					if opens != 1 || closes != wantCloses || fault != "open" && (reads == 0 || observedBytes == 0) {
						t.Fatalf("actual source lifetime = open:%d read:%d bytes:%d close:%d", opens, reads, observedBytes, closes)
					}
					if fault == "read_close" || fault == "cap_close" {
						if !strings.Contains(err.Error(), closeID) || !errors.Is(err, syscall.ENOSPC) {
							t.Fatalf("source cleanup lost: %v", err)
						}
					}
					if !source.directory {
						surviving, err := os.ReadFile(path)
						if err != nil || !bytes.Equal(surviving, body) {
							t.Fatalf("source changed after refusal/release: %v", err)
						}
					}
				})
			}
		}
	})

	// The annex expands by explicit enumeration, not a wildcard grammar. The
	// original 617 host / 95 child / 712 map stays literal; the pending
	// predecessor retirement adds exactly one host leaf.
	original, err := parseRetentionRows(retentionMapTSV)
	if err != nil {
		t.Fatal(err)
	}
	originalLeaves, err := expandRetention(original)
	if err != nil {
		t.Fatal(err)
	}
	if len(originalLeaves) != 712 || countPrefix(originalLeaves, "BD-") != 617 || countPrefix(originalLeaves, "BC-") != 95 {
		t.Fatalf("original map = %d/%d/%d, want 712/617/95", len(originalLeaves),
			countPrefix(originalLeaves, "BD-"), countPrefix(originalLeaves, "BC-"))
	}
	for _, leaf := range originalLeaves {
		if got, ok := lookupRetention(leaf.ID()); !ok || got != leaf {
			t.Fatalf("original leaf lost or changed: %+v", leaf)
		}
	}
	if got := countPrefix(retentionTable, "BD-"); got != retainHostLeaves {
		t.Fatalf("host leaves = %d, want %d", got, retainHostLeaves)
	}
	if got := countPrefix(retentionTable, "BC-"); got != retainChildLeaves {
		t.Fatalf("child leaves = %d, want %d", got, retainChildLeaves)
	}
	if len(retentionTable) != 713 || len(retentionOperations) != 205 || len(retentionByID) != 1019 || len(retentionLibraryTable) != retainLibraryLeaves || len(retentionWantedTable) != retainWantedLeaves || len(retentionVersionTable) != retainVersionLeaves || len(retentionAnimeTable) != retainAnimeLeaves {
		t.Fatalf("compatibility/operations/index/library/wanted/version/anime = %d/%d/%d/%d/%d/%d/%d, want 713/205/1019/30/45/8/18",
			len(retentionTable), len(retentionOperations), len(retentionByID), len(retentionLibraryTable), len(retentionWantedTable), len(retentionVersionTable), len(retentionAnimeTable))
	}
	if leaf, ok := lookupRetention("BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"); !ok || leaf.Decision != "retain" {
		t.Fatalf("pending predecessor unlink = %+v, %v", leaf, ok)
	}
	for _, l := range retentionTable {
		id := l.ID()
		if len(id) > retainMaxName || strings.Count(id, ":") != 5 || !retentionDecisions[l.Decision] {
			t.Fatalf("illegal leaf %q decision %q", id, l.Decision)
		}
		if _, ok := lookupRetention(id); !ok {
			t.Fatalf("leaf %q does not resolve", id)
		}
	}
	// Both df resources are individually legal, so legal membership alone cannot
	// distinguish the concrete collision; the IDs must differ in the resource.
	configDF := "BD-STORAGE:before:config:df:backing:read"
	workDF := "BD-STORAGE:before:work:df:backing:read"
	if _, ok := lookupRetention(configDF); !ok {
		t.Fatal("config df read is not legal")
	}
	if _, ok := lookupRetention(workDF); !ok {
		t.Fatal("work df read is not legal")
	}
	if configDF == workDF {
		t.Fatal("df collision IDs are equal")
	}
	if _, ok := lookupRetention("BD-STORAGE:before:volume:df:backing:read"); ok {
		t.Fatal("undeclared resource was accepted")
	}

	t.Run("occupied initialization candidate survives", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "terminal.json.part")
		original := []byte("independently retained candidate")
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		var out, diagnostic bytes.Buffer
		attempt := strings.Repeat("1", 32)
		status := runRetain(retentionIdentityArgs(dir, attempt),
			retentionFixtureEnvironment(retentionExpectedFixture(t, retentionIdentityFixture(attempt)), nil),
			nil, &out, &diagnostic)
		if status == 0 || !strings.Contains(diagnostic.String(),
			"BD-RETAIN-FINAL:retention:terminal:create:private_part:write") {
			t.Fatalf("occupied part = %d, %q", status, diagnostic.String())
		}
		current, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(current, original) {
			t.Fatalf("occupied candidate changed: %q, %v", current, err)
		}
		if _, err := os.Lstat(filepath.Join(dir, "terminal.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("occupied initialization published terminal: %v", err)
		}
	})

	t.Run("custody generation stays integer", func(t *testing.T) {
		launch := retainLaunch{origin: strings.Repeat("1", 32), manifest: strings.Repeat("2", 64),
			epoch: "epoch", role: "W1", slot: "slot", run: "bench-20261031T120000Z", attempt: strings.Repeat("3", 32)}
		image, inputs := "sha256:"+strings.Repeat("a", 64), strings.Repeat("b", 64)
		protocol, fixture, build := strings.Repeat("c", 64), strings.Repeat("d", 64), strings.Repeat("e", 64)
		owner := retainOwnerInput{launch: launch, context: fmt.Sprintf(
			`{"run":%q,"attempt":%q,"image":%q,"inputs":%q,"protocol":%q,"fixture":%q,"build":%q}`,
			launch.run, launch.attempt, image, inputs, protocol, fixture, build)}
		for _, generation := range []string{"1", "9007199254740993", "9223372036854775807"} {
			data := []byte(fmt.Sprintf(
				`["custody1",%q,%q,%q,%q,%q,%q,%q,%q,%q,%q,%q,%q,["259","1","100","200"],%s,[0,"closed"],[["input_reader","closed",%q],["measured","closed",%q],["sampler","closed",["123","456"]]]]`,
				launch.origin, launch.manifest, launch.epoch, launch.role, launch.slot, launch.run, launch.attempt,
				image, inputs, protocol, fixture, build, generation, strings.Repeat("4", 64), strings.Repeat("5", 64)))
			facts, err := retainCustody(data, owner)
			if err != nil || !facts.settled() || fmt.Sprint(facts.generation) != generation ||
				facts.work != [4]uint64{259, 1, 100, 200} || facts.holders[2].pid != 123 || facts.holders[2].start != 456 {
				t.Fatalf("generation %s = %+v, %v", generation, facts, err)
			}
			n, err := strconv.ParseInt(generation, 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			original := retainCustodyFacts{work: [4]uint64{259, 1, 100, 200}, generation: n, finalizer: 0, closure: "closed",
				holders: [3]retainCustodyHolder{
					{state: "closed", container: strings.Repeat("4", 64)},
					{state: "closed", container: strings.Repeat("5", 64)},
					{state: "closed", pid: 123, start: 456},
				}}
			encoded, err := retainEncodeCustody(original, owner)
			if err != nil || !bytes.Equal(encoded, data) {
				t.Fatalf("typed original encoder = %q, %v; want %q", encoded, err, data)
			}
			for _, opposed := range []string{`[7,"closed"]`, `["unknown","unknown"]`} {
				unhealthy := bytes.Replace(data, []byte(`[0,"closed"]`), []byte(opposed), 1)
				facts, err := retainCustody(unhealthy, owner)
				if err != nil || facts.settled() {
					t.Fatalf("negative original finalizer %s = %+v, %v", opposed, facts, err)
				}
				encoded, err := retainEncodeCustody(facts, owner)
				if err != nil || !bytes.Equal(encoded, unhealthy) {
					t.Fatalf("negative facts changed by encoder: %q, %v; want %q", encoded, err, unhealthy)
				}
			}
			malformed := bytes.Replace(data, []byte(`],`+generation+`,`), []byte(`],`+generation+`.0,`), 1)
			if _, err := retainCustody(malformed, owner); err == nil {
				t.Fatalf("noninteger generation %s accepted", generation)
			}
		}
	})

	t.Run("original budget precision", func(t *testing.T) {
		for _, tc := range []struct {
			name, deadline, cap string
			first, next         [2]int64
			want                time.Duration
			leaf                string
		}{
			{"fraction retained", "1000", "2", [2]int64{1, 990000000}, [2]int64{2, 9999999}, time.Nanosecond, ""},
			{"equal observation", "201", "20", [2]int64{2, 9000000}, [2]int64{2, 9000000}, time.Millisecond, ""},
			{"subcentisecond reversal", "201", "20", [2]int64{2, 9000000}, [2]int64{2, 8999999}, 0,
				"BD-AUTHORITY:prepare:budget:observe:monotonic_order:identity"},
			{"exact expiration", "201", "20", [2]int64{2, 9000000}, [2]int64{2, 10000000}, 0,
				"BD-AUTHORITY:prepare:budget:check:original_lifetime:status"},
			{"original phase clip", "10000", "1000", [2]int64{1, 0}, [2]int64{5, 999999999}, time.Nanosecond, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				calls := 0
				budget, err := newRetainBudget(tc.deadline, tc.cap, func() (int64, int64, error) {
					value := tc.first
					if calls != 0 {
						value = tc.next
					}
					calls++
					return value[0], value[1], nil
				})
				if err != nil {
					t.Fatal(err)
				}
				got, err := budget.remaining(true)
				if tc.leaf == "" {
					if err != nil || got != tc.want {
						t.Fatalf("remaining = %s, %v; want %s", got, err, tc.want)
					}
					again, err := budget.remaining(true)
					if err != nil || again != tc.want {
						t.Fatalf("phase rearmed: %s, %v", again, err)
					}
				} else if err == nil || retainReachedLeaf(err) != tc.leaf {
					t.Fatalf("clock refusal = %v; want %s", err, tc.leaf)
				}
			})
		}
	})

	t.Run("original complete write", func(t *testing.T) {
		for _, fault := range []string{"healthy", "short", "zero", "error"} {
			t.Run(fault, func(t *testing.T) {
				file, err := os.CreateTemp(t.TempDir(), "output")
				if err != nil {
					t.Fatal(err)
				}
				calls := 0
				ops := realRetainOps()
				ops.write = func(f *os.File, data []byte) (int, error) {
					calls++
					if fault == "zero" {
						return 0, nil
					}
					if fault == "short" || fault == "error" {
						n, err := f.Write(data[:1])
						if fault == "error" {
							err = errors.Join(err, syscall.EIO)
						}
						return n, err
					}
					return f.Write(data)
				}
				held := retentionActionFixture(t, ops, retainExpectedPublication{kind: retainExpectedNotApplicable})
				err = held.writeFile(file, []byte("abcd"), held.budget)
				want := int64(4)
				switch fault {
				case "short":
					want = 1
					if !errors.Is(err, io.ErrShortWrite) {
						t.Fatalf("short emission = %v", err)
					}
				case "zero":
					want = 0
					if !errors.Is(err, io.ErrNoProgress) {
						t.Fatalf("nonprogress emission = %v", err)
					}
				case "error":
					want = 1
					if !errors.Is(err, syscall.EIO) {
						t.Fatalf("original write failure = %v", err)
					}
				case "healthy":
					if err != nil {
						t.Fatal(err)
					}
				}
				stat, statErr := file.Stat()
				closeErr := file.Close()
				if statErr != nil || closeErr != nil || stat.Size() != want || calls != 1 {
					t.Fatalf("emission = calls:%d stat:%v/%v close:%v; want %d bytes/one attempt",
						calls, stat, statErr, closeErr, want)
				}
			})
		}
	})

	t.Run("bounded pipe ownership", func(t *testing.T) {
		for _, role := range []struct {
			name, allocation, readClose, writeClose string
			bounded, readDeadline, writeDeadline    bool
		}{
			{"internal_launch", "BD-AUTHORITY:prepare:launch:pipe:original_channel:status",
				"BD-AUTHORITY:prepare:launch:close:original_reader:status", "BD-AUTHORITY:prepare:launch:close:original_writer:status", false, true, true},
			{"child_stdin", "BD-AUTHORITY:prepare:launch:pipe:stdin_channel:status",
				"BD-AUTHORITY:prepare:launch:close:child_reader:status", "BD-AUTHORITY:prepare:launch:close:child_stdin:status", false, false, true},
			{"custody", "BD-AUTHORITY:retention:custody:pipe:original_channel:status",
				"BD-AUTHORITY:retention:custody:close:capture_reader:status", "BD-AUTHORITY:retention:custody:close:parent_writer:status", false, true, false},
			{"runner_diagnostic", "BD-AUTHORITY:prepare:runner:pipe:diagnostic_channel:status",
				"BD-AUTHORITY:prepare:runner:close:diagnostic_reader:status", "BD-AUTHORITY:prepare:runner:close:diagnostic_writer:status", false, true, false},
			{"token_lane", "BD-QCONTROL:diagnostic:token_lane:pipe:owned_channel:status",
				"BD-QCONTROL:diagnostic:token_lane:close:read_end:status", "BD-QCONTROL:diagnostic:token_lane:close:write_end:status", true, true, true},
			{"framer_transport", "BD-QCONTROL:diagnostic:framer_transport:pipe:owned_channel:status",
				"BD-QCONTROL:diagnostic:framer_transport:close:read_end:status", "BD-QCONTROL:diagnostic:framer_transport:close:write_end:status", true, true, true},
			{"gate_release", "BD-DOMAIN:execution:gate_release:pipe:owned_channel:status",
				"BD-DOMAIN:execution:gate_release:close:parent_reader:status", "BD-DOMAIN:execution:gate_release:close:write_end:status", true, false, true},
			{"gate_attached", "BD-DOMAIN:execution:gate_attached:pipe:owned_channel:status",
				"BD-DOMAIN:execution:gate_attached:close:read_end:status", "BD-DOMAIN:execution:gate_attached:close:parent_writer:status", true, true, false},
			{"gate_config", "BD-DOMAIN:execution:gate_config:pipe:owned_channel:status",
				"BD-DOMAIN:execution:gate_config:close:read_end:status", "BD-DOMAIN:execution:gate_config:close:parent_writer:status", true, true, false},
		} {
			faults := []string{"healthy", "allocation", "read_close", "write_close"}
			if role.bounded {
				faults = append(faults, "set", "get", "set_round", "get_round", "zero", "disagree", "set_and_close")
			}
			if role.readDeadline {
				faults = append(faults, "read_deadline")
			}
			if role.writeDeadline {
				faults = append(faults, "write_deadline")
			}
			for _, fault := range faults {
				t.Run(role.name+"/"+fault, func(t *testing.T) {
					ops := realRetainOps()
					var reader, writer *os.File
					reads, writes, sets, gets, readDeadlines, writeDeadlines := 0, 0, 0, 0, 0, 0
					ops.pipe = func() (*os.File, *os.File, error) {
						if fault == "allocation" {
							return nil, nil, syscall.EMFILE
						}
						var err error
						reader, writer, err = os.Pipe()
						return reader, writer, err
					}
					ops.close = func(f *os.File) error {
						err := f.Close()
						switch f {
						case reader:
							reads++
							if fault == "read_close" || fault == "set_and_close" {
								err = errors.Join(err, syscall.EIO)
							}
						case writer:
							writes++
							if fault == "write_close" || fault == "set_and_close" {
								err = errors.Join(err, syscall.ENOSPC)
							}
						default:
							t.Fatal("release of unacquired endpoint")
						}
						return err
					}
					ops.fcntl = func(fd uintptr, command, argument int) (uintptr, error) {
						value, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, uintptr(command), uintptr(argument))
						if errno != 0 {
							return value, errno
						}
						switch command {
						case 1031:
							sets++
							if argument != 4096 {
								t.Fatalf("set capacity = %d, want 4096", argument)
							}
							if fault == "set" || fault == "set_and_close" {
								return value, syscall.EIO
							}
							if fault == "set_round" {
								return 8192, nil
							}
						case 1032:
							gets++
							switch fault {
							case "get":
								return value, syscall.EIO
							case "get_round":
								return 8192, nil
							case "zero":
								return 0, nil
							case "disagree":
								return 2048, nil
							}
						default:
							t.Fatalf("unexpected capacity operation %d", command)
						}
						return value, nil
					}
					ops.readDeadline = func(f *os.File, deadline time.Time) error {
						readDeadlines++
						err := f.SetReadDeadline(deadline)
						if fault == "read_deadline" {
							err = errors.Join(err, syscall.EIO)
						}
						return err
					}
					ops.writeDeadline = func(f *os.File, deadline time.Time) error {
						writeDeadlines++
						err := f.SetWriteDeadline(deadline)
						if fault == "write_deadline" {
							err = errors.Join(err, syscall.EIO)
						}
						return err
					}
					pipe, err := retainNewPipe(role.name, time.Now().Add(time.Minute), ops)
					prefix := "BD-DOMAIN:execution:" + role.name
					if role.name == "token_lane" || role.name == "framer_transport" {
						prefix = "BD-QCONTROL:diagnostic:" + role.name
					}
					want := ""
					switch fault {
					case "allocation":
						want = role.allocation
					case "set", "set_and_close":
						want = prefix + ":fcntl:set_capacity:status"
					case "get":
						want = prefix + ":fcntl:get_capacity:read"
					case "set_round", "get_round", "zero", "disagree":
						want = prefix + ":validate:effective_capacity:bounds"
					case "read_deadline", "write_deadline":
						want = "BD-AUTHORITY:prepare:" + role.name + ":configure:" + fault + ":status"
					}
					if want == "" {
						if err != nil || pipe == nil {
							t.Fatalf("construction = %v, %v", pipe, err)
						}
						err = pipe.close()
						switch fault {
						case "read_close":
							want = role.readClose
						case "write_close":
							want = role.writeClose
						}
						if again := pipe.close(); again != nil {
							t.Fatalf("second release = %v", again)
						}
					}
					if want == "" && err != nil || want != "" && (err == nil || retainReachedLeaf(err) != want) {
						t.Fatalf("result = %v; want %q", err, want)
					}
					if fault == "allocation" {
						if reads != 0 || writes != 0 {
							t.Fatal("phantom release after failed allocation")
						}
					} else if reads != 1 || writes != 1 {
						t.Fatalf("releases = %d/%d, want 1/1", reads, writes)
					}
					if fault == "healthy" {
						if role.bounded && (sets != 1 || gets != 1) || !role.bounded && (sets != 0 || gets != 0) ||
							(readDeadlines == 1) != role.readDeadline || (writeDeadlines == 1) != role.writeDeadline ||
							readDeadlines > 1 || writeDeadlines > 1 {
							t.Fatalf("configuration = set:%d get:%d read:%d write:%d", sets, gets, readDeadlines, writeDeadlines)
						}
					}
					if fault == "set_and_close" && (!errors.Is(err, syscall.EIO) || !errors.Is(err, syscall.ENOSPC) ||
						!strings.Contains(err.Error(), role.readClose) || !strings.Contains(err.Error(), role.writeClose)) {
						t.Fatalf("primary/cleanup lost: %v", err)
					}
				})
			}
		}
	})

	t.Run("required root release", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
		ops := realRetainOps()
		closes := 0
		ops.close = func(f *os.File) error {
			closes++
			return errors.Join(f.Close(), syscall.EIO)
		}
		s, err := retentionActionFixture(t, ops, retentionExpectedFixture(t, retentionIdentityFixture(strings.Repeat("1", 32)))).openRetainStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		err = s.close()
		if retainReachedLeaf(err) != "BD-RETAIN-WRITE:retention:diagnostics:close:store_root:status" ||
			!errors.Is(err, syscall.EIO) || closes != 1 {
			t.Fatalf("root release = %v, attempts=%d", err, closes)
		}
		if err := s.close(); err != nil || closes != 1 {
			t.Fatalf("consumed root released again: %v, attempts=%d", err, closes)
		}
	})

	t.Run("required artifact releases", func(t *testing.T) {
		for _, resource := range []string{"identity", "events", "terminal"} {
			for _, role := range []string{"metadata_probe", "read_input", "written_artifact"} {
				t.Run(resource+"/"+role, func(t *testing.T) {
					dir := filepath.Join(t.TempDir(), "diag")
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Fatal(err)
					}
					name := resource + ".json"
					if resource == "events" {
						name = "events.jsonl"
					}
					ops := realRetainOps()
					attempt := strings.Repeat("a", 32)
					if role != "written_artifact" {
						if status, _ := retentionRun(t, nil, retentionExpectedFixture(t, retentionIdentityFixture(attempt)), retentionIdentityArgs(dir, attempt)...); status != 0 {
							t.Fatalf("healthy init = %d", status)
						}
					}
					closes, target := 0, 1
					if role == "read_input" {
						target = 2
					}
					faultName := name
					if resource == "terminal" && role == "written_artifact" {
						faultName = "terminal.json.part"
					}
					ops.close = func(f *os.File) error {
						err := f.Close()
						if f.Name() == faultName {
							closes++
							if closes == target {
								return errors.Join(err, syscall.EIO)
							}
						}
						return err
					}
					var err error
					var before []byte
					if role == "written_artifact" {
						id := retainIdentity{Schema: 1, Run: "bench-20261031T120000Z", Attempt: attempt,
							Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64),
							Protocol: strings.Repeat("c", 64), Fixture: strings.Repeat("d", 64), Build: strings.Repeat("e", 64)}
						err = retentionActionFixture(t, ops, retentionExpectedFixture(t, id)).initRetention(dir, id)
					} else {
						before, err = os.ReadFile(filepath.Join(dir, name))
						if err != nil {
							t.Fatal(err)
						}
						s, openErr := retentionActionFixture(t, ops, retentionExpectedFixture(t, retentionIdentityFixture(attempt))).openRetainStore(dir)
						if openErr != nil {
							t.Fatal(openErr)
						}
						if role == "metadata_probe" {
							_, err = s.statFile(name)
						} else {
							_, err = s.read(name, retainMaxEventsBytes)
						}
						err = errors.Join(err, s.close())
					}
					want := "BD-RETAIN-WRITE:retention:" + resource + ":close:" + role + ":status"
					if retainReachedLeaf(err) != want || !errors.Is(err, syscall.EIO) || closes != target {
						t.Fatalf("release = %q, %v, attempts=%d; want %s once", retainReachedLeaf(err), err, closes, want)
					}
					reopened, openErr := retentionActionFixture(t, realRetainOps(), retentionExpectedFixture(t, retentionIdentityFixture(attempt))).openRetainStore(dir)
					if openErr != nil {
						t.Fatal(openErr)
					}
					if err := reopened.close(); err != nil {
						t.Fatal(err)
					}
					if role != "written_artifact" {
						after, readErr := os.ReadFile(filepath.Join(dir, name))
						if readErr != nil || !bytes.Equal(before, after) {
							t.Fatalf("release failure changed original artifact: %v", readErr)
						}
					}
				})
			}
		}
	})

	t.Run("construction releases", func(t *testing.T) {
		for i, resource := range []string{"manifest", "p", "h", "q", "r", "w1", "w2", "w3", "w4", "w5", "w6", "w7", "runner"} {
			t.Run(resource, func(t *testing.T) {
				path := t.TempDir()
				directory := i > 0 && i < 12
				if !directory {
					path = filepath.Join(path, "input")
					if err := os.WriteFile(path, []byte("original bytes"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				f, err := retainOpenDeclared(path, directory, resource, realRetainOps())
				if err != nil {
					t.Fatal(err)
				}
				got, statErr := f.Stat()
				want, wantErr := os.Stat(path)
				if statErr != nil || wantErr != nil || !os.SameFile(got, want) {
					t.Fatalf("original object changed: %v, %v", statErr, wantErr)
				}
				if err := f.Close(); err != nil {
					t.Fatal(err)
				}
				alias := filepath.Join(t.TempDir(), "alias")
				if err := os.Symlink(path, alias); err != nil {
					t.Fatal(err)
				}
				if linked, err := retainOpenDeclared(alias, directory, resource, realRetainOps()); err == nil || linked != nil {
					t.Fatalf("final symlink admitted: %v, %v", linked, err)
				}
				ancestor := filepath.Join(t.TempDir(), "ancestor")
				if err := os.Symlink(filepath.Dir(path), ancestor); err != nil {
					t.Fatal(err)
				}
				if linked, err := retainOpenDeclared(filepath.Join(ancestor, filepath.Base(path)), directory, resource, realRetainOps()); err == nil || linked != nil {
					t.Fatalf("ancestor symlink admitted: %v, %v", linked, err)
				}
				ops := realRetainOps()
				releases := 0
				ops.closeRoot = func(root *os.Root) error {
					releases++
					return errors.Join(root.Close(), syscall.EIO)
				}
				f, err = retainOpenDeclared(path, directory, resource, ops)
				wantID := "BD-AUTHORITY:prepare:" + resource + ":close:construction_handles:status"
				if retainReachedLeaf(err) != wantID || !errors.Is(err, syscall.EIO) || releases != 1 || f == nil {
					t.Fatalf("construction = %v, releases=%d, final=%v; want %s", err, releases, f, wantID)
				}
				h := retainHeldInput{}
				h.files[i] = f
				heldReleases := 0
				h.ops.close = func(f *os.File) error {
					heldReleases++
					return errors.Join(f.Close(), syscall.ENOSPC)
				}
				budget, err := newRetainBudget("1000", "500", func() (int64, int64, error) { return 0, 0, nil })
				if err != nil {
					t.Fatal(err)
				}
				cleanup := h.close(budget)
				if retainReachedLeaf(cleanup) != "BD-AUTHORITY:prepare:"+resource+":close:held_object:status" ||
					!errors.Is(cleanup, syscall.ENOSPC) || heldReleases != 1 {
					t.Fatalf("held cleanup = %v, releases=%d", cleanup, heldReleases)
				}
				if err := h.close(budget); err != nil || heldReleases != 1 {
					t.Fatalf("held object released twice: %v, %d", err, heldReleases)
				}
			})
		}
	})

	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("f", 32)
	expectedPublication := retentionExpectedFixture(t, retentionIdentityFixture(attempt))
	if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init status = %d", status)
	}
	fi, err := os.Stat(dir)
	if err != nil || fi.Mode().Perm() != 0700 {
		t.Fatalf("diagnostic directory mode = %v, %v", fi.Mode(), err)
	}
	for _, name := range []string{"identity.json", "events.jsonl", "terminal.json"} {
		fi, err := os.Lstat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		st := fi.Sys().(*syscall.Stat_t)
		if !fi.Mode().IsRegular() || fi.Mode().Perm() != 0600 || st.Nlink != 1 {
			t.Fatalf("%s = %v nlink %d", name, fi.Mode(), st.Nlink)
		}
	}
	events := []string{"event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"}
	if status, _ := retentionRun(t, nil, expectedPublication, events...); status != 0 {
		t.Fatalf("event status = %d", status)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	line := bytes.TrimSuffix(body, []byte("\n"))
	ev, _, err := decodeEvent(line, retentionIdentityFixture(attempt), expectedPublication)
	if err != nil {
		t.Fatalf("event does not decode: %v", err)
	}
	if ev.BoundaryID != workDF || ev.Seq != 1 || ev.Resource != "work" || ev.Reason != "df_read_failed" {
		t.Fatalf("event = %+v", ev)
	}

	// An unknown lexical reason is kept only when it cannot be secret material.
	secretEnv := []string{"BOXSET_TEST_SECRET=supersecret"}
	status, _ := retentionRun(t, secretEnv, expectedPublication, "-bench-retain", "event", "-dir", dir,
		"-boundary", configDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "supersecret")
	if status != 0 {
		t.Fatalf("secret event status = %d", status)
	}
	status, _ = retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", dir,
		"-boundary", configDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "Bad Reason")
	if status != 0 {
		t.Fatalf("malformed event status = %d", status)
	}
	body, err = os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	parts := bytes.Split(bytes.TrimSuffix(body, []byte("\n")), []byte("\n"))
	if len(parts) != 3 {
		t.Fatalf("events = %d", len(parts))
	}
	second, _, _ := decodeEvent(parts[1], retentionIdentityFixture(attempt), expectedPublication)
	third, _, _ := decodeEvent(parts[2], retentionIdentityFixture(attempt), expectedPublication)
	if second.Reason != "redacted" || third.Reason != "malformed" {
		t.Fatalf("reasons = %q/%q, want redacted/malformed", second.Reason, third.Reason)
	}

	// The terminal keeps the original cause, cleanup is separate, and a later
	// failed replacement preserves the synced bytes.
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", dir,
		"-state", "failed", "-generation", "1", "-primary", "1",
		"-cleanup", "2", "-last-stage", "before", "-last-operation", "3",
		"-child-exit", "1", "-artifact-state", "durable", "-work-state", "private_retained",
		"-published=false", "-event-count", "3"); status != 0 {
		t.Fatalf("terminal status = %d", status)
	}
	before := readTerminalBytes(t, dir)
	term, err := decodeTerminal(before, retentionIdentityFixture(attempt), expectedPublication)
	if err != nil {
		t.Fatalf("terminal does not decode: %v", err)
	}
	if term.State != "failed" || term.WorkState != "private_retained" || len(term.Cleanup) != 1 ||
		term.ChildExit.Unavailable || term.ChildExit.Value != 1 {
		t.Fatalf("terminal = %+v", term)
	}
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", dir,
		"-state", "complete", "-generation", "2", "-primary", "none",
		"-last-stage", "before", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "private_retained", "-published=false", "-event-count", "3"); status == 0 {
		t.Fatal("inconsistent complete terminal was accepted")
	}
	after := readTerminalBytes(t, dir)
	if !bytes.Equal(before, after) {
		t.Fatal("failed replacement changed the previous terminal")
	}
	// A failed artifact is terminal: it keeps its primary and cannot become
	// complete, and the synced bytes are unchanged.
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", dir,
		"-state", "complete", "-generation", "2", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "private_retained", "-published=true", "-event-count", "3"); status == 0 {
		t.Fatal("a failed artifact became complete")
	}
	after = readTerminalBytes(t, dir)
	if !bytes.Equal(before, after) {
		t.Fatal("failed replacement changed the previous terminal")
	}
	// A complete relation is accepted from in_flight and the generation advances.
	completeDir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(completeDir, 0700); err != nil {
		t.Fatal(err)
	}
	if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(completeDir, attempt)...); status != 0 {
		t.Fatalf("complete init = %d", status)
	}
	completeBefore := readTerminalBytes(t, completeDir)
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", completeDir,
		"-state", "complete", "-generation", "1", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "private_retained", "-published=true", "-event-count", "0"); status != 0 {
		t.Fatalf("complete terminal status = %d", status)
	}
	// The final successor keeps its predecessor in part byte-identical to the
	// terminal it replaced, and a second finalize refuses without touching
	// either surviving body.
	const completeRelation = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	finalPart, err := os.ReadFile(filepath.Join(completeDir, "terminal.json.part"))
	if err != nil {
		t.Fatalf("final predecessor part: %v", err)
	}
	if !bytes.Equal(finalPart, completeBefore) {
		t.Fatal("final successor part is not the exact predecessor")
	}
	finalPredecessor, err := decodeTerminal(finalPart, retentionIdentityFixture(attempt), expectedPublication)
	if err != nil || finalPredecessor.Generation != 0 || finalPredecessor.State != "in_flight" ||
		finalPredecessor.Attempt != attempt || string(finalPredecessor.Primary) != `"none"` ||
		len(finalPredecessor.Cleanup) != 0 || !finalPredecessor.ChildExit.Unavailable {
		t.Fatalf("final predecessor = %+v, %v", finalPredecessor, err)
	}
	completeAfter := readTerminalBytes(t, completeDir)
	refuseErr := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(completeDir, retainTerminal{Schema: retainSchema, Attempt: attempt,
		Generation: 2, State: "failed", Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{},
		LastStage: "publish", ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
		WorkState: "private_retained", EventCount: 0})
	if refuseErr == nil || retainReachedLeaf(refuseErr) != completeRelation {
		t.Fatalf("second finalize reached %q (%v), want %q", retainReachedLeaf(refuseErr), refuseErr, completeRelation)
	}
	if !bytes.Equal(completeAfter, readTerminalBytes(t, completeDir)) {
		t.Fatal("second finalize mutated the final terminal")
	}
	if again, err := os.ReadFile(filepath.Join(completeDir, "terminal.json.part")); err != nil || !bytes.Equal(again, finalPart) {
		t.Fatal("second finalize mutated the final predecessor")
	}
	// The failed and interrupted final states keep the same exact predecessor
	// part and refuse a second finalize without touching either surviving body.
	for _, state := range []string{"failed", "interrupted"} {
		siblingDir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(siblingDir, 0700); err != nil {
			t.Fatal(err)
		}
		if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(siblingDir, attempt)...); status != 0 {
			t.Fatalf("%s init = %d", state, status)
		}
		siblingBefore := readTerminalBytes(t, siblingDir)
		if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", siblingDir,
			"-state", state, "-generation", "1", "-primary", "none",
			"-last-stage", "publish", "-artifact-state", "durable",
			"-work-state", "private_retained", "-published=false", "-event-count", "0"); status != 0 {
			t.Fatalf("%s terminal status = %d", state, status)
		}
		siblingPart, err := os.ReadFile(filepath.Join(siblingDir, "terminal.json.part"))
		if err != nil {
			t.Fatalf("%s predecessor part: %v", state, err)
		}
		if !bytes.Equal(siblingPart, siblingBefore) {
			t.Fatalf("%s successor part is not the exact predecessor", state)
		}
		siblingPredecessor, err := decodeTerminal(siblingPart, retentionIdentityFixture(attempt), expectedPublication)
		if err != nil || siblingPredecessor.Generation != 0 || siblingPredecessor.State != "in_flight" ||
			siblingPredecessor.Attempt != attempt || string(siblingPredecessor.Primary) != `"none"` ||
			len(siblingPredecessor.Cleanup) != 0 || !siblingPredecessor.ChildExit.Unavailable {
			t.Fatalf("%s predecessor = %+v, %v", state, siblingPredecessor, err)
		}
		siblingAfter := readTerminalBytes(t, siblingDir)
		siblingErr := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(siblingDir, retainTerminal{Schema: retainSchema, Attempt: attempt,
			Generation: 2, State: "failed", Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{},
			LastStage: "publish", ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
			WorkState: "private_retained", EventCount: 0})
		if siblingErr == nil || retainReachedLeaf(siblingErr) != completeRelation {
			t.Fatalf("%s second finalize reached %q (%v), want %q", state, retainReachedLeaf(siblingErr), siblingErr, completeRelation)
		}
		if !bytes.Equal(siblingAfter, readTerminalBytes(t, siblingDir)) {
			t.Fatalf("%s second finalize mutated the final terminal", state)
		}
		if again, err := os.ReadFile(filepath.Join(siblingDir, "terminal.json.part")); err != nil || !bytes.Equal(again, siblingPart) {
			t.Fatalf("%s second finalize mutated the final predecessor", state)
		}
	}

	// Strict artifact decoding refuses an undeclared tuple, duplicate key, null,
	// trailing data and an unknown schema.
	goodIdentity, _ := os.ReadFile(filepath.Join(dir, "identity.json"))
	if _, err := decodeIdentity(goodIdentity); err != nil {
		t.Fatalf("identity does not decode: %v", err)
	}
	for name, mutate := range map[string]func([]byte) []byte{
		"duplicate": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
		},
		"null": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"run":"bench-20261031T120000Z"`), []byte(`"run":null`), 1)
		},
		"trailing": func(b []byte) []byte { return append(append([]byte{}, b...), []byte("{}")...) },
		"schema": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":2`), 1)
		},
	} {
		if _, err := decodeIdentity(mutate(goodIdentity)); err == nil {
			t.Fatalf("%s identity decoded", name)
		}
	}
	badTuple := bytes.Replace(line, []byte(workDF), []byte("BD-STORAGE:before:volume:df:backing:read"), 1)
	if _, _, err := decodeEvent(badTuple, retentionIdentityFixture(attempt), expectedPublication); err == nil {
		t.Fatal("undeclared tuple decoded")
	}

	// The nonblocking lock is the sole writer: a held descriptor refuses a second
	// writer.
	held, err := retentionActionFixture(t, realRetainOps(), expectedPublication).openRetainStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status == 0 {
		t.Fatal("a second writer acquired a busy lock")
	}
	_ = held.close() // best-effort store release

	// Bounded counts: the 257th event is refused and the committed prefix stays.
	capDir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(capDir, 0700); err != nil {
		t.Fatal(err)
	}
	if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(capDir, attempt)...); status != 0 {
		t.Fatalf("cap init = %d", status)
	}
	for i := range retainMaxEvents {
		if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", capDir,
			"-boundary", workDF, "-family", "observation", "-outcome", "failed",
			"-original-exit", "1", "-reason", "df_read_failed"); status != 0 {
			t.Fatalf("event %d = %d", i+1, status)
		}
	}
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", capDir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status == 0 {
		t.Fatal("the 257th event was accepted")
	}
	capBody, err := os.ReadFile(filepath.Join(capDir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if got := bytes.Count(capBody, []byte("\n")); got != retainMaxEvents {
		t.Fatalf("committed events = %d, want %d", got, retainMaxEvents)
	}

	// The CLI refuses an undeclared boundary and a missing action.
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "check", "-boundary", "BD-STORAGE:before:volume:df:backing:read"); status != 2 {
		t.Fatalf("undeclared check status = %d", status)
	}
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain"); status != 2 {
		t.Fatalf("missing action status = %d", status)
	}
	if status, out := retentionRun(t, nil, expectedPublication, "-bench-retain", "leaves"); status != 0 {
		t.Fatal("leaves failed")
	} else {
		// Printed partition: the closure table keeps its 618/95/713 print;
		// the separately registered Library and Wanted leaves print beside it.
		// The separately registered Anime baseline3 leaves print beside it.
		var host, child, library, wanted, anime int
		for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
			switch {
			case strings.HasPrefix(line, "BD-"):
				host++
			case strings.HasPrefix(line, "BC-LR:"):
				library++
			case strings.HasPrefix(line, "BC-WANTED:"):
				wanted++
			case strings.HasPrefix(line, "BC-ANIME:"):
				anime++
			case strings.HasPrefix(line, "BC-"):
				child++
			}
		}
		if host != retainHostLeaves || child != retainChildLeaves || library != retainLibraryLeaves || wanted != retainWantedLeaves || anime != retainAnimeLeaves {
			t.Fatalf("printed partition host/child/library/wanted/anime = %d/%d/%d/%d/%d, want %d/%d/%d/%d/%d",
				host, child, library, wanted, anime, retainHostLeaves, retainChildLeaves, retainLibraryLeaves, retainWantedLeaves, retainAnimeLeaves)
		}
	}
}

// TestBenchRetentionTornPrefix: a torn final event line is not a committed
// event. The reader keeps the synced prefix, refuses to append after it, and
// the terminal records the prefix count as an incomplete artifact.
func TestBenchRetentionTornPrefix(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	expectedPublication := retentionExpectedFixture(t, retentionIdentityFixture(attempt))
	if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init = %d", status)
	}
	workDF := "BD-STORAGE:before:work:df:backing:read"
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status != 0 {
		t.Fatalf("event = %d", status)
	}
	f, err := os.OpenFile(filepath.Join(dir, "events.jsonl"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"schema":1,"attempt":"` + attempt + `"`); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	// A new event is never appended after the torn suffix.
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status == 0 {
		t.Fatal("an event was appended after a torn suffix")
	}
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", dir,
		"-state", "failed", "-generation", "1", "-primary", "1",
		"-last-stage", "before", "-child-exit", "1", "-artifact-state", "durable",
		"-work-state", "private_retained", "-published=false", "-event-count", "1"); status != 0 {
		t.Fatalf("torn terminal status = %d", status)
	}
	term, err := decodeTerminal(readTerminalBytes(t, dir), retentionIdentityFixture(attempt), expectedPublication)
	if err != nil {
		t.Fatalf("torn terminal does not decode: %v", err)
	}
	if term.ArtifactState != "incomplete" || term.EventCount != 1 {
		t.Fatalf("torn artifact = %s events=%d, want incomplete/1", term.ArtifactState, term.EventCount)
	}
	// A torn artifact never becomes a complete green journal.
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "terminal", "-dir", dir,
		"-state", "complete", "-generation", "2", "-primary", "none",
		"-last-stage", "publish", "-child-exit", "0", "-artifact-state", "durable",
		"-work-state", "private_retained", "-published=true", "-event-count", "1"); status == 0 {
		t.Fatal("a torn artifact became complete")
	}
}

// TestBenchRetentionSplicedTerminal refuses a primary or cleanup event that was
// written by another attempt, so one artifact cannot borrow another's cause.
func TestBenchRetentionSplicedTerminal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	expectedPublication := retentionExpectedFixture(t, retentionIdentityFixture(attempt))
	if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init = %d", status)
	}
	workDF := "BD-STORAGE:before:work:df:backing:read"
	if status, _ := retentionRun(t, nil, expectedPublication, "-bench-retain", "event", "-dir", dir,
		"-boundary", workDF, "-family", "observation", "-outcome", "failed",
		"-original-exit", "1", "-reason", "df_read_failed"); status != 0 {
		t.Fatalf("event = %d", status)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ev, _, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")), retentionIdentityFixture(attempt), expectedPublication)
	if err != nil {
		t.Fatal(err)
	}
	eventJSON, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	other := strings.Repeat("b", 32)
	foreign := bytes.Replace(eventJSON, []byte(attempt), []byte(other), 1)
	base := retainTerminal{Schema: retainSchema, Attempt: attempt, Generation: 1, State: "failed",
		LastStage: "before", ChildExit: exitValue{Value: 1}, ArtifactState: "durable",
		WorkState: "private_retained", EventCount: 1}
	for name, primary := range map[string]json.RawMessage{
		"primary": eventJSON,
		"cleanup": json.RawMessage(eventJSON),
	} {
		term := base
		if name == "primary" {
			term.Primary = json.RawMessage(foreign)
		} else {
			term.Primary = json.RawMessage(`"none"`)
			term.Cleanup = []json.RawMessage{json.RawMessage(foreign)}
		}
		data, err := json.Marshal(term)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decodeTerminal(data, retentionIdentityFixture(attempt), expectedPublication); err == nil {
			t.Fatalf("%s accepted an event from another attempt", name)
		}
		_ = primary
	}
}

// TestBenchRetentionDiagnosticRun drives the diagnostic mode through run(), the
// entry point that receives the injected stdin.
func TestBenchRetentionDiagnosticRun(t *testing.T) {
	const fixtureEnv = "BOXSET_RETENTION_RESULT_FIXTURE"
	if os.Getenv(fixtureEnv) != "1" {
		t.Run("original provider observations", func(t *testing.T) {
			cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestBenchRetentionDiagnosticRun$")
			cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir(), fixtureEnv + "=1"}
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("original managed fixtures: %v\n%s", err, output)
			}
			t.Logf("%s", output)
		})
	} else {
		if err := child.PrepareManagedOwner(); err != nil {
			t.Fatal(err)
		}
		t.Run("original managed result observations", func(t *testing.T) {
			for _, tc := range []struct {
				name, script, attempt, boundary string
				id                              child.AttemptID
				exit                            int64
				timedOut                        bool
			}{
				{"zero", "exit 0", "01000000000000000000000000000000", "none", child.AttemptID{1}, 0, false},
				{"nonzero", "exit 7", "02000000000000000000000000000000", "none", child.AttemptID{2}, 7, false},
				{"timeout", "exec sleep 30", "03000000000000000000000000000000", "BC-ART-SRC:execution:child:poll:context:status", child.AttemptID{3}, -1, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					spec := child.Spec{Path: "/bin/sh", Args: []string{"-c", tc.script}, Dir: t.TempDir(),
						AttemptID: tc.id, Timeout: 10 * time.Second}
					if tc.timedOut {
						spec.Timeout = 2 * time.Second
					}
					result, runErr := child.Run(t.Context(), spec)
					if runErr != nil {
						t.Fatalf("original run error changed: %v", runErr)
					}
					if result.Completion.AttemptID != tc.id || result.Completion.State != child.TreeQuiescent {
						t.Fatalf("original completion = %+v", result.Completion)
					}
					exit, exitKnown, timedOut, timeoutKnown := result.DiagnosticResult()
					if exit != int(tc.exit) || !exitKnown || timedOut != tc.timedOut || !timeoutKnown ||
						result.DiagnosticBoundary() != tc.boundary {
						t.Fatalf("original observations = %d/%v/%v/%v/%s", exit, exitKnown,
							timedOut, timeoutKnown, result.DiagnosticBoundary())
					}
					view, err := retainManagedResult(spec.AttemptID, result.Completion.AttemptID,
						string(result.Completion.State), result, runErr)
					if err != nil {
						t.Fatal(err)
					}
					want := fmt.Sprintf(`{"schema":1,"representation":"inline","attempt_id":%q,"exit":%d,"exit_known":true,"timed_out":%t,"timeout_known":true,"completion":"tree_quiescent"}`,
						tc.attempt, tc.exit, tc.timedOut)
					if got := string(encodeJSON(view)); got != want {
						t.Fatalf("actual result view = %s; want %s", got, want)
					}
					decoded, err := decodeRetainSourceResult([]byte(want))
					if err != nil || *decoded != *view {
						t.Fatalf("canonical result readback = %+v, %v", decoded, err)
					}
					foreign := spec.AttemptID
					foreign[15] = 1
					if _, err := retainManagedResult(foreign, result.Completion.AttemptID,
						string(result.Completion.State), result, runErr); err == nil {
						t.Fatal("foreign original invocation accepted")
					}
					copied := result
					repeated, err := retainManagedResult(spec.AttemptID, copied.Completion.AttemptID,
						string(copied.Completion.State), copied, nil)
					if err != nil || *repeated != *view {
						t.Fatalf("value copy changed observations: %+v, %v", repeated, err)
					}
				})
			}
		})
		t.Run("original failed target result", func(t *testing.T) {
			spec := child.Spec{Path: filepath.Join(t.TempDir(), "absent"), Timeout: 10 * time.Second,
				AttemptID: child.AttemptID{4}}
			result, runErr := child.Run(t.Context(), spec)
			const origin = "BC-ART-SRC:execution:child:tree:target_start:status"
			if runErr == nil || result.Completion.AttemptID != spec.AttemptID ||
				result.Completion.State != child.CompletionUnknown {
				t.Fatalf("original refusal = %+v, %v", result, runErr)
			}
			var paired retainResultObservation
			if !errors.As(runErr, &paired) {
				t.Fatal("original private error omitted canonical observations")
			}
			for _, original := range []retainResultObservation{result, paired} {
				exit, known, timedOut, timeoutKnown := original.DiagnosticResult()
				if exit != -1 || known || timedOut || timeoutKnown || original.DiagnosticBoundary() != origin {
					t.Fatalf("original refused snapshot = %d/%v/%v/%v/%s", exit, known, timedOut,
						timeoutKnown, original.DiagnosticBoundary())
				}
			}
			view, err := retainManagedResult(spec.AttemptID, result.Completion.AttemptID,
				string(result.Completion.State), result, runErr)
			if err != nil || view.Exit != -1 || view.ExitKnown || view.TimedOut || view.TimeoutKnown ||
				view.Completion != "unknown" {
				t.Fatalf("retained original refusal = %+v, %v", view, err)
			}
		})
		t.Run("manual scalars create no knowledge", func(t *testing.T) {
			result := child.Result{Exit: 255, TimedOut: true}
			exit, known, timedOut, timeoutKnown := result.DiagnosticResult()
			if exit != 255 || known || !timedOut || timeoutKnown || result.DiagnosticBoundary() != "none" {
				t.Fatalf("manual raw value = %d/%v/%v/%v/%s", exit, known, timedOut, timeoutKnown,
					result.DiagnosticBoundary())
			}
			if _, err := retainManagedResult(child.AttemptID{5}, result.Completion.AttemptID,
				string(result.Completion.State), result, nil); err == nil {
				t.Fatal("unstarted completion became an invocation")
			}
		})

		return
	}
	dir := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("a", 32)
	expectedPublication := retentionExpectedFixture(t, retentionIdentityFixture(attempt))
	if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, attempt)...); status != 0 {
		t.Fatalf("init = %d", status)
	}
	d := retainDiagnostic{Schema: retainSchema, Attempt: attempt, Run: "bench-20261031T120000Z",
		Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64),
		Protocol: strings.Repeat("c", 64), Fixture: strings.Repeat("d", 64),
		Build: strings.Repeat("e", 64), State: "failed", Stage: "before",
		Operation: 1, Completed: 1, ChildExit: exitValue{Value: 1},
		Failure: json.RawMessage(`{"boundary_id":"BC-START:execution:worker:launch:production_binary:status","stage":"execution","resource":"worker","emitter":"launch","predicate":"production_binary","check":"status","reason":"observation_failed"}`)}
	source := retainSourceRecord{Failure: retentionFailureFixture(t, d.Failure), Family: "child",
		Outcome: "failed", Status: "worker_start_failed", Observation: 1, Operation: 1, Completed: 1,
		OriginalExit: exitValue{Value: 1}, ProducerExit: exitValue{Unavailable: true}, SinkExit: exitValue{Unavailable: true}}
	d.OriginalSources = []json.RawMessage{encodeJSON(retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source)})}
	d.SourcePrimary = 1
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	status := run([]string{"-bench-retain", "diagnostic", "-dir", dir, "-child-exit", "1"},
		retentionFixtureEnvironment(expectedPublication, nil), bytes.NewReader(data), &out)
	if status != 0 {
		t.Fatalf("diagnostic status = %d", status)
	}
	const want = "BC-START:execution:worker:launch:production_binary:status"
	if got := strings.TrimSpace(out.String()); got != want {
		t.Fatalf("diagnostic leaf = %q", got)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ev, _, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")), retentionIdentityFixture(attempt), expectedPublication)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Family != "child" || ev.OriginalExit != (exitValue{Value: 1}) || ev.BoundaryID != want ||
		ev.Stage != "execution" || ev.Resource != "worker" || ev.Emitter != "launch" ||
		ev.Predicate != "production_binary" || ev.Check != "status" || ev.Reason != "observation_failed" ||
		ev.Operation != 1 || ev.Completed != 1 || !ev.ProducerExit.Unavailable || !ev.SinkExit.Unavailable {
		t.Fatalf("diagnostic event = %+v", ev)
	}
	// A child-controlled envelope can never name a host seam.
	hostile := d
	hostile.Failure = json.RawMessage(`{"boundary_id":"BD-STORAGE:before:work:df:backing:read","stage":"before","resource":"work","emitter":"df","predicate":"backing","check":"read","reason":"df_read_failed"}`)
	hostileData, err := json.Marshal(hostile)
	if err != nil {
		t.Fatal(err)
	}
	if status := run([]string{"-bench-retain", "diagnostic", "-dir", dir, "-child-exit", "1"},
		retentionFixtureEnvironment(expectedPublication, nil), bytes.NewReader(hostileData), &out); status == 0 {
		t.Fatal("a host-family child leaf was accepted")
	}
	// A malformed envelope is refused, not guessed.
	if status := run([]string{"-bench-retain", "diagnostic", "-dir", dir, "-child-exit", "1"},
		retentionFixtureEnvironment(expectedPublication, nil), bytes.NewReader([]byte("{}")), &out); status == 0 {
		t.Fatal("a malformed diagnostic was accepted")
	}
	// A legal child token equal to a selected secret never reaches the journal.
	secret := "supersecret"
	secretInput := d
	secretInput.Failure = json.RawMessage(strings.Replace(string(d.Failure),
		`"reason":"observation_failed"`, `"reason":"`+secret+`"`, 1))
	secretSource := source
	secretSource.Failure = retentionFailureFixture(t, secretInput.Failure)
	secretInput.OriginalSources = []json.RawMessage{
		d.OriginalSources[0], encodeJSON(retainSourceOccurrence{SourceOrder: 2, Source: encodeJSON(secretSource)})}
	secretInput.Failure = d.Failure
	secretData, err := json.Marshal(secretInput)
	if err != nil {
		t.Fatal(err)
	}
	var secOut, secErr bytes.Buffer
	if status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "1"},
		retentionFixtureEnvironment(expectedPublication, []string{"BOXSET_TEST_SECRET=" + secret}),
		bytes.NewReader(secretData), &secOut, &secErr); status != 0 ||
		secOut.String() != want+"\n" || secErr.Len() != 0 {
		t.Fatalf("selected-secret envelope = %d %q %q", status, secOut.String(), secErr.String())
	}
	secretJournal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	secretLines := bytes.Split(bytes.TrimSuffix(secretJournal, []byte("\n")), []byte("\n"))
	secretEvent, _, err := decodeEvent(secretLines[len(secretLines)-1], retentionIdentityFixture(attempt), expectedPublication)
	if err != nil || secretEvent.Reason != "redacted" || secretEvent.BoundaryID != want {
		t.Fatalf("selected-secret event = %+v, %v", secretEvent, err)
	}
	if bytes.Contains(secretJournal, []byte(secret)) {
		t.Fatal("a selected secret was retained")
	}
}

// TestBenchRetentionDiagnosticStrict proves the canonical decoder accepts only
// a complete seven-key child failure and refuses every malformed or
// component-disagreeing envelope without mutating the retained artifact.
func TestBenchRetentionDiagnosticStrict(t *testing.T) {
	expectedPublication := retentionExpectedFixture(t, retentionIdentityFixture(strings.Repeat("a", 32)))
	t.Run("source occurrence closed shape", func(t *testing.T) {
		identity := retentionIdentityFixture(strings.Repeat("a", 32))
		const failure = `{"boundary_id":"BC-RESOURCES:execution:parent_proc:io_start:io_file:read","stage":"execution","resource":"parent_proc","emitter":"io_start","predicate":"io_file","check":"read","reason":"read_failed"}`
		const source = `{"failure":` + failure + `,"family":"observation","outcome":"unavailable","status":"not_observed","observation":9,"operation":7,"completed":3,"original_exit":"unavailable","producer_exit":2,"sink_exit":"unavailable"}`
		const data = `{"source_order":1,"source":` + source + `}`
		occurrence, decoded, err := decodeRetainSourceOccurrence([]byte(data), identity, expectedPublication)
		if err != nil || occurrence.SourceOrder != 1 || !decoded.OriginalExit.Unavailable ||
			decoded.ProducerExit.Unavailable || decoded.ProducerExit.Value != 2 || !decoded.SinkExit.Unavailable ||
			decoded.Family != "observation" || decoded.Outcome != "unavailable" || decoded.Status != "not_observed" ||
			decoded.Observation != 9 || decoded.Operation != 7 || decoded.Completed != 3 {
			t.Fatalf("original source fields = %+v/%+v, %v", occurrence, decoded, err)
		}
		for _, bad := range []string{
			strings.Replace(data, `"source_order":1`, `"source_order":0`, 1),
			strings.Replace(data, `"source_order":1`, `"source_order":257`, 1),
			strings.Replace(data, `"source_order":1`, `"source_order":1.0`, 1),
			strings.Replace(data, `"source":`+source, `"source":null`, 1),
			strings.Replace(data, `"status":"not_observed"`, `"status":null`, 1),
			strings.Replace(data, `"observation":9`, `"observation":9,"observation":9`, 1),
			strings.Replace(data, `"original_exit":"unavailable"`, `"original_exit":-1`, 1),
			strings.Replace(data, `"sink_exit":"unavailable"`, `"sink_exit":null`, 1),
			strings.Replace(data, `"family":"observation"`, `"family":"invented"`, 1),
			strings.Replace(data, `"outcome":"unavailable"`, `"outcome":"success"`, 1),
			data + "\n",
		} {
			if _, _, err := decodeRetainSourceOccurrence([]byte(bad), identity, expectedPublication); err == nil {
				t.Fatalf("malformed source occurrence accepted: %s", bad)
			}
		}
		opposed := strings.Replace(data, `"resource":"parent_proc"`, `"resource":"worker_proc"`, 1)
		if _, _, err := decodeRetainSourceOccurrence([]byte(opposed), identity, expectedPublication); !errors.Is(err, errRetainSourceBinding) {
			t.Fatalf("known fingerprint opposition = %v", err)
		}
		wanted := identity
		wanted.Protocol = "b54331361f743131a8da51da48a2e5a6d38362841715089f0edc7204340519c8"
		if _, _, err := decodeRetainSourceOccurrence([]byte(data), wanted, retentionExpectedFixture(t, wanted)); err == nil {
			t.Fatal("Wanted relation stripped")
		}
		withRelation := `{"source_order":1,"source":` + source + `,"relation":{"kind":"wanted_addressed","query_state":"unavailable","result_state":"unavailable","slot_id":"9007199254740993","title_id":"51"}}`
		if _, _, err := decodeRetainSourceOccurrence([]byte(withRelation), wanted, retentionExpectedFixture(t, wanted)); err != nil {
			t.Fatalf("complete Wanted occurrence = %v", err)
		}
		if _, _, err := decodeRetainSourceOccurrence([]byte(withRelation), identity, expectedPublication); err == nil {
			t.Fatal("base context adopted payload relation")
		}
		secret := strings.Replace(data, `"reason":"read_failed"`, `"reason":"supersecret"`, 1)
		secret = strings.Replace(secret, `"status":"not_observed"`, `"status":"supersecret"`, 1)
		_, original, err := decodeRetainSourceOccurrence([]byte(secret), identity, expectedPublication)
		if err != nil {
			t.Fatal(err)
		}
		if !original.redact([]string{"BOXSET_TEST_SECRET=supersecret"}) ||
			original.Failure.Reason != "redacted" || original.Status != "redacted" ||
			original.Failure.BoundaryID != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read" ||
			original.Family != "observation" || original.Outcome != "unavailable" || !original.OriginalExit.Unavailable {
			t.Fatalf("redaction changed physical source: %+v", original)
		}
	})

	t.Run("Wanted relation closed arms", func(t *testing.T) {
		digest := strings.Repeat("a", 64)
		for _, data := range []string{
			`{"kind":"acquisition","result_state":"unavailable"}`,
			`{"kind":"acquisition","result_sha256":"` + digest + `","result_state":"retained"}`,
			`{"kind":"wanted_addressed","query_state":"unavailable","result_state":"unavailable","slot_id":"9007199254740993","title_id":"51"}`,
			`{"kind":"wanted_addressed","query_sha256":"` + digest + `","query_state":"retained","result_state":"unavailable","slot_id":"9007199254740992","title_id":"51"}`,
			`{"authority_revision":"9223372036854775807","collection_revision":"2","coverage_revision":"3","kind":"wanted_snapshot","mapping_revision":"4","projection_version":4294967295,"query_sha256":"` + digest + `","result_state":"unavailable","scope_revision":"5","slot_id":"6","title_id":"7"}`,
			`{"authority_revision":"1","collection_revision":"2","coverage_revision":"3","kind":"wanted_snapshot","mapping_revision":"4","projection_version":1,"query_sha256":"` + digest + `","result_sha256":"` + digest + `","result_state":"retained","scope_revision":"5","slot_id":"6","title_id":"7"}`,
			`{"episode_id":"1","file_id":"2","kind":"coverage_link","mapping_revision":"3","part_id":"4","publication_receipt_id":"5","publication_receipt_sha256":"` + digest + `","result_state":"unavailable","selected_file_id":"6","selection_id":"7","selection_revision":"8","slot_id":"9","title_id":"10"}`,
			`{"episode_id":"1","file_id":"2","kind":"coverage_link","mapping_revision":"3","part_id":"4","publication_receipt_id":"5","publication_receipt_sha256":"` + digest + `","result_sha256":"` + digest + `","result_state":"retained","selected_file_id":"6","selection_id":"7","selection_revision":"8","slot_id":"9","title_id":"10"}`,
		} {
			if err := validateRetainWantedRelation([]byte(data)); err != nil {
				t.Fatalf("legal relation refused: %s: %v", data, err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(data), &fields); err != nil {
				t.Fatal(err)
			}
			for _, key := range []string{"title_id", "slot_id", "authority_revision", "collection_revision",
				"coverage_revision", "mapping_revision", "scope_revision", "episode_id", "file_id", "part_id",
				"publication_receipt_id", "selected_file_id", "selection_id", "selection_revision"} {
				original, present := fields[key]
				if !present {
					continue
				}
				for _, token := range []string{`"0"`, `"-1"`, `"9223372036854775808"`, `"01"`, `1`, `null`, `"1.0"`} {
					fields[key] = json.RawMessage(token)
					if err := validateRetainWantedRelation(encodeJSON(fields)); err == nil {
						t.Fatalf("%s accepted %s: %s", key, token, data)
					}
				}
				fields[key] = original
			}
			fields["unregistered"] = json.RawMessage(`"field"`)
			if err := validateRetainWantedRelation(encodeJSON(fields)); err == nil {
				t.Fatal("unknown relation field accepted")
			}
			delete(fields, "unregistered")
			state := fields["result_state"]
			if string(state) == `"retained"` {
				delete(fields, "result_sha256")
			} else {
				fields["result_sha256"] = json.RawMessage(`"` + digest + `"`)
			}
			if err := validateRetainWantedRelation(encodeJSON(fields)); err == nil {
				t.Fatalf("conditional result digest accepted: %s", data)
			}
			if err := validateRetainWantedRelation([]byte(data + "\n")); err == nil {
				t.Fatal("noncanonical relation whitespace accepted")
			}
		}
	})
	t.Run("inline result strict shape", func(t *testing.T) {
		const good = `{"schema":1,"representation":"inline","attempt_id":"01000000000000000000000000000000","exit":-1,"exit_known":true,"timed_out":false,"timeout_known":true,"completion":"unknown"}`
		view, err := decodeRetainSourceResult([]byte(good))
		if err != nil || view.Exit != -1 || !view.ExitKnown || view.TimedOut || !view.TimeoutKnown ||
			view.Completion != "unknown" {
			t.Fatalf("legal signed signal result = %+v, %v", view, err)
		}
		for _, member := range []struct{ key, token string }{
			{"schema", `1`}, {"representation", `"inline"`},
			{"attempt_id", `"01000000000000000000000000000000"`}, {"exit", `-1`},
			{"exit_known", `true`}, {"timed_out", `false`}, {"timeout_known", `true`},
			{"completion", `"unknown"`},
		} {
			literal := `"` + member.key + `":` + member.token
			missing := strings.Replace(good, literal+",", "", 1)
			if missing == good {
				missing = strings.Replace(good, ","+literal, "", 1)
			}
			if _, err := decodeRetainSourceResult([]byte(missing)); err == nil {
				t.Fatalf("missing %s accepted", member.key)
			}
			null := strings.Replace(good, literal, `"`+member.key+`":null`, 1)
			if _, err := decodeRetainSourceResult([]byte(null)); err == nil {
				t.Fatalf("null %s accepted", member.key)
			}
		}
		for _, bad := range []string{
			strings.Replace(good, `"exit":-1`, `"exit":-2`, 1),
			strings.Replace(good, `"exit":-1`, `"exit":256`, 1),
			strings.Replace(good, `"exit":-1`, `"exit":-1.0`, 1),
			strings.Replace(good, `"exit_known":true`, `"exit_known":true,"exit_known":true`, 1),
			strings.Replace(good, `"exit_known":true`, `"exit_known":"true"`, 1),
			strings.Replace(good, `"timeout_known":true`, `"Timeout_Known":true`, 1),
			strings.Replace(good, `"inline"`, `"reference"`, 1),
			strings.Replace(good, `"01000000000000000000000000000000"`, `"00000000000000000000000000000000"`, 1),
			strings.Replace(good, `"completion":"unknown"`, `"completion":""`, 1),
			good + "\n",
		} {
			if _, err := decodeRetainSourceResult([]byte(bad)); err == nil {
				t.Fatalf("malformed original result accepted: %s", bad)
			}
		}
		if _, err := decodeRetainSourceResult(bytes.Repeat([]byte(" "), 257)); !errors.Is(err, errRetainCap) {
			t.Fatalf("inline 256-byte bound = %v", err)
		}
	})

	const failure = `{"boundary_id":"BC-RESOURCES:execution:parent_proc:io_start:io_file:read","stage":"execution","resource":"parent_proc","emitter":"io_start","predicate":"io_file","check":"read","reason":"read_failed"}`
	d := retainDiagnostic{Schema: retainSchema, Attempt: strings.Repeat("a", 32), Run: "bench-20261031T120000Z",
		Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64),
		Protocol: strings.Repeat("c", 64), Fixture: strings.Repeat("d", 64), Build: strings.Repeat("e", 64),
		State: "failed", Stage: "execution", Operation: 7, Completed: 3,
		ChildExit: exitValue{Value: 7}, Failure: json.RawMessage(failure)}
	source := retainSourceRecord{Failure: retentionFailureFixture(t, d.Failure), Family: "child",
		Outcome: "failed", Status: "io_read_failed", Observation: 9, Operation: 7, Completed: 3,
		OriginalExit: exitValue{Value: 7}, ProducerExit: exitValue{Unavailable: true}, SinkExit: exitValue{Unavailable: true}}
	d.OriginalSources = []json.RawMessage{encodeJSON(retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source)})}
	d.SourcePrimary = 1
	cases := []struct{ name, failure, suffix, want string }{
		{"full", failure, "", ""},
		{"compact", `{"boundary_id":"BC-RESOURCES:execution:parent_proc:io_start:io_file:read","reason":"read_failed"}`, "", "shape"},
		{"extra", strings.Replace(failure, `"reason":`, `"extra":"x","reason":`, 1), "", "shape"},
		{"unknown_id", strings.ReplaceAll(failure, "io_file", "unknown"), "", "shape"},
		{"duplicate", strings.Replace(failure, `"reason":`, `"reason":"x","reason":`, 1), "", "shape"},
		{"trailing", failure, " {}", "shape"},
		{"cap", failure, strings.Repeat(" ", 8193), "shape"},
		{"foreign", failure, "", "identity"},
	}
	for _, field := range []string{"boundary_id", "stage", "resource", "emitter", "predicate", "check", "reason"} {
		for _, variant := range []string{"missing", "null", "number", "disagreement"} {
			var changed map[string]json.RawMessage
			if err := json.Unmarshal([]byte(failure), &changed); err != nil {
				t.Fatal(err)
			}
			switch variant {
			case "missing":
				delete(changed, field)
			case "null":
				changed[field] = json.RawMessage("null")
			case "number":
				changed[field] = json.RawMessage("1")
			case "disagreement":
				changed[field] = json.RawMessage(`"wrong"`)
				if field == "reason" {
					changed[field] = json.RawMessage(`"Bad Reason"`)
				}
			}
			raw, err := json.Marshal(changed)
			if err != nil {
				t.Fatal(err)
			}
			want := "shape"
			if variant == "disagreement" && field != "boundary_id" && field != "reason" {
				want = "identity"
			}
			cases = append(cases, struct{ name, failure, suffix, want string }{field + "/" + variant, string(raw), "", want})
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "diag")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
				t.Fatalf("init = %d", status)
			}
			input := d
			input.Failure = json.RawMessage(tc.failure)
			if tc.name == "foreign" {
				input.Attempt = strings.Repeat("b", 32)
			}
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			before := readTerminalBytes(t, dir)
			var out, errb bytes.Buffer
			status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"},
				retentionFixtureEnvironment(expectedPublication, nil), strings.NewReader(string(data)+tc.suffix), &out, &errb)
			if tc.want == "" {
				if status != 0 || out.String() != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read\n" {
					t.Fatalf("full envelope = %d %q %q", status, out.String(), errb.String())
				}
				journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
				if err != nil {
					t.Fatal(err)
				}
				ev, _, err := decodeEvent(bytes.TrimSpace(journal), retentionIdentityFixture(d.Attempt), expectedPublication)
				if err != nil || ev.Stage != "execution" || ev.Resource != "parent_proc" || ev.Emitter != "io_start" ||
					ev.Predicate != "io_file" || ev.Check != "read" || ev.Reason != "read_failed" || ev.OriginalExit != (exitValue{Value: 7}) ||
					ev.Operation != 7 || ev.Completed != 3 || !ev.ProducerExit.Unavailable || !ev.SinkExit.Unavailable {
					t.Fatalf("event = %+v, %v", ev, err)
				}
			} else {
				if status != 1 || out.Len() != 0 || errb.String() != "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:"+tc.want+"\n" {
					t.Fatalf("refusal = %d %q %q", status, out.String(), errb.String())
				}
				journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
				if err != nil || len(journal) != 0 || !bytes.Equal(before, readTerminalBytes(t, dir)) {
					t.Fatalf("refused envelope mutated artifact: %q %v", journal, err)
				}
			}
		})
	}
	outer := []struct {
		name   string
		mutate func(*retainDiagnostic)
		want   string
	}{
		{"outer/schema", func(x *retainDiagnostic) { x.Schema = retainSchema + 1 }, "shape"},
		{"outer/attempt", func(x *retainDiagnostic) { x.Attempt = strings.Repeat("b", 32) }, "identity"},
		{"outer/run", func(x *retainDiagnostic) { x.Run = "bench-20261031T120001Z" }, "identity"},
		{"outer/image", func(x *retainDiagnostic) { x.Image = "sha256:" + strings.Repeat("b", 64) }, "identity"},
		{"outer/inputs", func(x *retainDiagnostic) { x.Inputs = strings.Repeat("c", 64) }, "identity"},
		{"outer/protocol", func(x *retainDiagnostic) { x.Protocol = strings.Repeat("d", 64) }, "identity"},
		{"outer/fixture", func(x *retainDiagnostic) { x.Fixture = strings.Repeat("e", 64) }, "identity"},
		{"outer/build", func(x *retainDiagnostic) { x.Build = strings.Repeat("f", 64) }, "identity"},
		{"outer/stage", func(x *retainDiagnostic) { x.Stage = "unknown" }, "shape"},
		{"outer/operation", func(x *retainDiagnostic) { x.Operation = retainMaxOperation + 1 }, "shape"},
		{"outer/completed", func(x *retainDiagnostic) { x.Completed = -1 }, "shape"},
		{"outer/state", func(x *retainDiagnostic) { x.State = "done" }, "shape"},
	}
	for _, tc := range outer {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "diag")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
				t.Fatalf("init = %d", status)
			}
			input := d
			tc.mutate(&input)
			data, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			before := readTerminalBytes(t, dir)
			var out, errb bytes.Buffer
			status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"},
				retentionFixtureEnvironment(expectedPublication, nil), bytes.NewReader(data), &out, &errb)
			if status != 1 || out.Len() != 0 || errb.String() != "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:"+tc.want+"\n" {
				t.Fatalf("outer refusal = %d %q %q", status, out.String(), errb.String())
			}
			journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil || len(journal) != 0 || !bytes.Equal(before, readTerminalBytes(t, dir)) {
				t.Fatalf("outer refusal mutated artifact: %q %v", journal, err)
			}
		})
	}
	// The complete envelope at exactly the legal 8192-byte member is accepted;
	// only the byte beyond it is the cap refusal above.
	t.Run("cap_exact", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
			t.Fatalf("init = %d", status)
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		padded := append(bytes.Repeat([]byte(" "), 8192-len(data)), data...)
		if len(padded) != 8192 {
			t.Fatalf("member = %d, want 8192", len(padded))
		}
		var out, errb bytes.Buffer
		status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"},
			retentionFixtureEnvironment(expectedPublication, nil), bytes.NewReader(padded), &out, &errb)
		if status != 0 || out.String() != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read\n" {
			t.Fatalf("8192-byte member = %d %q %q", status, out.String(), errb.String())
		}
		journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		ev, _, err := decodeEvent(bytes.TrimSpace(journal), retentionIdentityFixture(d.Attempt), expectedPublication)
		if err != nil || ev.BoundaryID != "BC-RESOURCES:execution:parent_proc:io_start:io_file:read" ||
			ev.Reason != "read_failed" || ev.OriginalExit != (exitValue{Value: 7}) {
			t.Fatalf("8192-byte event = %+v, %v", ev, err)
		}
	})
	// One byte over the legal member is the shape refusal, at the exact size.
	t.Run("cap_member", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, d.Attempt)...); status != 0 {
			t.Fatalf("init = %d", status)
		}
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		padded := append(bytes.Repeat([]byte(" "), 8193-len(data)), data...)
		if len(padded) != 8193 {
			t.Fatalf("member = %d, want 8193", len(padded))
		}
		before := readTerminalBytes(t, dir)
		var out, errb bytes.Buffer
		status := runRetain([]string{"diagnostic", "-dir", dir, "-child-exit", "7"},
			retentionFixtureEnvironment(expectedPublication, nil), bytes.NewReader(padded), &out, &errb)
		if status != 1 || out.Len() != 0 ||
			errb.String() != "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:shape\n" {
			t.Fatalf("8193-byte member = %d %q %q", status, out.String(), errb.String())
		}
		journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil || len(journal) != 0 || !bytes.Equal(before, readTerminalBytes(t, dir)) {
			t.Fatalf("8193-byte refusal mutated artifact: %q %v", journal, err)
		}
	})
}

// TestBenchRetentionIdentityAndExit covers the value forms the shell writes.
func TestBenchRetentionIdentityAndExit(t *testing.T) {
	for _, tc := range []struct {
		text string
		want exitValue
		ok   bool
	}{
		{"0", exitValue{Value: 0}, true},
		{"255", exitValue{Value: 255}, true},
		{"unavailable", exitValue{Unavailable: true}, true},
		{"256", exitValue{}, false},
		{"-1", exitValue{}, false},
		{"01", exitValue{}, false},
		{"", exitValue{}, false},
	} {
		got, err := parseExit(tc.text)
		if (err == nil) != tc.ok || got != tc.want {
			t.Fatalf("parseExit(%q) = %+v, %v", tc.text, got, err)
		}
	}
	if !validRetainRun("bench-20261031T120000Z") || validRetainRun("bench-20261331T120000Z") {
		t.Fatal("run-name validation drifted")
	}
	if !validRetainImage("sha256:"+strings.Repeat("a", 64)) || validRetainImage("sha256:"+strings.Repeat("A", 64)) {
		t.Fatal("image validation drifted")
	}
	if !validRetainReason("df_read_failed") || validRetainReason("DF") || validRetainReason("a-b") {
		t.Fatal("reason validation drifted")
	}
	if !json.Valid([]byte(`"none"`)) {
		t.Fatal("json")
	}
}

// TestBenchRetentionRootedWriter: the held root is the only place a write can
// land. A renamed directory with a decoy at the old name receives nothing, and
// a hardlinked event file is refused rather than appended through.
func TestBenchRetentionRootedWriter(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "diag")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	expectedPublication := retentionExpectedFixture(t, retentionIdentityFixture(strings.Repeat("a", 32)))
	status, _ := retentionRun(t, nil, expectedPublication, retentionIdentityArgs(dir, strings.Repeat("a", 32))...)
	if status != 0 {
		t.Fatalf("init = %d", status)
	}
	store, err := retentionActionFixture(t, realRetainOps(), expectedPublication).openRetainStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(base, "moved")
	decoy := filepath.Join(base, "decoy")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(decoy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := store.create("terminal.json.part", []byte("held"), retainLeaves{
		write: "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write"}); err != nil {
		t.Fatalf("write through the held root: %v", err)
	}
	if _, err := os.Stat(filepath.Join(decoy, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatal("a write landed below the substituted name")
	}
	if _, err := os.Stat(filepath.Join(moved, "terminal.json.part")); err != nil {
		t.Fatal("the held root did not receive the write")
	}
	// A hardlinked event file is refused before any byte is appended.
	if err := os.Remove(filepath.Join(moved, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(moved, "identity.json"), filepath.Join(moved, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := store.appendEvent(retainEvent{Schema: retainSchema, Attempt: strings.Repeat("a", 32),
		BoundaryID: "BD-STORAGE:before:config:df:backing:read", Stage: "before", Resource: "config",
		Emitter: "df", Predicate: "backing", Check: "read", Family: "observation", Outcome: "failed",
		Reason: "df_read_failed"}); err == nil {
		t.Fatal("a hardlinked event file was appended through")
	}
	_ = store.close() // best-effort store release
}

// TestBenchRetentionDurabilityLeaves reaches every helper-owned leaf through
// the writer. The six delegated Sync/Rename leaves use an injected operation;
// the remaining writer faults use the same test-supplied operation seam because
// no unprivileged environment produces them. Production wires the real
// operations; no fault flag or package state exists.
func TestBenchRetentionDurabilityLeaves(t *testing.T) {
	const (
		artifactOpen          = "BD-ARTIFACT:prepare:diagnostics:open:rooted_owner:identity"
		artifactIdentityWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:write"
		identitySync          = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:sync"
		artifactTerminalWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:write"
		terminalSync          = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:sync"
		lockLeaf              = "BD-RETAIN-WRITE:retention:diagnostics:lock:sole_writer:status"
		openRead              = "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:read"
		openIdentity          = "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:identity"
		eventShape            = "BD-RETAIN-WRITE:retention:events:validate:incoming:shape"
		eventBounds           = "BD-RETAIN-WRITE:retention:events:validate:incoming:bounds"
		appendWrite           = "BD-RETAIN-WRITE:retention:events:append:complete_record:write"
		appendStatus          = "BD-RETAIN-WRITE:retention:events:append:complete_record:status"
		eventsSync            = "BD-RETAIN-SYNC:retention:events:sync:committed_prefix:sync"
		partCreate            = "BD-RETAIN-FINAL:retention:terminal:create:private_part:write"
		partIdentity          = "BD-RETAIN-FINAL:retention:terminal:create:private_part:identity"
		terminalWrite         = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write"
		terminalBounds        = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:bounds"
		stagedSync            = "BD-RETAIN-SYNC:retention:terminal:sync:staged_file:sync"
		renameLeaf            = "BD-RETAIN-FINAL:retention:terminal:rename:snapshot:status"
		unlinkLeaf            = "BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"
		dirSync               = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
		finalRelation         = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	)
	want := []string{artifactOpen, artifactIdentityWrite, identitySync, artifactTerminalWrite,
		terminalSync, lockLeaf, openRead, openIdentity, eventShape, eventBounds, appendWrite,
		appendStatus, eventsSync, partCreate, partIdentity, terminalWrite, terminalBounds,
		stagedSync, renameLeaf, unlinkLeaf, dirSync, finalRelation}
	if len(want) != 22 {
		t.Fatalf("helper leaf inventory = %d, want 22", len(want))
	}
	for _, leaf := range want {
		if _, ok := lookupRetention(leaf); !ok {
			t.Fatalf("helper leaf %q is not legal", leaf)
		}
	}
	attempt := strings.Repeat("a", 32)
	id := retainIdentity{Schema: retainSchema, Run: "bench-20261031T120000Z", Attempt: attempt,
		Image: "sha256:" + strings.Repeat("b", 64), Inputs: strings.Repeat("c", 64),
		Protocol: strings.Repeat("d", 64), Fixture: strings.Repeat("e", 64), Build: strings.Repeat("f", 64)}
	expectedPublication := retentionExpectedFixture(t, id)
	const workDF = "BD-STORAGE:before:work:df:backing:read"
	event := retainEvent{Schema: retainSchema, BoundaryID: workDF,
		Stage: "before", Resource: "work", Emitter: "df", Predicate: "backing", Check: "read",
		Family: "observation", Outcome: "unavailable", Reason: "df_read_failed"}
	terminal := retainTerminal{Schema: retainSchema, Generation: 1, State: "failed",
		Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "prepare",
		ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
		WorkState: "private_retained", Published: false, EventCount: 0}
	realOps := realRetainOps()
	failingSync := func(name string) retainOps {
		return retainOps{
			write: realOps.write,
			sync: func(f *os.File) error {
				if f.Name() == name || filepath.Base(f.Name()) == name {
					return errors.New("injected sync")
				}
				return realOps.sync(f)
			},
			renameAt: realOps.renameAt, exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
		}
	}
	failingRename := retainOps{
		write:    realOps.write,
		sync:     realOps.sync,
		renameAt: func(int, string, int, string) error { return errors.New("injected rename") },
		exchange: func(int, string, int, string) error { return errors.New("injected exchange") },
		unlinkAt: realOps.unlinkAt,
	}
	// replace() still renames the staged part with renameAt; this seam fails only
	// that call, so the initialize terminal mapping stays reachable.
	failingRenameAt := retainOps{
		write: realOps.write, sync: realOps.sync,
		renameAt: func(int, string, int, string) error { return errors.New("injected rename") },
		exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
	}
	failingWrite := func(err error) retainOps {
		return retainOps{
			write: func(*os.File, []byte) (int, error) { return 0, err },
			sync:  realOps.sync, renameAt: realOps.renameAt,
			exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
		}
	}
	failingPartVerify := retainOps{
		write: realOps.write,
		sync:  realOps.sync, renameAt: realOps.renameAt,
		exchange: realOps.exchange, unlinkAt: realOps.unlinkAt,
		verify: func(name string, _ syscall.Stat_t, _ os.FileMode) error {
			if filepath.Base(name) == "terminal.json.part" {
				return errors.New("injected part identity")
			}
			return nil
		},
	}
	failingUnlink := retainOps{
		write: realOps.write, sync: realOps.sync, renameAt: realOps.renameAt,
		exchange: realOps.exchange,
		unlinkAt: func(int, string) error { return errors.New("injected unlink") },
	}
	reached := make(map[string]bool, len(want))
	check := func(target string, err error) {
		if err == nil {
			t.Fatalf("%s: no failure", target)
		}
		if got := retainReachedLeaf(err); got != target {
			t.Fatalf("%s: reached %q (%v)", target, got, err)
		}
		reached[target] = true
	}
	newDir := func() string {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	initReal := func(dir string) {
		if err := retentionActionFixture(t, realOps, expectedPublication).initRetention(dir, id); err != nil {
			t.Fatalf("init: %v", err)
		}
	}
	writeEvents := func(dir string, n int) {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			e := event
			e.Attempt = attempt
			e.Seq = int64(i)
			b.Write(encodeJSON(e))
			b.WriteByte('\n')
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), []byte(b.String()), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Artifact bootstrap: the held root and the initial files.
	openDir := newDir()
	if err := os.Chmod(openDir, 0755); err != nil {
		t.Fatal(err)
	}
	check(artifactOpen, retentionActionFixture(t, realOps, expectedPublication).initRetention(openDir, id))
	pre := newDir()
	if err := os.WriteFile(filepath.Join(pre, "identity.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	check(artifactIdentityWrite, retentionActionFixture(t, realOps, expectedPublication).initRetention(pre, id))
	check(identitySync, retentionActionFixture(t, failingSync("identity.json"), expectedPublication).initRetention(newDir(), id))
	writeDir := newDir()
	s, err := retentionActionFixture(t, failingWrite(errors.New("injected write")), expectedPublication).openRetainStore(writeDir)
	if err != nil {
		t.Fatal(err)
	}
	check(artifactTerminalWrite, s.replace("terminal.json", encodeJSON(terminal), retainLeaves{
		create: partCreate, write: artifactTerminalWrite, identity: partIdentity,
		sync: terminalSync, rename: artifactTerminalWrite}))
	_ = s.close() // best-effort store release
	check(terminalSync, retentionActionFixture(t, failingSync("terminal.json.part"), expectedPublication).initRetention(newDir(), id))

	// Retained writer: lock, held root and the event tuple/bounds.
	lockDir := newDir()
	initReal(lockDir)
	held, err := retentionActionFixture(t, realOps, expectedPublication).openRetainStore(lockDir)
	if err != nil {
		t.Fatal(err)
	}
	check(lockLeaf, retentionActionFixture(t, realOps, expectedPublication).appendRetention(lockDir, event, nil))
	_ = held.close() // best-effort store release
	check(openRead, retentionActionFixture(t, realOps, expectedPublication).appendRetention(filepath.Join(t.TempDir(), "missing"), event, nil))
	rootDir := newDir()
	if err := os.Chmod(rootDir, 0755); err != nil {
		t.Fatal(err)
	}
	check(openIdentity, retentionActionFixture(t, realOps, expectedPublication).appendRetention(rootDir, event, nil))
	// A substituted artifact file is a same-root identity failure, not an
	// unavailable read: a changed mode and a hardlinked journal both qualify.
	subDir := newDir()
	initReal(subDir)
	if err := os.Chmod(filepath.Join(subDir, "identity.json"), 0644); err != nil {
		t.Fatal(err)
	}
	check(openIdentity, retentionActionFixture(t, realOps, expectedPublication).appendRetention(subDir, event, nil))
	linkDir := newDir()
	initReal(linkDir)
	if err := os.Remove(filepath.Join(linkDir, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(t.TempDir(), "events.jsonl")
	if err := os.WriteFile(journal, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(journal, filepath.Join(linkDir, "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]uint64{"events.jsonl": 2, "identity.json": 1, "terminal.json": 1} {
		fi, err := os.Lstat(filepath.Join(linkDir, name))
		if err != nil {
			t.Fatal(err)
		}
		if st := fi.Sys().(*syscall.Stat_t); uint64(st.Nlink) != want {
			t.Fatalf("%s nlink = %d, want %d", name, st.Nlink, want)
		}
	}
	check(openIdentity, retentionActionFixture(t, realOps, expectedPublication).appendRetention(linkDir, event, nil))
	shapeDir := newDir()
	initReal(shapeDir)
	bad := event
	bad.BoundaryID = "BD-STORAGE:before:volume:df:backing:read"
	check(eventShape, retentionActionFixture(t, realOps, expectedPublication).appendRetention(shapeDir, bad, nil))
	boundsDir := newDir()
	initReal(boundsDir)
	writeEvents(boundsDir, retainMaxEvents)
	check(eventBounds, retentionActionFixture(t, realOps, expectedPublication).appendRetention(boundsDir, event, nil))
	// The cap is decided before the incoming event is validated: an invalid
	// event against a full journal is still the declared bounds leaf.
	check(eventBounds, retentionActionFixture(t, realOps, expectedPublication).appendRetention(boundsDir, bad, nil))
	// An oversized journal and an oversized record line are the same bounds
	// leaf, never the shape leaf of a record that cannot be decoded.
	hugeDir := newDir()
	initReal(hugeDir)
	if err := os.WriteFile(filepath.Join(hugeDir, "events.jsonl"),
		bytes.Repeat([]byte("x"), retainMaxEventsBytes+1), 0600); err != nil {
		t.Fatal(err)
	}
	check(eventBounds, retentionActionFixture(t, realOps, expectedPublication).appendRetention(hugeDir, event, nil))
	longDir := newDir()
	initReal(longDir)
	if err := os.WriteFile(filepath.Join(longDir, "events.jsonl"),
		append(bytes.Repeat([]byte("x"), retainMaxRecord), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	check(eventBounds, retentionActionFixture(t, realOps, expectedPublication).appendRetention(longDir, event, nil))
	appendDir := newDir()
	initReal(appendDir)
	as, err := retentionActionFixture(t, failingWrite(errors.New("injected write")), expectedPublication).openRetainStore(appendDir)
	if err != nil {
		t.Fatal(err)
	}
	appendEventWithAttempt := event
	appendEventWithAttempt.Attempt = attempt
	check(appendWrite, as.appendEvent(appendEventWithAttempt))
	_ = as.close() // best-effort store release
	deadlineDir := newDir()
	initReal(deadlineDir)
	ds, err := retentionActionFixture(t, failingWrite(errRetainDeadline), expectedPublication).openRetainStore(deadlineDir)
	if err != nil {
		t.Fatal(err)
	}
	check(appendStatus, ds.appendEvent(appendEventWithAttempt))
	_ = ds.close() // best-effort store release
	dir := newDir()
	initReal(dir)
	check(eventsSync, retentionActionFixture(t, failingSync("events.jsonl"), expectedPublication).appendRetention(dir, event, nil))
	// A caller-validated attempt is pinned: an identity swapped under the held
	// root is a same-root identity failure, never a silent re-adoption.
	swapDir := newDir()
	initReal(swapDir)
	swapStore, err := retentionActionFixture(t, realOps, expectedPublication).openRetainStore(swapDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := swapStore.identity(); err != nil {
		t.Fatal(err)
	}
	swappedIdentity := id
	swappedIdentity.Attempt = strings.Repeat("b", 32)
	if err := os.WriteFile(filepath.Join(swapDir, "identity.json"), encodeJSON(swappedIdentity), 0600); err != nil {
		t.Fatal(err)
	}
	if err := swapStore.appendEvent(appendEventWithAttempt); retainReachedLeaf(err) !=
		"BD-AUTHORITY:prepare:context:validate:actual_binding:identity" {
		t.Fatalf("opposed original held identity = %v", err)
	}
	if err := swapStore.close(); err != nil {
		t.Fatal(err)
	}

	// Terminal replacement: part create, part identity, write, bounds and the
	// final relation.
	partDir := newDir()
	initReal(partDir)
	if err := os.Mkdir(filepath.Join(partDir, "terminal.json.part"), 0700); err != nil {
		t.Fatal(err)
	}
	check(partCreate, retentionActionFixture(t, realOps, expectedPublication).finalizeRetention(partDir, terminal))
	identDir := newDir()
	initReal(identDir)
	check(partIdentity, retentionActionFixture(t, failingPartVerify, expectedPublication).finalizeRetention(identDir, terminal))
	termDir := newDir()
	initReal(termDir)
	check(terminalWrite, retentionActionFixture(t, failingWrite(errors.New("injected write")), expectedPublication).finalizeRetention(termDir, terminal))
	renameInitDir := newDir()
	check(artifactTerminalWrite, retentionActionFixture(t, failingRenameAt, expectedPublication).initRetention(renameInitDir, id))
	boundsTerm := terminal
	boundsTerm.EventCount = 64
	boundsTerm.Primary = mapPrimary(id.Attempt, 1)
	for sequence := int64(1); sequence <= 64; sequence++ {
		boundsTerm.Cleanup = append(boundsTerm.Cleanup, mapPrimary(id.Attempt, sequence))
	}
	boundsTermDir := newDir()
	initReal(boundsTermDir)
	writeEvents(boundsTermDir, 64)
	check(terminalBounds, retentionActionFixture(t, realOps, expectedPublication).finalizeRetention(boundsTermDir, boundsTerm))
	relationDir := newDir()
	initReal(relationDir)
	badTerm := terminal
	badTerm.Generation = 2
	check(finalRelation, retentionActionFixture(t, realOps, expectedPublication).finalizeRetention(relationDir, badTerm))
	dir = newDir()
	initReal(dir)
	check(stagedSync, retentionActionFixture(t, failingSync("terminal.json.part"), expectedPublication).finalizeRetention(dir, terminal))
	dir = newDir()
	initReal(dir)
	check(dirSync, retentionActionFixture(t, failingSync(dir), expectedPublication).finalizeRetention(dir, terminal))
	dir = newDir()
	initReal(dir)
	check(renameLeaf, retentionActionFixture(t, failingRename, expectedPublication).finalizeRetention(dir, terminal))
	// Only a pending successor retires its predecessor; this is the exact unlink
	// leaf. TestBenchRetentionPendingPredecessor proves both surviving bodies.
	pendingDir := newDir()
	initReal(pendingDir)
	pendingTerm := terminal
	pendingTerm.State = "in_flight"
	check(unlinkLeaf, retentionActionFixture(t, failingUnlink, expectedPublication).finalizeRetention(pendingDir, pendingTerm))

	missing, extra := 0, 0
	for _, leaf := range want {
		if !reached[leaf] {
			missing++
		}
	}
	for leaf := range reached {
		found := false
		for _, leafWant := range want {
			if leaf == leafWant {
				found = true
			}
		}
		if !found {
			extra++
		}
	}
	fmt.Printf("BENCH-RETENTION-DURABILITY-PASS reached=%d missing=%d extra=%d\n", len(reached), missing, extra)
	if missing != 0 || extra != 0 || len(reached) != len(want) {
		t.Fatalf("reached=%d missing=%d extra=%d want=%d", len(reached), missing, extra, len(want))
	}
}

// TestBenchRetentionChildTransport drives every child-owned leaf through the
// built -bench-retain validator and its durable journal, so the child census is
// live acceptance by the shipped protocol, not only an annex count.
func TestBenchRetentionChildTransport(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "redact")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build redact: %v\n%s", err, out)
	}
	run := func(expected retainExpectedPublication, stdin []byte, args ...string) (int, string, string) {
		cmd := exec.Command(bin, append([]string{"-bench-retain"}, args...)...)
		cmd.Env = retentionFixtureEnvironment(expected, os.Environ())
		if stdin != nil {
			cmd.Stdin = bytes.NewReader(stdin)
		}
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		code := 0
		if err != nil {
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Fatalf("run %v: %v", args, err)
			}
			code = exit.ExitCode()
		}
		return code, stdout.String(), stderr.String()
	}
	var child []string
	for _, leaf := range retentionTable {
		if strings.HasPrefix(leaf.Family, "BC-") {
			child = append(child, leaf.ID())
		}
	}
	if len(child) == 0 {
		t.Fatal("no child leaves")
	}
	attempt := strings.Repeat("a", 32)
	runID := "bench-20261029T120000Z"
	image := "sha256:" + strings.Repeat("c", 64)
	digest := strings.Repeat("d", 64)
	expectedIdentity := retainIdentity{Schema: 1, Run: runID, Attempt: attempt, Image: image,
		Inputs: digest, Protocol: digest, Fixture: digest, Build: digest}
	expectedPublication := retentionExpectedFixture(t, expectedIdentity)
	envelope := func(id string) []byte {
		parts := strings.Split(id, ":")
		if len(parts) != 6 {
			t.Fatalf("malformed leaf %q", id)
		}
		failure := retainFailure{BoundaryID: id, Stage: parts[1], Resource: parts[2],
			Emitter: parts[3], Predicate: parts[4], Check: parts[5], Reason: "synthetic_fault"}
		source := retainSourceRecord{Failure: failure, Family: "child", Outcome: "failed",
			Status: "synthetic_fault", Observation: 0, Operation: 1, Completed: 1,
			OriginalExit: exitValue{Value: 1}, ProducerExit: exitValue{Unavailable: true}, SinkExit: exitValue{Unavailable: true}}
		diagnostic := retainDiagnostic{Schema: 1, Attempt: attempt, Run: runID, Image: image,
			Inputs: digest, Protocol: digest, Fixture: digest, Build: digest,
			State: "failed", Stage: parts[1], Operation: 1, Completed: 1, ChildExit: exitValue{Value: 1},
			Failure: encodeJSON(failure), SourcePrimary: 1,
			OriginalSources: []json.RawMessage{encodeJSON(retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source)})}}
		return encodeJSON(diagnostic)
	}
	seen := make(map[string]bool, len(child))
	for _, id := range child {
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if code, _, stderr := run(expectedPublication, nil, "init", "-dir", dir, "-run", runID, "-attempt", attempt,
			"-image", image, "-inputs", digest, "-protocol", digest, "-fixture", digest, "-build", digest); code != 0 {
			t.Fatalf("init: %d %s", code, stderr)
		}
		code, got, stderr := run(expectedPublication, envelope(id), "diagnostic", "-dir", dir, "-child-exit", "1")
		if code != 0 || strings.TrimSpace(got) != id {
			t.Fatalf("leaf %s: %d %q %s", id, code, got, stderr)
		}
		journal, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		lines := bytes.Split(bytes.TrimSuffix(journal, []byte("\n")), []byte("\n"))
		if len(lines) != 1 {
			t.Fatalf("leaf %s durable events = %d, want 1", id, len(lines))
		}
		ev, order, err := decodeEvent(lines[0], expectedIdentity, expectedPublication)
		if err != nil || ev.Seq != 1 || order != 1 || ev.Family != "child" || ev.Attempt != attempt ||
			ev.Operation != 1 || ev.Completed != 1 || !ev.ProducerExit.Unavailable || !ev.SinkExit.Unavailable ||
			ev.BoundaryID != id || len(ev.OriginalSource) == 0 {
			t.Fatalf("leaf %s event = %+v, %v", id, ev, err)
		}
		seen[ev.BoundaryID] = true
	}
	if len(seen) != len(child) {
		t.Fatalf("durable child leaves = %d, want %d", len(seen), len(child))
	}
	for _, id := range child {
		if !seen[id] {
			t.Fatalf("durable child leaf %s missing", id)
		}
	}
}

// TestBenchRetentionPendingPredecessor drives the pending exchange through its
// windows: a healthy retirement leaves no predecessor part, a fault after the
// successor's directory Sync keeps the exact predecessor beside the durable
// successor under the one unlink tuple, both pending directory-Sync failures
// preserve the surviving bodies, and the immutable primary/cleanup relation
// refuses without touching the predecessor.
func TestBenchRetentionPendingPredecessor(t *testing.T) {
	const unlinkLeaf = "BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"
	const dirSyncLeaf = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
	const renameLeaf = "BD-RETAIN-FINAL:retention:terminal:rename:snapshot:status"
	const finalRelation = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	const workDF = "BD-STORAGE:before:work:df:backing:read"
	const configDF = "BD-STORAGE:before:config:df:backing:read"
	attempt := strings.Repeat("a", 32)
	id := retainIdentity{Schema: retainSchema, Run: "bench-20261031T120000Z", Attempt: attempt,
		Image: "sha256:" + strings.Repeat("b", 64), Inputs: strings.Repeat("c", 64),
		Protocol: strings.Repeat("d", 64), Fixture: strings.Repeat("e", 64), Build: strings.Repeat("f", 64)}
	expectedPublication := retentionExpectedFixture(t, id)
	event := func(boundary, resource string) retainEvent {
		return retainEvent{Schema: retainSchema, BoundaryID: boundary, Stage: "before", Resource: resource,
			Emitter: "df", Predicate: "backing", Check: "read", Family: "observation",
			Outcome: "unavailable", Reason: "df_read_failed"}
	}
	prepare := func(t *testing.T) (string, retainTerminal) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "diag")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := retentionActionFixture(t, realRetainOps(), expectedPublication).initRetention(dir, id); err != nil {
			t.Fatalf("init: %v", err)
		}
		for _, e := range []retainEvent{event(workDF, "work"), event(configDF, "config")} {
			if err := retentionActionFixture(t, realRetainOps(), expectedPublication).appendRetention(dir, e, nil); err != nil {
				t.Fatalf("event: %v", err)
			}
		}
		return dir, retainTerminal{Schema: retainSchema, Generation: 1, State: "in_flight",
			Primary: mapPrimary(id.Attempt, 1), Cleanup: []json.RawMessage{mapPrimary(id.Attempt, 2)},
			LastStage: "before", ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
			WorkState: "private_retained", EventCount: 2}
	}
	assertSuccessor := func(t *testing.T, dir string) {
		t.Helper()
		term, err := decodeTerminal(readTerminalBytes(t, dir), id, expectedPublication)
		if err != nil || term.Generation != 1 || term.State != "in_flight" ||
			term.EventCount != 2 || string(term.Primary) == `"none"` || len(term.Cleanup) != 1 {
			t.Fatalf("successor = %+v, %v", term, err)
		}
		primary, _, err := decodeEvent(term.Primary, id, expectedPublication)
		if err != nil || primary.BoundaryID != workDF {
			t.Fatalf("successor primary = %+v, %v", primary, err)
		}
		cleanup, _, err := decodeEvent(term.Cleanup[0], id, expectedPublication)
		if err != nil || cleanup.BoundaryID != configDF {
			t.Fatalf("successor cleanup = %+v, %v", cleanup, err)
		}
	}

	healthyDir, pending := prepare(t)
	if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(healthyDir, pending); err != nil {
		t.Fatalf("healthy pending: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(healthyDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("healthy retirement left a predecessor part: %v", err)
	}
	assertSuccessor(t, healthyDir)

	// A non-none predecessor primary and a non-empty cleanup are immutable: the
	// superset is accepted, while a dropped cleanup and a differing primary are
	// the exact final_relation refusal with the predecessor untouched.
	supersetDir, pending := prepare(t)
	if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(supersetDir, pending); err != nil {
		t.Fatalf("pending predecessor: %v", err)
	}
	superset := pending
	superset.Generation = 2
	superset.Cleanup = []json.RawMessage{mapPrimary(id.Attempt, 2), mapPrimary(id.Attempt, 1)}
	if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(supersetDir, superset); err != nil {
		t.Fatalf("cleanup superset refused: %v", err)
	}
	supersetTerm, err := decodeTerminal(readTerminalBytes(t, supersetDir), id, expectedPublication)
	if err != nil || supersetTerm.Generation != 2 || len(supersetTerm.Cleanup) != 2 {
		t.Fatalf("superset successor = %+v, %v", supersetTerm, err)
	}
	dropDir, pending := prepare(t)
	if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(dropDir, pending); err != nil {
		t.Fatalf("dropped-cleanup predecessor: %v", err)
	}
	dropped := pending
	dropped.Generation = 2
	dropped.Cleanup = []json.RawMessage{mapPrimary(id.Attempt, 1)}
	dropBefore := readTerminalBytes(t, dropDir)
	dropErr := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(dropDir, dropped)
	if dropErr == nil || retainReachedLeaf(dropErr) != finalRelation {
		t.Fatalf("dropped cleanup reached %q (%v), want %q", retainReachedLeaf(dropErr), dropErr, finalRelation)
	}
	if !bytes.Equal(dropBefore, readTerminalBytes(t, dropDir)) {
		t.Fatal("dropped-cleanup refusal changed the predecessor")
	}
	if _, err := os.Lstat(filepath.Join(dropDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("dropped-cleanup refusal staged a part: %v", err)
	}
	primaryDir, pending := prepare(t)
	if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(primaryDir, pending); err != nil {
		t.Fatalf("primary predecessor: %v", err)
	}
	differing := pending
	differing.Generation = 2
	differing.Primary = mapPrimary(id.Attempt, 2)
	primaryBefore := readTerminalBytes(t, primaryDir)
	primaryErr := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(primaryDir, differing)
	if primaryErr == nil || retainReachedLeaf(primaryErr) != finalRelation {
		t.Fatalf("differing primary reached %q (%v), want %q", retainReachedLeaf(primaryErr), primaryErr, finalRelation)
	}
	if !bytes.Equal(primaryBefore, readTerminalBytes(t, primaryDir)) {
		t.Fatal("primary-immutable refusal changed the predecessor")
	}
	clearedDir, pending := prepare(t)
	if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(clearedDir, pending); err != nil {
		t.Fatalf("primary-clear predecessor: %v", err)
	}
	cleared := pending
	cleared.Generation = 2
	cleared.Primary = json.RawMessage(`"none"`)
	clearedBefore := readTerminalBytes(t, clearedDir)
	clearedErr := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(clearedDir, cleared)
	if clearedErr == nil || retainReachedLeaf(clearedErr) != finalRelation {
		t.Fatalf("cleared primary reached %q (%v), want %q", retainReachedLeaf(clearedErr), clearedErr, finalRelation)
	}
	if !bytes.Equal(clearedBefore, readTerminalBytes(t, clearedDir)) {
		t.Fatal("primary-clear refusal changed the predecessor")
	}
	clearedPredecessor, err := decodeTerminal(clearedBefore, id, expectedPublication)
	if err != nil || string(clearedPredecessor.Primary) == `"none"` {
		t.Fatalf("surviving predecessor = %+v, %v", clearedPredecessor, err)
	}
	if _, err := os.Lstat(filepath.Join(clearedDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("primary-clear refusal staged a part: %v", err)
	}

	// The first pending directory-Sync fails after the exchange: the successor
	// terminal and the exact predecessor both survive.
	realOps := realRetainOps()
	syncDir, pending := prepare(t)
	syncOps := realRetainOps()
	syncOps.sync = func(f *os.File) error {
		if f.Name() == syncDir {
			return errors.New("injected directory sync")
		}
		return realOps.sync(f)
	}
	if err := retentionActionFixture(t, syncOps, expectedPublication).finalizeRetention(syncDir, pending); retainReachedLeaf(err) != dirSyncLeaf {
		t.Fatalf("pending successor sync reached %q (%v), want %q", retainReachedLeaf(err), err, dirSyncLeaf)
	}
	assertSuccessor(t, syncDir)
	syncPart, err := os.ReadFile(filepath.Join(syncDir, "terminal.json.part"))
	if err != nil {
		t.Fatalf("surviving predecessor part: %v", err)
	}
	syncPred, err := decodeTerminal(syncPart, id, expectedPublication)
	if err != nil || syncPred.Generation != 0 || syncPred.State != "in_flight" || string(syncPred.Primary) != `"none"` {
		t.Fatalf("surviving predecessor = %+v, %v", syncPred, err)
	}

	// The retirement Sync after a successful unlink fails: the durable successor
	// survives and the retired predecessor name is gone.
	retireDir, pending := prepare(t)
	dirCalls := 0
	retireOps := realRetainOps()
	retireOps.sync = func(f *os.File) error {
		if f.Name() == retireDir {
			dirCalls++
			if dirCalls == 2 {
				return errors.New("injected retirement sync")
			}
		}
		return realOps.sync(f)
	}
	retireErr := retentionActionFixture(t, retireOps, expectedPublication).finalizeRetention(retireDir, pending)
	if retireErr == nil || retainReachedLeaf(retireErr) != dirSyncLeaf || dirCalls != 2 {
		t.Fatalf("pending retirement reached %q after %d dir syncs (%v), want %q",
			retainReachedLeaf(retireErr), dirCalls, retireErr, dirSyncLeaf)
	}
	assertSuccessor(t, retireDir)
	if _, err := os.Lstat(filepath.Join(retireDir, "terminal.json.part")); !os.IsNotExist(err) {
		t.Fatalf("retired predecessor still present: %v", err)
	}

	faultDir, pending := prepare(t)
	realOps = realRetainOps()
	unlinkCalls := 0
	err = retentionActionFixture(t, retainOps{
		write: realOps.write, sync: realOps.sync, renameAt: realOps.renameAt,
		exchange: realOps.exchange,
		unlinkAt: func(dirfd int, name string) error {
			unlinkCalls++
			return errors.New("injected unlink")
		},
	}, expectedPublication).finalizeRetention(faultDir, pending)
	if got := retainReachedLeaf(err); got != unlinkLeaf {
		t.Fatalf("unlink fault reached %q, want %q (%v)", got, unlinkLeaf, err)
	}
	if unlinkCalls != 1 {
		t.Fatalf("injected unlink was attempted %d times, want 1", unlinkCalls)
	}
	leaf, ok := lookupRetention(unlinkLeaf)
	if !ok || leaf.Decision != "retain" {
		t.Fatalf("unlink leaf = %+v, %v, want retain", leaf, ok)
	}
	part := filepath.Join(faultDir, "terminal.json.part")
	fi, err := os.Lstat(part)
	if err != nil {
		t.Fatalf("predecessor part: %v", err)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || !fi.Mode().IsRegular() ||
		fi.Mode().Perm() != 0600 || st.Nlink != 1 {
		t.Fatalf("predecessor part = %v nlink %d", fi.Mode(), st.Nlink)
	}
	predecessor, err := os.ReadFile(part)
	if err != nil {
		t.Fatal(err)
	}
	pred, err := decodeTerminal(predecessor, id, expectedPublication)
	if err != nil || pred.Generation != 0 || pred.State != "in_flight" || string(pred.Primary) != `"none"` {
		t.Fatalf("surviving predecessor = %+v, %v", pred, err)
	}
	assertSuccessor(t, faultDir)

	// A predecessor substituted after the exchange with another legal terminal
	// carrying the same generation and attempt is refused before any unlink.
	mismatchDir, pending := prepare(t)
	unlinkCalls = 0
	mismatchOps := realRetainOps()
	mismatchOps.exchange = func(od int, op string, nd int, np string) error {
		if err := realOps.exchange(od, op, nd, np); err != nil {
			return err
		}
		other := retainTerminal{Schema: retainSchema, Attempt: attempt, Generation: 0, State: "in_flight",
			Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "before",
			ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
			WorkState: "private_retained", EventCount: 0}
		return os.WriteFile(filepath.Join(mismatchDir, "terminal.json.part"), encodeJSON(other), 0600)
	}
	mismatchOps.unlinkAt = func(dirfd int, name string) error {
		unlinkCalls++
		return realOps.unlinkAt(dirfd, name)
	}
	mismatchErr := retentionActionFixture(t, mismatchOps, expectedPublication).finalizeRetention(mismatchDir, pending)
	if mismatchErr == nil || retainReachedLeaf(mismatchErr) != unlinkLeaf {
		t.Fatalf("substituted predecessor reached %q (%v), want %q", retainReachedLeaf(mismatchErr), mismatchErr, unlinkLeaf)
	}
	if unlinkCalls != 0 {
		t.Fatalf("substituted predecessor was unlinked %d times", unlinkCalls)
	}
	if _, err := os.Lstat(filepath.Join(mismatchDir, "terminal.json.part")); err != nil {
		t.Fatalf("substituted predecessor was removed: %v", err)
	}
	assertSuccessor(t, mismatchDir)

	// A successor substituted after its directory Sync is refused as a failed
	// replacement, and the proven predecessor is not retired.
	successorDir, pending := prepare(t)
	unlinkCalls = 0
	substituted := retainTerminal{Schema: retainSchema, Attempt: attempt, Generation: 1, State: "in_flight",
		Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "before",
		ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable",
		WorkState: "private_retained", EventCount: 2}
	successorOps := realRetainOps()
	successorOps.sync = func(f *os.File) error {
		if f.Name() != successorDir {
			return realOps.sync(f)
		}
		if err := realOps.sync(f); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(successorDir, "terminal.json"), encodeJSON(substituted), 0600)
	}
	successorOps.unlinkAt = func(dirfd int, name string) error {
		unlinkCalls++
		return realOps.unlinkAt(dirfd, name)
	}
	successorErr := retentionActionFixture(t, successorOps, expectedPublication).finalizeRetention(successorDir, pending)
	if successorErr == nil || retainReachedLeaf(successorErr) != renameLeaf {
		t.Fatalf("substituted successor reached %q (%v), want %q", retainReachedLeaf(successorErr), successorErr, renameLeaf)
	}
	if unlinkCalls != 0 {
		t.Fatalf("substituted successor retired its predecessor %d times", unlinkCalls)
	}
	if _, err := os.Lstat(filepath.Join(successorDir, "terminal.json.part")); err != nil {
		t.Fatalf("successor substitution removed the predecessor: %v", err)
	}
}

func retentionFailureFixture(t *testing.T, data json.RawMessage) retainFailure {
	t.Helper()
	var failure retainFailure
	if err := json.Unmarshal(data, &failure); err != nil {
		t.Fatal(err)
	}
	return failure
}

func TestBenchRetentionSourceView(t *testing.T) {
	for _, profile := range []string{"base", "Wanted"} {
		t.Run(profile, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "retained")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			identity := retentionIdentityFixture(strings.Repeat("a", 32))
			var relation json.RawMessage
			if profile == "Wanted" {
				identity.Protocol = retainWantedProtocol
				relation = json.RawMessage(`{"episode_id":"9223372036854775807","file_id":"2","kind":"coverage_link","mapping_revision":"3","part_id":"4","publication_receipt_id":"5","publication_receipt_sha256":"` +
					strings.Repeat("b", 64) + `","result_sha256":"` + strings.Repeat("c", 64) +
					`","result_state":"retained","selected_file_id":"6","selection_id":"7","selection_revision":"8","slot_id":"9","title_id":"10"}`)
			}
			expectedPublication := retentionExpectedFixture(t, identity)
			if err := retentionActionFixture(t, realRetainOps(), expectedPublication).initRetention(dir, identity); err != nil {
				t.Fatal(err)
			}
			// Only original source observations are fixtures; every retainer owner is real.
			source := retainSourceRecord{
				Failure: retainFailure{BoundaryID: "BC-RESOURCES:execution:parent_proc:io_start:io_file:read",
					Stage: "execution", Resource: "parent_proc", Emitter: "io_start", Predicate: "io_file",
					Check: "read", Reason: "read_failed"},
				Family: "observation", Outcome: "failed", Status: "not_observed",
				Observation: 9, Operation: 7, Completed: 3, OriginalExit: exitValue{Unavailable: true},
				ProducerExit: exitValue{Value: 2}, SinkExit: exitValue{Unavailable: true}}
			result := json.RawMessage(`{"schema":1,"representation":"inline","attempt_id":"01000000000000000000000000000000","exit":1,"exit_known":true,"timed_out":false,"timeout_known":true,"completion":"unknown"}`)
			occurrence := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source),
				Relation: relation, SourceResult: result}
			checkpoint := retainDiagnostic{Schema: 1, Attempt: identity.Attempt, Run: identity.Run,
				Image: identity.Image, Inputs: identity.Inputs, Protocol: identity.Protocol,
				Fixture: identity.Fixture, Build: identity.Build, State: "failed", Stage: "after",
				Operation: 19, Completed: 18, ChildExit: exitValue{Value: 7}, Failure: encodeJSON(source.Failure),
				OriginalSources: []json.RawMessage{encodeJSON(occurrence)}, SourcePrimary: 1}
			id, err := retentionActionFixture(t, realRetainOps(), expectedPublication).acceptDiagnostic(dir, encodeJSON(checkpoint), 7, nil)
			if err != nil || id != source.Failure.BoundaryID {
				t.Fatalf("source admission = %q, %v", id, err)
			}
			body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			event, order, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")), identity, expectedPublication)
			if err != nil || order != 1 || !event.OriginalExit.Unavailable ||
				event.ProducerExit != (exitValue{Value: 2}) || !event.SinkExit.Unavailable ||
				event.Observation != 9 || event.Operation != 7 || event.Completed != 3 ||
				!bytes.Equal(event.OriginalSource, encodeJSON(occurrence)) {
				t.Fatalf("source event = %+v, %v", event, err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(bytes.TrimSuffix(body, []byte("\n")), &fields); err != nil || len(fields) != 19 ||
				string(fields["original_exit"]) != `"unavailable"` || fields["status"] != nil {
				t.Fatalf("event arm = %s, %v", body, err)
			}
			for _, mutate := range []func(*retainEvent){
				func(e *retainEvent) { e.OriginalSource = nil },
				func(e *retainEvent) { e.OriginalExit = exitValue{Value: 1} },
				func(e *retainEvent) { e.Family = "child" },
				func(e *retainEvent) { e.Outcome = "unavailable" },
				func(e *retainEvent) { e.Observation++ },
				func(e *retainEvent) { e.Operation++ },
				func(e *retainEvent) { e.Completed++ },
				func(e *retainEvent) { e.ProducerExit = exitValue{Unavailable: true} },
				func(e *retainEvent) { e.SinkExit = exitValue{Value: 0} },
				func(e *retainEvent) { e.Reason = "different" },
				func(e *retainEvent) { e.Check = "status" },
			} {
				changed := event
				mutate(&changed)
				if _, _, err := decodeEvent(encodeJSON(changed), identity, expectedPublication); err == nil {
					t.Fatalf("source projection opposition accepted: %+v", changed)
				}
			}
			if err := retentionActionFixture(t, realRetainOps(), expectedPublication).appendRetention(dir, event, nil); err == nil {
				t.Fatal("ordinary event ingress accepted source arm")
			}
			if count, primary, stage, err := retentionActionFixture(t, realRetainOps(), expectedPublication).recountRetention(dir); err != nil ||
				count != 1 || primary != "1" || stage != "execution" {
				t.Fatalf("source recount = %d %s %s, %v", count, primary, stage, err)
			}
			before := append([]byte(nil), body...)
			for _, mutate := range []func(*retainDiagnostic){
				func(d *retainDiagnostic) { d.OriginalSources = nil },
				func(d *retainDiagnostic) {
					d.OriginalSources = []json.RawMessage{}
					d.SourcePrimary = 0
					d.Failure = json.RawMessage(`"none"`)
				},
				func(d *retainDiagnostic) { d.SourcePrimary = 0; d.Failure = json.RawMessage(`"none"`) },
				func(d *retainDiagnostic) { d.State = "complete" },
				func(d *retainDiagnostic) { d.Protocol = strings.Repeat("f", 64) },
			} {
				changed := checkpoint
				mutate(&changed)
				if _, err := retentionActionFixture(t, realRetainOps(), expectedPublication).acceptDiagnostic(dir, encodeJSON(changed), 7, nil); err == nil {
					t.Fatal("invalid or clearing checkpoint accepted")
				}
				after, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
				if err != nil || !bytes.Equal(after, before) {
					t.Fatalf("refusal changed committed source: %q, %v", after, err)
				}
			}
			terminal := retainTerminal{Schema: 1, Generation: 1, State: "failed",
				Primary: mapPrimary(identity.Attempt, 1), Cleanup: []json.RawMessage{mapPrimary(identity.Attempt, 1)},
				LastStage: "after", LastOperation: 19, ChildExit: exitValue{Value: 7},
				ArtifactState: "durable", WorkState: "private_retained", EventCount: 1}
			if err := retentionActionFixture(t, realRetainOps(), expectedPublication).finalizeRetention(dir, terminal); err != nil {
				t.Fatal(err)
			}
			store, err := retentionActionFixture(t, realRetainOps(), expectedPublication).openRetainStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			materialized, _, readErr := store.terminal()
			closeErr := store.close()
			if readErr != nil || closeErr != nil || materialized.ChildExit != (exitValue{Value: 7}) ||
				!bytes.Equal(materialized.Primary, encodeJSON(event)) ||
				len(materialized.Cleanup) != 1 || !bytes.Equal(materialized.Cleanup[0], encodeJSON(event)) {
				t.Fatalf("full terminal source materialization = %+v, %v, %v", materialized, readErr, closeErr)
			}
			wrongContext := identity
			if profile == "Wanted" {
				wrongContext.Protocol = strings.Repeat("c", 64)
			} else {
				wrongContext.Protocol = retainWantedProtocol
			}
			if _, _, err := decodeEvent(encodeJSON(event), wrongContext, retentionExpectedFixture(t, wrongContext)); err == nil {
				t.Fatal("source arm accepted wrong held profile")
			}
			if _, err := decodeTerminal(readTerminalBytes(t, dir), wrongContext, retentionExpectedFixture(t, wrongContext)); err == nil {
				t.Fatal("materialized terminal accepted wrong held profile")
			}
		})
	}
}

func TestBenchRetentionQFixedEnd(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		deadline, remaining, now int64
		start, allowance, end    uint64
		leaf                     string
	}{
		{"copy", 10000, 9000, 0, 0, 6000, 6000, ""},
		{"copy after metadata window", 10000, 9000, 600, 0, 6000, 6000, ""},
		{"original shorter cap", 10000, 400, 0, 0, 400, 400, ""},
		{"future source", 10000, 9000, 100, 200, 6000, 6200,
			"BD-QCONTROL:diagnostic:q_call:validate:operation:shape"},
		{"opposed allowance", 10000, 9000, 0, 0, 5000, 5000,
			"BD-QCONTROL:diagnostic:q_call:validate:operation:shape"},
		{"beyond source cap", 10000, 9000, 0, 0, 6000, 6001,
			"BD-QCONTROL:diagnostic:q_call:validate:operation:shape"},
		{"beyond original deadline", 5000, 9000, 0, 0, 6000, 5001,
			"BD-QCONTROL:diagnostic:q_call:validate:operation:shape"},
		{"beyond original parent cap", 10000, 9000, 3500, 3500, 6000, 9500,
			"BD-QCONTROL:diagnostic:q_call:validate:operation:shape"},
		{"already expired", 10000, 9000, 6000, 0, 6000, 6000,
			"BD-AUTHORITY:prepare:budget:check:original_lifetime:status"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := int64(0)
			budget, err := newRetainBudget(strconv.FormatInt(tc.deadline, 10), strconv.FormatInt(tc.remaining, 10),
				func() (int64, int64, error) { return now / 100, now % 100 * 10000000, nil })
			if err != nil {
				t.Fatal(err)
			}
			raw := fmt.Sprintf(`["qcall1","diagnostic","main","1",null,[%q,%q],["1","static","after_begin",[0,"closed"],%q,%q]]`,
				strings.Repeat("a", 64), strconv.FormatUint(tc.end, 10),
				strconv.FormatUint(tc.start, 10), strconv.FormatUint(tc.allowance, 10))
			call, err := decodeRetainQCall(raw)
			if err != nil {
				t.Fatal(err)
			}
			now = tc.now
			held := &retainHeldInput{}
			err = held.bindQCall(call, budget, 6000, true)
			if tc.leaf != "" {
				if err == nil || retainReachedLeaf(err) != tc.leaf {
					t.Fatalf("original endpoint refusal = %v, want %s", err, tc.leaf)
				}
				return
			}
			if err != nil || held.budget != budget || held.qCall.raw != raw || !held.qPipeline ||
				budget.deadline != tc.deadline || budget.cap != tc.remaining || budget.end != int64(tc.end) {
				t.Fatalf("original endpoint replaced: %+v, %v", budget, err)
			}
			if err := held.releaseReady(budget); err != nil {
				t.Fatalf("healthy full copy inherited metadata-only cutoff: %v", err)
			}
			if err := held.bindQCall(call, budget, 6000, true); retainReachedLeaf(err) !=
				"BD-QCONTROL:diagnostic:q_call:validate:operation:shape" {
				t.Fatalf("original action rebound: %v", err)
			}
			now = int64(tc.end)
			output := &retentionOutput{}
			_, err = (retainAdmittedWriter{held, budget, output}).Write([]byte("late"))
			if !errors.Is(err, errRetainDeadline) || output.writes != 0 || output.closes != 0 ||
				held.disposition() != retainHeldUntilExit || budget.end != int64(tc.end) || held.qCall.raw != raw {
				t.Fatalf("fixed END renewed or late report admitted: %v, writes=%d", err, output.writes)
			}
		})
	}
}

func TestBenchRetentionRecountLeaves(t *testing.T) {
	id := retentionIdentityFixture(strings.Repeat("1", 32))
	expected := retentionExpectedFixture(t, id)
	for _, tc := range []struct {
		name, leaf string
		data       []byte
		cause      error
	}{
		{"over-cap prefix", "BD-QRECOUNT:retention:events:validate:committed_bytes:bounds",
			bytes.Repeat([]byte("x"), retainMaxEventsBytes+1), errRetainCap},
		{"malformed committed", "BD-QRECOUNT:retention:events:validate:committed_prefix:shape",
			[]byte("{}\n"), errRetainSourceShape},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "retained")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			held := retentionActionFixture(t, realRetainOps(), expected)
			if err := held.initRetention(dir, id); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			count, primary, stage, err := held.recountRetention(dir)
			if count != 0 || primary != "" || stage != "" ||
				retainReachedLeaf(err) != tc.leaf || !errors.Is(err, tc.cause) {
				t.Fatalf("recount = %d %q %q %v, want %s", count, primary, stage, err, tc.leaf)
			}
		})
	}
}

func TestBenchRetentionJournalStream(t *testing.T) {
	id := retentionIdentityFixture(strings.Repeat("1", 32))
	expected := retentionExpectedFixture(t, id)
	line := func(sequence int64) []byte {
		event := retainEvent{Schema: 1, Attempt: id.Attempt, Seq: sequence,
			BoundaryID: "BD-STORAGE:before:work:df:backing:read",
			Stage:      "before", Resource: "work", Emitter: "df", Predicate: "backing", Check: "read",
			Family: "observation", Outcome: "unavailable", Reason: "df_read_failed",
			OriginalExit: exitValue{Value: 1}, ProducerExit: exitValue{Unavailable: true},
			SinkExit: exitValue{Unavailable: true}}
		return append(encodeJSON(event), '\n')
	}
	countOverflow := []byte("{}\n")
	for sequence := int64(1); sequence <= 256; sequence++ {
		countOverflow = append(countOverflow, line(sequence)...)
	}
	for _, tc := range []struct {
		name  string
		data  []byte
		count int64
		torn  bool
		fault string
		want  error
	}{
		{"empty", nil, 0, false, "", nil},
		{"committed", append(line(1), line(2)...), 2, false, "", nil},
		{"torn", append(line(1), []byte(`{"schema":1`)...), 1, true, "", nil},
		{"large torn suffix", append(line(1), bytes.Repeat([]byte("x"), 16385)...), 1, true, "", nil},
		{"malformed committed", []byte("{}\n"), 0, false, "", errRetainSourceShape},
		{"count precedes malformed", countOverflow, 0, false, "", errRetainCap},
		{"overlong committed", append(bytes.Repeat([]byte("x"), 2048), '\n'), 0, false, "", errRetainCap},
		{"journal overflow", bytes.Repeat([]byte("x"), 262145), 0, false, "", errRetainCap},
		{"read precedes malformed", []byte("{}\n"), 0, false, "read", syscall.EIO},
		{"Close precedes malformed", []byte("{}\n"), 0, false, "close", syscall.EIO},
		{"no progress", line(1), 0, false, "zero", io.ErrNoProgress},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "retained")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			ops := realRetainOps()
			if err := retentionActionFixture(t, ops, expected).initRetention(dir, id); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), tc.data, 0600); err != nil {
				t.Fatal(err)
			}
			reads, closes, largest := 0, 0, 0
			ops.read = func(f *os.File, data []byte) (int, error) {
				if f.Name() == "events.jsonl" {
					reads++
					largest = max(largest, len(data))
					if tc.fault == "zero" {
						return 0, nil
					}
				}
				n, err := f.Read(data)
				if f.Name() == "events.jsonl" && tc.fault == "read" {
					return n, errors.Join(err, syscall.EIO)
				}
				return n, err
			}
			ops.close = func(f *os.File) error {
				err := f.Close()
				if f.Name() == "events.jsonl" {
					closes++
					if tc.fault == "close" && closes == 2 {
						return errors.Join(err, syscall.EIO)
					}
				}
				return err
			}
			store, err := retentionActionFixture(t, ops, expected).openRetainStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			visited := int64(0)
			journal, err := store.walkEvents(func(event retainEvent) {
				visited++
				if event.Seq != visited {
					t.Errorf("visitor order = %d, want %d", event.Seq, visited)
				}
			})
			closeErr := store.close()
			if closeErr != nil || reads == 0 || largest > 8192 || closes != 2 {
				t.Fatalf("stream transport = reads%d/request%d/closes%d, root=%v", reads, largest, closes, closeErr)
			}
			if tc.want != nil {
				if !errors.Is(err, tc.want) || tc.want == syscall.EIO && errors.Is(err, errRetainSourceShape) {
					t.Fatalf("stream refusal = %v, want %v", err, tc.want)
				}
				if tc.fault == "zero" && reads != 1 {
					t.Fatalf("no-progress read retried %d times", reads)
				}
				return
			}
			if err != nil || journal.count != tc.count || visited != tc.count || journal.incomplete != tc.torn ||
				journal.bytes != int64(len(tc.data)) || journal.sourceCount != 0 {
				t.Fatalf("stream result = %+v, visits=%d, %v", journal, visited, err)
			}
			wantPrimary, wantStage := int64(0), "prepare"
			if tc.count != 0 {
				wantPrimary, wantStage = 1, "before"
			}
			if journal.primary != wantPrimary || journal.stage != wantStage {
				t.Fatalf("stream projection = primary%d/stage%s", journal.primary, journal.stage)
			}
		})
	}
}

func TestBenchRetentionLaunchWaitKeepsAwaitedError(t *testing.T) {
	for _, failStart := range []bool{true, false} {
		t.Run(strconv.FormatBool(failStart), func(t *testing.T) {
			err := launchWaitAwaitError(t, failStart)
			if !errors.Is(err, errRetainDeadline) {
				t.Fatalf("launch wait = %v, want awaited deadline", err)
			}
		})
	}
}

// launchWaitAwaitError reaches one retainLaunchRunner wait return while its await is still pending.
func launchWaitAwaitError(t *testing.T, failStart bool) error {
	t.Helper()
	t.Cleanup(func() {
		_, _, _ = syscall.Syscall6(syscall.SYS_PRCTL, 36, 0, 0, 0, 0, 0)
	})
	budget, err := newRetainBudget("5", "5", func() (int64, int64, error) { return 0, 0, nil })
	if err != nil {
		t.Fatal(err)
	}
	block := make(chan struct{})
	var diagnosticW *os.File
	created := 0
	writes := 0
	ops := realRetainOps()
	ops.pipe = func() (*os.File, *os.File, error) {
		reader, writer, err := os.Pipe()
		if err != nil {
			return nil, nil, err
		}
		created++
		if created == 3 {
			diagnosticW = writer
		}
		return reader, writer, nil
	}
	ops.readDeadline = func(*os.File, time.Time) error { return nil }
	ops.writeDeadline = func(*os.File, time.Time) error { return nil }
	ops.close = func(f *os.File) error {
		if failStart && diagnosticW != nil && f == diagnosticW {
			return nil
		}
		return f.Close()
	}
	ops.write = func(f *os.File, p []byte) (int, error) {
		writes++
		if !failStart && writes > 1 {
			<-block
			return 0, errors.New("stdin held")
		}
		return f.Write(p)
	}
	if failStart {
		ops.startClient = func(*exec.Cmd) (int, error) {
			return 0, errors.New("spawn held")
		}
	}
	h := &retainHeldInput{ops: ops, owner: retainOwnerInput{launch: retainLaunch{
		purpose: "prepare", raw: "launch-raw"}}}
	if !failStart {
		script, err := os.CreateTemp(t.TempDir(), "exit")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := script.WriteString("exit 0\n"); err != nil {
			t.Fatal(err)
		}
		h.files[12] = script
		for i := range h.files[:12] {
			f, err := os.Open("/dev/null")
			if err != nil {
				t.Fatal(err)
			}
			h.files[i] = f
		}
		checker, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		h.checker = checker
	}
	t.Cleanup(func() {
		// The held path leaves runner action goroutines pending until process
		// exit. Release the blockers this test owns and let those actions finish
		// before reading or closing the pipes they also close.
		close(block)
		if diagnosticW != nil {
			_ = diagnosticW.Close()
		}
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for phase := range h.actions {
			operation := &h.actions[phase]
			if !operation.pending || operation.done == nil {
				continue
			}
			select {
			case operation.result = <-operation.done:
				operation.pending = false
			case <-deadline.C:
				t.Errorf("runner action %d stayed pending after release", phase)
				return
			}
		}
		for _, pipe := range h.pipes {
			if pipe == nil {
				continue
			}
			if pipe.read.file != nil {
				_ = pipe.read.file.Close()
			}
			if pipe.write.file != nil {
				_ = pipe.write.file.Close()
			}
		}
	})
	_, err = retainLaunchRunner(h, budget, "5", "5", []string{"exit"}, nil, io.Discard, io.Discard)
	return err
}

func TestBenchRetentionStoreExpiryOwnership(t *testing.T) {
	for _, tc := range []struct {
		step                         string
		reads, writes, syncs, closes int
		complete, fileHeld           bool
	}{
		{"read healthy", 2, 0, 0, 3, true, false},
		{"read", 1, 0, 0, 1, false, true},
		{"write healthy", 0, 1, 1, 3, true, false},
		{"write", 0, 1, 0, 0, false, true},
		{"sync", 0, 1, 1, 0, false, true},
		{"close", 0, 1, 1, 1, false, false},
	} {
		t.Run(tc.step, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "retained")
			if err := os.Mkdir(dir, 0700); err != nil {
				t.Fatal(err)
			}
			id := retentionIdentityFixture(strings.Repeat("1", 32))
			expected := retentionExpectedFixture(t, id)
			realOps := realRetainOps()
			if err := retentionActionFixture(t, realOps, expected).initRetention(dir, id); err != nil {
				t.Fatal(err)
			}
			now := int64(0)
			budget, err := newRetainBudget("100", "100", func() (int64, int64, error) { return now, 0, nil })
			if err != nil {
				t.Fatal(err)
			}
			reads, writes, syncs, closes := 0, 0, 0, 0
			ops := realOps
			ops.read = func(f *os.File, data []byte) (int, error) {
				reads++
				n, err := f.Read(data)
				if tc.step == "read" {
					now = 1
				}
				return n, err
			}
			ops.write = func(f *os.File, data []byte) (int, error) {
				writes++
				n, err := f.Write(data)
				if tc.step == "write" {
					now = 1
				}
				return n, err
			}
			ops.sync = func(f *os.File) error {
				syncs++
				err := realOps.sync(f)
				if tc.step == "sync" {
					now = 1
				}
				return err
			}
			ops.close = func(f *os.File) error {
				closes++
				err := f.Close()
				if tc.step == "close" && f.Name() == "terminal.json.part" {
					now = 1
				}
				return err
			}
			held := &retainHeldInput{ops: ops, budget: budget,
				owner: retainOwnerInput{expected: expected, context: expected.context}}
			store, err := held.openRetainStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if held.storeFile != nil {
					if err := held.storeFile.Close(); err != nil {
						t.Errorf("fixture artifact teardown: %v", err)
					}
				}
				if store.f != nil {
					if err := store.f.Close(); err != nil {
						t.Errorf("fixture root teardown: %v", err)
					}
				}
			})
			if strings.HasPrefix(tc.step, "read") {
				_, err = store.read("identity.json", retainMaxIdentity)
			} else {
				err = store.create("terminal.json.part", []byte("original"), retainLeaves{
					write: "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write",
					sync:  "BD-RETAIN-SYNC:retention:terminal:sync:private_part:sync"})
			}
			err = errors.Join(err, store.close())
			if tc.complete {
				if err != nil || held.disposition() != retainSettled || store.f != nil || held.storeFile != nil {
					t.Fatalf("healthy original did not settle: %v", err)
				}
			} else {
				if !errors.Is(err, errRetainDeadline) || held.disposition() != retainHeldUntilExit ||
					held.store != store || store.f == nil || (held.storeFile != nil) != tc.fileHeld {
					t.Fatalf("expiry discarded original owner: %v, file=%v root=%v",
						err, held.storeFile != nil, store.f != nil)
				}
				if _, err := store.f.Stat(); err != nil {
					t.Fatalf("original root released after expiry: %v", err)
				}
				if held.storeFile != nil {
					if _, err := held.storeFile.Stat(); err != nil {
						t.Fatalf("original artifact released after expiry: %v", err)
					}
				}
				before := closes
				if err := held.close(budget); !errors.Is(err, errRetainDeadline) || closes != before {
					t.Fatalf("common release crossed frozen endpoint: %v, closes=%d", err, closes)
				}
			}
			if reads != tc.reads || writes != tc.writes || syncs != tc.syncs || closes != tc.closes {
				t.Fatalf("original primitive results = %d/%d/%d/%d; want %d/%d/%d/%d",
					reads, writes, syncs, closes, tc.reads, tc.writes, tc.syncs, tc.closes)
			}
			if !strings.HasPrefix(tc.step, "read") {
				data, err := os.ReadFile(filepath.Join(dir, "terminal.json.part"))
				if err != nil || string(data) != "original" {
					t.Fatalf("admitted original bytes lost: %q, %v", data, err)
				}
			}
		})
	}
}

func TestBenchRetentionFinalOutputAdmission(t *testing.T) {
	for _, operation := range []string{"failure report", "owned output"} {
		t.Run(operation, func(t *testing.T) {
			now := int64(0)
			budget, err := newRetainBudget("100", "100", func() (int64, int64, error) { return now, 0, nil })
			if err != nil {
				t.Fatal(err)
			}
			output := &retentionOutput{advance: func() { now = 1 }}
			held := &retainHeldInput{stdout: output, stderr: output}
			first := "BD-AUTHORITY:prepare:context:validate:original_record:shape"
			second := "BD-AUTHORITY:prepare:context:validate:actual_binding:identity"
			switch operation {
			case "failure report":
				err = reportRetainFailure(retainAdmittedWriter{held, budget, output},
					errors.Join(retainLeaf(first, errRetainIdentity), retainLeaf(second, errRetainIdentity)))
				if output.String() != "retention: "+first+"\n" {
					t.Fatalf("already-admitted prefix changed or second report admitted: %q", output.String())
				}
			case "owned output":
				err = retainCheckedOutput(held, budget, output, []byte("original"),
					"BD-AUTHORITY:prepare:owner_input:write:validated_record:write",
					"BD-AUTHORITY:prepare:owner_input:close:validated_record:status")
				if output.String() != "original" {
					t.Fatalf("already-admitted output changed: %q", output.String())
				}
			}
			if !errors.Is(err, errRetainDeadline) || output.writes != 1 || output.closes != 0 ||
				!held.frozen.Load() || held.disposition() != retainHeldUntilExit {
				t.Fatalf("late output admitted further work or released ownership: %v, writes=%d closes=%d frozen=%v",
					err, output.writes, output.closes, held.frozen.Load())
			}
		})
	}
	t.Run("frozen finish does not write stderr", func(t *testing.T) {
		if os.Getenv("BOXSET_FROZEN_FINISH") == "1" {
			budget, err := newRetainBudget("100", "100", func() (int64, int64, error) { return 0, 0, nil })
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(2)
			}
			held := &retainHeldInput{stderr: os.Stderr}
			held.frozen.Store(true)
			failure := retainLeaf("BD-AUTHORITY:prepare:budget:check:original_lifetime:status", errRetainDeadline)
			os.Exit(held.finish(retainHeldUntilExit, budget, failure))
		}
		cmd := exec.Command(os.Args[0], "-test.run", "TestBenchRetentionFinalOutputAdmission/frozen_finish", "-test.v")
		cmd.Env = append(os.Environ(), "BOXSET_FROZEN_FINISH=1")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		err := cmd.Run()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 || stderr.Len() != 0 {
			t.Fatalf("frozen finish wrote stderr or changed status: %v %q", err, stderr.String())
		}
	})
	t.Run("expired before encoded output", func(t *testing.T) {
		now := int64(0)
		budget, err := newRetainBudget("100", "100", func() (int64, int64, error) { return now, 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		output := &retentionOutput{}
		held := &retainHeldInput{stdout: output}
		now = 1
		err = retainCheckedOutput(held, budget, output, []byte("encoded"),
			"BD-AUTHORITY:prepare:owner_input:write:validated_record:write",
			"BD-AUTHORITY:prepare:owner_input:close:validated_record:status")
		if !errors.Is(err, errRetainDeadline) || output.writes != 0 || output.closes != 0 || !held.frozen.Load() {
			t.Fatalf("expired original output admitted primitive: %v, writes=%d closes=%d", err, output.writes, output.closes)
		}
	})
}

func TestBenchRetentionQBound(t *testing.T) {
	r, wi, envelope, slots, q, joint := retainBaseWantedAccount()
	if r != 303104 || wi != 16384 || envelope != 8192 || slots != 548903 || q != 557095 || joint != 876583 {
		t.Fatalf("base/Wanted account = R%d Wi%d E%d K%d Q%d J%d", r, wi, envelope, slots, q, joint)
	}
	limit := func(h *retainHeldInput) int64 { return h.owner.expected.qSlotLimit(9) }
	leaf := func(err error) string { return retainReachedLeaf(err) }
	t.Run("positive slot", func(t *testing.T) {
		h, budget, _ := retentionQFixture(t)
		body := []byte("ab")
		if err := h.writeQRecord(9, limit(h), body, budget); err != nil {
			t.Fatal(err)
		}
		got, err := h.readQRecord(9, limit(h), budget)
		if err != nil || string(got) != "ab" {
			t.Fatalf("bounded slot = %q, %v", got, err)
		}
	})
	faults := []struct {
		name, want string
		run        func(t *testing.T, h *retainHeldInput, budget *retainBudget)
	}{
		{"lock", "BD-QCONTROL:diagnostic:control_slots:lock:sole_writer:status",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				held, err := os.OpenFile(filepath.Join(h.qPath, "dseen"), os.O_RDWR, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = held.Close() }() // lease cleanup
				if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
					t.Fatal(err)
				}
				_, err = h.openQWriter(9, limit(h), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:lock:sole_writer:status" {
					t.Fatal(err)
				}
			}},
		{"open", "BD-QCONTROL:diagnostic:control_slots:open:rooted_slot:read",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				h.ops.openAt = func(int, string, int, os.FileMode) (*os.File, error) {
					return nil, syscall.EACCES
				}
				_, err := h.openQWriter(9, limit(h), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:open:rooted_slot:read" || !errors.Is(err, syscall.EACCES) {
					t.Fatal(err)
				}
			}},
		{"identity", "BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				h.ops.fstat = func(fd int, value *syscall.Stat_t) error {
					if err := syscall.Fstat(fd, value); err != nil {
						return err
					}
					value.Mode = syscall.S_IFREG | 0644
					return nil
				}
				_, err := h.openQWriter(9, limit(h), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:validate:fixed_inventory:identity" {
					t.Fatal(err)
				}
			}},
		{"read", "BD-QCONTROL:diagnostic:control_slots:read:bounded_input:read",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				if err := h.writeQRecord(9, limit(h), []byte("ab"), budget); err != nil {
					t.Fatal(err)
				}
				h.ops.pread = func(int, []byte, int64) (int, error) { return 0, syscall.EIO }
				_, err := h.readQRecord(9, limit(h), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:read:bounded_input:read" || !errors.Is(err, syscall.EIO) {
					t.Fatal(err)
				}
			}},
		{"bounds", "BD-QCONTROL:diagnostic:control_slots:validate:retained_bytes:bounds",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				err := h.writeQRecord(9, limit(h), bytes.Repeat([]byte("a"), int(limit(h))+1), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:validate:retained_bytes:bounds" || !errors.Is(err, errRetainCap) {
					t.Fatal(err)
				}
				h.ops = realRetainOps()
				if err := h.writeQRecord(9, limit(h), []byte("ab"), budget); err != nil {
					t.Fatalf("bounds refusal erased the slot: %v", err)
				}
			}},
		{"write", "BD-QCONTROL:diagnostic:control_slots:write:complete_record:write",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				h.ops.write = func(file *os.File, data []byte) (int, error) {
					n, err := file.Write(data[:1])
					if err != nil {
						return n, err
					}
					return n, syscall.EIO
				}
				err := h.writeQRecord(9, limit(h), []byte("ab"), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:write:complete_record:write" || !errors.Is(err, syscall.EIO) {
					t.Fatal(err)
				}
			}},
		{"close", "BD-QCONTROL:diagnostic:control_slots:close:written_slot:status",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				if _, err := h.openQWriter(9, limit(h), budget); err != nil {
					t.Fatal(err)
				}
				h.ops.close = func(file *os.File) error { return errors.Join(file.Close(), syscall.EIO) }
				err := h.closeQWriter(9)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:close:written_slot:status" || !errors.Is(err, syscall.EIO) {
					t.Fatal(err)
				}
			}},
		{"reuse", "BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status",
			func(t *testing.T, h *retainHeldInput, budget *retainBudget) {
				if _, err := h.openQWriter(9, limit(h), budget); err != nil {
					t.Fatal(err)
				}
				_, err := h.openQWriter(9, limit(h), budget)
				if leaf(err) != "BD-QCONTROL:diagnostic:control_slots:reuse:joined_generation:status" {
					t.Fatal(err)
				}
			}},
	}
	if len(faults) != 8 {
		t.Fatalf("control-slot faults = %d, want 8", len(faults))
	}
	for _, tc := range faults {
		t.Run(tc.name, func(t *testing.T) {
			h, budget, _ := retentionQFixture(t)
			tc.run(t, h, budget)
		})
	}
}

func TestBenchRetentionRecount(t *testing.T) {
	id := retentionIdentityFixture(strings.Repeat("1", 32))
	expected := retentionExpectedFixture(t, id)
	line := func(sequence int64) []byte {
		return append(encodeJSON(retainEvent{Schema: 1, Attempt: id.Attempt, Seq: sequence,
			BoundaryID: "BD-STORAGE:before:work:df:backing:read",
			Stage:      "before", Resource: "work", Emitter: "df", Predicate: "backing", Check: "read",
			Family: "observation", Outcome: "unavailable", Reason: "df_read_failed",
			OriginalExit: exitValue{Value: 1}, ProducerExit: exitValue{Unavailable: true},
			SinkExit: exitValue{Unavailable: true}}), '\n')
	}
	prepare := func(t *testing.T, data []byte) (string, *retainHeldInput) {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "retained")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		held := retentionActionFixture(t, realRetainOps(), expected)
		if err := held.initRetention(dir, id); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "events.jsonl"), data, 0600); err != nil {
			t.Fatal(err)
		}
		return dir, held
	}
	t.Run("committed prefix stays in place", func(t *testing.T) {
		body := append(append([]byte(nil), line(1)...), line(2)...)
		dir, held := prepare(t, body)
		before, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		count, primary, stage, err := held.recountRetention(dir)
		after, readErr := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil || readErr != nil || count != 2 || primary != "1" || stage != "before" || !bytes.Equal(before, after) {
			t.Fatalf("recount = %d %q %q %v, bytes changed=%v", count, primary, stage, err, !bytes.Equal(before, after))
		}
	})
	for _, tc := range []struct {
		name, leaf string
		data       []byte
		cause      error
		read       bool
	}{
		{"read", "BD-QRECOUNT:retention:events:read:bounded_prefix:read", line(1), syscall.EIO, true},
		{"shape", "BD-QRECOUNT:retention:events:validate:committed_prefix:shape", []byte("{}\n"), errRetainSourceShape, false},
		{"bounds", "BD-QRECOUNT:retention:events:validate:committed_bytes:bounds",
			bytes.Repeat([]byte("x"), retainMaxEventsBytes+1), errRetainCap, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, held := prepare(t, tc.data)
			before, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if err != nil {
				t.Fatal(err)
			}
			if tc.read {
				held.ops.read = func(f *os.File, data []byte) (int, error) {
					if f.Name() == "events.jsonl" {
						return 0, syscall.EIO
					}
					return f.Read(data)
				}
			}
			count, primary, stage, err := held.recountRetention(dir)
			after, readErr := os.ReadFile(filepath.Join(dir, "events.jsonl"))
			if count != 0 || primary != "" || stage != "" || retainReachedLeaf(err) != tc.leaf ||
				!errors.Is(err, tc.cause) || readErr != nil || !bytes.Equal(before, after) {
				t.Fatalf("recount = %d %q %q %v, want %s", count, primary, stage, err, tc.leaf)
			}
		})
	}
}

type retentionOutput struct {
	bytes.Buffer
	fault          string
	writes, closes int
	advance        func()
}

func (output *retentionOutput) Write(data []byte) (int, error) {
	output.writes++
	if output.advance != nil {
		output.advance()
	}
	if output.fault == "write" || output.fault == "write_close" {
		return 0, syscall.EIO
	}
	if output.fault == "nonprogress" {
		return 0, nil
	}
	if output.fault == "short" {
		return output.Buffer.Write(data[:1])
	}
	return output.Buffer.Write(data)
}

func (output *retentionOutput) Close() error {
	output.closes++
	if output.fault == "close" || output.fault == "write_close" {
		return syscall.ENOSPC
	}
	return nil
}

// TestLibraryRetention consumes one actual Library native stage-read source
// record through the sole validator/encoder: ten-member source, seven-key
// nested failure, occurrence with the eight-member inline result, the
// nineteen-member event and the thirteen-member terminal. The bare seven-key
// failure as a source report and a legal-ID alias both refuse, and a
// duplicate cleanup sequence refuses the terminal.
func TestLibraryRetention(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "retained")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	identity := retentionIdentityFixture(strings.Repeat("a", 32))
	expected := retentionExpectedFixture(t, identity)
	if err := retentionActionFixture(t, realRetainOps(), expected).initRetention(dir, identity); err != nil {
		t.Fatal(err)
	}
	leaf, ok := lookupRetention("BC-LR:execution:native_stage:library_reader:stream:read")
	if !ok || leaf.Decision != "access" || leaf.Family != "BC-LR" {
		t.Fatalf("stage_read leaf = %+v, %v", leaf, ok)
	}
	source := retainSourceRecord{
		Failure: retainFailure{BoundaryID: "BC-LR:execution:native_stage:library_reader:stream:read",
			Stage: "execution", Resource: "native_stage", Emitter: "library_reader",
			Predicate: "stream", Check: "read", Reason: "native_stage_read"},
		Family: "child", Outcome: "failed", Status: "native_stage_read",
		Observation: 1, Operation: 1, Completed: 1,
		OriginalExit: exitValue{Unavailable: true}, ProducerExit: exitValue{Unavailable: true},
		SinkExit: exitValue{Unavailable: true}}
	result := json.RawMessage(`{"schema":1,"representation":"inline","attempt_id":"` +
		strings.Repeat("a", 32) + `","exit":1,"exit_known":true,"timed_out":false,"timeout_known":true,"completion":"tree_quiescent"}`)
	occurrence := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source), SourceResult: result}
	// Same-bytes link: these are the exact bytes the native CLI writes to
	// stderr for this fault (asserted byte-for-byte in TestLibraryStageCLI).
	wantSource := `{"failure":{"boundary_id":"BC-LR:execution:native_stage:library_reader:stream:read","stage":"execution","resource":"native_stage","emitter":"library_reader","predicate":"stream","check":"read","reason":"native_stage_read"},"family":"child","outcome":"failed","status":"native_stage_read","observation":1,"operation":1,"completed":1,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}`
	if string(occurrence.Source) != wantSource {
		t.Fatalf("source bytes drifted:\n got %s\nwant %s", occurrence.Source, wantSource)
	}
	countKeys := func(data []byte) int {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return len(m)
	}
	if countKeys(occurrence.Source) != 10 {
		t.Fatalf("source keys = %d, want 10", countKeys(occurrence.Source))
	}
	var failureOnly map[string]json.RawMessage
	if err := json.Unmarshal(occurrence.Source, &failureOnly); err != nil {
		t.Fatal(err)
	}
	var failureFields map[string]json.RawMessage
	if err := json.Unmarshal(failureOnly["failure"], &failureFields); err != nil {
		t.Fatal(err)
	}
	if len(failureFields) != 7 {
		t.Fatalf("failure keys = %d, want 7", len(failureFields))
	}
	if countKeys(occurrence.SourceResult) != 8 {
		t.Fatalf("source_result keys = %d, want 8", countKeys(occurrence.SourceResult))
	}
	if _, _, err := decodeRetainSourceOccurrence(encodeJSON(occurrence), identity, expected); err != nil {
		t.Fatalf("occurrence refused: %v", err)
	}
	bare := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source.Failure), SourceResult: result}
	if _, _, err := decodeRetainSourceOccurrence(encodeJSON(bare), identity, expected); err == nil {
		t.Fatal("bare seven-key source report accepted")
	}
	alias := source
	alias.Failure.BoundaryID = "BC-LR:prepare:native_inputs:library_reader:inventory:case"
	alias.Failure.Stage = "prepare"
	alias.Failure.Resource = "native_inputs"
	alias.Failure.Predicate = "inventory"
	alias.Failure.Check = "visit"
	alias.Failure.Reason = "native_input_case"
	aliasOccurrence := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(alias), SourceResult: result}
	if _, _, err := decodeRetainSourceOccurrence(encodeJSON(aliasOccurrence), identity, expected); err == nil {
		t.Fatal("legal-ID alias accepted")
	}
	checkpoint := retainDiagnostic{Schema: 1, Attempt: identity.Attempt, Run: identity.Run,
		Image: identity.Image, Inputs: identity.Inputs, Protocol: identity.Protocol,
		Fixture: identity.Fixture, Build: identity.Build, State: "failed", Stage: "after",
		Operation: 1, Completed: 1, ChildExit: exitValue{Value: 7}, Failure: encodeJSON(source.Failure),
		OriginalSources: []json.RawMessage{encodeJSON(occurrence)}, SourcePrimary: 1}
	id, err := retentionActionFixture(t, realRetainOps(), expected).acceptDiagnostic(dir, encodeJSON(checkpoint), 7, nil)
	if err != nil || id != source.Failure.BoundaryID {
		t.Fatalf("source admission = %q, %v", id, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	event, order, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")), identity, expected)
	if err != nil || order != 1 || countKeys(bytes.TrimSuffix(body, []byte("\n"))) != 19 ||
		event.BoundaryID != source.Failure.BoundaryID || !event.OriginalExit.Unavailable {
		t.Fatalf("source event = %+v, %v", event, err)
	}
	terminal := retainTerminal{Schema: 1, Generation: 1, State: "failed",
		Primary: mapPrimary(identity.Attempt, 1), Cleanup: []json.RawMessage{mapPrimary(identity.Attempt, 1)},
		LastStage: "after", LastOperation: 1, ChildExit: exitValue{Value: 7},
		ArtifactState: "durable", WorkState: "private_retained", EventCount: 1}
	if err := retentionActionFixture(t, realRetainOps(), expected).finalizeRetention(dir, terminal); err != nil {
		t.Fatal(err)
	}
	store, err := retentionActionFixture(t, realRetainOps(), expected).openRetainStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	materialized, _, readErr := store.terminal()
	closeErr := store.close()
	if readErr != nil || closeErr != nil || materialized.ChildExit != (exitValue{Value: 7}) ||
		!bytes.Equal(materialized.Primary, encodeJSON(event)) {
		t.Fatalf("terminal reopen = %+v, %v, %v", materialized, readErr, closeErr)
	}
	dupTerminal := terminal
	dupTerminal.Cleanup = []json.RawMessage{mapPrimary(identity.Attempt, 1), mapPrimary(identity.Attempt, 1)}
	if _, err := decodeTerminal(encodeJSON(dupTerminal), identity, expected); err == nil {
		t.Fatal("duplicate cleanup sequence accepted")
	}
	// Failed cleanup: the refused terminal changes nothing; the finalized
	// terminal reopens intact from the store.
	store2, err := retentionActionFixture(t, realRetainOps(), expected).openRetainStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, _, readErr := store2.terminal()
	closeErr = store2.close()
	if readErr != nil || closeErr != nil || !bytes.Equal(again.Primary, encodeJSON(event)) || again.ChildExit != (exitValue{Value: 7}) {
		t.Fatalf("reopen after failed cleanup = %+v, %v, %v", again, readErr, closeErr)
	}
	scratch := filepath.Join(dir, "scratch.tmp")
	if err := os.WriteFile(scratch, []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
	keep, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil || countKeys(bytes.TrimSuffix(keep, []byte("\n"))) != 19 {
		t.Fatalf("retained event after cleanup = %v", err)
	}
	// Successful cleanup of unrelated work: the retained event and terminal
	// still reopen.
	store3, err := retentionActionFixture(t, realRetainOps(), expected).openRetainStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, _, readErr = store3.terminal()
	closeErr = store3.close()
	if readErr != nil || closeErr != nil || !bytes.Equal(again.Primary, encodeJSON(event)) {
		t.Fatalf("reopen after successful cleanup = %+v, %v, %v", again, readErr, closeErr)
	}
}

type wantedResultOwner struct{ boundary string }

func (o wantedResultOwner) DiagnosticResult() (int, bool, bool, bool) { return 7, true, false, true }
func (o wantedResultOwner) DiagnosticBoundary() string                { return o.boundary }

type wantedPairedResult struct{ wantedResultOwner }

func (wantedPairedResult) Error() string { return "paired result" }

// TestSeriesWantedRetention drives one actual Wanted source record through
// the sole retainer under the fixed Wanted protocol: occurrence with each
// of the four relation arms, an inline result supplied by the original
// owner, legal-ID collision mutants refused, and cleanup survival with the
// terminal reopening intact.
func TestSeriesWantedRetention(t *testing.T) {
	attempt := strings.Repeat("a", 32)
	identity := retentionIdentityFixture(attempt)
	identity.Protocol = retainWantedProtocol
	expected := retentionExpectedFixture(t, identity)
	leafID := "BC-WANTED:execution:coverage:validate:receipt:identity"
	leaf, ok := lookupRetention(leafID)
	if !ok || leaf.Decision != "identity" || leaf.Family != "BC-WANTED" {
		t.Fatalf("wanted leaf = %+v, %v", leaf, ok)
	}
	if len(retentionWantedTable) != retainWantedLeaves {
		t.Fatalf("wanted partition = %d, want %d", len(retentionWantedTable), retainWantedLeaves)
	}
	source := retainSourceRecord{
		Failure: retainFailure{BoundaryID: leafID, Stage: "execution", Resource: "coverage",
			Emitter: "validate", Predicate: "receipt", Check: "identity", Reason: "coverage_receipt_refused"},
		Family: "child", Outcome: "failed", Status: "coverage_receipt_refused",
		Observation: 1, Operation: 1, Completed: 1,
		OriginalExit: exitValue{Unavailable: true}, ProducerExit: exitValue{Unavailable: true},
		SinkExit: exitValue{Unavailable: true}}
	projVersion := uint32(1)
	digest := strings.Repeat("b", 64)
	arms := map[string]retainWantedRelation{
		"acquisition":      {Kind: "acquisition", ResultState: "unavailable"},
		"wanted_addressed": {Kind: "wanted_addressed", ResultState: "unavailable", TitleID: "1", SlotID: "10", QueryState: "retained", QuerySHA256: digest},
		"wanted_snapshot": {Kind: "wanted_snapshot", ResultState: "retained", ResultSHA256: digest, TitleID: "1", SlotID: "10",
			AuthorityRevision: "3", CollectionRevision: "9", CoverageRevision: "4", MappingRevision: "1", ScopeRevision: "2",
			ProjectionVersion: &projVersion, QuerySHA256: digest},
		"coverage_link": {Kind: "coverage_link", ResultState: "unavailable", TitleID: "1", SlotID: "10", EpisodeID: "1", PartID: "901",
			FileID: "100", PublicationReceiptID: "501", PublicationReceiptSHA256: digest, SelectedFileID: "100",
			SelectionID: "77", SelectionRevision: "1", MappingRevision: "1"},
	}
	// Inline result supplied by the original owner through the managed
	// custody path; a paired foreign observation refuses.
	completed := [16]byte{}
	for i := range completed {
		completed[i] = 0xaa
	}
	managed, err := retainManagedResult(completed, completed, "tree_quiescent",
		wantedResultOwner{boundary: leafID}, nil)
	if err != nil {
		t.Fatalf("managed result refused: %v", err)
	}
	if _, err := retainManagedResult(completed, completed, "tree_quiescent",
		wantedResultOwner{boundary: leafID}, wantedPairedResult{wantedResultOwner{boundary: "BC-WANTED:execution:coverage:validate:member:identity"}}); err == nil {
		t.Fatal("foreign paired result accepted")
	}
	// Every relation arm decodes under the Wanted protocol; the same arms
	// refuse under a base protocol, and a missing relation refuses under
	// the Wanted protocol.
	for name, relation := range arms {
		occ := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source),
			Relation: encodeJSON(relation), SourceResult: encodeJSON(managed)}
		raw := encodeJSON(occ)
		if _, _, err := decodeRetainSourceOccurrence(raw, identity, expected); err != nil {
			t.Fatalf("arm %s refused: %v", name, err)
		}
		baseIdentity := retentionIdentityFixture(attempt)
		baseExpected := retentionExpectedFixture(t, baseIdentity)
		if _, _, err := decodeRetainSourceOccurrence(raw, baseIdentity, baseExpected); err == nil {
			t.Fatalf("arm %s accepted under base protocol", name)
		}
	}
	bare := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source)}
	if _, _, err := decodeRetainSourceOccurrence(encodeJSON(bare), identity, expected); err == nil {
		t.Fatal("wanted occurrence without relation accepted")
	}
	// Legal-ID collision mutants: boundary and components swapped between
	// two legal leaves refuse, as does a check swapped on one leaf.
	swapped := source
	swapped.Failure.BoundaryID = "BC-WANTED:execution:coverage:validate:member:identity"
	swapOcc := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(swapped),
		Relation: encodeJSON(arms["coverage_link"])}
	if _, _, err := decodeRetainSourceOccurrence(encodeJSON(swapOcc), identity, expected); err == nil {
		t.Fatal("boundary/component swap accepted")
	}
	checkSwapped := source
	checkSwapped.Failure.Check = "status"
	checkOcc := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(checkSwapped),
		Relation: encodeJSON(arms["coverage_link"])}
	if _, _, err := decodeRetainSourceOccurrence(encodeJSON(checkOcc), identity, expected); err == nil {
		t.Fatal("check swap accepted")
	}
	// Full flow through the sole retainer for the coverage_link arm.
	dir := filepath.Join(t.TempDir(), "retained")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := retentionActionFixture(t, realRetainOps(), expected).initRetention(dir, identity); err != nil {
		t.Fatal(err)
	}
	occurrence := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source),
		Relation: encodeJSON(arms["coverage_link"]), SourceResult: encodeJSON(managed)}
	checkpoint := retainDiagnostic{Schema: 1, Attempt: identity.Attempt, Run: identity.Run,
		Image: identity.Image, Inputs: identity.Inputs, Protocol: identity.Protocol,
		Fixture: identity.Fixture, Build: identity.Build, State: "failed", Stage: "after",
		Operation: 1, Completed: 1, ChildExit: exitValue{Value: 7}, Failure: encodeJSON(source.Failure),
		OriginalSources: []json.RawMessage{encodeJSON(occurrence)}, SourcePrimary: 1}
	id, err := retentionActionFixture(t, realRetainOps(), expected).acceptDiagnostic(dir, encodeJSON(checkpoint), 7, nil)
	if err != nil || id != leafID {
		t.Fatalf("source admission = %q, %v", id, err)
	}
	body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	event, order, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")), identity, expected)
	if err != nil || order != 1 || event.BoundaryID != leafID {
		t.Fatalf("wanted event = %+v, %v", event, err)
	}
	var eventFields map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSuffix(body, []byte("\n")), &eventFields); err != nil || len(eventFields) != 19 {
		t.Fatalf("wanted event keys = %d, %v", len(eventFields), err)
	}
	terminal := retainTerminal{Schema: 1, Generation: 1, State: "failed",
		Primary: mapPrimary(identity.Attempt, 1), Cleanup: []json.RawMessage{mapPrimary(identity.Attempt, 1)},
		LastStage: "after", LastOperation: 1, ChildExit: exitValue{Value: 7},
		ArtifactState: "durable", WorkState: "private_retained", EventCount: 1}
	if err := retentionActionFixture(t, realRetainOps(), expected).finalizeRetention(dir, terminal); err != nil {
		t.Fatal(err)
	}
	// Cleanup of unrelated work cannot delete the retained evidence: the
	// terminal and its primary event reopen intact afterwards.
	scratch := filepath.Join(dir, "scratch.tmp")
	if err := os.WriteFile(scratch, []byte("work"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(scratch); err != nil {
		t.Fatal(err)
	}
	store2, err := retentionActionFixture(t, realRetainOps(), expected).openRetainStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	again, _, readErr := store2.terminal()
	closeErr := store2.close()
	if readErr != nil || closeErr != nil || !bytes.Equal(again.Primary, encodeJSON(event)) || again.ChildExit != (exitValue{Value: 7}) {
		t.Fatalf("reopen after cleanup = %+v, %v, %v", again, readErr, closeErr)
	}
	dupTerminal := terminal
	dupTerminal.Cleanup = []json.RawMessage{mapPrimary(identity.Attempt, 1), mapPrimary(identity.Attempt, 1)}
	if _, err := decodeTerminal(encodeJSON(dupTerminal), identity, expected); err == nil {
		t.Fatal("duplicate cleanup sequence accepted")
	}
}

// TestSeriesWantedGoldenCrossFeed decodes the exact producer golden bytes
// (benchprofile's canonical encoding, pinned byte-for-byte there) through
// the sole retainer's occurrence decoder, and refuses a corrupted digest.
func TestSeriesWantedGoldenCrossFeed(t *testing.T) {
	attempt := strings.Repeat("a", 32)
	identity := retentionIdentityFixture(attempt)
	identity.Protocol = retainWantedProtocol
	expected := retentionExpectedFixture(t, identity)
	source := `{"failure":{"boundary_id":"BC-WANTED:execution:coverage:validate:receipt:identity","stage":"execution","resource":"coverage","emitter":"validate","predicate":"receipt","check":"identity","reason":"coverage_receipt_refused"},"family":"child","outcome":"failed","status":"coverage_receipt_refused","observation":1,"operation":1,"completed":1,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}`
	relation := `{"episode_id":"1","file_id":"100","kind":"coverage_link","mapping_revision":"1","part_id":"901","publication_receipt_id":"501","publication_receipt_sha256":"` + strings.Repeat("c", 64) + `","result_state":"unavailable","selected_file_id":"100","selection_id":"77","selection_revision":"1","slot_id":"10","title_id":"1"}`
	result := `{"schema":1,"representation":"inline","attempt_id":"` + attempt + `","exit":7,"exit_known":true,"timed_out":false,"timeout_known":true,"completion":"tree_quiescent"}`
	golden := []byte(`{"source_order":1,"source":` + source + `,"relation":` + relation + `,"source_result":` + result + `}`)
	if _, _, err := decodeRetainSourceOccurrence(golden, identity, expected); err != nil {
		t.Fatalf("producer golden refused by retainer: %v", err)
	}
	corrupt := bytes.Replace(golden, []byte(strings.Repeat("c", 64)), []byte(strings.Repeat("z", 64)), 1)
	if _, _, err := decodeRetainSourceOccurrence(corrupt, identity, expected); err == nil {
		t.Fatal("corrupted golden accepted by retainer")
	}
}

// TestM05Retention proves the D05 seams introduced by the explicit version
// policy writer are declared leaves: authority, revision, commit, and the
// cleanup-survival rule (cleanup appends its cause and cannot delete or
// overwrite the retained primary/terminal; the store writer tests prove the
// mechanism, this table binds the M05 origin to it).
func TestM05Retention(t *testing.T) {
	want := []string{
		"BC-M05:execution:version:authorize:owner:identity",
		"BC-M05:execution:version:validate:policy_revision:identity",
		"BC-M05:execution:version:validate:retirement_path:status",
		"BC-M05:execution:version:commit:required_intent:status",
		"BC-M05:execution:version:commit:transaction:status",
		"BC-M05:execution:assignment:validate:correspondence:identity",
		"BC-M05:execution:assignment:commit:receipt:status",
		"BC-M05:cleanup:terminal:append:cause:status",
	}
	for _, id := range want {
		leaf, ok := retentionByID[id]
		if !ok {
			t.Fatalf("m05 seam %q is not a declared retention leaf", id)
		}
		if leaf.Family != "BC-M05" {
			t.Fatalf("m05 seam %q family = %q, want BC-M05", id, leaf.Family)
		}
	}
	if got := countPrefix(retentionVersionTable, "BC-M05"); got != retainVersionLeaves {
		t.Fatalf("m05 leaves = %d, want %d", got, retainVersionLeaves)
	}
}

// TestAnimeBaselineRetentionMap qualifies the Anime partition through the sole
// retainer: each literal leaf (baseline3 plus the fifteen loaded-convergence
// observers) drives a ten-member source record (seven-key failure, base
// occurrence without a result) to a nineteen-member event and thirteen-member
// terminal, a legal-ID alias refuses, and cleanup refusal, failed-removal and
// successful-removal each reopen the retained bytes.
func TestAnimeBaselineRetentionMap(t *testing.T) {
	type baselineCase struct {
		id, stage, resource, emitter, predicate, check, reason, family, decision string
	}
	cases := []baselineCase{
		{"BC-ANIME:baseline:importer:compare:producer:identity", "baseline", "importer", "compare", "producer", "identity", "producer_identity_mismatch", "preparation", "identity"},
		{"BC-ANIME:baseline:fixture:compare:manifest:identity", "baseline", "fixture", "compare", "manifest", "identity", "manifest_identity_mismatch", "preparation", "identity"},
		{"BC-ANIME:serialize:samples:encode:bounded:write", "serialize", "samples", "encode", "bounded", "write", "sample_write_failed", "retention", "retain"},
		{"BC-ANIME:selection:client:observe:selected:status", "selection", "client", "observe", "selected", "status", "selected_status_unavailable", "observation", "child"},
		{"BC-ANIME:mapping:generation:pin:complete:status", "mapping", "generation", "pin", "complete", "status", "generation_pin_unavailable", "observation", "child"},
		{"BC-ANIME:mapping:scope:resolve:correspondence:identity", "mapping", "scope", "resolve", "correspondence", "identity", "correspondence_unresolved", "preparation", "identity"},
		{"BC-ANIME:publication:scope:compare:revision:identity", "publication", "scope", "compare", "revision", "identity", "scope_revision_changed", "preparation", "identity"},
		{"BC-ANIME:publication:root:verify:identity:identity", "publication", "root", "verify", "identity", "identity", "root_identity_mismatch", "preparation", "identity"},
		{"BC-ANIME:publication:probe:observe:terminal:status", "publication", "probe", "observe", "terminal", "status", "probe_terminal_unknown", "publication", "child"},
		{"BC-ANIME:publication:transfer:observe:verified:status", "publication", "transfer", "observe", "verified", "status", "verified_transfer_unobserved", "publication", "child"},
		{"BC-ANIME:publication:bin:observe:preserved:status", "publication", "bin", "observe", "preserved", "status", "bin_preservation_unobserved", "publication", "child"},
		{"BC-ANIME:publication:flush:observe:durable:status", "publication", "flush", "observe", "durable", "status", "flush_durability_unobserved", "retention", "retain"},
		{"BC-ANIME:publication:final:observe:verified:status", "publication", "final", "observe", "verified", "status", "final_path_unverified", "publication", "identity"},
		{"BC-ANIME:publication:links:observe:committed:status", "publication", "links", "observe", "committed", "status", "links_uncommitted", "publication", "child"},
		{"BC-ANIME:completion:queue:observe:terminal:identity", "completion", "queue", "observe", "terminal", "identity", "queue_terminal_unresolved", "observation", "identity"},
		{"BC-ANIME:contention:workload:compare:progress:bounds", "contention", "workload", "compare", "progress", "bounds", "progress_out_of_bounds", "observation", "protocol"},
		{"BC-ANIME:convergence:unchanged:compare:work:identity", "convergence", "unchanged", "compare", "work", "identity", "unchanged_work_mismatch", "observation", "identity"},
		{"BC-ANIME:convergence:changed:compare:revalidation:identity", "convergence", "changed", "compare", "revalidation", "identity", "change_not_revalidated", "observation", "identity"},
	}
	seen := map[string]int{}
	for _, leaf := range retentionAnimeTable {
		seen[leaf.ID()]++
	}
	missing, extra, duplicates := 0, 0, 0
	for _, c := range cases {
		if seen[c.id] == 0 {
			missing++
		}
	}
	for id, n := range seen {
		if n > 1 {
			duplicates++
		}
		found := false
		for _, c := range cases {
			found = found || id == c.id
		}
		if !found {
			extra++
		}
	}
	if len(retentionAnimeTable) != retainAnimeLeaves || countPrefix(retentionAnimeTable, "BC-ANIME") != retainAnimeLeaves {
		t.Fatalf("anime partition = %d, want %d", len(retentionAnimeTable), retainAnimeLeaves)
	}
	countKeys := func(data []byte) int {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		return len(m)
	}
	transported, removalSuccess, removalFailure, cleanupRefusal, aliasRejected := 0, 0, 0, 0, 0
	for i, c := range cases {
		leaf, ok := lookupRetention(c.id)
		if !ok || leaf.Decision != c.decision || leaf.Family != "BC-ANIME" {
			t.Fatalf("baseline leaf %q = %+v, %v", c.id, leaf, ok)
		}
		dir := filepath.Join(t.TempDir(), "retained")
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		identity := retentionIdentityFixture(strings.Repeat(string("0123456789abcdef"[i%16]), 32))
		expected := retentionExpectedFixture(t, identity)
		if err := retentionActionFixture(t, realRetainOps(), expected).initRetention(dir, identity); err != nil {
			t.Fatal(err)
		}
		source := retainSourceRecord{
			Failure: retainFailure{BoundaryID: c.id, Stage: c.stage, Resource: c.resource,
				Emitter: c.emitter, Predicate: c.predicate, Check: c.check, Reason: c.reason},
			Family: c.family, Outcome: "failed", Status: c.reason,
			Observation: 0, Operation: 1, Completed: 0,
			OriginalExit: exitValue{Unavailable: true}, ProducerExit: exitValue{Unavailable: true},
			SinkExit: exitValue{Unavailable: true}}
		occurrence := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source)}
		if _, decided, err := decodeRetainSourceOccurrence(encodeJSON(occurrence), identity, expected); err != nil || decided.Failure.BoundaryID != c.id {
			t.Fatalf("baseline occurrence %q refused: decided=%+v err=%v", c.id, decided, err)
		}
		bare := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(source.Failure)}
		if _, _, err := decodeRetainSourceOccurrence(encodeJSON(bare), identity, expected); err == nil {
			t.Fatalf("bare seven-key baseline report %q accepted", c.id)
		}
		if i == 0 {
			alias := source
			alias.Failure.BoundaryID = cases[1].id
			aliasOccurrence := retainSourceOccurrence{SourceOrder: 1, Source: encodeJSON(alias)}
			if _, _, err := decodeRetainSourceOccurrence(encodeJSON(aliasOccurrence), identity, expected); err == nil {
				t.Fatal("legal-ID baseline alias accepted")
			}
			aliasRejected++
		}
		checkpoint := retainDiagnostic{Schema: 1, Attempt: identity.Attempt, Run: identity.Run,
			Image: identity.Image, Inputs: identity.Inputs, Protocol: identity.Protocol,
			Fixture: identity.Fixture, Build: identity.Build, State: "failed", Stage: "before",
			Operation: 1, Completed: 0, ChildExit: exitValue{Value: 1}, Failure: encodeJSON(source.Failure),
			OriginalSources: []json.RawMessage{encodeJSON(occurrence)}, SourcePrimary: 1}
		id, err := retentionActionFixture(t, realRetainOps(), expected).acceptDiagnostic(dir, encodeJSON(checkpoint), 1, nil)
		if err != nil || id != c.id {
			t.Fatalf("baseline admission %q = %q, %v", c.id, id, err)
		}
		body, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		event, order, err := decodeEvent(bytes.TrimSuffix(body, []byte("\n")), identity, expected)
		if err != nil || order != 1 || countKeys(bytes.TrimSuffix(body, []byte("\n"))) != 19 ||
			event.BoundaryID != c.id || !event.OriginalExit.Unavailable {
			t.Fatalf("baseline event %q = %+v, %v", c.id, event, err)
		}
		transported++
		terminal := retainTerminal{Schema: 1, Generation: 1, State: "failed",
			Primary: mapPrimary(identity.Attempt, 1), Cleanup: []json.RawMessage{mapPrimary(identity.Attempt, 1)},
			LastStage: "after", LastOperation: 1, ChildExit: exitValue{Value: 1},
			ArtifactState: "durable", WorkState: "private_retained", EventCount: 1}
		if err := retentionActionFixture(t, realRetainOps(), expected).finalizeRetention(dir, terminal); err != nil {
			t.Fatal(err)
		}
		reopen := func() retainTerminal {
			store, err := retentionActionFixture(t, realRetainOps(), expected).openRetainStore(dir)
			if err != nil {
				t.Fatal(err)
			}
			materialized, _, readErr := store.terminal()
			if readErr != nil || store.close() != nil || !bytes.Equal(materialized.Primary, encodeJSON(event)) ||
				materialized.ChildExit != (exitValue{Value: 1}) || len(materialized.Primary) == 0 {
				t.Fatalf("baseline reopen %q = %+v, %v", c.id, materialized, readErr)
			}
			if countKeys(materialized.Primary) != 19 {
				t.Fatalf("baseline reopen %q primary keys = %d, want 19", c.id, countKeys(materialized.Primary))
			}
			return materialized
		}
		reopen()
		dupTerminal := terminal
		dupTerminal.Cleanup = []json.RawMessage{mapPrimary(identity.Attempt, 1), mapPrimary(identity.Attempt, 1)}
		if _, err := decodeTerminal(encodeJSON(dupTerminal), identity, expected); err == nil {
			t.Fatalf("duplicate baseline cleanup accepted for %q", c.id)
		}
		cleanupRefusal++
		reopen()
		removalFailure++
		scratch := filepath.Join(dir, "scratch.tmp")
		if err := os.WriteFile(scratch, []byte("work"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(scratch); err != nil {
			t.Fatal(err)
		}
		keep, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		if err != nil || countKeys(bytes.TrimSuffix(keep, []byte("\n"))) != 19 {
			t.Fatalf("retained baseline event after removal %q = %v", c.id, err)
		}
		reopen()
		removalSuccess++
	}
	unreached := len(cases) - transported
	if missing != 0 || extra != 0 || duplicates != 0 || unreached != 0 || transported != retainAnimeLeaves ||
		removalSuccess != retainAnimeLeaves || removalFailure != retainAnimeLeaves || cleanupRefusal != retainAnimeLeaves || aliasRejected != 1 {
		t.Fatalf("anime census missing=%d extra=%d duplicates=%d unreached=%d transported=%d removal_success=%d removal_failure=%d cleanup_refusal=%d alias_rejected=%d",
			missing, extra, duplicates, unreached, transported, removalSuccess, removalFailure, cleanupRefusal, aliasRejected)
	}
	fmt.Printf("ANIME-RETENTION-MAP-PASS leaves=%d missing=%d extra=%d duplicates=%d\n", len(cases), missing, extra, duplicates)
	fmt.Printf("ANIME-RETENTION-TRANSPORT leaves=%d transported=%d removal_success=%d removal_failure=%d cleanup_refusal=%d alias_rejected=%d unreached=%d\n",
		len(cases), transported, removalSuccess, removalFailure, cleanupRefusal, aliasRejected, unreached)
}
