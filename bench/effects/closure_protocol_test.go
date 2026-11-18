package main

// Closure wire, judge and control tests over canonical types only: no copied
// encoder and no assertion on production labels.

import (
	"bytes"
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
	"strings"
	"syscall"
	"testing"
	"time"

	storebench "github.com/ViktorsBaikers/Boxset/bench/store"
	"golang.org/x/sys/unix"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/jobs"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/server"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const closureTestDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func testBuild(tagged bool) benchprofile.Build {
	modules := []benchprofile.Module{}
	canonical, _ := json.Marshal(modules)
	b := benchprofile.Build{
		GoVersion: "go1.27.2", GOOS: "linux", GOARCH: "amd64", Compiler: "gc",
		Trimpath: true, GOMAXPROCS: 4, Tags: []string{}, Modules: modules, ModulesHash: sha256Hex(canonical),
	}
	if tagged {
		b.Tags = []string{"benchqueryslow"}
	}
	return b
}

func testProcess() closureProcess {
	return closureProcess{
		RSSStartBytes: 100, RSSEndBytes: 100, HWMBytes: 100,
		HeapStartBytes: 10, HeapEndBytes: 10, GoSysStartBytes: 20, GoSysEndBytes: 20,
		MallocsStart: 1, MallocsEnd: 1, AllocBytesStart: 1, AllocBytesEnd: 1,
		ReadBytesStart: 5, ReadBytesEnd: 6, WriteBytesStart: 7, WriteBytesEnd: 10,
		Operations: 1, LocalStartNS: 0, LocalEndNS: 1,
	}
}

func testStore() closureStore {
	return closureStore{
		Settings: closureSettings{
			Writer:      closurePolicy{ForeignKeys: 1, JournalMode: "wal", Synchronous: 2, CacheSize: -8192},
			Reader:      closurePolicy{ForeignKeys: 1, JournalMode: "wal", Synchronous: 2, CacheSize: -8192},
			ReaderCount: 2, WriterMaxOpen: 1, ReaderMaxOpen: 2,
		},
		ConnectsWriter: 1, ConnectsReader: 1, CommitsStart: 0, CommitsEnd: 1,
		Probes:       []closureProbe{{WaitNS: 1, CommitNS: 1, Ordinal: 1}},
		WAL:          closureWAL{FileBytes: 1, DBBytes: 1, PageSize: 4096, CheckpointBusy: 0, LogFrames: 1, Checkpointed: 1},
		WrittenBytes: 3, LogicalBytes: 1,
	}
}

func testCall(ordinal int64, elapsed int64) closureCall {
	return closureCall{
		Ordinal: ordinal, StartNS: 1000 + ordinal, EndNS: 1000 + ordinal + elapsed, ElapsedNS: elapsed,
		ResultSHA256: closureTestDigest, ResultCount: 1,
	}
}

func testWorker(id int64, execEnd int64) closureWorker {
	kind := "cold"
	cache := "cold"
	cases := []closureCase{closureCases[(id-1)%26]}
	if id == 131 {
		kind, cache = "warm", "warm"
		cases = closureCases
	}
	w := closureWorker{
		ID: id, Kind: kind, BinarySHA256: closureTestDigest, BuildSHA256: closureTestDigest,
		LaunchNS: 0, ExitNS: execEnd, LocalElapsedNS: execEnd,
		Resources: testProcess(), Load: closureLoad{
			Slots: 2, AcquiredNS: []int64{0, 0}, ReleasedNS: []int64{execEnd, execEnd},
			Operations: []int64{1, 1}, Commits: []int64{1, 0},
			IntervalOperations: [][]int64{{0, 1}},
			live:               &closureLiveState{},
		},
		Store: testStore(),
	}
	for i, c := range cases {
		warmups := int64(0)
		count := 1
		if id == 131 {
			warmups, count = 20, 100
		}
		q := closureQuery{Case: c, Cache: cache, Warmups: warmups}
		for n := range count {
			q.Samples = append(q.Samples, testCall(int64(n+1), 500_000))
		}
		w.Queries = append(w.Queries, q)
		_ = i
	}
	return w
}

func testJobs() []closureJob {
	var jobs []closureJob
	for i := range 50 {
		jobs = append(jobs, closureJob{
			Ordinal: int64(i + 1), Worker: 131, JobID: int64(i + 1),
			AcceptStartNS: 1, AcceptEndNS: 2, RunningNS: 10, SucceededNS: 20,
			StartNS: 9, PostAcceptNS: 8, WriterWaitNS: 1, BulkCommits: 1,
		})
	}
	return jobs
}

func testExecution(set *closureRecordSet, pair, slot int64, arm string, end int64) closureExecution {
	e := closureExecution{
		Schema: 1, Type: "execution", HeaderSHA256: closureTestDigest,
		Position: 2*(pair-1) + slot, Pair: pair, Slot: slot, Arm: arm,
		StartNS: 0, EndNS: end, FixtureLogicalSHA256: set.Header.FixtureLogicalSHA256,
		Jobs: testJobs(), Parent: testProcess(),
		Container: closureContainer{
			CurrentStartBytes: 1, CurrentEndBytes: 1, PeakBytes: 1,
			OOMStart: 0, OOMEnd: 0, OOMKillStart: 0, OOMKillEnd: 0,
		},
		WorkPeakBytes: 1, ElapsedNS: end,
	}
	armSpec := armByID(set.Header.Arms, arm)
	for id := int64(1); id <= 131; id++ {
		w := testWorker(id, end)
		w.BinarySHA256 = armSpec.BinarySHA256
		w.BuildSHA256 = closureBuildDigest(armSpec.Build)
		e.Workers = append(e.Workers, w)
	}
	return e
}

func testSet(mode string, taggedControl bool) *closureRecordSet {
	head := closureArm{ID: "a1", SourceSHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false), Control: "none"}
	second := closureArm{ID: "a2", SourceSHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false), Control: "none"}
	switch mode {
	case "compare":
		head = closureArm{ID: "base", SourceSHA256: strings.Repeat("b", 64), BinarySHA256: strings.Repeat("c", 64), Build: testBuild(false), Control: "none"}
		second = closureArm{ID: "head", SourceSHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false), Control: "none"}
	case "query-slow":
		head = closureArm{ID: "healthy", SourceSHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false), Control: "none"}
		second = closureArm{ID: "control", SourceSHA256: closureTestDigest, BinarySHA256: strings.Repeat("e", 64), Build: testBuild(true), Control: "query-slow"}
	case "write-block":
		head = closureArm{ID: "healthy", SourceSHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false), Control: "none"}
		second = closureArm{ID: "control", SourceSHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false), Control: "write-block"}
	}
	set := &closureRecordSet{Header: closureHeader{
		Schema: 1, Type: "header", Run: "bench-20261029T120000Z", Attempt: strings.Repeat("a", 32),
		Purpose: "acquisition", Mode: mode, Image: "sha256:" + closureTestDigest,
		Inputs: closureTestDigest, SourceInputs: closureTestDigest, Protocol: closureProtocol,
		ProtocolSHA256: closureTestDigest, FixtureRecipeSHA256: closureTestDigest, FixtureLogicalSHA256: closureTestDigest,
		SchemaSHA256: closureTestDigest, HarnessSHA256: closureTestDigest, ToolchainSHA256: closureTestDigest,
		BenchstatSHA256: closureTestDigest, ProfileSHA256: closureTestDigest, TimeUnit: "ns", ByteUnit: "B",
		CounterUnit: "count", CacheDefinition: "process-sqlite-cold/kernel-uncontrolled",
		Seed: closureSeed, Fixture: closureAcceptedPopulation,
		Arms: []closureArm{head, second}, Expected: closureAcceptedInventory,
	}}
	if mode != "compare" && mode != "aa" && mode != "query-slow" && mode != "write-block" {
		panic("mode")
	}
	for pair := int64(1); pair <= 10; pair++ {
		first, secondID := set.Header.Arms[0].ID, set.Header.Arms[1].ID
		if pair%2 == 0 {
			first, secondID = secondID, first
		}
		base := int64(2 * (pair - 1))
		set.Executions = append(set.Executions,
			testExecution(set, pair, 1, first, 1_000_000_000+base),
			testExecution(set, pair, 2, secondID, 1_000_000_001+base))
	}
	_ = taggedControl
	return set
}

func encodeTestSet(t *testing.T, set *closureRecordSet) []byte {
	t.Helper()
	data, err := encodeClosureRecordSet(set)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if _, err := decodeClosureRecordSet(data); err != nil {
		t.Fatalf("decode own encoding: %v", err)
	}
	return data
}

func TestClosureWire(t *testing.T) {
	set := testSet("aa", false)
	set.Header.Purpose = "rehearsal"
	arm := set.Header.Arms[0]
	epoch := time.Now()
	nowCalls := 0
	a := closureAcquisition{
		out:  filepath.Join(t.TempDir(), "bench-20261029T120000Z", "samples", "samples.jsonl"),
		mode: "aa",
		testNow: func() time.Time {
			nowCalls++
			if nowCalls == 1 {
				return epoch.Add(time.Second)
			}
			return epoch.Add(2 * time.Second)
		},
		testExecution: func(a *closureAcquisition, arm closureArm, pair, slot, start, end int64) (*closureExecution, error) {
			exec := testExecution(set, pair, slot, arm.ID, end)
			exec.StartNS, exec.EndNS, exec.ElapsedNS = start, end, end-start
			for i := range exec.Workers {
				w := &exec.Workers[i]
				w.LaunchNS, w.ExitNS, w.LocalElapsedNS = start, end, end-start
			}
			exec.Parent.LocalStartNS, exec.Parent.LocalEndNS = start, end
			first := &exec.Workers[0].Queries[0].Samples[0]
			first.StartNS, first.EndNS, first.ElapsedNS = 1_000_000_123, 1_000_000_623, 500
			return &exec, nil
		},
	}
	exec, err := closureExecutionOnce(t.Context(), a, arm, nil, 1, 1, set.Header.FixtureLogicalSHA256, epoch)
	if err != nil {
		t.Fatalf("acquisition serializer: %v", err)
	}
	set.Executions = []closureExecution{*exec}
	data := encodeTestSet(t, set)
	got, err := decodeClosureRecordSet(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	// The acquisition serializer preserves the injected absolute monotonic ns
	// value, never a millisecond conversion, and the execution window is the
	// injected one.
	call := got.Executions[0].Workers[0].Queries[0].Samples[0]
	if call.StartNS != 1_000_000_123 || call.ElapsedNS != 500 {
		t.Fatalf("call ticks = %d/%d, want 1000000123/500", call.StartNS, call.ElapsedNS)
	}
	if got.Executions[0].StartNS != 1_000_000_000 || got.Executions[0].EndNS != 2_000_000_000 {
		t.Fatalf("execution window = %d..%d", got.Executions[0].StartNS, got.Executions[0].EndNS)
	}
	if got.Header.SourceInputs != set.Header.SourceInputs || got.Bytes != len(data) {
		t.Fatalf("decoded identity/bytes differ")
	}
	if !bytes.HasSuffix(data, []byte("\n")) || bytes.Count(data, []byte{'\n'}) != 2 {
		t.Fatalf("wire is not one header plus one LF-terminated execution")
	}

	mutations := map[string]func([]byte) []byte{
		"unit literal": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"time_unit":"ns"`), []byte(`"time_unit":"ms"`), 1)
		},
		"field rename": func(b []byte) []byte { return bytes.Replace(b, []byte(`"start_ns"`), []byte(`"start_ms"`), 1) },
		"null field": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"operations":1`), []byte(`"operations":null`), 1)
		},
		"duplicate key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
		},
		"unknown key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"operations":1`), []byte(`"operations":1,"extra":1`), 1)
		},
		"trailing token": func(b []byte) []byte { return append(append([]byte{}, b...), []byte(`{}`)...) },
		"dropped execution": func(b []byte) []byte {
			lines := bytes.SplitAfter(b, []byte{'\n'})
			return bytes.Join(lines[:len(lines)-2], nil)
		},
		"broken join": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"arm":"a1"`), []byte(`"arm":"a2"`), 1)
		},
		"wrong worker count": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"kind":"cold"`), []byte(`"kind":"warm"`), 1)
		},
	}
	for name, mutate := range mutations {
		mutated := mutate(append([]byte{}, data...))
		if bytes.Equal(mutated, data) {
			t.Fatalf("%s: mutation changed nothing", name)
		}
		if _, err := decodeClosureRecordSet(mutated); err == nil {
			t.Fatalf("%s: decoder accepted mutated wire", name)
		}
	}
}

func TestClosureProtocol(t *testing.T) {
	for _, mode := range []string{"aa", "compare", "query-slow", "write-block"} {
		set := testSet(mode, false)
		encodeTestSet(t, set)
	}
	// A missing, reordered or wrong-arm position is refused.
	set := testSet("aa", false)
	set.Executions[0], set.Executions[1] = set.Executions[1], set.Executions[0]
	if _, err := encodeClosureRecordSet(set); err == nil {
		t.Fatalf("encoder accepted reordered positions")
	}
	set = testSet("aa", false)
	set.Executions[2].Arm = "a1"
	if _, err := encodeClosureRecordSet(set); err == nil {
		t.Fatalf("encoder accepted a wrong arm for position")
	}
	// A rehearsal carries exactly one selected execution.
	set = testSet("aa", false)
	set.Header.Purpose = "rehearsal"
	set.Executions = set.Executions[:1]
	encodeTestSet(t, set)
	set.Executions = testSet("aa", false).Executions
	if _, err := encodeClosureRecordSet(set); err == nil {
		t.Fatalf("encoder accepted a rehearsal with twenty executions")
	}
	// A call ending at MaxInt64 cannot enter the exact median arithmetic.
	set = testSet("aa", false)
	sample := &set.Executions[0].Workers[0].Queries[0].Samples[0]
	sample.EndNS = closureMaxTime
	sample.ElapsedNS = closureMaxTime - sample.StartNS
	if _, err := encodeClosureRecordSet(set); err == nil {
		t.Fatalf("encoder accepted an overflowing call duration")
	}
}

