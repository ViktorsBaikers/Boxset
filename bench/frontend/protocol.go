package main

// The wire, the identities, the metric judgment and the acceptance consumer of
// the frontend suites. The producer in web/scripts/frontend-sample.ts writes
// exactly this wire; the sole contract is bench/frontend/protocol.json, which
// both sides read before any assertion. Nothing here re-acquires samples or
// converts a raw failure into success: -accept judges the same original bytes.

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"math"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
)

const (
	maxSamplesBytes = 32 << 20
	maxLineBytes    = 16384
	maxRecords      = 32768
	maxInputsBytes  = 4 << 20
	maxPNGBytes     = 2097152
	maxChunkChars   = 8192
)

// protocol is the sole contract's judgment-relevant shape. The file itself is
// read through the immutable image; these constants are checked against it so
// a drifted contract refuses rather than answers.
type protocol struct {
	Schema     int              `json:"schema"`
	Kind       string           `json:"kind"`
	Spike      spikeSpec        `json:"spike"`
	Sample     sampleSpec       `json:"sample"`
	Geometry   geometrySpec     `json:"geometry"`
	Screenshot screenshotSpec   `json:"screenshot"`
	Acceptance acceptanceSpec   `json:"acceptance"`
	Shell      shellSpec        `json:"shell"`
	Sources    sourcesSpec      `json:"sources"`
	Golden     goldenSpec       `json:"golden"`

	sourceIDRE *regexp.Regexp
}

type spikeSpec struct {
	Rows             int64   `json:"rows"`
	Posters          int64   `json:"posters"`
	ActiveKeys       []int64 `json:"active_keys"`
	Events           int     `json:"events"`
	BurstWindowMS    int64   `json:"burst_window_ms"`
	RefetchWindowMS  int64   `json:"refetch_window_ms"`
	KeypressCount    int     `json:"keypress_count"`
	BurstCPURate     int64   `json:"burst_cpu_rate"`
	Phases           []string `json:"phases"`
	INPMedianCapMS   float64 `json:"inp_median_cap_ms"`
	AASpreadStopMS   float64 `json:"aa_spread_stop_ms"`
	HeapCapBytes     int64   `json:"heap_cap_bytes"`
	FlingCPURate     int64   `json:"fling_cpu_rate"`
	PassGate         string  `json:"pass_gate"`
}

type sampleSpec struct {
	Phases       []string          `json:"phases"`
	CPURates     []int64           `json:"cpu_rates"`
	SpikeMetrics map[string]string `json:"spike_metrics"`
	ShellMetrics map[string]string `json:"shell_metrics"`
}

type geometrySpec struct {
	RegionIDs    []string                    `json:"region_ids"`
	Viewports    map[string][2]int           `json:"viewports"`
	ViewportOrder []string                   `json:"viewport_order"`
	PNGNames     []string                    `json:"png_names"`
	Visibility   map[string]map[string]bool `json:"visibility"`
	MaxPNGBytes  int64                       `json:"max_png_bytes"`

	pngNameSet map[string]bool
}

type screenshotSpec struct {
	SubjectKeys        []string `json:"subject_keys"`
	SubjectViewportKeys []string `json:"subject_viewport_keys"`
	PassGate           string   `json:"pass_gate"`
}

type acceptanceSpec struct {
	ObservationKind string        `json:"observation_kind"`
	ObservationKeys []string      `json:"observation_keys"`
	AcceptGate      string        `json:"accept_gate"`
	Receipt         receiptSpec   `json:"receipt"`
}

type receiptSpec struct {
	Leaf             string   `json:"leaf"`
	MaxBytes         int64    `json:"max_bytes"`
	Keys             []string `json:"keys"`
	Kind             string   `json:"kind"`
	Decision         string   `json:"decision"`
	SourceIDPattern  string   `json:"source_id_pattern"`
	SourceIDMaxBytes int      `json:"source_id_max_bytes"`
	OwnerWordsMaxBytes int    `json:"owner_words_max_bytes"`
}

type shellSpec struct {
	Enforced        map[string]int64 `json:"enforced"`
	LocalesRequired int64            `json:"locales_required"`
	IdentityMetrics []string         `json:"identity_metrics"`
	PassGates       []string         `json:"pass_gates"`
}

type sourcesSpec struct {
	Prefixes     []string `json:"prefixes"`
	Files        []string `json:"files"`
	LockPath     string   `json:"lock_path"`
	ProtocolPath string   `json:"protocol_path"`
}

type goldenSpec struct {
	Run  string `json:"run"`
	Mark bool   `json:"mark"`
}

func loadProtocol(data []byte) (*protocol, error) {
	var p protocol
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, benchprofile.Invalid("protocol_malformed")
	}
	if p.Schema != 1 || p.Kind != "frontend-protocol" ||
		p.Spike.Rows != 100000 || p.Spike.Posters != 10000 || p.Spike.Events != 1000 ||
		p.Spike.HeapCapBytes != 150000000 || p.Spike.INPMedianCapMS != 100 ||
		p.Golden.Run != "bench-20000101T000001Z" || !p.Golden.Mark {
		return nil, benchprofile.Invalid("protocol_malformed")
	}
	if len(p.Sample.Phases) == 0 || len(p.Sample.CPURates) == 0 ||
		len(p.Sample.SpikeMetrics) == 0 || len(p.Sample.ShellMetrics) == 0 {
		return nil, benchprofile.Invalid("protocol_malformed")
	}
	// The canonical PNG names are exactly both sides of every viewport; the
	// judge never derives a viewport from an arbitrary name.
	p.Geometry.pngNameSet = make(map[string]bool, len(p.Geometry.PNGNames))
	want := make(map[string]bool, 2*len(p.Geometry.Viewports))
	for viewport := range p.Geometry.Viewports {
		want["baseline-"+viewport+".png"] = true
		want["actual-"+viewport+".png"] = true
	}
	if len(p.Geometry.PNGNames) != len(want) {
		return nil, benchprofile.Invalid("protocol_malformed")
	}
	for _, name := range p.Geometry.PNGNames {
		if !want[name] || p.Geometry.pngNameSet[name] {
			return nil, benchprofile.Invalid("protocol_malformed")
		}
		p.Geometry.pngNameSet[name] = true
	}
	if p.Acceptance.Receipt.SourceIDPattern == "" {
		return nil, benchprofile.Invalid("protocol_malformed")
	}
	sourceIDRE, err := regexp.Compile(p.Acceptance.Receipt.SourceIDPattern)
	if err != nil {
		return nil, benchprofile.Invalid("protocol_malformed")
	}
	p.sourceIDRE = sourceIDRE
	return &p, nil
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ---- strict wire ------------------------------------------------------------------

