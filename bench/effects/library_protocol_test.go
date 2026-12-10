package main

import (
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

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

const libraryTestRun = "bench-20261017T101500Z"

var libraryTestBinary = strings.Repeat("e", 64)

func libraryTestInputs() benchprofile.LibraryInputs {
	files := []benchprofile.File{{Path: "main.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("a", 64)}}
	fdata, _ := json.Marshal(files)
	head := benchprofile.Source{Kind: "git", Identity: strings.Repeat("c", 40),
		ArchiveSHA256: strings.Repeat("b", 64), SourceSHA256: benchSHA256Hex(fdata), Files: files}
	build := benchprofile.Build{GoVersion: "go1.27.2", GOOS: "linux", GOARCH: "amd64", Compiler: "gc",
		Trimpath: true, GOMAXPROCS: 4, Tags: []string{}, Modules: []benchprofile.Module{},
		ModulesHash: benchSHA256Hex([]byte("[]"))}
	return benchprofile.LibraryInputs{
		Schema: 1, Kind: "library", Run: libraryTestRun,
		ProtocolSHA256: strings.Repeat("a", 64), MapSHA256: strings.Repeat("b", 64),
		FixtureRecipeSHA256: strings.Repeat("c", 64), FixtureDigest: strings.Repeat("d", 64),
		GeneratedAPISHA256: strings.Repeat("f", 64), EmbeddedShellSHA256: strings.Repeat("1", 64),
		ToolchainSHA256: strings.Repeat("2", 64), ProfileDigest: strings.Repeat("3", 64),
		Head: head, Base: json.RawMessage(`"none"`),
		Builds: []benchprofile.BuildArtifact{{Role: "head", Leaf: "samples/head.bin", SourceSHA256: head.SourceSHA256,
			OverlaySHA256: strings.Repeat("4", 64), BinarySHA256: libraryTestBinary, Build: build}},
		BrowserIdentity: strings.Repeat("5", 64),
		ProducerBindings: []benchprofile.ProducerBinding{{OwnerSlug: "restoration", SliceID: "SLICE-004",
			AcceptedCheckpoint: strings.Repeat("6", 40), ContractSHA256: strings.Repeat("7", 64), TestSHA256: strings.Repeat("8", 64)}},
		Cases: []benchprofile.LibraryCase{
			{ID: "Q01", Profile: "reference", Cache: "cold", Visits: 2, Samples: 10},
			{ID: "Q07", Profile: "one-core", Cache: "warm", Visits: 3, Samples: 100},
		},
		Artifacts:           []benchprofile.ArtifactRef{},
		BaselineDisposition: "first_candidate",
		BaselineArtifact:    json.RawMessage(`"none"`),
	}
}

func benchSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func libraryTestRecords(in benchprofile.LibraryInputs) *benchprofile.LibraryRecordSet {
	return &benchprofile.LibraryRecordSet{
		InputsSHA256: in.SHA256(), Run: in.Run, ExecutedBuilds: []string{libraryTestBinary},
		Observations: []benchprofile.LibraryObservation{},
	}
}

func libraryStage(state string, at int64) queue.StageObservation {
	return queue.StageObservation{SelectedWorkID: 11, SlotID: 22, Stage: queue.StageDownload,
		State: state, ObservedAt: at}
}

func reasonIs(t *testing.T, err error, want string) {
	t.Helper()
	got, ok := benchprofile.InvalidReason(err)
	if !ok || got != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

// TestLibraryStageAdapter: the adapter retains the live stage exactly, maps
// its state, assigns the stream sequence, and refuses identity, order,
// clock, bounds and evidence faults without appending.
func TestLibraryStageAdapter(t *testing.T) {
	in := libraryTestInputs()
	records := libraryTestRecords(in)
	if err := RecordLibraryStage(&in, records, "Q07", 1, libraryStage(queue.StageStarted, 1000)); err != nil {
		t.Fatal(err)
	}
	if err := RecordLibraryStage(&in, records, "Q07", 1, libraryStage(queue.StageFinished, 2000)); err != nil {
		t.Fatal(err)
	}
	if len(records.Observations) != 2 {
		t.Fatalf("observations = %d, want 2", len(records.Observations))
	}
	first, second := records.Observations[0], records.Observations[1]
	if first.Sequence != 1 || second.Sequence != 2 || first.Status != "unknown" || second.Status != "success" ||
		first.ProcessRunID != in.Run || first.Operation != "import" || first.StartNS != 1000 || second.EndNS != 2000 ||
		first.Stage == nil || *first.Stage != libraryStage(queue.StageStarted, 1000) {
		t.Fatalf("adapted = %+v / %+v", first, second)
	}
	for _, tc := range []struct {
		name   string
		stage  queue.StageObservation
		caseID string
		visit  uint32
		want   string
	}{
		{"finished without started", libraryStage(queue.StageFinished, 3000), "Q07", 1, "stage_order_invalid"},
		{"duplicate started", libraryStage(queue.StageStarted, 3000), "Q07", 1, "stage_order_invalid"},
	} {
		// The finished-without-started case needs a stage with no prior edge:
		// use a fresh member for both order faults.
		st := tc.stage
		st.SelectedWorkID = 99
		if tc.name == "duplicate started" {
			fresh := libraryTestRecords(in)
			if err := RecordLibraryStage(&in, fresh, "Q07", 1, st); err != nil {
				t.Fatal(err)
			}
			before := len(fresh.Observations)
			reasonIs(t, RecordLibraryStage(&in, fresh, "Q07", 1, st), tc.want)
			if len(fresh.Observations) != before {
				t.Fatal("order fault appended")
			}
			continue
		}
		before := len(records.Observations)
		reasonIs(t, RecordLibraryStage(&in, records, tc.caseID, tc.visit, st), tc.want)
		if len(records.Observations) != before {
			t.Fatal("order fault appended")
		}
	}
	// Clock regression on a matched edge.
	clock := libraryTestRecords(in)
	if err := RecordLibraryStage(&in, clock, "Q07", 1, libraryStage(queue.StageStarted, 5000)); err != nil {
		t.Fatal(err)
	}
	reasonIs(t, RecordLibraryStage(&in, clock, "Q07", 1, libraryStage(queue.StageFinished, 4000)), "stage_clock_invalid")
	if len(clock.Observations) != 1 {
		t.Fatal("clock fault appended")
	}
	// Identity faults.
	idRec := libraryTestRecords(in)
	bad := libraryStage(queue.StageStarted, 1000)
	bad.SlotID = 0
	reasonIs(t, RecordLibraryStage(&in, idRec, "Q07", 1, bad), "stage_identity_invalid")
	reasonIs(t, RecordLibraryStage(&in, idRec, "Q99", 1, libraryStage(queue.StageStarted, 1000)), "stage_identity_invalid")
	reasonIs(t, RecordLibraryStage(&in, idRec, "Q07", 99, libraryStage(queue.StageStarted, 1000)), "stage_identity_invalid")
	reasonIs(t, RecordLibraryStage(nil, idRec, "Q07", 1, libraryStage(queue.StageStarted, 1000)), "stage_identity_invalid")
	wrongRun := libraryTestRecords(in)
	wrongRun.Run = "bench-20261017T101501Z"
	reasonIs(t, RecordLibraryStage(&in, wrongRun, "Q07", 1, libraryStage(queue.StageStarted, 1000)), "stage_identity_invalid")
	if len(idRec.Observations) != 0 {
		t.Fatal("identity fault appended")
	}
	// Evidence faults: a failed stage with no reason, and an over-long reason.
	evRec := libraryTestRecords(in)
	if err := RecordLibraryStage(&in, evRec, "Q07", 1, libraryStage(queue.StageStarted, 1000)); err != nil {
		t.Fatal(err)
	}
	reasonIs(t, RecordLibraryStage(&in, evRec, "Q07", 1, libraryStage(queue.StageFailed, 2000)), "stage_evidence_missing")
	long := libraryStage(queue.StageStarted, 1000)
	long.Reason = strings.Repeat("x", 65)
	reasonIs(t, RecordLibraryStage(&in, libraryTestRecords(in), "Q07", 1, long), "stage_evidence_missing")
	// Bounds: a full observation inventory refuses before append.
	full := libraryTestRecords(in)
	full.Observations = make([]benchprofile.LibraryObservation, benchprofile.LibraryObsMax)
	reasonIs(t, RecordLibraryStage(&in, full, "Q07", 1, libraryStage(queue.StageStarted, 1000)), "stage_bounds_exceeded")
	if len(full.Observations) != benchprofile.LibraryObsMax {
		t.Fatal("bounds fault appended")
	}
	// A started stage after a terminal finished stage opens a new cycle.
	cycle := libraryTestRecords(in)
	for _, st := range []queue.StageObservation{
		libraryStage(queue.StageStarted, 1000), libraryStage(queue.StageFinished, 2000),
		libraryStage(queue.StageStarted, 3000),
	} {
		if err := RecordLibraryStage(&in, cycle, "Q07", 1, st); err != nil {
			t.Fatalf("new cycle refused: %v", err)
		}
	}
	failed := libraryStage(queue.StageFailed, 4000)
	failed.Reason = "probe_failed"
	if err := RecordLibraryStage(&in, cycle, "Q07", 1, failed); err != nil {
		t.Fatalf("cycle completion refused: %v", err)
	}
	// Cross-visit and cross-case edges never pair: a started stage in one
	// stream cannot complete a stage in another.
	cross := libraryTestRecords(in)
	if err := RecordLibraryStage(&in, cross, "Q07", 1, libraryStage(queue.StageStarted, 1000)); err != nil {
		t.Fatal(err)
	}
	reasonIs(t, RecordLibraryStage(&in, cross, "Q07", 2, libraryStage(queue.StageFinished, 2000)), "stage_order_invalid")
	reasonIs(t, RecordLibraryStage(&in, cross, "Q01", 1, libraryStage(queue.StageFinished, 2000)), "stage_order_invalid")
	if len(cross.Observations) != 1 {
		t.Fatal("cross-stream fault appended")
	}
	// A stream already at the sequence ceiling refuses before append.
	seqFull := libraryTestRecords(in)
	seqFull.Observations = []benchprofile.LibraryObservation{{
		Case: "Q07", Visit: 1, Sequence: benchprofile.LibraryObsMax,
		ProcessRunID: in.Run, Operation: "import", Status: "unknown",
	}}
	reasonIs(t, RecordLibraryStage(&in, seqFull, "Q07", 1, libraryStage(queue.StageStarted, 1000)), "stage_bounds_exceeded")
	if len(seqFull.Observations) != 1 {
		t.Fatal("sequence fault appended")
	}
}

func libraryTestHostRecords() []benchprofile.Record {
	base := benchprofile.Record{
		Envelope: benchprofile.Envelope{Schema: 2, Run: libraryTestRun,
			Image: "sha256:" + strings.Repeat("a", 64), Inputs: strings.Repeat("b", 64)},
		Host: benchprofile.Host{
			StartUnix: 1792232100, EndUnix: 1792232100, Observations: 1,
			CPUs: 4, Cores: 4, ThreadsPerCoreMax: 2, SiblingsOutsideSet: 4, NUMANodes: 1,
			Load1MilliMax: 20, MemAvailableKiBMin: 16777216, SwapInStart: 7, SwapInEnd: 7,
			SwapOutStart: 9, SwapOutEnd: 9, MemLimitBytes: 4294967296, MemSwapLimitBytes: 4294967296,
			CpusetMatches: true, ConfigFS: "ext4", ConfigNVMe: true, ConfigEmpty: true, ConfigReadOnly: true,
		},
		Data: benchprofile.Data{FS: "ext4", NVMe: true, Writable: true, Bound: true, Mounted: true},
	}
	out := make([]benchprofile.Record, 3)
	for i, stage := range benchprofile.RecordStages {
		out[i] = base
		out[i].Stage = stage
	}
	return out
}

// TestLibraryProtocol: inline deterministic records round-trip through the
// strict reader and bind to the same inputs; a provider-field mutant fails.
func TestLibraryProtocol(t *testing.T) {
	in := libraryTestInputs()
	records := libraryTestRecords(in)
	records.HostRecords = libraryTestHostRecords()
	records.ArtifactObjects = []benchprofile.ArtifactRef{}
	for _, st := range []queue.StageObservation{
		libraryStage(queue.StageStarted, 1000), libraryStage(queue.StageFinished, 2000),
	} {
		if err := RecordLibraryStage(&in, records, "Q07", 1, st); err != nil {
			t.Fatal(err)
		}
	}
	records.Terminal = benchprofile.LibraryTerminal{Complete: true, Records: int64(len(records.Observations)),
		Objects: 0, PayloadSHA256: benchprofile.LibraryPayloadSHA256(records.Observations),
		RawInventorySHA256: benchprofile.LibraryInventorySHA256(records.ArtifactObjects)}
	data, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	got, err := benchprofile.DecodeLibraryRecordSet(data)
	if err != nil {
		t.Fatalf("DecodeLibraryRecordSet = %v", err)
	}
	if err := got.BindInputs(in); err != nil {
		t.Fatalf("BindInputs = %v", err)
	}
	if len(got.Observations) != 2 || got.Observations[1].Status != "success" {
		t.Fatalf("decoded = %+v", got.Observations)
	}
	// Independent payload digest: one SHA-256 over the canonical observation
	// LF lines, recomputed here without the production helper.
	h := sha256.New()
	for _, o := range got.Observations {
		line, err := json.Marshal(o)
		if err != nil {
			t.Fatal(err)
		}
		h.Write(line)
		h.Write([]byte("\n"))
	}
	if want := hex.EncodeToString(h.Sum(nil)); got.Terminal.PayloadSHA256 != want {
		t.Fatalf("payload = %s, want independent %s", got.Terminal.PayloadSHA256, want)
	}
	mutant := strings.Replace(string(data), `"status":"success"`, `"status":"unknown"`, 1)
	if _, err := benchprofile.DecodeLibraryRecordSet([]byte(mutant)); err == nil {
		t.Fatal("provider-field mutant accepted")
	}
	substituted := *records
	substituted.InputsSHA256 = strings.Repeat("9", 64)
	if err := substituted.BindInputs(in); err == nil {
		t.Fatal("identity substitution accepted")
	}
}

type libraryFailReader struct {
	data   []byte
	pos    int
	failAt int
	err    error
}

func (r *libraryFailReader) Read(p []byte) (int, error) {
	if r.pos >= r.failAt {
		return 0, r.err
	}
	n := copy(p, r.data[r.pos:r.failAt])
	r.pos += n
	return n, nil
}

func libraryIdentityFile(t *testing.T, in benchprofile.LibraryInputs, inputsLine []byte, mutate func(*closureIdentity)) string {
	t.Helper()
	id := closureIdentity{
		Run: in.Run, Attempt: strings.Repeat("a", 32),
		Image: "sha256:" + strings.Repeat("a", 64), Inputs: benchSHA256Hex(inputsLine),
		Protocol: in.ProtocolSHA256, Fixture: in.FixtureDigest, Build: libraryTestBinary,
	}
	if mutate != nil {
		mutate(&id)
	}
	data, err := json.Marshal(id)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "identity.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func libraryLines(t *testing.T, in benchprofile.LibraryInputs, stages ...queue.StageObservation) ([]byte, []byte) {
	t.Helper()
	inputsLine, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	buf.Write(inputsLine)
	buf.WriteByte('\n')
	for _, st := range stages {
		b, err := json.Marshal(st)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return inputsLine, buf.Bytes()
}

func librarySourceFields(t *testing.T, stderr []byte) (map[string]json.RawMessage, map[string]json.RawMessage) {
	t.Helper()
	if len(stderr) == 0 || stderr[len(stderr)-1] != '\n' || len(stderr) > 2048 || bytes.Count(stderr, []byte("\n")) != 1 {
		t.Fatalf("stderr = %q, want one LF-terminated record within 2048 bytes", stderr)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(bytes.TrimSuffix(stderr, []byte("\n")), &top); err != nil {
		t.Fatal(err)
	}
	if len(top) != 10 {
		t.Fatalf("source record keys = %d, want 10: %s", len(top), stderr)
	}
	var failure map[string]json.RawMessage
	if err := json.Unmarshal(top["failure"], &failure); err != nil {
		t.Fatal(err)
	}
	if len(failure) != 7 {
		t.Fatalf("failure keys = %d, want 7", len(failure))
	}
	return top, failure
}

func libraryStr(raw json.RawMessage) string {
	var s string
	_ = json.Unmarshal(raw, &s)
	return s
}

// TestLibraryStageCLI is the identity-bound provider control: a healthy
// stream writes each stage, and the actual next stage-read fault after one
// written stage emits the canonical source record at progress 1/1/1 with
// native exit 1. The driver side of that control (checkpoint, outer exit 7)
// is proven by the retainer's TestLibraryRetention over the same record.
func TestLibraryStageCLI(t *testing.T) {
	in := libraryTestInputs()
	boom := errors.New("boom")

	t.Run("healthy", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in, libraryStage(queue.StageStarted, 1000), libraryStage(queue.StageFinished, 2000))
		path := libraryIdentityFile(t, in, inputsLine, nil)
		var stdout, stderr bytes.Buffer
		if code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q07", 1, path); code != 0 {
			t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Fatalf("stderr = %s, want empty", stderr.String())
		}
		lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
		if len(lines) != 2 {
			t.Fatalf("stdout lines = %d: %s", len(lines), stdout.String())
		}
		for i, line := range lines {
			obs, err := benchprofile.DecodeLibraryObservation([]byte(line))
			if err != nil || obs.Sequence != int64(i+1) {
				t.Fatalf("line %d = %+v, %v", i, obs, err)
			}
		}
	})

	t.Run("healthy through argv", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in, libraryStage(queue.StageStarted, 1000))
		path := libraryIdentityFile(t, in, inputsLine, nil)
		var stdout, stderr bytes.Buffer
		args := []string{"-library-stage-read", "-library-case", "Q07", "-library-visit", "1"}
		if code := runLibraryStageArgs(args, bytes.NewReader(stream), &stdout, &stderr, path); code != 0 {
			t.Fatalf("exit = %d, stderr = %s", code, stderr.String())
		}
		if stdout.Len() == 0 || stderr.Len() != 0 {
			t.Fatalf("stdout/stderr = %s / %s", stdout.String(), stderr.String())
		}
	})

	t.Run("stage read fault after one written stage", func(t *testing.T) {
		inputsLine, _ := libraryLines(t, in)
		path := libraryIdentityFile(t, in, inputsLine, nil)
		var prefix bytes.Buffer
		prefix.Write(inputsLine)
		prefix.WriteByte('\n')
		st, _ := json.Marshal(libraryStage(queue.StageStarted, 1000))
		prefix.Write(st)
		prefix.WriteByte('\n')
		r := &libraryFailReader{data: prefix.Bytes(), failAt: prefix.Len(), err: boom}
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(r, &stdout, &stderr, "Q07", 1, path)
		if code != 1 {
			t.Fatalf("native exit = %d, want 1; stderr = %s", code, stderr.String())
		}
		if got := bytes.Count(stdout.Bytes(), []byte("\n")); got != 1 {
			t.Fatalf("stdout lines = %d, want the one healthy stage", got)
		}
		top, failure := librarySourceFields(t, stderr.Bytes())
		if libraryStr(failure["boundary_id"]) != "BC-LR:execution:native_stage:library_reader:stream:read" ||
			libraryStr(failure["reason"]) != "native_stage_read" ||
			libraryStr(top["family"]) != "child" || libraryStr(top["outcome"]) != "failed" ||
			libraryStr(top["status"]) != "native_stage_read" ||
			libraryStr(top["original_exit"]) != "unavailable" || libraryStr(top["producer_exit"]) != "unavailable" ||
			libraryStr(top["sink_exit"]) != "unavailable" {
			t.Fatalf("source = %s", stderr.String())
		}
		for key, want := range map[string]int64{"observation": 1, "operation": 1, "completed": 1} {
			var got int64
			if err := json.Unmarshal(top[key], &got); err != nil || got != want {
				t.Fatalf("%s = %d, %v; want %d", key, got, err, want)
			}
		}
		// The bare seven-key failure is never the source report: the retainer
		// refuses it there, and this record always carries the ten-key shape.
		if len(top) == 7 {
			t.Fatal("bare seven-key source report")
		}
		// Same-bytes link: the stderr bytes are exactly this canonical record;
		// TestLibraryRetention feeds these literal bytes to the retainer.
		wantBytes := `{"failure":{"boundary_id":"BC-LR:execution:native_stage:library_reader:stream:read","stage":"execution","resource":"native_stage","emitter":"library_reader","predicate":"stream","check":"read","reason":"native_stage_read"},"family":"child","outcome":"failed","status":"native_stage_read","observation":1,"operation":1,"completed":1,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}` + "\n"
		if stderr.String() != wantBytes {
			t.Fatalf("stderr bytes drifted:\n got %s\nwant %s", stderr.String(), wantBytes)
		}
	})

	t.Run("input read fault", func(t *testing.T) {
		r := &libraryFailReader{data: []byte("x"), failAt: 0, err: boom}
		var stdout, stderr bytes.Buffer
		if code := runLibraryStageRead(r, &stdout, &stderr, "Q07", 1, "/nonexistent/identity-absent"); code != 1 {
			t.Fatalf("exit = %d, want 1", code)
		}
		_, failure := librarySourceFields(t, stderr.Bytes())
		if libraryStr(failure["reason"]) != "native_input_read" {
			t.Fatalf("failure = %s", stderr.String())
		}
	})

	t.Run("input case absent", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in, libraryStage(queue.StageStarted, 1000))
		path := libraryIdentityFile(t, in, inputsLine, nil)
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q08", 1, path)
		_, failure := librarySourceFields(t, stderr.Bytes())
		if code != 3 || libraryStr(failure["boundary_id"]) != "BC-LR:prepare:native_inputs:library_reader:inventory:case" ||
			libraryStr(failure["reason"]) != "native_input_case" {
			t.Fatalf("exit = %d, failure = %s", code, stderr.String())
		}
	})

	t.Run("input visit absent", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in, libraryStage(queue.StageStarted, 1000))
		path := libraryIdentityFile(t, in, inputsLine, nil)
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q07", 99, path)
		_, failure := librarySourceFields(t, stderr.Bytes())
		if code != 3 || libraryStr(failure["boundary_id"]) != "BC-LR:prepare:native_inputs:library_reader:inventory:visit" ||
			libraryStr(failure["reason"]) != "native_input_visit" {
			t.Fatalf("exit = %d, failure = %s", code, stderr.String())
		}
	})

	t.Run("stage shape fault", func(t *testing.T) {
		inputsLine, _ := libraryLines(t, in)
		path := libraryIdentityFile(t, in, inputsLine, nil)
		stream := append(append([]byte{}, inputsLine...), '\n')
		stream = append(stream, []byte("{\"bogus\":1}\n")...)
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q07", 1, path)
		_, failure := librarySourceFields(t, stderr.Bytes())
		if code != 3 || libraryStr(failure["reason"]) != "native_stage_shape" {
			t.Fatalf("exit = %d, failure = %s", code, stderr.String())
		}
	})

	t.Run("stage empty", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in)
		path := libraryIdentityFile(t, in, inputsLine, nil)
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q07", 1, path)
		_, failure := librarySourceFields(t, stderr.Bytes())
		if code != 3 || libraryStr(failure["reason"]) != "native_stage_empty" {
			t.Fatalf("exit = %d, failure = %s", code, stderr.String())
		}
	})

	t.Run("identity acquisition fault", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in, libraryStage(queue.StageStarted, 1000))
		path := libraryIdentityFile(t, in, inputsLine, func(id *closureIdentity) {
			id.Run = "bench-20261017T101501Z"
		})
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q07", 1, path)
		_, failure := librarySourceFields(t, stderr.Bytes())
		if code != 3 || libraryStr(failure["reason"]) != "native_identity_acquisition" {
			t.Fatalf("exit = %d, failure = %s", code, stderr.String())
		}
	})

	t.Run("identity producer fault", func(t *testing.T) {
		inputsLine, stream := libraryLines(t, in, libraryStage(queue.StageStarted, 1000))
		path := libraryIdentityFile(t, in, inputsLine, func(id *closureIdentity) {
			id.Build = strings.Repeat("9", 64)
		})
		var stdout, stderr bytes.Buffer
		code := runLibraryStageRead(bytes.NewReader(stream), &stdout, &stderr, "Q07", 1, path)
		_, failure := librarySourceFields(t, stderr.Bytes())
		if code != 3 || libraryStr(failure["reason"]) != "native_identity_producer" {
			t.Fatalf("exit = %d, failure = %s", code, stderr.String())
		}
	})

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"parse", []string{"-library-stage-read", "-library-case"}, "native_cli_parse"},
		{"conflict duplicate", []string{"-library-stage-read", "-library-case", "Q07", "-library-case", "Q07", "-library-visit", "1"}, "native_cli_conflict"},
		{"conflict positional", []string{"-library-stage-read", "-library-case", "Q07", "-library-visit", "1", "extra"}, "native_cli_conflict"},
		{"case", []string{"-library-stage-read", "-library-case", "Q99", "-library-visit", "1"}, "native_cli_case"},
		{"visit zero", []string{"-library-stage-read", "-library-case", "Q07", "-library-visit", "0"}, "native_cli_visit"},
		{"visit leading zero", []string{"-library-stage-read", "-library-case", "Q07", "-library-visit", "01"}, "native_cli_visit"},
	} {
		t.Run("argv/"+tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := runLibraryStageArgs(tc.args, strings.NewReader(""), &stdout, &stderr, "/nonexistent/identity-absent")
			_, failure := librarySourceFields(t, stderr.Bytes())
			if code != 2 || libraryStr(failure["reason"]) != tc.want {
				t.Fatalf("exit = %d, want 2/%s; stderr = %s", code, tc.want, stderr.String())
			}
		})
	}
}

