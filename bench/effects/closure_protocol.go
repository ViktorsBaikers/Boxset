package main

// The closure-v1 evidence wire: one strict JSONL record set written by the
// acquisition, read by the same decoder in rehearsal and judgment. The layout
// is references/closure-evidence-contracts.md "Closure wire contract"; the
// canonical host/build/input types stay in benchprofile.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
)

const (
	closureProtocol     = "closure-v1"
	closureWireSchema   = 1
	closureHeaderMax    = 65536
	closureExecutionMax = 1048576
	closureTotalMax     = 33554432

	closureMaxCounter = int64(1) << 50
	closureMaxTime    = math.MaxInt64

	closureBudgetList  = int64(20_000_000)
	closureBudgetFTS   = int64(10_000_000)
	closureBudgetStart = int64(100_000_000)

	closureControlHold = int64(150_000_000)
)

// Population is the accepted logical fixture recipe.
type closurePopulation struct {
	Movies         int64 `json:"movies"`
	Series         int64 `json:"series"`
	Episodes       int64 `json:"episodes"`
	SlotEpisodes   int64 `json:"slot_episodes"`
	History        int64 `json:"history"`
	Releases       int64 `json:"releases"`
	VisibleAliases int64 `json:"visible_aliases"`
	Titles         int64 `json:"titles"`
	Slots          int64 `json:"slots"`
}

var closureAcceptedPopulation = closurePopulation{
	Movies: closureMovies, Series: closureSeries, Episodes: closureEpisodes,
	SlotEpisodes: closureSlotEpisodes, History: closureHistory, Releases: closureReleases,
	VisibleAliases: closureAliases, Titles: closureTitles, Slots: closureTitles * closureSlotPerTitle,
}

// Inventory is the frozen per-execution and per-series cardinality.
type closureInventory struct {
	Pairs                   int64 `json:"pairs"`
	Executions              int64 `json:"executions"`
	ListCases               int64 `json:"list_cases"`
	FTSCases                int64 `json:"fts_cases"`
	ColdPerCase             int64 `json:"cold_per_case"`
	WarmupsPerCase          int64 `json:"warmups_per_case"`
	WarmPerCase             int64 `json:"warm_per_case"`
	ColdWorkersPerExecution int64 `json:"cold_workers_per_execution"`
	WarmWorkersPerExecution int64 `json:"warm_workers_per_execution"`
	JobsPerExecution        int64 `json:"jobs_per_execution"`
}

var closureAcceptedInventory = closureInventory{
	Pairs: 10, Executions: 20, ListCases: 24, FTSCases: 2,
	ColdPerCase: 5, WarmupsPerCase: 20, WarmPerCase: 100,
	ColdWorkersPerExecution: 130, WarmWorkersPerExecution: 1, JobsPerExecution: 50,
}

// closureArm is one independently built executor of the series.
type closureArm struct {
	ID           string             `json:"id"`
	SourceSHA256 string             `json:"source_sha256"`
	BinarySHA256 string             `json:"binary_sha256"`
	Build        benchprofile.Build `json:"build"`
	Control      string             `json:"control"`
}

// closureCase is one list or FTS workload case.
type closureCase struct {
	ID      int64  `json:"id"`
	Limit   int64  `json:"limit"`
	Library string `json:"library"`
	Kind    string `json:"kind"`
	Sort    string `json:"sort"`
	Desc    bool   `json:"desc"`
	Search  string `json:"search"`
}

// closureHeader is the first wire object.
type closureHeader struct {
	Schema               int64             `json:"schema"`
	Type                 string            `json:"type"`
	Run                  string            `json:"run"`
	Attempt              string            `json:"attempt"`
	Purpose              string            `json:"purpose"`
	Mode                 string            `json:"mode"`
	Image                string            `json:"image"`
	Inputs               string            `json:"inputs"`
	SourceInputs         string            `json:"source_inputs"`
	Protocol             string            `json:"protocol"`
	ProtocolSHA256       string            `json:"protocol_sha256"`
	FixtureRecipeSHA256  string            `json:"fixture_recipe_sha256"`
	FixtureLogicalSHA256 string            `json:"fixture_logical_sha256"`
	SchemaSHA256         string            `json:"schema_sha256"`
	HarnessSHA256        string            `json:"harness_sha256"`
	ToolchainSHA256      string            `json:"toolchain_sha256"`
	BenchstatSHA256      string            `json:"benchstat_sha256"`
	ProfileSHA256        string            `json:"profile_sha256"`
	TimeUnit             string            `json:"time_unit"`
	ByteUnit             string            `json:"byte_unit"`
	CounterUnit          string            `json:"counter_unit"`
	CacheDefinition      string            `json:"cache_definition"`
	Seed                 int64             `json:"seed"`
	Fixture              closurePopulation `json:"fixture"`
	Arms                 []closureArm      `json:"arms"`
	Expected             closureInventory  `json:"expected"`
}

// closureCall is one measured domain call.
type closureCall struct {
	Ordinal      int64  `json:"ordinal"`
	StartNS      int64  `json:"start_ns"`
	EndNS        int64  `json:"end_ns"`
	ElapsedNS    int64  `json:"elapsed_ns"`
	ResultSHA256 string `json:"result_sha256"`
	ResultCount  int64  `json:"result_count"`
}

// closureQuery is one case's calls in one cache state.
type closureQuery struct {
	Case    closureCase   `json:"case"`
	Cache   string        `json:"cache"`
	Warmups int64         `json:"warmups"`
	Samples []closureCall `json:"samples"`
}

// closureJob is one admitted prune journey.
type closureJob struct {
	Ordinal       int64 `json:"ordinal"`
	Worker        int64 `json:"worker"`
	JobID         int64 `json:"job_id"`
	AcceptStartNS int64 `json:"accept_start_ns"`
	AcceptEndNS   int64 `json:"accept_end_ns"`
	RunningNS     int64 `json:"running_ns"`
	SucceededNS   int64 `json:"succeeded_ns"`
	StartNS       int64 `json:"start_ns"`
	PostAcceptNS  int64 `json:"post_accept_ns"`
	ControlHoldNS int64 `json:"control_hold_ns"`
	WriterWaitNS  int64 `json:"writer_wait_ns"`
	BulkCommits   int64 `json:"bulk_commits"`
}

// closureLoad is the two background leases observed around every interval.
type closureLoad struct {
	Slots              int64     `json:"slots"`
	AcquiredNS         []int64   `json:"acquired_ns"`
	ReleasedNS         []int64   `json:"released_ns"`
	Operations         []int64   `json:"operations"`
	Commits            []int64   `json:"commits"`
	IntervalOperations [][]int64 `json:"interval_operations"`

	live    *closureLiveState
	failure error
}

type closureLiveState struct {
	ops     [2]atomic.Int64
	commits [2]atomic.Int64
}

// closureSettings mirrors the two canonical connection policies.
type closureSettings struct {
	Writer        closurePolicy `json:"writer"`
	Reader        closurePolicy `json:"reader"`
	ReaderCount   int64         `json:"reader_count"`
	WriterMaxOpen int64         `json:"writer_max_open"`
	ReaderMaxOpen int64         `json:"reader_max_open"`
}

type closurePolicy struct {
	ForeignKeys         int64  `json:"foreign_keys"`
	BusyTimeoutMS       int64  `json:"busy_timeout_ms"`
	CacheSize           int64  `json:"cache_size"`
	MmapSize            int64  `json:"mmap_size"`
	JournalSizeLimit    int64  `json:"journal_size_limit"`
	JournalMode         string `json:"journal_mode"`
	Synchronous         int64  `json:"synchronous"`
	QueryOnly           int64  `json:"query_only"`
	AutoVacuum          int64  `json:"auto_vacuum"`
	FullFsync           int64  `json:"full_fsync"`
	CheckpointFullFsync int64  `json:"checkpoint_full_fsync"`
}

// closureProbe is one completed foreground probe.
type closureProbe struct {
	WaitNS   int64 `json:"wait_ns"`
	CommitNS int64 `json:"commit_ns"`
	Ordinal  int64 `json:"ordinal"`
}

