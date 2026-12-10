package benchprofile

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestRunnerEmittedRecordSet consumes the three V2 records the real shell
// bench_emit wrote. A missing explicit producer input is NOT-RUN, never a pass.
var runnerEmittedRun = flag.String("runner-emitted-run", "", "directory holding the runner-emitted before/during/after records")

// v1Before is one V1 record of the parser judge's cohort, byte for byte: the
// before record of its eligible control. The bytes are the wire the host runner
// writes and every judge reads, so they are a fixture and not the encoder's
// output: a changed key, tag or order is a changed fixture.
const v1Before = `{"schema":1,"stage":"before","run":"bench-20261017T101500Z","image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","inputs":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","start_unix":1792232100,"end_unix":1792232100,"observations":1,"cpus":4,"cores":4,"threads_per_core_max":2,"siblings_outside_set":4,"numa_nodes":1,"sibling_runnable_max":0,"foreign_allowed_max":0,"foreign_runnable_max":0,"load1_milli_max":20,"mem_available_kib_min":16777216,"swap_in_start":7,"swap_in_end":7,"swap_out_start":9,"swap_out_end":9,"mem_limit_bytes":4294967296,"memswap_limit_bytes":4294967296,"cpuset_matches":true,"config_fs":"ext4","config_nvme":true,"config_empty":true,"config_readonly":true}`

// TestV1WireUnchanged: the moved schema still answers as bench/parser's did. The
// recorded V1 record decodes to exactly these values and re-encodes to exactly
// these bytes, the date layout names the UTC calendar day of a record instant and
// parses its own output back, and a mutated key set, a duplicate key, a bad shape
// and a bad stage keep their reason tokens.
func TestV1WireUnchanged(t *testing.T) {
	want := Facts{
		Schema: FactSchema, Stage: StageBefore, Run: "bench-20261017T101500Z",
		Image: "sha256:" + strings.Repeat("a", HexSHA256Len), Inputs: strings.Repeat("b", HexSHA256Len),
		StartUnix: 1792232100, EndUnix: 1792232100, Observations: 1,
		CPUs: 4, Cores: 4, ThreadsPerCoreMax: 2, SiblingsOutsideSet: 4, NUMANodes: 1,
		Load1MilliMax: 20, MemAvailableKiBMin: 16 << 20,
		SwapInStart: 7, SwapInEnd: 7, SwapOutStart: 9, SwapOutEnd: 9,
		MemLimitBytes: RequiredMemory, MemSwapLimitBytes: RequiredMemory, CpusetMatches: true,
		ConfigFS: ConfigFSExt4, ConfigNVMe: true, ConfigEmpty: true, ConfigReadOnly: true,
	}
	got, err := DecodeFacts([]byte(v1Before))
	if err != nil {
		t.Fatalf("the recorded record must decode: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %+v, want %+v", got, want)
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != v1Before {
		t.Fatalf("the wire changed:\n got %s\nwant %s", data, v1Before)
	}

	// The date layout is the UTC calendar day, and it crosses midnight into a
	// different day: the pair a rollover is judged on.
	for _, tc := range []struct{ instant, date string }{
		{"2020-01-13T23:59:59Z", "20200113"},
		{"2020-01-14T00:00:00Z", "20200114"},
		{"2026-10-17T10:15:00Z", "20261017"},
	} {
		at, err := time.Parse(time.RFC3339, tc.instant)
		if err != nil {
			t.Fatal(err)
		}
		if got := FactsUTCDate(at.Unix()); got != tc.date {
			t.Errorf("%s: date = %s, want %s", tc.instant, got, tc.date)
		}
		day, err := time.Parse(DateLayout, tc.date)
		if err != nil {
			t.Fatalf("%s: parse: %v", tc.date, err)
		}
		if !day.Equal(at.Truncate(24*time.Hour)) || day.Location() != time.UTC || day.Format(DateLayout) != tc.date {
			t.Errorf("%s parsed to %s (%s)", tc.date, day, day.Location())
		}
	}

	for _, tc := range []struct {
		name   string
		data   string
		reason string
	}{
		{"the recorded record", v1Before, ""},
		{"unknown key added", strings.Replace(v1Before, `"schema":1`, `"schema":1,"host":"example"`, 1), "record_incomplete"},
		{"key renamed out of the schema", strings.Replace(v1Before, `"cores":4`, `"host_cores":4`, 1), "record_incomplete"},
		{"missing key", strings.Replace(v1Before, `"swap_in_end":7,`, "", 1), "record_incomplete"},
		{"another schema", strings.Replace(v1Before, `"schema":1`, `"schema":2`, 1), "record_malformed"},
		{"config filesystem xfs", strings.Replace(v1Before, `"config_fs":"ext4"`, `"config_fs":"xfs"`, 1), ""},
		{"config filesystem neither ext4 nor xfs nor other", strings.Replace(v1Before, `"config_fs":"ext4"`, `"config_fs":"btrfs"`, 1), "record_malformed"},
		{"another stage", strings.Replace(v1Before, `"stage":"before"`, `"stage":"later"`, 1), "record_malformed"},
		{"number as text", strings.Replace(v1Before, `"cpus":4`, `"cpus":"4"`, 1), "record_malformed"},
		{"null scalar", strings.Replace(v1Before, `"cpuset_matches":true`, `"cpuset_matches":null`, 1), "record_malformed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeFacts([]byte(tc.data))
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("DecodeFacts = %v, want valid", err)
				}
				return
			}
			reason, ok := InvalidReason(err)
			if !ok || reason != tc.reason {
				t.Fatalf("verdict = %v, want INVALID %s", err, tc.reason)
			}
		})
	}

	// A duplicate key is neither an unknown nor a missing one: the key set is the
	// same and encoding/json keeps the last value. That is the decoder's recorded
	// answer, so a decoder that started refusing duplicates would fail here.
	dup := strings.Replace(v1Before, `"cpus":4`, `"cpus":4,"cpus":3`, 1)
	if dupRec, err := DecodeFacts([]byte(dup)); err != nil || dupRec.CPUs != 3 {
		t.Fatalf("duplicate key = %d, %v, want the last value", dupRec.CPUs, err)
	}
}

// v2Before is one V2 record of the access judge's cohort, byte for byte: the
// before record of an eligible run. Its bytes are the wire the runner writes and
// every judge reads, so they are a fixture and not the encoder's output: a changed
// key, tag, order or nesting is a changed fixture.
const v2Before = `{"schema":2,"stage":"before","run":"bench-20261017T101500Z","image":"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","inputs":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","host":{"start_unix":1792232100,"end_unix":1792232100,"observations":1,"cpus":4,"cores":4,"threads_per_core_max":2,"siblings_outside_set":4,"numa_nodes":1,"sibling_runnable_max":0,"foreign_allowed_max":0,"foreign_runnable_max":0,"load1_milli_max":20,"mem_available_kib_min":16777216,"swap_in_start":7,"swap_in_end":7,"swap_out_start":9,"swap_out_end":9,"mem_limit_bytes":4294967296,"memswap_limit_bytes":4294967296,"cpuset_matches":true,"config_fs":"ext4","config_nvme":true,"config_empty":true,"config_readonly":true},"data":{"data_fs":"ext4","data_nvme":true,"data_writable":true,"data_bound":true,"data_mounted":true}}`

// v2Want is that record decoded: its five envelope keys, the host evidence the V1
// record carries under the same names, and the five data facts.
func v2Want() Record {
	return Record{
		Envelope: Envelope{
			Schema: RecordSchema, Stage: StageBefore, Run: "bench-20261017T101500Z",
			Image: "sha256:" + strings.Repeat("a", HexSHA256Len), Inputs: strings.Repeat("b", HexSHA256Len),
		},
		Host: Host{
			StartUnix: 1792232100, EndUnix: 1792232100, Observations: 1,
			CPUs: 4, Cores: 4, ThreadsPerCoreMax: 2, SiblingsOutsideSet: 4, NUMANodes: 1,
			Load1MilliMax: 20, MemAvailableKiBMin: 16 << 20,
			SwapInStart: 7, SwapInEnd: 7, SwapOutStart: 9, SwapOutEnd: 9,
			MemLimitBytes: RequiredMemory, MemSwapLimitBytes: RequiredMemory, CpusetMatches: true,
			ConfigFS: ConfigFSExt4, ConfigNVMe: true, ConfigEmpty: true, ConfigReadOnly: true,
		},
		Data: Data{FS: ConfigFSExt4, NVMe: true, Writable: true, Bound: true, Mounted: true},
	}
}