// objectFields decodes one JSON object with exactly keys, no duplicate key, no
// null value and nothing after it. The token walk is what catches duplicates:
// a map decode would silently fold them.
func objectFields(line []byte, keys []string, what string) (map[string]json.RawMessage, error) {
	allowed := make(map[string]bool, len(keys))
	for _, k := range keys {
		allowed[k] = true
	}
	fields := make(map[string]json.RawMessage, len(keys))
	dec := json.NewDecoder(bytes.NewReader(line))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, benchprofile.Invalid(what + "_malformed")
	}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, benchprofile.Invalid(what + "_malformed")
		}
		key, ok := keyTok.(string)
		if !ok || !allowed[key] {
			return nil, benchprofile.Invalid(what + "_malformed")
		}
		if _, dup := fields[key]; dup {
			return nil, benchprofile.Invalid(what + "_duplicate")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, benchprofile.Invalid(what + "_malformed")
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, benchprofile.Invalid(what + "_malformed")
		}
		fields[key] = raw
	}
	if _, err := dec.Token(); err != nil {
		return nil, benchprofile.Invalid(what + "_malformed")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, benchprofile.Invalid(what + "_malformed")
	}
	if len(fields) != len(keys) {
		return nil, benchprofile.Invalid(what + "_incomplete")
	}
	return fields, nil
}

func fieldString(fields map[string]json.RawMessage, key string) (string, error) {
	var s string
	if err := json.Unmarshal(fields[key], &s); err != nil {
		return "", benchprofile.Invalid("record_malformed")
	}
	return s, nil
}

func fieldBool(fields map[string]json.RawMessage, key string) (bool, error) {
	var b bool
	if err := json.Unmarshal(fields[key], &b); err != nil {
		return false, benchprofile.Invalid("record_malformed")
	}
	return b, nil
}

// fieldInt requires a nonnegative safe integer written without fraction or
// exponent: identity and count decisions never ride a float.
func fieldInt(fields map[string]json.RawMessage, key string) (int64, error) {
	raw := fields[key]
	if bytes.ContainsAny(raw, ".eE") {
		return 0, benchprofile.Invalid("record_malformed")
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n < 0 || n > 1<<53-1 {
		return 0, benchprofile.Invalid("record_malformed")
	}
	return n, nil
}

func fieldNumber(fields map[string]json.RawMessage, key string) (float64, error) {
	var f float64
	if err := json.Unmarshal(fields[key], &f); err != nil {
		return 0, benchprofile.Invalid("record_malformed")
	}
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, benchprofile.Invalid("record_malformed")
	}
	return f, nil
}

func fieldArray(fields map[string]json.RawMessage, key string) ([]json.RawMessage, error) {
	var arr []json.RawMessage
	if err := json.Unmarshal(fields[key], &arr); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	return arr, nil
}

type wireRecord struct {
	kind   string
	line   []byte
	fields map[string]json.RawMessage
}

type wire struct {
	header     map[string]json.RawMessage
	payload    []wireRecord
	samples    []byte
}

var headerKeys = []string{
	"kind", "schema", "suite", "run", "golden",
	"inputs_sha256", "protocol_sha256", "sources_sha256", "lock_sha256",
	"bun", "browser", "start_unix_ms", "end_unix_ms",
}

var terminalKeys = []string{"kind", "complete", "records", "payload_sha256"}

func parseWire(data []byte) (*wire, error) {
	if len(data) == 0 {
		return nil, benchprofile.Invalid("wire_incomplete")
	}
	if len(data) > maxSamplesBytes {
		return nil, benchprofile.Invalid("wire_oversized")
	}
	if data[len(data)-1] != '\n' {
		return nil, benchprofile.Invalid("wire_malformed")
	}
	lines := bytes.Split(data[:len(data)-1], []byte("\n"))
	if len(lines) > maxRecords {
		return nil, benchprofile.Invalid("wire_oversized")
	}
	for _, line := range lines {
		if len(line) == 0 || len(line) > maxLineBytes {
			return nil, benchprofile.Invalid("wire_malformed")
		}
	}
	header, err := objectFields(lines[0], headerKeys, "header")
	if err != nil {
		return nil, err
	}
	kind, _ := fieldString(header, "kind")
	schema, err := fieldInt(header, "schema")
	if err != nil || kind != "frontend" || schema != 1 {
		return nil, benchprofile.Invalid("header_malformed")
	}
	suite, _ := fieldString(header, "suite")
	if suite != "spike" && suite != "screenshot" && suite != "shell" {
		return nil, benchprofile.Invalid("header_malformed")
	}
	run, _ := fieldString(header, "run")
	if !benchprofile.ValidRunName(run) {
		return nil, benchprofile.Invalid("header_malformed")
	}
	if _, err := fieldBool(header, "golden"); err != nil {
		return nil, benchprofile.Invalid("header_malformed")
	}
	for _, key := range []string{"inputs_sha256", "protocol_sha256", "sources_sha256", "lock_sha256"} {
		s, _ := fieldString(header, key)
		if !benchprofile.IsLowerHex(s, 64) {
			return nil, benchprofile.Invalid("header_malformed")
		}
	}
	for _, key := range []string{"bun", "browser"} {
		s, _ := fieldString(header, key)
		if len(s) == 0 || len(s) > 64 || !isASCII(s) {
			return nil, benchprofile.Invalid("header_malformed")
		}
	}
	startMS, err := fieldInt(header, "start_unix_ms")
	if err != nil {
		return nil, benchprofile.Invalid("header_malformed")
	}
	endMS, err := fieldInt(header, "end_unix_ms")
	if err != nil || endMS < startMS {
		return nil, benchprofile.Invalid("header_malformed")
	}

	terminal, err := objectFields(lines[len(lines)-1], terminalKeys, "terminal")
	if err != nil {
		return nil, err
	}
	tKind, _ := fieldString(terminal, "kind")
	complete, err := fieldBool(terminal, "complete")
	if err != nil || tKind != "terminal" || !complete {
		return nil, benchprofile.Invalid("wire_malformed")
	}
	records, err := fieldInt(terminal, "records")
	if err != nil || records != int64(len(lines)) {
		return nil, benchprofile.Invalid("wire_hash")
	}
	payloadLines := lines[1 : len(lines)-1]
	var payloadBytes []byte
	for _, line := range payloadLines {
		payloadBytes = append(payloadBytes, line...)
		payloadBytes = append(payloadBytes, '\n')
	}
	payloadHash, _ := fieldString(terminal, "payload_sha256")
	if payloadHash != sha256Hex(payloadBytes) {
		return nil, benchprofile.Invalid("wire_hash")
	}

	w := &wire{header: header, samples: data}
	for _, line := range payloadLines {
		var probe struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(line, &probe); err != nil || probe.Kind == "" {
			return nil, benchprofile.Invalid("wire_malformed")
		}
		w.payload = append(w.payload, wireRecord{kind: probe.Kind, line: line})
	}
	return w, nil
}

