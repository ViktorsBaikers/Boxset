package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	modernsqlite "modernc.org/sqlite"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	testRun    = "bench-20261207T101500Z"
	testImage  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testInputs = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func testRoot(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func validRecord(stage string) benchprofile.Record {
	const base = int64(1_800_000_000)
	r := benchprofile.Record{
		Envelope: benchprofile.Envelope{Schema: benchprofile.RecordSchema, Stage: stage, Run: testRun, Image: testImage, Inputs: testInputs},
		Host: benchprofile.Host{
			StartUnix: base, EndUnix: base, Observations: 1,
			CPUs: 4, Cores: 4, ThreadsPerCoreMax: 2, SiblingsOutsideSet: 4, NUMANodes: 1,
			Load1MilliMax: 20, MemAvailableKiBMin: 16 << 20,
			SwapInStart: 7, SwapInEnd: 7, SwapOutStart: 9, SwapOutEnd: 9,
			MemLimitBytes: benchprofile.RequiredMemory, MemSwapLimitBytes: benchprofile.RequiredMemory, CpusetMatches: true,
			ConfigFS: benchprofile.ConfigFSExt4, ConfigNVMe: true, ConfigEmpty: true, ConfigReadOnly: true,
		},
		Data: benchprofile.Data{FS: benchprofile.ConfigFSExt4, NVMe: true, Writable: true, Bound: true, Mounted: true},
	}
	if stage == benchprofile.StageDuring {
		r.Host.StartUnix, r.Host.EndUnix, r.Host.Observations = base+1, base+9, 9
	}
	if stage == benchprofile.StageAfter {
		r.Host.StartUnix, r.Host.EndUnix = base+10, base+10
	}
	return r
}

func sampleHeader(t *testing.T, root string) header {
	t.Helper()
	prov, err := provenance(root)
	if err != nil {
		t.Fatal(err)
	}
	return header{
		Schema: samplesSchema, Kind: samplesKind, Run: testRun, Inputs: testInputs,
		Source: prov.Source, Harness: prov.Harness, SchemaHash: prov.Schema, Fixture: prov.Fixture,
		Go: buildGoVersion(), CGO: "0", Race: "false",
		Q10: 4, Q1000: 4, SetReads: 4, TraceWrites: 3, CompleteNS: 500,
	}
}

func sampleSetFor(t *testing.T, root string) *sampleSet {
	t.Helper()
	return &sampleSet{Header: sampleHeader(t, root), Samples: []sample{
		{Name: "releases-10", Releases: 10, Queries: 4, TraceWrites: 3, SetReads: 4, CompleteNS: 400, Outcome: "accepted"},
		{Name: "releases-1000", Releases: 1000, Queries: 4, TraceWrites: 3, SetReads: 4, CompleteNS: 500, Outcome: "accepted"},
	}}
}

func recs() [3]benchprofile.Record {
	return [3]benchprofile.Record{validRecord(benchprofile.StageBefore), validRecord(benchprofile.StageDuring), validRecord(benchprofile.StageAfter)}
}

func TestMovieProductionG08Judge(t *testing.T) {
	root := testRoot(t)
	t.Run("complete eligible", func(t *testing.T) {
		imageRoot := t.TempDir()
		set := sampleSetFor(t, root)
		_, manifest := fixtureWithRoot(t, imageRoot, set, recs())
		runDir := filepath.Join(imageRoot, "docs", "spikes", "data", testRun)
		var out bytes.Buffer
		if code := judgeData(imageRoot, uint32(os.Getuid()), root, runDir, []byte(manifest), &out); code != exitPass {
			t.Fatalf("exit %d: %s", code, out.String())
		}
		if !strings.Contains(out.String(), "MOVIE-COST-PASS") {
			t.Fatalf("no pass: %s", out.String())
		}
	})
	t.Run("ineligible during", func(t *testing.T) {
		r := recs()
		r[1].Host.MemLimitBytes = 1
		imageRoot := t.TempDir()
		_, manifest := fixtureWithRoot(t, imageRoot, sampleSetFor(t, root), r)
		judgeInvalid(t, root, imageRoot, manifest, "memory")
	})
	t.Run("ineligible after", func(t *testing.T) {
		r := recs()
		r[2].Data.Writable = false
		imageRoot := t.TempDir()
		_, manifest := fixtureWithRoot(t, imageRoot, sampleSetFor(t, root), r)
		judgeInvalid(t, root, imageRoot, manifest, "data_binding")
	})
	t.Run("mutable samples", func(t *testing.T) {
		imageRoot := t.TempDir()
		_, manifest := fixtureWithRoot(t, imageRoot, sampleSetFor(t, root), recs())
		if err := os.Chmod(filepath.Join(imageRoot, "docs", "spikes", "data", testRun, "samples", samplesName), 0o644); err != nil {
			t.Fatal(err)
		}
		judgeInvalid(t, root, imageRoot, manifest, "record_mutable")
	})
	t.Run("unmanifested samples", func(t *testing.T) {
		imageRoot := t.TempDir()
		_, manifest := fixtureWithRoot(t, imageRoot, sampleSetFor(t, root), recs())
		lines := strings.Split(strings.TrimSpace(manifest), "\n")
		var kept []string
		for _, line := range lines {
			if !strings.Contains(line, "samples/"+samplesName) {
				kept = append(kept, line)
			}
		}
		judgeInvalid(t, root, imageRoot, strings.Join(kept, "\n")+"\n", "image_mismatch")
	})
	t.Run("stale source", func(t *testing.T) {
		imageRoot := t.TempDir()
		set := sampleSetFor(t, root)
		set.Header.Source = strings.Repeat("0", 64)
		_, manifest := fixtureWithRoot(t, imageRoot, set, recs())
		judgeInvalid(t, root, imageRoot, manifest, "source_changed")
	})
	t.Run("missing record", func(t *testing.T) {
		imageRoot := t.TempDir()
		_, manifest := fixtureWithRoot(t, imageRoot, sampleSetFor(t, root), recs())
		runDir := filepath.Join(imageRoot, "docs", "spikes", "data", testRun)
		path := filepath.Join(runDir, "after.json")
		if err := os.Chmod(runDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(runDir, 0o555); err != nil {
			t.Fatal(err)
		}
		judgeInvalid(t, root, imageRoot, manifest, "record_missing")
	})
	t.Run("partial samples", func(t *testing.T) {
		imageRoot := t.TempDir()
		_, manifest := fixtureWithRoot(t, imageRoot, sampleSetFor(t, root), recs())
		runDir := filepath.Join(imageRoot, "docs", "spikes", "data", testRun)
		samplesDir := filepath.Join(runDir, "samples")
		path := filepath.Join(samplesDir, samplesName)
		partial := []byte("{\"schema\":1}\n")
		if err := os.Chmod(samplesDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, partial, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(samplesDir, 0o555); err != nil {
			t.Fatal(err)
		}
		// Rebuild the manifest so the partial bytes are what the judge imports,
		// not a stale hash that fails before parseSamples runs.
		manifest = replaceManifestHash(t, manifest, samplesName, partial)
		judgeInvalid(t, root, imageRoot, manifest, "samples_malformed")
	})
	t.Run("delayed writer", func(t *testing.T) {
		imageRoot := t.TempDir()
		set := sampleSetFor(t, root)
		set.Samples[1].CompleteNS = completeBudget + 1
		set.Header.CompleteNS = completeBudget + 1
		_, manifest := fixtureWithRoot(t, imageRoot, set, recs())
		runDir := filepath.Join(imageRoot, "docs", "spikes", "data", testRun)
		var out bytes.Buffer
		if code := judgeData(imageRoot, uint32(os.Getuid()), root, runDir, []byte(manifest), &out); code != exitFail {
			t.Fatalf("exit %d: %s", code, out.String())
		}
		if !strings.Contains(out.String(), "MOVIE-COST-FAIL reason=complete_pass_budget") {
			t.Fatalf("no fail: %s", out.String())
		}
	})
	t.Run("query mutant", func(t *testing.T) {
		imageRoot := t.TempDir()
		set := sampleSetFor(t, root)
		set.Header.Q10 = 1
		set.Header.Q1000 = 2
		_, manifest := fixtureWithRoot(t, imageRoot, set, recs())
		judgeInvalid(t, root, imageRoot, manifest, "samples_malformed")
	})
}

// TestProvenanceInputs proves every recorded provenance file is actually read:
// changing one file changes the field that covers it.
func TestProvenanceInputs(t *testing.T) {
	files := map[string]string{
		"go.mod": "module example.test\n",
		"go.sum": "",
		"internal/store/migrations/00001_library.sql":   "-- one\n",
		"internal/store/migrations/00012_profile.sql":   "-- twelve\n",
		"internal/store/migrations/00013_movie.sql":     "-- thirteen\n",
		"internal/store/migrations/00014_blocklist.sql": "-- fourteen\n",
		"internal/store/migrations/00015_decision.sql":  "-- fifteen\n",
		"testdata/parser/movie.jsonl":                   "{}\n",
		"bench/movie/main.go":                           "package main\n",
		"internal/decision/engine.go":                   "package decision\n",
		"internal/parse/parse.go":                       "package parse\n",
		"internal/profile/seed.go":                      "package profile\n",
		"internal/metadata/movie.go":                    "package metadata\n",
		"internal/store/queries/profiles.sql":           "-- get profile\n",
		"internal/store/db/profiles.sql.go":             "package db\n",
	}
	fields := map[string]string{
		"go.mod": "Schema", "go.sum": "Schema",
		"internal/store/migrations/00001_library.sql":   "Schema",
		"internal/store/migrations/00012_profile.sql":   "Schema",
		"internal/store/migrations/00013_movie.sql":     "Schema",
		"internal/store/migrations/00014_blocklist.sql": "Schema",
		"internal/store/migrations/00015_decision.sql":  "Schema",
		"testdata/parser/movie.jsonl":                   "Fixture",
		"bench/movie/main.go":                           "Harness",
		"internal/decision/engine.go":                   "Source",
		"internal/parse/parse.go":                       "Source",
		"internal/profile/seed.go":                      "Source",
		"internal/metadata/movie.go":                    "Source",
		"internal/store/queries/profiles.sql":           "Source",
		"internal/store/db/profiles.sql.go":             "Source",
	}
	root := t.TempDir()
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base, err := provenance(root)
	if err != nil {
		t.Fatal(err)
	}
	pick := func(hashes provenanceHashes, field string) string {
		switch field {
		case "Schema":
			return hashes.Schema
		case "Harness":
			return hashes.Harness
		case "Fixture":
			return hashes.Fixture
		}
		return hashes.Source
	}
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.WriteFile(path, []byte(body+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		changed, err := provenance(root)
		if err != nil {
			t.Fatal(err)
		}
		if field := fields[name]; pick(changed, field) == pick(base, field) {
			t.Fatalf("changing %s did not change the %s provenance", name, field)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// judgeInvalid asserts the judge's exact INVALID reason token, not only its exit.
func judgeInvalid(t *testing.T, root, imageRoot, manifest, reason string) {
	t.Helper()
	runDir := filepath.Join(imageRoot, "docs", "spikes", "data", testRun)
	var out bytes.Buffer
	if code := judgeData(imageRoot, uint32(os.Getuid()), root, runDir, []byte(manifest), &out); code != exitInvalid {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if want := "MOVIE-COST-INVALID reason=" + reason + "\n"; !strings.Contains(out.String(), want) {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}

func TestMovieProductionG08ProvenanceMutants(t *testing.T) {
	root := testRoot(t)
	cases := []struct {
		name   string
		want   string
		mutate func(*sampleSet, *[3]benchprofile.Record)
	}{
		{"harness", "harness_changed", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.Harness = strings.Repeat("0", 64) }},
		{"schema", "schema_changed", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.SchemaHash = strings.Repeat("0", 64) }},
		{"fixture", "fixture_changed", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.Fixture = strings.Repeat("0", 64) }},
		{"input", "run_mismatch", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.Inputs = strings.Repeat("0", 64) }},
		{"missing input", "samples_malformed", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.Inputs = "" }},
		{"capture", "identity_mismatch", func(_ *sampleSet, recs *[3]benchprofile.Record) { recs[1].Inputs = strings.Repeat("0", 64) }},
		{"cgo", "samples_malformed", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.CGO = "1" }},
		{"race", "samples_malformed", func(set *sampleSet, _ *[3]benchprofile.Record) { set.Header.Race = "true" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			imageRoot := t.TempDir()
			set := sampleSetFor(t, root)
			r := recs()
			tc.mutate(set, &r)
			_, manifest := fixtureWithRoot(t, imageRoot, set, r)
			judgeInvalid(t, root, imageRoot, manifest, tc.want)
		})
	}
}

func TestBuildFacts(t *testing.T) {
	for _, tc := range []struct {
		name string
		goV  string
		cgo  string
		race string
		ok   bool
	}{
		{"production", "go1.27.4", "0", "false", true},
		{"cgo", "go1.27.4", "1", "false", false},
		{"race", "go1.27.4", "0", "true", false},
		{"no go version", "", "0", "false", false},
		{"other compiler", "gccgo", "0", "false", false},
	} {
		if got := validBuild(tc.goV, tc.cgo, tc.race); got != tc.ok {
			t.Fatalf("%s: validBuild(%q,%q,%q) = %t, want %t", tc.name, tc.goV, tc.cgo, tc.race, got, tc.ok)
		}
	}
}

// TestMeasuredHeaderCounts proves the recorded header counts come from the
// counted driver, not from the pass result: two passes over different release
// counts issue the same positive read and write counts.
func TestMeasuredHeaderCounts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "movie.db")
	seedDB, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	titleID, err := seed(t.Context(), seedDB)
	closeErr := seedDB.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("seed = %v, %v", err, closeErr)
	}
	connector, err := modernsqlite.NewConnector("file:" + path)
	if err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	engine := decision.NewEngine(parser, nil)
	run := func(n int) (decision.Result, int64, int64) {
		var queries, writes atomic.Int64
		db := sql.OpenDB(countedConnector{inner: connector, queries: &queries, writes: &writes})
		db.SetMaxOpenConns(1)
		defer func() { _ = db.Close() }()
		for _, pragma := range []string{"PRAGMA foreign_keys=ON", "PRAGMA busy_timeout=5000"} {
			if _, err := db.ExecContext(t.Context(), pragma); err != nil {
				t.Fatal(err)
			}
		}
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		result, err := engine.Decide(t.Context(), tx, decision.DecideRequest{TitleID: titleID, Releases: releases(n)})
		if err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		return result, queries.Load(), writes.Load()
	}
	r10, q10, w10 := run(10)
	r1000, q1000, w1000 := run(1000)
	h := header{
		Schema: samplesSchema, Kind: samplesKind, Run: testRun, Inputs: testInputs,
		Go: buildGoVersion(), CGO: "0", Race: "false",
		Q10: q10, Q1000: q1000, SetReads: q1000, TraceWrites: w1000, CompleteNS: 500,
	}
	if h.Q10 <= 0 || h.Q10 != h.Q1000 || h.SetReads <= 0 || h.SetReads > 16 || h.TraceWrites <= 0 {
		t.Fatalf("measured header = %+v, want positive equal reads and writes", h)
	}
	if err := checkMeasured(q10, q1000, w10, w1000, r10, r1000); err != nil {
		t.Fatalf("measured connector = %v", err)
	}
	set := &sampleSet{Header: h, Samples: []sample{
		{Name: "releases-10", Releases: 10, Queries: q1000, TraceWrites: w1000, SetReads: q1000, CompleteNS: 400},
		{Name: "releases-1000", Releases: 1000, Queries: q1000, TraceWrites: w1000, SetReads: q1000, CompleteNS: h.CompleteNS},
	}}
	samplesPath := filepath.Join(t.TempDir(), samplesName)
	if err := writeSamples(samplesPath, set); err != nil {
		t.Fatal(err)
	}
	published, err := parseSamples(mustRead(t, samplesPath))
	if err != nil {
		t.Fatal(err)
	}
	if published.Header.Q10 != h.Q10 || published.Header.Q1000 != h.Q1000 ||
		published.Header.SetReads != h.SetReads || published.Header.TraceWrites != h.TraceWrites {
		t.Fatalf("published header = %+v, want %+v", published.Header, h)
	}
}