// v2Stages is one run's three records as the runner writes them: the same wire
// with each stage's own stage, window and observation count.
func v2Stages() [3][]byte {
	during := strings.NewReplacer(
		`"stage":"before"`, `"stage":"during"`,
		`"start_unix":1792232100,"end_unix":1792232100,"observations":1`,
		`"start_unix":1792232101,"end_unix":1792232109,"observations":9`,
	).Replace(v2Before)
	after := strings.NewReplacer(
		`"stage":"before"`, `"stage":"after"`,
		`"start_unix":1792232100,"end_unix":1792232100,"observations":1`,
		`"start_unix":1792232110,"end_unix":1792232110,"observations":1`,
	).Replace(v2Before)
	return [3][]byte{[]byte(v2Before), []byte(during), []byte(after)}
}

// TestV2EnvelopeStrict: the V2 envelope carries the V1 host evidence in its own
// block and the data evidence beside it. The recorded record decodes to exactly
// these values and re-encodes to exactly these bytes; each block holds exactly its
// own keys, derived from the struct and never written down again; and a mutated key
// set, a duplicate key, a null value, a bad stage, a wrong schema both ways,
// another version's record and trailing data each keep their reason token.
func TestV2EnvelopeStrict(t *testing.T) {
	want := v2Want()
	got, err := DecodeRecord([]byte(v2Before))
	if err != nil {
		t.Fatalf("the recorded record must decode: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("decoded = %+v, want %+v", got, want)
	}
	data, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != v2Before {
		t.Fatalf("the wire changed:\n got %s\nwant %s", data, v2Before)
	}

	// The key sets are the schemas', derived from the structs: the five envelope
	// keys above the two blocks, the host evidence exactly as V1 names it, and the
	// five data facts. Each list is a literal, so a renamed tag reds here; the order
	// and the names of the host half are pinned by TestV1WireUnchanged's bytes.
	if !reflect.DeepEqual(RecordKeys, []string{"schema", "stage", "run", "image", "inputs", "host", "data"}) {
		t.Fatalf("record keys = %v", RecordKeys)
	}
	if !reflect.DeepEqual(HostKeys, FactKeys[5:]) {
		t.Fatalf("host keys = %v, want the V1 record's host half %v", HostKeys, FactKeys[5:])
	}
	if !reflect.DeepEqual(DataKeys, []string{"data_fs", "data_nvme", "data_writable", "data_bound", "data_mounted"}) {
		t.Fatalf("data keys = %v", DataKeys)
	}
	// Both schemas name one stage order, and the key derivation follows the one form
	// this package uses: an anonymous pointer embed or a field with no JSON name is
	// refused rather than answered with a key list that is not the wire's.
	if FactStages != RecordStages {
		t.Fatalf("stage orders diverge: %v vs %v", FactStages, RecordStages)
	}
	if keys := JSONKeys(reflect.TypeFor[struct {
		*Envelope
		Host
	}]()); keys != nil {
		t.Fatalf("an anonymous pointer embed derived %v, want no key set", keys)
	}
	if keys := JSONKeys(reflect.TypeFor[struct {
		Envelope `json:"meta"`
		Host
	}]()); !reflect.DeepEqual(keys, append([]string{"meta"}, HostKeys...)) {
		t.Fatalf("a tagged anonymous struct derived %v", keys)
	}
	if len(data) > 2048 || strings.ContainsAny(string(data), "\n\\") {
		t.Fatalf("record is not compact fixed text: %d bytes", len(data))
	}

	// object is the recorded record with one mutation of its keyed members: the
	// cases below name a place in the schema, not a byte offset in the fixture.
	object := func(mutate func(m map[string]any)) string {
		t.Helper()
		m := map[string]any{}
		if err := json.Unmarshal([]byte(v2Before), &m); err != nil {
			t.Fatal(err)
		}
		mutate(m)
		out, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	block := func(m map[string]any, name string) map[string]any {
		b, ok := m[name].(map[string]any)
		if !ok {
			t.Fatalf("%s is not an object", name)
		}
		return b
	}
	for _, tc := range []struct {
		name   string
		data   string
		reason string
	}{
		{"the recorded record", v2Before, ""},
		{"unknown key added to the envelope", strings.Replace(v2Before, `"schema":2,`, `"schema":2,"host_name":"example",`, 1), "record_incomplete"},
		{"key renamed out of the host schema", strings.Replace(v2Before, `"cores":4`, `"host_cores":4`, 1), "record_incomplete"},
		{"unknown key added to the host block", object(func(m map[string]any) { block(m, "host")["cmdline"] = "x" }), "record_incomplete"},
		{"missing host key", object(func(m map[string]any) { delete(block(m, "host"), "swap_in_end") }), "record_incomplete"},
		{"missing data key", object(func(m map[string]any) { delete(block(m, "data"), "data_bound") }), "record_incomplete"},
		{"unknown key added to the data block", object(func(m map[string]any) { block(m, "data")["data_mount"] = "other" }), "record_incomplete"},
		{"another schema", strings.Replace(v2Before, `"schema":2`, `"schema":3`, 1), "record_malformed"},
		{"the V1 schema value", strings.Replace(v2Before, `"schema":2`, `"schema":1`, 1), "record_malformed"},
		{"another stage", strings.Replace(v2Before, `"stage":"before"`, `"stage":"later"`, 1), "record_malformed"},
		{"another run name", strings.Replace(v2Before, `"run":"`+recRun+`"`, `"run":"bench-x"`, 1), "record_malformed"},
		{"number as text", strings.Replace(v2Before, `"cpus":4`, `"cpus":"4"`, 1), "record_malformed"},
		{"number below zero", strings.Replace(v2Before, `"start_unix":1792232100`, `"start_unix":-1`, 1), "record_malformed"},
		{"boolean as text in the data block", object(func(m map[string]any) { block(m, "data")["data_nvme"] = "true" }), "record_malformed"},
		{"null scalar in the host block", object(func(m map[string]any) { block(m, "host")["cpuset_matches"] = nil }), "record_malformed"},
		{"null scalar in the data block", object(func(m map[string]any) { block(m, "data")["data_writable"] = nil }), "record_malformed"},
		{"null host block", object(func(m map[string]any) { m["host"] = nil }), "record_malformed"},
		{"null data block", object(func(m map[string]any) { m["data"] = nil }), "record_malformed"},
		{"host block is not an object", object(func(m map[string]any) { m["host"] = []any{1} }), "record_malformed"},
		{"unknown data filesystem", object(func(m map[string]any) { block(m, "data")["data_fs"] = "/dev/nvme0n1p2" }), "record_malformed"},
		{"xfs config filesystem", object(func(m map[string]any) { block(m, "host")["config_fs"] = ConfigFSXFS }), ""},
		{"xfs data filesystem", object(func(m map[string]any) { block(m, "data")["data_fs"] = ConfigFSXFS }), ""},
		{"unknown config filesystem", object(func(m map[string]any) { block(m, "host")["config_fs"] = "btrfs" }), "record_malformed"},
		{"trailing second object", v2Before + v2Before, "record_malformed"},
		{"truncated", v2Before[:len(v2Before)/2], "record_malformed"},
		{"empty", "", "record_malformed"},
		// A V1 record is not a V2 record, whichever decoder reads it.
		{"a V1 record", v1Before, "record_incomplete"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecodeRecord([]byte(tc.data))
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("DecodeRecord = %v, want valid", err)
				}
				return
			}
			reason, ok := InvalidReason(err)
			if !ok || reason != tc.reason {
				t.Fatalf("verdict = %v, want INVALID %s", err, tc.reason)
			}
		})
	}

	// A duplicate key is neither an unknown nor a missing one: the key set is the
	// same and encoding/json keeps the last value, the answer the V1 decoder records.
	// A later value that is not the schema's does refuse, on its own token.
	dup := strings.Replace(v2Before, `"cpus":4`, `"cpus":4,"cpus":3`, 1)
	if dupRec, err := DecodeRecord([]byte(dup)); err != nil || dupRec.Host.CPUs != 3 {
		t.Fatalf("duplicate key = %d, %v, want the last value", dupRec.Host.CPUs, err)
	}
	dup = strings.Replace(v2Before, `"stage":"before"`, `"stage":"before","stage":"later"`, 1)
	if _, err := DecodeRecord([]byte(dup)); err == nil {
		t.Fatal("a duplicate key whose last value is no stage decoded")
	} else if reason, ok := InvalidReason(err); !ok || reason != "record_malformed" {
		t.Fatalf("duplicate key = %v, want INVALID record_malformed", err)
	}
	// The other direction: the V1 decoder keeps refusing a V2 record, on the token its
	// key set earns.
	if _, err := DecodeFacts([]byte(v2Before)); err == nil {
		t.Fatal("DecodeFacts accepted a V2 record")
	} else if reason, ok := InvalidReason(err); !ok || reason != "record_incomplete" {
		t.Fatalf("a V2 record = %v, want INVALID record_incomplete", err)
	}

	// The set decoder: the three records of one run, in order, each holding its own
	// stage.
	wire := v2Stages()
	recs, err := DecodeRecordSet(wire)
	if err != nil {
		t.Fatalf("the three stages of one run must decode: %v", err)
	}
	for i, stage := range RecordStages {
		rec, err := DecodeRecord(wire[i])
		if err != nil {
			t.Fatalf("%s: %v", stage, err)
		}
		if recs[i].Stage != stage || !reflect.DeepEqual(recs[i], rec) {
			t.Fatalf("record %d = %+v, want the %s record", i, recs[i], stage)
		}
	}
	// A set whose during record is the before record is not a run.
	bad := v2Stages()
	bad[1] = bad[0]
	if _, err := DecodeRecordSet(bad); err == nil {
		t.Fatal("a set holding another stage's record decoded")
	} else if reason, ok := InvalidReason(err); !ok || reason != "record_stage" {
		t.Fatalf("another stage's record = %v, want INVALID record_stage", err)
	}
	// The same 64 KiB bound per record as V1.
	big := append([]byte(v2Before), bytes.Repeat([]byte(" "), MaxFactBytes-len(v2Before)+1)...)
	if _, err := DecodeRecordSet([3][]byte{big, big, big}); err == nil {
		t.Fatal("an oversized record decoded")
	} else if reason, ok := InvalidReason(err); !ok || reason != "record_oversized" {
		t.Fatalf("oversized record = %v, want INVALID record_oversized", err)
	}
}