// closureWAL is the measured store's WAL and checkpoint state.
type closureWAL struct {
	FileBytes      int64 `json:"file_bytes"`
	DBBytes        int64 `json:"db_bytes"`
	PageSize       int64 `json:"page_size"`
	CheckpointBusy int64 `json:"checkpoint_busy"`
	LogFrames      int64 `json:"log_frames"`
	Checkpointed   int64 `json:"checkpointed"`
}

// closureStore is one worker's store window.
type closureStore struct {
	Settings       closureSettings `json:"settings"`
	ConnectsWriter int64           `json:"connects_writer"`
	ConnectsReader int64           `json:"connects_reader"`
	CommitsStart   int64           `json:"commits_start"`
	CommitsEnd     int64           `json:"commits_end"`
	Probes         []closureProbe  `json:"probes"`
	WAL            closureWAL      `json:"wal"`
	WrittenBytes   int64           `json:"written_bytes"`
	LogicalBytes   int64           `json:"logical_bytes"`
}

// closureProcess is one process-wide resource window.
type closureProcess struct {
	RSSStartBytes   int64 `json:"rss_start_bytes"`
	RSSEndBytes     int64 `json:"rss_end_bytes"`
	HWMBytes        int64 `json:"hwm_bytes"`
	HeapStartBytes  int64 `json:"heap_start_bytes"`
	HeapEndBytes    int64 `json:"heap_end_bytes"`
	GoSysStartBytes int64 `json:"go_sys_start_bytes"`
	GoSysEndBytes   int64 `json:"go_sys_end_bytes"`
	MallocsStart    int64 `json:"mallocs_start"`
	MallocsEnd      int64 `json:"mallocs_end"`
	AllocBytesStart int64 `json:"alloc_bytes_start"`
	AllocBytesEnd   int64 `json:"alloc_bytes_end"`
	ReadBytesStart  int64 `json:"read_bytes_start"`
	ReadBytesEnd    int64 `json:"read_bytes_end"`
	WriteBytesStart int64 `json:"write_bytes_start"`
	WriteBytesEnd   int64 `json:"write_bytes_end"`
	Operations      int64 `json:"operations"`
	LocalStartNS    int64 `json:"local_start_ns"`
	LocalEndNS      int64 `json:"local_end_ns"`
}

// closureContainer is the measured container's cgroup window.
type closureContainer struct {
	CurrentStartBytes int64 `json:"current_start_bytes"`
	CurrentEndBytes   int64 `json:"current_end_bytes"`
	PeakBytes         int64 `json:"peak_bytes"`
	OOMStart          int64 `json:"oom_start"`
	OOMEnd            int64 `json:"oom_end"`
	OOMKillStart      int64 `json:"oom_kill_start"`
	OOMKillEnd        int64 `json:"oom_kill_end"`
}

// closureWorker is one cold or warm process lifetime.
type closureWorker struct {
	ID             int64          `json:"id"`
	Kind           string         `json:"kind"`
	BinarySHA256   string         `json:"binary_sha256"`
	BuildSHA256    string         `json:"build_sha256"`
	LaunchNS       int64          `json:"launch_ns"`
	ExitNS         int64          `json:"exit_ns"`
	LocalElapsedNS int64          `json:"local_elapsed_ns"`
	Resources      closureProcess `json:"resources"`
	Queries        []closureQuery `json:"queries"`
	Load           closureLoad    `json:"load"`
	Store          closureStore   `json:"store"`
}

// closureExecution is one reset store's complete observation.
type closureExecution struct {
	Schema               int64            `json:"schema"`
	Type                 string           `json:"type"`
	HeaderSHA256         string           `json:"header_sha256"`
	Position             int64            `json:"position"`
	Pair                 int64            `json:"pair"`
	Slot                 int64            `json:"slot"`
	Arm                  string           `json:"arm"`
	StartNS              int64            `json:"start_ns"`
	EndNS                int64            `json:"end_ns"`
	FixtureLogicalSHA256 string           `json:"fixture_logical_sha256"`
	Workers              []closureWorker  `json:"workers"`
	Jobs                 []closureJob     `json:"jobs"`
	Parent               closureProcess   `json:"parent"`
	Container            closureContainer `json:"container"`
	WorkPeakBytes        int64            `json:"work_peak_bytes"`
	ElapsedNS            int64            `json:"elapsed_ns"`
}

// closureRecordSet is the decoded wire.
type closureRecordSet struct {
	Header       closureHeader
	Executions   []closureExecution
	HeaderSHA256 string
	Bytes        int
}

// ---- encoding -------------------------------------------------------------

// encodeClosureRecordSet writes the one canonical JSONL form.
func encodeClosureRecordSet(set *closureRecordSet) ([]byte, error) {
	if err := validateClosureHeader(&set.Header); err != nil {
		return nil, err
	}
	for i := range set.Header.Arms {
		if set.Header.Arms[i].Build.Tags == nil {
			set.Header.Arms[i].Build.Tags = []string{}
		}
		if set.Header.Arms[i].Build.Modules == nil {
			set.Header.Arms[i].Build.Modules = []benchprofile.Module{}
		}
	}
	header, err := json.Marshal(&set.Header)
	if err != nil {
		return nil, err
	}
	if err := validateClosureSeries(set); err != nil {
		return nil, err
	}
	header = append(header, '\n')
	if len(header) > closureHeaderMax {
		return nil, benchprofile.Invalid("header_oversized")
	}
	hash := sha256Hex(header)
	var buf bytes.Buffer
	buf.Write(header)
	for i := range set.Executions {
		exec := &set.Executions[i]
		exec.Schema = closureWireSchema
		exec.Type = "execution"
		exec.HeaderSHA256 = hash
		if err := validateClosureExecution(&set.Header, exec); err != nil {
			return nil, err
		}
		line, err := json.Marshal(exec)
		if err != nil {
			return nil, err
		}
		line = append(line, '\n')
		if len(line) > closureExecutionMax {
			return nil, benchprofile.Invalid("execution_oversized")
		}
		if buf.Len()+len(line) > closureTotalMax {
			return nil, benchprofile.Invalid("recordset_oversized")
		}
		buf.Write(line)
	}
	return buf.Bytes(), nil
}

// decodeClosureRecordSet is the one strict reader of the wire.
func decodeClosureRecordSet(data []byte) (*closureRecordSet, error) {
	if len(data) > closureTotalMax {
		return nil, benchprofile.Invalid("recordset_oversized")
	}
	if len(data) == 0 || data[0] == 0xef {
		return nil, benchprofile.Invalid("wire_malformed")
	}
	if data[len(data)-1] != '\n' || bytes.ContainsRune(data, '\r') {
		return nil, benchprofile.Invalid("wire_malformed")
	}
	lines := bytes.Split(data[:len(data)-1], []byte{'\n'})
	if len(lines) == 0 {
		return nil, benchprofile.Invalid("wire_malformed")
	}
	var header closureHeader
	if err := closureDecodeJSON(lines[0], &header, reflect.TypeFor[closureHeader](), closureHeaderMax, "header"); err != nil {
		return nil, err
	}
	if err := validateClosureHeader(&header); err != nil {
		return nil, err
	}
	hash := sha256Hex(append(append([]byte{}, lines[0]...), '\n'))
	set := &closureRecordSet{Header: header, HeaderSHA256: hash, Bytes: len(data)}
	for _, line := range lines[1:] {
		if len(line) == 0 {
			return nil, benchprofile.Invalid("wire_blank")
		}
		if len(line) > closureExecutionMax {
			return nil, benchprofile.Invalid("execution_oversized")
		}
		var exec closureExecution
		if err := closureDecodeJSON(line, &exec, reflect.TypeFor[closureExecution](), closureExecutionMax, "execution"); err != nil {
			return nil, err
		}
		if err := validateClosureExecution(&header, &exec); err != nil {
			return nil, err
		}
		if exec.HeaderSHA256 != hash {
			return nil, benchprofile.Invalid("header_join")
		}
		set.Executions = append(set.Executions, exec)
	}
	if err := validateClosureSeries(set); err != nil {
		return nil, err
	}
	return set, nil
}

