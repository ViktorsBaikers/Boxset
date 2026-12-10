// Package benchprofile holds the evidence one benchmark run records: the V1 and V2
// record schemas and their strict decoders, the reference-profile eligibility
// predicates and the image and plain-file readers the judges share. A second copy of
// a schema, of a predicate or of the image reader would be a second answer to what an
// eligible run is.
package benchprofile

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Host evidence of one benchmark run: three small files written by the host
// runner (scripts/dev-run.sh --bench) beside the run's samples directory and
// never visible or writable to the benchmarked child. This package owns their
// schema; the runner's writer and the final judge both follow it. Every field is
// a fixed number, enum or boolean: no task listing, command line, environment,
// path, CPU list or host name is ever recorded, so a record cannot leak any.
const (
	FactSchema    = 1
	RecordSchema  = 2
	MaxFactBytes  = 64 << 10
	maxFactsTotal = 3 * MaxFactBytes

	requiredCPUs       = 4
	RequiredMemory     = 4 << 30
	minDuringSamples   = 2
	maxFactNumber      = 1 << 50
	ConfigFSExt4       = "ext4"
	ConfigFSXFS        = "xfs"
	ConfigFSOther      = "other"
	StageBefore        = "before"
	StageDuring        = "during"
	StageAfter         = "after"
	runNameTimeLayout  = "20060102T150405Z"
	runNamePrefix      = "bench-"
	DateLayout         = "20060102"
	imageIDPrefix      = "sha256:"
	HexSHA256Len       = 64
	MinMemoryAvailKiB  = RequiredMemory >> 10
	FactFileNameSuffix = ".json"
	imageSrc           = "/src"
)

// Envelope is the identity both record versions carry: the schema version, the
// stage, and the run directory name and the image and input manifest hash of the
// runner invocation that measured. V1 writes the five fields among its host
// evidence; V2 gives them their own five keys above the host and data blocks.
type Envelope struct {
	Schema int64  `json:"schema"`
	Stage  string `json:"stage"`
	Run    string `json:"run"`
	Image  string `json:"image"`
	Inputs string `json:"inputs"`
}

// Host is one stage's host observation aggregate. before and after are one
// observation each, during is every observation of the child's lifetime.
type Host struct {
	// Window of the stage in UNIX seconds and the number of observations in it.
	StartUnix    int64 `json:"start_unix"`
	EndUnix      int64 `json:"end_unix"`
	Observations int64 `json:"observations"`
	// Topology of the reserved set: CPUs counts its logical CPUs, Cores its
	// distinct physical cores, ThreadsPerCoreMax the largest SMT sibling count
	// of any member, SiblingsOutsideSet the SMT siblings of members that are
	// not members, NUMANodes the distinct NUMA nodes.
	CPUs               int64 `json:"cpus"`
	Cores              int64 `json:"cores"`
	ThreadsPerCoreMax  int64 `json:"threads_per_core_max"`
	SiblingsOutsideSet int64 `json:"siblings_outside_set"`
	NUMANodes          int64 `json:"numa_nodes"`
	// SiblingRunnableMax is the most user threads outside the benchmark container that were running on an SMT
	// sibling of a member that is not itself a member, in one observation (no CPU number is recorded).
	SiblingRunnableMax int64 `json:"sibling_runnable_max"`
	// Overlap: the most user threads outside the benchmark container that may
	// run on (ForeignAllowedMax) or were runnable on (ForeignRunnableMax) a
	// member CPU in one observation.
	ForeignAllowedMax  int64 `json:"foreign_allowed_max"`
	ForeignRunnableMax int64 `json:"foreign_runnable_max"`
	// Load and free memory over the stage.
	Load1MilliMax      int64 `json:"load1_milli_max"`
	MemAvailableKiBMin int64 `json:"mem_available_kib_min"`
	// Cumulative host swap-in and swap-out page counters at the first and the
	// last observation of the stage.
	SwapInStart  int64 `json:"swap_in_start"`
	SwapInEnd    int64 `json:"swap_in_end"`
	SwapOutStart int64 `json:"swap_out_start"`
	SwapOutEnd   int64 `json:"swap_out_end"`
	// Container as Docker created it.
	MemLimitBytes     int64 `json:"mem_limit_bytes"`
	MemSwapLimitBytes int64 `json:"memswap_limit_bytes"`
	CpusetMatches     bool  `json:"cpuset_matches"`
	// The read-only /config mount's backing filesystem.
	ConfigFS       string `json:"config_fs"`
	ConfigNVMe     bool   `json:"config_nvme"`
	ConfigEmpty    bool   `json:"config_empty"`
	ConfigReadOnly bool   `json:"config_readonly"`
}

// Facts is one V1 record: the envelope and the host evidence in one flat object.
// The shared halves are embedded, so the host field definitions exist once.
type Facts struct {
	Envelope
	Host
}

// Data is one stage's data evidence: the storage the run's own writable
// directory sat on, recorded by the host runner and never visible or writable to
// the benchmarked child. Numbers, enums and booleans only: a path, a device name,
// a mount listing or a command line has no place to go. A boolean is recorded true
// only when it held at every observation of its stage.
type Data struct {
	// FS is the filesystem backing the run's work directory: ext4, xfs or other.
	FS string `json:"data_fs"`
	// NVMe is whether that filesystem's device is NVMe.
	NVMe bool `json:"data_nvme"`
	// Writable is whether the directory was owned by the child's uid with owner
	// write and no group or other write, and bound read-write at /bench-data.
	Writable bool `json:"data_writable"`
	// Bound is whether the writable directory was the one the run wrote: the same
	// device and inode under the same run identity.
	Bound bool `json:"data_bound"`
	// Mounted is whether the directory was and stayed the mount created for it.
	Mounted bool `json:"data_mounted"`
}

// Record is one V2 record: the envelope above the host and data evidence of its
// stage.
type Record struct {
	Envelope
	Host Host `json:"host"`
	Data Data `json:"data"`
}

// invalidError is an INVALID verdict: the evidence cannot support any latency
// claim. Reason is a fixed token, never a value.
type invalidError struct{ reason string }

func (e *invalidError) Error() string { return e.reason }

// Invalid is an INVALID verdict with the reason token the report carries.
func Invalid(reason string) error { return &invalidError{reason} }

// InvalidReason returns the reason token of an INVALID error.
func InvalidReason(err error) (string, bool) {
	if ie, ok := errors.AsType[*invalidError](err); ok {
		return ie.reason, true
	}
	return "", false
}

// JSONKeys are the exact JSON keys of a struct type, derived from its tags so
// the key set and the struct cannot drift. An untagged anonymous struct
// contributes its own keys in place, as encoding/json writes them; an anonymous
// struct with a tag of its own is the one key that tag names. The limit: an
// anonymous pointer to a struct, which encoding/json also inlines, and a field
// with no JSON name are not derived here — the whole key set is then nil, so the
// wire is refused rather than answered with a key list that is not its own.
func JSONKeys(t reflect.Type) []string {
	var keys []string
	for f := range t.Fields() {
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" {
			if !f.Anonymous || f.Type.Kind() != reflect.Struct {
				return nil
			}
			keys = append(keys, JSONKeys(f.Type)...)
			continue
		}
		keys = append(keys, name)
	}
	return keys
}

// FactKeys are the exact JSON keys of Facts, RecordKeys of Record and HostKeys
// and DataKeys of the record's two blocks.
var (
	FactKeys   = JSONKeys(reflect.TypeFor[Facts]())
	RecordKeys = JSONKeys(reflect.TypeFor[Record]())
	HostKeys   = JSONKeys(reflect.TypeFor[Host]())
	DataKeys   = JSONKeys(reflect.TypeFor[Data]())
)

// RequireKeys checks that data is one JSON object holding exactly keys, none of
// them null: encoding/json decodes a null into the zero value, which would
// otherwise pass as a recorded 0 or false. what prefixes the reason tokens.
func RequireKeys(data []byte, keys []string, what string) error {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(data, &m); err != nil || m == nil {
		return Invalid(what + "_malformed")
	}
	if len(m) != len(keys) {
		return Invalid(what + "_incomplete")
	}
	for _, k := range keys {
		v, ok := m[k]
		if !ok {
			return Invalid(what + "_incomplete")
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return Invalid(what + "_malformed")
		}
	}
	return nil
}