func TestCheckMeasured(t *testing.T) {
	pass := decision.Result{Candidates: []decision.Candidate{{}}, Traces: []decision.Trace{{}}}
	if err := checkMeasured(4, 4, 3, 3, pass, pass); err != nil {
		t.Fatalf("equal measured counts = %v", err)
	}
	if err := checkMeasured(4, 1004, 3, 3, pass, pass); err == nil {
		t.Fatal("one query per candidate was accepted")
	}
	if err := checkMeasured(4, 4, 3, 0, pass, pass); err == nil {
		t.Fatal("empty trace writes were accepted")
	}
	if err := checkMeasured(4, 4, 3, 3, decision.Result{}, pass); err == nil {
		t.Fatal("an empty first pass was accepted")
	}
}

func TestParseSamplesStrict(t *testing.T) {
	root := testRoot(t)
	valid := func() []string {
		set := sampleSetFor(t, root)
		var lines []string
		for _, v := range []any{set.Header, set.Samples[0], set.Samples[1]} {
			data, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(data))
		}
		return lines
	}
	if _, err := parseSamples([]byte(strings.Join(valid(), "\n"))); err != nil {
		t.Fatalf("valid samples = %v", err)
	}
	cases := []struct {
		name string
		data string
	}{
		{"partial", "{\"schema\":1}\n"},
		{"trailing", strings.Join([]string{valid()[0] + "{}", valid()[1], valid()[2]}, "\n")},
		{"duplicate key", strings.Join([]string{strings.Replace(valid()[0], `{`, `{"schema":1,`, 1), valid()[1], valid()[2]}, "\n")},
		{"unknown key", strings.Join([]string{strings.Replace(valid()[0], `{`, `{"extra":1,`, 1), valid()[1], valid()[2]}, "\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := parseSamples([]byte(tc.data)); err == nil {
				t.Fatal("malformed samples were accepted")
			}
		})
	}
}