// closureDecodeJSON is the strict object/array decoder: exact keys at every
// depth, no duplicate key, no null and integer-only numbers.
func closureDecodeJSON(data []byte, dst any, typ reflect.Type, max int, reason string) error {
	if len(data) > max {
		return benchprofile.Invalid(reason + "_oversized")
	}
	if err := closureShape(data, typ, reason); err != nil {
		return err
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return benchprofile.Invalid(reason + "_malformed")
	}
	return nil
}

func closureShape(data []byte, typ reflect.Type, reason string) error {
	bad := benchprofile.Invalid(reason + "_malformed")
	switch typ.Kind() {
	case reflect.Struct:
		fields := map[string]reflect.Type{}
		for i := range typ.NumField() {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			fields[name] = f.Type
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		tok, err := dec.Token()
		if err != nil || tok != json.Delim('{') {
			return bad
		}
		seen := map[string]bool{}
		for dec.More() {
			t, err := dec.Token()
			if err != nil {
				return bad
			}
			k, ok := t.(string)
			if !ok || seen[k] {
				return bad
			}
			ft, declared := fields[k]
			if !declared {
				return benchprofile.Invalid(reason + "_unexpected")
			}
			seen[k] = true
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				return bad
			}
			if err := closureShape(raw, ft, reason); err != nil {
				return err
			}
		}
		if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
			return bad
		}
		if len(seen) != len(fields) {
			return benchprofile.Invalid(reason + "_incomplete")
		}
		return closureNoTrailing(dec, reason)
	case reflect.Slice:
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		tok, err := dec.Token()
		if err != nil || tok != json.Delim('[') {
			return bad
		}
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				return bad
			}
			if err := closureShape(raw, typ.Elem(), reason); err != nil {
				return err
			}
		}
		if tok, err = dec.Token(); err != nil || tok != json.Delim(']') {
			return bad
		}
		return closureNoTrailing(dec, reason)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return bad
	}
	if typ.Kind() == reflect.Int64 {
		n := string(trimmed)
		if !closureIntegerToken(n) {
			return bad
		}
	}
	return nil
}

func closureNoTrailing(dec *json.Decoder, reason string) error {
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return benchprofile.Invalid(reason + "_trailing")
	}
	return nil
}

