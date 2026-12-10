package main

// The Library stage adapter and its read-only native stage reader. The queue
// owns the stage primitive, benchprofile owns the Library wire, and this file
// is the one seam between them: RecordLibraryStage adapts a live
// queue.StageObservation into a LibraryObservation, and runLibraryStageRead
// is the finite-stream reader the bencheffects dispatch exposes as
// -library-stage-read. A failure at any owned branch emits exactly one
// canonical OriginalSourceRecord on stderr; the nested failure keeps its
// seven-key tuple and no bare seven-key object is ever a source report.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"reflect"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// RecordLibraryStage validates one live producer stage against the frozen
// inputs and the record set's retained observations, then appends its point
// observation synchronously. It performs no I/O. The adapter assigns the
// stream sequence and binds the observation to the inputs' run, because the
// live stage primitive carries neither; every other field is the stage's own.
func RecordLibraryStage(inputs *benchprofile.LibraryInputs, records *benchprofile.LibraryRecordSet, caseID string, visit uint32, stage queue.StageObservation) error {
	if inputs == nil || records == nil {
		return benchprofile.Invalid("stage_identity_invalid")
	}
	if records.InputsSHA256 != inputs.SHA256() || records.Run != inputs.Run {
		return benchprofile.Invalid("stage_identity_invalid")
	}
	allowed := map[string]bool{}
	for _, b := range inputs.Builds {
		allowed[b.BinarySHA256] = true
	}
	for _, b := range records.ExecutedBuilds {
		if !allowed[b] {
			return benchprofile.Invalid("stage_identity_invalid")
		}
	}
	c, ok := inputs.Case(caseID)
	if !ok || visit < 1 || int64(visit) > c.Visits {
		return benchprofile.Invalid("stage_identity_invalid")
	}
	if len(stage.Reason) > 64 || stage.State == queue.StageFailed && stage.Reason == "" {
		return benchprofile.Invalid("stage_evidence_missing")
	}
	if stage.ObservedAt < 0 {
		return benchprofile.Invalid("stage_clock_invalid")
	}
	if err := queue.ValidateStage(stage); err != nil {
		return benchprofile.Invalid("stage_identity_invalid")
	}
	if len(records.Observations) >= benchprofile.LibraryObsMax {
		return benchprofile.Invalid("stage_bounds_exceeded")
	}
	// The previous edge is searched backwards within this observation's own
	// stream (case, visit, process, operation): a valid set carries strictly
	// increasing stream sequences in slice order, so the last stream
	// observation from the end carries the stream maximum, and the first
	// member/stage match from the end is the previous edge. Cross-visit and
	// cross-case edges never pair.
	var prevState string
	var prevAt int64
	havePrev := false
	var maxSeq int64
	haveSeq := false
	for i := len(records.Observations) - 1; i >= 0 && (!havePrev || !haveSeq); i-- {
		o := records.Observations[i]
		if o.Case != caseID || int64(visit) != o.Visit || o.ProcessRunID != inputs.Run || o.Operation != "import" {
			continue
		}
		if !haveSeq {
			maxSeq, haveSeq = o.Sequence, true
		}
		if o.Stage == nil || o.Stage.SelectedWorkID != stage.SelectedWorkID || o.Stage.SlotID != stage.SlotID || o.Stage.Stage != stage.Stage {
			continue
		}
		prevState, prevAt, havePrev = o.Stage.State, o.Stage.ObservedAt, true
	}
	if maxSeq+1 > benchprofile.LibraryObsMax {
		return benchprofile.Invalid("stage_bounds_exceeded")
	}
	if havePrev && stage.ObservedAt < prevAt {
		return benchprofile.Invalid("stage_clock_invalid")
	}
	switch stage.State {
	case queue.StageStarted:
		if havePrev && prevState == queue.StageStarted {
			return benchprofile.Invalid("stage_order_invalid")
		}
	case queue.StageFinished, queue.StageFailed:
		if !havePrev || prevState != queue.StageStarted {
			return benchprofile.Invalid("stage_order_invalid")
		}
	}
	st := stage
	status := map[string]string{queue.StageFinished: "success", queue.StageFailed: "failed", queue.StageStarted: "unknown"}[stage.State]
	obs := benchprofile.LibraryObservation{
		Case: caseID, Visit: int64(visit), Sequence: maxSeq + 1,
		ProcessRunID: inputs.Run, Operation: "import",
		StartNS: stage.ObservedAt, EndNS: stage.ObservedAt, Status: status,
		Stage: &st,
	}
	data, err := json.Marshal(obs)
	if err != nil || len(data) > benchprofile.LibraryRecordMax {
		return benchprofile.Invalid("stage_bounds_exceeded")
	}
	if records.SamplesBytes()+int64(len(data))+1 > benchprofile.LibrarySamplesMax {
		return benchprofile.Invalid("stage_bounds_exceeded")
	}
	records.Observations = append(records.Observations, obs)
	records.NoteAppended(int64(len(data)) + 1)
	return nil
}