type libraryRepeatReader struct{ b byte }

func (r libraryRepeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = r.b
	}
	return len(p), nil
}

type libraryErrWriter struct{}

func (libraryErrWriter) Write(p []byte) (int, error) { return 0, errors.New("write boom") }

func libraryAssertBranch(t *testing.T, code int, stderr []byte, wantCode int, wantBoundary, wantReason, wantFamily string) {
	t.Helper()
	top, failure := librarySourceFields(t, stderr)
	if code != wantCode || libraryStr(failure["boundary_id"]) != wantBoundary ||
		libraryStr(failure["reason"]) != wantReason || libraryStr(top["family"]) != wantFamily ||
		libraryStr(top["outcome"]) != "failed" || libraryStr(top["status"]) != wantReason {
		t.Fatalf("exit=%d stderr=%s, want exit=%d boundary=%s reason=%s family=%s",
			code, stderr, wantCode, wantBoundary, wantReason, wantFamily)
	}
}

// TestLibraryStageBranches reaches the remaining fixed native-provider
// branches through the reader, asserting boundary, reason, exit and family
// per branch. Three branches are unreachable through this reader by
// construction and are documented, not fabricated: adapter_dispatch (the
// adapter returns only its five classified tokens), WRITE encode (the
// observation type always marshals), and WRITE record (a stage record at
// the 65536 cap plus the bounded stage fields cannot push the encoded
// observation over its cap). The WRITE bytes aggregate row is reachable at
// scale instead: the output aggregate cap (33554432) fires well before the
// 100000-stage count cap and the input byte cap, so it is not counted here.
// Deferred, seam-limited (no new tests): adapt-bounds through the CLI (a
// prefilled record set cannot be expressed through the CLI stream; the
// adapter-level bounds tests in TestLibraryStageAdapter cover it), and
// per-domain identity_acquisition mutations beyond Run
// (attempt/image/inputs/protocol/fixture), which would need one identity
// fixture variant per domain through this reader.
func TestLibraryStageBranches(t *testing.T) {
	in := libraryTestInputs()
	inputsLine, healthy := libraryLines(t, in, libraryStage(queue.StageStarted, 1000))
	path := libraryIdentityFile(t, in, inputsLine, nil)

	run := func(t *testing.T, r io.Reader, identityPath string, stdout io.Writer) (int, []byte) {
		t.Helper()
		var stderr bytes.Buffer
		code := runLibraryStageRead(r, stdout, &stderr, "Q07", 1, identityPath)
		return code, stderr.Bytes()
	}

	t.Run("input framing", func(t *testing.T) {
		code, stderr := run(t, strings.NewReader(`{"schema":1`), path, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:prepare:native_inputs:library_reader:contract:framing", "native_input_framing", "preparation")
	})
	t.Run("input shape", func(t *testing.T) {
		code, stderr := run(t, strings.NewReader("{}\n"), path, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:prepare:native_inputs:library_reader:contract:shape", "native_input_shape", "preparation")
	})
	t.Run("input bounds", func(t *testing.T) {
		code, stderr := run(t, libraryRepeatReader{b: 'a'}, path, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:prepare:native_stdin:library_reader:bounded:bytes", "native_input_bounds", "preparation")
	})
	t.Run("identity read", func(t *testing.T) {
		code, stderr := run(t, bytes.NewReader(healthy), "/nonexistent/library-identity-absent", io.Discard)
		libraryAssertBranch(t, code, stderr, 1, "BC-LR:prepare:native_identity:library_reader:binding:read", "native_identity_read", "preparation")
	})
	t.Run("identity shape", func(t *testing.T) {
		bad := filepath.Join(t.TempDir(), "bad-identity.json")
		if err := os.WriteFile(bad, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		code, stderr := run(t, bytes.NewReader(healthy), bad, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:prepare:native_identity:library_reader:binding:shape", "native_identity_shape", "preparation")
	})
	t.Run("stage framing", func(t *testing.T) {
		stream := append(append([]byte{}, inputsLine...), '\n')
		stream = append(stream, []byte(`{"selectedWorkId":11`)...)
		code, stderr := run(t, bytes.NewReader(stream), path, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_stage:library_reader:stream:framing", "native_stage_framing", "child")
	})
	t.Run("stage record", func(t *testing.T) {
		stream := append(append([]byte{}, inputsLine...), '\n')
		stream = append(stream, []byte(strings.Repeat("x", 70000)+"\n")...)
		code, stderr := run(t, bytes.NewReader(stream), path, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_stage:library_reader:bounded:record", "native_stage_record", "child")
	})
	t.Run("stage count", func(t *testing.T) {
		var buf bytes.Buffer
		buf.Write(inputsLine)
		buf.WriteByte('\n')
		for i := 0; i <= benchprofile.LibraryObsMax; i++ {
			state := queue.StageStarted
			if i%2 == 1 {
				state = queue.StageFinished
			}
			line, _ := json.Marshal(libraryStage(state, int64(i+1)))
			buf.Write(line)
			buf.WriteByte('\n')
		}
		code, stderr := run(t, &buf, path, io.Discard)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_stage:library_reader:bounded:count", "native_stage_count", "child")
	})
	adapt := func(t *testing.T, stages ...queue.StageObservation) (int, []byte) {
		t.Helper()
		_, stream := libraryLines(t, in, stages...)
		return run(t, bytes.NewReader(stream), path, io.Discard)
	}
	t.Run("adapt identity", func(t *testing.T) {
		bad := libraryStage(queue.StageStarted, 1000)
		bad.SlotID = 0
		code, stderr := adapt(t, bad)
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_adapter:library_adapter:stage:identity", "stage_identity_invalid", "observation")
	})
	t.Run("adapt order", func(t *testing.T) {
		code, stderr := adapt(t, libraryStage(queue.StageFinished, 1000))
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_adapter:library_adapter:stage:order", "stage_order_invalid", "observation")
	})
	t.Run("adapt clock", func(t *testing.T) {
		code, stderr := adapt(t, libraryStage(queue.StageStarted, 1000), libraryStage(queue.StageFinished, 999))
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_adapter:library_adapter:stage:clock", "stage_clock_invalid", "observation")
	})
	t.Run("adapt evidence", func(t *testing.T) {
		code, stderr := adapt(t, libraryStage(queue.StageStarted, 1000), libraryStage(queue.StageFailed, 2000))
		libraryAssertBranch(t, code, stderr, 3, "BC-LR:execution:native_adapter:library_adapter:stage:evidence", "stage_evidence_missing", "observation")
	})
	t.Run("write failure", func(t *testing.T) {
		code, stderr := run(t, bytes.NewReader(healthy), path, libraryErrWriter{})
		libraryAssertBranch(t, code, stderr, 1, "BC-LR:serialize:native_stdout:library_writer:stream:write", "native_output_write", "export")
		top, _ := librarySourceFields(t, stderr)
		var obs, op, done int64
		_ = json.Unmarshal(top["observation"], &obs)
		_ = json.Unmarshal(top["operation"], &op)
		_ = json.Unmarshal(top["completed"], &done)
		if obs != 1 || op != 1 || done != 0 {
			t.Fatalf("progress = %d/%d/%d, want 1/1/0", obs, op, done)
		}
	})
}