func closureIntegerToken(s string) bool {
	if s == "" {
		return false
	}
	if s[0] == '-' {
		s = s[1:]
	}
	if s == "" || len(s) > 19 || len(s) > 1 && s[0] == '0' {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// ---- wire validation ------------------------------------------------------

func closureDigest(s string) bool { return benchprofile.IsLowerHex(s, 64) }

func closureInRange(v, max int64) bool { return v >= 0 && v <= max }

func closureAllInRange(values []int64, max int64) bool {
	for _, v := range values {
		if !closureInRange(v, max) {
			return false
		}
	}
	return true
}

func validateClosureHeader(h *closureHeader) error {
	bad := benchprofile.Invalid("header_malformed")
	if h.Schema != closureWireSchema || h.Type != "header" || !benchprofile.ValidRunName(h.Run) ||
		!benchprofile.IsLowerHex(h.Attempt, 32) || h.Protocol != closureProtocol {
		return bad
	}
	switch h.Purpose {
	case "acquisition", "rehearsal":
	default:
		return bad
	}
	switch h.Mode {
	case "aa", "compare", "query-slow", "write-block":
	default:
		return bad
	}
	if !strings.HasPrefix(h.Image, "sha256:") || !closureDigest(strings.TrimPrefix(h.Image, "sha256:")) {
		return bad
	}
	for _, d := range []string{h.Inputs, h.SourceInputs, h.ProtocolSHA256, h.FixtureRecipeSHA256,
		h.FixtureLogicalSHA256, h.SchemaSHA256, h.HarnessSHA256, h.ToolchainSHA256,
		h.BenchstatSHA256, h.ProfileSHA256} {
		if !closureDigest(d) {
			return bad
		}
	}
	if h.TimeUnit != "ns" || h.ByteUnit != "B" || h.CounterUnit != "count" ||
		h.CacheDefinition != "process-sqlite-cold/kernel-uncontrolled" || h.Seed != closureSeed {
		return bad
	}
	if h.Fixture != closureAcceptedPopulation || h.Expected != closureAcceptedInventory {
		return bad
	}
	if len(h.Arms) != 2 {
		return bad
	}
	want := map[string]struct{}{}
	switch h.Mode {
	case "aa":
		want = map[string]struct{}{"a1": {}, "a2": {}}
	case "compare":
		want = map[string]struct{}{"base": {}, "head": {}}
	case "query-slow", "write-block":
		want = map[string]struct{}{"healthy": {}, "control": {}}
	}
	seen := map[string]bool{}
	tags := map[bool]bool{}
	for i := range h.Arms {
		arm := &h.Arms[i]
		if _, ok := want[arm.ID]; !ok || seen[arm.ID] || !closureDigest(arm.SourceSHA256) ||
			!closureDigest(arm.BinarySHA256) || !validateClosureBuild(arm.Build) {
			return bad
		}
		seen[arm.ID] = true
		switch h.Mode {
		case "aa", "compare":
			if arm.Control != "none" {
				return bad
			}
		case "query-slow":
			if (arm.ID == "healthy") != (arm.Control == "none") || (arm.ID == "control") != (arm.Control == "query-slow") {
				return bad
			}
		case "write-block":
			if (arm.ID == "healthy") != (arm.Control == "none") || (arm.ID == "control") != (arm.Control == "write-block") {
				return bad
			}
		}
		tag := len(arm.Build.Tags) == 1
		if h.Mode == "query-slow" {
			if _, ok := tags[tag]; ok {
				return bad
			}
			tags[tag] = true
		}
	}
	if h.Mode == "aa" {
		if h.Arms[0].SourceSHA256 != h.Arms[1].SourceSHA256 || h.Arms[0].BinarySHA256 != h.Arms[1].BinarySHA256 ||
			!reflect.DeepEqual(h.Arms[0].Build, h.Arms[1].Build) {
			return bad
		}
	}
	if h.Mode == "compare" {
		if h.Arms[0].SourceSHA256 == h.Arms[1].SourceSHA256 {
			return bad
		}
	}
	if h.Mode == "query-slow" || h.Mode == "write-block" {
		for _, arm := range h.Arms {
			if arm.SourceSHA256 != h.Arms[0].SourceSHA256 {
				return bad
			}
		}
		withControl := h.Arms[0]
		if withControl.Control == "none" {
			withControl = h.Arms[1]
		}
		plain := h.Arms[0]
		if plain.Control != "none" {
			plain = h.Arms[1]
		}
		if withControl.SourceSHA256 != plain.SourceSHA256 {
			return bad
		}
		if h.Mode == "query-slow" && reflect.DeepEqual(withControl.Build, plain.Build) {
			return bad
		}
		if h.Mode == "write-block" && withControl.BinarySHA256 != plain.BinarySHA256 {
			return bad
		}
	}
	return nil
}

func validateClosureBuild(b benchprofile.Build) bool {
	if b.GoVersion != "go1.27.2" || b.GOOS != "linux" || b.GOARCH != "amd64" || b.Compiler != "gc" ||
		b.CGOEnabled || !b.Trimpath || b.Race || b.Coverage || b.GOMAXPROCS != 4 {
		return false
	}
	if len(b.Tags) > 1 || len(b.Tags) == 1 && b.Tags[0] != "benchqueryslow" {
		return false
	}
	if !closureDigest(b.ModulesHash) {
		return false
	}
	modules := b.Modules
	if modules == nil {
		modules = []benchprofile.Module{}
	}
	for i := range modules {
		m := modules[i]
		if m.Path == "" || len(m.Path) > 256 || strings.ContainsAny(m.Path, "\\\n\r ") || m.Version == "" || len(m.Version) > 128 {
			return false
		}
		if i > 0 && modules[i-1].Path >= m.Path {
			return false
		}
		if !strings.HasPrefix(m.Sum, "h1:") || len(m.Sum) != 47 {
			return false
		}
	}
	canonical, err := json.Marshal(modules)
	return err == nil && sha256Hex(canonical) == b.ModulesHash
}

func validateClosureExecution(h *closureHeader, e *closureExecution) error {
	bad := benchprofile.Invalid("execution_malformed")
	if e.Schema != closureWireSchema || e.Type != "execution" || e.HeaderSHA256 == "" ||
		e.Position < 1 || e.Position > 20 || e.Pair < 1 || e.Pair > 10 || (e.Slot != 1 && e.Slot != 2) ||
		e.Position != 2*(e.Pair-1)+e.Slot || e.FixtureLogicalSHA256 != h.FixtureLogicalSHA256 {
		return bad
	}
	arm, ok := closureArmByID(h, e.Arm)
	if !ok {
		return bad
	}
	if !closureInRange(e.StartNS, closureMaxTime) || !closureInRange(e.EndNS, closureMaxTime) || e.EndNS <= e.StartNS ||
		e.ElapsedNS != e.EndNS-e.StartNS || !closureInRange(e.WorkPeakBytes, closureMaxCounter) {
		return bad
	}
	if len(e.Workers) != 131 || len(e.Jobs) != int(h.Expected.JobsPerExecution) {
		return bad
	}
	workers := map[int64]bool{}
	calls := int64(0)
	for i := range e.Workers {
		w := &e.Workers[i]
		if err := validateClosureWorker(h, arm, e, w); err != nil {
			return err
		}
		if workers[w.ID] {
			return bad
		}
		workers[w.ID] = true
		for _, q := range w.Queries {
			calls += int64(len(q.Samples))
		}
	}
	if calls != 2730 || !validateClosureJobs(e.Jobs, h) {
		return bad
	}
	if err := validateClosureProcess(e.Parent, true); err != nil {
		return err
	}
	if !closureAllInRange([]int64{e.Container.CurrentStartBytes, e.Container.CurrentEndBytes,
		e.Container.PeakBytes, e.Container.OOMStart, e.Container.OOMEnd,
		e.Container.OOMKillStart, e.Container.OOMKillEnd}, closureMaxCounter) ||
		e.Container.OOMEnd < e.Container.OOMStart || e.Container.OOMKillEnd < e.Container.OOMKillStart {
		return bad
	}
	return nil
}

func closureArmByID(h *closureHeader, id string) (*closureArm, bool) {
	for i := range h.Arms {
		if h.Arms[i].ID == id {
			return &h.Arms[i], true
		}
	}
	return nil, false
}

func validateClosureWorker(h *closureHeader, arm *closureArm, e *closureExecution, w *closureWorker) error {
	bad := benchprofile.Invalid("worker_malformed")
	switch {
	case w.ID >= 1 && w.ID <= 130:
		if w.Kind != "cold" || len(w.Queries) != 1 {
			return bad
		}
	case w.ID == 131:
		if w.Kind != "warm" || len(w.Queries) != 26 {
			return bad
		}
	default:
		return bad
	}
	if w.BinarySHA256 != arm.BinarySHA256 || w.BuildSHA256 == "" ||
		w.LaunchNS < e.StartNS || w.ExitNS > e.EndNS || w.ExitNS <= w.LaunchNS ||
		w.LocalElapsedNS != w.ExitNS-w.LaunchNS {
		return bad
	}
	if err := validateClosureProcess(w.Resources, false); err != nil {
		return err
	}
	if err := validateClosureLoad(&w.Load); err != nil {
		return fmt.Errorf("worker %d %s: %w", w.ID, w.Kind, err)
	}
	if err := validateClosureStore(&w.Store, w.Resources); err != nil {
		return err
	}
	for i := range w.Queries {
		if err := validateClosureQuery(&w.Queries[i], w, i); err != nil {
			return err
		}
	}
	return nil
}

func validateClosureQuery(q *closureQuery, w *closureWorker, index int) error {
	bad := benchprofile.Invalid("query_malformed")
	if err := validateClosureCase(&q.Case); err != nil {
		return err
	}
	switch q.Cache {
	case "cold":
		if w.ID < 1 || w.ID > 130 || q.Warmups != 0 || len(q.Samples) != 1 ||
			q.Case.ID != (w.ID-1)%26 {
			return bad
		}
	case "warm":
		if w.ID != 131 || q.Warmups != 20 || len(q.Samples) != 100 {
			return bad
		}
		if int(q.Case.ID) != index {
			return bad
		}
	default:
		return bad
	}
	for i := range q.Samples {
		c := &q.Samples[i]
		if c.Ordinal != int64(i+1) || c.StartNS < 0 || c.EndNS <= c.StartNS ||
			c.EndNS > closureMaxTime/2 || c.ElapsedNS != c.EndNS-c.StartNS ||
			!closureDigest(c.ResultSHA256) || c.ResultCount < 0 || c.ResultCount > 50 {
			return bad
		}
	}
	return nil
}

var closureCases = buildClosureCases()

func buildClosureCases() []closureCase {
	cases := make([]closureCase, 0, 26)
	for _, libraryID := range []string{"all", "second"} {
		for _, kind := range []string{"all", "movie", "series"} {
			for _, sortBy := range []string{"id", "kind"} {
				for _, desc := range []bool{false, true} {
					cases = append(cases, closureCase{
						ID: int64(len(cases)), Limit: 50, Library: libraryID,
						Kind: kind, Sort: sortBy, Desc: desc, Search: "none",
					})
				}
			}
		}
	}
	cases = append(cases,
		closureCase{ID: 24, Limit: 50, Library: "all", Kind: "all", Sort: "id", Desc: false, Search: "unique-alias"},
		closureCase{ID: 25, Limit: 50, Library: "all", Kind: "all", Sort: "id", Desc: false, Search: "common-title"},
	)
	return cases
}

func validateClosureCase(c *closureCase) error {
	bad := benchprofile.Invalid("case_malformed")
	if c.ID < 0 || c.ID > 25 || c.Limit != 50 || len(closureCases) != 26 || *c != closureCases[c.ID] {
		return bad
	}
	return nil
}

func validateClosureJobs(jobs []closureJob, h *closureHeader) bool {
	if len(jobs) != int(h.Expected.JobsPerExecution) {
		return false
	}
	ids := map[int64]bool{}
	for i := range jobs {
		j := &jobs[i]
		if j.Ordinal != int64(i+1) || j.Worker != 131 || j.JobID < 1 || ids[j.JobID] ||
			j.AcceptStartNS < 0 || j.AcceptEndNS < j.AcceptStartNS || j.RunningNS < j.AcceptEndNS ||
			j.SucceededNS < j.RunningNS || j.StartNS != j.RunningNS-j.AcceptStartNS ||
			j.PostAcceptNS != j.RunningNS-j.AcceptEndNS || j.ControlHoldNS < 0 ||
			j.ControlHoldNS > 1_000_000_000 || j.WriterWaitNS < 0 || j.BulkCommits < 0 {
			return false
		}
		if j.StartNS != j.AcceptEndNS-j.AcceptStartNS+j.PostAcceptNS {
			return false
		}
		ids[j.JobID] = true
	}
	return true
}

func validateClosureLoad(l *closureLoad) error {
	bad := benchprofile.Invalid("load_malformed")
	if l.Slots != 2 || len(l.AcquiredNS) != 2 || len(l.ReleasedNS) != 2 ||
		len(l.Operations) != 2 || len(l.Commits) != 2 {
		return bad
	}
	for i := 0; i < 2; i++ {
		if l.AcquiredNS[i] < 0 || l.ReleasedNS[i] < l.AcquiredNS[i] ||
			l.Operations[i] < 0 || l.Commits[i] < 0 {
			return bad
		}
	}
	if l.Operations[0] < 1 || l.Commits[0] < 1 {
		return benchprofile.Invalid("load_witness")
	}
	for _, pair := range l.IntervalOperations {
		if len(pair) != 2 || pair[0] < 0 || pair[1] < pair[0] {
			return bad
		}
	}
	return nil
}

func validateClosureStore(s *closureStore, p closureProcess) error {
	bad := benchprofile.Invalid("store_malformed")
	if err := validateClosureSettings(&s.Settings); err != nil {
		return err
	}
	if s.ConnectsWriter < 1 || s.ConnectsReader < 1 || s.CommitsEnd < s.CommitsStart ||
		s.WrittenBytes != p.WriteBytesEnd-p.WriteBytesStart || s.WrittenBytes < 0 ||
		s.LogicalBytes < 0 {
		return bad
	}
	for i := range s.Probes {
		if s.Probes[i].Ordinal != int64(i+1) || s.Probes[i].WaitNS < 0 || s.Probes[i].CommitNS < 0 {
			return bad
		}
	}
	if s.WAL.DBBytes <= 0 || s.WAL.PageSize <= 0 || s.WAL.FileBytes < 0 ||
		(s.WAL.CheckpointBusy != 0 && s.WAL.CheckpointBusy != 1) ||
		s.WAL.LogFrames < 0 || s.WAL.Checkpointed < 0 || s.WAL.Checkpointed > s.WAL.LogFrames {
		return bad
	}
	return nil
}

func validateClosureSettings(s *closureSettings) error {
	bad := benchprofile.Invalid("settings_malformed")
	if s.ReaderCount < 1 || s.WriterMaxOpen < 1 || s.ReaderMaxOpen < 1 {
		return bad
	}
	for _, p := range []closurePolicy{s.Writer, s.Reader} {
		if p.ForeignKeys != 1 || p.JournalMode != "wal" || p.Synchronous != 2 ||
			p.QueryOnly < 0 || p.QueryOnly > 1 || p.CacheSize == 0 {
			return bad
		}
	}
	return nil
}

func validateClosureProcess(p closureProcess, parent bool) error {
	bad := benchprofile.Invalid("process_malformed")
	if !closureAllInRange([]int64{p.RSSStartBytes, p.RSSEndBytes, p.HWMBytes, p.HeapStartBytes,
		p.HeapEndBytes, p.GoSysStartBytes, p.GoSysEndBytes, p.MallocsStart, p.MallocsEnd,
		p.AllocBytesStart, p.AllocBytesEnd, p.ReadBytesStart, p.ReadBytesEnd,
		p.WriteBytesStart, p.WriteBytesEnd, p.Operations, p.LocalStartNS, p.LocalEndNS}, closureMaxCounter) {
		return bad
	}
	if p.HWMBytes < p.RSSStartBytes && !parent {
		return bad
	}
	if p.ReadBytesEnd < p.ReadBytesStart || p.WriteBytesEnd < p.WriteBytesStart ||
		p.MallocsEnd < p.MallocsStart || p.AllocBytesEnd < p.AllocBytesStart ||
		p.LocalEndNS < p.LocalStartNS || p.RSSEndBytes == 0 || p.HWMBytes == 0 {
		return bad
	}
	return nil
}

// validateClosureSeries requires the whole frozen ordering and the purpose's
// execution count.
func validateClosureSeries(set *closureRecordSet) error {
	h := &set.Header
	if h.Purpose == "rehearsal" {
		if len(set.Executions) != 1 {
			return benchprofile.Invalid("execution_count")
		}
	} else if len(set.Executions) != int(h.Expected.Executions) {
		return benchprofile.Invalid("execution_count")
	}
	for i := range set.Executions {
		e := &set.Executions[i]
		if e.Position != int64(i+1) {
			return benchprofile.Invalid("execution_order")
		}
		first, second := h.Arms[0], h.Arms[1]
		if h.Mode == "aa" || h.Mode == "compare" || h.Mode == "query-slow" || h.Mode == "write-block" {
			switch {
			case e.Pair%2 == 1 && e.Slot == 1, e.Pair%2 == 0 && e.Slot == 2:
				if e.Arm != first.ID {
					return benchprofile.Invalid("execution_order")
				}
			case e.Pair%2 == 1 && e.Slot == 2, e.Pair%2 == 0 && e.Slot == 1:
				if e.Arm != second.ID {
					return benchprofile.Invalid("execution_order")
				}
			}
		}
	}
	if h.Purpose == "rehearsal" {
		return nil
	}
	return nil
}

// ---- judging --------------------------------------------------------------

type closureVerdict struct {
	Status  int
	Marker  string
	Reasons []string
}

// closureLoadWitness requires every worker's store slot to prove at least one
// committed write: a zero window measured no load.
func closureLoadWitness(set *closureRecordSet) error {
	for i := range set.Executions {
		for j := range set.Executions[i].Workers {
			l := &set.Executions[i].Workers[j].Load
			if len(l.Operations) != 2 || len(l.Commits) != 2 || l.Operations[0] < 1 || l.Commits[0] < 1 {
				return benchprofile.Invalid("load_witness")
			}
		}
	}
	return nil
}

// closureJudge decides one decoded series against the frozen budgets.
func closureJudge(set *closureRecordSet) closureVerdict {
	if err := closureLoadWitness(set); err != nil {
		return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{closureReason(err)}}
	}
	h := &set.Header
	if h.Mode == "aa" {
		return closureJudgeAA(set)
	}
	return closureJudgeArms(set)
}

func closureJudgeAA(set *closureRecordSet) closureVerdict {
	v := closureVerdict{Status: 0, Marker: "CLOSURE-BENCH-PASS"}
	invalid := func(reason string) {
		v.Status, v.Marker = 2, "CLOSURE-BENCH-INVALID"
		v.Reasons = append(v.Reasons, reason)
	}
	fail := func(reason string) {
		if v.Status != 2 {
			v.Status, v.Marker = 1, "CLOSURE-BENCH-FAIL"
			v.Reasons = append(v.Reasons, reason)
		}
	}
	for _, key := range closureBudgetKeys() {
		a, okA := closureArmMedian(set, "a1", key)
		b, okB := closureArmMedian(set, "a2", key)
		if !okA || !okB || a == 0 || b == 0 {
			invalid("median_malformed")
			continue
		}
		if noiseExceeds(a, b) {
			invalid("aa_noise")
		}
		if key.jobs {
			if medianOver(a, closureBudgetStart) || medianOver(b, closureBudgetStart) {
				fail("budget:" + key.String())
			}
			continue
		}
		limit := closureBudgetFTS
		if key.kind == "list" {
			limit = closureBudgetList
		}
		if medianOver(a, limit) || medianOver(b, limit) {
			fail("budget:" + key.String())
		}
	}
	return v
}

func closureJudgeArms(set *closureRecordSet) closureVerdict {
	h := &set.Header
	v := closureVerdict{Status: 0, Marker: "CLOSURE-BENCH-PASS"}
	first, second := h.Arms[0].ID, h.Arms[1].ID
	// The series modes pair a measured arm with the control; the relative arm
	// is base/head in compare mode, and absent in a control mode.
	for _, key := range closureBudgetKeys() {
		a, okA := closureArmMedian(set, first, key)
		b, okB := closureArmMedian(set, second, key)
		if !okA || !okB || a == 0 || b == 0 {
			v.Status, v.Marker = 2, "CLOSURE-BENCH-INVALID"
			v.Reasons = append(v.Reasons, "median_malformed")
			continue
		}
		if h.Mode == "compare" && ratioExceeds(b, a, 110) {
			if v.Status == 0 {
				v.Status, v.Marker = 1, "CLOSURE-BENCH-FAIL"
			}
			v.Reasons = append(v.Reasons, "relative:"+key.String())
		}
	}
	return v
}

func closureJudgeControl(set *closureRecordSet, kind string) closureVerdict {
	v := closureVerdict{Status: 0, Marker: "CLOSURE-CONTROL-PASS kind=" + kind}
	if err := closureLoadWitness(set); err != nil {
		return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{closureReason(err)}}
	}
	if set.Header.Mode != kind {
		return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{"control_mode"}}
	}
	healthyID, controlID := "healthy", "control"
	healthyOK := set.Header.Arms[0]
	controlOK := set.Header.Arms[1]
	if set.Header.Arms[0].ID != healthyID {
		healthyOK, controlOK = set.Header.Arms[1], set.Header.Arms[0]
	}
	if healthyOK.Control != "none" || controlOK.Control != kind {
		return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{"control_arm"}}
	}
	if kind == "query-slow" && closureBuildDigest(healthyOK.Build) == closureBuildDigest(controlOK.Build) {
		return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{"control_binary"}}
	}
	if kind == "write-block" {
		if err := controlWriteWitnesses(set); err != nil {
			return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{err.Error()}}
		}
	}
	failures := 0
	for _, key := range closureBudgetKeys() {
		if kind == "write-block" && !key.jobs || kind == "query-slow" && key.jobs {
			continue
		}
		healthy, okH := closureArmMedian(set, healthyID, key)
		control, okC := closureArmMedian(set, controlID, key)
		if !okH || !okC || healthy == 0 || control == 0 {
			return closureVerdict{Status: 2, Marker: "CLOSURE-BENCH-INVALID", Reasons: []string{"median_malformed"}}
		}
		limit := closureBudgetFTS
		if key.jobs {
			limit = closureBudgetStart
		} else if key.kind == "list" {
			limit = closureBudgetList
		}
		if !medianOver(control, limit) || !ratioExceeds(control, healthy, 110) {
			failures++
		}
	}
	if failures != 0 {
		return closureVerdict{Status: 1, Marker: "CLOSURE-BENCH-FAIL", Reasons: []string{"control_predicate"}}
	}
	return v
}

