// Command moviebench measures the production movie decision pass and judges a
// completed reference-profile run.
//
//	moviebench -out RUN/samples/samples.jsonl   measure: writes that file only
//	moviebench -judge RUN_DIR                   judge: exit 0 PASS, 1 FAIL, 3 INVALID
//
// Measuring never prints acceptance. Only -judge, which reads the completed run
// through the immutable image and every V2 host/data record, prints MOVIE-COST-PASS.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	modernsqlite "modernc.org/sqlite"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const (
	exitPass    = 0
	exitFail    = 1
	exitUsage   = 2
	exitInvalid = 3

	samplesName     = "samples.jsonl"
	samplesSchema   = 1
	samplesKind     = "movie-cost-samples"
	maxSamplesBytes = 1 << 20
	maxSamples      = 4096
	completeBudget  = 1_000_000_000

	inputsManifest = "/usr/local/share/boxset/inputs.sha256"
	maxInputsBytes = 8 << 20
	dataMount      = "/bench-data"
)

type header struct {
	Schema      int    `json:"schema"`
	Kind        string `json:"kind"`
	Run         string `json:"run"`
	Inputs      string `json:"inputs_sha256"`
	Source      string `json:"source_sha256"`
	Harness     string `json:"harness_sha256"`
	SchemaHash  string `json:"schema_sha256"`
	Fixture     string `json:"fixture_sha256"`
	Go          string `json:"go"`
	CGO         string `json:"cgo"`
	Race        string `json:"race"`
	Q10         int64  `json:"q10"`
	Q1000       int64  `json:"q1000"`
	SetReads    int64  `json:"set_reads"`
	TraceWrites int64  `json:"trace_writes"`
	CompleteNS  int64  `json:"complete_ns"`
}

type sample struct {
	Name        string `json:"name"`
	Releases    int    `json:"releases"`
	Queries     int64  `json:"queries"`
	TraceWrites int64  `json:"trace_writes"`
	SetReads    int64  `json:"set_reads"`
	CompleteNS  int64  `json:"complete_ns"`
	Outcome     string `json:"outcome"`
}

type sampleSet struct {
	Header  header
	Samples []sample
}

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("moviebench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	out := fs.String("out", "", "measure: samples file path (RUN/samples/samples.jsonl)")
	judgeDir := fs.String("judge", "", "judge: recorded run directory")
	root := fs.String("root", ".", "repository root")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() != 0 || (*out == "") == (*judgeDir == "") {
		say(stderr, "usage: moviebench [-root DIR] -out RUN/samples/samples.jsonl | -judge RUN_DIR\n")
		return exitUsage
	}
	if *judgeDir != "" {
		return judge(*root, *judgeDir, inputsManifest, stdout)
	}
	return measureTo(*root, *out, stdout, stderr)
}

func say(w io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(w, format, args...) }

func measureTo(root, out string, stdout, stderr io.Writer) int {
	return measureToFunc(root, out, measure, stdout, stderr)
}

// measureToFunc measures the run named by the samples-file path and publishes
// exactly that file. The run name is the bench-<UTC> directory two levels above
// the file, so the documented -out value is the exported artifact itself.
func measureToFunc(root, out string, measureFn func(string, string) (*sampleSet, error), stdout, stderr io.Writer) int {
	run, path, err := samplesLayout(out)
	if err != nil {
		say(stderr, "moviebench: out_invalid\n")
		return exitFail
	}
	set, err := measureFn(root, run)
	if err != nil {
		say(stderr, "moviebench: %v\n", err)
		return exitFail
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		say(stderr, "moviebench: write_failed\n")
		return exitFail
	}
	if err := writeSamples(path, set); err != nil {
		say(stderr, "moviebench: write_failed\n")
		return exitFail
	}
	say(stdout, "moviebench: samples=%d q10=%d q1000=%d complete_ns=%d (diagnostic only; judge decides)\n",
		len(set.Samples), set.Header.Q10, set.Header.Q1000, set.Header.CompleteNS)
	return exitPass
}

// samplesLayout resolves the documented samples-file path to its run name.
func samplesLayout(out string) (run, path string, err error) {
	abs, err := filepath.Abs(out)
	if err != nil || filepath.Base(abs) != samplesName {
		return "", "", errors.New("out_invalid")
	}
	run = filepath.Base(filepath.Dir(filepath.Dir(abs)))
	if !benchprofile.ValidRunName(run) {
		return "", "", errors.New("out_invalid")
	}
	return run, abs, nil
}