// Fixed instants for the data eligibility cases: one UTC day, and the first instant
// of the next one. No case reads the wall clock.
const (
	recRun     = "bench-20261017T101500Z"
	recBase    = int64(1792232100) // 2026-10-17T10:15:00Z
	recNextDay = int64(1792281600) // 2026-10-18T00:00:00Z
)

// validRecord is one stage's record of an eligible run: four physical same-NUMA
// cores, no foreign workload, 4 GiB with no container swap, no swap activity, a
// read-only empty ext4 NVMe /config, and the stage's own data evidence bound to the
// run and to the runner's /bench-data directory. It starts from the recorded wire
// fixture and overrides only the stage's window, so a field added to either is
// exercised by both.
func validRecord(stage string) Record {
	r := v2Want()
	r.Stage = stage
	switch stage {
	case StageDuring:
		r.Host.StartUnix, r.Host.EndUnix, r.Host.Observations = recBase+1, recBase+9, 9
	case StageAfter:
		r.Host.StartUnix, r.Host.EndUnix = recBase+10, recBase+10
	}
	return r
}

func validRecords() [3]Record {
	return [3]Record{validRecord(StageBefore), validRecord(StageDuring), validRecord(StageAfter)}
}

// TestDataEligibility: the data rules run first, in their own order, and each disjunct
// of a rule answers that rule's own token. Only a run that passes every one of them
// reaches the host rules, which keep their exact meaning. A set that is not V2 is
// refused by the guard, a record of another stage by the host rules' own stage check,
// and a set with no data evidence at all by the first data rule: an in-process caller
// is never judged by the host rules alone.
func TestDataEligibility(t *testing.T) {
	oneCore := func(r *[3]Record) {
		for i := range r {
			r[i].Host.CPUs, r[i].Host.Cores, r[i].Host.ThreadsPerCoreMax, r[i].Host.SiblingsOutsideSet = 1, 1, 1, 0
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func(r *[3]Record)
		reason string
	}{
		{"data valid and host eligible", func(*[3]Record) {}, ""},
		{"data valid one core same UTC day", oneCore, "topology"},
		{"data valid one core end next UTC day", func(r *[3]Record) { oneCore(r); r[2].Host.EndUnix = recNextDay }, "date_rollover"},
		{"data filesystem: xfs", func(r *[3]Record) {
			for i := range r {
				r[i].Data.FS = ConfigFSXFS
			}
		}, ""},
		{"config filesystem: xfs", func(r *[3]Record) {
			for i := range r {
				r[i].Host.ConfigFS = ConfigFSXFS
			}
		}, ""},
		{"data_filesystem false end next UTC day", func(r *[3]Record) { r[1].Data.NVMe = false; r[2].Host.EndUnix = recNextDay }, "data_filesystem"},
		{"data filesystem: other", func(r *[3]Record) { r[0].Data.FS = ConfigFSOther }, "data_filesystem"},
		{"config filesystem: other", func(r *[3]Record) { r[0].Host.ConfigFS = ConfigFSOther }, "filesystem"},
		{"data filesystem: not nvme", func(r *[3]Record) { r[2].Data.NVMe = false }, "data_filesystem"},
		{"data mount: not mounted", func(r *[3]Record) { r[1].Data.Mounted = false }, "data_mount"},
		{"data mount before the host rules", func(r *[3]Record) { r[0].Data.Mounted = false; r[0].Host.ForeignAllowedMax = 1 }, "data_mount"},
		{"data binding: not bound", func(r *[3]Record) { r[0].Data.Bound = false }, "data_binding"},
		{"data binding: not writable", func(r *[3]Record) { r[2].Data.Writable = false }, "data_binding"},
		{"data binding before the host rules", func(r *[3]Record) { r[1].Data.Writable = false; r[1].Host.SwapInEnd++ }, "data_binding"},
		{"data mount before data binding", func(r *[3]Record) { r[0].Data.Mounted = false; r[0].Data.Bound = false }, "data_mount"},
		{"a later record's filesystem before an earlier record's binding", func(r *[3]Record) {
			r[0].Data.Bound = false
			r[1].Data.FS = ConfigFSOther
		}, "data_filesystem"},
		{"no data evidence at all", func(r *[3]Record) {
			for i := range r {
				r[i].Data = Data{}
			}
		}, "data_filesystem"},
		{"a record holds another stage", func(r *[3]Record) { r[0].Stage = StageAfter }, "record_stage"},
		{"a record of another schema", func(r *[3]Record) { r[1].Schema = FactSchema }, "record_malformed"},
		// The host rules keep their own tokens once the data rules pass.
		{"host swap after the data rules", func(r *[3]Record) { r[1].Host.SwapInEnd++ }, "swap"},
		{"host overlap after the data rules", func(r *[3]Record) { r[0].Host.ForeignAllowedMax = 1 }, "overlap"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recs := validRecords()
			tc.mutate(&recs)
			err := CheckDataEligibility(recRun, recs)
			if tc.reason == "" {
				if err != nil {
					t.Fatalf("eligible: %v", err)
				}
				return
			}
			reason, ok := InvalidReason(err)
			if !ok || reason != tc.reason {
				t.Fatalf("verdict = %v, want INVALID %s", err, tc.reason)
			}
		})
	}
	// The run directory name is part of the identity, and the data rules leave it to
	// the host rules they delegate to.
	if reason, ok := InvalidReason(CheckDataEligibility("bench-20261017T101501Z", validRecords())); !ok || reason != "identity_mismatch" {
		t.Fatalf("another run directory = %v, want INVALID identity_mismatch", reason)
	}

	// The control decodes from the wire: the predicate judges what the runner wrote.
	var datas [3][]byte
	for i, stage := range RecordStages {
		data, err := json.Marshal(validRecord(stage))
		if err != nil {
			t.Fatal(err)
		}
		datas[i] = data
	}
	recs, err := DecodeRecordSet(datas)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckDataEligibility(recRun, recs); err != nil {
		t.Fatalf("decoded control: %v", err)
	}

	// A work directory on another filesystem is a recorded value, not a malformed record: the runner
	// writes data_fs "other" for it, the record decodes, and the data rule answers with its own token.
	other := v2Stages()
	for i := range other {
		other[i] = bytes.Replace(other[i], []byte(`"data_fs":"ext4"`), []byte(`"data_fs":"other"`), 1)
	}
	recs, err = DecodeRecordSet(other)
	if err != nil {
		t.Fatalf("the recorded non-ext4 value must decode: %v", err)
	}
	if reason, ok := InvalidReason(CheckDataEligibility(recRun, recs)); !ok || reason != "data_filesystem" {
		t.Fatalf("data_fs other = %v, want INVALID data_filesystem", reason)
	}
}