// controlWriteWitnesses requires the controlled arm's actual hold, writer wait
// and bulk commits, and the healthy sibling's absence of them.
func controlWriteWitnesses(set *closureRecordSet) error {
	for i := range set.Executions {
		e := &set.Executions[i]
		control := e.Arm == "control"
		for j := range e.Jobs {
			j := &e.Jobs[j]
			if control {
				if j.ControlHoldNS < closureControlHold || j.ControlHoldNS > 1_000_000_000 ||
					j.WriterWaitNS < closureControlHold || j.BulkCommits < 1 {
					return benchprofile.Invalid("control_witness")
				}
			} else if j.ControlHoldNS != 0 || j.WriterWaitNS == 0 {
				return benchprofile.Invalid("healthy_witness")
			}
		}
	}
	return nil
}

type closureBudgetKey struct {
	caseID int64
	cache  string
	jobs   bool
	kind   string
}

func (k closureBudgetKey) String() string {
	if k.jobs {
		return "jobs/start"
	}
	return fmt.Sprintf("case=%d/cache=%s", k.caseID, k.cache)
}

func closureBudgetKeys() []closureBudgetKey {
	keys := make([]closureBudgetKey, 0, 53)
	for id := int64(0); id < 26; id++ {
		for _, cache := range []string{"cold", "warm"} {
			kind := "list"
			if id >= 24 {
				kind = "fts"
			}
			keys = append(keys, closureBudgetKey{caseID: id, cache: cache, kind: kind})
		}
	}
	keys = append(keys, closureBudgetKey{jobs: true})
	return keys
}