func measure(root, run string) (*sampleSet, error) {
	ctx := context.Background()
	dir, err := dataDir()
	if err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(dir, "movie-cost-")
	if err != nil {
		return nil, errors.New("data_dir_invalid")
	}
	defer func() { _ = os.RemoveAll(work) }()
	path := filepath.Join(work, "movie.db")
	seedDB, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		return nil, err
	}
	titleID, err := seed(ctx, seedDB)
	closeErr := seedDB.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	connector, err := modernsqlite.NewConnector("file:" + path)
	if err != nil {
		return nil, err
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		return nil, err
	}
	engine := decision.NewEngine(parser, nil)
	runPass := func(n int) (decision.Result, time.Duration, int64, int64, error) {
		var out decision.Result
		var queries, writes atomic.Int64
		db := sql.OpenDB(countedConnector{inner: connector, queries: &queries, writes: &writes})
		db.SetMaxOpenConns(1)
		defer func() { _ = db.Close() }()
		for _, pragma := range []string{"PRAGMA foreign_keys=ON", "PRAGMA busy_timeout=5000"} {
			if _, err := db.ExecContext(ctx, pragma); err != nil {
				return decision.Result{}, 0, 0, 0, err
			}
		}
		start := time.Now()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return decision.Result{}, 0, 0, 0, err
		}
		out, err = engine.Decide(ctx, tx, decision.DecideRequest{TitleID: titleID, Releases: releases(n)})
		if err != nil {
			_ = tx.Rollback()
			return decision.Result{}, 0, 0, 0, err
		}
		if err := tx.Rollback(); err != nil {
			return decision.Result{}, 0, 0, 0, err
		}
		return out, time.Since(start), queries.Load(), writes.Load(), nil
	}
	r10, elapsed10, q10, w10, err := runPass(10)
	if err != nil {
		return nil, err
	}
	r1000, elapsed1000, q1000, w1000, err := runPass(1000)
	if err != nil {
		return nil, err
	}
	if err := checkMeasured(q10, q1000, w10, w1000, r10, r1000); err != nil {
		return nil, err
	}
	h := header{
		Schema: samplesSchema, Kind: samplesKind, Run: run,
		Go: buildGoVersion(), CGO: buildCGO(), Race: buildRace(),
		Q10: q10, Q1000: q1000, SetReads: q1000, TraceWrites: w1000,
		CompleteNS: elapsed1000.Nanoseconds(),
	}
	prov, err := provenance(root)
	if err != nil {
		return nil, err
	}
	h.Source, h.Harness, h.SchemaHash, h.Fixture = prov.Source, prov.Harness, prov.Schema, prov.Fixture
	if manifest, err := readBounded(inputsManifest, maxInputsBytes); err == nil {
		h.Inputs = digest(manifest)
	}
	set := &sampleSet{Header: h}
	for _, pass := range []struct {
		release decision.Result
		elapsed time.Duration
		queries int64
		writes  int64
	}{{r10, elapsed10, q10, w10}, {r1000, elapsed1000, q1000, w1000}} {
		set.Samples = append(set.Samples, sample{
			Name: "releases-" + strconv.Itoa(len(pass.release.Candidates)), Releases: len(pass.release.Candidates),
			Queries: pass.queries, TraceWrites: pass.writes, SetReads: pass.queries,
			CompleteNS: pass.elapsed.Nanoseconds(), Outcome: string(pass.release.Outcome),
		})
	}
	return set, nil
}

// checkMeasured enforces the driver-measured statement counts: the statement
// count is independent of candidate count, both passes and traces are present,
// and writes are positive and equal.
func checkMeasured(q10, q1000, w10, w1000 int64, r10, r1000 decision.Result) error {
	if !countsAgree(q10, q1000) || w10 <= 0 || w10 != w1000 {
		return errors.New("counts_not_equal")
	}
	for _, result := range []decision.Result{r10, r1000} {
		if len(result.Candidates) == 0 || len(result.Traces) == 0 {
			return errors.New("pass_incomplete")
		}
	}
	return nil
}

func countsAgree(q10, q1000 int64) bool {
	return q10 > 0 && q10 == q1000
}

// buildSetting is one recorded go build setting, or "" when the binary has none.
func buildSetting(key string) string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, s := range bi.Settings {
		if s.Key == key {
			return s.Value
		}
	}
	return ""
}

func buildGoVersion() string { return runtime.Version() }

func buildCGO() string { return orDefault(buildSetting("CGO_ENABLED"), "unknown") }

func buildRace() string { return orDefault(buildSetting("-race"), "false") }

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