func isASCII(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// ---- identities and eligibility -----------------------------------------------------

type runEvidence struct {
	facts      [3]benchprofile.Facts
	factBytes  [3][]byte
	golden     bool
	subject    map[string]any
}

// loadEvidence reads the host records the run is judged on: a golden run carries
// its committed envelope inside the wire; every other run reads the runner's
// three files through the immutable image. Eligibility is the shared predicate,
// never a self-asserted flag. The header run must name the located directory
// run, so golden self-consistency is reachable only inside the committed golden
// directory.
func loadEvidence(img *benchprofile.Image, p *protocol, w *wire, run string) (*runEvidence, error) {
	golden, _ := fieldBool(w.header, "golden")
	runName, _ := fieldString(w.header, "run")
	if runName != run {
		return nil, benchprofile.Invalid("run_mismatch")
	}
	if golden && run != p.Golden.Run {
		return nil, benchprofile.Invalid("golden_mismatch")
	}
	ev := &runEvidence{golden: golden}
	if golden {
		var host *wireRecord
		for i := range w.payload {
			if w.payload[i].kind == "host" {
				if host != nil {
					return nil, benchprofile.Invalid("wire_duplicate")
				}
				host = &w.payload[i]
			}
		}
		if host == nil {
			return nil, benchprofile.Invalid("wire_incomplete")
		}
		fields, err := objectFields(host.line, []string{"kind", "facts", "sources_sha256", "protocol_sha256", "lock_sha256"}, "host")
		if err != nil {
			return nil, err
		}
		facts, err := fieldArray(fields, "facts")
		if err != nil || len(facts) != 3 {
			return nil, benchprofile.Invalid("record_malformed")
		}
		for i, raw := range facts {
			rec, err := benchprofile.DecodeFacts(raw)
			if err != nil {
				return nil, err
			}
			ev.facts[i] = rec
			ev.factBytes[i] = raw
		}
		for _, key := range []string{"sources_sha256", "protocol_sha256", "lock_sha256"} {
			s, _ := fieldString(fields, key)
			if !benchprofile.IsLowerHex(s, 64) {
				return nil, benchprofile.Invalid("record_malformed")
			}
		}
	} else {
		// A measured run reads its facts from the image; an embedded host
		// envelope is golden-only evidence, never a second identity source.
		for i := range w.payload {
			if w.payload[i].kind == "host" {
				return nil, benchprofile.Invalid("identity_mixed")
			}
		}
		dir := img.RunPath(run)
		var datas [3][]byte
		for i, stage := range benchprofile.FactStages {
			data, err := img.ReadImported(filepath.Join(dir, stage+benchprofile.FactFileNameSuffix), benchprofile.MaxFactBytes, "record")
			if err != nil {
				return nil, err
			}
			datas[i] = data
		}
		recs, err := benchprofile.DecodeFactSet(datas)
		if err != nil {
			return nil, err
		}
		ev.facts = recs
		ev.factBytes = datas
	}
	if err := benchprofile.CheckEligibility(run, ev.facts); err != nil {
		return nil, err
	}
	return ev, nil
}

// checkIdentities binds the header to the host envelope and, for every
// non-golden run, to the judge's own image: inputs, protocol, lock and the
// admitted source subset. A golden run is checked self-consistently against its
// committed envelope only (DEC-019); the golden mark never waives eligibility.
func checkIdentities(img *benchprofile.Image, p *protocol, w *wire, ev *runEvidence, run string) error {
	headerHash := func(key string) string { s, _ := fieldString(w.header, key); return s }
	if headerHash("inputs_sha256") != ev.facts[0].Inputs {
		return benchprofile.Invalid("inputs_mismatch")
	}
	startMS, _ := fieldInt(w.header, "start_unix_ms")
	endMS, _ := fieldInt(w.header, "end_unix_ms")
	if startMS < ev.facts[0].StartUnix*1000 || endMS > ev.facts[2].EndUnix*1000 {
		return benchprofile.Invalid("window_mismatch")
	}
	if ev.golden {
		var host *wireRecord
		for i := range w.payload {
			if w.payload[i].kind == "host" {
				host = &w.payload[i]
			}
		}
		fields, err := objectFields(host.line, []string{"kind", "facts", "sources_sha256", "protocol_sha256", "lock_sha256"}, "host")
		if err != nil {
			return err
		}
		for _, key := range []string{"sources_sha256", "protocol_sha256", "lock_sha256"} {
			want, _ := fieldString(fields, key)
			if headerHash(key) != want {
				return benchprofile.Invalid(key[:len(key)-7] + "_mismatch")
			}
		}
		return nil
	}
	protocolBytes, err := readImageFile(img, p.Sources.ProtocolPath, maxLineBytes*64, "protocol")
	if err != nil {
		return err
	}
	if headerHash("protocol_sha256") != sha256Hex(protocolBytes) {
		return benchprofile.Invalid("protocol_mismatch")
	}
	lockBytes, err := readImageFile(img, p.Sources.LockPath, maxInputsBytes, "lock")
	if err != nil {
		return err
	}
	if headerHash("lock_sha256") != sha256Hex(lockBytes) {
		return benchprofile.Invalid("lock_mismatch")
	}
	if headerHash("sources_sha256") != sourcesSubsetSha256(img.Manifest, p) {
		return benchprofile.Invalid("sources_mismatch")
	}
	return nil
}

// readImageFile reads one of the image's own source files: regular, non-link,
// bounded, and byte-for-byte what the trusted manifest lists. Unlike imported
// run evidence, the image's source tree is boxset-owned, so owner equality is
// not the seal here — the manifest is.
func readImageFile(img *benchprofile.Image, rel string, max int64, what string) ([]byte, error) {
	data, _, err := benchprofile.ReadRegular(filepath.Join(img.Root, filepath.FromSlash(rel)), max, what)
	if err != nil {
		return nil, err
	}
	want := sha256Hex(data)
	path := "/src/" + rel
	n := 0
	for _, line := range bytes.Split(img.Manifest, []byte("\n")) {
		if len(line) > 66 && line[64] == ' ' && line[65] == ' ' && string(line[66:]) == path {
			if string(line[:64]) != want {
				return nil, benchprofile.Invalid("image_mismatch")
			}
			n++
		}
	}
	if n != 1 {
		return nil, benchprofile.Invalid("image_mismatch")
	}
	return data, nil
}

// sourcesSubsetSha256 recomputes the admitted source fingerprint from the
// image's own manifest: the same recipe the producer hashes.
func sourcesSubsetSha256(manifest []byte, p *protocol) string {
	type row struct{ hash, rel string }
	var rows []row
	for _, line := range bytes.Split(manifest, []byte("\n")) {
		if len(line) < 67 {
			continue
		}
		imagePath := string(line[66:])
		if !strings.HasPrefix(imagePath, "/src/") {
			continue
		}
		rel := imagePath[5:]
		admitted := false
		for _, f := range p.Sources.Files {
			if rel == f {
				admitted = true
			}
		}
		for _, prefix := range p.Sources.Prefixes {
			if strings.HasPrefix(rel, prefix) {
				admitted = true
			}
		}
		if admitted {
			rows = append(rows, row{string(line[:64]), rel})
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].rel < rows[j].rel })
	var b bytes.Buffer
	for _, r := range rows {
		fmt.Fprintf(&b, "%s  %s\n", r.hash, r.rel)
	}
	return sha256Hex(b.Bytes())
}