// closureArmMedian is the median of the ten per-execution p95 values of one
// arm and one budget key.
func closureArmMedian(set *closureRecordSet, arm string, key closureBudgetKey) (int64, bool) {
	var p95s []int64
	for i := range set.Executions {
		e := &set.Executions[i]
		if e.Arm != arm {
			continue
		}
		var values []int64
		if key.jobs {
			for _, job := range e.Jobs {
				values = append(values, job.StartNS)
			}
		} else {
			for _, w := range e.Workers {
				for _, q := range w.Queries {
					if q.Case.ID != key.caseID || q.Cache != key.cache {
						continue
					}
					for _, c := range q.Samples {
						values = append(values, c.ElapsedNS)
					}
				}
			}
		}
		if len(values) == 0 {
			return 0, false
		}
		sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
		p95 := nearestRank(values, 95)
		if p95 > closureMaxTime/2 {
			return 0, false
		}
		p95s = append(p95s, p95)
	}
	if len(p95s) != int(set.Header.Expected.Executions/2) {
		return 0, false
	}
	sort.Slice(p95s, func(i, j int) bool { return p95s[i] < p95s[j] })
	return medianEven(p95s), true
}

// nearestRank is ceil(p*N/100)-1 on a sorted copy.
func nearestRank(sorted []int64, p int) int64 {
	rank := (p*len(sorted)+99)/100 - 1
	if rank < 0 {
		rank = 0
	}
	return sorted[rank]
}

// medianEven is the exact rational mean of the two middle values: the sum of
// the middle two over two. Callers compare with that denominator explicit.
func medianEven(sorted []int64) int64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return sorted[n/2-1] + sorted[n/2]
}

// medianOver reports whether a doubled median exceeds limit.
func medianOver(doubled, limit int64) bool {
	return doubled > 2*limit
}

// ratioExceeds reports valueA*100 > valueB*percent with checked integers.
func ratioExceeds(valueA, valueB int64, percent int64) bool {
	a := new(big.Int).Mul(big.NewInt(valueA), big.NewInt(100))
	b := new(big.Int).Mul(big.NewInt(valueB), big.NewInt(percent))
	return a.Cmp(b) > 0
}

// noiseExceeds is the A/A rule abs(a-b)*100 >= min(a,b)*10 over doubled medians.
func noiseExceeds(a, b int64) bool {
	diff := new(big.Int).Sub(big.NewInt(a), big.NewInt(b))
	diff.Abs(diff).Mul(diff, big.NewInt(100))
	smaller := a
	if b < smaller {
		smaller = b
	}
	return diff.Cmp(new(big.Int).Mul(big.NewInt(smaller), big.NewInt(10))) >= 0
}

// closureBenchstatRows renders exactly ten ns/op rows per arm and key from the
// per-execution p95s.
func closureBenchstatRows(set *closureRecordSet, key closureBudgetKey) (string, error) {
	var buf strings.Builder
	for _, arm := range set.Header.Arms {
		for i := range set.Executions {
			e := &set.Executions[i]
			if e.Arm != arm.ID {
				continue
			}
			var values []int64
			if key.jobs {
				for _, job := range e.Jobs {
					values = append(values, job.StartNS)
				}
			} else {
				for _, w := range e.Workers {
					for _, q := range w.Queries {
						if q.Case.ID == key.caseID && q.Cache == key.cache {
							for _, c := range q.Samples {
								values = append(values, c.ElapsedNS)
							}
						}
					}
				}
			}
			if len(values) == 0 {
				return "", benchprofile.Invalid("benchstat_rows")
			}
			sort.Slice(values, func(i, j int) bool { return values[i] < values[j] })
			buf.WriteString(strconv.FormatInt(nearestRank(values, 95), 10))
			buf.WriteString(" ns/op\n")
		}
	}
	if strings.Count(buf.String(), " ns/op\n") != 20 {
		return "", benchprofile.Invalid("benchstat_rows")
	}
	return buf.String(), nil
}

// closureValidateBenchstat renders every budget key's exact ten rows per arm
// before the relative verdict consumes them. A missing or extra row is invalid
// even when an external tool would exit zero.
func closureValidateBenchstat(set *closureRecordSet) error {
	for _, key := range closureBudgetKeys() {
		if _, err := closureBenchstatRows(set, key); err != nil {
			return err
		}
	}
	return nil
}

func closureDigestBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ---- judge command --------------------------------------------------------

// closureJudgeInput is one loaded run: its raw samples, decoded set and the
// three host records the canonical decoder validated.
type closureJudgeInput struct {
	run     string
	set     *closureRecordSet
	records [3]benchprofile.Record
	samples string
	before  string
	during  string
	after   string
}

// closureImageFor resolves the immutable image the judge reads. Tests and the
// development image name their own root and manifest through the environment;
// production defaults to the image's /src and its manifest. The immutable image
// is root-owned because its build wrote the captured records, and the judge is
// a uid 1000 child: owner equality is against the image's uid 0, not the
// process. An explicit staging root is caller-owned and keeps the caller's uid.
func closureImageFor(root string) (*benchprofile.Image, error) {
	imageRoot := os.Getenv("BOXSET_CLOSURE_IMAGE_ROOT")
	staged := imageRoot != ""
	if imageRoot == "" {
		if root != "" && root != "." {
			staged = true
			abs, err := filepath.Abs(root)
			if err != nil {
				return nil, benchprofile.Invalid("image_root")
			}
			imageRoot = abs
		} else {
			imageRoot = "/src"
		}
	}
	manifestPath := os.Getenv("BOXSET_CLOSURE_MANIFEST")
	if manifestPath == "" {
		local := filepath.Join(imageRoot, "inputs.sha256")
		if _, err := os.Stat(local); err == nil {
			manifestPath = local
		} else {
			manifestPath = inputsManifest
		}
	}
	manifest, err := readBounded(manifestPath, maxInputsBytes)
	if err != nil {
		return nil, benchprofile.Invalid("image_manifest")
	}
	uid := uint32(0)
	if staged {
		uid = uint32(os.Getuid())
	}
	if raw := os.Getenv("BOXSET_CLOSURE_IMAGE_UID"); raw != "" {
		n, err := strconv.ParseUint(raw, 10, 32)
		if err != nil {
			return nil, benchprofile.Invalid("image_uid")
		}
		uid = uint32(n)
	}
	return benchprofile.NewImage(imageRoot, uid, manifest), nil
}