// ---- the native stage reader -------------------------------------------------

type libraryFailure struct {
	BoundaryID string `json:"boundary_id"`
	Stage      string `json:"stage"`
	Resource   string `json:"resource"`
	Emitter    string `json:"emitter"`
	Predicate  string `json:"predicate"`
	Check      string `json:"check"`
	Reason     string `json:"reason"`
}

type librarySourceRecord struct {
	Failure      libraryFailure  `json:"failure"`
	Family       string          `json:"family"`
	Outcome      string          `json:"outcome"`
	Status       string          `json:"status"`
	Observation  int64           `json:"observation"`
	Operation    int64           `json:"operation"`
	Completed    int64           `json:"completed"`
	OriginalExit json.RawMessage `json:"original_exit"`
	ProducerExit json.RawMessage `json:"producer_exit"`
	SinkExit     json.RawMessage `json:"sink_exit"`
}

var libraryUnavailable = json.RawMessage(`"unavailable"`)

// emitLibrarySource writes the one canonical source record for boundaryID and
// returns the relation exit: N1 is 1, N2 is 2, N3 is 3. The exits inside the
// record stay unavailable: this process has not observed its own exit, and
// the caller retains the actual result separately.
func emitLibrarySource(stderr io.Writer, boundaryID, reason, family string, exit int, progress [3]int64) int {
	parts := strings.Split(boundaryID, ":")
	if len(parts) != 6 {
		return exit
	}
	rec := librarySourceRecord{
		Failure: libraryFailure{BoundaryID: boundaryID, Stage: parts[1], Resource: parts[2],
			Emitter: parts[3], Predicate: parts[4], Check: parts[5], Reason: reason},
		Family: family, Outcome: "failed", Status: reason,
		Observation: progress[0], Operation: progress[1], Completed: progress[2],
		OriginalExit: libraryUnavailable, ProducerExit: libraryUnavailable, SinkExit: libraryUnavailable,
	}
	data, err := json.Marshal(rec)
	if err != nil || len(data)+1 > 2048 {
		return exit
	}
	_, _ = stderr.Write(append(data, '\n'))
	return exit
}

type libraryLineKind int

const (
	libraryLineOK libraryLineKind = iota
	libraryLineEOF
	libraryLineFrame
	libraryLineReadErr
	libraryLineOverRecord
	libraryLineOverTotal
)

type libraryLineReader struct {
	br    *bufio.Reader
	total int64
}

// readLine returns one LF-terminated line without its LF, classified so the
// caller can name the exact branch that failed. Over-record and over-total
// are detected while accumulating, before any allocation past the cap.
func (r *libraryLineReader) readLine(maxRecord, maxTotal int64) ([]byte, libraryLineKind) {
	var line []byte
	for {
		frag, err := r.br.ReadSlice('\n')
		frag = bytes.TrimSuffix(frag, []byte("\n"))
		isLF := err == nil
		r.total += int64(len(frag))
		if isLF {
			r.total++
		}
		line = append(line, frag...)
		if int64(len(line)) > maxRecord {
			return nil, libraryLineOverRecord
		}
		if r.total > maxTotal {
			return nil, libraryLineOverTotal
		}
		if isLF {
			return line, libraryLineOK
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if len(line) == 0 {
				return nil, libraryLineEOF
			}
			return nil, libraryLineFrame
		}
		return nil, libraryLineReadErr
	}
}

func decodeLibraryStage(data []byte) (queue.StageObservation, bool) {
	var st queue.StageObservation
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return st, false
	}
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return st, false
		}
		k, ok := kt.(string)
		if !ok || seen[k] {
			return st, false
		}
		switch k {
		case "selectedWorkId", "slotId", "stage", "state", "reason", "observedAt":
		default:
			return st, false
		}
		seen[k] = true
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return st, false
		}
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		return st, false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return st, false
	}
	for _, k := range []string{"selectedWorkId", "slotId", "stage", "state", "observedAt"} {
		if !seen[k] {
			return st, false
		}
	}
	d2 := json.NewDecoder(bytes.NewReader(data))
	d2.DisallowUnknownFields()
	if err := d2.Decode(&st); err != nil {
		return st, false
	}
	return st, true
}

const (
	libraryTotalMax = 33554432
	libraryStageMax = 65536
)