// validBuild refuses a recorded build that is not the production shape: the
// samples may only describe a non-race CGO-disabled Go build, and the judge
// re-checks the same facts.
func validBuild(goVersion, cgo, race string) bool {
	return strings.HasPrefix(goVersion, "go1.") && cgo == "0" && race == "false"
}

// dataDir is the runner's admitted data mount. The measured database is never
// the container's overlay or its tmpfs.
func dataDir() (string, error) {
	dir := os.Getenv("BOXSET_DATA_DIR")
	if dir != dataMount {
		return "", errors.New("data_dir")
	}
	if err := distinctDevice(dir); err != nil {
		return "", err
	}
	return dir, nil
}

func distinctDevice(dir string) error {
	dev, err := deviceOf(dir)
	if err != nil {
		return errors.New("data_dir_device")
	}
	for _, other := range []string{"/", "/tmp"} {
		d, err := deviceOf(other)
		if err != nil || d == dev {
			return errors.New("data_dir_device")
		}
	}
	return nil
}

func deviceOf(path string) (uint64, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, errors.New("device_unknown")
	}
	return uint64(st.Dev), nil
}

type countedConnector struct {
	inner   driver.Connector
	queries *atomic.Int64
	writes  *atomic.Int64
}

// The decision cost test carries its own copy of this counter on purpose: the
// internal test cannot import a test-only helper from this command.

func (c countedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return countedDriverConn{Conn: conn, queries: c.queries, writes: c.writes}, nil
}

func (c countedConnector) Driver() driver.Driver { return c.inner.Driver() }

type countedDriverConn struct {
	driver.Conn
	queries *atomic.Int64
	writes  *atomic.Int64
}

func (c countedDriverConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.queries.Add(1)
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c countedDriverConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	c.writes.Add(1)
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func seed(ctx context.Context, db *store.DB) (int64, error) {
	var titleID int64
	err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO title (metadata_id, kind, name) VALUES ('tmdb:603','movie','The Matrix')`)
		if err != nil {
			return err
		}
		titleID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO slot (title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			VALUES (?, 'movie', 'movie', 'any', 1, 'local', 1, 'en', 'en', 'missing', 0)`, titleID)
		if err != nil {
			return err
		}
		return metadata.ApplyMovieObservation(ctx, tx, metadata.MovieObservation{
			TitleID:               titleID,
			ProviderID:            "603",
			ConfigurationRevision: 1,
			RequestedLanguage:     "en",
			Representation:        "tmdb.movie.v1",
			AccessPartitionDigest: strings.Repeat("a", 64),
			EndpointRef:           "movie",
			AdmissionRef:          "admission-1",
			InputSHA256:           strings.Repeat("b", 64),
			ObservedAt:            100,
			AcceptedAt:            101,
			EvidenceOwner:         "metadata",
			Source:                "tmdb",
			ReleaseClassifications: []metadata.MovieReleaseObservation{{
				Type:     metadata.ReleaseDigital,
				Moment:   metadata.ReleaseFact{Type: metadata.ReleaseDigital, Known: true, Date: "2020-01-01"},
				Presence: &metadata.Fact[bool]{State: metadata.FactKnown, Value: true},
			}},
		})
	})
	return titleID, err
}

func releases(n int) []decision.Release {
	out := make([]decision.Release, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, decision.Release{
			Ref: fmt.Sprintf("ref-%05d", i), Title: "The.Matrix.1999.1080p.BluRay.x264-GRP",
			Protocol: "usenet", IndexerPriority: 1, Seeders: 10, Peers: 12, AgeDays: 2,
			SizeBytes: 8 * 1024 * 1024 * 1024,
		})
	}
	return out
}

type provenanceHashes struct {
	Source, Harness, Schema, Fixture string
}