// loadClosureJudgeRun reads one run only through the immutable image.
func loadClosureJudgeRun(im *benchprofile.Image, runDir string) (*closureJudgeInput, error) {
	run, err := im.Locate(runDir)
	if err != nil {
		return nil, err
	}
	if err := im.CheckParents(run); err != nil {
		return nil, err
	}
	base := im.RunPath(run)
	paths := [3]string{
		filepath.Join(base, "before.json"),
		filepath.Join(base, "during.json"),
		filepath.Join(base, "after.json"),
	}
	var datas [3][]byte
	for i := range paths {
		data, err := im.ReadImported(paths[i], benchprofile.MaxFactBytes, "record")
		if err != nil {
			return nil, err
		}
		datas[i] = data
	}
	records, err := benchprofile.DecodeRecordSet(datas)
	if err != nil {
		return nil, err
	}
	if err := benchprofile.CheckDataEligibility(run, records); err != nil {
		return nil, err
	}
	samples, err := im.ReadImported(filepath.Join(base, "samples", "samples.jsonl"), closureTotalMax, "samples")
	if err != nil {
		return nil, err
	}
	set, err := decodeClosureRecordSet(samples)
	if err != nil {
		return nil, err
	}
	if set.Header.Run != run || set.Header.Image != records[0].Image ||
		set.Header.Inputs != records[0].Inputs {
		return nil, benchprofile.Invalid("identity_mismatch")
	}
	return &closureJudgeInput{run: run, set: set, records: records, samples: closureDigestBytes(samples),
		before: closureDigestBytes(datas[0]), during: closureDigestBytes(datas[1]), after: closureDigestBytes(datas[2])}, nil
}

// closureBaselinePath is the one authoritative leaf.
func closureBaselinePath(im *benchprofile.Image) string {
	if p := os.Getenv("BOXSET_CLOSURE_BASELINE"); p != "" {
		return p
	}
	return filepath.Join(im.Root, "docs", "spikes", "data", "closure-baselines", "foundation.json")
}

func loadClosureBaseline(im *benchprofile.Image) (benchprofile.BaselineManifest, error) {
	data, err := im.ReadImported(closureBaselinePath(im), 65536, "baseline")
	if err != nil {
		return benchprofile.BaselineManifest{}, benchprofile.Invalid("baseline_unavailable")
	}
	return benchprofile.DecodeBaselineManifest(data)
}

// closureNeed is one judge CLI invocation.
type closureNeed struct {
	root      string
	run       string
	queryRun  string
	blockRun  string
	compare   string
	expect    string
	establish bool
	inputs    string
}

// judgeClosure is the direct-built judge entry: 0 PASS, 1 FAIL, 2 INVALID.
func judgeClosure(n closureNeed, stdout, stderr io.Writer) int {
	if n.establish {
		return closureEstablish(n, stdout, stderr)
	}
	im, err := closureImageFor(n.root)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	healthy, err := loadClosureJudgeRun(im, n.run)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if n.expect != "" {
		verdict := closureJudgeControl(healthy.set, n.expect)
		for _, r := range verdict.Reasons {
			say(stdout, "CLOSURE-CONTROL-REASON %s\n", r)
		}
		say(stdout, "%s\n", verdict.Marker)
		return verdict.Status
	}
	if healthy.set.Header.Mode != "aa" || healthy.set.Header.Purpose != "acquisition" {
		say(stdout, "CLOSURE-BENCH-INVALID reason=candidate_mode\n")
		return 2
	}
	baseline, err := loadClosureBaseline(im)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if n.queryRun == "" || n.blockRun == "" {
		say(stdout, "CLOSURE-BENCH-INVALID reason=control_missing\n")
		return 2
	}
	query, err := loadClosureJudgeRun(im, n.queryRun)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	block, err := loadClosureJudgeRun(im, n.blockRun)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if qv := closureJudgeControl(query.set, "query-slow"); qv.Status != 0 {
		say(stdout, "CLOSURE-BENCH-INVALID reason=query_control\n")
		return 2
	}
	if bv := closureJudgeControl(block.set, "write-block"); bv.Status != 0 {
		say(stdout, "CLOSURE-BENCH-INVALID reason=block_control\n")
		return 2
	}
	if err := closureIdentityJoin(healthy.set, query.set); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=query_join\n")
		return 2
	}
	if err := closureIdentityJoin(healthy.set, block.set); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=block_join\n")
		return 2
	}
	first := healthy.run == baseline.Healthy.Run && healthy.set.Header.Mode == "aa" &&
		healthy.samples == baseline.Healthy.SamplesSHA256 &&
		healthy.set.Header.HarnessSHA256 == baseline.HarnessSHA256 &&
		healthy.set.Header.ProtocolSHA256 == baseline.ProtocolSHA256
	if first {
		if query.run != baseline.Query.Run || query.samples != baseline.Query.SamplesSHA256 ||
			block.run != baseline.Block.Run || block.samples != baseline.Block.SamplesSHA256 {
			say(stdout, "CLOSURE-BENCH-INVALID reason=control_link\n")
			return 2
		}
		if n.compare != "" && n.compare != "none" {
			say(stdout, "CLOSURE-BENCH-INVALID reason=compare_unexpected\n")
			return 2
		}
		verdict := closureJudge(healthy.set)
		if verdict.Status != 0 {
			for _, r := range verdict.Reasons {
				say(stdout, "CLOSURE-BENCH-REASON %s\n", r)
			}
			say(stdout, "%s\n", verdict.Marker)
			return verdict.Status
		}
		say(stdout, "relative_not_applicable\n")
		say(stdout, "%s\n", verdict.Marker)
		return 0
	}
	if n.compare == "" || n.compare == "none" {
		say(stdout, "CLOSURE-BENCH-INVALID reason=comparison_missing\n")
		return 2
	}
	compare, err := loadClosureJudgeRun(im, n.compare)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if err := closureCompatible(compare.set, healthy.set, baseline); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if err := closureValidateBenchstat(compare.set); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=benchstat_input\n")
		return 2
	}
	verdict := closureJudge(compare.set)
	if verdict.Status != 0 {
		for _, r := range verdict.Reasons {
			say(stdout, "CLOSURE-BENCH-REASON %s\n", r)
		}
		say(stdout, "%s\n", verdict.Marker)
		return verdict.Status
	}
	verdict = closureJudge(healthy.set)
	if verdict.Status != 0 {
		say(stdout, "%s\n", verdict.Marker)
		return verdict.Status
	}
	say(stdout, "relative=comparison_required\n")
	say(stdout, "%s\n", verdict.Marker)
	return 0
}

// closureIdentityJoin requires two series to describe one fixture, image,
// toolchain, harness and head source.
func closureIdentityJoin(a, b *closureRecordSet) error {
	x, y := &a.Header, &b.Header
	for _, pair := range []struct {
		name string
		a, b string
	}{
		{"image", x.Image, y.Image},
		{"inputs", x.Inputs, y.Inputs},
		{"source_inputs", x.SourceInputs, y.SourceInputs},
		{"harness", x.HarnessSHA256, y.HarnessSHA256},
		{"protocol", x.ProtocolSHA256, y.ProtocolSHA256},
		{"fixture_recipe", x.FixtureRecipeSHA256, y.FixtureRecipeSHA256},
		{"fixture_logical", x.FixtureLogicalSHA256, y.FixtureLogicalSHA256},
		{"schema", x.SchemaSHA256, y.SchemaSHA256},
		{"toolchain", x.ToolchainSHA256, y.ToolchainSHA256},
		{"benchstat", x.BenchstatSHA256, y.BenchstatSHA256},
		{"profile", x.ProfileSHA256, y.ProfileSHA256},
	} {
		if pair.a != pair.b {
			return benchprofile.Invalid("join_" + pair.name)
		}
	}
	source := func(s *closureRecordSet) string { return s.Header.Arms[0].SourceSHA256 }
	if source(a) != source(b) {
		return benchprofile.Invalid("join_source")
	}
	return nil
}