func TestSamplesValidMutants(t *testing.T) {
	root := testRoot(t)
	cases := []struct {
		name   string
		mutate func(*sampleSet)
	}{
		{"set reads over bound", func(set *sampleSet) { set.Header.SetReads = 17 }},
		{"trace writes zero", func(set *sampleSet) { set.Header.TraceWrites = 0 }},
		{"trace writes mismatch", func(set *sampleSet) { set.Samples[0].TraceWrites = 2 }},
		{"per sample completion", func(set *sampleSet) { set.Samples[1].CompleteNS = 400 }},
		{"cgo", func(set *sampleSet) { set.Header.CGO = "1" }},
		{"race", func(set *sampleSet) { set.Header.Race = "true" }},
		{"go version", func(set *sampleSet) { set.Header.Go = "devel" }},
		{"missing input", func(set *sampleSet) { set.Header.Inputs = "" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set := sampleSetFor(t, root)
			tc.mutate(set)
			if err := set.valid(); err == nil {
				t.Fatal("mutant samples were accepted")
			}
		})
	}
}

func TestMeasurePublishesSamplesFile(t *testing.T) {
	root := testRoot(t)
	runDir := filepath.Join(t.TempDir(), testRun)
	samplesDir := filepath.Join(runDir, "samples")
	out := filepath.Join(samplesDir, samplesName)
	var measuredRun string
	measureFn := func(_ string, run string) (*sampleSet, error) {
		measuredRun = run
		set := sampleSetFor(t, root)
		set.Header.Run = run
		return set, nil
	}
	var stdout, stderr bytes.Buffer
	if code := measureToFunc(root, out, measureFn, &stdout, &stderr); code != exitPass {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if measuredRun != testRun {
		t.Fatalf("measured run = %q, want %q", measuredRun, testRun)
	}
	info, err := os.Stat(out)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("published samples = %v, %v; want a regular file", info, err)
	}
	if _, err := parseSamples(mustRead(t, out)); err != nil {
		t.Fatalf("published samples = %v", err)
	}
}