// runLibraryStageRead is the read-only native stage reader: stdin carries the
// canonical LibraryInputs line, then queue.StageObservation lines; stdout
// carries one LibraryObservation line per accepted stage. It reads no other
// file than the authoritative identity, owns no clock and writes no sample.
func runLibraryStageRead(in io.Reader, stdout, stderr io.Writer, caseID string, visit int64, identityPath string) int {
	var progress [3]int64
	r := &libraryLineReader{br: bufio.NewReaderSize(in, 4096)}
	line, kind := r.readLine(libraryTotalMax, libraryTotalMax)
	switch kind {
	case libraryLineReadErr:
		return emitLibrarySource(stderr, "BC-LR:prepare:native_inputs:library_reader:contract:read", "native_input_read", "preparation", 1, progress)
	case libraryLineEOF, libraryLineFrame:
		return emitLibrarySource(stderr, "BC-LR:prepare:native_inputs:library_reader:contract:framing", "native_input_framing", "preparation", 3, progress)
	case libraryLineOverRecord, libraryLineOverTotal:
		return emitLibrarySource(stderr, "BC-LR:prepare:native_stdin:library_reader:bounded:bytes", "native_input_bounds", "preparation", 3, progress)
	}
	inputs, err := benchprofile.DecodeLibraryInputs(line)
	if err != nil {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_inputs:library_reader:contract:shape", "native_input_shape", "preparation", 3, progress)
	}
	c, ok := inputs.Case(caseID)
	if !ok {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_inputs:library_reader:inventory:case", "native_input_case", "preparation", 3, progress)
	}
	if visit < 1 || visit > c.Visits {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_inputs:library_reader:inventory:visit", "native_input_visit", "preparation", 3, progress)
	}
	idData, idErr := readBounded(identityPath, 4096)
	if idErr != nil && idErr.Error() == "file_invalid" {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_identity:library_reader:binding:shape", "native_identity_shape", "preparation", 3, progress)
	}
	if idErr != nil {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_identity:library_reader:binding:read", "native_identity_read", "preparation", 1, progress)
	}
	var id closureIdentity
	if closureDecodeJSON(idData, &id, reflect.TypeFor[closureIdentity](), 4096, "identity") != nil ||
		!benchprofile.ValidRunName(id.Run) || !benchprofile.IsLowerHex(id.Attempt, 32) {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_identity:library_reader:binding:shape", "native_identity_shape", "preparation", 3, progress)
	}
	inputsDigest := sha256.Sum256(line)
	imageOK := strings.HasPrefix(id.Image, "sha256:") && benchprofile.IsLowerHex(strings.TrimPrefix(id.Image, "sha256:"), 64)
	if id.Run != inputs.Run || id.Inputs != hex.EncodeToString(inputsDigest[:]) || id.Protocol != inputs.ProtocolSHA256 ||
		id.Fixture != inputs.FixtureDigest || !imageOK {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_identity:library_reader:binding:acquisition", "native_identity_acquisition", "preparation", 3, progress)
	}
	built := false
	for _, b := range inputs.Builds {
		built = built || b.BinarySHA256 == id.Build
	}
	if !built {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_identity:library_reader:binding:producer", "native_identity_producer", "preparation", 3, progress)
	}
	records := &benchprofile.LibraryRecordSet{
		InputsSHA256: inputs.SHA256(), Run: inputs.Run,
		ExecutedBuilds: []string{id.Build}, Observations: []benchprofile.LibraryObservation{},
	}
	var outTotal int64
	for {
		sline, skind := r.readLine(libraryStageMax, libraryTotalMax)
		switch skind {
		case libraryLineEOF:
			if progress[0] == 0 {
				return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:inventory:empty", "native_stage_empty", "child", 3, progress)
			}
			return 0
		case libraryLineReadErr:
			return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:stream:read", "native_stage_read", "child", 1, progress)
		case libraryLineFrame:
			return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:stream:framing", "native_stage_framing", "child", 3, progress)
		case libraryLineOverRecord:
			return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:bounded:record", "native_stage_record", "child", 3, progress)
		case libraryLineOverTotal:
			return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:bounded:count", "native_stage_count", "child", 3, progress)
		}
		st, ok := decodeLibraryStage(sline)
		if !ok {
			return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:stream:shape", "native_stage_shape", "child", 3, progress)
		}
		progress[0]++
		if progress[0] > benchprofile.LibraryObsMax {
			return emitLibrarySource(stderr, "BC-LR:execution:native_stage:library_reader:bounded:count", "native_stage_count", "child", 3, progress)
		}
		progress[1]++
		before := len(records.Observations)
		if err := RecordLibraryStage(&inputs, records, caseID, uint32(visit), st); err != nil {
			reason, _ := benchprofile.InvalidReason(err)
			idByReason := map[string][2]string{
				"stage_identity_invalid": {"BC-LR:execution:native_adapter:library_adapter:stage:identity", "stage_identity_invalid"},
				"stage_order_invalid":    {"BC-LR:execution:native_adapter:library_adapter:stage:order", "stage_order_invalid"},
				"stage_clock_invalid":    {"BC-LR:execution:native_adapter:library_adapter:stage:clock", "stage_clock_invalid"},
				"stage_bounds_exceeded":  {"BC-LR:execution:native_adapter:library_adapter:stage:bounds", "stage_bounds_exceeded"},
				"stage_evidence_missing": {"BC-LR:execution:native_adapter:library_adapter:stage:evidence", "stage_evidence_missing"},
			}
			if row, ok := idByReason[reason]; ok {
				return emitLibrarySource(stderr, row[0], row[1], "observation", 3, progress)
			}
			// RecordLibraryStage returns only the five classified tokens
			// above, so this dispatch branch is defensive: reached only if
			// the adapter later grows an unclassified operational error.
			return emitLibrarySource(stderr, "BC-LR:execution:native_adapter:library_reader:dispatch:failure", "native_adapter_dispatch", "child", 1, progress)
		}
		obs := records.Observations[before]
		data, err := json.Marshal(obs)
		if err != nil {
			return emitLibrarySource(stderr, "BC-LR:serialize:native_stdout:library_writer:record:encode", "native_output_encode", "export", 1, progress)
		}
		if len(data) > libraryStageMax {
			return emitLibrarySource(stderr, "BC-LR:serialize:native_stdout:library_writer:bounded:record", "native_output_record", "export", 3, progress)
		}
		if outTotal+int64(len(data))+1 > libraryTotalMax {
			return emitLibrarySource(stderr, "BC-LR:serialize:native_stdout:library_writer:bounded:bytes", "native_output_bounds", "export", 3, progress)
		}
		n, werr := stdout.Write(append(data, '\n'))
		if werr != nil || n != len(data)+1 {
			return emitLibrarySource(stderr, "BC-LR:serialize:native_stdout:library_writer:stream:write", "native_output_write", "export", 1, progress)
		}
		outTotal += int64(len(data)) + 1
		progress[2]++
	}
}