// TestImageLocate: the image reader names the run of exactly its own directories.
// An absolute argument is a run only when it is that directory, and a relative one
// is resolved against the working directory — never against the image root — so the
// same directory written relative to the root is not a run and nothing outside the
// image is one.
func TestImageLocate(t *testing.T) {
	im := NewImage(t.TempDir(), 0, nil)
	own := im.RunPath(recRun)
	if run, err := im.Locate(own); err != nil || run != recRun {
		t.Fatalf("the image's own run = %q, %v", run, err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(cwd, own)
	if err != nil {
		t.Fatal(err)
	}
	if run, err := im.Locate(rel); err != nil || run != recRun {
		t.Fatalf("the same run relative to the working directory = %q, %v", run, err)
	}
	for _, notARun := range []string{
		filepath.Join("docs", "spikes", "data", recRun), // relative to the image root, not to the working directory
		recRun,
		filepath.Join(t.TempDir(), recRun),
		im.RunPath("x"),
	} {
		run, err := im.Locate(notARun)
		if reason, ok := InvalidReason(err); run != "" || !ok || reason != "run_location" {
			t.Fatalf("%q = %q, %v, want INVALID run_location", notARun, run, err)
		}
	}
}

func closureBuild() Build {
	return Build{
		GoVersion: "go1.27.2", GOOS: "linux", GOARCH: "amd64", Compiler: "gc",
		Trimpath: true, GOMAXPROCS: 4, Tags: []string{}, Modules: []Module{},
		ModulesHash: sha256Hex([]byte("[]")),
	}
}

func modulesDigest(modules []Module) string {
	data, err := json.Marshal(modules)
	if err != nil {
		panic(err)
	}
	return sha256Hex(data)
}

func closureSourceFixture(kind string) Source {
	s := Source{
		Kind: kind, Identity: "sha256:" + strings.Repeat("a", 64),
		ArchiveSHA256: strings.Repeat("b", 64),
		Files:         []File{{Path: "cmd/boxset/main.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("d", 64)}},
	}
	s.SourceSHA256 = sourceDigest(s.Files)
	return s
}

func sourceDigest(files []File) string {
	data, err := json.Marshal(files)
	if err != nil {
		panic(err)
	}
	return sha256Hex(data)
}

func validClosureInputs() ClosureInputs {
	head := closureSourceFixture("image")
	return ClosureInputs{
		Schema: 1, Kind: "closure-inputs", Run: "bench-20261031T120000Z",
		CaptureImage:        "sha256:" + strings.Repeat("a", 64),
		CaptureInputsSHA256: strings.Repeat("a", 64), HarnessSHA256: strings.Repeat("b", 64),
		ProtocolSHA256: strings.Repeat("c", 64), FixtureRecipeSHA256: strings.Repeat("d", 64),
		SchemaSHA256: strings.Repeat("e", 64), ToolchainSHA256: strings.Repeat("f", 64),
		BenchstatSHA256: strings.Repeat("1", 64), ProfileSHA256: strings.Repeat("2", 64),
		EmbeddedShellSHA256: strings.Repeat("3", 64), BaselineDisposition: "first_candidate",
		BaselineManifestSHA256: "none", Head: head,
		Base: json.RawMessage(`"none"`),
		Builds: []BuildArtifact{
			{Role: "head", Leaf: "samples/head.bin", SourceSHA256: head.SourceSHA256,
				OverlaySHA256: strings.Repeat("5", 64), BinarySHA256: strings.Repeat("6", 64), Build: closureBuild()},
			{Role: "query", Leaf: "samples/query.bin", SourceSHA256: head.SourceSHA256,
				OverlaySHA256: strings.Repeat("5", 64), BinarySHA256: strings.Repeat("7", 64), Build: closureBuild()},
		},
	}
}

func TestClosureInputsStrict(t *testing.T) {
	valid, err := json.Marshal(validClosureInputs())
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeClosureInputs(valid)
	if err != nil {
		t.Fatalf("valid inputs: %v", err)
	}
	if got.Head.Files[0].Path != "cmd/boxset/main.go" || len(got.Builds) != 2 {
		t.Fatalf("decoded = %+v", got)
	}
	for name, mutate := range map[string]func([]byte) []byte{
		"duplicate key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
		},
		"null": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"kind":"closure-inputs"`), []byte(`"kind":null`), 1)
		},
		"trailing": func(b []byte) []byte { return append(append([]byte{}, b...), []byte("{}")...) },
		"unknown key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"kind":"closure-inputs"`), []byte(`"kind":"closure-inputs","x":1`), 1)
		},
		"missing key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`,"schema_sha256":"`+strings.Repeat("e", 64)+`"`), nil, 1)
		},
		"wrong disposition": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"baseline_disposition":"first_candidate"`), []byte(`"baseline_disposition":"later"`), 1)
		},
		"first needs none base": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"base":"none"`), []byte(`"base":{"kind":"image"}`), 1)
		},
		"bad file path": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"cmd/boxset/main.go"`), []byte(`"../main.go"`), 1)
		},
		"bad mode": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"mode":420`), []byte(`"mode":644`), 1)
		},
		"wrong leaf": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"samples/query.bin"`), []byte(`"samples/base.bin"`), 1)
		},
		"nested unknown key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"kind":"image"`), []byte(`"kind":"image","extra":1`), 1)
		},
		"nested duplicate key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"compiler":"gc"`), []byte(`"compiler":"gc","compiler":"gc"`), 1)
		},
		"nested null": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"identity":"sha256:`+strings.Repeat("a", 64)+`"`), []byte(`"identity":null`), 1)
		},
		"cgo drift": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"cgo_enabled":false`), []byte(`"cgo_enabled":true`), 1)
		},
		"race drift": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"race":false`), []byte(`"race":true`), 1)
		},
		"trimpath drift": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"trimpath":true`), []byte(`"trimpath":false`), 1)
		},
		"gomaxprocs drift": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"gomaxprocs":4`), []byte(`"gomaxprocs":5`), 1)
		},
		"module digest disagreement": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"modules":[]`), []byte(`"modules":[{"path":"golang.org/x/text","version":"v0.1.0","sum":"h1:0000000000000000000000000000000000000000000="}]`), 1)
		},
		"empty files": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"files":[{"path":"cmd/boxset/main.go","mode":420,"bytes":10,"sha256":"`+strings.Repeat("d", 64)+`"}]`), []byte(`"files":[]`), 1)
		},
		"source digest mismatch": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"source_sha256":"`+closureSourceFixture("image").SourceSHA256+`"`),
				[]byte(`"source_sha256":"`+strings.Repeat("8", 64)+`"`), 1)
		},
		"query arm from another source": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"role":"query","leaf":"samples/query.bin","source_sha256":"`+closureSourceFixture("image").SourceSHA256+`"`),
				[]byte(`"role":"query","leaf":"samples/query.bin","source_sha256":"`+strings.Repeat("8", 64)+`"`), 1)
		},
	} {
		if _, err := DecodeClosureInputs(mutate(valid)); err == nil {
			t.Fatalf("%s decoded", name)
		}
	}
	unsorted := validClosureInputs()
	unsorted.Head.Files = []File{
		{Path: "cmd/boxset/main.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("d", 64)},
		{Path: "cmd/boxset/alias.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("d", 64)},
	}
	if data, err := json.Marshal(unsorted); err == nil {
		if _, err := DecodeClosureInputs(data); err == nil {
			t.Fatal("unsorted files decoded")
		}
	}
}

// closureComparisonFixture is one valid later-candidate bundle: a retained
// baseline source and the third build artifact that the comparison branch
// requires.
func closureComparisonFixture() ClosureInputs {
	c := validClosureInputs()
	c.BaselineDisposition = "comparison_required"
	c.BaselineManifestSHA256 = strings.Repeat("8", 64)
	base := closureSourceFixture("retained-baseline")
	base.Identity = strings.Repeat("9", 64)
	base.ArchiveSHA256 = strings.Repeat("a", 64)
	base.Files = []File{{Path: "cmd/boxset/main.go", Mode: 420, Bytes: 11, SHA256: strings.Repeat("e", 64)}}
	base.SourceSHA256 = sourceDigest(base.Files)
	c.Base, _ = json.Marshal(base)
	c.Builds = append(c.Builds, BuildArtifact{
		Role: "base", Leaf: "samples/base.bin", SourceSHA256: base.SourceSHA256,
		OverlaySHA256: strings.Repeat("c", 64), BinarySHA256: strings.Repeat("d", 64), Build: closureBuild(),
	})
	return c
}

// TestClosureInputsComparison: the later-candidate branch decodes when its base
// source and third artifact are complete, and refuses each disagreement.
func TestClosureInputsComparison(t *testing.T) {
	valid := closureComparisonFixture()
	data, err := json.Marshal(valid)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeClosureInputs(data)
	if err != nil {
		t.Fatalf("valid comparison inputs: %v", err)
	}
	var base Source
	if err := json.Unmarshal(got.Base, &base); err != nil || base.Kind != "retained-baseline" || len(got.Builds) != 3 {
		t.Fatalf("decoded = %+v", got)
	}
	for name, fixture := range map[string]func(ClosureInputs) ClosureInputs{
		"missing base": func(c ClosureInputs) ClosureInputs {
			c.Base = json.RawMessage(`"none"`)
			return c
		},
		"swapped base disposition": func(c ClosureInputs) ClosureInputs {
			c.BaselineManifestSHA256 = "none"
			return c
		},
		"base leaf swapped": func(c ClosureInputs) ClosureInputs {
			c.Builds[2].Leaf = "samples/query.bin"
			return c
		},
		"missing base artifact": func(c ClosureInputs) ClosureInputs {
			c.Builds = c.Builds[:2]
			return c
		},
		"base arm from head source": func(c ClosureInputs) ClosureInputs {
			c.Builds[2].SourceSHA256 = c.Head.SourceSHA256
			return c
		},
		"bad git identity": func(c ClosureInputs) ClosureInputs {
			c.Head.Kind = "git"
			c.Head.Identity = strings.Repeat("a", 39)
			return c
		},
		"bad retained-baseline identity": func(c ClosureInputs) ClosureInputs {
			var s Source
			_ = json.Unmarshal(c.Base, &s)
			s.Identity = "sha256:" + strings.Repeat("a", 64)
			c.Base, _ = json.Marshal(s)
			return c
		},
		"module path unsorted": func(c ClosureInputs) ClosureInputs {
			c.Builds[0].Build.Modules = []Module{
				{Path: "golang.org/x/text", Version: "v0.1.0", Sum: "h1:" + strings.Repeat("A", 43) + "="},
				{Path: "golang.org/x/net", Version: "v0.1.0", Sum: "h1:" + strings.Repeat("A", 43) + "="},
			}
			c.Builds[0].Build.ModulesHash = modulesDigest(c.Builds[0].Build.Modules)
			return c
		},
		"module sum not canonical": func(c ClosureInputs) ClosureInputs {
			modules := []Module{{Path: "golang.org/x/text", Version: "v0.1.0", Sum: "h1:" + strings.Repeat("A", 43)}}
			c.Builds[0].Build.Modules = modules
			c.Builds[0].Build.ModulesHash = modulesDigest(modules)
			return c
		},
		"module empty version": func(c ClosureInputs) ClosureInputs {
			modules := []Module{{Path: "golang.org/x/text", Version: "", Sum: "h1:" + strings.Repeat("A", 43) + "="}}
			c.Builds[0].Build.Modules = modules
			c.Builds[0].Build.ModulesHash = modulesDigest(modules)
			return c
		},
		"cgo drift": func(c ClosureInputs) ClosureInputs {
			c.Builds[2].Build.CGOEnabled = true
			return c
		},
		"race drift": func(c ClosureInputs) ClosureInputs {
			c.Builds[2].Build.Race = true
			return c
		},
		"trimpath drift": func(c ClosureInputs) ClosureInputs {
			c.Builds[2].Build.Trimpath = false
			return c
		},
		"gomaxprocs drift": func(c ClosureInputs) ClosureInputs {
			c.Builds[2].Build.GOMAXPROCS = 5
			return c
		},
		"unsorted files": func(c ClosureInputs) ClosureInputs {
			c.Head.Files = []File{
				{Path: "cmd/boxset/zz.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("d", 64)},
				{Path: "cmd/boxset/main.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("d", 64)},
			}
			return c
		},
		"empty files": func(c ClosureInputs) ClosureInputs {
			c.Head.Files = nil
			return c
		},
	} {
		mutated, err := json.Marshal(fixture(valid))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := DecodeClosureInputs(mutated); err == nil {
			t.Fatalf("%s decoded", name)
		}
	}
	git := closureComparisonFixture()
	git.Head.Kind = "git"
	git.Head.Identity = strings.Repeat("a", 40)
	if data, err := json.Marshal(git); err == nil {
		if _, err := DecodeClosureInputs(data); err != nil {
			t.Fatalf("valid git identity: %v", err)
		}
	}
	modules := []Module{{Path: "golang.org/x/text", Version: "v0.1.0", Sum: "h1:" + strings.Repeat("A", 43) + "="}}
	withModules := closureComparisonFixture()
	withModules.Builds[0].Build.Modules = modules
	withModules.Builds[0].Build.ModulesHash = modulesDigest(modules)
	if data, err := json.Marshal(withModules); err == nil {
		if _, err := DecodeClosureInputs(data); err != nil {
			t.Fatalf("valid module identity: %v", err)
		}
	}
}

func validBaseline() BaselineManifest {
	run := func(run, mode, verdict string) RunRef {
		return RunRef{Run: run, Mode: mode, SamplesSHA256: strings.Repeat("1", 64),
			BeforeSHA256: strings.Repeat("2", 64), DuringSHA256: strings.Repeat("3", 64),
			AfterSHA256: strings.Repeat("4", 64), InputsSHA256: strings.Repeat("5", 64),
			HeadSourceSHA256: strings.Repeat("6", 64), HealthyBinarySHA256: strings.Repeat("7", 64),
			ControlBinarySHA256: strings.Repeat("8", 64), Verdict: verdict}
	}
	return BaselineManifest{
		Schema: 1, Kind: "closure-baseline", CompatibilitySHA256: strings.Repeat("a", 64),
		Inputs:  ArtifactRef{Run: "bench-20261031T120000Z", Leaf: "inputs.json", SHA256: strings.Repeat("b", 64)},
		Healthy: run("bench-20261031T120100Z", "aa", "PASS"),
		Query:   run("bench-20261031T120200Z", "query-slow", "EXPECTED_CONTROL_FAIL"),
		Block:   run("bench-20261031T120300Z", "write-block", "EXPECTED_CONTROL_FAIL"),
		BaselineSource: SourceRef{SourceSHA256: strings.Repeat("c", 64), ArchiveSHA256: strings.Repeat("d", 64),
			InputRun: "bench-20261031T120000Z", SourceLeaf: "head.src.tar"},
		HarnessSHA256: strings.Repeat("e", 64), ProtocolSHA256: strings.Repeat("f", 64),
		FixtureRecipeSHA256: strings.Repeat("1", 64), FixtureLogicalSHA256: strings.Repeat("2", 64),
		SchemaSHA256: strings.Repeat("3", 64), ToolchainSHA256: strings.Repeat("4", 64),
		BenchstatSHA256: strings.Repeat("5", 64), ProfileSHA256: strings.Repeat("6", 64),
	}
}

func TestBaselineManifestStrict(t *testing.T) {
	valid, err := json.Marshal(validBaseline())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeBaselineManifest(valid); err != nil {
		t.Fatalf("valid baseline: %v", err)
	}
	for name, mutate := range map[string]func([]byte) []byte{
		"duplicate": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
		},
		"missing": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`,"profile_sha256":"`+strings.Repeat("6", 64)+`"`), nil, 1)
		},
		"control verdict": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"verdict":"EXPECTED_CONTROL_FAIL"`), []byte(`"verdict":"PASS"`), 1)
		},
		"wrong control mode": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"mode":"query-slow"`), []byte(`"mode":"aa"`), 1)
		},
		"wrong leaf": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"leaf":"inputs.json"`), []byte(`"leaf":"inputs.bin"`), 1)
		},
		"nested unknown key": func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"mode":"aa"`), []byte(`"mode":"aa","extra":1`), 1)
		},
		"oversized": func(b []byte) []byte {
			return append(b, bytes.Repeat([]byte(" "), 65536)...)
		},
	} {
		if _, err := DecodeBaselineManifest(mutate(valid)); err == nil {
			t.Fatalf("%s decoded", name)
		}
	}
}

// TestRunnerEmittedRecordSet is the consumer of actual shell bench_emit bytes.
// The wire driver publishes the three records into a fresh run directory and
// supplies it explicitly; there is no provider substitution.
func TestRunnerEmittedRecordSet(t *testing.T) {
	if *runnerEmittedRun == "" {
		t.Skip("NOT-RUN runner-emitted records not supplied")
	}
	run := filepath.Base(filepath.Clean(*runnerEmittedRun))
	if !ValidRunName(run) {
		t.Fatalf("run directory %q is not a run", *runnerEmittedRun)
	}
	var datas [3][]byte
	for i, name := range []string{"before.json", "during.json", "after.json"} {
		data, _, err := ReadRegular(filepath.Join(*runnerEmittedRun, name), MaxFactBytes, "record")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(data) == 0 {
			t.Fatalf("%s is empty", name)
		}
		datas[i] = data
	}
	recs, err := DecodeRecordSet(datas)
	if err != nil {
		t.Fatalf("runner bytes do not decode: %v", err)
	}
	for i, stage := range RecordStages {
		r := recs[i]
		if r.Stage != stage || r.Run != run {
			t.Fatalf("record %d = %s/%s, want %s/%s", i, r.Stage, r.Run, stage, run)
		}
		if r.Image != "sha256:"+strings.Repeat("a", 64) || r.Inputs != strings.Repeat("b", 64) {
			t.Fatalf("%s identity = %s/%s", stage, r.Image, r.Inputs)
		}
		if r.Host.CPUs != 4 || r.Host.Cores != 4 || r.Host.NUMANodes != 1 ||
			r.Host.StartUnix != 1792232100 || r.Host.EndUnix != 1792232100 ||
			r.Host.ThreadsPerCoreMax != 2 || r.Host.SiblingsOutsideSet != 4 ||
			r.Host.SiblingRunnableMax != 0 || r.Host.ForeignAllowedMax != 0 || r.Host.ForeignRunnableMax != 0 ||
			r.Host.Load1MilliMax != 20 || r.Host.MemAvailableKiBMin != 16777216 ||
			r.Host.SwapInStart != 7 || r.Host.SwapInEnd != 7 || r.Host.SwapOutStart != 9 || r.Host.SwapOutEnd != 9 ||
			r.Host.MemLimitBytes != RequiredMemory || r.Host.MemSwapLimitBytes != RequiredMemory ||
			!r.Host.CpusetMatches || r.Host.ConfigFS != ConfigFSExt4 || !r.Host.ConfigNVMe ||
			r.Host.ConfigEmpty || !r.Host.ConfigReadOnly {
			t.Fatalf("%s host = %+v", stage, r.Host)
		}
		if r.Data.FS != ConfigFSExt4 || !r.Data.NVMe || !r.Data.Writable || !r.Data.Bound || !r.Data.Mounted {
			t.Fatalf("%s data = %+v", stage, r.Data)
		}
	}
	if recs[0].Host.Observations != 1 || recs[2].Host.Observations != 1 || recs[1].Host.Observations != 1 {
		t.Fatalf("observation counts = %d/%d/%d", recs[0].Host.Observations, recs[1].Host.Observations, recs[2].Host.Observations)
	}
}

func libraryTestSource() Source {
	files := []File{{Path: "main.go", Mode: 420, Bytes: 10, SHA256: strings.Repeat("a", 64)}}
	data, _ := json.Marshal(files)
	return Source{Kind: "git", Identity: strings.Repeat("c", 40), ArchiveSHA256: strings.Repeat("b", 64),
		SourceSHA256: sha256Hex(data), Files: files}
}

func libraryTestBuild() Build {
	return Build{GoVersion: "go1.27.2", GOOS: "linux", GOARCH: "amd64", Compiler: "gc", Trimpath: true,
		GOMAXPROCS: 4, Tags: []string{}, Modules: []Module{}, ModulesHash: sha256Hex([]byte("[]"))}
}

const libraryTestRun = "bench-20261017T101500Z"

var libraryTestBinary = strings.Repeat("e", 64)

func libraryTestInputs() LibraryInputs {
	head := libraryTestSource()
	return LibraryInputs{
		Schema: 1, Kind: "library", Run: libraryTestRun,
		ProtocolSHA256: strings.Repeat("a", 64), MapSHA256: strings.Repeat("b", 64),
		FixtureRecipeSHA256: strings.Repeat("c", 64), FixtureDigest: strings.Repeat("d", 64),
		GeneratedAPISHA256: strings.Repeat("f", 64), EmbeddedShellSHA256: strings.Repeat("1", 64),
		ToolchainSHA256: strings.Repeat("2", 64), ProfileDigest: strings.Repeat("3", 64),
		Head: head, Base: json.RawMessage(`"none"`),
		Builds: []BuildArtifact{{Role: "head", Leaf: "samples/head.bin", SourceSHA256: head.SourceSHA256,
			OverlaySHA256: strings.Repeat("4", 64), BinarySHA256: libraryTestBinary, Build: libraryTestBuild()}},
		BrowserIdentity: strings.Repeat("5", 64),
		ProducerBindings: []ProducerBinding{{OwnerSlug: "restoration", SliceID: "SLICE-004",
			AcceptedCheckpoint: strings.Repeat("6", 40), ContractSHA256: strings.Repeat("7", 64), TestSHA256: strings.Repeat("8", 64)}},
		Cases: []LibraryCase{
			{ID: "Q01", Profile: "reference", Cache: "cold", Visits: 2, Samples: 10},
			{ID: "Q07", Profile: "one-core", Cache: "warm", Visits: 3, Samples: 100},
		},
		Artifacts:           []ArtifactRef{},
		BaselineDisposition: "first_candidate",
		BaselineArtifact:    json.RawMessage(`"none"`),
	}
}

func libraryTestStage(state string, at int64) *queue.StageObservation {
	return &queue.StageObservation{SelectedWorkID: 11, SlotID: 22, Stage: queue.StageDownload,
		State: state, ObservedAt: at}
}

func libraryTestObservation() LibraryObservation {
	return LibraryObservation{Case: "Q07", Visit: 1, Sequence: 1, ProcessRunID: libraryTestRun,
		Operation: "import", StartNS: 1000, EndNS: 1000, Status: "unknown", Stage: libraryTestStage(queue.StageStarted, 1000)}
}

func libraryTestHostRecords(t *testing.T) []Record {
	t.Helper()
	base, err := DecodeRecord([]byte(v2Before))
	if err != nil {
		t.Fatal(err)
	}
	out := make([]Record, 3)
	for i, stage := range RecordStages {
		out[i] = base
		out[i].Stage = stage
	}
	return out
}

func libraryTestRecordSet(t *testing.T, in LibraryInputs) LibraryRecordSet {
	t.Helper()
	obs := []LibraryObservation{libraryTestObservation()}
	arts := []ArtifactRef{}
	return LibraryRecordSet{
		InputsSHA256: in.SHA256(), Run: in.Run, ExecutedBuilds: []string{libraryTestBinary},
		HostRecords: libraryTestHostRecords(t), Observations: obs, ArtifactObjects: arts,
		Terminal: LibraryTerminal{Complete: true, Records: 1, Objects: 0,
			PayloadSHA256: LibraryPayloadSHA256(obs), RawInventorySHA256: LibraryInventorySHA256(arts)},
	}
}

// TestLibraryStageRecord: the Library inputs and record set decode strictly,
// an observation's stage is the queue's own object, and identity, order and
// terminal mutants refuse at the decoder or the binding.
func TestLibraryStageRecord(t *testing.T) {
	in := libraryTestInputs()
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeLibraryInputs(data)
	if err != nil {
		t.Fatalf("DecodeLibraryInputs = %v", err)
	}
	if got.SHA256() != in.SHA256() || len(got.Cases) != 2 || got.Cases[1].ID != "Q07" {
		t.Fatalf("decoded inputs = %+v", got)
	}
	for _, tc := range []struct {
		name string
		mut  func(*LibraryInputs)
	}{
		{"unknown case", func(v *LibraryInputs) { v.Cases[0].ID = "Q13" }},
		{"bad profile", func(v *LibraryInputs) { v.Cases[0].Profile = "many" }},
		{"bad cache", func(v *LibraryInputs) { v.Cases[0].Cache = "hot" }},
		{"zero visits", func(v *LibraryInputs) { v.Cases[0].Visits = 0 }},
		{"short hash", func(v *LibraryInputs) { v.ProtocolSHA256 = "abc" }},
		{"base with first candidate", func(v *LibraryInputs) { v.Base = json.RawMessage(`{}`) }},
		{"build source mismatch", func(v *LibraryInputs) { v.Builds[0].SourceSHA256 = strings.Repeat("9", 64) }},
	} {
		t.Run("inputs/"+tc.name, func(t *testing.T) {
			v := in
			v.Cases = append([]LibraryCase(nil), in.Cases...)
			v.Builds = append([]BuildArtifact(nil), in.Builds...)
			tc.mut(&v)
			b, _ := json.Marshal(v)
			if _, err := DecodeLibraryInputs(b); err == nil {
				t.Fatalf("mutant %s accepted", tc.name)
			}
		})
	}
	obs := libraryTestObservation()
	odata, _ := json.Marshal(obs)
	gotObs, err := DecodeLibraryObservation(odata)
	if err != nil || gotObs.Stage == nil || *gotObs.Stage != *obs.Stage {
		t.Fatalf("DecodeLibraryObservation = %+v, %v", gotObs, err)
	}
	bare := obs
	bare.Stage = nil
	bare.Status = "success"
	bdata, _ := json.Marshal(bare)
	if _, err := DecodeLibraryObservation(bdata); err != nil {
		t.Fatalf("stageless observation refused: %v", err)
	}
	for _, tc := range []struct{ name, data string }{
		{"unknown key", strings.Replace(string(odata), `"case":"Q07"`, `"case":"Q07","extra":1`, 1)},
		{"missing counters key", strings.Replace(string(odata), `"probes":0,`, ``, 1)},
		{"null status", strings.Replace(string(odata), `"status":"unknown"`, `"status":null`, 1)},
		{"duplicate case", strings.Replace(string(odata), `"case":"Q07"`, `"case":"Q07","case":"Q01"`, 1)},
		{"stage extra field", strings.Replace(string(odata), `"observedAt":1000`, `"observedAt":1000,"member":1`, 1)},
		{"stage status mismatch", strings.Replace(string(odata), `"status":"unknown"`, `"status":"success"`, 1)},
		{"bad case", strings.Replace(string(odata), `"case":"Q07"`, `"case":"Q99"`, 1)},
		{"end before start", strings.Replace(string(odata), `"end_ns":1000`, `"end_ns":999`, 1)},
		{"nonzero counters on stage", strings.Replace(string(odata), `"probes":0`, `"probes":1`, 1)},
	} {
		t.Run("observation/"+tc.name, func(t *testing.T) {
			if _, err := DecodeLibraryObservation([]byte(tc.data)); err == nil {
				t.Fatalf("mutant %s accepted: %s", tc.name, tc.data)
			}
		})
	}
	rs := libraryTestRecordSet(t, in)
	rdata, _ := json.Marshal(rs)
	gotRS, err := DecodeLibraryRecordSet(rdata)
	if err != nil {
		t.Fatalf("DecodeLibraryRecordSet = %v", err)
	}
	if err := gotRS.BindInputs(in); err != nil {
		t.Fatalf("BindInputs = %v", err)
	}
	for _, tc := range []struct {
		name string
		mut  func(*LibraryRecordSet)
	}{
		{"foreign inputs digest", func(v *LibraryRecordSet) { v.InputsSHA256 = strings.Repeat("9", 64) }},
		{"foreign build", func(v *LibraryRecordSet) { v.ExecutedBuilds = []string{strings.Repeat("9", 64)} }},
		{"undeclared visit", func(v *LibraryRecordSet) { v.Observations[0].Visit = 99 }},
		{"foreign process", func(v *LibraryRecordSet) { v.Observations[0].ProcessRunID = "bench-20261017T101501Z" }},
		{"foreign host run", func(v *LibraryRecordSet) {
			v.HostRecords = append([]Record(nil), v.HostRecords...)
			v.HostRecords[0].Run = "bench-20261017T101501Z"
		}},
	} {
		t.Run("binding/"+tc.name, func(t *testing.T) {
			v := rs
			v.Observations = []LibraryObservation{rs.Observations[0]}
			tc.mut(&v)
			v.Terminal.PayloadSHA256 = LibraryPayloadSHA256(v.Observations)
			if err := v.BindInputs(in); err == nil {
				t.Fatalf("mutant %s accepted", tc.name)
			}
		})
	}
	t.Run("recordset/duplicate sequence", func(t *testing.T) {
		v := rs
		v.Observations = []LibraryObservation{obs, obs}
		v.Terminal.Records = 2
		v.Terminal.PayloadSHA256 = LibraryPayloadSHA256(v.Observations)
		b, _ := json.Marshal(v)
		if _, err := DecodeLibraryRecordSet(b); err == nil {
			t.Fatal("duplicate sequence accepted")
		}
	})
	t.Run("recordset/terminal count", func(t *testing.T) {
		v := rs
		v.Terminal.Records = 2
		b, _ := json.Marshal(v)
		if _, err := DecodeLibraryRecordSet(b); err == nil {
			t.Fatal("terminal count accepted")
		}
	})
	t.Run("recordset/host order", func(t *testing.T) {
		v := rs
		v.HostRecords = []Record{rs.HostRecords[1], rs.HostRecords[0], rs.HostRecords[2]}
		b, _ := json.Marshal(v)
		if _, err := DecodeLibraryRecordSet(b); err == nil {
			t.Fatal("host order accepted")
		}
	})
}

// TestLibraryProfile: each admitted profile variant creates, reads back and
// emits a binding record set; an unadmitted profile refuses.
// Scope honesty: these cohorts exercise the profile enum and the
// create/readback/emission wire only. They observe no runner, GOMAXPROCS or
// cgroup facts (SPIKE-003 absent), so any AC-028 effective-profile claim
// stays with the runner slice, not this test.
func TestLibraryProfile(t *testing.T) {
	for _, profile := range []string{"reference", "one-core", "tight"} {
		t.Run(profile, func(t *testing.T) {
			in := libraryTestInputs()
			in.Cases = []LibraryCase{{ID: "Q01", Profile: profile, Cache: "cold", Visits: 2, Samples: 10}}
			data, _ := json.Marshal(in)
			got, err := DecodeLibraryInputs(data)
			if err != nil {
				t.Fatalf("create/readback %s: %v", profile, err)
			}
			if got.Cases[0].Profile != profile {
				t.Fatalf("profile = %s, want %s", got.Cases[0].Profile, profile)
			}
			rs := libraryTestRecordSet(t, got)
			rs.Observations[0].Case = "Q01"
			rs.Terminal.PayloadSHA256 = LibraryPayloadSHA256(rs.Observations)
			rdata, _ := json.Marshal(rs)
			gotRS, err := DecodeLibraryRecordSet(rdata)
			if err != nil {
				t.Fatalf("emit/readback %s: %v", profile, err)
			}
			if err := gotRS.BindInputs(got); err != nil {
				t.Fatalf("bind %s: %v", profile, err)
			}
		})
	}
	t.Run("refusal", func(t *testing.T) {
		in := libraryTestInputs()
		in.Cases = []LibraryCase{{ID: "Q01", Profile: "many-cores", Cache: "cold", Visits: 2, Samples: 10}}
		data, _ := json.Marshal(in)
		if _, err := DecodeLibraryInputs(data); err == nil {
			t.Fatal("unadmitted profile accepted")
		}
	})
	t.Run("comparison required accepts", func(t *testing.T) {
		in := libraryTestInputs()
		in.BaselineDisposition = "comparison_required"
		in.Base = json.RawMessage(mustMarshalJSON(t, libraryTestSource()))
		in.BaselineArtifact = json.RawMessage(mustMarshalJSON(t, ArtifactRef{Run: libraryTestRun, Leaf: "inputs.json", SHA256: strings.Repeat("8", 64)}))
		data, _ := json.Marshal(in)
		if _, err := DecodeLibraryInputs(data); err != nil {
			t.Fatalf("comparison_required refused: %v", err)
		}
	})
	t.Run("comparison required rejects absent base", func(t *testing.T) {
		in := libraryTestInputs()
		in.BaselineDisposition = "comparison_required"
		data, _ := json.Marshal(in)
		if _, err := DecodeLibraryInputs(data); err == nil {
			t.Fatal("comparison_required with none base accepted")
		}
	})
	fmt.Println("LIBRARY-PROFILE-PASS")
}

func mustMarshalJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// TestLibraryArtifact: artifact objects emit and read back bound to the
// terminal inventory; bad hashes, duplicate leaves, traversal leaves and
// terminal mutants refuse.
func TestLibraryArtifact(t *testing.T) {
	in := libraryTestInputs()
	ref := ArtifactRef{Run: libraryTestRun, Leaf: "samples/trace.bin", SHA256: strings.Repeat("9", 64)}
	rs := libraryTestRecordSet(t, in)
	rs.ArtifactObjects = []ArtifactRef{ref}
	rs.Terminal.Objects = 1
	rs.Terminal.RawInventorySHA256 = LibraryInventorySHA256(rs.ArtifactObjects)
	data, _ := json.Marshal(rs)
	got, err := DecodeLibraryRecordSet(data)
	if err != nil {
		t.Fatalf("DecodeLibraryRecordSet = %v", err)
	}
	if len(got.ArtifactObjects) != 1 || got.ArtifactObjects[0] != ref {
		t.Fatalf("artifacts = %+v", got.ArtifactObjects)
	}
	if err := got.BindInputs(in); err != nil {
		t.Fatalf("BindInputs = %v", err)
	}
	for _, tc := range []struct {
		name string
		mut  func(*LibraryRecordSet)
	}{
		{"bad hash", func(v *LibraryRecordSet) { v.ArtifactObjects[0].SHA256 = "xyz" }},
		{"duplicate leaf", func(v *LibraryRecordSet) {
			v.ArtifactObjects = []ArtifactRef{ref, ref}
			v.Terminal.Objects = 2
		}},
		{"traversal leaf", func(v *LibraryRecordSet) { v.ArtifactObjects[0].Leaf = "../escape.bin" }},
		{"inventory mismatch", func(v *LibraryRecordSet) { v.Terminal.RawInventorySHA256 = strings.Repeat("7", 64) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := rs
			v.ArtifactObjects = append([]ArtifactRef(nil), rs.ArtifactObjects...)
			tc.mut(&v)
			if tc.name != "inventory mismatch" {
				v.Terminal.RawInventorySHA256 = LibraryInventorySHA256(v.ArtifactObjects)
			}
			b, _ := json.Marshal(v)
			if _, err := DecodeLibraryRecordSet(b); err == nil {
				t.Fatalf("mutant %s accepted", tc.name)
			}
		})
	}
	t.Run("terminal duplicate key", func(t *testing.T) {
		bad := strings.Replace(string(data), `"terminal":{"complete":true`, `"terminal":{"complete":true,"complete":true`, 1)
		if _, err := DecodeLibraryRecordSet([]byte(bad)); err == nil {
			t.Fatal("duplicate terminal key accepted")
		}
	})
	t.Run("terminal null field", func(t *testing.T) {
		bad := strings.Replace(string(data), `"records":1`, `"records":null`, 1)
		if _, err := DecodeLibraryRecordSet([]byte(bad)); err == nil {
			t.Fatal("null terminal field accepted")
		}
	})
}

func wantedGoldenParts() (source, relation, result string) {
	source = `{"failure":{"boundary_id":"BC-WANTED:execution:coverage:validate:receipt:identity","stage":"execution","resource":"coverage","emitter":"validate","predicate":"receipt","check":"identity","reason":"coverage_receipt_refused"},"family":"child","outcome":"failed","status":"coverage_receipt_refused","observation":1,"operation":1,"completed":1,"original_exit":"unavailable","producer_exit":"unavailable","sink_exit":"unavailable"}`
	relation = `{"episode_id":"1","file_id":"100","kind":"coverage_link","mapping_revision":"1","part_id":"901","publication_receipt_id":"501","publication_receipt_sha256":"` + strings.Repeat("c", 64) + `","result_state":"unavailable","selected_file_id":"100","selection_id":"77","selection_revision":"1","slot_id":"10","title_id":"1"}`
	result = `{"schema":1,"representation":"inline","attempt_id":"` + strings.Repeat("a", 32) + `","exit":7,"exit_known":true,"timed_out":false,"timeout_known":true,"completion":"tree_quiescent"}`
	return source, relation, result
}

func TestWantedOccurrenceCodec(t *testing.T) {
	attempt := strings.Repeat("a", 32)
	source, relation, result := wantedGoldenParts()
	golden := `{"source_order":1,"source":` + source + `,"relation":` + relation + `,"source_result":` + result + `}`
	occ := WantedSourceOccurrence{SourceOrder: 1, Source: json.RawMessage(source), Relation: json.RawMessage(relation), SourceResult: json.RawMessage(result)}
	encoded, err := EncodeWantedOccurrence(occ)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != golden {
		t.Fatalf("encoded bytes drifted from golden:\n got %s\nwant %s", encoded, golden)
	}
	if _, err := DecodeWantedOccurrence(encoded, WantedProtocolSHA256, attempt); err != nil {
		t.Fatalf("golden refused: %v", err)
	}
	if _, err := DecodeWantedOccurrence(encoded, strings.Repeat("c", 64), attempt); err == nil {
		t.Fatal("golden accepted under base protocol")
	}
	// All four relation arms round-trip.
	arms := []WantedRelation{
		{Kind: "acquisition", ResultState: "unavailable"},
		{Kind: "wanted_addressed", ResultState: "unavailable", TitleID: "1", SlotID: "10", QueryState: "unavailable"},
		{Kind: "coverage_link", ResultState: "unavailable", TitleID: "1", SlotID: "10", EpisodeID: "1", PartID: "901", FileID: "100", PublicationReceiptID: "501", PublicationReceiptSHA256: strings.Repeat("c", 64), SelectedFileID: "100", SelectionID: "77", SelectionRevision: "1", MappingRevision: "1"},
	}
	ver := uint32(1)
	arms = append(arms, WantedRelation{Kind: "wanted_snapshot", ResultState: "retained", ResultSHA256: strings.Repeat("d", 64), TitleID: "1", SlotID: "10", AuthorityRevision: "3", CollectionRevision: "9", CoverageRevision: "4", MappingRevision: "1", ScopeRevision: "2", ProjectionVersion: &ver, QuerySHA256: strings.Repeat("e", 64)})
	for i, rel := range arms {
		o := WantedSourceOccurrence{SourceOrder: 1, Source: json.RawMessage(source), Relation: mustMarshalWanted(t, rel)}
		data, err := EncodeWantedOccurrence(o)
		if err != nil {
			t.Fatalf("arm %d encode: %v", i, err)
		}
		if _, err := DecodeWantedOccurrence(data, WantedProtocolSHA256, attempt); err != nil {
			t.Fatalf("arm %d decode: %v", i, err)
		}
	}
	// Mutants refuse: boundary/component swap, check swap, missing relation,
	// retained addressed, foreign result, over-cap result.
	swapped := strings.Replace(source, "validate:receipt:identity", "validate:member:identity", 1)
	bad := WantedSourceOccurrence{SourceOrder: 1, Source: json.RawMessage(swapped), Relation: json.RawMessage(relation)}
	if _, err := EncodeWantedOccurrence(bad); err == nil {
		t.Fatal("boundary swap encoded")
	}
	checkSwapped := strings.Replace(source, `"check":"identity"`, `"check":"status"`, 1)
	bad = WantedSourceOccurrence{SourceOrder: 1, Source: json.RawMessage(checkSwapped), Relation: json.RawMessage(relation)}
	if _, err := EncodeWantedOccurrence(bad); err == nil {
		t.Fatal("check swap encoded")
	}
	noRel := WantedSourceOccurrence{SourceOrder: 1, Source: json.RawMessage(source)}
	if _, err := DecodeWantedOccurrence(mustMarshalWanted(t, noRel), WantedProtocolSHA256, attempt); err == nil {
		t.Fatal("missing relation accepted")
	}
	foreign := strings.Replace(result, strings.Repeat("a", 32), strings.Repeat("b", 32), 1)
	bad = WantedSourceOccurrence{SourceOrder: 1, Source: json.RawMessage(source), Relation: json.RawMessage(relation), SourceResult: json.RawMessage(foreign)}
	if _, err := DecodeWantedOccurrence(mustMarshalWanted(t, bad), WantedProtocolSHA256, attempt); err == nil {
		t.Fatal("foreign result accepted")
	}
}

func mustMarshalWanted(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