// strictDecode is the one decoder body of both schemas: data is one JSON object
// holding exactly keys, none null, no field outside them, nothing after it, and
// with the schema's shape. wire checks a schema's own blocks before the decode,
// so a block whose key set is wrong keeps the reason its key set earns; it may be
// nil. A later strictness change here reaches both schemas, so they cannot answer
// the same bytes differently.
func strictDecode[T any](data []byte, keys []string, wire func() error, shape func(T) error) (T, error) {
	var v T
	if err := RequireKeys(data, keys, "record"); err != nil {
		return v, err
	}
	if wire != nil {
		if err := wire(); err != nil {
			return v, err
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return v, Invalid("record_malformed")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return v, Invalid("record_malformed")
	}
	return v, shape(v)
}

// DecodeFacts strictly decodes one record: a single JSON object holding exactly
// the schema's keys, none null, with the schema's types.
func DecodeFacts(data []byte) (Facts, error) {
	return strictDecode(data, FactKeys, nil, Facts.validShape)
}

// IsLowerHex reports whether s is exactly n lower-case hexadecimal digits.
func IsLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := range len(s) {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ValidRunName reports whether s is bench-<UTC YYYYMMDDTHHMMSSZ> of a real instant.
func ValidRunName(s string) bool {
	rest, ok := strings.CutPrefix(s, runNamePrefix)
	if !ok {
		return false
	}
	_, err := time.Parse(runNameTimeLayout, rest)
	return err == nil
}

// validShape checks the envelope's types, ranges and enums for the schema version
// a record of it must carry.
func (e Envelope) validShape(schema int64) error {
	switch {
	case e.Schema != schema:
		return Invalid("record_malformed")
	case e.Stage != StageBefore && e.Stage != StageDuring && e.Stage != StageAfter:
		return Invalid("record_malformed")
	case !ValidRunName(e.Run):
		return Invalid("record_malformed")
	case !strings.HasPrefix(e.Image, imageIDPrefix) || !IsLowerHex(e.Image[len(imageIDPrefix):], HexSHA256Len):
		return Invalid("record_malformed")
	case !IsLowerHex(e.Inputs, HexSHA256Len):
		return Invalid("record_malformed")
	}
	return nil
}

// validShape checks the host evidence's ranges and enums, not the eligibility
// rules.
func (h Host) validShape() error {
	nums := []int64{
		h.StartUnix, h.EndUnix, h.Observations, h.CPUs, h.Cores, h.ThreadsPerCoreMax, h.SiblingsOutsideSet, h.SiblingRunnableMax,
		h.NUMANodes, h.ForeignAllowedMax, h.ForeignRunnableMax, h.Load1MilliMax, h.MemAvailableKiBMin,
		h.SwapInStart, h.SwapInEnd, h.SwapOutStart, h.SwapOutEnd, h.MemLimitBytes, h.MemSwapLimitBytes,
	}
	for _, n := range nums {
		if n < 0 || n > maxFactNumber {
			return Invalid("record_malformed")
		}
	}
	if !benchFS(h.ConfigFS) && h.ConfigFS != ConfigFSOther {
		return Invalid("record_malformed")
	}
	return nil
}

// benchFS reports whether fs is a filesystem the reference profile measures on: ext4 or XFS. Every other
// filesystem is recorded as ConfigFSOther and stays ineligible.
func benchFS(fs string) bool { return fs == ConfigFSExt4 || fs == ConfigFSXFS }

// validShape checks the data evidence's enums, not the eligibility rules.
func (d Data) validShape() error {
	if !benchFS(d.FS) && d.FS != ConfigFSOther {
		return Invalid("record_malformed")
	}
	return nil
}

// validShape checks a V1 record's types' ranges and enums, not the eligibility
// rules.
func (f Facts) validShape() error {
	if err := f.Envelope.validShape(FactSchema); err != nil {
		return err
	}
	return f.Host.validShape()
}

// validShape checks a V2 record's types' ranges and enums, not the eligibility
// rules.
func (r Record) validShape() error {
	if err := r.Envelope.validShape(RecordSchema); err != nil {
		return err
	}
	if err := r.Host.validShape(); err != nil {
		return err
	}
	return r.Data.validShape()
}

// DecodeRecord strictly decodes one V2 record: a single JSON object holding
// exactly the envelope's keys, none null, with a host block and a data block that
// each hold exactly their own keys, none null. A V1 record is not a V2 record: its
// flat key set is refused as incomplete, as a V2 record is by DecodeFacts.
func DecodeRecord(data []byte) (Record, error) {
	return strictDecode(data, RecordKeys, func() error {
		var blocks struct {
			Host json.RawMessage `json:"host"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(data, &blocks); err != nil {
			return Invalid("record_malformed")
		}
		if err := RequireKeys(blocks.Host, HostKeys, "record"); err != nil {
			return err
		}
		return RequireKeys(blocks.Data, DataKeys, "record")
	}, Record.validShape)
}

// ReadRegular reads one regular, non-link file of at most max bytes. Failures are
// INVALID with the reason what+"_missing", "_unreadable", "_nonregular" or
// "_oversized".
func ReadRegular(path string, max int64, what string) ([]byte, os.FileInfo, error) {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return nil, nil, Invalid(what + "_missing")
	case err != nil:
		return nil, nil, Invalid(what + "_unreadable")
	case !fi.Mode().IsRegular():
		return nil, nil, Invalid(what + "_nonregular")
	case fi.Size() > max:
		return nil, nil, Invalid(what + "_oversized")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, Invalid(what + "_unreadable")
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	_ = f.Close()
	switch {
	case err != nil:
		return nil, nil, Invalid(what + "_unreadable")
	case int64(len(data)) > max:
		return nil, nil, Invalid(what + "_oversized")
	}
	return data, fi, nil
}

// stages are the three records in time order, the one definition both record
// versions and both set decoders derive their order from. FactStages and
// RecordStages name that order for their schema; neither is a second list.
var stages = [3]string{StageBefore, StageDuring, StageAfter}

// FactStages are the three V1 records in time order.
var FactStages = stages

// decodeSet is the one set-decoder body of both record versions: as many records as
// there are stages, each at most 64 KiB, the three together at most 192 KiB, and each
// holding the stage its place in the set names. decode is the schema's own decoder and
// stageOf reads the stage it decoded, so a later strictness change here reaches both
// versions and they cannot answer the same bytes differently.
func decodeSet[T any](datas [3][]byte, decode func([]byte) (T, error), stageOf func(T) string) ([3]T, error) {
	var out [3]T
	total := 0
	for i, data := range datas {
		total += len(data)
		if len(data) > MaxFactBytes || total > maxFactsTotal {
			return out, Invalid("record_oversized")
		}
		rec, err := decode(data)
		if err != nil {
			return out, err
		}
		if stageOf(rec) != stages[i] {
			return out, Invalid("record_stage")
		}
		out[i] = rec
	}
	return out, nil
}

// DecodeFactSet decodes the three V1 records' bytes: each at most 64 KiB, the three
// together at most 192 KiB, each holding its own stage.
func DecodeFactSet(datas [3][]byte) ([3]Facts, error) {
	return decodeSet(datas, DecodeFacts, func(f Facts) string { return f.Stage })
}

// LoadFacts reads the three records of a directory as plain files. A judge that
// must prove the bytes came from its own image reads them itself, not here.
func LoadFacts(runDir string) ([3]Facts, error) {
	var datas [3][]byte
	for i, stage := range stages {
		data, _, err := ReadRegular(filepath.Join(runDir, stage+FactFileNameSuffix), MaxFactBytes, "record")
		if err != nil {
			return [3]Facts{}, err
		}
		datas[i] = data
	}
	return DecodeFactSet(datas)
}

// RecordStages are the three V2 records in time order: the same three stages as
// the V1 records, in the same order.
var RecordStages = stages

// DecodeRecordSet decodes the three V2 records' bytes: each at most 64 KiB, the three
// together at most 192 KiB, each holding its own stage. A record set carries no
// provenance, so a judge that must prove the bytes came from its own image reads them
// through Image and decodes them here, never from a directory a caller picked.
func DecodeRecordSet(datas [3][]byte) ([3]Record, error) {
	return decodeSet(datas, DecodeRecord, func(r Record) string { return r.Stage })
}

// FactsUTCDate is the UTC calendar date of a record instant.
func FactsUTCDate(unix int64) string {
	return time.Unix(unix, 0).UTC().Format(DateLayout)
}

// CheckEligibility applies the reference-profile host rules to the three V1 records
// of run. It accepts only complete, matching, observed-clean evidence: four
// physical cores of one NUMA node, none of them sharing a core with another
// member (SMT siblings outside the set are allowed), no foreign workload on
// them in any stage, memory 4 GiB with no container swap, free memory of at
// least the limit, no swap-in or swap-out anywhere in the run, a local NVMe
// ext4-or-XFS read-only empty /config and one UTC date from the first to the last
// observation. Observation is not reservation proof: the owner reserves the
// cores, and an observation that cannot show it is INVALID.
//
// It judges V1 records; a caller holding V2 records uses CheckDataEligibility.
func CheckEligibility(run string, recs [3]Facts) error {
	var env [3]Envelope
	var host [3]Host
	for i, rec := range recs {
		env[i], host[i] = rec.Envelope, rec.Host
	}
	return checkHost(run, env, host)
}

// checkHost is the one host-rule body: the stage, identity, window, topology,
// overlap, swap, memory, container and /config rules over three stages' envelope and
// host halves, whichever record version read them. It reads no schema, so it answers
// the same for a V1 record and for the host half of a V2 record.
func checkHost(run string, env [3]Envelope, host [3]Host) error {
	before, during, after := host[0], host[1], host[2]
	for i, stage := range stages {
		if env[i].Stage != stage {
			return Invalid("record_stage")
		}
	}
	for i := range host {
		e := env[i]
		if e.Run != run || e.Run != env[0].Run || e.Image != env[0].Image || e.Inputs != env[0].Inputs {
			return Invalid("identity_mismatch")
		}
	}
	switch {
	case before.EndUnix < before.StartUnix || during.EndUnix < during.StartUnix || after.EndUnix < after.StartUnix:
		return Invalid("order")
	case before.EndUnix > during.StartUnix || during.EndUnix > after.StartUnix:
		return Invalid("order")
	case before.Observations < 1 || during.Observations < minDuringSamples || after.Observations < 1:
		return Invalid("incomplete_sampling")
	case FactsUTCDate(before.StartUnix) != FactsUTCDate(after.EndUnix):
		return Invalid("date_rollover")
	}
	for _, r := range host {
		switch {
		case r.CPUs != requiredCPUs || r.Cores < 1 || r.Cores > r.CPUs || r.ThreadsPerCoreMax < 1:
			return Invalid("topology")
		case r.Cores != r.CPUs:
			// Two members of the set share a physical core: a sibling inside the set. Siblings outside the
			// set (threads_per_core_max above 1, siblings_outside_set above 0) are allowed only while idle.
			return Invalid("smt")
		case r.SiblingRunnableMax != 0:
			// A user thread was running on an SMT sibling outside the set: competing work on a reserved core.
			return Invalid("smt")
		case r.NUMANodes != 1:
			return Invalid("numa")
		case r.CPUs != before.CPUs || r.Cores != before.Cores || r.NUMANodes != before.NUMANodes:
			return Invalid("topology")
		case r.ForeignAllowedMax != 0 || r.ForeignRunnableMax != 0:
			return Invalid("overlap")
		case r.SwapInStart != before.SwapInStart || r.SwapInEnd != before.SwapInStart ||
			r.SwapOutStart != before.SwapOutStart || r.SwapOutEnd != before.SwapOutStart:
			return Invalid("swap")
		case r.MemLimitBytes != RequiredMemory || r.MemSwapLimitBytes != RequiredMemory:
			return Invalid("memory")
		case r.MemAvailableKiBMin < MinMemoryAvailKiB:
			return Invalid("memory")
		case !r.CpusetMatches:
			return Invalid("container")
		case !benchFS(r.ConfigFS) || !r.ConfigNVMe || !r.ConfigEmpty || !r.ConfigReadOnly:
			return Invalid("filesystem")
		}
	}
	return nil
}

// CheckDataEligibility applies the reference-profile's data rules to the three
// records of run and then, unchanged, its host rules. The data rules run first, in
// this order: the run's own writable directory was backed by NVMe ext4 or XFS
// (data_filesystem), it was and stayed the mount created for the run (data_mount),
// and it was the directory the run wrote, writable at /bench-data (data_binding).
// Only when every data rule passes does this apply the host rules, over the three
// host halves, so an ineligible host keeps every reason token it always had.
//
// Data first, because a passing /config never stands in for data evidence: an
// empty read-only ext4-or-XFS NVMe /config says nothing about the storage the run itself
// wrote, so a run on another filesystem, mount or directory is ineligible however
// clean its /config was, and its data fact answers with its own token even when
// the host would also have refused the run. A record set that is not V2 is refused
// here on the token its own decoder gives it (record_malformed), so every rule
// below judges a set of V2 records, never V1 host evidence on its own.
func CheckDataEligibility(run string, recs [3]Record) error {
	var env [3]Envelope
	var host [3]Host
	for i, rec := range recs {
		if rec.Schema != RecordSchema {
			return Invalid("record_malformed")
		}
		env[i], host[i] = rec.Envelope, rec.Host
	}
	for _, rec := range recs {
		if !benchFS(rec.Data.FS) || !rec.Data.NVMe {
			return Invalid("data_filesystem")
		}
	}
	for _, rec := range recs {
		if !rec.Data.Mounted {
			return Invalid("data_mount")
		}
	}
	for _, rec := range recs {
		if !rec.Data.Bound || !rec.Data.Writable {
			return Invalid("data_binding")
		}
	}
	return checkHost(run, env, host)
}

// Image is the immutable image a recorded run must come from: one source root
// whose manifest lists every file it holds with its SHA-256, and the owner every
// one of those files must have. A judge that must prove the bytes came from its
// own image reads them through it; a look-alike the benchmarked child made outside
// the image is not.
type Image struct {
	Root     string // the image's /src: the root its manifest paths start from
	UID      uint32 // the owner every file of the image must have
	Manifest []byte // one "<sha256>  <path under /src>" line per file, sha256sum format
}

// NewImage returns the reader for the image rooted at imageRoot: its files are
// owned by uid, and manifest lists every one of them with its SHA-256.
func NewImage(imageRoot string, uid uint32, manifest []byte) *Image {
	return &Image{Root: imageRoot, UID: uid, Manifest: manifest}
}

// RunPath is where the image holds run: its own docs/spikes/data.
func (im *Image) RunPath(run string) string {
	return filepath.Join(im.Root, "docs", "spikes", "data", run)
}

// Locate maps a run directory argument to its run name: it must be exactly
// docs/spikes/data/bench-<UTC> of the image, nothing else. The argument is
// resolved the way a path always is — against the working directory when it is
// relative — so a relative argument names a run only if it already resolves to the
// image's own directory.
func (im *Image) Locate(runDir string) (string, error) {
	abs, err := filepath.Abs(runDir)
	if err != nil {
		return "", Invalid("run_location")
	}
	run := filepath.Base(abs)
	if !ValidRunName(run) || abs != im.RunPath(run) {
		return "", Invalid("run_location")
	}
	return run, nil
}

// immutable reports whether fi is owned by uid and cannot be written by anyone
// else: no write bit at all, except that a directory that is not itself a record
// parent (strict false) may be sticky, which keeps another user from replacing or
// unlinking an entry it does not own.
func (im *Image) immutable(fi os.FileInfo, strict bool) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || st.Uid != im.UID {
		return false
	}
	if fi.Mode().Perm()&0o222 == 0 {
		return true
	}
	return fi.IsDir() && !strict && fi.Mode()&os.ModeSticky != 0
}

// CheckParents requires every directory that could be used to replace the run's
// files (the run directory, its samples directory and every ancestor up to the
// image root) to be a real, owner-owned, unwritable or sticky directory.
func (im *Image) CheckParents(run string) error {
	rp := im.RunPath(run)
	data := filepath.Dir(rp)
	spikes := filepath.Dir(data)
	docs := filepath.Dir(spikes)
	for _, d := range []struct {
		path             string
		strict, optional bool
	}{{rp, true, false}, {filepath.Join(rp, "samples"), true, true}, {data, false, false}, {spikes, false, false}, {docs, false, false}, {im.Root, false, false}} {
		fi, err := os.Lstat(d.path)
		switch {
		case errors.Is(err, os.ErrNotExist) && d.optional:
			continue
		case errors.Is(err, os.ErrNotExist):
			return Invalid("record_missing")
		case err != nil:
			return Invalid("record_unreadable")
		case !fi.IsDir():
			return Invalid("run_location")
		case !im.immutable(fi, d.strict):
			return Invalid("record_mutable")
		}
	}
	return nil
}

// manifestHas reports whether the image manifest lists path exactly once, with the
// SHA-256 of data (sha256sum format: 64 hex digits, two spaces, the path).
func (im *Image) manifestHas(path string, data []byte) bool {
	want := sha256Hex(data)
	n := 0
	for line := range bytes.Lines(im.Manifest) {
		line = bytes.TrimSuffix(line, []byte("\n"))
		if len(line) > 66 && line[64] == ' ' && line[65] == ' ' && string(line[66:]) == path {
			if string(line[:64]) != want {
				return false
			}
			n++
		}
	}
	return n == 1
}

// ReadImported reads one record of the image: a regular file that cannot be
// written by anyone else and whose bytes are the ones the image's manifest lists
// for its place in /src. A look-alike made outside the image is not.
func (im *Image) ReadImported(path string, max int64, what string) ([]byte, error) {
	data, fi, err := ReadRegular(path, max, what)
	if err != nil {
		return nil, err
	}
	if !im.immutable(fi, true) {
		return nil, Invalid("record_mutable")
	}
	rel, err := filepath.Rel(im.Root, path)
	if err != nil || !im.manifestHas(imageSrc+"/"+filepath.ToSlash(rel), data) {
		return nil, Invalid("image_mismatch")
	}
	return data, nil
}

// sha256Hex is the lower-case hexadecimal SHA-256 of data.
func sha256Hex(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

// Closure wire inputs and the authoritative baseline are the two strict JSON
// documents the acquisition helper consumes. They are decoded here, beside the
// V1/V2 records, so there is one answer to what a complete input bundle is.

// Module is one admitted production module.
type Module struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Sum     string `json:"sum"`
}

// Build is the actual executed binary's build identity.
type Build struct {
	GoVersion   string   `json:"go_version"`
	GOOS        string   `json:"goos"`
	GOARCH      string   `json:"goarch"`
	Compiler    string   `json:"compiler"`
	CGOEnabled  bool     `json:"cgo_enabled"`
	Trimpath    bool     `json:"trimpath"`
	Race        bool     `json:"race"`
	Coverage    bool     `json:"coverage"`
	GOMAXPROCS  int64    `json:"gomaxprocs"`
	Tags        []string `json:"tags"`
	Modules     []Module `json:"modules"`
	ModulesHash string   `json:"modules_sha256"`
}

// File is one admitted source file.
type File struct {
	Path   string `json:"path"`
	Mode   int64  `json:"mode"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// Source is one frozen arm source.
type Source struct {
	Kind          string `json:"kind"`
	Identity      string `json:"identity"`
	ArchiveSHA256 string `json:"archive_sha256"`
	SourceSHA256  string `json:"source_sha256"`
	Files         []File `json:"files"`
}

// BuildArtifact is one published arm binary.
type BuildArtifact struct {
	Role          string `json:"role"`
	Leaf          string `json:"leaf"`
	SourceSHA256  string `json:"source_sha256"`
	OverlaySHA256 string `json:"overlay_sha256"`
	BinarySHA256  string `json:"binary_sha256"`
	Build         Build  `json:"build"`
}

// ClosureInputs is the frozen input bundle written by prepare.
type ClosureInputs struct {
	Schema                 int64           `json:"schema"`
	Kind                   string          `json:"kind"`
	Run                    string          `json:"run"`
	CaptureImage           string          `json:"capture_image"`
	CaptureInputsSHA256    string          `json:"capture_inputs_sha256"`
	HarnessSHA256          string          `json:"harness_sha256"`
	ProtocolSHA256         string          `json:"protocol_sha256"`
	FixtureRecipeSHA256    string          `json:"fixture_recipe_sha256"`
	SchemaSHA256           string          `json:"schema_sha256"`
	ToolchainSHA256        string          `json:"toolchain_sha256"`
	BenchstatSHA256        string          `json:"benchstat_sha256"`
	ProfileSHA256          string          `json:"profile_sha256"`
	EmbeddedShellSHA256    string          `json:"embedded_shell_sha256"`
	BaselineDisposition    string          `json:"baseline_disposition"`
	BaselineManifestSHA256 string          `json:"baseline_manifest_sha256"`
	Head                   Source          `json:"head"`
	Base                   json.RawMessage `json:"base"`
	Builds                 []BuildArtifact `json:"builds"`
}

// ArtifactRef names one published input artifact.
type ArtifactRef struct {
	Run    string `json:"run"`
	Leaf   string `json:"leaf"`
	SHA256 string `json:"sha256"`
}

// SourceRef names the retained source archive behind a baseline.
type SourceRef struct {
	SourceSHA256  string `json:"source_sha256"`
	ArchiveSHA256 string `json:"archive_sha256"`
	InputRun      string `json:"input_run"`
	SourceLeaf    string `json:"source_leaf"`
}

// RunRef names one complete raw run joined to a baseline.
type RunRef struct {
	Run                 string `json:"run"`
	Mode                string `json:"mode"`
	SamplesSHA256       string `json:"samples_sha256"`
	BeforeSHA256        string `json:"before_sha256"`
	DuringSHA256        string `json:"during_sha256"`
	AfterSHA256         string `json:"after_sha256"`
	InputsSHA256        string `json:"inputs_sha256"`
	HeadSourceSHA256    string `json:"head_source_sha256"`
	HealthyBinarySHA256 string `json:"healthy_binary_sha256"`
	ControlBinarySHA256 string `json:"control_binary_sha256"`
	Verdict             string `json:"verdict"`
}

// BaselineManifest is the one authoritative foundation baseline.
type BaselineManifest struct {
	Schema               int64       `json:"schema"`
	Kind                 string      `json:"kind"`
	CompatibilitySHA256  string      `json:"compatibility_sha256"`
	Inputs               ArtifactRef `json:"inputs"`
	Healthy              RunRef      `json:"healthy"`
	Query                RunRef      `json:"query"`
	Block                RunRef      `json:"block"`
	BaselineSource       SourceRef   `json:"baseline_source"`
	HarnessSHA256        string      `json:"harness_sha256"`
	ProtocolSHA256       string      `json:"protocol_sha256"`
	FixtureRecipeSHA256  string      `json:"fixture_recipe_sha256"`
	FixtureLogicalSHA256 string      `json:"fixture_logical_sha256"`
	SchemaSHA256         string      `json:"schema_sha256"`
	ToolchainSHA256      string      `json:"toolchain_sha256"`
	BenchstatSHA256      string      `json:"benchstat_sha256"`
	ProfileSHA256        string      `json:"profile_sha256"`
}

// closureDecode is the one strict body for both documents: exact object keys at
// every depth, no duplicate key, no null, no trailing token and a size cap.
func closureDecode(data []byte, schema any, typ reflect.Type, max int64, reason string) error {
	if int64(len(data)) > max {
		return Invalid(reason + "_oversized")
	}
	if err := strictJSON(data, typ, reason); err != nil {
		return err
	}
	if err := json.Unmarshal(data, schema); err != nil {
		return Invalid(reason + "_malformed")
	}
	return nil
}

// strictJSON walks the declared type, not the decoded value: every object must
// hold exactly its declared keys, every array its declared elements.
func strictJSON(data []byte, typ reflect.Type, reason string) error {
	bad := Invalid(reason + "_malformed")
	if typ == reflect.TypeFor[json.RawMessage]() {
		if !json.Valid(data) {
			return bad
		}
		return nil
	}
	switch typ.Kind() {
	case reflect.Struct:
		fields := make(map[string]reflect.Type, typ.NumField())
		for i := range typ.NumField() {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			fields[name] = f.Type
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		tok, err := dec.Token()
		if err != nil || tok != json.Delim('{') {
			return bad
		}
		seen := make(map[string]bool, len(fields))
		for dec.More() {
			kt, err := dec.Token()
			if err != nil {
				return bad
			}
			k, ok := kt.(string)
			if !ok || seen[k] {
				return bad
			}
			ft, declared := fields[k]
			if !declared {
				return Invalid(reason + "_unexpected")
			}
			seen[k] = true
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				return bad
			}
			if err := strictJSON(raw, ft, reason); err != nil {
				return err
			}
		}
		if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
			return bad
		}
		if len(seen) != len(fields) {
			return Invalid(reason + "_incomplete")
		}
		return closureTrailing(dec, reason)
	case reflect.Slice:
		dec := json.NewDecoder(bytes.NewReader(data))
		tok, err := dec.Token()
		if err != nil || tok != json.Delim('[') {
			return bad
		}
		for dec.More() {
			var raw json.RawMessage
			if err := dec.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				return bad
			}
			if err := strictJSON(raw, typ.Elem(), reason); err != nil {
				return err
			}
		}
		if tok, err = dec.Token(); err != nil || tok != json.Delim(']') {
			return bad
		}
		return closureTrailing(dec, reason)
	case reflect.Interface:
		return nil
	}
	if !json.Valid(data) {
		return bad
	}
	return nil
}

func closureTrailing(dec *json.Decoder, reason string) error {
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Invalid(reason + "_trailing")
	}
	return nil
}

func closureHash(s string) bool { return IsLowerHex(s, HexSHA256Len) }

func closureFileValid(f File) bool {
	if f.Path == "" || len(f.Path) > 256 || strings.HasPrefix(f.Path, "/") || strings.ContainsAny(f.Path, "\\\n\r") {
		return false
	}
	for _, part := range strings.Split(f.Path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return (f.Mode == 420 || f.Mode == 493) && f.Bytes >= 0 && f.Bytes <= 32<<20 && closureHash(f.SHA256)
}

func closureSourceValid(s Source) bool {
	switch s.Kind {
	case "image":
		if !strings.HasPrefix(s.Identity, "sha256:") || !closureHash(strings.TrimPrefix(s.Identity, "sha256:")) {
			return false
		}
	case "git":
		if !IsLowerHex(s.Identity, 40) && !IsLowerHex(s.Identity, 64) {
			return false
		}
	case "retained-baseline":
		if !closureHash(s.Identity) {
			return false
		}
	default:
		return false
	}
	if !closureHash(s.ArchiveSHA256) || !closureHash(s.SourceSHA256) || len(s.Files) == 0 {
		return false
	}
	for i, f := range s.Files {
		if !closureFileValid(f) || i > 0 && s.Files[i-1].Path >= f.Path {
			return false
		}
	}
	canonical, err := json.Marshal(s.Files)
	return err == nil && sha256Hex(canonical) == s.SourceSHA256
}

// closureModuleValid is the Module domain: a canonical module path and version
// and one canonical h1: sum. The main module is an arm source identity, never a
// fabricated module entry.
func closureModuleValid(m Module) bool {
	if m.Path == "" || len(m.Path) > 256 || strings.ContainsAny(m.Path, "\\\n\r ") ||
		strings.HasPrefix(m.Path, "/") || strings.HasSuffix(m.Path, "/") {
		return false
	}
	for _, part := range strings.Split(m.Path, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	if m.Version == "" || len(m.Version) > 128 || strings.ContainsAny(m.Version, " \n\r") {
		return false
	}
	sum, ok := strings.CutPrefix(m.Sum, "h1:")
	if !ok || len(sum) != 44 {
		return false
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(sum)
	return err == nil && len(decoded) == sha256.Size && base64.StdEncoding.EncodeToString(decoded) == sum
}

// closureModulesValid requires the declared array to be the canonical one: every
// module in its domain, strictly increasing paths (so sorted and unique), and the
// declared digest to be the digest of exactly that array. A module/build
// disagreement is invalid.
func closureModulesValid(b Build) bool {
	if !closureHash(b.ModulesHash) {
		return false
	}
	modules := b.Modules
	if modules == nil {
		modules = []Module{}
	}
	for i, m := range modules {
		if !closureModuleValid(m) || i > 0 && modules[i-1].Path >= m.Path {
			return false
		}
	}
	canonical, err := json.Marshal(modules)
	if err != nil {
		return false
	}
	return sha256Hex(canonical) == b.ModulesHash
}

func closureBuildValid(b Build) bool {
	return b.GoVersion == "go1.27.2" && b.GOOS == "linux" && b.GOARCH == "amd64" && b.Compiler == "gc" &&
		!b.CGOEnabled && b.Trimpath && !b.Race && !b.Coverage && b.GOMAXPROCS == 4 &&
		(len(b.Tags) == 0 || len(b.Tags) == 1 && b.Tags[0] == "benchqueryslow") &&
		closureModulesValid(b)
}

func closureInputsValid(c ClosureInputs) error {
	bad := Invalid("closure_inputs_malformed")
	if c.Schema != 1 || c.Kind != "closure-inputs" || !ValidRunName(c.Run) ||
		!strings.HasPrefix(c.CaptureImage, "sha256:") || !closureHash(strings.TrimPrefix(c.CaptureImage, "sha256:")) {
		return bad
	}
	for _, h := range []string{c.CaptureInputsSHA256, c.HarnessSHA256, c.ProtocolSHA256, c.FixtureRecipeSHA256,
		c.SchemaSHA256, c.ToolchainSHA256, c.BenchstatSHA256, c.ProfileSHA256, c.EmbeddedShellSHA256} {
		if !closureHash(h) {
			return bad
		}
	}
	if !closureSourceValid(c.Head) {
		return bad
	}
	wantRoles := map[string]string{"head": "samples/head.bin", "query": "samples/query.bin"}
	wantSource := map[string]string{"head": c.Head.SourceSHA256, "query": c.Head.SourceSHA256}
	switch c.BaselineDisposition {
	case "comparison_required":
		wantRoles["base"] = "samples/base.bin"
		if !closureHash(c.BaselineManifestSHA256) || !validClosureSourceRaw(c.Base) {
			return bad
		}
		var base Source
		if err := json.Unmarshal(c.Base, &base); err != nil {
			return bad
		}
		wantSource["base"] = base.SourceSHA256
	case "first_candidate":
		if c.BaselineManifestSHA256 != "none" || string(c.Base) != `"none"` {
			return bad
		}
	default:
		return bad
	}
	if len(c.Builds) != len(wantRoles) {
		return bad
	}
	seen := map[string]bool{}
	for _, a := range c.Builds {
		leaf, ok := wantRoles[a.Role]
		if !ok || seen[a.Role] || a.Leaf != leaf || a.SourceSHA256 != wantSource[a.Role] ||
			!closureHash(a.SourceSHA256) ||
			!closureHash(a.OverlaySHA256) || !closureHash(a.BinarySHA256) || !closureBuildValid(a.Build) {
			return bad
		}
		seen[a.Role] = true
	}
	return nil
}

func validClosureSourceRaw(raw json.RawMessage) bool {
	var s Source
	if err := closureDecode(raw, &s, reflect.TypeFor[Source](), 1<<20, "closure_inputs"); err != nil {
		return false
	}
	return closureSourceValid(s)
}

// DecodeClosureInputs strictly decodes one frozen input bundle.
func DecodeClosureInputs(data []byte) (ClosureInputs, error) {
	var c ClosureInputs
	if err := closureDecode(data, &c, reflect.TypeFor[ClosureInputs](), 1<<20, "closure_inputs"); err != nil {
		return c, err
	}
	if err := closureInputsValid(c); err != nil {
		return c, err
	}
	return c, nil
}

func closureRunRefValid(r RunRef) bool {
	return ValidRunName(r.Run) && closureHash(r.SamplesSHA256) && closureHash(r.BeforeSHA256) &&
		closureHash(r.DuringSHA256) && closureHash(r.AfterSHA256) && closureHash(r.InputsSHA256) &&
		closureHash(r.HeadSourceSHA256) && closureHash(r.HealthyBinarySHA256) && closureHash(r.ControlBinarySHA256)
}

func closureBaselineValid(m BaselineManifest) error {
	bad := Invalid("closure_baseline_malformed")
	if m.Schema != 1 || m.Kind != "closure-baseline" || !closureHash(m.CompatibilitySHA256) {
		return bad
	}
	for _, h := range []string{m.HarnessSHA256, m.ProtocolSHA256, m.FixtureRecipeSHA256, m.FixtureLogicalSHA256,
		m.SchemaSHA256, m.ToolchainSHA256, m.BenchstatSHA256, m.ProfileSHA256} {
		if !closureHash(h) {
			return bad
		}
	}
	if !ValidRunName(m.Inputs.Run) || m.Inputs.Leaf != "inputs.json" || !closureHash(m.Inputs.SHA256) {
		return bad
	}
	for _, r := range []struct {
		ref     RunRef
		mode    string
		verdict string
	}{{m.Healthy, "aa", "PASS"}, {m.Query, "query-slow", "EXPECTED_CONTROL_FAIL"}, {m.Block, "write-block", "EXPECTED_CONTROL_FAIL"}} {
		if !closureRunRefValid(r.ref) || r.ref.Mode != r.mode || r.ref.Verdict != r.verdict {
			return bad
		}
	}
	if !closureHash(m.BaselineSource.SourceSHA256) || !closureHash(m.BaselineSource.ArchiveSHA256) ||
		!ValidRunName(m.BaselineSource.InputRun) || m.BaselineSource.SourceLeaf != "head.src.tar" {
		return bad
	}
	return nil
}

// DecodeBaselineManifest strictly decodes the one authoritative baseline.
func DecodeBaselineManifest(data []byte) (BaselineManifest, error) {
	var m BaselineManifest
	if err := closureDecode(data, &m, reflect.TypeFor[BaselineManifest](), 65536, "closure_baseline"); err != nil {
		return m, err
	}
	if err := closureBaselineValid(m); err != nil {
		return m, err
	}
	return m, nil
}

// Library wire inputs and record set: the strict documents a Library run
// declares before action and the observations it retains after. They reuse
// the closure Source, Build, BuildArtifact and ArtifactRef types above; the
// stage field of an observation is the queue's own StageObservation, never a
// copied shadow of it.

const (
	LibraryInputsMax    = 33554432
	LibraryRecordMax    = 65536
	LibrarySamplesMax   = 33554432
	LibraryObsMax       = 100000
	LibraryCasesMax     = 256
	LibraryBindingsMax  = 64
	LibraryArtifactsMax = 128
)

// ProducerBinding is one admitted producer's checkpoint binding.
type ProducerBinding struct {
	OwnerSlug          string `json:"owner_slug"`
	SliceID            string `json:"slice_id"`
	AcceptedCheckpoint string `json:"accepted_checkpoint"`
	ContractSHA256     string `json:"contract_sha256"`
	TestSHA256         string `json:"test_sha256"`
}

// LibraryCase is one predeclared Library case with its frozen inventory.
type LibraryCase struct {
	ID      string `json:"id"`
	Profile string `json:"profile"`
	Cache   string `json:"cache"`
	Visits  int64  `json:"visits"`
	Samples int64  `json:"samples"`
}

// LibraryInputs is the frozen Library input bundle written before action.
// Base and BaselineArtifact each hold either their object or the literal
// string "none", according to BaselineDisposition.
type LibraryInputs struct {
	Schema              int64             `json:"schema"`
	Kind                string            `json:"kind"`
	Run                 string            `json:"run"`
	ProtocolSHA256      string            `json:"protocol_sha256"`
	MapSHA256           string            `json:"map_sha256"`
	FixtureRecipeSHA256 string            `json:"fixture_recipe_sha256"`
	FixtureDigest       string            `json:"fixture_digest"`
	GeneratedAPISHA256  string            `json:"generated_api_sha256"`
	EmbeddedShellSHA256 string            `json:"embedded_shell_sha256"`
	ToolchainSHA256     string            `json:"toolchain_sha256"`
	ProfileDigest       string            `json:"profile_digest"`
	Head                Source            `json:"head"`
	Base                json.RawMessage   `json:"base"`
	Builds              []BuildArtifact   `json:"builds"`
	BrowserIdentity     string            `json:"browser_identity"`
	ProducerBindings    []ProducerBinding `json:"producer_bindings"`
	Cases               []LibraryCase     `json:"cases"`
	Artifacts           []ArtifactRef     `json:"artifacts"`
	BaselineDisposition string            `json:"baseline_disposition"`
	BaselineArtifact    json.RawMessage   `json:"baseline_artifact"`
}

// LibraryCounters are the actual counters a stage observation carries. The
// live queue stage carries none, so a stage record's counters stay zero:
// absence is recorded as zero counters, never invented work.
type LibraryCounters struct {
	ReadBytes    int64 `json:"read_bytes"`
	WrittenBytes int64 `json:"written_bytes"`
	Probes       int64 `json:"probes"`
	Syncs        int64 `json:"syncs"`
}

// LibraryObservation is one Library observation. Stage is the sole optional
// producer stage field and stays absent on non-stage observations.
type LibraryObservation struct {
	Case         string                  `json:"case"`
	Visit        int64                   `json:"visit"`
	Sequence     int64                   `json:"sequence"`
	ProcessRunID string                  `json:"process_run_id"`
	Operation    string                  `json:"operation"`
	StartNS      int64                   `json:"start_ns"`
	EndNS        int64                   `json:"end_ns"`
	Status       string                  `json:"status"`
	Counters     LibraryCounters         `json:"counters"`
	Stage        *queue.StageObservation `json:"stage,omitempty"`
}

// LibraryTerminal closes a record set: complete, with the counts and digests
// of exactly the observations and artifact objects retained beside it.
type LibraryTerminal struct {
	Complete           bool   `json:"complete"`
	Records            int64  `json:"records"`
	Objects            int64  `json:"objects"`
	PayloadSHA256      string `json:"payload_sha256"`
	RawInventorySHA256 string `json:"raw_inventory_sha256"`
}

// LibraryRecordSet is one complete Library record set bound to its inputs.
type LibraryRecordSet struct {
	InputsSHA256    string               `json:"inputs_sha256"`
	Run             string               `json:"run"`
	ExecutedBuilds  []string             `json:"executed_builds"`
	HostRecords     []Record             `json:"host_records"`
	Observations    []LibraryObservation `json:"observations"`
	ArtifactObjects []ArtifactRef        `json:"artifact_objects"`
	Terminal        LibraryTerminal      `json:"terminal"`
	samplesBytes    int64
	samplesCount    int
	samplesInit     bool
}

// ValidLibraryCaseID reports whether s is one fixed case Q01..Q12.
func ValidLibraryCaseID(s string) bool {
	if len(s) != 3 || s[0] != 'Q' || s[1] < '0' || s[1] > '1' {
		return false
	}
	if s[1] == '0' {
		return s[2] >= '1' && s[2] <= '9'
	}
	return s[2] >= '0' && s[2] <= '2'
}

func libraryToken(s string, max int) bool {
	if s == "" || len(s) > max {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func libraryArtifactValid(a ArtifactRef) bool {
	if !ValidRunName(a.Run) || !closureHash(a.SHA256) || a.Leaf == "" || len(a.Leaf) > 256 ||
		strings.HasPrefix(a.Leaf, "/") || strings.ContainsAny(a.Leaf, "\\\n\r") {
		return false
	}
	for _, part := range strings.Split(a.Leaf, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func libraryInputsValid(in LibraryInputs) error {
	bad := Invalid("library_inputs_malformed")
	if in.Schema != 1 || in.Kind != "library" || !ValidRunName(in.Run) {
		return bad
	}
	for _, h := range []string{in.ProtocolSHA256, in.MapSHA256, in.FixtureRecipeSHA256, in.FixtureDigest,
		in.GeneratedAPISHA256, in.EmbeddedShellSHA256, in.ToolchainSHA256, in.ProfileDigest, in.BrowserIdentity} {
		if !closureHash(h) {
			return bad
		}
	}
	if !closureSourceValid(in.Head) {
		return bad
	}
	baseSource := ""
	switch in.BaselineDisposition {
	case "comparison_required":
		if !validClosureSourceRaw(in.Base) {
			return bad
		}
		var base Source
		if err := json.Unmarshal(in.Base, &base); err != nil {
			return bad
		}
		baseSource = base.SourceSHA256
		var ref ArtifactRef
		if err := closureDecode(in.BaselineArtifact, &ref, reflect.TypeFor[ArtifactRef](), 65536, "library_inputs"); err != nil || !libraryArtifactValid(ref) {
			return bad
		}
	case "first_candidate":
		if string(in.Base) != `"none"` || string(in.BaselineArtifact) != `"none"` {
			return bad
		}
	default:
		return bad
	}
	if len(in.Builds) == 0 || len(in.Builds) > 64 {
		return bad
	}
	seenBuild := map[string]bool{}
	for _, b := range in.Builds {
		if !libraryToken(b.Role, 64) || seenBuild[b.Role] || b.Leaf == "" || len(b.Leaf) > 256 ||
			(b.SourceSHA256 != in.Head.SourceSHA256 && b.SourceSHA256 != baseSource) ||
			!closureHash(b.SourceSHA256) || !closureHash(b.OverlaySHA256) || !closureHash(b.BinarySHA256) ||
			!closureBuildValid(b.Build) {
			return bad
		}
		seenBuild[b.Role] = true
	}
	if len(in.ProducerBindings) > LibraryBindingsMax {
		return bad
	}
	for _, p := range in.ProducerBindings {
		if !libraryToken(p.OwnerSlug, 64) || !libraryToken(p.SliceID, 64) ||
			(!IsLowerHex(p.AcceptedCheckpoint, 40) && !closureHash(p.AcceptedCheckpoint)) ||
			!closureHash(p.ContractSHA256) || !closureHash(p.TestSHA256) {
			return bad
		}
	}
	if len(in.Cases) == 0 || len(in.Cases) > LibraryCasesMax {
		return bad
	}
	seenCase := map[string]bool{}
	for _, c := range in.Cases {
		switch c.Profile {
		case "reference", "one-core", "tight":
		default:
			return bad
		}
		switch c.Cache {
		case "cold", "warm", "restore", "miss", "public_shell":
		default:
			return bad
		}
		if !ValidLibraryCaseID(c.ID) || seenCase[c.ID] || c.Visits < 1 || c.Visits > LibraryObsMax ||
			c.Samples < 1 || c.Samples > LibrarySamplesMax {
			return bad
		}
		seenCase[c.ID] = true
	}
	if len(in.Artifacts) > LibraryArtifactsMax {
		return bad
	}
	seenLeaf := map[string]bool{}
	for _, a := range in.Artifacts {
		if !libraryArtifactValid(a) || seenLeaf[a.Leaf] {
			return bad
		}
		seenLeaf[a.Leaf] = true
	}
	return nil
}

// SHA256 is the canonical digest of the inputs: the digest a record set
// binds itself to.
func (in LibraryInputs) SHA256() string {
	data, err := json.Marshal(in)
	if err != nil {
		return ""
	}
	return sha256Hex(data)
}

// Case returns the one predeclared case with id.
func (in LibraryInputs) Case(id string) (LibraryCase, bool) {
	for _, c := range in.Cases {
		if c.ID == id {
			return c, true
		}
	}
	return LibraryCase{}, false
}

// DecodeLibraryInputs strictly decodes one frozen Library input bundle.
func DecodeLibraryInputs(data []byte) (LibraryInputs, error) {
	var in LibraryInputs
	if err := closureDecode(data, &in, reflect.TypeFor[LibraryInputs](), LibraryInputsMax, "library_inputs"); err != nil {
		return in, err
	}
	if err := libraryInputsValid(in); err != nil {
		return in, err
	}
	return in, nil
}

// scanLibraryObject returns the members of one JSON object: no duplicate
// key, no null value and nothing after the object.
func scanLibraryObject(data []byte, reason string) (map[string]json.RawMessage, error) {
	bad := Invalid(reason + "_malformed")
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, bad
	}
	seen := make(map[string]json.RawMessage)
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, bad
		}
		k, ok := kt.(string)
		if !ok {
			return nil, bad
		}
		if _, dup := seen[k]; dup {
			return nil, bad
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, bad
		}
		seen[k] = raw
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, bad
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, Invalid(reason + "_trailing")
	}
	return seen, nil
}

func libraryKeysExact(seen map[string]json.RawMessage, keys []string, reason string) error {
	if len(seen) != len(keys) {
		return Invalid(reason + "_incomplete")
	}
	for _, k := range keys {
		if _, ok := seen[k]; !ok {
			return Invalid(reason + "_incomplete")
		}
	}
	return nil
}

func libraryStrictUnmarshal(data []byte, v any, reason string) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Invalid(reason + "_malformed")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Invalid(reason + "_trailing")
	}
	return nil
}

var libraryObservationKeys = []string{"case", "visit", "sequence", "process_run_id", "operation", "start_ns", "end_ns", "status", "counters"}

// DecodeLibraryObservation strictly decodes one observation: exactly the
// observation keys, the stage key only with the queue stage object, and no
// null, duplicate or trailing bytes anywhere.
func DecodeLibraryObservation(data []byte) (LibraryObservation, error) {
	var obs LibraryObservation
	if len(data) > LibraryRecordMax {
		return obs, Invalid("library_observation_oversized")
	}
	seen, err := scanLibraryObject(data, "library_observation")
	if err != nil {
		return obs, err
	}
	for k := range seen {
		if k == "stage" {
			continue
		}
		found := false
		for _, want := range libraryObservationKeys {
			found = found || k == want
		}
		if !found {
			return obs, Invalid("library_observation_unexpected")
		}
	}
	for _, k := range libraryObservationKeys {
		if _, ok := seen[k]; !ok {
			return obs, Invalid("library_observation_incomplete")
		}
	}
	counters, err := scanLibraryObject(seen["counters"], "library_observation")
	if err != nil {
		return obs, err
	}
	if err := libraryKeysExact(counters, []string{"read_bytes", "written_bytes", "probes", "syncs"}, "library_observation"); err != nil {
		return obs, err
	}
	if raw, ok := seen["stage"]; ok {
		stageSeen, err := scanLibraryObject(raw, "library_observation")
		if err != nil {
			return obs, err
		}
		for k := range stageSeen {
			switch k {
			case "selectedWorkId", "slotId", "stage", "state", "reason", "observedAt":
			default:
				return obs, Invalid("library_observation_unexpected")
			}
		}
		for _, k := range []string{"selectedWorkId", "slotId", "stage", "state", "observedAt"} {
			if _, ok := stageSeen[k]; !ok {
				return obs, Invalid("library_observation_incomplete")
			}
		}
	}
	if err := libraryStrictUnmarshal(data, &obs, "library_observation"); err != nil {
		return obs, err
	}
	if err := obs.validShape(); err != nil {
		return obs, err
	}
	return obs, nil
}

func (o LibraryObservation) validShape() error {
	bad := Invalid("library_observation_malformed")
	if !ValidLibraryCaseID(o.Case) || o.Visit < 1 || o.Visit > 4294967295 || o.Sequence < 1 || o.Sequence > LibraryObsMax ||
		o.ProcessRunID == "" || len(o.ProcessRunID) > 128 || strings.ContainsAny(o.ProcessRunID, " \n\r\t") ||
		!libraryToken(o.Operation, 64) || o.StartNS < 0 || o.EndNS < o.StartNS ||
		o.Counters.ReadBytes < 0 || o.Counters.WrittenBytes < 0 || o.Counters.Probes < 0 || o.Counters.Syncs < 0 {
		return bad
	}
	switch o.Status {
	case "success", "failed", "unknown":
	default:
		return bad
	}
	if o.Stage != nil {
		if o.Counters.ReadBytes != 0 || o.Counters.WrittenBytes != 0 || o.Counters.Probes != 0 || o.Counters.Syncs != 0 {
			return bad
		}
		if err := queue.ValidateStage(*o.Stage); err != nil {
			return Invalid("stage_identity_invalid")
		}
		want := map[string]string{queue.StageFinished: "success", queue.StageFailed: "failed", queue.StageStarted: "unknown"}[o.Stage.State]
		if o.StartNS != o.Stage.ObservedAt || o.EndNS != o.Stage.ObservedAt || o.Status != want {
			return bad
		}
	}
	return nil
}

// LibraryPayloadSHA256 is the digest of the canonical observation lines a
// terminal closes over.
func LibraryPayloadSHA256(obs []LibraryObservation) string {
	h := sha256.New()
	for _, o := range obs {
		data, err := json.Marshal(o)
		if err != nil {
			return ""
		}
		h.Write(data)
		h.Write([]byte("\n"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// SamplesBytes is the running retained size of the observations: computed
// once, then maintained by NoteAppended, so appends never remarshal the set.
func (rs *LibraryRecordSet) SamplesBytes() int64 {
	if rs.samplesInit && rs.samplesCount == len(rs.Observations) {
		return rs.samplesBytes
	}
	var total int64
	for _, o := range rs.Observations {
		data, err := json.Marshal(o)
		if err != nil {
			continue
		}
		total += int64(len(data)) + 1
	}
	rs.samplesBytes, rs.samplesCount, rs.samplesInit = total, len(rs.Observations), true
	return total
}

// NoteAppended records one appended observation's encoded size. External
// appends invalidate the cache by count and force one recompute.
func (rs *LibraryRecordSet) NoteAppended(n int64) {
	if rs.samplesInit && rs.samplesCount == len(rs.Observations)-1 {
		rs.samplesBytes += n
		rs.samplesCount++
	}
}

// LibraryInventorySHA256 is the digest of the canonical artifact objects a
// terminal closes over.
func LibraryInventorySHA256(refs []ArtifactRef) string {
	if refs == nil {
		refs = []ArtifactRef{}
	}
	data, err := json.Marshal(refs)
	if err != nil {
		return ""
	}
	return sha256Hex(data)
}

func (rs LibraryRecordSet) validShape() error {
	bad := Invalid("library_record_set_malformed")
	if !closureHash(rs.InputsSHA256) || !ValidRunName(rs.Run) || len(rs.ExecutedBuilds) == 0 || len(rs.ExecutedBuilds) > LibraryBindingsMax ||
		len(rs.HostRecords) != 3 || len(rs.Observations) > LibraryObsMax || len(rs.ArtifactObjects) > LibraryArtifactsMax {
		return bad
	}
	seenBuild := map[string]bool{}
	for _, b := range rs.ExecutedBuilds {
		if !closureHash(b) || seenBuild[b] {
			return bad
		}
		seenBuild[b] = true
	}
	for i, h := range rs.HostRecords {
		if h.Stage != stages[i] {
			return bad
		}
		if err := h.validShape(); err != nil {
			return bad
		}
	}
	streams := map[string]int64{}
	total := 0
	for _, o := range rs.Observations {
		if err := o.validShape(); err != nil {
			return err
		}
		data, err := json.Marshal(o)
		if err != nil || len(data) > LibraryRecordMax {
			return Invalid("library_record_set_oversized")
		}
		total += len(data) + 1
		key := o.Case + "|" + o.ProcessRunID + "|" + o.Operation + "|" + itoa(o.Visit)
		if prev, ok := streams[key]; ok && o.Sequence <= prev {
			return Invalid("stage_order_invalid")
		}
		streams[key] = o.Sequence
	}
	if total > LibrarySamplesMax {
		return Invalid("library_record_set_oversized")
	}
	seenLeaf := map[string]bool{}
	for _, a := range rs.ArtifactObjects {
		if !libraryArtifactValid(a) || seenLeaf[a.Leaf] {
			return bad
		}
		seenLeaf[a.Leaf] = true
	}
	t := rs.Terminal
	if !t.Complete || t.Records != int64(len(rs.Observations)) || t.Objects != int64(len(rs.ArtifactObjects)) ||
		t.PayloadSHA256 != LibraryPayloadSHA256(rs.Observations) || t.RawInventorySHA256 != LibraryInventorySHA256(rs.ArtifactObjects) {
		return bad
	}
	return nil
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// BindInputs requires the set to name one frozen input bundle: its digest,
// run, executed builds and every observation's case and visit.
func (rs LibraryRecordSet) BindInputs(in LibraryInputs) error {
	if rs.InputsSHA256 != in.SHA256() || rs.Run != in.Run {
		return Invalid("stage_identity_invalid")
	}
	allowed := map[string]bool{}
	for _, b := range in.Builds {
		allowed[b.BinarySHA256] = true
	}
	for _, b := range rs.ExecutedBuilds {
		if !allowed[b] {
			return Invalid("stage_identity_invalid")
		}
	}
	for _, h := range rs.HostRecords {
		if h.Run != in.Run {
			return Invalid("stage_identity_invalid")
		}
	}
	for _, o := range rs.Observations {
		c, ok := in.Case(o.Case)
		if !ok || o.Visit < 1 || o.Visit > c.Visits {
			return Invalid("stage_identity_invalid")
		}
		if o.ProcessRunID != in.Run {
			return Invalid("stage_identity_invalid")
		}
	}
	return rs.validShape()
}

// DecodeLibraryRecordSet strictly decodes one complete Library record set.
func DecodeLibraryRecordSet(data []byte) (LibraryRecordSet, error) {
	var rs LibraryRecordSet
	if len(data) > LibrarySamplesMax {
		return rs, Invalid("library_record_set_oversized")
	}
	seen, err := scanLibraryObject(data, "library_record_set")
	if err != nil {
		return rs, err
	}
	if err := libraryKeysExact(seen, []string{"inputs_sha256", "run", "executed_builds", "host_records", "observations", "artifact_objects", "terminal"}, "library_record_set"); err != nil {
		return rs, err
	}
	type wire struct {
		InputsSHA256    string            `json:"inputs_sha256"`
		Run             string            `json:"run"`
		ExecutedBuilds  []string          `json:"executed_builds"`
		HostRecords     []json.RawMessage `json:"host_records"`
		Observations    []json.RawMessage `json:"observations"`
		ArtifactObjects []ArtifactRef     `json:"artifact_objects"`
		Terminal        LibraryTerminal   `json:"terminal"`
	}
	var w wire
	if err := libraryStrictUnmarshal(data, &w, "library_record_set"); err != nil {
		return rs, err
	}
	if err := closureDecode(seen["terminal"], &rs.Terminal, reflect.TypeFor[LibraryTerminal](), 65536, "library_record_set"); err != nil {
		return rs, err
	}
	if err := closureDecode(seen["artifact_objects"], &rs.ArtifactObjects, reflect.TypeFor[[]ArtifactRef](), LibrarySamplesMax, "library_record_set"); err != nil {
		return rs, err
	}
	rs.InputsSHA256, rs.Run, rs.ExecutedBuilds, rs.ArtifactObjects, rs.Terminal = w.InputsSHA256, w.Run, w.ExecutedBuilds, w.ArtifactObjects, w.Terminal
	if rs.ExecutedBuilds == nil || rs.ArtifactObjects == nil {
		return rs, Invalid("library_record_set_malformed")
	}
	for _, raw := range w.HostRecords {
		rec, err := DecodeRecord(raw)
		if err != nil {
			return rs, Invalid("library_record_set_malformed")
		}
		rs.HostRecords = append(rs.HostRecords, rec)
	}
	rs.Observations = []LibraryObservation{}
	for _, raw := range w.Observations {
		obs, err := DecodeLibraryObservation(raw)
		if err != nil {
			return rs, err
		}
		rs.Observations = append(rs.Observations, obs)
	}
	if err := rs.validShape(); err != nil {
		return rs, err
	}
	return rs, nil
}

// ---- Series Wanted diagnostic occurrence ---------------------------------
//
// The one producer-side codec for the canonical Wanted source occurrence the
// sole retainer consumes. Field order mirrors the retainer's structs exactly,
// so encoded bytes are byte-identical on both sides; golden-vector tests on
// each side pin the bytes. The retainer (deploy/dev/redact) cannot import
// this internal package, so its pre-existing validator stays the authority
// there and the golden vectors cross-prove compatibility.

const WantedProtocolSHA256 = "b54331361f743131a8da51da48a2e5a6d38362841715089f0edc7204340519c8"

var ErrWantedOccurrence = errors.New("benchprofile: wanted occurrence refused")

type WantedFailure struct {
	BoundaryID string `json:"boundary_id"`
	Stage      string `json:"stage"`
	Resource   string `json:"resource"`
	Emitter    string `json:"emitter"`
	Predicate  string `json:"predicate"`
	Check      string `json:"check"`
	Reason     string `json:"reason"`
}

type WantedSourceRecord struct {
	Failure      WantedFailure   `json:"failure"`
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

type WantedSourceResult struct {
	Schema         int64  `json:"schema"`
	Representation string `json:"representation"`
	AttemptID      string `json:"attempt_id"`
	Exit           int64  `json:"exit"`
	ExitKnown      bool   `json:"exit_known"`
	TimedOut       bool   `json:"timed_out"`
	TimeoutKnown   bool   `json:"timeout_known"`
	Completion     string `json:"completion"`
}

type WantedRelation struct {
	AuthorityRevision        string  `json:"authority_revision,omitempty"`
	CollectionRevision       string  `json:"collection_revision,omitempty"`
	CoverageRevision         string  `json:"coverage_revision,omitempty"`
	EpisodeID                string  `json:"episode_id,omitempty"`
	FileID                   string  `json:"file_id,omitempty"`
	Kind                     string  `json:"kind"`
	MappingRevision          string  `json:"mapping_revision,omitempty"`
	PartID                   string  `json:"part_id,omitempty"`
	ProjectionVersion        *uint32 `json:"projection_version,omitempty"`
	PublicationReceiptID     string  `json:"publication_receipt_id,omitempty"`
	PublicationReceiptSHA256 string  `json:"publication_receipt_sha256,omitempty"`
	QuerySHA256              string  `json:"query_sha256,omitempty"`
	QueryState               string  `json:"query_state,omitempty"`
	ResultSHA256             string  `json:"result_sha256,omitempty"`
	ResultState              string  `json:"result_state"`
	ScopeRevision            string  `json:"scope_revision,omitempty"`
	SelectedFileID           string  `json:"selected_file_id,omitempty"`
	SelectionID              string  `json:"selection_id,omitempty"`
	SelectionRevision        string  `json:"selection_revision,omitempty"`
	SlotID                   string  `json:"slot_id,omitempty"`
	TitleID                  string  `json:"title_id,omitempty"`
}

type WantedSourceOccurrence struct {
	SourceOrder  int64           `json:"source_order"`
	Source       json.RawMessage `json:"source"`
	Relation     json.RawMessage `json:"relation,omitempty"`
	SourceResult json.RawMessage `json:"source_result,omitempty"`
}

func wantedCanonical(data []byte, value any) bool {
	if !utf8.Valid(data) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	dec.UseNumber()
	if err := dec.Decode(value); err != nil {
		return false
	}
	rebuilt, err := json.Marshal(value)
	return err == nil && bytes.Equal(rebuilt, data)
}

func wantedIsDigest(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func wantedIsID(s string) bool {
	if s == "" || s == "0" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func ValidateWantedRelation(data []byte) bool {
	if len(data) == 0 || len(data) > 2048 {
		return false
	}
	var r WantedRelation
	if !wantedCanonical(data, &r) {
		return false
	}
	retained := r.ResultState == "retained"
	if r.ResultState != "unavailable" && !retained {
		return false
	}
	if retained {
		if !wantedIsDigest(r.ResultSHA256) {
			return false
		}
		r.ResultSHA256 = ""
	}
	switch r.Kind {
	case "acquisition":
	case "wanted_addressed":
		if retained || !wantedIsID(r.TitleID) || !wantedIsID(r.SlotID) {
			return false
		}
		r.TitleID, r.SlotID = "", ""
		if r.QueryState == "retained" {
			if !wantedIsDigest(r.QuerySHA256) {
				return false
			}
		} else if r.QueryState != "unavailable" {
			return false
		}
		r.QueryState, r.QuerySHA256 = "", ""
	case "wanted_snapshot":
		for _, f := range []*string{&r.AuthorityRevision, &r.CollectionRevision, &r.CoverageRevision, &r.MappingRevision, &r.ScopeRevision, &r.SlotID, &r.TitleID} {
			if !wantedIsID(*f) {
				return false
			}
			*f = ""
		}
		if r.ProjectionVersion == nil || *r.ProjectionVersion == 0 || !wantedIsDigest(r.QuerySHA256) {
			return false
		}
		r.ProjectionVersion, r.QuerySHA256 = nil, ""
	case "coverage_link":
		for _, f := range []*string{&r.EpisodeID, &r.FileID, &r.MappingRevision, &r.PartID, &r.PublicationReceiptID, &r.SelectedFileID, &r.SelectionID, &r.SelectionRevision, &r.SlotID, &r.TitleID} {
			if !wantedIsID(*f) {
				return false
			}
			*f = ""
		}
		if !wantedIsDigest(r.PublicationReceiptSHA256) {
			return false
		}
		r.PublicationReceiptSHA256 = ""
	default:
		return false
	}
	r.Kind, r.ResultState = "", ""
	return r == WantedRelation{}
}

func ValidateWantedSourceResult(data []byte, attempt string) bool {
	if len(data) == 0 || len(data) > 256 {
		return false
	}
	var view WantedSourceResult
	if !wantedCanonical(data, &view) {
		return false
	}
	if view.Schema != 1 || view.Representation != "inline" || view.AttemptID != attempt ||
		len(attempt) != 32 || attempt == strings.Repeat("0", 32) ||
		view.Exit < -1 || view.Exit > 255 ||
		view.Completion != "tree_quiescent" && view.Completion != "unknown" {
		return false
	}
	for _, c := range attempt {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// EncodeWantedOccurrence validates and canonically encodes one occurrence.
func EncodeWantedOccurrence(occ WantedSourceOccurrence) ([]byte, error) {
	data, err := json.Marshal(occ)
	if err != nil {
		return nil, err
	}
	if _, err := DecodeWantedOccurrence(data, WantedProtocolSHA256, wantedOccurrenceAttempt(occ)); err != nil {
		return nil, err
	}
	return data, nil
}

func wantedOccurrenceAttempt(occ WantedSourceOccurrence) string {
	var view WantedSourceResult
	if len(occ.SourceResult) != 0 && json.Unmarshal(occ.SourceResult, &view) == nil {
		return view.AttemptID
	}
	return strings.Repeat("a", 32)
}

// DecodeWantedOccurrence strictly decodes one occurrence under a held
// protocol. The Wanted protocol requires a relation; any other protocol
// refuses one. Boundary components must answer the boundary ID exactly.
func DecodeWantedOccurrence(data []byte, protocol, attempt string) (WantedSourceOccurrence, error) {
	var occ WantedSourceOccurrence
	if len(data) == 0 || len(data) > 2048 || !wantedCanonical(data, &occ) || occ.SourceOrder < 1 || occ.SourceOrder > 256 {
		return occ, ErrWantedOccurrence
	}
	var source WantedSourceRecord
	if !wantedCanonical(occ.Source, &source) {
		return occ, ErrWantedOccurrence
	}
	f := source.Failure
	parts := strings.Split(f.BoundaryID, ":")
	if len(parts) != 6 || parts[0] != "BC-WANTED" || parts[1] != f.Stage || parts[2] != f.Resource ||
		parts[3] != f.Emitter || parts[4] != f.Predicate || parts[5] != f.Check ||
		len(f.BoundaryID) > 128 || len(f.Reason) == 0 || len(f.Reason) > 64 ||
		len(source.Status) == 0 || len(source.Status) > 64 ||
		source.Observation < 0 || source.Observation > 10000000 ||
		source.Operation < 0 || source.Operation > 10000000 ||
		source.Completed < 0 || source.Completed > 10000000 ||
		source.Family == "" || source.Outcome == "" {
		return occ, ErrWantedOccurrence
	}
	for _, raw := range []json.RawMessage{source.OriginalExit, source.ProducerExit, source.SinkExit} {
		if string(raw) == `"unavailable"` {
			continue
		}
		var n int64
		if err := json.Unmarshal(raw, &n); err != nil || n < 0 || n > 255 {
			return occ, ErrWantedOccurrence
		}
	}
	if protocol == WantedProtocolSHA256 {
		if !ValidateWantedRelation(occ.Relation) {
			return occ, ErrWantedOccurrence
		}
	} else if len(occ.Relation) != 0 {
		return occ, ErrWantedOccurrence
	}
	if len(occ.SourceResult) != 0 && !ValidateWantedSourceResult(occ.SourceResult, attempt) {
		return occ, ErrWantedOccurrence
	}
	return occ, nil
}