// libraryStageRequested reports whether args select the native stage mode in
// either flag spelling.
func libraryStageRequested(args []string) bool {
	for _, a := range args {
		name, val, _ := strings.Cut(a, "=")
		name = strings.TrimLeft(name, "-")
		if name == "library-stage-read" && (val == "" || val == "true") {
			return true
		}
	}
	return false
}

var libraryModeFlags = map[string]bool{
	"out": true, "order": true, "judge": true, "closure": true, "closure-judge": true,
	"closure-rehearse": true, "child-hold": true, "closure-command-proof": true,
}

// runLibraryStageArgs parses exactly `-library-stage-read -library-case Q07
// -library-visit 1`: no duplicate, positional or foreign mode flag, a fixed
// case and a canonical positive uint32 visit. Every refusal is one source
// record with its relation exit.
func runLibraryStageArgs(args []string, stdin io.Reader, stdout, stderr io.Writer, identityPath string) int {
	var progress [3]int64
	counts := map[string]int{}
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		name = strings.TrimLeft(name, "-")
		counts[name]++
		if strings.HasPrefix(a, "-") && libraryModeFlags[name] {
			return emitLibrarySource(stderr, "BC-LR:prepare:native_cli:library_cli:contract:conflict", "native_cli_conflict", "preparation", 2, progress)
		}
	}
	for _, n := range []string{"library-stage-read", "library-case", "library-visit"} {
		if counts[n] > 1 {
			return emitLibrarySource(stderr, "BC-LR:prepare:native_cli:library_cli:contract:conflict", "native_cli_conflict", "preparation", 2, progress)
		}
	}
	fs := flag.NewFlagSet("bencheffects", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	_ = fs.Bool("library-stage-read", false, "")
	caseID := fs.String("library-case", "", "")
	visitText := fs.String("library-visit", "", "")
	if err := fs.Parse(args); err != nil {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_cli:library_cli:contract:parse", "native_cli_parse", "preparation", 2, progress)
	}
	if fs.NArg() != 0 {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_cli:library_cli:contract:conflict", "native_cli_conflict", "preparation", 2, progress)
	}
	if !benchprofile.ValidLibraryCaseID(*caseID) {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_cli:library_cli:contract:case", "native_cli_case", "preparation", 2, progress)
	}
	visit, ok := parseLibraryVisit(*visitText)
	if !ok {
		return emitLibrarySource(stderr, "BC-LR:prepare:native_cli:library_cli:contract:visit", "native_cli_visit", "preparation", 2, progress)
	}
	return runLibraryStageRead(stdin, stdout, stderr, *caseID, visit, identityPath)
}

func parseLibraryVisit(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	v, err := strconv.ParseUint(s, 10, 32)
	if err != nil || v < 1 {
		return 0, false
	}
	return int64(v), true
}