func TestRunFlagExclusivity(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"-out", filepath.Join(t.TempDir(), samplesName), "-judge", t.TempDir()},
		{"-out", filepath.Join(t.TempDir(), "not-samples.json")},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(args, &stdout, &stderr); code != exitUsage && code != exitFail {
			t.Fatalf("args %v = %d, want usage or fail", args, code)
		}
	}
}

func TestDataDirRefusal(t *testing.T) {
	t.Setenv("BOXSET_DATA_DIR", "")
	if _, err := dataDir(); err == nil {
		t.Fatal("an absent data mount was admitted")
	}
	t.Setenv("BOXSET_DATA_DIR", t.TempDir())
	if _, err := dataDir(); err == nil {
		t.Fatal("a data directory other than /bench-data was admitted")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// replaceManifestHash rewrites the manifest line that names one samples file so
// a test can import different bytes through the same immutable path.
func replaceManifestHash(t *testing.T, manifest, leaf string, data []byte) string {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(manifest), "\n")
	replaced := false
	for i, line := range lines {
		parts := strings.SplitN(line, "  ", 2)
		if len(parts) != 2 || !strings.HasSuffix(parts[1], "/samples/"+leaf) {
			continue
		}
		lines[i] = sha(data) + "  " + parts[1]
		replaced = true
	}
	if !replaced {
		t.Fatalf("manifest lacks %s", leaf)
	}
	return strings.Join(lines, "\n") + "\n"
}

// fixtureWithRoot is fixture over a caller-provided root, so one test can keep
// the image root addressable after the write.
func fixtureWithRoot(t *testing.T, root string, set *sampleSet, recs [3]benchprofile.Record) (string, string) {
	t.Helper()
	runDir := filepath.Join(root, "docs", "spikes", "data", testRun)
	samplesDir := filepath.Join(runDir, "samples")
	for _, dir := range []string{root, filepath.Join(root, "docs"), filepath.Join(root, "docs", "spikes"), filepath.Join(root, "docs", "spikes", "data"), runDir, samplesDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var manifest strings.Builder
	add := func(path string, data []byte) {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			t.Fatal(err)
		}
		manifest.WriteString(sha(data))
		manifest.WriteString("  /src/")
		manifest.WriteString(filepath.ToSlash(rel))
		manifest.WriteString("\n")
	}
	for i, stage := range benchprofile.RecordStages {
		data, err := json.Marshal(recs[i])
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(runDir, stage+benchprofile.FactFileNameSuffix)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		add(path, data)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	if err := enc.Encode(set.Header); err != nil {
		t.Fatal(err)
	}
	for _, s := range set.Samples {
		if err := enc.Encode(s); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(samplesDir, samplesName)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	add(path, buf.Bytes())
	for _, name := range []string{"before.json", "during.json", "after.json"} {
		if err := os.Chmod(filepath.Join(runDir, name), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{runDir, samplesDir, filepath.Join(root, "docs", "spikes", "data"), filepath.Join(root, "docs", "spikes"), filepath.Join(root, "docs"), root} {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, dir := range []string{root, filepath.Join(root, "docs"), filepath.Join(root, "docs", "spikes"), filepath.Join(root, "docs", "spikes", "data"), runDir, samplesDir} {
			_ = os.Chmod(dir, 0o755)
		}
	})
	return runDir, manifest.String()
}

func sha(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