// closureCompatible requires a later candidate's interleaved comparison to
// name the established source and one compatible evidence contract.
func closureCompatible(compare, candidate *closureRecordSet, baseline benchprofile.BaselineManifest) error {
	if compare.Header.Mode != "compare" || compare.Header.Purpose != "acquisition" || len(compare.Executions) != 20 {
		return benchprofile.Invalid("comparison_shape")
	}
	base, head := compare.Header.Arms[0], compare.Header.Arms[1]
	if base.ID != "base" || head.ID != "head" {
		return benchprofile.Invalid("comparison_arms")
	}
	if base.SourceSHA256 != baseline.BaselineSource.SourceSHA256 ||
		head.SourceSHA256 != candidate.Header.Arms[0].SourceSHA256 {
		return benchprofile.Invalid("comparison_source")
	}
	for _, field := range []struct {
		name    string
		a, b, c string
	}{
		{"harness", compare.Header.HarnessSHA256, candidate.Header.HarnessSHA256, baseline.HarnessSHA256},
		{"protocol", compare.Header.ProtocolSHA256, candidate.Header.ProtocolSHA256, baseline.ProtocolSHA256},
		{"fixture", compare.Header.FixtureLogicalSHA256, candidate.Header.FixtureLogicalSHA256, baseline.FixtureLogicalSHA256},
		{"schema", compare.Header.SchemaSHA256, candidate.Header.SchemaSHA256, baseline.SchemaSHA256},
		{"toolchain", compare.Header.ToolchainSHA256, candidate.Header.ToolchainSHA256, baseline.ToolchainSHA256},
		{"benchstat", compare.Header.BenchstatSHA256, candidate.Header.BenchstatSHA256, baseline.BenchstatSHA256},
		{"profile", compare.Header.ProfileSHA256, candidate.Header.ProfileSHA256, baseline.ProfileSHA256},
	} {
		if field.a != field.b || field.a != field.c {
			return benchprofile.Invalid("comparison_" + field.name)
		}
	}
	_ = candidate
	return nil
}

func closureReason(err error) string {
	if reason, ok := benchprofile.InvalidReason(err); ok {
		return reason
	}
	return "invalid"
}

// closureEstablish is the judge's establishment validation: it validates the
// three run references and prints one bounded candidate manifest, never a
// budget verdict.
func closureEstablish(n closureNeed, stdout, stderr io.Writer) int {
	im, err := closureImageFor(n.root)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if n.inputs == "" || n.run == "" || n.queryRun == "" || n.blockRun == "" {
		say(stdout, "CLOSURE-BENCH-INVALID reason=establish_argv\n")
		return 2
	}
	inputsData, err := im.ReadImported(filepath.Join(im.Root, "docs", "spikes", "data", filepath.Base(n.inputs), "inputs.json"), 1<<20, "inputs")
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=inputs_unavailable\n")
		return 2
	}
	inputs, err := benchprofile.DecodeClosureInputs(inputsData)
	if err != nil || inputs.BaselineDisposition != "first_candidate" {
		say(stdout, "CLOSURE-BENCH-INVALID reason=inputs_disposition\n")
		return 2
	}
	if pinned := os.Getenv("BOXSET_CLOSURE_IMAGE"); pinned != "" && inputs.CaptureImage != pinned {
		say(stdout, "CLOSURE-BENCH-INVALID reason=image_binding\n")
		return 2
	}
	healthy, err := loadClosureJudgeRun(im, n.run)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	query, err := loadClosureJudgeRun(im, n.queryRun)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	block, err := loadClosureJudgeRun(im, n.blockRun)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=%s\n", closureReason(err))
		return 2
	}
	if closureJudgeControl(query.set, "query-slow").Status != 0 || closureJudgeControl(block.set, "write-block").Status != 0 {
		say(stdout, "CLOSURE-BENCH-INVALID reason=control_invalid\n")
		return 2
	}
	if healthy.set.Header.Mode != "aa" || healthy.set.Header.Purpose != "acquisition" {
		say(stdout, "CLOSURE-BENCH-INVALID reason=healthy_mode\n")
		return 2
	}
	if err := closureIdentityJoin(healthy.set, query.set); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=query_join\n")
		return 2
	}
	if err := closureIdentityJoin(healthy.set, block.set); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=block_join\n")
		return 2
	}
	if closureJudge(healthy.set).Status != 0 {
		say(stdout, "CLOSURE-BENCH-INVALID reason=healthy_failed\n")
		return 2
	}
	if inputs.Head.SourceSHA256 != healthy.set.Header.Arms[0].SourceSHA256 {
		say(stdout, "CLOSURE-BENCH-INVALID reason=source_mismatch\n")
		return 2
	}
	compat := sha256Hex([]byte(strings.Join([]string{
		healthy.set.Header.HarnessSHA256, healthy.set.Header.ProtocolSHA256,
		healthy.set.Header.FixtureRecipeSHA256, healthy.set.Header.FixtureLogicalSHA256,
		healthy.set.Header.SchemaSHA256, healthy.set.Header.ToolchainSHA256,
		healthy.set.Header.BenchstatSHA256, healthy.set.Header.ProfileSHA256,
	}, "\n")))
	manifest := benchprofile.BaselineManifest{
		Schema: 1, Kind: "closure-baseline", CompatibilitySHA256: compat,
		Inputs:  benchprofile.ArtifactRef{Run: inputs.Run, Leaf: "inputs.json", SHA256: sha256Hex(inputsData)},
		Healthy: closureRunRef(healthy, "aa", "PASS"),
		Query:   closureRunRef(query, "query-slow", "EXPECTED_CONTROL_FAIL"),
		Block:   closureRunRef(block, "write-block", "EXPECTED_CONTROL_FAIL"),
		BaselineSource: benchprofile.SourceRef{
			SourceSHA256: inputs.Head.SourceSHA256, ArchiveSHA256: inputs.Head.ArchiveSHA256,
			InputRun: inputs.Run, SourceLeaf: "head.src.tar",
		},
		HarnessSHA256: healthy.set.Header.HarnessSHA256, ProtocolSHA256: healthy.set.Header.ProtocolSHA256,
		FixtureRecipeSHA256:  healthy.set.Header.FixtureRecipeSHA256,
		FixtureLogicalSHA256: healthy.set.Header.FixtureLogicalSHA256,
		SchemaSHA256:         healthy.set.Header.SchemaSHA256, ToolchainSHA256: healthy.set.Header.ToolchainSHA256,
		BenchstatSHA256: healthy.set.Header.BenchstatSHA256, ProfileSHA256: healthy.set.Header.ProfileSHA256,
	}
	data, err := json.Marshal(&manifest)
	if err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=manifest_encode\n")
		return 2
	}
	if _, err := benchprofile.DecodeBaselineManifest(data); err != nil {
		say(stdout, "CLOSURE-BENCH-INVALID reason=manifest_verify\n")
		return 2
	}
	say(stdout, "CLOSURE-BASELINE-CANDIDATE sha256=%s\n", sha256Hex(append(append([]byte{}, data...), '\n')))
	if _, err := stdout.Write(append(data, '\n')); err != nil {
		return 2
	}
	return 0
}

func closureRunRef(in *closureJudgeInput, mode, verdict string) benchprofile.RunRef {
	head := in.set.Header.Arms[0]
	control := in.set.Header.Arms[0]
	if len(in.set.Header.Arms) > 1 {
		control = in.set.Header.Arms[1]
	}
	return benchprofile.RunRef{
		Run: in.run, Mode: mode, SamplesSHA256: in.samples,
		BeforeSHA256: in.before, DuringSHA256: in.during, AfterSHA256: in.after,
		InputsSHA256: in.set.Header.SourceInputs, HeadSourceSHA256: head.SourceSHA256,
		HealthyBinarySHA256: head.BinarySHA256, ControlBinarySHA256: control.BinarySHA256,
		Verdict: verdict,
	}
}