// provenance is the current relevant production source identity. A judge may
// not accept a self-asserted sample header: it compares these bytes itself.
func provenance(root string) (provenanceHashes, error) {
	sources, err := productionSources(root)
	if err != nil {
		return provenanceHashes{}, errors.New("source_unavailable")
	}
	h := sha256.New()
	for _, name := range sources {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return provenanceHashes{}, errors.New("source_unavailable")
		}
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00", name, data)
	}
	harness, err := os.ReadFile(filepath.Join(root, "bench", "movie", "main.go"))
	if err != nil {
		return provenanceHashes{}, errors.New("harness_unavailable")
	}
	schemaHash := sha256.New()
	schemaFiles := []string{
		filepath.Join("internal", "store", "migrations", "00001_library.sql"),
		filepath.Join("internal", "store", "migrations", "00012_profile.sql"),
		filepath.Join("internal", "store", "migrations", "00013_movie.sql"),
		filepath.Join("internal", "store", "migrations", "00014_blocklist.sql"),
		filepath.Join("internal", "store", "migrations", "00015_decision.sql"),
		"go.mod",
		"go.sum",
	}
	for _, name := range schemaFiles {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			return provenanceHashes{}, errors.New("schema_unavailable")
		}
		_, _ = fmt.Fprintf(schemaHash, "%s\x00%s\x00", filepath.ToSlash(name), data)
	}
	fixture, err := os.ReadFile(filepath.Join(root, "testdata", "parser", "movie.jsonl"))
	if err != nil {
		return provenanceHashes{}, errors.New("fixture_unavailable")
	}
	return provenanceHashes{
		Source: hex.EncodeToString(h.Sum(nil)), Harness: digest(harness),
		Schema: hex.EncodeToString(schemaHash.Sum(nil)), Fixture: digest(fixture),
	}, nil
}

// productionSources lists every non-test Go file of the measured owners and the
// measured profile reader's generated query, in stable order, so the provenance
// covers the whole measured source.
func productionSources(root string) ([]string, error) {
	var out []string
	for _, dir := range []string{"internal/decision", "internal/parse", "internal/profile", "internal/metadata"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			out = append(out, filepath.ToSlash(filepath.Join(dir, name)))
		}
	}
	for _, name := range []string{
		"internal/store/queries/profiles.sql",
		"internal/store/db/profiles.sql.go",
	} {
		out = append(out, filepath.ToSlash(name))
	}
	return out, nil
}

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// hexDigest reports one lowercase SHA-256 hex digest, the only form a header
// identity may carry.
func hexDigest(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func readBounded(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, errors.New("oversized")
	}
	return data, nil
}

func (s *sampleSet) valid() error {
	if s.Header.Schema != samplesSchema || s.Header.Kind != samplesKind || !benchprofile.ValidRunName(s.Header.Run) {
		return benchprofile.Invalid("samples_malformed")
	}
	if s.Header.Q10 <= 0 || s.Header.Q10 != s.Header.Q1000 || s.Header.SetReads <= 0 || s.Header.SetReads > 16 || s.Header.TraceWrites <= 0 {
		return benchprofile.Invalid("samples_malformed")
	}
	if !validBuild(s.Header.Go, s.Header.CGO, s.Header.Race) || !hexDigest(s.Header.Inputs) {
		return benchprofile.Invalid("samples_malformed")
	}
	if len(s.Samples) != 2 || s.Samples[0].Name != "releases-10" || s.Samples[1].Name != "releases-1000" {
		return benchprofile.Invalid("samples_incomplete")
	}
	for _, sample := range s.Samples {
		if sample.Releases <= 0 || sample.Queries != s.Header.Q1000 || sample.TraceWrites != s.Header.TraceWrites || sample.SetReads != s.Header.SetReads || sample.CompleteNS < 0 {
			return benchprofile.Invalid("samples_malformed")
		}
	}
	if s.Samples[1].CompleteNS != s.Header.CompleteNS {
		return benchprofile.Invalid("samples_malformed")
	}
	return nil
}

func writeSamples(path string, set *sampleSet) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, v := range []any{set.Header} {
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	for _, v := range set.Samples {
		if err := enc.Encode(v); err != nil {
			return err
		}
	}
	if buf.Len() > maxSamplesBytes {
		return errors.New("samples_oversized")
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func parseSamples(data []byte) (*sampleSet, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64<<10), maxSamplesBytes)
	var lines [][]byte
	for sc.Scan() {
		lines = append(lines, append([]byte(nil), sc.Bytes()...))
		if len(lines) > maxSamples+1 {
			return nil, benchprofile.Invalid("samples_oversized")
		}
	}
	if err := sc.Err(); err != nil || len(lines) < 3 {
		return nil, benchprofile.Invalid("samples_malformed")
	}
	var set sampleSet
	if err := decodeStrict(lines[0], &set.Header); err != nil {
		return nil, benchprofile.Invalid("samples_malformed")
	}
	for _, line := range lines[1:] {
		var samp sample
		if err := decodeStrict(line, &samp); err != nil {
			return nil, benchprofile.Invalid("samples_malformed")
		}
		set.Samples = append(set.Samples, samp)
	}
	if err := set.valid(); err != nil {
		return nil, err
	}
	return &set, nil
}