// ---- spike judgment -----------------------------------------------------------------

type burstRow struct {
	phase    string
	visit    int64
	eventKey []int64
	eventMS  []float64
	refetch  []struct{ key int64; ms float64 }
	keypress []struct{ id int64; ms, inp float64 }
}

func parseBurst(rec wireRecord, p *protocol) (*burstRow, error) {
	fields, err := objectFields(rec.line, []string{
		"kind", "visit", "phase", "cpu_rate", "active_keys", "event_key", "event_ms", "refetch", "keypress",
	}, "burst")
	if err != nil {
		return nil, err
	}
	b := &burstRow{}
	b.phase, _ = fieldString(fields, "phase")
	b.visit, err = fieldInt(fields, "visit")
	if err != nil {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	rate, err := fieldInt(fields, "cpu_rate")
	if err != nil || rate != p.Spike.BurstCPURate {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	active, err := fieldArray(fields, "active_keys")
	if err != nil || len(active) != len(p.Spike.ActiveKeys) {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	for i, raw := range active {
		n, err := parseIntRaw(raw)
		if err != nil || n != p.Spike.ActiveKeys[i] {
			return nil, benchprofile.Invalid("burst_malformed")
		}
	}
	keys, err := fieldArray(fields, "event_key")
	if err != nil {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	times, err := fieldArray(fields, "event_ms")
	if err != nil || len(keys) != len(times) {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	for i := range keys {
		k, err := parseIntRaw(keys[i])
		if err != nil || !slices.Contains(p.Spike.ActiveKeys, k) {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		ms, err := parseNumberRaw(times[i])
		if err != nil {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		b.eventKey = append(b.eventKey, k)
		b.eventMS = append(b.eventMS, ms)
	}
	refetches, err := fieldArray(fields, "refetch")
	if err != nil {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	for _, raw := range refetches {
		rf, err := objectFields(raw, []string{"key", "ms"}, "refetch")
		if err != nil {
			return nil, err
		}
		k, err := fieldInt(rf, "key")
		if err != nil || !slices.Contains(p.Spike.ActiveKeys, k) {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		ms, err := fieldNumber(rf, "ms")
		if err != nil {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		b.refetch = append(b.refetch, struct{ key int64; ms float64 }{k, ms})
	}
	presses, err := fieldArray(fields, "keypress")
	if err != nil || len(presses) != p.Spike.KeypressCount {
		return nil, benchprofile.Invalid("burst_malformed")
	}
	for _, raw := range presses {
		kp, err := objectFields(raw, []string{"id", "ms", "inp_ms"}, "keypress")
		if err != nil {
			return nil, err
		}
		id, err := fieldInt(kp, "id")
		if err != nil || id >= int64(p.Spike.KeypressCount) {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		ms, err := fieldNumber(kp, "ms")
		if err != nil {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		inp, err := fieldNumber(kp, "inp_ms")
		if err != nil {
			return nil, benchprofile.Invalid("burst_malformed")
		}
		b.keypress = append(b.keypress, struct{ id int64; ms, inp float64 }{id, ms, inp})
	}
	return b, nil
}

func parseIntRaw(raw json.RawMessage) (int64, error) {
	if bytes.ContainsAny(raw, ".eE") {
		return 0, benchprofile.Invalid("record_malformed")
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n < 0 {
		return 0, benchprofile.Invalid("record_malformed")
	}
	return n, nil
}

func parseNumberRaw(raw json.RawMessage) (float64, error) {
	var f float64
	if err := json.Unmarshal(raw, &f); err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0, benchprofile.Invalid("record_malformed")
	}
	return f, nil
}

func median(values []float64) float64 {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return sorted[len(sorted)/2]
}

type sampleRow struct {
	metric   string
	value    float64
	unit     string
	phase    string
	visit    int64
	sequence int64
	cpuRate  int64
}

var sampleKeys = []string{
	"kind", "visit", "phase", "metric", "value", "unit", "cpu_rate", "sequence", "interaction_id", "start_ms", "end_ms",
}

func parseSample(rec wireRecord, p *protocol) (*sampleRow, error) {
	fields, err := objectFields(rec.line, sampleKeys, "sample")
	if err != nil {
		return nil, err
	}
	s := &sampleRow{}
	s.metric, _ = fieldString(fields, "metric")
	s.unit, _ = fieldString(fields, "unit")
	s.phase, _ = fieldString(fields, "phase")
	unit, known := p.Sample.SpikeMetrics[s.metric]
	if !known {
		unit, known = p.Sample.ShellMetrics[s.metric]
	}
	if !known || s.unit != unit {
		return nil, benchprofile.Invalid("record_malformed")
	}
	s.value, err = fieldNumber(fields, "value")
	if err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if s.visit, err = fieldInt(fields, "visit"); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if s.sequence, err = fieldInt(fields, "sequence"); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if s.cpuRate, err = fieldInt(fields, "cpu_rate"); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if !slices.Contains(p.Sample.CPURates, s.cpuRate) || !slices.Contains(p.Sample.Phases, s.phase) {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if _, err := fieldInt(fields, "interaction_id"); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if _, err := fieldNumber(fields, "start_ms"); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	if _, err := fieldNumber(fields, "end_ms"); err != nil {
		return nil, benchprofile.Invalid("record_malformed")
	}
	return s, nil
}

// judgeSpike applies the recorded AC-010 arithmetic: exactly 1000 events in one
// 1000 ms window per phase, at most one refetch per active key per 250 ms, the
// median of five keypress INPs in one burst, the A/A spread stop, the heap cap
// after one forced GC and a present positive fling duration with no ms cap.
func judgeSpike(w *wire, p *protocol) (string, string, []string) {
	var bursts []*burstRow
	var samples []*sampleRow
	seen := map[string]*sampleRow{}
	for _, rec := range w.payload {
		switch rec.kind {
		case "burst":
			b, err := parseBurst(rec, p)
			if err != nil {
				return "INVALID", err.Error(), nil
			}
			bursts = append(bursts, b)
		case "sample":
			s, err := parseSample(rec, p)
			if err != nil {
				return "INVALID", err.Error(), nil
			}
			if _, dup := seen[s.metric]; dup {
				return "INVALID", "wire_duplicate", nil
			}
			seen[s.metric] = s
			samples = append(samples, s)
		default:
			return "INVALID", "wire_order", nil
		}
	}
	if len(bursts) != len(p.Spike.Phases) {
		return "INVALID", "wire_incomplete", nil
	}
	for i, b := range bursts {
		if b.phase != p.Spike.Phases[i] || b.visit != int64(i+1) {
			return "INVALID", "wire_order", nil
		}
	}
	lastSeq := int64(-1)
	for _, s := range samples {
		if s.sequence <= lastSeq {
			return "INVALID", "wire_order", nil
		}
		lastSeq = s.sequence
	}
	find := func(metric string) *sampleRow { return seen[metric] }
	fail := func(reason string) (string, string, []string) {
		return "FAIL", reason, nil
	}
	if s := find("rows"); s == nil || s.value != float64(p.Spike.Rows) || s.unit != "count" {
		return fail("scale_rows")
	}
	if s := find("posters"); s == nil || s.value != float64(p.Spike.Posters) || s.unit != "count" {
		return fail("scale_posters")
	}
	medians := make([]float64, len(bursts))
	for i, b := range bursts {
		if len(b.eventMS) != p.Spike.Events {
			return fail("burst_events")
		}
		lo, hi := b.eventMS[0], b.eventMS[0]
		for _, ms := range b.eventMS {
			lo = math.Min(lo, ms)
			hi = math.Max(hi, ms)
		}
		if hi-lo > float64(p.Spike.BurstWindowMS) {
			return fail("burst_window")
		}
		byKey := map[int64][]float64{}
		for _, rf := range b.refetch {
			byKey[rf.key] = append(byKey[rf.key], rf.ms)
		}
		for _, times := range byKey {
			sort.Float64s(times)
			for j := 1; j < len(times); j++ {
				if times[j]-times[j-1] < float64(p.Spike.RefetchWindowMS) {
					return fail("refetch_cap")
				}
			}
		}
		seenPressIDs := map[int64]bool{}
		var inps []float64
		for _, kp := range b.keypress {
			if seenPressIDs[kp.id] || kp.ms < lo || kp.ms > hi {
				return "INVALID", "burst_malformed", nil
			}
			seenPressIDs[kp.id] = true
			inps = append(inps, kp.inp)
		}
		medians[i] = median(inps)
	}
	spread := math.Abs(medians[0] - medians[1])
	if spread >= p.Spike.AASpreadStopMS {
		return fail("aa_spread")
	}
	if medians[2] > p.Spike.INPMedianCapMS {
		return fail("median_inp")
	}
	heap := find("heap_bytes")
	if heap == nil || heap.unit != "bytes" || heap.value > float64(p.Spike.HeapCapBytes) {
		return fail("heap_cap")
	}
	fling := find("fling_ms")
	if fling == nil || fling.unit != "ms" || fling.value <= 0 || fling.cpuRate != p.Spike.FlingCPURate {
		return fail("fling_missing")
	}
	report := []string{
		fmt.Sprintf("FRONTEND-SPIKE verdict=PASS median_inp_ms=%s aa_spread_ms=%s heap_bytes=%s fling_ms=%s",
			formatNumber(medians[2]), formatNumber(spread), formatNumber(heap.value), formatNumber(fling.value)),
		p.Spike.PassGate,
	}
	return "PASS", "", report
}

func formatNumber(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// ---- screenshot judgment --------------------------------------------------------------

type pngObject struct {
	name   string
	bytes  []byte
	sha256 string
	width  int
	height int
}

type geometryRow struct {
	rec      wireRecord
	name     string
	viewport string
	pngSHA   string
	regions  []struct {
		id      string
		visible bool
		rect    []int64
	}
}

func parseGeometry(rec wireRecord, p *protocol) (*geometryRow, error) {
	fields, err := objectFields(rec.line, []string{"kind", "name", "viewport", "png_sha256", "regions"}, "geometry")
	if err != nil {
		return nil, err
	}
	g := &geometryRow{rec: rec}
	g.name, _ = fieldString(fields, "name")
	g.viewport, _ = fieldString(fields, "viewport")
	hash, _ := fieldString(fields, "png_sha256")
	g.pngSHA = hash
	if !benchprofile.IsLowerHex(hash, 64) {
		return nil, benchprofile.Invalid("geometry_malformed")
	}
	size, ok := p.Geometry.Viewports[g.viewport]
	if !ok {
		return nil, benchprofile.Invalid("geometry_malformed")
	}
	if !p.Geometry.pngNameSet[g.name] ||
		(g.name != "baseline-"+g.viewport+".png" && g.name != "actual-"+g.viewport+".png") {
		return nil, benchprofile.Invalid("geometry_malformed")
	}
	regions, err := fieldArray(fields, "regions")
	if err != nil || len(regions) != len(p.Geometry.RegionIDs) {
		return nil, benchprofile.Invalid("geometry_malformed")
	}
	for i, raw := range regions {
		rf, err := objectFields(raw, []string{"id", "visible", "rect"}, "region")
		if err != nil {
			return nil, err
		}
		id, _ := fieldString(rf, "id")
		if id != p.Geometry.RegionIDs[i] {
			return nil, benchprofile.Invalid("geometry_malformed")
		}
		visible, err := fieldBool(rf, "visible")
		if err != nil {
			return nil, benchprofile.Invalid("geometry_malformed")
		}
		rectRaw, err := fieldArray(rf, "rect")
		if err != nil {
			return nil, benchprofile.Invalid("geometry_malformed")
		}
		var rect []int64
		if visible {
			if len(rectRaw) != 4 {
				return nil, benchprofile.Invalid("geometry_malformed")
			}
			for _, v := range rectRaw {
				n, err := parseIntRaw(v)
				if err != nil {
					return nil, benchprofile.Invalid("geometry_malformed")
				}
				rect = append(rect, n)
			}
			x, y, w, h := rect[0], rect[1], rect[2], rect[3]
			if w <= 0 || h <= 0 || x < 0 || y < 0 || x+w > int64(size[0]) || y+h > int64(size[1]) {
				return nil, benchprofile.Invalid("geometry_malformed")
			}
		} else if len(rectRaw) != 0 {
			return nil, benchprofile.Invalid("geometry_malformed")
		}
		g.regions = append(g.regions, struct {
			id      string
			visible bool
			rect    []int64
		}{id, visible, rect})
	}
	return g, nil
}

func unionMembership(g *geometryRow, width, height int) []byte {
	m := make([]byte, width*height)
	for _, region := range g.regions {
		if !region.visible {
			continue
		}
		x, y, w, h := int(region.rect[0]), int(region.rect[1]), int(region.rect[2]), int(region.rect[3])
		for row := y; row < y+h; row++ {
			for col := x; col < x+w; col++ {
				m[row*width+col] = 1
			}
		}
	}
	return m
}

func maskSha256(viewport, baselineHash, actualHash string, membership []byte) string {
	prefix := fmt.Sprintf("%s\n%s\n%s\n", viewport, baselineHash, actualHash)
	return sha256Hex(append([]byte(prefix), membership...))
}

type viewportResult struct {
	viewport       string
	baselinePNG    string
	actualPNG      string
	baselineGeom   string
	actualGeom     string
	mask           string
	numerator      int64
	denominator    int64
	verdict        string
	reason         string
}

// judgeScreenshot builds M from the reference geometry only, counts changed
// owned pixels against the decoded PNGs and applies 50*numerator<=denominator.
// Missing required actual chrome is FAIL shell_region_missing; it can never be
// approved away.
func judgeScreenshot(w *wire, p *protocol) (string, string, []string, []viewportResult, error) {
	geoms := map[string]*geometryRow{}
	pngs := map[string]*pngObject{}
	var pending *pngObject
	var chunkIndex int
	for _, rec := range w.payload {
		switch rec.kind {
		case "host":
			continue
		case "geometry":
			g, err := parseGeometry(rec, p)
			if err != nil {
				return "INVALID", "", nil, nil, err
			}
			if _, dup := geoms[g.name]; dup {
				return "INVALID", "", nil, nil, benchprofile.Invalid("wire_duplicate")
			}
			geoms[g.name] = g
			pending = nil
		case "png":
			fields, err := objectFields(rec.line, []string{"kind", "name", "index", "data"}, "png")
			if err != nil {
				return "INVALID", "", nil, nil, err
			}
			name, _ := fieldString(fields, "name")
			if !p.Geometry.pngNameSet[name] {
				return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
			}
			index, err := fieldInt(fields, "index")
			if err != nil {
				return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
			}
			data, _ := fieldString(fields, "data")
			if len(data) == 0 || len(data) > maxChunkChars {
				return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
			}
			raw, err := base64.StdEncoding.Strict().DecodeString(data)
			if err != nil {
				return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
			}
			obj, ok := pngs[name]
			if !ok {
				if index != 0 {
					return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
				}
				obj = &pngObject{name: name}
				pngs[name] = obj
				pending = obj
				chunkIndex = 0
			}
			if pending != obj || int(index) != chunkIndex {
				return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
			}
			obj.bytes = append(obj.bytes, raw...)
			if int64(len(obj.bytes)) > maxPNGBytes {
				return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
			}
			chunkIndex++
		default:
			return "INVALID", "", nil, nil, benchprofile.Invalid("wire_order")
		}
	}
	if len(geoms) != len(p.Geometry.PNGNames) || len(pngs) != len(p.Geometry.PNGNames) {
		return "INVALID", "", nil, nil, benchprofile.Invalid("wire_incomplete")
	}
	for name, obj := range pngs {
		obj.sha256 = sha256Hex(obj.bytes)
		cfg, err := png.DecodeConfig(bytes.NewReader(obj.bytes))
		if err != nil {
			return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
		}
		obj.width, obj.height = cfg.Width, cfg.Height
		viewport := strings.TrimSuffix(strings.TrimPrefix(name, "baseline-"), ".png")
		if strings.HasPrefix(name, "actual-") {
			viewport = strings.TrimSuffix(strings.TrimPrefix(name, "actual-"), ".png")
		}
		size, ok := p.Geometry.Viewports[viewport]
		if !ok || cfg.Width != size[0] || cfg.Height != size[1] {
			return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
		}
		g, ok := geoms[name]
		if !ok || g.viewport != viewport {
			return "INVALID", "", nil, nil, benchprofile.Invalid("geometry_malformed")
		}
		hash := g.pngSHA
		if hash != obj.sha256 {
			return "INVALID", "", nil, nil, benchprofile.Invalid("geometry_malformed")
		}
	}
	var results []viewportResult
	overall, firstReason := "PASS", ""
	for _, viewport := range p.Geometry.ViewportOrder {
		size := p.Geometry.Viewports[viewport]
		baseName := "baseline-" + viewport + ".png"
		actName := "actual-" + viewport + ".png"
		baseGeom, actGeom := geoms[baseName], geoms[actName]
		// The reference must match the fixed visibility matrix; the actual may
		// differ, but required chrome that is missing fails the run.
		for _, region := range baseGeom.regions {
			if region.visible != p.Geometry.Visibility[viewport][region.id] {
				return "INVALID", "", nil, nil, benchprofile.Invalid("geometry_malformed")
			}
		}
		missing := false
		for _, region := range actGeom.regions {
			if p.Geometry.Visibility[viewport][region.id] && !region.visible {
				missing = true
			}
		}
		membership := unionMembership(baseGeom, size[0], size[1])
		denominator := int64(0)
		for _, v := range membership {
			denominator += int64(v)
		}
		if denominator <= 0 || denominator > int64(size[0]*size[1]) {
			return "INVALID", "", nil, nil, benchprofile.Invalid("geometry_malformed")
		}
		baseImg, err := png.Decode(bytes.NewReader(pngs[baseName].bytes))
		if err != nil {
			return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
		}
		actImg, err := png.Decode(bytes.NewReader(pngs[actName].bytes))
		if err != nil {
			return "INVALID", "", nil, nil, benchprofile.Invalid("png_malformed")
		}
		numerator := int64(0)
		for row := range size[1] {
			for col := range size[0] {
				if membership[row*size[0]+col] == 0 {
					continue
				}
				br, bg, bb, ba := baseImg.At(col, row).RGBA()
				ar, ag, ab, aa := actImg.At(col, row).RGBA()
				if br != ar || bg != ag || bb != ab || ba != aa {
					numerator++
				}
			}
		}
		verdict, reason := "PASS", ""
		switch {
		case missing:
			verdict, reason = "FAIL", "shell_region_missing"
		case 50*numerator > denominator:
			verdict, reason = "FAIL", "screenshot_diff"
		}
		if verdict == "FAIL" && overall == "PASS" {
			overall, firstReason = "FAIL", reason
		}
		if verdict == "FAIL" && reason == "shell_region_missing" && firstReason != "shell_region_missing" {
			firstReason = "shell_region_missing"
		}
		results = append(results, viewportResult{
			viewport:     viewport,
			baselinePNG:  pngs[baseName].sha256,
			actualPNG:    pngs[actName].sha256,
			baselineGeom: sha256Hex(baseGeom.rec.line),
			actualGeom:   sha256Hex(actGeom.rec.line),
			mask:         maskSha256(viewport, pngs[baseName].sha256, pngs[actName].sha256, membership),
			numerator:    numerator,
			denominator:  denominator,
			verdict:      verdict,
			reason:       reason,
		})
	}
	var report []string
	for _, r := range results {
		report = append(report, fmt.Sprintf(
			"viewport=%s numerator=%d denominator=%d ratio=%.6f verdict=%s reason=%s mask_sha256=%s",
			r.viewport, r.numerator, r.denominator, float64(r.numerator)/float64(r.denominator), r.verdict, r.reason, r.mask))
	}
	return overall, firstReason, report, results, nil
}

// canonicalSubject serializes the finite screenshot subject in the protocol's
// fixed key order. Integer counts drive identity; the ratio is report-only.
func canonicalSubject(p *protocol, w *wire, ev *runEvidence, run, verdict, reason string, results []viewportResult) (string, string) {
	headerStr := func(key string) string { s, _ := fieldString(w.header, key); return s }
	var viewports []any
	for _, r := range results {
		viewports = append(viewports, orderedMap(p.Screenshot.SubjectViewportKeys, map[string]any{
			"viewport":                r.viewport,
			"baseline_png_sha256":     r.baselinePNG,
			"actual_png_sha256":       r.actualPNG,
			"baseline_geometry_sha256": r.baselineGeom,
			"actual_geometry_sha256":  r.actualGeom,
			"mask_sha256":             r.mask,
			"numerator":               r.numerator,
			"denominator":             r.denominator,
			"verdict":                 r.verdict,
			"reason":                  r.reason,
		}))
	}
	subject := orderedMap(p.Screenshot.SubjectKeys, map[string]any{
		"schema":          1,
		"suite":           "screenshot",
		"run":             run,
		"image":           ev.facts[0].Image,
		"inputs_sha256":   headerStr("inputs_sha256"),
		"sources_sha256":  headerStr("sources_sha256"),
		"protocol_sha256": headerStr("protocol_sha256"),
		"lock_sha256":     headerStr("lock_sha256"),
		"bun":             headerStr("bun"),
		"browser":         headerStr("browser"),
		"before_sha256":   sha256Hex(ev.factBytes[0]),
		"during_sha256":   sha256Hex(ev.factBytes[1]),
		"after_sha256":    sha256Hex(ev.factBytes[2]),
		"samples_sha256":  sha256Hex(w.samples),
		"raw_verdict":     verdict,
		"raw_reason":      reason,
		"qualification":   "eligible",
		"viewports":       viewports,
	})
	data, _ := json.Marshal(subject)
	data = append(data, '\n')
	return string(data), sha256Hex(data)
}

// orderedMap marshals exactly keys in order; the subject's identity depends on
// the byte order, not on map iteration.
type orderedMapType struct {
	keys   []string
	values map[string]any
}

func orderedMap(keys []string, values map[string]any) *orderedMapType {
	return &orderedMapType{keys: keys, values: values}
}

func (o *orderedMapType) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(key)
		b.Write(k)
		b.WriteByte(':')
		v, err := json.Marshal(o.values[key])
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// ---- shell judgment -----------------------------------------------------------------

func judgeShell(w *wire, p *protocol) (string, string, []string) {
	seen := map[string]*sampleRow{}
	for _, rec := range w.payload {
		if rec.kind != "sample" {
			return "INVALID", "wire_order", nil
		}
		s, err := parseSample(rec, p)
		if err != nil {
			return "INVALID", err.Error(), nil
		}
		if _, dup := seen[s.metric]; dup {
			return "INVALID", "wire_duplicate", nil
		}
		seen[s.metric] = s
	}
	required := []string{"lcp_ms", "cls", "warm_nav_ms", "inp_p75_ms", "scroll_fps", "shell_js_bytes", "heap_bytes", "locales"}
	required = append(required, p.Shell.IdentityMetrics...)
	for _, metric := range required {
		if seen[metric] == nil {
			return "FAIL", "report_incomplete", nil
		}
	}
	for metric, cap := range p.Shell.Enforced {
		if seen[metric].value > float64(cap) {
			return "FAIL", "shell_js", nil
		}
	}
	if seen["locales"].value != float64(p.Shell.LocalesRequired) {
		return "FAIL", "locales", nil
	}
	for _, metric := range p.Shell.IdentityMetrics {
		v := seen[metric].value
		if v != 0 && v != 1 {
			return "FAIL", "identity_pass", nil
		}
	}
	report := []string{fmt.Sprintf("FRONTEND-SHELL verdict=PASS shell_js_bytes=%s locales=%s",
		formatNumber(seen["shell_js_bytes"].value), formatNumber(seen["locales"].value))}
	report = append(report, p.Shell.PassGates...)
	return "PASS", "", report
}

// ---- acceptance ---------------------------------------------------------------------

type acceptanceObservation struct {
	Kind              string `json:"kind"`
	Schema            int    `json:"schema"`
	SubjectSHA256     string `json:"subject_sha256"`
	RawVerdict        string `json:"raw_verdict"`
	AcceptanceVerdict string `json:"acceptance_verdict"`
	Reason            string `json:"reason"`
	ApprovalSHA256    string `json:"approval_sha256"`
}

// validateReceipt checks the bounded inert receipt against the recomputed
// subject and the controller's pin. It validates shape and binding only: the
// human source behind source_id is the controller's admission, never inferred
// here from a file flag, a hash or an answered_by field.
func validateReceipt(data []byte, p *protocol, run, subjectSHA, pin string) error {
	if sha256Hex(data) != pin {
		return benchprofile.Invalid("approval_invalid")
	}
	fields, err := objectFields(data, p.Acceptance.Receipt.Keys, "approval")
	if err != nil {
		return benchprofile.Invalid("approval_invalid")
	}
	schema, err := fieldInt(fields, "schema")
	if err != nil || schema != 1 {
		return benchprofile.Invalid("approval_invalid")
	}
	kind, _ := fieldString(fields, "kind")
	decision, _ := fieldString(fields, "decision")
	if kind != p.Acceptance.Receipt.Kind || decision != p.Acceptance.Receipt.Decision {
		return benchprofile.Invalid("approval_invalid")
	}
	subject, _ := fieldString(fields, "subject_sha256")
	if subject != subjectSHA {
		return benchprofile.Invalid("approval_invalid")
	}
	sourceID, _ := fieldString(fields, "source_id")
	if len(sourceID) == 0 || len(sourceID) > p.Acceptance.Receipt.SourceIDMaxBytes ||
		!isASCII(sourceID) || !p.sourceIDRE.MatchString(sourceID) {
		return benchprofile.Invalid("approval_invalid")
	}
	words, _ := fieldString(fields, "owner_words")
	trimmed := strings.TrimSpace(words)
	if len(trimmed) == 0 || len(words) > p.Acceptance.Receipt.OwnerWordsMaxBytes || !strings.Contains(words, run) {
		return benchprofile.Invalid("approval_invalid")
	}
	return nil
}