func TestClosureJudge(t *testing.T) {
	pass := closureJudge(testSet("aa", false))
	if pass.Status != 0 || pass.Marker != "CLOSURE-BENCH-PASS" {
		t.Fatalf("healthy AA = %d/%s %v", pass.Status, pass.Marker, pass.Reasons)
	}
	// One exact value over the absolute FTS budget fails.
	fail := testSet("aa", false)
	for i := range fail.Executions {
		for j := range fail.Executions[i].Workers {
			w := &fail.Executions[i].Workers[j]
			for k := range w.Queries {
				if w.Queries[k].Case.ID == 24 {
					for n := range w.Queries[k].Samples {
						w.Queries[k].Samples[n].ElapsedNS = closureBudgetFTS + 1
					}
				}
			}
		}
	}
	if v := closureJudge(fail); v.Status != 1 || v.Marker != "CLOSURE-BENCH-FAIL" {
		t.Fatalf("over-budget AA = %d/%s", v.Status, v.Marker)
	}
	// A zero median is malformed, not a fast sample.
	zero := testSet("aa", false)
	for i := range zero.Executions {
		for j := range zero.Executions[i].Workers {
			for k := range zero.Executions[i].Workers[j].Queries {
				for n := range zero.Executions[i].Workers[j].Queries[k].Samples {
					zero.Executions[i].Workers[j].Queries[k].Samples[n].ElapsedNS = 0
				}
			}
		}
	}
	if v := closureJudge(zero); v.Status != 2 || v.Marker != "CLOSURE-BENCH-INVALID" {
		t.Fatalf("zero AA = %d/%s", v.Status, v.Marker)
	}
	// A/A noise of at least ten percent invalidates the comparison.
	noisy := testSet("aa", false)
	for i := range noisy.Executions {
		arm := noisy.Executions[i].Arm
		for j := range noisy.Executions[i].Workers {
			for k := range noisy.Executions[i].Workers[j].Queries {
				for n := range noisy.Executions[i].Workers[j].Queries[k].Samples {
					if arm == "a2" {
						noisy.Executions[i].Workers[j].Queries[k].Samples[n].ElapsedNS = 600_000
					}
				}
			}
		}
	}
	if v := closureJudge(noisy); v.Status != 2 {
		t.Fatalf("noisy AA = %d/%s", v.Status, v.Marker)
	}
	// Comparison: equality passes, more than ten percent fails.
	compare := testSet("compare", false)
	if v := closureJudge(compare); v.Status != 0 {
		t.Fatalf("equal compare = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
	for i := range compare.Executions {
		if compare.Executions[i].Arm != "head" {
			continue
		}
		for j := range compare.Executions[i].Workers {
			for k := range compare.Executions[i].Workers[j].Queries {
				for n := range compare.Executions[i].Workers[j].Queries[k].Samples {
					compare.Executions[i].Workers[j].Queries[k].Samples[n].ElapsedNS = 560_000
				}
			}
		}
	}
	if v := closureJudge(compare); v.Status != 1 || v.Marker != "CLOSURE-BENCH-FAIL" {
		t.Fatalf("relative compare = %d/%s", v.Status, v.Marker)
	}
	// Exactly 110% passes; one nanosecond over fails.
	at110 := testSet("compare", false)
	setArmElapsed(at110, "head", 550_000)
	if v := closureJudge(at110); v.Status != 0 {
		t.Fatalf("exact 110%% = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
	over110 := testSet("compare", false)
	setArmElapsed(over110, "head", 550_001)
	if v := closureJudge(over110); v.Status != 1 {
		t.Fatalf("over 110%% = %d/%s", v.Status, v.Marker)
	}
	// Exact budgets pass; one nanosecond over each absolute gate fails.
	atLimit := testSet("aa", false)
	for i := range atLimit.Executions {
		for j := range atLimit.Executions[i].Workers {
			w := &atLimit.Executions[i].Workers[j]
			for k := range w.Queries {
				limit := closureBudgetList
				if w.Queries[k].Case.ID >= 24 {
					limit = closureBudgetFTS
				}
				for n := range w.Queries[k].Samples {
					w.Queries[k].Samples[n].ElapsedNS = limit
				}
			}
		}
		for j := range atLimit.Executions[i].Jobs {
			atLimit.Executions[i].Jobs[j].StartNS = closureBudgetStart
		}
	}
	if v := closureJudge(atLimit); v.Status != 0 {
		t.Fatalf("at-limit = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
	listOver := testSet("aa", false)
	setCaseElapsed(listOver, 0, closureBudgetList+1)
	if v := closureJudge(listOver); v.Status != 1 {
		t.Fatalf("list one-over = %d/%s", v.Status, v.Marker)
	}
	startOver := testSet("aa", false)
	for i := range startOver.Executions {
		for j := range startOver.Executions[i].Jobs {
			startOver.Executions[i].Jobs[j].StartNS = closureBudgetStart + 1
		}
	}
	if v := closureJudge(startOver); v.Status != 1 {
		t.Fatalf("start one-over = %d/%s", v.Status, v.Marker)
	}
	// A/A noise and a budget failure together remain INVALID, never FAIL.
	both := testSet("aa", false)
	setArmElapsed(both, "a2", 60_000_000)
	if v := closureJudge(both); v.Status != 2 || v.Marker != "CLOSURE-BENCH-INVALID" {
		t.Fatalf("noise plus budget = %d/%s", v.Status, v.Marker)
	}
	// A/A exactly ten percent is INVALID; 549_999 is still a valid comparison.
	atTen := testSet("aa", false)
	setArmElapsed(atTen, "a2", 550_000)
	if v := closureJudge(atTen); v.Status != 2 || v.Marker != "CLOSURE-BENCH-INVALID" {
		t.Fatalf("exact 10%% AA = %d/%s", v.Status, v.Marker)
	}
	underTen := testSet("aa", false)
	setArmElapsed(underTen, "a2", 549_999)
	if v := closureJudge(underTen); v.Status != 0 {
		t.Fatalf("under 10%% AA = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
	// MaxInt64 durations cannot wrap the doubled median: they are INVALID.
	huge := testSet("aa", false)
	for i := range huge.Executions {
		for j := range huge.Executions[i].Workers {
			s := &huge.Executions[i].Workers[j].Queries[0].Samples[0]
			s.EndNS = closureMaxTime
			s.ElapsedNS = closureMaxTime - s.StartNS
		}
	}
	if v := closureJudge(huge); v.Status != 2 || v.Marker != "CLOSURE-BENCH-INVALID" ||
		!strings.Contains(strings.Join(v.Reasons, ","), "median_malformed") {
		t.Fatalf("MaxInt64 = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
}

func setArmElapsed(set *closureRecordSet, arm string, elapsed int64) {
	for i := range set.Executions {
		if set.Executions[i].Arm != arm {
			continue
		}
		for j := range set.Executions[i].Workers {
			for k := range set.Executions[i].Workers[j].Queries {
				for n := range set.Executions[i].Workers[j].Queries[k].Samples {
					c := &set.Executions[i].Workers[j].Queries[k].Samples[n]
					c.ElapsedNS = elapsed
					c.EndNS = c.StartNS + elapsed
				}
			}
		}
	}
}

func setCaseElapsed(set *closureRecordSet, caseID int64, elapsed int64) {
	for i := range set.Executions {
		for j := range set.Executions[i].Workers {
			for k := range set.Executions[i].Workers[j].Queries {
				if set.Executions[i].Workers[j].Queries[k].Case.ID != caseID {
					continue
				}
				for n := range set.Executions[i].Workers[j].Queries[k].Samples {
					c := &set.Executions[i].Workers[j].Queries[k].Samples[n]
					c.ElapsedNS = elapsed
					c.EndNS = c.StartNS + elapsed
				}
			}
		}
	}
}

func TestClosureControls(t *testing.T) {
	// The control judge requires every applicable case/cache to fail both the
	// absolute and the greater-than-ten-percent predicate.
	control := testSet("query-slow", false)
	for i := range control.Executions {
		arm := control.Executions[i].Arm
		for j := range control.Executions[i].Workers {
			for k := range control.Executions[i].Workers[j].Queries {
				for n := range control.Executions[i].Workers[j].Queries[k].Samples {
					if arm == "control" {
						control.Executions[i].Workers[j].Queries[k].Samples[n].ElapsedNS = 30_000_000
					}
				}
			}
		}
	}
	if v := closureJudgeControl(control, "query-slow"); v.Status != 0 || v.Marker != "CLOSURE-CONTROL-PASS kind=query-slow" {
		t.Fatalf("query control = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
	// A Search-only bypass leaves the FTS cases fast and earns no control pass.
	bypass := testSet("query-slow", false)
	for i := range bypass.Executions {
		arm := bypass.Executions[i].Arm
		for j := range bypass.Executions[i].Workers {
			for k := range bypass.Executions[i].Workers[j].Queries {
				q := &bypass.Executions[i].Workers[j].Queries[k]
				for n := range q.Samples {
					if arm == "control" && q.Case.ID < 24 {
						q.Samples[n].ElapsedNS = 30_000_000
					}
				}
			}
		}
	}
	if v := closureJudgeControl(bypass, "query-slow"); v.Status != 1 {
		t.Fatalf("bypass mutant = %d/%s, want 1", v.Status, v.Marker)
	}
	block := testSet("write-block", false)
	for i := range block.Executions {
		if block.Executions[i].Arm != "control" {
			continue
		}
		for j := range block.Executions[i].Jobs {
			block.Executions[i].Jobs[j].StartNS = 200_000_000
			block.Executions[i].Jobs[j].WriterWaitNS = 150_000_000
			block.Executions[i].Jobs[j].ControlHoldNS = 150_000_000
			block.Executions[i].Jobs[j].BulkCommits = 1
		}
	}
	if v := closureJudgeControl(block, "write-block"); v.Status != 0 {
		t.Fatalf("write-block control = %d/%s %v", v.Status, v.Marker, v.Reasons)
	}
	// A healthy accidental pass is not a control pass.
	if v := closureJudgeControl(testSet("query-slow", false), "query-slow"); v.Status != 1 {
		t.Fatalf("healthy accidental = %d, want 1", v.Status)
	}
	// The budget predicate alone is not the control: a high start with no actual
	// hold, wait or bulk commit is INVALID.
	zeroHold := testSet("write-block", false)
	for i := range zeroHold.Executions {
		if zeroHold.Executions[i].Arm != "control" {
			continue
		}
		for j := range zeroHold.Executions[i].Jobs {
			zeroHold.Executions[i].Jobs[j].StartNS = 200_000_000
			zeroHold.Executions[i].Jobs[j].WriterWaitNS = 0
			zeroHold.Executions[i].Jobs[j].ControlHoldNS = 0
			zeroHold.Executions[i].Jobs[j].BulkCommits = 0
		}
	}
	if v := closureJudgeControl(zeroHold, "write-block"); v.Status != 2 {
		t.Fatalf("zero-hold control = %d/%s, want INVALID", v.Status, v.Marker)
	}
	// A fast control with no witnesses is INVALID, not FAIL.
	if v := closureJudgeControl(testSet("write-block", false), "write-block"); v.Status != 2 {
		t.Fatalf("fast zero-witness control = %d/%s, want INVALID", v.Status, v.Marker)
	}
	for name, mutate := range map[string]func(*closureRecordSet){
		"zero-hold-only": func(s *closureRecordSet) {
			for i := range s.Executions {
				if s.Executions[i].Arm != "control" {
					continue
				}
				for j := range s.Executions[i].Jobs {
					s.Executions[i].Jobs[j].ControlHoldNS = 0
				}
			}
		},
		"zero-wait": func(s *closureRecordSet) {
			for i := range s.Executions {
				if s.Executions[i].Arm != "control" {
					continue
				}
				for j := range s.Executions[i].Jobs {
					s.Executions[i].Jobs[j].WriterWaitNS = 0
				}
			}
		},
		"zero-commits": func(s *closureRecordSet) {
			for i := range s.Executions {
				if s.Executions[i].Arm != "control" {
					continue
				}
				for j := range s.Executions[i].Jobs {
					s.Executions[i].Jobs[j].BulkCommits = 0
				}
			}
		},
		"healthy-hold": func(s *closureRecordSet) {
			for i := range s.Executions {
				if s.Executions[i].Arm != "healthy" {
					continue
				}
				for j := range s.Executions[i].Jobs {
					s.Executions[i].Jobs[j].ControlHoldNS = 1
				}
			}
		},
	} {
		witness := writeBlockControlSet()
		mutate(witness)
		if v := closureJudgeControl(witness, "write-block"); v.Status != 2 {
			t.Fatalf("%s control = %d/%s, want INVALID", name, v.Status, v.Marker)
		}
	}
	// The actual production calls still answer the independent oracle.
	world := newClosureWorld(t)
	serving := &server.Serving{Effects: &server.Effects{Library: world.lib, DB: world.db}}
	even, err := closureEvenLibraryID(t.Context(), serving)
	if err != nil {
		t.Fatalf("even library: %v", err)
	}
	for _, c := range closureCases {
		ids, total, err := closureInvoke(t.Context(), serving, c, even)
		if err != nil {
			t.Fatalf("case %d: %v", c.ID, err)
		}
		if c.Search == "none" {
			if total < int64(len(ids)) {
				t.Fatalf("list case %d total/items = %d/%d", c.ID, total, len(ids))
			}
			continue
		}
		want := 1
		if c.Search == "common-title" {
			want = 3
		}
		if len(ids) != want {
			t.Fatalf("fts case %d = %v, want %d ids", c.ID, ids, want)
		}
	}
}

func writeBlockControlSet() *closureRecordSet {
	set := testSet("write-block", false)
	for i := range set.Executions {
		if set.Executions[i].Arm != "control" {
			continue
		}
		for j := range set.Executions[i].Jobs {
			job := &set.Executions[i].Jobs[j]
			job.StartNS = 200_000_000
			job.RunningNS = job.AcceptStartNS + job.StartNS
			job.PostAcceptNS = job.RunningNS - job.AcceptEndNS
			job.SucceededNS = job.RunningNS + 10
			job.WriterWaitNS = 150_000_000
			job.ControlHoldNS = 150_000_000
			job.BulkCommits = 1
		}
	}
	return set
}

type closureWorld struct {
	db  *store.DB
	lib *library.Library
}

func newClosureWorld(t *testing.T) *closureWorld {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	lib := library.New(db)
	for _, name := range []string{closureAllLibrary, closureEvenLibrary} {
		if _, err := lib.AddLibrary(t.Context(), library.LibrarySpec{
			Name: name, Defaults: library.LibraryDefaults{NamingLanguage: "en", SearchLanguage: "en", Profile: "hd"},
			Template: []library.TemplateSlot{{Key: "hd", Primary: true}},
		}); err != nil {
			t.Fatalf("AddLibrary %s: %v", name, err)
		}
	}
	gen, err := lib.StageGeneration(t.Context(), closureDataset)
	if err != nil {
		t.Fatalf("StageGeneration: %v", err)
	}
	all, _ := closureLibraryByName(t.Context(), db, closureAllLibrary)
	even, _ := closureLibraryByName(t.Context(), db, closureEvenLibrary)
	for i := range 3 {
		title, err := lib.AddMembership(t.Context(), library.MembershipRequest{
			LibraryID: all, MetadataID: "tvdb:closure-movie-" + string(rune('0'+i)),
			Kind: "movie", Name: "Closure title " + string(rune('0'+i)),
		})
		if err != nil {
			t.Fatalf("AddMembership: %v", err)
		}
		if i%2 == 0 {
			if _, err := lib.AddMembership(t.Context(), library.MembershipRequest{
				LibraryID: even, MetadataID: "tvdb:closure-movie-" + string(rune('0'+i)),
				Kind: "movie", Name: "Closure title " + string(rune('0'+i)),
			}); err != nil {
				t.Fatalf("AddMembership even: %v", err)
			}
		}
		if err := lib.SetAliases(t.Context(), title.TitleID, &gen, []string{closureUniqueAlias(i), closureSharedAlias}); err != nil {
			t.Fatalf("SetAliases: %v", err)
		}
	}
	if err := lib.ActivateGeneration(t.Context(), gen); err != nil {
		t.Fatalf("ActivateGeneration: %v", err)
	}
	return &closureWorld{db: db, lib: lib}
}

func closureLibraryByName(ctx context.Context, db *store.DB, name string) (library.LibraryID, error) {
	var id int64
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM library WHERE name = ?`, name).Scan(&id)
	})
	return library.LibraryID(id), err
}

func TestClosureResources(t *testing.T) {
	p, err := closureReadProcess(1)
	if err != nil {
		t.Fatalf("read process: %v", err)
	}
	if p.RSSEndBytes == 0 || p.HWMBytes == 0 || p.ReadBytesEnd == 0 || p.WriteBytesEnd == 0 {
		t.Fatalf("process readings are zero: %+v", p)
	}
	// A missing reading is never represented as zero.
	if err := validateClosureProcess(closureProcess{}, false); err == nil {
		t.Fatalf("validator accepted an empty process window")
	}
	// written_bytes is the already validated wchar delta.
	w := testWorker(131, 1_000_000)
	w.Resources.WriteBytesStart, w.Resources.WriteBytesEnd = 7, 10
	w.Store.WrittenBytes = 3
	if err := validateClosureStore(&w.Store, w.Resources); err != nil {
		t.Fatalf("store window: %v", err)
	}
	w.Store.WrittenBytes = 4
	if err := validateClosureStore(&w.Store, w.Resources); err == nil {
		t.Fatalf("validator accepted a fabricated written_bytes")
	}
	if _, err := os.Stat("/sys/fs/cgroup/memory.peak"); err == nil {
		c, err := closureReadContainer()
		if err != nil {
			t.Fatalf("read container: %v", err)
		}
		if c.PeakBytes <= 0 || c.CurrentStartBytes <= 0 {
			t.Fatalf("container readings = %+v", c)
		}
	}
	// ---- assigned-root placement: positive per-leaf reached and mutants ----
	t.Run("placement", func(t *testing.T) {
		reached := 0
		base := t.TempDir()
		work := filepath.Join(base, "work")
		if err := os.Mkdir(work, 0o700); err != nil {
			t.Fatal(err)
		}
		p, literal := closurePlacementFixture(t, work)
		reached++
		decoded, err := decodeClosurePlacement(literal)
		if err != nil || decoded != p {
			t.Fatalf("canonical literal decode = %+v/%v, want %+v", decoded, err, p)
		}
		reached++
		closurePlacementStatfs = closureFakeExt4(p.Fsid0, p.Fsid1)
		t.Cleanup(func() { closurePlacementStatfs = syscall.Fstatfs })
		fd, err := closureOpenWorkRoot(work, p, closureMountinfoFor(work, p, 200))
		if err != nil {
			t.Fatalf("held work root: %v", err)
		}
		_ = syscall.Close(fd)
		reached++
		workFD, err := syscall.Open(work, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Close(workFD) })
		// A changed otherwise-valid Wi refuses with the seven identities intact.
		wrongWi := p
		wrongWi.Minor ^= 1
		if err := wrongWi.validateRoot(workFD); closureReason(err) != "placement_object" {
			t.Fatalf("wrong Wi = %v", err)
		}
		reached++
		// A sibling work inode with the same device refuses.
		sibling := filepath.Join(base, "sibling")
		if err := os.Mkdir(sibling, 0o700); err != nil {
			t.Fatal(err)
		}
		var sibSt syscall.Stat_t
		if err := syscall.Stat(sibling, &sibSt); err != nil {
			t.Fatal(err)
		}
		sib := p
		sib.WorkInode = uint64(sibSt.Ino)
		if err := sib.validateRoot(workFD); closureReason(err) != "placement_object" {
			t.Fatalf("sibling inode = %v", err)
		}
		reached++
		// A changed fsid pair refuses after the object matched.
		closurePlacementStatfs = closureFakeExt4(p.Fsid0+1, p.Fsid1)
		if err := p.validateRoot(workFD); closureReason(err) != "placement_filesystem" {
			t.Fatalf("wrong fsid = %v", err)
		}
		closurePlacementStatfs = closureFakeExt4(p.Fsid0, p.Fsid1)
		reached++
		// A non-0700 work directory refuses.
		if err := os.Chmod(work, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := p.validateRoot(workFD); closureReason(err) != "placement_object" {
			t.Fatalf("wrong mode = %v", err)
		}
		if err := os.Chmod(work, 0o700); err != nil {
			t.Fatal(err)
		}
		reached++
		// Mount numbers are namespace-local: the healthy fixture carries a
		// namespace ID different from the host's, and production accepts it.
		healthyMounts := closureMountinfoFor(work, p, 200)
		if err := closureCheckMountinfo(healthyMounts, work, p); err != nil {
			t.Fatalf("namespace-local mount IDs: %v", err)
		}
		// The mount-number-equality mutant rejects those same healthy bytes.
		if closureMountNumberMutant(healthyMounts, work, 100) {
			t.Fatal("mount-number-equality mutant accepted the healthy namespace")
		}
		reached++
		// A writable alias of the same bound object refuses.
		device := fmt.Sprintf("%d:%d", p.Major, p.Minor)
		alias := append(append([]byte{}, healthyMounts...),
			[]byte(fmt.Sprintf("201 1 %s /work %s rw,relatime - ext4 /dev/sda1 rw\n", device, filepath.Join(base, "alias")))...)
		if err := closureCheckMountinfo(alias, work, p); closureReason(err) != "placement_alias" {
			t.Fatalf("writable alias = %v", err)
		}
		reached++
		// Duplicate, read-only, wrong-device and missing binds each refuse.
		dup := append(append([]byte{}, healthyMounts...),
			[]byte(fmt.Sprintf("202 1 %s /work %s rw,relatime - ext4 /dev/sda1 rw\n", device, work))...)
		if err := closureCheckMountinfo(dup, work, p); closureReason(err) != "placement_bind" {
			t.Fatalf("duplicate bind = %v", err)
		}
		ro := []byte(fmt.Sprintf("200 1 %s /work %s ro,relatime - ext4 /dev/sda1 ro\n", device, work))
		if err := closureCheckMountinfo(ro, work, p); closureReason(err) != "placement_bind" {
			t.Fatalf("readonly bind = %v", err)
		}
		otherDev := []byte(fmt.Sprintf("200 1 9:9 /work %s rw,relatime - ext4 /dev/sda1 rw\n", work))
		if err := closureCheckMountinfo(otherDev, work, p); closureReason(err) != "placement_bind" {
			t.Fatalf("wrong device bind = %v", err)
		}
		if err := closureCheckMountinfo(healthyMounts, filepath.Join(base, "elsewhere"), p); closureReason(err) != "placement_bind" {
			t.Fatalf("missing bind = %v", err)
		}
		reached++
		// Grammar faults refuse before any bind decision.
		for _, bad := range [][]byte{
			[]byte("200 1\n"),
			[]byte(fmt.Sprintf("200 1 %s /work %s rw,relatime ext4 /dev/sda1 rw\n", device, work)),
			[]byte(fmt.Sprintf("200 1 %s /work %s rw,relatime - ext4 /dev/sda1\n", device, work)),
			[]byte(fmt.Sprintf("200 1 %s /work %s rw,relatime - ext4 /dev/sda1 rw\n", device, work+"\\400")),
		} {
			if err := closureCheckMountinfo(bad, work, p); closureReason(err) != "placement_mountinfo" {
				t.Fatalf("grammar %q = %v", bad, err)
			}
		}
		reached++
		// Literal shape refusals: cardinality, tag, identities, numbers.
		for _, bad := range []string{
			`["placement1","a","b"]`,
			strings.Replace(string(literal), `"placement1"`, `"placement2"`, 1),
			strings.Replace(string(literal), `"W1"`, `"W8"`, 1),
			strings.Replace(string(literal), `"W1"`, `"Q"`, 1),
			strings.Replace(string(literal), p.Attempt, strings.Repeat("B", 32), 1),
			strings.Replace(string(literal), p.Run, "not-a-run", 1),
			strings.Replace(string(literal), fmt.Sprintf(`"%d"`, p.WorkInode), `"0"`, 1),
			strings.Replace(string(literal), fmt.Sprintf(`"%d"`, p.WorkInode), `"01"`, 1),
			strings.Replace(string(literal), fmt.Sprintf(`"%d"`, p.WorkInode), `"99999999999999999999"`, 1),
			strings.Replace(string(literal), fmt.Sprintf(`"%d"`, p.Major), `"4096"`, 1),
			string(literal) + " []",
			string(literal[:len(literal)-1]),
			string(closureReplaceMember(literal, 10, fmt.Sprintf("%d", p.DomainInode))),
			string(closureReplaceMember(literal, 8, "1048576")),
			string(closureReplaceMember(literal, 11, "4294967296")),
			string(closureReplaceMember(literal, 12, "4294967296")),
			string(closureReplaceMember(literal, 2, strings.Repeat("e", 65))),
		} {
			if _, err := decodeClosurePlacement([]byte(bad)); err == nil {
				t.Fatalf("shape accepted %q", bad)
			}
		}
		reached++
		// The literal must name the independently received run and attempt.
		if err := closurePlacementContext(p, p.Run, strings.Repeat("c", 32)); closureReason(err) != "placement_context" {
			t.Fatalf("attempt context = %v", err)
		}
		if err := closurePlacementContext(p, "bench-20261031T120001Z", p.Attempt); closureReason(err) != "placement_context" {
			t.Fatalf("run context = %v", err)
		}
		if err := closurePlacementContext(p, p.Run, p.Attempt); err != nil {
			t.Fatalf("healthy context = %v", err)
		}
		reached++
		if reached < 12 {
			t.Fatalf("placement leaves reached=%d, want at least 12", reached)
		}
		t.Logf("placement leaves reached=%d", reached)
	})
	t.Run("placement worker fd4", func(t *testing.T) {
		base := t.TempDir()
		work := filepath.Join(base, "work")
		install := filepath.Join(work, "pair-01-slot-1")
		if err := os.MkdirAll(install, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(work, 0o700); err != nil {
			t.Fatal(err)
		}
		p, literal := closurePlacementFixture(t, work)
		closurePlacementStatfs = closureFakeExt4(p.Fsid0, p.Fsid1)
		t.Cleanup(func() { closurePlacementStatfs = syscall.Fstatfs })
		plan := filepath.Join(base, "inputs.json")
		if err := os.WriteFile(plan, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		planFD, err := syscall.Open(plan, syscall.O_RDONLY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatal(err)
		}
		workFD, err := syscall.Open(work, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Close(planFD); _ = syscall.Close(workFD) })
		t.Setenv("BOXSET_CLOSURE_PLACEMENT", string(literal))
		t.Setenv("BOXSET_DATA_DIR", work)
		mounts := func() ([]byte, error) { return closureMountinfoFor(work, p, 200), nil }
		cfg := closureWorkerConfig{dir: install, testMountinfo: mounts, testPlanFD: planFD, testWorkFD: workFD}
		if err := closureWorkerPlacement(cfg); err != nil {
			t.Fatalf("worker fd4 positive: %v", err)
		}
		// The parent→worker alias mutant hands the worker the prepared-plan
		// descriptor instead of the held work root: it must refuse.
		alias := cfg
		alias.testWorkFD = planFD
		if err := closureWorkerPlacement(alias); closureReason(err) != "placement_object" {
			t.Fatalf("parent->worker alias mutant = %v", err)
		}
		// An installation outside the held root refuses.
		outside := cfg
		outside.dir = filepath.Join(base, "sibling")
		if err := closureWorkerPlacement(outside); closureReason(err) != "placement_installation" {
			t.Fatalf("outside installation = %v", err)
		}
		// A symlinked installation component refuses no-follow.
		if err := os.Symlink(base, filepath.Join(work, "link")); err != nil {
			t.Fatal(err)
		}
		linked := cfg
		linked.dir = filepath.Join(work, "link", "pair-01-slot-1")
		if err := closureWorkerPlacement(linked); err == nil {
			t.Fatal("symlinked installation accepted")
		}
	})
	t.Run("placement routes the fixture under the held root", func(t *testing.T) {
		base := t.TempDir()
		work := filepath.Join(base, "work")
		prepared := filepath.Join(base, "prepared")
		public := filepath.Join(base, "public")
		for _, dir := range []string{work, prepared} {
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		p, literal := closurePlacementFixture(t, work)
		closurePlacementStatfs = closureFakeExt4(p.Fsid0, p.Fsid1)
		t.Cleanup(func() { closurePlacementStatfs = syscall.Fstatfs })
		source, files := testSourceSHA(t)
		inputs := testClosureInputs(t, "bench-20261031T110000Z", source, files)
		data, err := json.Marshal(&inputs)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(prepared, "inputs.json"), data, 0o600); err != nil {
			t.Fatal(err)
		}
		identity := closureWriteIdentity(t, base, p.Run, p.Attempt)
		t.Setenv("BOXSET_CLOSURE_PLACEMENT", string(literal))
		t.Setenv("BOXSET_DATA_DIR", work)
		sentinel := errors.New("execution seam reached")
		a := closureAcquisition{
			inputsPath: filepath.Join(prepared, "inputs.json"), planSHA256: sha256Hex(data),
			mode: "aa", run: p.Run, purpose: "acquisition",
			out:          filepath.Join(public, p.Run, "samples", "samples.jsonl"),
			identityPath: identity,
			testMountinfo: func() ([]byte, error) { return closureMountinfoFor(work, p, 200), nil },
			testExecution: func(*closureAcquisition, closureArm, int64, int64, int64, int64) (*closureExecution, error) {
				return nil, sentinel
			},
		}
		var stdout, stderr bytes.Buffer
		if code := acquireClosure(t.Context(), a, &stdout, &stderr); code != exitFail || !strings.Contains(stderr.String(), sentinel.Error()) {
			t.Fatalf("acquisition code=%d stderr=%q", code, stderr.String())
		}
		// The fixture was seeded below the held work root, never below -out.
		if _, err := os.Stat(filepath.Join(work, "fixture", closureManifest)); err != nil {
			t.Fatalf("held-root fixture missing: %v", err)
		}
		if _, err := os.Stat(filepath.Join(public, p.Run, "fixture")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("public fixture exists: %v", err)
		}
		if _, err := os.Stat(a.out); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed execution published samples: %v", err)
		}
		// A wrong Wi refuses before any seed, copy or DB open.
		wrong := filepath.Join(base, "wrong-work")
		if err := os.Mkdir(wrong, 0o700); err != nil {
			t.Fatal(err)
		}
		wrongP, wrongLiteral := closurePlacementFixture(t, wrong)
		wrongP.Minor ^= 1
		wrongLiteral = closureReplaceMember(wrongLiteral, 8, fmt.Sprintf("%d", wrongP.Minor))
		t.Setenv("BOXSET_CLOSURE_PLACEMENT", string(wrongLiteral))
		t.Setenv("BOXSET_DATA_DIR", wrong)
		b := a
		b.out = filepath.Join(public, "bench-20261031T120000Z", "samples", "samples.jsonl")
		b.run = wrongP.Run
		b.identityPath = closureWriteIdentity(t, base, wrongP.Run, wrongP.Attempt)
		b.testMountinfo = func() ([]byte, error) { return closureMountinfoFor(wrong, wrongP, 200), nil }
		stdout.Reset()
		stderr.Reset()
		if code := acquireClosure(t.Context(), b, &stdout, &stderr); code != exitFail || !strings.Contains(stderr.String(), "placement_object") {
			t.Fatalf("wrong Wi code=%d stderr=%q", code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(wrong, "fixture")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("wrong Wi seeded a fixture: %v", err)
		}
	})
}

func TestClosureBenchstat(t *testing.T) {
	set := testSet("aa", false)
	for _, key := range closureBudgetKeys() {
		rows, err := closureBenchstatRows(set, key)
		if err != nil {
			t.Fatalf("%s: %v", key.String(), err)
		}
		if got := strings.Count(rows, " ns/op\n"); got != 20 {
			t.Fatalf("%s rows = %d, want 20", key.String(), got)
		}
		for _, line := range strings.Split(strings.TrimSpace(rows), "\n") {
			if !strings.HasSuffix(line, " ns/op") {
				t.Fatalf("%s row %q is not exact ns/op", key.String(), line)
			}
		}
	}
	broken := testSet("aa", false)
	broken.Executions = broken.Executions[:19]
	if _, err := closureBenchstatRows(broken, closureBudgetKeys()[0]); err == nil {
		t.Fatalf("benchstat accepted a missing execution row")
	}
}

func TestClosureAdmissionClock(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	hasher := auth.NewHasher()
	if _, err := auth.CreateUser(t.Context(), db, hasher, "closure-admin", closureSeedPassword, auth.RoleAdmin); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if err := storebench.CreateProbe(t.Context(), db); err != nil {
		t.Fatalf("CreateProbe: %v", err)
	}
	start := time.Now()
	frames := newClosureJobFrames(start)
	rt, err := jobs.New(db, jobs.Config{Log: func(string, ...any) {}, Publish: frames.publish}, []jobs.Handler{jobs.PruneHandler(db)})
	if err != nil {
		t.Fatalf("jobs.New: %v", err)
	}
	if err := rt.Start(t.Context()); err != nil {
		t.Fatalf("jobs.Start: %v", err)
	}
	t.Cleanup(func() {
		stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = rt.Stop(stop)
	})
	serving := &server.Serving{Effects: &server.Effects{DB: db, Jobs: rt}}
	cfg := closureWorkerConfig{id: 131, kind: "warm", control: true}
	job, hold, commits, err := closureJourney(t.Context(), serving, cfg, 1, start, frames, 1)
	if err != nil {
		t.Fatalf("controlled journey: %v", err)
	}
	if job.StartNS < int64(140*time.Millisecond) {
		t.Fatalf("start %d ns does not include the writer hold", job.StartNS)
	}
	if hold < int64(140*time.Millisecond) || commits < 1 || job.AcceptStartNS >= job.AcceptEndNS {
		t.Fatalf("control witnesses hold=%d commits=%d accept=%d..%d", hold, commits, job.AcceptStartNS, job.AcceptEndNS)
	}
	if job.JobID < 1 || job.RunningNS < job.AcceptEndNS || job.SucceededNS < job.RunningNS {
		t.Fatalf("job journey = %+v", job)
	}
	controlledStart := job.StartNS
	// The same admission without the writer hold is fast: the clock still starts
	// before Accept, but there is no blocking transaction to include.
	plain := closureWorkerConfig{id: 131, kind: "warm"}
	job, hold, _, err = closureJourney(t.Context(), serving, plain, 1, start, frames, 2)
	if err != nil {
		t.Fatalf("plain journey: %v", err)
	}
	if hold != 0 || job.StartNS >= controlledStart {
		t.Fatalf("plain start/hold = %d/%d, controlled start = %d", job.StartNS, hold, controlledStart)
	}
}

func TestClosureJudgeExitStatus(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "closure-judge")
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	cmd.Dir = "."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build judge: %v\n%s", err, out)
	}
	run := func(args ...string) (int, string) {
		cmd := exec.Command(bin, args...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), string(out)
		}
		t.Fatalf("run %v: %v", args, err)
		return -1, ""
	}
	if code, out := run("-closure-judge", filepath.Join(t.TempDir(), "bench-20261029T120000Z")); code != 2 || !strings.Contains(out, "CLOSURE-BENCH-INVALID") {
		t.Fatalf("missing evidence status=%d out=%q", code, out)
	}
	if code, _ := run("-closure-judge", "x", "-expect-control", "unknown"); code != 2 {
		t.Fatalf("unknown control status = %d, want 2", code)
	}
	for _, args := range [][]string{
		{"-closure-judge", "x", "-closure-judge", "y"},
		{"-closure-judge", "x", "-closure", "aa"},
		{"-closure-establish", "-closure-judge", "x"},
		{"-expect-control", "query-slow"},
		{"-closure", "aa", "-closure-rehearse", "-arm", "a1"},
		{"-unknown-flag"},
	} {
		if code, out := run(args...); code != 2 || strings.Contains(out, "CLOSURE-BENCH-PASS") {
			t.Fatalf("argv %v status=%d out=%q", args, code, out)
		}
	}
}

// TestClosureSourceInputs and TestClosureBaseline exercise the canonical
// decoders the acquisition and judge share.
func TestClosureSourceInputs(t *testing.T) {
	inputs := benchprofile.ClosureInputs{
		Schema: 1, Kind: "closure-inputs", Run: "bench-20261029T120000Z",
		CaptureImage: "sha256:" + closureTestDigest, CaptureInputsSHA256: closureTestDigest,
		HarnessSHA256: closureTestDigest, ProtocolSHA256: closureTestDigest, FixtureRecipeSHA256: closureTestDigest,
		SchemaSHA256: closureTestDigest, ToolchainSHA256: closureTestDigest, BenchstatSHA256: closureTestDigest,
		ProfileSHA256: closureTestDigest, EmbeddedShellSHA256: closureTestDigest,
		BaselineDisposition: "first_candidate", BaselineManifestSHA256: "none",
		Head:   benchprofile.Source{Kind: "image", Identity: "sha256:" + closureTestDigest, ArchiveSHA256: closureTestDigest, SourceSHA256: closureTestDigest, Files: []benchprofile.File{{Path: "go.mod", Mode: 420, Bytes: 1, SHA256: closureTestDigest}}},
		Base:   json.RawMessage(`"none"`),
		Builds: []benchprofile.BuildArtifact{{Role: "head", Leaf: "samples/head.bin", SourceSHA256: closureTestDigest, OverlaySHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(false)}, {Role: "query", Leaf: "samples/query.bin", SourceSHA256: closureTestDigest, OverlaySHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: testBuild(true)}},
	}
	// The canonical decoder recomputes source_sha256 from the file array.
	files, _ := json.Marshal(inputs.Head.Files)
	inputs.Head.SourceSHA256 = sha256Hex(files)
	inputs.Builds[0].SourceSHA256 = inputs.Head.SourceSHA256
	inputs.Builds[1].SourceSHA256 = inputs.Head.SourceSHA256
	data, err := json.Marshal(&inputs)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := benchprofile.DecodeClosureInputs(data); err != nil {
		t.Fatalf("decode inputs: %v", err)
	}
	t.Run("prepared reader refusals", func(t *testing.T) {
		base := t.TempDir()
		prepared := filepath.Join(base, "prepared")
		if err := os.Mkdir(prepared, 0o700); err != nil {
			t.Fatal(err)
		}
		source, files := testSourceSHA(t)
		inputs := testClosureInputs(t, "bench-20261031T110000Z", source, files)
		data, err := json.Marshal(&inputs)
		if err != nil {
			t.Fatal(err)
		}
		leaf := filepath.Join(prepared, "inputs.json")
		if err := os.WriteFile(leaf, data, 0o600); err != nil {
			t.Fatal(err)
		}
		digest := sha256Hex(data)
		dirfd, err := syscall.Open(prepared, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = syscall.Close(dirfd) })
		// Positive: the held-descriptor reader returns the exact bytes.
		c, raw, err := closurePreparedReader(dirfd, digest, nil)
		if err != nil || c.Run != inputs.Run || !bytes.Equal(raw, data) {
			t.Fatalf("prepared reader = %v/%v", c.Run, err)
		}
		// Wrong independent digest refuses.
		if _, _, err := closurePreparedReader(dirfd, strings.Repeat("0", 64), nil); closureReason(err) != "inputs_digest" {
			t.Fatalf("wrong digest = %v", err)
		}
		// Symlink substitution refuses no-follow.
		if err := os.Rename(leaf, filepath.Join(prepared, "real.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.json", leaf); err != nil {
			t.Fatal(err)
		}
		if _, _, err := closurePreparedReader(dirfd, digest, nil); err == nil {
			t.Fatal("symlinked manifest accepted")
		}
		if err := os.Remove(leaf); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(prepared, "real.json"), leaf); err != nil {
			t.Fatal(err)
		}
		// A hardlinked manifest refuses the single-link rule.
		if err := os.Link(leaf, filepath.Join(prepared, "extra.json")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := closurePreparedReader(dirfd, digest, nil); closureReason(err) != "inputs_metadata" {
			t.Fatalf("hardlink = %v", err)
		}
		if err := os.Remove(filepath.Join(prepared, "extra.json")); err != nil {
			t.Fatal(err)
		}
		// Wrong mode and missing leaf refuse.
		if err := os.Chmod(leaf, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, _, err := closurePreparedReader(dirfd, digest, nil); closureReason(err) != "inputs_metadata" {
			t.Fatalf("mode = %v", err)
		}
		if err := os.Chmod(leaf, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(leaf); err != nil {
			t.Fatal(err)
		}
		if _, _, err := closurePreparedReader(dirfd, digest, nil); err == nil {
			t.Fatal("missing manifest accepted")
		}
		if err := os.WriteFile(leaf, data, 0o600); err != nil {
			t.Fatal(err)
		}
		// Oversized manifest refuses before decode.
		if err := os.WriteFile(leaf, bytes.Repeat([]byte("x"), (1<<20)+1), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := closurePreparedReader(dirfd, digest, nil); closureReason(err) != "inputs_metadata" {
			t.Fatalf("oversize = %v", err)
		}
		if err := os.WriteFile(leaf, data, 0o600); err != nil {
			t.Fatal(err)
		}
		// A wrong READY digest stops the acquisition before any seed, DB open
		// or execution: zero fixture directories appear anywhere.
		public := filepath.Join(base, "public")
		a := closureAcquisition{
			inputsPath: leaf, planSHA256: strings.Repeat("0", 64),
			mode: "aa", run: "bench-20261031T120000Z", purpose: "acquisition",
			out: filepath.Join(public, "bench-20261031T120000Z", "samples", "samples.jsonl"),
		}
		var stdout, stderr bytes.Buffer
		if code := acquireClosure(t.Context(), a, &stdout, &stderr); code != exitFail || !strings.Contains(stderr.String(), "inputs_digest") {
			t.Fatalf("acquisition code=%d stderr=%q", code, stderr.String())
		}
		if _, err := os.Stat(filepath.Join(public, "bench-20261031T120000Z", "fixture")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused digest seeded a fixture: %v", err)
		}
		// The worker's independent digest refuses before store open too.
		dir := filepath.Join(base, "install")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := closureWorkerConfig{planPath: leaf, planSHA256: strings.Repeat("0", 64),
			armID: "a1", mode: "aa", dir: dir, id: 1, kind: "cold"}
		if code := runClosureWorker(t.Context(), cfg, &stdout); code != exitFail {
			t.Fatalf("worker digest code=%d", code)
		}
		if _, err := os.Stat(filepath.Join(dir, "boxset.db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("refused worker opened a store: %v", err)
		}
		// A leaf changed between the complete read and the re-fstat refuses
		// inputs_changed; the seam perturbs the held inode once, after the read.
		perturb := &closurePreparedReaderHooks{afterRead: func() {
			if err := os.Truncate(leaf, int64(len(data))+1); err != nil {
				t.Fatal(err)
			}
		}}
		if _, _, err := closurePreparedReader(dirfd, digest, perturb); closureReason(err) != "inputs_changed" {
			t.Fatalf("changed leaf = %v", err)
		}
		if err := os.WriteFile(leaf, data, 0o600); err != nil {
			t.Fatal(err)
		}
		// The same refusal stops the acquisition before any fixture, work
		// directory or execution appears.
		changed := closureAcquisition{
			inputsPath: leaf, planSHA256: digest,
			mode: "aa", run: "bench-20261031T120000Z", purpose: "acquisition",
			out:               filepath.Join(public, "bench-20261031T120000Z", "samples", "samples.jsonl"),
			testPreparedHooks: perturb,
		}
		stdout.Reset()
		stderr.Reset()
		if code := acquireClosure(t.Context(), changed, &stdout, &stderr); code != exitFail || !strings.Contains(stderr.String(), "inputs_changed") {
			t.Fatalf("changed acquisition code=%d stderr=%q", code, stderr.String())
		}
		for _, absent := range []string{
			filepath.Join(public, "bench-20261031T120000Z", "fixture"),
			filepath.Join(public, "bench-20261031T120000Z", "work"),
			filepath.Join(public, "bench-20261031T120000Z", "samples", "samples.jsonl"),
		} {
			if _, err := os.Stat(absent); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("changed inputs left %s: %v", absent, err)
			}
		}
	})
	t.Run("sole seven-file overlay ownership", func(t *testing.T) {
		data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "bench-compare.sh"))
		if err != nil {
			t.Fatal(err)
		}
		script := string(data)
		want := "bench/effects/main.go bench/effects/protocol.go bench/effects/workload.go " +
			"bench/effects/closure_fixture.go bench/effects/closure_protocol.go bench/effects/closure_workload.go " +
			"internal/library/list_benchqueryslow.go"
		line := ""
		for _, l := range strings.Split(script, "\n") {
			if strings.HasPrefix(l, "CLOSURE_OVERLAY_FILES=") {
				line = l
			}
		}
		if line != `CLOSURE_OVERLAY_FILES="`+want+`"` {
			t.Fatalf("overlay ownership list = %q", line)
		}
		// Every copy/digest consumer shares the one list; no second hardcoded
		// ownership list survives, and production List/Search stay excluded.
		if strings.Count(script, "for file in $CLOSURE_OVERLAY_FILES; do") != 4 {
			t.Fatal("overlay copy consumers do not share the sole list")
		}
		if !strings.Contains(script, "cat $CLOSURE_OVERLAY_FILES | sha256sum") {
			t.Fatal("overlay digest does not consume the sole list")
		}
		if strings.Contains(script, "internal/library/list.go internal/library/search.go") {
			t.Fatal("nine-file production overlay survived")
		}
		if strings.Contains(script, "build_info()") {
			t.Fatal("host copied-arm build_info survived")
		}
	})
}

// TestClosureJudgeReadsRootOwnedImage runs the judge's image consumer in the
// image's child (uid 1000) against the synthetic run the image build wrote as
// uid 0. The expected owner is the image's, not the process's: a process-uid
// reader stops at record_mutable instead of reaching the record's own refusal.
func TestClosureJudgeReadsRootOwnedImage(t *testing.T) {
	if os.Geteuid() != 1000 {
		t.Skip("the immutable image is read by the image's uid 1000 child")
	}
	if _, err := os.Stat(inputsManifest); err != nil {
		t.Skip("no immutable image manifest")
	}
	const run = "bench-20000101T000000Z"
	t.Setenv("BOXSET_CLOSURE_IMAGE_ROOT", "")
	t.Setenv("BOXSET_CLOSURE_MANIFEST", "")
	t.Setenv("BOXSET_CLOSURE_IMAGE_UID", "")
	im, err := closureImageFor("")
	if err != nil {
		t.Fatalf("image: %v", err)
	}
	if _, err := loadClosureJudgeRun(im, im.RunPath(run)); closureReason(err) != "record_incomplete" {
		t.Fatalf("judge read of %s = %v (%s), want record_incomplete", run, err, closureReason(err))
	}
}

func TestClosureBaseline(t *testing.T) {
	manifest := benchprofile.BaselineManifest{
		Schema: 1, Kind: "closure-baseline", CompatibilitySHA256: closureTestDigest,
		Inputs:         benchprofile.ArtifactRef{Run: "bench-20261029T120000Z", Leaf: "inputs.json", SHA256: closureTestDigest},
		Healthy:        benchprofile.RunRef{Run: "bench-20261029T120001Z", Mode: "aa", SamplesSHA256: closureTestDigest, BeforeSHA256: closureTestDigest, DuringSHA256: closureTestDigest, AfterSHA256: closureTestDigest, InputsSHA256: closureTestDigest, HeadSourceSHA256: closureTestDigest, HealthyBinarySHA256: closureTestDigest, ControlBinarySHA256: closureTestDigest, Verdict: "PASS"},
		Query:          benchprofile.RunRef{Run: "bench-20261029T120002Z", Mode: "query-slow", SamplesSHA256: closureTestDigest, BeforeSHA256: closureTestDigest, DuringSHA256: closureTestDigest, AfterSHA256: closureTestDigest, InputsSHA256: closureTestDigest, HeadSourceSHA256: closureTestDigest, HealthyBinarySHA256: closureTestDigest, ControlBinarySHA256: closureTestDigest, Verdict: "EXPECTED_CONTROL_FAIL"},
		Block:          benchprofile.RunRef{Run: "bench-20261029T120003Z", Mode: "write-block", SamplesSHA256: closureTestDigest, BeforeSHA256: closureTestDigest, DuringSHA256: closureTestDigest, AfterSHA256: closureTestDigest, InputsSHA256: closureTestDigest, HeadSourceSHA256: closureTestDigest, HealthyBinarySHA256: closureTestDigest, ControlBinarySHA256: closureTestDigest, Verdict: "EXPECTED_CONTROL_FAIL"},
		BaselineSource: benchprofile.SourceRef{SourceSHA256: closureTestDigest, ArchiveSHA256: closureTestDigest, InputRun: "bench-20261029T120000Z", SourceLeaf: "head.src.tar"},
		HarnessSHA256:  closureTestDigest, ProtocolSHA256: closureTestDigest, FixtureRecipeSHA256: closureTestDigest,
		FixtureLogicalSHA256: closureTestDigest, SchemaSHA256: closureTestDigest, ToolchainSHA256: closureTestDigest,
		BenchstatSHA256: closureTestDigest, ProfileSHA256: closureTestDigest,
	}
	data, err := json.Marshal(&manifest)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if _, err := benchprofile.DecodeBaselineManifest(data); err != nil {
		t.Fatalf("decode baseline: %v", err)
	}
	manifest.Healthy.Verdict = "FAIL"
	data, _ = json.Marshal(&manifest)
	if _, err := benchprofile.DecodeBaselineManifest(data); err == nil {
		t.Fatalf("decoder accepted a non-PASS healthy reference")
	}
}

// ---- built-judge image fixture -------------------------------------------

func validClosureHost(stage string, run, image, inputs string, base int64) benchprofile.Record {
	host := benchprofile.Host{
		StartUnix: base, EndUnix: base + 1, Observations: 1,
		CPUs: 4, Cores: 4, ThreadsPerCoreMax: 1, NUMANodes: 1,
		MemLimitBytes: 4 << 30, MemSwapLimitBytes: 4 << 30, MemAvailableKiBMin: 4 << 20,
		CpusetMatches: true, ConfigFS: "ext4", ConfigNVMe: true, ConfigEmpty: true, ConfigReadOnly: true,
	}
	if stage == benchprofile.StageDuring {
		host.Observations = 2
	}
	return benchprofile.Record{
		Envelope: benchprofile.Envelope{Schema: 2, Stage: stage, Run: run, Image: image, Inputs: inputs},
		Host:     host,
		Data:     benchprofile.Data{FS: "ext4", NVMe: true, Writable: true, Bound: true, Mounted: true},
	}
}

// writeJudgeImage writes one run and the authoritative baseline under a
// throwaway image root, then returns the root and per-run paths.
func writeJudgeImage(t *testing.T, root string, runs map[string]*closureRecordSet, baseline *benchprofile.BaselineManifest) map[string]string {
	t.Helper()
	paths := map[string]string{}
	type fileEntry struct {
		rel  string
		data []byte
		mode os.FileMode
	}
	var files []fileEntry
	for run, set := range runs {
		dir := filepath.Join(root, "docs", "spikes", "data", run)
		if err := os.MkdirAll(filepath.Join(dir, "samples"), 0o755); err != nil {
			t.Fatal(err)
		}
		paths[run] = dir
		stages := []string{benchprofile.StageBefore, benchprofile.StageDuring, benchprofile.StageAfter}
		for i, stage := range stages {
			record := validClosureHost(stage, run, set.Header.Image, set.Header.Inputs, 1_700_000_000+int64(i))
			data, err := json.Marshal(&record)
			if err != nil {
				t.Fatal(err)
			}
			rel := filepath.Join("docs", "spikes", "data", run, stage+".json")
			files = append(files, fileEntry{rel, data, 0o444})
		}
		samples, err := encodeClosureRecordSet(set)
		if err != nil {
			t.Fatalf("encode %s: %v", run, err)
		}
		files = append(files, fileEntry{filepath.Join("docs", "spikes", "data", run, "samples", "samples.jsonl"), samples, 0o444})
	}
	if baseline != nil {
		data, err := json.Marshal(baseline)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, fileEntry{filepath.Join("docs", "spikes", "data", "closure-baselines", "foundation.json"), data, 0o444})
	}
	var manifest strings.Builder
	for _, f := range files {
		full := filepath.Join(root, f.rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, f.data, f.mode); err != nil {
			t.Fatal(err)
		}
		manifest.WriteString(sha256Hex(f.data))
		manifest.WriteString("  /src/")
		manifest.WriteString(filepath.ToSlash(f.rel))
		manifest.WriteByte('\n')
	}
	manifestPath := filepath.Join(t.TempDir(), "inputs.sha256")
	if err := os.WriteFile(manifestPath, []byte(manifest.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	// Everything the image reads must be owner-held and unwritable.
	for _, dir := range []string{
		filepath.Join(root, "docs"),
		filepath.Join(root, "docs", "spikes"),
		filepath.Join(root, "docs", "spikes", "data"),
	} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	for run := range runs {
		_ = os.Chmod(filepath.Join(root, "docs", "spikes", "data", run), 0o555)
		_ = os.Chmod(filepath.Join(root, "docs", "spikes", "data", run, "samples"), 0o555)
	}
	_ = os.Chmod(filepath.Join(root, "docs", "spikes", "data", "closure-baselines"), 0o555)
	_ = os.Chmod(root, 0o555)
	t.Cleanup(func() {
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
	t.Setenv("BOXSET_CLOSURE_IMAGE_ROOT", root)
	t.Setenv("BOXSET_CLOSURE_MANIFEST", manifestPath)
	t.Setenv("BOXSET_CLOSURE_BASELINE", filepath.Join(root, "docs", "spikes", "data", "closure-baselines", "foundation.json"))
	return paths
}

func writeClosureBaseline(t *testing.T, root string, baseline *benchprofile.BaselineManifest) {
	t.Helper()
	dataDir := filepath.Join(root, "docs", "spikes", "data")
	_ = os.Chmod(dataDir, 0o755)
	data, err := json.Marshal(baseline)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "docs", "spikes", "data", "closure-baselines")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "foundation.json")
	if err := os.WriteFile(path, data, 0o444); err != nil {
		t.Fatal(err)
	}
	manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	entry := sha256Hex(data) + "  /src/docs/spikes/data/closure-baselines/foundation.json\n"
	if err := os.WriteFile(manifestPath, append(manifest, entry...), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(dir, 0o555)
	_ = os.Chmod(dataDir, 0o555)
}

func baselineFor(t *testing.T, healthy, query, block *closureRecordSet, runs map[string]string) *benchprofile.BaselineManifest {
	t.Helper()
	ref := func(set *closureRecordSet, run, mode, verdict string) benchprofile.RunRef {
		dir := runs[run]
		read := func(name string) string {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			return sha256Hex(data)
		}
		return benchprofile.RunRef{
			Run: run, Mode: mode, SamplesSHA256: read(filepath.Join("samples", "samples.jsonl")),
			BeforeSHA256: read("before.json"), DuringSHA256: read("during.json"), AfterSHA256: read("after.json"),
			InputsSHA256: set.Header.SourceInputs, HeadSourceSHA256: set.Header.Arms[0].SourceSHA256,
			HealthyBinarySHA256: set.Header.Arms[0].BinarySHA256, ControlBinarySHA256: set.Header.Arms[1].BinarySHA256,
			Verdict: verdict,
		}
	}
	return &benchprofile.BaselineManifest{
		Schema: 1, Kind: "closure-baseline", CompatibilitySHA256: closureTestDigest,
		Inputs:  benchprofile.ArtifactRef{Run: "bench-20261029T120000Z", Leaf: "inputs.json", SHA256: closureTestDigest},
		Healthy: ref(healthy, healthy.Header.Run, "aa", "PASS"),
		Query:   ref(query, query.Header.Run, "query-slow", "EXPECTED_CONTROL_FAIL"),
		Block:   ref(block, block.Header.Run, "write-block", "EXPECTED_CONTROL_FAIL"),
		BaselineSource: benchprofile.SourceRef{SourceSHA256: closureTestDigest, ArchiveSHA256: closureTestDigest,
			InputRun: "bench-20261029T120000Z", SourceLeaf: "head.src.tar"},
		HarnessSHA256: closureTestDigest, ProtocolSHA256: closureTestDigest,
		FixtureRecipeSHA256: closureTestDigest, FixtureLogicalSHA256: closureTestDigest,
		SchemaSHA256: closureTestDigest, ToolchainSHA256: closureTestDigest,
		BenchstatSHA256: closureTestDigest, ProfileSHA256: closureTestDigest,
	}
}

func testControlSet(mode, run string) *closureRecordSet {
	set := testSet(mode, false)
	set.Header.Run = run
	if mode == "write-block" {
		for i := range set.Executions {
			if set.Executions[i].Arm != "control" {
				continue
			}
			for j := range set.Executions[i].Jobs {
				job := &set.Executions[i].Jobs[j]
				job.StartNS = 200_000_000
				job.RunningNS = job.AcceptStartNS + job.StartNS
				job.PostAcceptNS = job.RunningNS - job.AcceptEndNS
				job.SucceededNS = job.RunningNS + 10
				job.WriterWaitNS = 150_000_000
				job.ControlHoldNS = 150_000_000
				job.BulkCommits = 1
			}
		}
	} else {
		for i := range set.Executions {
			if set.Executions[i].Arm != "control" {
				continue
			}
			for j := range set.Executions[i].Workers {
				for k := range set.Executions[i].Workers[j].Queries {
					for n := range set.Executions[i].Workers[j].Queries[k].Samples {
						c := &set.Executions[i].Workers[j].Queries[k].Samples[n]
						c.ElapsedNS = 30_000_000
						c.EndNS = c.StartNS + c.ElapsedNS
					}
				}
			}
		}
	}
	return set
}

func testSourceSHA(t *testing.T) (string, []benchprofile.File) {
	t.Helper()
	files := []benchprofile.File{{Path: "go.mod", Mode: 420, Bytes: 1, SHA256: closureTestDigest}}
	data, err := json.Marshal(files)
	if err != nil {
		t.Fatal(err)
	}
	return sha256Hex(data), files
}

func testClosureInputs(t *testing.T, run, source string, files []benchprofile.File) benchprofile.ClosureInputs {
	t.Helper()
	build := testBuild(false)
	queryBuild := testBuild(true)
	inputs := benchprofile.ClosureInputs{
		Schema: 1, Kind: "closure-inputs", Run: run, CaptureImage: "sha256:" + closureTestDigest,
		CaptureInputsSHA256: closureTestDigest, HarnessSHA256: closureTestDigest,
		ProtocolSHA256: closureTestDigest, FixtureRecipeSHA256: closureTestDigest,
		SchemaSHA256: closureTestDigest, ToolchainSHA256: closureTestDigest,
		BenchstatSHA256: closureTestDigest, ProfileSHA256: closureTestDigest,
		EmbeddedShellSHA256: closureTestDigest, BaselineDisposition: "first_candidate",
		BaselineManifestSHA256: "none",
		Head: benchprofile.Source{Kind: "image", Identity: "sha256:" + closureTestDigest,
			ArchiveSHA256: closureTestDigest, SourceSHA256: source, Files: files},
		Base: json.RawMessage(`"none"`),
		Builds: []benchprofile.BuildArtifact{
			{Role: "head", Leaf: "samples/head.bin", SourceSHA256: source, OverlaySHA256: closureTestDigest, BinarySHA256: closureTestDigest, Build: build},
			{Role: "query", Leaf: "samples/query.bin", SourceSHA256: source, OverlaySHA256: closureTestDigest, BinarySHA256: strings.Repeat("e", 64), Build: queryBuild},
		},
	}
	return inputs
}

func writeClosureInputs(t *testing.T, root, run string, inputs benchprofile.ClosureInputs) string {
	t.Helper()
	dataDir := filepath.Join(root, "docs", "spikes", "data")
	_ = os.Chmod(dataDir, 0o755)
	data, err := json.Marshal(&inputs)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(dataDir, run)
	_ = os.Chmod(dir, 0o755)
	path := filepath.Join(dir, "inputs.json")
	if err := os.WriteFile(path, data, 0o444); err != nil {
		t.Fatal(err)
	}
	manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	entry := sha256Hex(data) + "  /src/docs/spikes/data/" + run + "/inputs.json\n"
	if err := os.WriteFile(manifestPath, append(manifest, entry...), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(dir, 0o555)
	_ = os.Chmod(dataDir, 0o555)
	return path
}

func TestClosureEstablishAndCandidateJoin(t *testing.T) {
	t.Setenv("BOXSET_CLOSURE_IMAGE", "sha256:"+closureTestDigest)
	source, files := testSourceSHA(t)
	healthy := testSet("aa", false)
	healthy.Header.Run = "bench-20261029T130000Z"
	for i := range healthy.Header.Arms {
		healthy.Header.Arms[i].SourceSHA256 = source
	}
	query := testControlSet("query-slow", "bench-20261029T130001Z")
	block := testControlSet("write-block", "bench-20261029T130002Z")
	for _, set := range []*closureRecordSet{query, block} {
		for i := range set.Header.Arms {
			set.Header.Arms[i].SourceSHA256 = source
		}
	}
	runs := map[string]*closureRecordSet{
		healthy.Header.Run: healthy, query.Header.Run: query, block.Header.Run: block,
	}
	root := t.TempDir()
	paths := map[string]string{}
	for run := range runs {
		paths[run] = filepath.Join(root, "docs", "spikes", "data", run)
	}
	writeJudgeImage(t, root, runs, nil)
	writeClosureInputs(t, root, healthy.Header.Run,
		testClosureInputs(t, "bench-20261029T130000Z", source, files))
	need := closureNeed{
		root: root, run: paths[healthy.Header.Run], queryRun: paths[query.Header.Run],
		blockRun: paths[block.Header.Run], establish: true, inputs: paths[healthy.Header.Run],
	}
	var first, second bytes.Buffer
	if code := closureEstablish(need, &first, &second); code != 0 {
		t.Fatalf("establish status=%d stdout=%s stderr=%s", code, first.String(), second.String())
	}
	if !strings.Contains(first.String(), "CLOSURE-BASELINE-CANDIDATE sha256=") {
		t.Fatalf("establish output = %q", first.String())
	}
	raw := first.String()
	sep := strings.IndexByte(raw, '\n')
	if sep < 0 {
		t.Fatalf("establish output has no marker line")
	}
	suffix := raw[sep+1:]
	if !strings.HasSuffix(suffix, "\n") || strings.HasSuffix(suffix, "\n\n") {
		t.Fatalf("candidate suffix does not end in exactly one LF")
	}
	announced := strings.TrimPrefix(raw[:sep], "CLOSURE-BASELINE-CANDIDATE sha256=")
	sum := sha256.Sum256([]byte(suffix))
	if announced != hex.EncodeToString(sum[:]) {
		t.Fatalf("announced digest does not cover emitted bytes")
	}
	var again bytes.Buffer
	if code := closureEstablish(need, &again, &second); code != 0 {
		t.Fatalf("establish replay status=%d", code)
	}
	if again.String() != first.String() {
		t.Fatalf("establish replay changed the candidate")
	}
	missing := need
	missing.inputs = filepath.Join(root, "missing-input-run")
	var refused bytes.Buffer
	if code := closureEstablish(missing, &refused, &second); code != 2 || !strings.Contains(refused.String(), "inputs_unavailable") {
		t.Fatalf("missing inputs status=%d out=%q", code, refused.String())
	}
	t.Setenv("BOXSET_CLOSURE_IMAGE", "sha256:"+strings.Repeat("f", 64))
	var badPin bytes.Buffer
	if code := closureEstablish(need, &badPin, &second); code != 2 || !strings.Contains(badPin.String(), "image_binding") {
		t.Fatalf("wrong image pin status=%d out=%q", code, badPin.String())
	}
	t.Setenv("BOXSET_CLOSURE_IMAGE", "sha256:"+closureTestDigest)
	// A baseline whose healthy run differs still compares against the candidate
	// source and admits the later candidate only with its comparison.
	candidate := healthy
	baseline := baselineFor(t, healthy, query, block, paths)
	baseline.Healthy.Run = "bench-20261029T129999Z"
	baseline.BaselineSource.SourceSHA256 = strings.Repeat("b", 64)
	compare := testSet("compare", false)
	compare.Header.Arms[0].SourceSHA256 = strings.Repeat("b", 64)
	compare.Header.Arms[1].SourceSHA256 = candidate.Header.Arms[0].SourceSHA256
	if err := closureCompatible(compare, candidate, *baseline); err != nil {
		t.Fatalf("later candidate comparison: %v", err)
	}
	foreign := testControlSet("query-slow", "bench-20261029T130003Z")
	foreign.Header.SourceInputs = strings.Repeat("f", 64)
	if err := closureIdentityJoin(candidate, foreign); err == nil {
		t.Fatalf("foreign control joined the candidate")
	}
}

func TestClosureShellEstablishStaged(t *testing.T) {
	image := "sha256:" + closureTestDigest
	t.Setenv("BOXSET_CLOSURE_IMAGE", image)
	source, files := testSourceSHA(t)
	healthy := testSet("aa", false)
	healthy.Header.Run = "bench-20261029T160000Z"
	healthy.Header.Image = image
	query := testControlSet("query-slow", "bench-20261029T160001Z")
	block := testControlSet("write-block", "bench-20261029T160002Z")
	for _, set := range []*closureRecordSet{healthy, query, block} {
		set.Header.Image = image
		for i := range set.Header.Arms {
			set.Header.Arms[i].SourceSHA256 = source
		}
	}
	runs := map[string]*closureRecordSet{
		healthy.Header.Run: healthy, query.Header.Run: query, block.Header.Run: block,
	}
	root := t.TempDir()
	paths := map[string]string{}
	for run := range runs {
		paths[run] = filepath.Join(root, "docs", "spikes", "data", run)
	}
	writeJudgeImage(t, root, runs, nil)
	inputs := testClosureInputs(t, healthy.Header.Run, source, files)
	inputs.CaptureImage = image
	writeClosureInputs(t, root, healthy.Header.Run, inputs)
	t.Setenv("BOXSET_CLOSURE_IMAGE", image)
	var direct bytes.Buffer
	var directErr bytes.Buffer
	if code := closureEstablish(closureNeed{
		root: root, run: paths[healthy.Header.Run], queryRun: paths[query.Header.Run],
		blockRun: paths[block.Header.Run], establish: true, inputs: paths[healthy.Header.Run],
	}, &direct, &directErr); code != 0 {
		t.Fatalf("direct establish status=%d out=%s err=%s", code, direct.String(), directErr.String())
	}
	candidate := strings.TrimSpace(direct.String())
	if i := strings.IndexByte(candidate, '\n'); i >= 0 {
		candidate = candidate[i+1:]
	}
	baselineParent := t.TempDir()
	baselineDir := filepath.Join(baselineParent, "closure-baselines")
	if err := os.Mkdir(baselineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fakeBin := t.TempDir()
	dockerStub := "#!/bin/sh\nif [ \"$1\" = image ] && [ \"$2\" = inspect ]; then printf '%s\\n' \"$FAKE_DOCKER_IMAGE\"; exit 0; fi\nexit 1\n"
	if err := os.WriteFile(filepath.Join(fakeBin, "docker"), []byte(dockerStub), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "scripts/bench-compare.sh", "establish",
		"--inputs", paths[healthy.Header.Run],
		"--healthy", paths[healthy.Header.Run],
		"--query", paths[query.Header.Run],
		"--block", paths[block.Header.Run])
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(),
		"BOXSET_CLOSURE_IMAGE="+image,
		"BOXSET_CLOSURE_BASELINE_DIR="+baselineDir,
		"FAKE_DOCKER_IMAGE="+image,
		"PATH="+fakeBin+":"+os.Getenv("PATH"),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shell establish: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "CLOSURE-BASELINE-ESTABLISHED") {
		t.Fatalf("shell establish output = %q", out)
	}
	leaf, err := os.ReadFile(filepath.Join(baselineDir, "foundation.json"))
	if err != nil {
		t.Fatalf("published leaf: %v", err)
	}
	if string(leaf) != candidate+"\n" {
		t.Fatalf("published leaf differs from the private candidate")
	}
	published, err := os.Stat(filepath.Join(baselineDir, "foundation.json"))
	if err != nil {
		t.Fatalf("published leaf stat: %v", err)
	}
	if published.Mode().Perm() != 0o600 {
		t.Fatalf("published leaf mode = %v, want 0600", published.Mode().Perm())
	}
	// The image owns the freeze: copy the published leaf, chmod 0444, and only
	// then add its manifest line. Without that line the ordinary judge refuses
	// the baseline as unavailable.
	dataDir := filepath.Join(root, "docs", "spikes", "data")
	if err := os.Chmod(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	baseDir := filepath.Join(dataDir, "closure-baselines")
	if err := os.Mkdir(baseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(baseDir, "foundation.json"), leaf, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(baseDir, "foundation.json"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(baseDir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dataDir, 0o555); err != nil {
		t.Fatal(err)
	}
	var missing, missingErr bytes.Buffer
	if code := judgeClosure(closureNeed{
		root: root, run: paths[healthy.Header.Run], queryRun: paths[query.Header.Run],
		blockRun: paths[block.Header.Run],
	}, &missing, &missingErr); code != 2 || !strings.Contains(missing.String(), "baseline_unavailable") {
		t.Fatalf("missing manifest judge status=%d out=%s err=%s", code, missing.String(), missingErr.String())
	}
	manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	manifest = append(manifest, []byte(sha256Hex(leaf)+"  /src/docs/spikes/data/closure-baselines/foundation.json\n")...)
	if err := os.WriteFile(manifestPath, manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	var ordinary, ordinaryErr bytes.Buffer
	if code := judgeClosure(closureNeed{
		root: root, run: paths[healthy.Header.Run], queryRun: paths[query.Header.Run],
		blockRun: paths[block.Header.Run],
	}, &ordinary, &ordinaryErr); code != 0 {
		t.Fatalf("ordinary judge status=%d out=%s err=%s", code, ordinary.String(), ordinaryErr.String())
	}
	if !strings.Contains(ordinary.String(), "relative_not_applicable") {
		t.Fatalf("ordinary judge output = %q", ordinary.String())
	}
	// A relative baseline directory is absolutized against the repository, not
	// the invoking cwd, and the published directory lives outside the checkout.
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	outsideAbs := t.TempDir()
	if err := os.Chmod(outsideAbs, 0o700); err != nil {
		t.Fatal(err)
	}
	relative, err := filepath.Rel(repoRoot, outsideAbs)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	for depth := 0; depth < 8; depth++ {
		if filepath.Clean(filepath.Join(cwd, relative)) != outsideAbs {
			break
		}
		cwd = filepath.Join(cwd, "deeper")
		if err := os.Mkdir(cwd, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if filepath.Clean(filepath.Join(cwd, relative)) == outsideAbs {
		t.Fatalf("relative baseline case is not discriminating: cwd-anchored %s equals repository-anchored %s",
			filepath.Join(cwd, relative), outsideAbs)
	}
	relativeCmd := exec.Command("sh", filepath.Join(repoRoot, "scripts", "bench-compare.sh"), "establish",
		"--inputs", paths[healthy.Header.Run],
		"--healthy", paths[healthy.Header.Run],
		"--query", paths[query.Header.Run],
		"--block", paths[block.Header.Run])
	relativeCmd.Dir = cwd
	relativeCmd.Env = append(os.Environ(),
		"BOXSET_CLOSURE_IMAGE="+image,
		"BOXSET_CLOSURE_BASELINE_DIR="+relative,
		"FAKE_DOCKER_IMAGE="+image,
		"PATH="+fakeBin+":"+os.Getenv("PATH"),
	)
	relativeOut, err := relativeCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("relative establish: %v\n%s", err, relativeOut)
	}
	if !strings.Contains(string(relativeOut), "CLOSURE-BASELINE-ESTABLISHED") {
		t.Fatalf("relative establish output = %q", relativeOut)
	}
	relativeLeaf, err := os.ReadFile(filepath.Join(outsideAbs, "foundation.json"))
	if err != nil {
		t.Fatalf("relative published leaf: %v", err)
	}
	if string(relativeLeaf) != candidate+"\n" {
		t.Fatalf("relative published leaf differs from the private candidate")
	}
}

func TestClosureLaterCandidateBuilt(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "judge")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := func(args ...string) (int, string) {
		cmd := exec.Command(bin, args...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("run %v: %v", args, err)
		}
		return exit.ExitCode(), string(out)
	}
	candidate := testSet("aa", false)
	candidate.Header.Run = "bench-20261029T140000Z"
	baselineRun := testSet("aa", false)
	baselineRun.Header.Run = "bench-20261029T125959Z"
	query := testControlSet("query-slow", "bench-20261029T140001Z")
	block := testControlSet("write-block", "bench-20261029T140002Z")
	compare := testSet("compare", false)
	compare.Header.Run = "bench-20261029T140003Z"
	runs := map[string]*closureRecordSet{
		candidate.Header.Run: candidate, baselineRun.Header.Run: baselineRun,
		query.Header.Run: query, block.Header.Run: block, compare.Header.Run: compare,
	}
	root := t.TempDir()
	paths := map[string]string{}
	for name := range runs {
		paths[name] = filepath.Join(root, "docs", "spikes", "data", name)
	}
	writeJudgeImage(t, root, runs, nil)
	baseline := baselineFor(t, baselineRun, query, block, paths)
	baseline.BaselineSource.SourceSHA256 = strings.Repeat("b", 64)
	writeClosureBaseline(t, root, baseline)
	args := []string{"-closure-judge", paths[candidate.Header.Run],
		"-query-run", paths[query.Header.Run], "-block-run", paths[block.Header.Run]}
	if code, out := run(args...); code != 2 || !strings.Contains(out, "comparison_missing") {
		t.Fatalf("missing comparison status=%d out=%q", code, out)
	}
	args = append(args, "-compare-run", paths[compare.Header.Run])
	code, out := run(args...)
	if code != 0 || !strings.Contains(out, "relative=comparison_required") || !strings.Contains(out, "CLOSURE-BENCH-PASS") {
		t.Fatalf("later candidate status=%d out=%q", code, out)
	}
}

func TestClosureJudgeBuiltStatus(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "judge")
	build := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	run := func(need ...string) (int, string) {
		cmd := exec.Command(bin, need...)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("run %v: %v", need, err)
		}
		return exit.ExitCode(), string(out)
	}
	// PASS through the built binary.
	healthy := testSet("aa", false)
	query := testControlSet("query-slow", "bench-20261029T120001Z")
	block := testControlSet("write-block", "bench-20261029T120002Z")
	runs := map[string]*closureRecordSet{
		healthy.Header.Run: healthy, query.Header.Run: query, block.Header.Run: block,
	}
	root := t.TempDir()
	paths := map[string]string{
		healthy.Header.Run: filepath.Join(root, "docs", "spikes", "data", healthy.Header.Run),
		query.Header.Run:   filepath.Join(root, "docs", "spikes", "data", query.Header.Run),
		block.Header.Run:   filepath.Join(root, "docs", "spikes", "data", block.Header.Run),
	}
	writeJudgeImage(t, root, runs, nil)
	writeClosureBaseline(t, root, baselineFor(t, healthy, query, block, paths))
	code, out := run("-closure-judge", paths[healthy.Header.Run],
		"-query-run", paths[query.Header.Run], "-block-run", paths[block.Header.Run])
	if code != 0 || !strings.Contains(out, "CLOSURE-BENCH-PASS") {
		t.Fatalf("PASS status=%d out=%q", code, out)
	}
	// A control run used as the candidate is INVALID, never a relative PASS.
	code, out = run("-closure-judge", paths[query.Header.Run],
		"-query-run", paths[query.Header.Run], "-block-run", paths[block.Header.Run])
	if code != 2 || strings.Contains(out, "CLOSURE-BENCH-PASS") {
		t.Fatalf("non-aa candidate status=%d out=%q", code, out)
	}
	// FAIL through the built binary: an over-budget healthy run.
	failing := testSet("aa", false)
	for i := range failing.Executions {
		for j := range failing.Executions[i].Workers {
			for k := range failing.Executions[i].Workers[j].Queries {
				for n := range failing.Executions[i].Workers[j].Queries[k].Samples {
					c := &failing.Executions[i].Workers[j].Queries[k].Samples[n]
					c.ElapsedNS = 30_000_000
					c.EndNS = c.StartNS + c.ElapsedNS
				}
			}
		}
	}
	fq := testControlSet("query-slow", "bench-20261029T120011Z")
	fb := testControlSet("write-block", "bench-20261029T120012Z")
	fruns := map[string]*closureRecordSet{failing.Header.Run: failing, fq.Header.Run: fq, fb.Header.Run: fb}
	froot := t.TempDir()
	fpaths := map[string]string{
		failing.Header.Run: filepath.Join(froot, "docs", "spikes", "data", failing.Header.Run),
		fq.Header.Run:      filepath.Join(froot, "docs", "spikes", "data", fq.Header.Run),
		fb.Header.Run:      filepath.Join(froot, "docs", "spikes", "data", fb.Header.Run),
	}
	writeJudgeImage(t, froot, fruns, nil)
	writeClosureBaseline(t, froot, baselineFor(t, failing, fq, fb, fpaths))
	code, out = run("-closure-judge", fpaths[failing.Header.Run],
		"-query-run", fpaths[fq.Header.Run], "-block-run", fpaths[fb.Header.Run])
	if code != 1 || !strings.Contains(out, "CLOSURE-BENCH-FAIL") {
		t.Fatalf("FAIL status=%d out=%q", code, out)
	}
}

// ---- execution-only judgment ----------------------------------------------

// execOnlyDeclarationBytes is the exact declaration the runner publishes: the
// same fixed keys and values the shell publication fixture asserts byte-for-byte.
func execOnlyDeclarationBytes(run, image, inputs string) []byte {
	return []byte(fmt.Sprintf(`{"declaration":"execution-only","window":"non-reserved","budget_valid":false,"run":"%s","image":"%s","inputs":"%s","protocol":"closure-v1"}`+"\n",
		run, image, inputs))
}

// writeExecOnlyDeclaration adds one declaration leaf to an already-written
// judge image. listed=false keeps it out of the manifest and mode 0644 makes
// it mutable: both exist, neither is readable through the image.
func writeExecOnlyDeclaration(t *testing.T, root, run string, data []byte, listed bool, mode os.FileMode) {
	t.Helper()
	dir := filepath.Join(root, "docs", "spikes", "data", run)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "execution-only.json"), data, mode); err != nil {
		t.Fatal(err)
	}
	if listed {
		manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
		manifest, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		entry := sha256Hex(data) + "  /src/docs/spikes/data/" + run + "/execution-only.json\n"
		if err := os.WriteFile(manifestPath, append(manifest, entry...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
}

// patchExecOnlyRecords rewrites one run's three stage records in place with
// mutate applied to each and refreshes their manifest lines: the honest host
// facts of the authorized non-reserved host are ineligible under the reference
// profile, and only the execution-only loader path admits them.
func patchExecOnlyRecords(t *testing.T, root, run string, mutate func(*benchprofile.Record)) {
	t.Helper()
	dir := filepath.Join(root, "docs", "spikes", "data", run)
	manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
	manifest, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(manifest), "\n")
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, stage := range []string{"before", "during", "after"} {
		path := filepath.Join(dir, stage+".json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := benchprofile.DecodeRecord(data)
		if err != nil {
			t.Fatal(err)
		}
		mutate(&rec)
		out, err := json.Marshal(&rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, out, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		suffix := "  /src/docs/spikes/data/" + run + "/" + stage + ".json"
		for i, line := range lines {
			if strings.HasSuffix(line, suffix) {
				lines[i] = sha256Hex(out) + suffix
			}
		}
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manifestPath, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// execOnlyEligibilityMutantBin builds the judge from a one-file overlay that
// reintroduces the unconditional reserved-window eligibility call on the
// execution-only loader path: the honest overlap fixture must exit 2 overlap.
func execOnlyEligibilityMutantBin(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile("closure_protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	old := "if !executionOnly {\n\t\tif err := benchprofile.CheckDataEligibility(run, records); err != nil {\n\t\t\treturn nil, err\n\t\t}\n\t}"
	replacement := "if err := benchprofile.CheckDataEligibility(run, records); err != nil {\n\t\treturn nil, err\n\t}"
	patched := bytes.Replace(src, []byte(old), []byte(replacement), 1)
	if bytes.Equal(patched, src) {
		t.Fatal("the loader holds no eligibility skip to reintroduce")
	}
	dir := t.TempDir()
	mutPath := filepath.Join(dir, "closure_protocol.go")
	if err := os.WriteFile(mutPath, patched, 0o644); err != nil {
		t.Fatal(err)
	}
	abs, err := filepath.Abs("closure_protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayPath, []byte(fmt.Sprintf(`{"Replace":{%q:%q}}`, abs, mutPath)), 0o644); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "judge-mutant")
	build := exec.Command("go", "build", "-trimpath", "-overlay", overlayPath, "-o", bin, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOTOOLCHAIN=local")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("mutant build: %v\n%s", err, out)
	}
	return bin
}

// execOnlyCrossing runs one real bench-compare.sh establish over the source
// runs and reports its status, combined output and whether a baseline leaf or
// candidate survived: the TestClosureShellEstablishStaged fake-docker harness.
func execOnlyCrossing(t *testing.T, script, healthy, query, block, inputs, baselineDir, image, fakeBin string) (int, string, bool) {
	t.Helper()
	cmd := exec.Command("sh", script, "establish",
		"--inputs", inputs, "--healthy", healthy, "--query", query, "--block", block)
	cmd.Dir = filepath.Join("..", "..")
	cmd.Env = append(os.Environ(),
		"BOXSET_CLOSURE_IMAGE="+image,
		"BOXSET_CLOSURE_BASELINE_DIR="+baselineDir,
		"FAKE_DOCKER_IMAGE="+image,
		"PATH="+fakeBin+":"+os.Getenv("PATH"),
	)
	out, err := cmd.CombinedOutput()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("shell establish: %v\n%s", err, out)
	}
	published := false
	if _, err := os.Stat(filepath.Join(baselineDir, "foundation.json")); err == nil {
		published = true
	}
	candidates, _ := filepath.Glob(filepath.Join(baselineDir, ".candidate.*"))
	return code, string(out), published || len(candidates) > 0
}

type execOnlyWorld struct {
	root    string
	paths   map[string]string
	healthy *closureRecordSet
	query   *closureRecordSet
	block   *closureRecordSet
}

func newExecOnlyWorld(t *testing.T, healthy, query, block *closureRecordSet) *execOnlyWorld {
	t.Helper()
	runs := map[string]*closureRecordSet{
		healthy.Header.Run: healthy, query.Header.Run: query, block.Header.Run: block,
	}
	root := t.TempDir()
	paths := writeJudgeImage(t, root, runs, nil)
	return &execOnlyWorld{root: root, paths: paths, healthy: healthy, query: query, block: block}
}

func defaultExecOnlySets() (*closureRecordSet, *closureRecordSet, *closureRecordSet) {
	return testSet("aa", false),
		testControlSet("query-slow", "bench-20261029T120001Z"),
		testControlSet("write-block", "bench-20261029T120002Z")
}

func newDefaultExecOnlyWorld(t *testing.T) *execOnlyWorld {
	t.Helper()
	healthy, query, block := defaultExecOnlySets()
	return newExecOnlyWorld(t, healthy, query, block)
}

func (w *execOnlyWorld) declare(t *testing.T, set *closureRecordSet) {
	t.Helper()
	writeExecOnlyDeclaration(t, w.root, set.Header.Run,
		execOnlyDeclarationBytes(set.Header.Run, set.Header.Image, set.Header.Inputs), true, 0o444)
}

func (w *execOnlyWorld) need() closureNeed {
	return closureNeed{root: w.root, run: w.paths[w.healthy.Header.Run],
		queryRun: w.paths[w.query.Header.Run], blockRun: w.paths[w.block.Header.Run], executionOnly: true}
}

func execOnlyJudge(t *testing.T, n closureNeed) (int, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := judgeClosure(n, &stdout, &stderr)
	return code, stdout.String()
}

func execOnlyRefusal(t *testing.T, n closureNeed, reason string) {
	t.Helper()
	code, out := execOnlyJudge(t, n)
	if code != 2 || out != "CLOSURE-BENCH-INVALID reason="+reason+"\n" {
		t.Fatalf("refusal = %d %q, want 2 reason=%s", code, out, reason)
	}
}

func TestClosureExecutionOnly(t *testing.T) {
	t.Run("aa execution pass without baseline or budget verdict", func(t *testing.T) {
		w := newDefaultExecOnlyWorld(t)
		w.declare(t, w.healthy)
		w.declare(t, w.query)
		w.declare(t, w.block)
		code, out := execOnlyJudge(t, w.need())
		if code != 0 || out != "CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false\n" {
			t.Fatalf("execution-only aa = %d %q", code, out)
		}
	})
	t.Run("over-budget and noisy samples never earn a budget verdict", func(t *testing.T) {
		healthy, query, block := defaultExecOnlySets()
		setArmElapsed(healthy, "a1", 30_000_000)
		setArmElapsed(healthy, "a2", 60_000_000)
		if v := closureJudge(healthy); v.Status == 0 {
			t.Fatalf("the mutated samples must not pass ordinary judgment: %v", v)
		}
		w := newExecOnlyWorld(t, healthy, query, block)
		w.declare(t, w.healthy)
		w.declare(t, w.query)
		w.declare(t, w.block)
		code, out := execOnlyJudge(t, w.need())
		if code != 0 || out != "CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false\n" {
			t.Fatalf("over-budget execution-only = %d %q", code, out)
		}
		ordinary := w.need()
		ordinary.executionOnly = false
		execOnlyRefusal(t, ordinary, "execution_only_run")
	})
	t.Run("query-slow execution identity without the control predicate", func(t *testing.T) {
		healthy, query, block := defaultExecOnlySets()
		w := newExecOnlyWorld(t, healthy, query, block)
		w.declare(t, w.query)
		n := closureNeed{root: w.root, run: w.paths[query.Header.Run], expect: "query-slow", executionOnly: true}
		code, out := execOnlyJudge(t, n)
		if code != 0 || out != "CLOSURE-EXECUTION-PASS kind=query-slow window=non-reserved budget_valid=false\n" {
			t.Fatalf("query-slow execution-only = %d %q", code, out)
		}
		// A control whose samples never slow down fails the ordinary predicate;
		// the execution-only judge still verifies its execution identity.
		fast := testSet("query-slow", false)
		fast.Header.Run = "bench-20261029T120011Z"
		if v := closureJudgeControl(fast, "query-slow"); v.Status != 1 {
			t.Fatalf("fast control ordinary verdict = %d, want predicate FAIL", v.Status)
		}
		w2 := newExecOnlyWorld(t, healthy, fast, block)
		w2.declare(t, fast)
		n2 := closureNeed{root: w2.root, run: w2.paths[fast.Header.Run], expect: "query-slow", executionOnly: true}
		code, out = execOnlyJudge(t, n2)
		if code != 0 || out != "CLOSURE-EXECUTION-PASS kind=query-slow window=non-reserved budget_valid=false\n" {
			t.Fatalf("fast control execution-only = %d %q", code, out)
		}
	})
	t.Run("write-block execution identity and missing write witnesses", func(t *testing.T) {
		healthy, query, block := defaultExecOnlySets()
		w := newExecOnlyWorld(t, healthy, query, block)
		w.declare(t, w.block)
		n := closureNeed{root: w.root, run: w.paths[block.Header.Run], expect: "write-block", executionOnly: true}
		code, out := execOnlyJudge(t, n)
		if code != 0 || out != "CLOSURE-EXECUTION-PASS kind=write-block window=non-reserved budget_valid=false\n" {
			t.Fatalf("write-block execution-only = %d %q", code, out)
		}
		for _, c := range []struct {
			name   string
			mutate func(*closureRecordSet)
			reason string
		}{
			{"control witness absent", func(s *closureRecordSet) {
				for i := range s.Executions {
					if s.Executions[i].Arm != "control" {
						continue
					}
					for j := range s.Executions[i].Jobs {
						job := &s.Executions[i].Jobs[j]
						job.ControlHoldNS, job.WriterWaitNS, job.BulkCommits = 0, 0, 0
					}
				}
			}, "control_witness"},
			{"healthy witness spoiled", func(s *closureRecordSet) {
				for i := range s.Executions {
					if s.Executions[i].Arm != "healthy" {
						continue
					}
					s.Executions[i].Jobs[0].ControlHoldNS = 5
				}
			}, "healthy_witness"},
		} {
			t.Run(c.name, func(t *testing.T) {
				h2, q2, b2 := defaultExecOnlySets()
				c.mutate(b2)
				w2 := newExecOnlyWorld(t, h2, q2, b2)
				w2.declare(t, b2)
				n2 := closureNeed{root: w2.root, run: w2.paths[b2.Header.Run], expect: "write-block", executionOnly: true}
				execOnlyRefusal(t, n2, c.reason)
			})
		}
	})
	t.Run("missing declaration refuses", func(t *testing.T) {
		w := newDefaultExecOnlyWorld(t)
		execOnlyRefusal(t, w.need(), "declaration_missing")
		w.declare(t, w.healthy)
		w.declare(t, w.block)
		execOnlyRefusal(t, w.need(), "declaration_missing")
	})
	t.Run("mismatched declaration refuses", func(t *testing.T) {
		for _, c := range []struct{ name, run, image, inputs string }{
			{"run", "bench-20261029T129999Z", "sha256:" + closureTestDigest, closureTestDigest},
			{"image", "bench-20261029T120000Z", "sha256:" + strings.Repeat("f", 64), closureTestDigest},
			{"inputs", "bench-20261029T120000Z", "sha256:" + closureTestDigest, strings.Repeat("f", 64)},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newDefaultExecOnlyWorld(t)
				writeExecOnlyDeclaration(t, w.root, w.healthy.Header.Run,
					execOnlyDeclarationBytes(c.run, c.image, c.inputs), true, 0o444)
				w.declare(t, w.query)
				w.declare(t, w.block)
				execOnlyRefusal(t, w.need(), "declaration_mismatch")
			})
		}
	})
	t.Run("unreadable declaration refuses every consumer", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			listed bool
			mode   os.FileMode
		}{
			{"mutable", true, 0o644},
			{"unlisted", false, 0o444},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newDefaultExecOnlyWorld(t)
				writeExecOnlyDeclaration(t, w.root, w.healthy.Header.Run,
					execOnlyDeclarationBytes(w.healthy.Header.Run, w.healthy.Header.Image, w.healthy.Header.Inputs),
					c.listed, c.mode)
				execOnlyRefusal(t, w.need(), "declaration_unavailable")
				ordinary := w.need()
				ordinary.executionOnly = false
				execOnlyRefusal(t, ordinary, "execution_only_run")
			})
		}
	})
	t.Run("malformed declaration never gates the ordinary refusal", func(t *testing.T) {
		good := execOnlyDeclarationBytes("bench-20261029T120000Z", "sha256:"+closureTestDigest, closureTestDigest)
		replace := func(old, new string) []byte {
			return bytes.Replace(good, []byte(old), []byte(new), 1)
		}
		for _, c := range []struct {
			name   string
			data   []byte
			reason string
		}{
			{"not json", []byte("not-json\n"), "declaration_malformed"},
			{"budget valid", replace(`"budget_valid":false`, `"budget_valid":true`), "declaration_invalid"},
			{"reserved window", replace(`"window":"non-reserved"`, `"window":"reserved"`), "declaration_invalid"},
			{"wrong kind", replace(`"declaration":"execution-only"`, `"declaration":"budget"`), "declaration_invalid"},
			{"wrong protocol", replace(`"protocol":"closure-v1"`, `"protocol":"closure-v2"`), "declaration_invalid"},
			{"extra key", replace(`"protocol":"closure-v1"}`, `"protocol":"closure-v1","extra":1}`), "declaration_unexpected"},
			{"missing key", replace(`,"protocol":"closure-v1"`, ``), "declaration_incomplete"},
			{"duplicate key", replace(`{"declaration":`, `{"declaration":"execution-only","declaration":`), "declaration_malformed"},
			{"trailing object", append(append([]byte{}, good...), []byte("{}\n")...), "declaration_trailing"},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newDefaultExecOnlyWorld(t)
				writeExecOnlyDeclaration(t, w.root, w.healthy.Header.Run, c.data, true, 0o444)
				execOnlyRefusal(t, w.need(), c.reason)
				// F1: the ordinary judge refuses the declared run even though
				// the declaration cannot be parsed; refusal never depends on it.
				ordinary := w.need()
				ordinary.executionOnly = false
				execOnlyRefusal(t, ordinary, "execution_only_run")
			})
		}
	})
	t.Run("ordinary judge refuses declared runs beside a baseline", func(t *testing.T) {
		w := newDefaultExecOnlyWorld(t)
		w.declare(t, w.healthy)
		writeClosureBaseline(t, w.root, baselineFor(t, w.healthy, w.query, w.block, w.paths))
		ordinary := w.need()
		ordinary.executionOnly = false
		code, out := execOnlyJudge(t, ordinary)
		if code != 2 || out != "CLOSURE-BENCH-INVALID reason=execution_only_run\n" || strings.Contains(out, "CLOSURE-BENCH-PASS") {
			t.Fatalf("declared candidate = %d %q", code, out)
		}
		w2 := newDefaultExecOnlyWorld(t)
		w2.declare(t, w2.query)
		writeClosureBaseline(t, w2.root, baselineFor(t, w2.healthy, w2.query, w2.block, w2.paths))
		ordinary2 := w2.need()
		ordinary2.executionOnly = false
		execOnlyRefusal(t, ordinary2, "execution_only_run")
	})
	t.Run("establish refuses declared runs including unreadable and malformed", func(t *testing.T) {
		t.Setenv("BOXSET_CLOSURE_IMAGE", "sha256:"+closureTestDigest)
		source, files := testSourceSHA(t)
		for _, c := range []struct {
			name   string
			data   []byte
			listed bool
			mode   os.FileMode
		}{
			{"valid", nil, true, 0o444},
			{"malformed", []byte("not-json\n"), true, 0o444},
			{"unreadable", nil, true, 0o644},
			{"oversized", bytes.Repeat([]byte("x"), 65537), true, 0o444},
		} {
			t.Run(c.name, func(t *testing.T) {
				healthy := testSet("aa", false)
				healthy.Header.Run = "bench-20261029T130000Z"
				query := testControlSet("query-slow", "bench-20261029T130001Z")
				block := testControlSet("write-block", "bench-20261029T130002Z")
				for _, set := range []*closureRecordSet{healthy, query, block} {
					for i := range set.Header.Arms {
						set.Header.Arms[i].SourceSHA256 = source
					}
				}
				w := newExecOnlyWorld(t, healthy, query, block)
				data := c.data
				if data == nil {
					data = execOnlyDeclarationBytes(healthy.Header.Run, healthy.Header.Image, healthy.Header.Inputs)
				}
				writeExecOnlyDeclaration(t, w.root, healthy.Header.Run, data, c.listed, c.mode)
				writeClosureInputs(t, w.root, healthy.Header.Run,
					testClosureInputs(t, "bench-20261029T130000Z", source, files))
				n := closureNeed{root: w.root, run: w.paths[healthy.Header.Run],
					queryRun: w.paths[query.Header.Run], blockRun: w.paths[block.Header.Run],
					establish: true, inputs: w.paths[healthy.Header.Run]}
				var stdout, stderr bytes.Buffer
				if code := judgeClosure(n, &stdout, &stderr); code != 2 ||
					stdout.String() != "CLOSURE-BENCH-INVALID reason=execution_only_run\n" {
					t.Fatalf("establish declared = %d %q", code, stdout.String())
				}
			})
		}
	})
	t.Run("wrong control mode and binary refuse", func(t *testing.T) {
		w := newDefaultExecOnlyWorld(t)
		w.declare(t, w.healthy)
		n := closureNeed{root: w.root, run: w.paths[w.healthy.Header.Run], expect: "query-slow", executionOnly: true}
		execOnlyRefusal(t, n, "control_mode")
		// Below the wire: two arms sharing one build digest cannot prove a
		// distinct control binary. The shared identity rule refuses them.
		q := testSet("query-slow", false)
		q.Header.Arms[1].Build = q.Header.Arms[0].Build
		if err := closureControlIdentity(q, "query-slow"); closureReason(err) != "control_binary" {
			t.Fatalf("identical control build = %v, want control_binary", err)
		}
	})
	t.Run("missing load witness refuses", func(t *testing.T) {
		w := newDefaultExecOnlyWorld(t)
		w.declare(t, w.healthy)
		w.declare(t, w.query)
		w.declare(t, w.block)
		// The encoder refuses a zero load window, so the spoiled wire is patched
		// into the image directly: the judge must still refuse the missing witness.
		samplesPath := filepath.Join(w.paths[w.healthy.Header.Run], "samples", "samples.jsonl")
		data, err := os.ReadFile(samplesPath)
		if err != nil {
			t.Fatal(err)
		}
		patched := bytes.Replace(data, []byte(`"operations":[1,1]`), []byte(`"operations":[0,1]`), 1)
		if bytes.Equal(patched, data) {
			t.Fatal("the wire holds no load operations token to spoil")
		}
		samplesDir := filepath.Dir(samplesPath)
		if err := os.Chmod(samplesDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(samplesPath, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(samplesPath, patched, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(samplesPath, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(samplesDir, 0o555); err != nil {
			t.Fatal(err)
		}
		manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
		manifest, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		suffix := "  /src/docs/spikes/data/" + w.healthy.Header.Run + "/samples/samples.jsonl"
		var lines []string
		for _, line := range strings.Split(string(manifest), "\n") {
			if strings.HasSuffix(line, suffix) {
				line = sha256Hex(patched) + suffix
			}
			lines = append(lines, line)
		}
		if err := os.WriteFile(manifestPath, []byte(strings.Join(lines, "\n")), 0o644); err != nil {
			t.Fatal(err)
		}
		execOnlyRefusal(t, w.need(), "load_witness")
	})
	t.Run("flag combinations", func(t *testing.T) {
		for _, c := range []struct {
			args     []string
			conflict bool
		}{
			{[]string{"-execution-only"}, true},
			{[]string{"-closure-judge", "x", "-execution-only"}, false},
			{[]string{"-closure-judge", "x", "-execution-only", "-expect-control", "query-slow"}, false},
			{[]string{"-closure-judge", "x", "-execution-only", "-query-run", "q", "-block-run", "b"}, false},
			{[]string{"-closure-judge", "x", "-execution-only", "-closure-establish", "-closure-inputs", "y"}, true},
			{[]string{"-closure-judge", "x", "-execution-only", "-compare-run", "y"}, true},
			{[]string{"-closure-judge", "x", "-execution-only", "-execution-only"}, true},
		} {
			var buf bytes.Buffer
			if got := closureFlagConflict(c.args, io.Discard, &buf); got != c.conflict {
				t.Fatalf("argv %v conflict=%v, want %v", c.args, got, c.conflict)
			}
		}
	})
	t.Run("honest non-reference host facts reach execution pass", func(t *testing.T) {
		for _, c := range []struct {
			name   string
			mutate func(*benchprofile.Record)
			reason string
		}{
			{"overlap", func(r *benchprofile.Record) {
				r.Host.ForeignAllowedMax = 2
				r.Host.ForeignRunnableMax = 1
			}, "overlap"},
			{"swap delta", func(r *benchprofile.Record) {
				r.Host.SwapInEnd = r.Host.SwapInStart + 7
				r.Host.SwapOutEnd = r.Host.SwapOutStart + 3
			}, "swap"},
			{"smt siblings", func(r *benchprofile.Record) {
				r.Host.ThreadsPerCoreMax = 2
				r.Host.SiblingsOutsideSet = 4
				r.Host.SiblingRunnableMax = 1
			}, "smt"},
			{"mdraid storage", func(r *benchprofile.Record) {
				r.Data.NVMe = false
			}, "data_filesystem"},
		} {
			t.Run(c.name, func(t *testing.T) {
				healthy, query, block := defaultExecOnlySets()
				w := newExecOnlyWorld(t, healthy, query, block)
				for _, set := range []*closureRecordSet{healthy, query, block} {
					patchExecOnlyRecords(t, w.root, set.Header.Run, c.mutate)
					w.declare(t, set)
				}
				// The fixture is genuinely ineligible: the reserved-window call
				// refuses these exact records with its own first-failing rule, so
				// reintroducing it on the execution-only path would exit 2 here.
				im, err := closureImageFor(w.root)
				if err != nil {
					t.Fatal(err)
				}
				for _, set := range []*closureRecordSet{healthy, query, block} {
					in, err := loadClosureJudgeRunMode(im, w.paths[set.Header.Run], true)
					if err != nil {
						t.Fatalf("execution-only load: %v", err)
					}
					if err := benchprofile.CheckDataEligibility(in.run, in.records); closureReason(err) != c.reason {
						t.Fatalf("reference eligibility = %v, want %s", err, c.reason)
					}
				}
				code, out := execOnlyJudge(t, w.need())
				if code != 0 || out != "CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false\n" {
					t.Fatalf("honest %s execution-only = %d %q", c.name, code, out)
				}
				ordinary := w.need()
				ordinary.executionOnly = false
				execOnlyRefusal(t, ordinary, "execution_only_run")
			})
		}
	})
	t.Run("eligibility-refusal mutant reddens the honest overlap pass", func(t *testing.T) {
		healthy, query, block := defaultExecOnlySets()
		w := newExecOnlyWorld(t, healthy, query, block)
		for _, set := range []*closureRecordSet{healthy, query, block} {
			patchExecOnlyRecords(t, w.root, set.Header.Run, func(r *benchprofile.Record) {
				r.Host.ForeignAllowedMax = 2
				r.Host.ForeignRunnableMax = 1
			})
			w.declare(t, set)
		}
		code, out := execOnlyJudge(t, w.need())
		if code != 0 || out != "CLOSURE-EXECUTION-PASS mode=aa window=non-reserved budget_valid=false\n" {
			t.Fatalf("honest overlap execution-only = %d %q", code, out)
		}
		bin := execOnlyEligibilityMutantBin(t)
		cmd := exec.Command(bin, "-closure-judge", w.paths[healthy.Header.Run],
			"-query-run", w.paths[query.Header.Run], "-block-run", w.paths[block.Header.Run], "-execution-only")
		mutOut, err := cmd.CombinedOutput()
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 || string(mutOut) != "CLOSURE-BENCH-INVALID reason=overlap\n" {
			t.Fatalf("eligibility mutant = %v %q, want exit 2 reason=overlap", err, mutOut)
		}
	})
	t.Run("mismatched envelope refuses on every stage record", func(t *testing.T) {
		for _, c := range []struct{ stage, field string }{
			{"before", "run"}, {"before", "image"}, {"before", "inputs"},
			{"during", "run"}, {"during", "image"}, {"during", "inputs"},
			{"after", "run"}, {"after", "image"}, {"after", "inputs"},
		} {
			t.Run(c.stage+" "+c.field, func(t *testing.T) {
				mutate := func(r *benchprofile.Record) {
					if r.Stage != c.stage {
						return
					}
					switch c.field {
					case "image":
						r.Image = "sha256:" + strings.Repeat("f", 64)
					case "run":
						r.Run = "bench-20261029T120009Z"
					case "inputs":
						r.Inputs = strings.Repeat("f", 64)
					}
				}
				w := newDefaultExecOnlyWorld(t)
				w.declare(t, w.healthy)
				w.declare(t, w.query)
				w.declare(t, w.block)
				patchExecOnlyRecords(t, w.root, w.healthy.Header.Run, mutate)
				execOnlyRefusal(t, w.need(), "identity_mismatch")
				// The ordinary path keeps the same cross-envelope rule through
				// the eligibility call, even without a declaration.
				w2 := newDefaultExecOnlyWorld(t)
				patchExecOnlyRecords(t, w2.root, w2.healthy.Header.Run, mutate)
				ordinary := w2.need()
				ordinary.executionOnly = false
				execOnlyRefusal(t, ordinary, "identity_mismatch")
			})
		}
	})
	t.Run("oversized and nonregular declarations refuse by existence", func(t *testing.T) {
		for _, c := range []struct {
			name  string
			setup func(t *testing.T, root, run string)
		}{
			{"oversized", func(t *testing.T, root, run string) {
				writeExecOnlyDeclaration(t, root, run, bytes.Repeat([]byte("x"), 65537), true, 0o444)
			}},
			{"directory", func(t *testing.T, root, run string) {
				dir := filepath.Join(root, "docs", "spikes", "data", run)
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(filepath.Join(dir, "execution-only.json"), 0o555); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatal(err)
				}
			}},
			{"fifo", func(t *testing.T, root, run string) {
				dir := filepath.Join(root, "docs", "spikes", "data", run)
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := syscall.Mkfifo(filepath.Join(dir, "execution-only.json"), 0o444); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatal(err)
				}
			}},
			{"symlink", func(t *testing.T, root, run string) {
				dir := filepath.Join(root, "docs", "spikes", "data", run)
				if err := os.Chmod(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink("before.json", filepath.Join(dir, "execution-only.json")); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0o555); err != nil {
					t.Fatal(err)
				}
			}},
		} {
			t.Run(c.name, func(t *testing.T) {
				w := newDefaultExecOnlyWorld(t)
				c.setup(t, w.root, w.healthy.Header.Run)
				execOnlyRefusal(t, w.need(), "declaration_unavailable")
				ordinary := w.need()
				ordinary.executionOnly = false
				execOnlyRefusal(t, ordinary, "execution_only_run")
			})
		}
	})
	t.Run("real-shell establish crossing refuses declared runs", func(t *testing.T) {
		image := "sha256:" + closureTestDigest
		t.Setenv("BOXSET_CLOSURE_IMAGE", image)
		source, files := testSourceSHA(t)
		fakeBin := t.TempDir()
		dockerStub := "#!/bin/sh\nif [ \"$1\" = image ] && [ \"$2\" = inspect ]; then printf '%s\\n' \"$FAKE_DOCKER_IMAGE\"; exit 0; fi\nexit 1\n"
		if err := os.WriteFile(filepath.Join(fakeBin, "docker"), []byte(dockerStub), 0o755); err != nil {
			t.Fatal(err)
		}
		world := func(t *testing.T) *execOnlyWorld {
			healthy := testSet("aa", false)
			healthy.Header.Run = "bench-20261029T170000Z"
			query := testControlSet("query-slow", "bench-20261029T170001Z")
			block := testControlSet("write-block", "bench-20261029T170002Z")
			for _, set := range []*closureRecordSet{healthy, query, block} {
				set.Header.Image = image
				for i := range set.Header.Arms {
					set.Header.Arms[i].SourceSHA256 = source
				}
			}
			w := newExecOnlyWorld(t, healthy, query, block)
			inputs := testClosureInputs(t, healthy.Header.Run, source, files)
			inputs.CaptureImage = image
			writeClosureInputs(t, w.root, healthy.Header.Run, inputs)
			return w
		}
		declare := func(t *testing.T, w *execOnlyWorld, run, variant string) {
			good := execOnlyDeclarationBytes(run, image, w.healthy.Header.Inputs)
			switch variant {
			case "valid":
				writeExecOnlyDeclaration(t, w.root, run, good, true, 0o444)
			case "malformed":
				writeExecOnlyDeclaration(t, w.root, run, []byte("not-json\n"), true, 0o444)
			case "unreadable":
				writeExecOnlyDeclaration(t, w.root, run, good, true, 0o644)
			case "oversized":
				writeExecOnlyDeclaration(t, w.root, run, bytes.Repeat([]byte("x"), 65537), true, 0o444)
			}
		}
		baseline := func(t *testing.T) string {
			dir := filepath.Join(t.TempDir(), "closure-baselines")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			return dir
		}
		for _, position := range []string{"healthy", "query", "block"} {
			for _, variant := range []string{"valid", "malformed", "unreadable", "oversized"} {
				t.Run(position+" "+variant, func(t *testing.T) {
					w := world(t)
					run := map[string]string{
						"healthy": w.healthy.Header.Run, "query": w.query.Header.Run, "block": w.block.Header.Run,
					}[position]
					declare(t, w, run, variant)
					code, out, published := execOnlyCrossing(t, "scripts/bench-compare.sh",
						w.paths[w.healthy.Header.Run], w.paths[w.query.Header.Run], w.paths[w.block.Header.Run],
						w.paths[w.healthy.Header.Run], baseline(t), image, fakeBin)
					if code != 2 || !strings.Contains(out, "CLOSURE-BENCH-INVALID reason=execution_only_run") || published {
						t.Fatalf("crossing %s %s = %d published=%v out=%q", position, variant, code, published, out)
					}
				})
			}
		}
		t.Run("nonregular declaration refuses establish_stage", func(t *testing.T) {
			w := world(t)
			dir := w.paths[w.healthy.Header.Run]
			if err := os.Chmod(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, "execution-only.json"), 0o555); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			code, out, published := execOnlyCrossing(t, "scripts/bench-compare.sh",
				w.paths[w.healthy.Header.Run], w.paths[w.query.Header.Run], w.paths[w.block.Header.Run],
				w.paths[w.healthy.Header.Run], baseline(t), image, fakeBin)
			if code != 2 || !strings.Contains(out, "bench-compare: establish_stage") || published {
				t.Fatalf("nonregular crossing = %d published=%v out=%q", code, published, out)
			}
		})
		t.Run("staging-drop mutant reddens the crossing refusal", func(t *testing.T) {
			script, err := os.ReadFile(filepath.Join("..", "..", "scripts", "bench-compare.sh"))
			if err != nil {
				t.Fatal(err)
			}
			drop := "\t\tif [ -e \"$src/execution-only.json\" ] || [ -L \"$src/execution-only.json\" ]; then\n" +
				"\t\t\t{ [ -f \"$src/execution-only.json\" ] && [ ! -L \"$src/execution-only.json\" ]; } || return 1\n" +
				"\t\t\tcp \"$src/execution-only.json\" \"$dst/execution-only.json\" || return 1\n" +
				"\t\tfi\n"
			patched := bytes.Replace(script, []byte(drop), nil, 1)
			if bytes.Equal(patched, script) {
				t.Fatal("stage_run holds no declaration staging to drop")
			}
			mutant, err := os.CreateTemp(filepath.Join("..", "..", "scripts"), ".bench-compare-eo-mutant-*.sh")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(mutant.Name()) })
			if _, err := mutant.Write(patched); err != nil {
				t.Fatal(err)
			}
			if err := mutant.Close(); err != nil {
				t.Fatal(err)
			}
			mutantPath, err := filepath.Abs(mutant.Name())
			if err != nil {
				t.Fatal(err)
			}
			w := world(t)
			declare(t, w, w.healthy.Header.Run, "valid")
			code, out, published := execOnlyCrossing(t, mutantPath,
				w.paths[w.healthy.Header.Run], w.paths[w.query.Header.Run], w.paths[w.block.Header.Run],
				w.paths[w.healthy.Header.Run], baseline(t), image, fakeBin)
			// RED: the dropped declaration undeclares the staged run, so the
			// mutant establishes the baseline the original refuses.
			if code != 0 || !published || !strings.Contains(out, "CLOSURE-BASELINE-ESTABLISHED") {
				t.Fatalf("staging-drop mutant = %d published=%v out=%q, want an established baseline", code, published, out)
			}
			// GREEN: the original script refuses the same declared crossing.
			w2 := world(t)
			declare(t, w2, w2.healthy.Header.Run, "valid")
			code, out, published = execOnlyCrossing(t, "scripts/bench-compare.sh",
				w2.paths[w2.healthy.Header.Run], w2.paths[w2.query.Header.Run], w2.paths[w2.block.Header.Run],
				w2.paths[w2.healthy.Header.Run], baseline(t), image, fakeBin)
			if code != 2 || !strings.Contains(out, "CLOSURE-BENCH-INVALID reason=execution_only_run") || published {
				t.Fatalf("original crossing = %d published=%v out=%q", code, published, out)
			}
		})
	})
}

// ---- command proof -------------------------------------------------------

type closureCommandWorld struct {
	t        *testing.T
	evidence string
	runRoot  string
	request  closureCommandProofRequest
	proof    closureCommandProof
	receipt  []byte
}

func newClosureCommandWorld(t *testing.T) *closureCommandWorld {
	t.Helper()
	base := t.TempDir()
	w := &closureCommandWorld{
		t:        t,
		evidence: filepath.Join(base, "command-proof"),
		runRoot:  filepath.Join(base, "command-run"),
	}
	for _, dir := range []string{w.evidence, filepath.Join(w.runRoot, "samples")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BOXSET_CLOSURE_COMMAND_PROOF_ROOT", w.evidence)
	t.Setenv("BOXSET_CLOSURE_COMMAND_RUN_ROOT", w.runRoot)

	runName := "bench-20261111T120000Z"
	inputRun := "bench-20261110T120000Z"
	source, files := testSourceSHA(t)
	inputs := testClosureInputs(t, inputRun, source, files)
	inputsRaw, err := json.Marshal(&inputs)
	if err != nil {
		t.Fatal(err)
	}
	sourceInputs := closureDigestBytes(inputsRaw)
	w.writeEvidence("inputs.json", inputsRaw)

	set := testSet("aa", false)
	set.Header.Run = runName
	set.Header.SourceInputs = sourceInputs
	set.Header.Inputs = inputs.CaptureInputsSHA256
	samples := encodeTestSet(t, set)
	w.writeRun("samples.jsonl", samples)
	headerLine := samples[:bytes.IndexByte(samples, '\n')+1]
	w.writeEvidence("header.json", headerLine)

	commandInputs := []byte("{\"paths\":[]}\n")
	w.writeEvidence("command-inputs.json", commandInputs)

	w.request = closureCommandProofRequest{
		Schema: 1, Operation: "publish", Run: runName, InputRun: inputRun,
		Origin: strings.Repeat("a", 32), SourceInputs: sourceInputs,
	}
	w.proof = closureCommandProof{
		Schema: 1, Kind: "closure-command-proof", Run: runName, InputRun: inputRun,
		Origin: w.request.Origin, SourceInputs: sourceInputs,
		CaptureImage: inputs.CaptureImage, CaptureInputsSHA256: inputs.CaptureInputsSHA256,
		HeaderSHA256: closureDigestBytes(headerLine), SamplesSHA256: closureDigestBytes(samples),
		CommandInputsSHA256: closureDigestBytes(commandInputs),
		TargetCount:         5, HealthyActions: 1, InputsInitiallyUnexported: true, Status: "complete",
	}
	benchMarker := "CLOSURE-RUN-COMPLETE mode=aa executions=20 cold_workers=2600 warm_workers=20 query_calls=54600 jobs=1000 \n"
	steps := []string{"test", "lint", "build", "selection-ordinary",
		"selection-race", "fixtures-record", "replay", "bench"}
	for i, id := range steps {
		argv := []string{"make", id}
		if id == "bench" {
			argv = []string{"make", "bench", "CPUSET=0-31", "RUN=" + runName, "MODE=aa", "INPUT_RUN=" + inputRun}
		}
		log := []byte(id + " ok\n")
		if id == "bench" {
			log = append([]byte("starting\n"), benchMarker...)
		}
		w.writeEvidence(id+".log", log)
		status, err := json.Marshal(closureCommandStatus{
			Schema: 1, ID: id, Phase: "complete", ProducerExit: 0, SinkExit: 0,
		})
		if err != nil {
			t.Fatal(err)
		}
		w.writeEvidence(id+".status.json", append(status, '\n'))
		step := closureCommandStep{
			ID: id, Argv: argv, Cwd: ".", Exit: 0, ProducerExit: 0, SinkExit: 0,
			OutputLeaf: id + ".log", OutputBytes: int64(len(log)),
			OutputSHA256: closureDigestBytes(log),
		}
		switch i {
		case 0:
			step.RunnerInvocations, step.Packages, step.Tests = 3, 2, 10
		case 1, 2:
			step.RunnerInvocations, step.Packages, step.Tests = 1, 2, 10
		case 3, 4, 5, 6:
			step.RunnerInvocations, step.Packages, step.Tests = 1, 2, 5
		case 7:
			step.RunnerInvocations, step.Packages, step.Tests, step.Controls = 1, 1, 5, 1
		}
		w.proof.Steps = append(w.proof.Steps, step)
	}
	w.writeReceipt(w.proof)
	return w
}

func (w *closureCommandWorld) writeEvidence(name string, data []byte) {
	w.t.Helper()
	w.writeAt(filepath.Join(w.evidence, name), data)
}

func (w *closureCommandWorld) writeRun(name string, data []byte) {
	w.t.Helper()
	w.writeAt(filepath.Join(w.runRoot, "samples", name), data)
}

func (w *closureCommandWorld) writeAt(path string, data []byte) {
	w.t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *closureCommandWorld) writeReceipt(proof closureCommandProof) {
	w.t.Helper()
	data, err := json.Marshal(&proof)
	if err != nil {
		w.t.Fatal(err)
	}
	w.receipt = append(data, '\n')
	w.writeEvidence(closureCommandProofStaged, w.receipt)
}

func (w *closureCommandWorld) mutateReceipt(mutate func(map[string]any)) {
	w.t.Helper()
	var object map[string]any
	if err := json.Unmarshal(w.receipt, &object); err != nil {
		w.t.Fatal(err)
	}
	mutate(object)
	data, err := json.Marshal(object)
	if err != nil {
		w.t.Fatal(err)
	}
	w.receipt = append(data, '\n')
	w.writeEvidence(closureCommandProofStaged, w.receipt)
}

func (w *closureCommandWorld) step(object map[string]any, index int) map[string]any {
	w.t.Helper()
	return object["steps"].([]any)[index].(map[string]any)
}

func runClosureCommandProofCLI(t *testing.T, args []string, input []byte) (int, string, string) {
	t.Helper()
	stdin, err := os.CreateTemp(t.TempDir(), "stdin")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	if _, err := stdin.Write(input); err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = stdin
	defer func() { os.Stdin = old }()
	var stdout, stderr bytes.Buffer
	code := run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (w *closureCommandWorld) cli(operation string) (int, string, string) {
	w.t.Helper()
	request := w.request
	request.Operation = operation
	data, err := json.Marshal(&request)
	if err != nil {
		w.t.Fatal(err)
	}
	return runClosureCommandProofCLI(w.t,
		[]string{"-closure-command-proof", operation}, append(data, '\n'))
}

func (w *closureCommandWorld) publicPath() string {
	return filepath.Join(w.runRoot, closureCommandProofPublic)
}

func (w *closureCommandWorld) partPath() string {
	return filepath.Join(w.runRoot, closureCommandProofPart)
}

func (w *closureCommandWorld) stagedPath() string {
	return filepath.Join(w.evidence, closureCommandProofStaged)
}

func closureCommandStat(t *testing.T, path string) (os.FileMode, uint64, []byte) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("no stat_t for %s", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm(), uint64(st.Nlink), data
}

func TestClosureCommandProof(t *testing.T) {
	requireAbsent := func(t *testing.T, path string) {
		t.Helper()
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s exists or is unreadable: %v", path, err)
		}
	}
	requireInvalid := func(t *testing.T, code int, stderr string) {
		t.Helper()
		if code != exitUsage {
			t.Fatalf("exit = %d, want %d", code, exitUsage)
		}
		if !strings.Contains(stderr, "CLOSURE-COMMAND-PROOF-INVALID ") {
			t.Fatalf("stderr = %q", stderr)
		}
	}

	t.Run("publish and verify roundtrip", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		digest := closureDigestBytes(w.receipt)
		code, stdout, stderr := w.cli("publish")
		if code != exitPass {
			t.Fatalf("publish exit = %d, stderr = %q", code, stderr)
		}
		if want := "CLOSURE-COMMAND-PROOF-PUBLISHED sha256=" + digest + "\n"; stdout != want {
			t.Fatalf("publish stdout = %q, want %q", stdout, want)
		}
		requireAbsent(t, w.partPath())
		mode, links, public := closureCommandStat(t, w.publicPath())
		if mode != 0o600 || links != 1 || !bytes.Equal(public, w.receipt) {
			t.Fatalf("public mode=%v links=%d equal=%v", mode, links, bytes.Equal(public, w.receipt))
		}
		code, stdout, stderr = w.cli("verify")
		if code != exitPass {
			t.Fatalf("verify exit = %d, stderr = %q", code, stderr)
		}
		if want := "CLOSURE-COMMAND-PROOF-VERIFIED sha256=" + digest + "\n"; stdout != want {
			t.Fatalf("verify stdout = %q, want %q", stdout, want)
		}
	})

	t.Run("part is exclusive, complete and durable before link", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		var capturedMode os.FileMode
		var capturedLinks uint64
		var captured []byte
		hooks := &closureCommandProofHooks{partReady: func(path string) error {
			capturedMode, capturedLinks, captured = closureCommandStat(t, path)
			return nil
		}}
		digest, err := publishClosureCommandProof(w.evidence, w.runRoot, w.request, hooks)
		if err != nil {
			t.Fatal(err)
		}
		if digest != closureDigestBytes(w.receipt) || capturedMode != 0o600 || capturedLinks != 1 ||
			!bytes.Equal(captured, w.receipt) {
			t.Fatalf("digest=%s mode=%v links=%d equal=%v", digest, capturedMode, capturedLinks, bytes.Equal(captured, w.receipt))
		}
		requireAbsent(t, w.partPath())
	})

	t.Run("part failure preserves the staged receipt", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		stop := errors.New("stop before link")
		_, err := publishClosureCommandProof(w.evidence, w.runRoot, w.request, &closureCommandProofHooks{
			partReady: func(string) error { return stop },
		})
		if !errors.Is(err, stop) {
			t.Fatalf("err = %v", err)
		}
		mode, links, part := closureCommandStat(t, w.partPath())
		if mode != 0o600 || links != 1 || !bytes.Equal(part, w.receipt) {
			t.Fatalf("part mode=%v links=%d equal=%v", mode, links, bytes.Equal(part, w.receipt))
		}
		requireAbsent(t, w.publicPath())
	})

	t.Run("root and evidence identity", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		if err := os.Chmod(w.evidence, 0o755); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := w.cli("publish")
		requireInvalid(t, code, stderr)
		requireAbsent(t, w.publicPath())
		requireAbsent(t, w.partPath())

		other := newClosureCommandWorld(t)
		if err := os.Chmod(other.stagedPath(), 0o644); err != nil {
			t.Fatal(err)
		}
		code, _, stderr = other.cli("publish")
		requireInvalid(t, code, stderr)
		requireAbsent(t, other.publicPath())
		requireAbsent(t, other.partPath())
	})

	t.Run("request refusals", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*closureCommandProofRequest)
		}{
			{"schema", func(r *closureCommandProofRequest) { r.Schema = 2 }},
			{"operation", func(r *closureCommandProofRequest) { r.Operation = "verify" }},
			{"run", func(r *closureCommandProofRequest) { r.Run = "run" }},
			{"input run", func(r *closureCommandProofRequest) { r.InputRun = "run" }},
			{"same runs", func(r *closureCommandProofRequest) { r.InputRun = r.Run }},
			{"origin", func(r *closureCommandProofRequest) { r.Origin = strings.Repeat("A", 32) }},
			{"source inputs", func(r *closureCommandProofRequest) { r.SourceInputs = strings.Repeat("g", 64) }},
			{"source digest", func(r *closureCommandProofRequest) { r.SourceInputs = strings.Repeat("0", 64) }},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				w := newClosureCommandWorld(t)
				tc.mutate(&w.request)
				data, err := json.Marshal(&w.request)
				if err != nil {
					t.Fatal(err)
				}
				code, _, stderr := runClosureCommandProofCLI(t,
					[]string{"-closure-command-proof", "publish"}, append(data, '\n'))
				requireInvalid(t, code, stderr)
				requireAbsent(t, w.publicPath())
				requireAbsent(t, w.partPath())
			})
		}
		t.Run("oversize", func(t *testing.T) {
			w := newClosureCommandWorld(t)
			request := w.request
			request.Origin = strings.Repeat("a", closureCommandProofRequestMax)
			data, err := json.Marshal(&request)
			if err != nil {
				t.Fatal(err)
			}
			code, _, stderr := runClosureCommandProofCLI(t,
				[]string{"-closure-command-proof", "publish"}, data)
			requireInvalid(t, code, stderr)
			requireAbsent(t, w.publicPath())
			requireAbsent(t, w.partPath())
		})
	})

	t.Run("receipt refusals", func(t *testing.T) {
		cases := []struct {
			name   string
			mutate func(*closureCommandWorld)
		}{
			{"missing key", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) { delete(m, "status") })
			}},
			{"extra key", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) { m["extra"] = 1 })
			}},
			{"kind", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) { m["kind"] = "other" })
			}},
			{"target count", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) { m["target_count"] = 4 })
			}},
			{"step order", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) {
					first, second := w.step(m, 0), w.step(m, 1)
					first["id"], second["id"] = second["id"], first["id"]
				})
			}},
			{"oversized log", func(w *closureCommandWorld) {
				log := bytes.Repeat([]byte("x"), closureCommandProofLogMax+1)
				w.writeEvidence("build.log", log)
				w.mutateReceipt(func(m map[string]any) {
					step := w.step(m, 2)
					step["output_bytes"] = closureCommandProofLogMax + 1
					step["output_sha256"] = closureDigestBytes(log)
				})
			}},
			{"output mismatch", func(w *closureCommandWorld) {
				w.writeEvidence("test.log", []byte("changed\n"))
			}},
			{"in flight status", func(w *closureCommandWorld) {
				status, err := json.Marshal(closureCommandStatus{
					Schema: 1, ID: "test", Phase: "in_flight", ProducerExit: 0, SinkExit: 0,
				})
				if err != nil {
					t.Fatal(err)
				}
				w.writeEvidence("test.status.json", append(status, '\n'))
			}},
			{"status exit", func(w *closureCommandWorld) {
				status, err := json.Marshal(closureCommandStatus{
					Schema: 1, ID: "build", Phase: "complete", ProducerExit: 1, SinkExit: 0,
				})
				if err != nil {
					t.Fatal(err)
				}
				w.writeEvidence("build.status.json", append(status, '\n'))
			}},
			{"step exit", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) { w.step(m, 0)["exit"] = 1 })
			}},
			{"unterminated", func(w *closureCommandWorld) {
				w.writeAt(w.stagedPath(), bytes.TrimSuffix(w.receipt, []byte{'\n'}))
			}},
			{"capture image", func(w *closureCommandWorld) {
				w.mutateReceipt(func(m map[string]any) { m["capture_image"] = "sha256:short" })
			}},
			{"header mismatch", func(w *closureCommandWorld) {
				raw, err := os.ReadFile(filepath.Join(w.evidence, "header.json"))
				if err != nil {
					t.Fatal(err)
				}
				var header map[string]any
				if err := json.Unmarshal(raw, &header); err != nil {
					t.Fatal(err)
				}
				header["attempt"] = strings.Repeat("b", 32)
				raw, err = json.Marshal(&header)
				if err != nil {
					t.Fatal(err)
				}
				raw = append(raw, '\n')
				w.writeEvidence("header.json", raw)
				w.mutateReceipt(func(m map[string]any) { m["header_sha256"] = closureDigestBytes(raw) })
			}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				w := newClosureCommandWorld(t)
				tc.mutate(w)
				code, _, stderr := w.cli("publish")
				requireInvalid(t, code, stderr)
				requireAbsent(t, w.publicPath())
				requireAbsent(t, w.partPath())
			})
		}
	})

	t.Run("existing destination is never replaced", func(t *testing.T) {
		t.Run("public", func(t *testing.T) {
			w := newClosureCommandWorld(t)
			w.writeAt(w.publicPath(), []byte("retained\n"))
			code, _, stderr := w.cli("publish")
			requireInvalid(t, code, stderr)
			_, _, public := closureCommandStat(t, w.publicPath())
			if string(public) != "retained\n" {
				t.Fatalf("public = %q", public)
			}
			requireAbsent(t, w.partPath())
		})
		t.Run("part", func(t *testing.T) {
			w := newClosureCommandWorld(t)
			w.writeAt(w.partPath(), []byte("retained part\n"))
			code, _, stderr := w.cli("publish")
			requireInvalid(t, code, stderr)
			_, _, part := closureCommandStat(t, w.partPath())
			if string(part) != "retained part\n" {
				t.Fatalf("part = %q", part)
			}
			requireAbsent(t, w.publicPath())
		})
		t.Run("identical public", func(t *testing.T) {
			w := newClosureCommandWorld(t)
			if code, _, stderr := w.cli("publish"); code != exitPass {
				t.Fatalf("publish exit = %d, stderr = %q", code, stderr)
			}
			_, _, retained := closureCommandStat(t, w.publicPath())
			code, _, stderr := w.cli("publish")
			requireInvalid(t, code, stderr)
			if _, _, public := closureCommandStat(t, w.publicPath()); !bytes.Equal(public, retained) {
				t.Fatal("second publish replaced the public receipt")
			}
		})
		t.Run("identical part", func(t *testing.T) {
			w := newClosureCommandWorld(t)
			w.writeAt(w.partPath(), w.receipt)
			code, _, stderr := w.cli("publish")
			requireInvalid(t, code, stderr)
			if _, _, part := closureCommandStat(t, w.partPath()); !bytes.Equal(part, w.receipt) {
				t.Fatal("publish replaced the identical part")
			}
			requireAbsent(t, w.publicPath())
		})
	})

	t.Run("verify is read-only and refuses tampering", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		if code, _, stderr := w.cli("publish"); code != exitPass {
			t.Fatalf("publish exit = %d, stderr = %q", code, stderr)
		}
		_, _, retained := closureCommandStat(t, w.publicPath())

		if err := os.WriteFile(w.partPath(), []byte("leftover\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, _, stderr := w.cli("verify")
		requireInvalid(t, code, stderr)
		if _, _, part := closureCommandStat(t, w.partPath()); string(part) != "leftover\n" {
			t.Fatalf("verify removed or changed the part: %q", part)
		}
		if _, _, public := closureCommandStat(t, w.publicPath()); !bytes.Equal(public, retained) {
			t.Fatal("verify changed the public receipt")
		}
		if err := os.Remove(w.partPath()); err != nil {
			t.Fatal(err)
		}

		w.writeAt(w.publicPath(), []byte("tampered\n"))
		code, _, stderr = w.cli("verify")
		requireInvalid(t, code, stderr)
		if _, _, public := closureCommandStat(t, w.publicPath()); string(public) != "tampered\n" {
			t.Fatalf("verify changed tampered public: %q", public)
		}

		fresh := newClosureCommandWorld(t)
		if code, _, stderr := fresh.cli("publish"); code != exitPass {
			t.Fatalf("publish exit = %d, stderr = %q", code, stderr)
		}
		published := append([]byte(nil), fresh.receipt...)
		fresh.mutateReceipt(func(m map[string]any) { m["origin"] = strings.Repeat("b", 32) })
		code, _, stderr = fresh.cli("verify")
		requireInvalid(t, code, stderr)
		if _, _, public := closureCommandStat(t, fresh.publicPath()); !bytes.Equal(public, published) {
			t.Fatal("verify wrote the public receipt")
		}
	})

	t.Run("exclusive flag", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		code, _, _ := runClosureCommandProofCLI(t,
			[]string{"-closure-command-proof", "publish", "-out", "x"}, nil)
		if code != exitUsage {
			t.Fatalf("exit = %d", code)
		}
		code, _, _ = runClosureCommandProofCLI(t,
			[]string{"-closure-command-proof", "publish", "positional"}, nil)
		if code != exitUsage {
			t.Fatalf("positional exit = %d", code)
		}
		requireAbsent(t, w.publicPath())
	})
	t.Run("write, sync and link faults reconcile offline", func(t *testing.T) {
		eio := errors.New("EIO fault")
		cases := []struct {
			name  string
			hooks func(*closureCommandWorld) *closureCommandProofHooks
			part  bool
		}{
			{"short write", func(w *closureCommandWorld) *closureCommandProofHooks {
				return &closureCommandProofHooks{writeAll: func(fd int, data []byte) error {
					_, _ = syscall.Write(fd, data[:len(data)/2])
					return io.ErrShortWrite
				}}
			}, true},
			{"file sync", func(w *closureCommandWorld) *closureCommandProofHooks {
				return &closureCommandProofHooks{fileSync: func(int) error { return eio }}
			}, true},
			{"directory sync before link", func(w *closureCommandWorld) *closureCommandProofHooks {
				return &closureCommandProofHooks{dirSync: func(int) error { return eio }}
			}, true},
			{"link", func(w *closureCommandWorld) *closureCommandProofHooks {
				return &closureCommandProofHooks{link: func() error { return eio }}
			}, true},
			{"directory sync after link", func(w *closureCommandWorld) *closureCommandProofHooks {
				calls := 0
				return &closureCommandProofHooks{dirSync: func(int) error {
					calls++
					if calls == 2 {
						return eio
					}
					return nil
				}}
			}, false},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				w := newClosureCommandWorld(t)
				stagedBefore, err := os.ReadFile(w.stagedPath())
				if err != nil {
					t.Fatal(err)
				}
				_, err = publishClosureCommandProof(w.evidence, w.runRoot, w.request, tc.hooks(w))
				if !errors.Is(err, eio) && !errors.Is(err, io.ErrShortWrite) {
					t.Fatalf("fault err = %v", err)
				}
				// The staged receipt is untouched; no replay is attempted.
				stagedAfter, err := os.ReadFile(w.stagedPath())
				if err != nil || !bytes.Equal(stagedBefore, stagedAfter) {
					t.Fatalf("staged receipt changed: %v", err)
				}
				if tc.part {
					requireAbsent(t, w.publicPath())
				}
				// A second publish refuses the retained destination instead of
				// replacing or replaying it.
				code, _, stderr := w.cli("publish")
				requireInvalid(t, code, stderr)
			})
		}
	})
	t.Run("cross-bind source link is EXDEV, never the publisher's path", func(t *testing.T) {
		w := newClosureCommandWorld(t)
		// The public receipt must be the destination-local part's inode, never
		// the staged receipt's: a cross-bind-source-link mutant would carry the
		// staged inode instead.
		var partIno uint64
		hooks := &closureCommandProofHooks{partReady: func(path string) error {
			var st syscall.Stat_t
			if err := syscall.Stat(path, &st); err != nil {
				return err
			}
			partIno = uint64(st.Ino)
			return nil
		}}
		if _, err := publishClosureCommandProof(w.evidence, w.runRoot, w.request, hooks); err != nil {
			t.Fatal(err)
		}
		var publicSt, stagedSt syscall.Stat_t
		if err := syscall.Stat(w.publicPath(), &publicSt); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Stat(w.stagedPath(), &stagedSt); err != nil {
			t.Fatal(err)
		}
		if uint64(publicSt.Ino) != partIno || uint64(publicSt.Ino) == uint64(stagedSt.Ino) {
			t.Fatalf("public ino=%d part=%d staged=%d", publicSt.Ino, partIno, stagedSt.Ino)
		}
		// A real cross-device link attempt fails EXDEV: the publisher's
		// same-held-directory link is the only path that can succeed.
		shm, err := os.MkdirTemp("/dev/shm", "closure-exdev-*")
		if err != nil {
			t.Fatalf("cross-device fixture unavailable: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(shm) })
		if err := os.Chmod(shm, 0o700); err != nil {
			t.Fatal(err)
		}
		source := filepath.Join(shm, "receipt.json")
		if err := os.WriteFile(source, w.receipt, 0o600); err != nil {
			t.Fatal(err)
		}
		shmFD, err := syscall.Open(shm, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = syscall.Close(shmFD) }()
		runFD, err := syscall.Open(w.runRoot, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = syscall.Close(runFD) }()
		var shmSt, runSt syscall.Stat_t
		if err := syscall.Fstat(shmFD, &shmSt); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Fstat(runFD, &runSt); err != nil {
			t.Fatal(err)
		}
		if shmSt.Dev == runSt.Dev {
			t.Fatal("cross-device fixture shares the run device")
		}
		err = unix.Linkat(shmFD, "receipt.json", runFD, "cross-bind.json", 0)
		if !errors.Is(err, syscall.EXDEV) {
			t.Fatalf("cross-bind link = %v, want EXDEV", err)
		}
		if _, err := os.Stat(filepath.Join(w.runRoot, "cross-bind.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("cross-bind leaf exists: %v", err)
		}
	})
}

// ---- assigned-root placement fixtures -------------------------------------

// closurePlacementFixture derives the canonical 13-member literal from a real
// disposable work directory, in the exact shape the 003 retention encoder
// emits. The ext4 fsid pair is the independent external observation.
func closurePlacementFixture(t *testing.T, work string) (closurePlacement, []byte) {
	t.Helper()
	var st, parentSt syscall.Stat_t
	if err := syscall.Stat(work, &st); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Stat(filepath.Dir(work), &parentSt); err != nil {
		t.Fatal(err)
	}
	p := closurePlacement{
		ManifestSHA256: strings.Repeat("a", 64),
		Epoch:          "epoch", Role: "W1", Slot: "i1",
		Run: "bench-20261031T120000Z", Attempt: strings.Repeat("b", 32),
		Major:       (uint64(st.Dev) >> 8) & 0xfff,
		Minor:       (uint64(st.Dev) & 0xff) | ((uint64(st.Dev) >> 12) & 0xfff00),
		DomainInode: uint64(parentSt.Ino), WorkInode: uint64(st.Ino),
		Fsid0: 91, Fsid1: 92,
	}
	literal := fmt.Sprintf(`["placement1","%s","%s","%s","%s","%s","%s","%d","%d","%d","%d","%d","%d"]`,
		p.ManifestSHA256, p.Epoch, p.Role, p.Slot, p.Run, p.Attempt,
		p.Major, p.Minor, p.DomainInode, p.WorkInode, p.Fsid0, p.Fsid1)
	return p, []byte(literal)
}

// closureFakeExt4 supplies the external filesystem observation for a
// disposable directory; the object identity checks stay real.
func closureFakeExt4(fsid0, fsid1 uint64) func(int, *syscall.Statfs_t) error {
	return func(_ int, fs *syscall.Statfs_t) error {
		fs.Type = closureExt4SuperMagic
		fs.Fsid.X__val[0] = int32(fsid0)
		fs.Fsid.X__val[1] = int32(fsid1)
		return nil
	}
}

// closureMountinfoFor writes the namespace's own mountinfo: a host entry and
// the work bind carry different mount numbers for the same device.
func closureMountinfoFor(target string, p closurePlacement, mountID int) []byte {
	device := fmt.Sprintf("%d:%d", p.Major, p.Minor)
	return []byte(fmt.Sprintf("100 0 %s / rw,relatime shared:1 - ext4 /dev/sda1 rw\n%d 100 %s /work %s rw,relatime shared:2 - ext4 /dev/sda1 rw\n",
		device, mountID, device, target))
}

// closureMountNumberMutant is the rejected validator that equates the host's
// mount number with the namespace's: the healthy bytes fail it.
func closureMountNumberMutant(data []byte, target string, hostID int) bool {
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 4 && fields[4] == target {
			return fields[0] == fmt.Sprintf("%d", hostID)
		}
	}
	return false
}

func closureReplaceMember(literal []byte, index int, value string) []byte {
	var members []string
	if err := json.Unmarshal(literal, &members); err != nil {
		panic(err)
	}
	members[index] = value
	data, err := json.Marshal(members)
	if err != nil {
		panic(err)
	}
	return data
}

func closureWriteIdentity(t *testing.T, dir, run, attempt string) string {
	t.Helper()
	id := closureIdentity{Run: run, Attempt: attempt, Image: "sha256:" + closureTestDigest,
		Inputs: closureTestDigest, Protocol: closureTestDigest, Fixture: closureTestDigest, Build: closureTestDigest}
	data, err := json.Marshal(&id)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "identity-"+run+".json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