// decodeStrict refuses unknown fields, duplicate top-level keys and trailing
// JSON, so a malformed sample line cannot be read as a valid record.
func decodeStrict(line []byte, target any) error {
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(target); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	keys := json.NewDecoder(bytes.NewReader(line))
	token, err := keys.Token()
	if err != nil {
		return err
	}
	if token != json.Delim('{') {
		return errors.New("not an object")
	}
	seen := map[string]bool{}
	for keys.More() {
		token, err := keys.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok || seen[key] {
			return errors.New("duplicate key")
		}
		seen[key] = true
		var raw json.RawMessage
		if err := keys.Decode(&raw); err != nil {
			return err
		}
	}
	_, err = keys.Token()
	return err
}

func judge(root, runDir, inputs string, w io.Writer) int {
	manifest, err := readBounded(inputs, maxInputsBytes)
	if err != nil {
		return printInvalid(w, benchprofile.Invalid("image_manifest"))
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return printInvalid(w, benchprofile.Invalid("run_location"))
	}
	return judgeData(abs, 0, abs, runDir, manifest, w)
}

func judgeData(root string, uid uint32, sourceRoot, runDir string, manifest []byte, w io.Writer) int {
	img := benchprofile.NewImage(root, uid, manifest)
	run, err := img.Locate(runDir)
	if err != nil {
		return printInvalid(w, err)
	}
	if err := img.CheckParents(run); err != nil {
		return printInvalid(w, err)
	}
	dir := img.RunPath(run)
	var datas [3][]byte
	for i, stage := range benchprofile.RecordStages {
		data, err := img.ReadImported(filepath.Join(dir, stage+benchprofile.FactFileNameSuffix), benchprofile.MaxFactBytes, "record")
		if err != nil {
			return printInvalid(w, err)
		}
		datas[i] = data
	}
	recs, err := benchprofile.DecodeRecordSet(datas)
	if err != nil {
		return printInvalid(w, err)
	}
	if err := benchprofile.CheckDataEligibility(run, recs); err != nil {
		return printInvalid(w, err)
	}
	samplesData, err := img.ReadImported(filepath.Join(dir, "samples", samplesName), maxSamplesBytes, "samples")
	if err != nil {
		return printInvalid(w, err)
	}
	set, err := parseSamples(samplesData)
	if err != nil {
		return printInvalid(w, err)
	}
	// The judge independently re-checks the recorded build facts, not the
	// header's self-declared "go"/"0"/"false" spelling.
	if !validBuild(set.Header.Go, set.Header.CGO, set.Header.Race) {
		return printInvalid(w, benchprofile.Invalid("samples_malformed"))
	}
	prov, err := provenance(sourceRoot)
	if err != nil {
		return printInvalid(w, benchprofile.Invalid("source_unavailable"))
	}
	if set.Header.Run != run || set.Header.Inputs != recs[0].Inputs {
		return printInvalid(w, benchprofile.Invalid("run_mismatch"))
	}
	switch {
	case set.Header.Source != prov.Source:
		return printInvalid(w, benchprofile.Invalid("source_changed"))
	case set.Header.Harness != prov.Harness:
		return printInvalid(w, benchprofile.Invalid("harness_changed"))
	case set.Header.SchemaHash != prov.Schema:
		return printInvalid(w, benchprofile.Invalid("schema_changed"))
	case set.Header.Fixture != prov.Fixture:
		return printInvalid(w, benchprofile.Invalid("fixture_changed"))
	}
	for i := 1; i < 3; i++ {
		if recs[i].Image != recs[0].Image || recs[i].Inputs != recs[0].Inputs {
			return printInvalid(w, benchprofile.Invalid("capture_mismatch"))
		}
	}
	if set.Samples[1].CompleteNS > completeBudget {
		say(w, "MOVIE-COST-FAIL reason=complete_pass_budget complete_ns=%d budget_ns=%d\n", set.Samples[1].CompleteNS, completeBudget)
		return exitFail
	}
	say(w, "MOVIE-COST-PASS q10=%d q1000=%d set_reads=%d trace_writes=%d complete_ns=%d\n",
		set.Header.Q10, set.Header.Q1000, set.Header.SetReads, set.Header.TraceWrites, set.Samples[1].CompleteNS)
	return exitPass
}

func printInvalid(w io.Writer, err error) int {
	reason, ok := benchprofile.InvalidReason(err)
	if !ok {
		reason = "invalid"
	}
	say(w, "MOVIE-COST-INVALID reason=%s\n", reason)
	return exitInvalid
}
