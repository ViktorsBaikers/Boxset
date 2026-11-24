package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/bench/internal/benchprofile"
)

// The samples below are synthetic: their values are chosen, never measured.
// Every test gets an image of its own — a temporary /src whose run files are
// published the way the image holds them (files 0444, run and samples
// directories 0555, the ancestors sticky) and whose manifest lists them — so
// the judge is exercised through the same reader a recorded run must pass.
// Both this file and the host provider tests read the sole protocol.json first.
const (
	testRun   = "bench-20261017T101500Z"
	goldenRun = "bench-20000101T000001Z"
)

var (
	testImage  = "sha256:" + strings.Repeat("a", 64)
	testInputs = strings.Repeat("b", 64)
)

var testBase = time.Date(2026, 10, 17, 10, 15, 0, 0, time.UTC).Unix()

func repoProtocolBytes(t *testing.T) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "bench", "frontend", "protocol.json"))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func testProtocol(t *testing.T) *protocol {
	t.Helper()
	p, err := loadProtocol(repoProtocolBytes(t))
	if err != nil {
		t.Fatalf("sole protocol refused: %v", err)
	}
	return p
}

// validFacts is an independent serialized control: four physical same-NUMA
// cores, no foreign workload, 4 GiB with no container swap, no swap activity,
// a read-only empty ext4 NVMe /config and one UTC date.
func validFacts(stage string) benchprofile.Facts {
	f := benchprofile.Facts{
		Envelope: benchprofile.Envelope{Schema: benchprofile.FactSchema, Stage: stage, Run: testRun, Image: testImage, Inputs: testInputs},
		Host: benchprofile.Host{
			StartUnix: testBase, EndUnix: testBase, Observations: 1,
			CPUs: 4, Cores: 4, ThreadsPerCoreMax: 2, SiblingsOutsideSet: 4, NUMANodes: 1,
			Load1MilliMax: 20, MemAvailableKiBMin: 16 << 20,
			SwapInStart: 7, SwapInEnd: 7, SwapOutStart: 9, SwapOutEnd: 9,
			MemLimitBytes: benchprofile.RequiredMemory, MemSwapLimitBytes: benchprofile.RequiredMemory, CpusetMatches: true,
			ConfigFS: benchprofile.ConfigFSExt4, ConfigNVMe: true, ConfigEmpty: true, ConfigReadOnly: true,
		},
	}
	switch stage {
	case benchprofile.StageDuring:
		f.Host.StartUnix, f.Host.EndUnix, f.Host.Observations = testBase+1, testBase+9, 9
	case benchprofile.StageAfter:
		f.Host.StartUnix, f.Host.EndUnix = testBase+10, testBase+10
	}
	return f
}

func validFactSet() [3]benchprofile.Facts {
	return [3]benchprofile.Facts{validFacts(benchprofile.StageBefore), validFacts(benchprofile.StageDuring), validFacts(benchprofile.StageAfter)}
}

func factsJSON(t *testing.T, f benchprofile.Facts) []byte {
	t.Helper()
	data, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// testEnv is a fresh staged image: the caller owns it, so uid equality is the
// caller's, exactly as the access judge tests stage theirs.
func testEnv(t *testing.T) (*benchprofile.Image, string) {
	t.Helper()
	root := t.TempDir()
	data := filepath.Join(root, "docs", "spikes", "data")
	if err := os.MkdirAll(data, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{root, filepath.Join(root, "docs"), filepath.Join(root, "docs", "spikes"), data} {
		if err := os.Chmod(d, os.ModeSticky|0o777); err != nil {
			t.Fatal(err)
		}
	}
	// The judge reads its own protocol and the lock through the image.
	if err := os.MkdirAll(filepath.Join(root, "bench", "frontend"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bench", "frontend", "protocol.json"), repoProtocolBytes(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "bench", "frontend", "protocol.json"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "web", "bun.lock"), []byte("synthetic lock fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root, "web", "bun.lock"), 0o444); err != nil {
		t.Fatal(err)
	}
	return benchprofile.NewImage(root, uint32(os.Getuid()), nil), root
}

func syncManifest(t *testing.T, img *benchprofile.Image) {
	t.Helper()
	var b bytes.Buffer
	err := filepath.WalkDir(img.Root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(img.Root, p)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "%s  /src/%s\n", sha256Hex(data), filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	img.Manifest = b.Bytes()
}

// publishRun writes one run's files, locks them the way the image does and
// lists them in the manifest. It returns the run directory.
func publishRun(t *testing.T, img *benchprofile.Image, run string, files map[string][]byte) string {
	t.Helper()
	dir := img.RunPath(run)
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{filepath.Join(dir, "samples"), dir} {
		if _, err := os.Stat(d); err == nil {
			if err := os.Chmod(d, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(d, 0o755) })
		}
	}
	syncManifest(t, img)
	return dir
}

// ---- synthetic spike wire -----------------------------------------------------------

type spikeOptions struct {
	median     float64
	aaMedian   float64
	aa2Median  float64
	heap       float64
	fling      float64
	noFling    bool
	events     int
	window     float64
	refetchGap float64
	rows       float64
	posters    float64
	pressOut   bool
	noBursts   bool
	presses    int
	dupPressID bool
	dupMetric  bool
	badSample  string
}

func defaultSpikeOptions() spikeOptions {
	return spikeOptions{median: 40, aaMedian: 40, aa2Median: 40, heap: 90000000, fling: 800, events: 1000, window: 1000, refetchGap: 250, rows: 100000, posters: 10000, presses: 5}
}

func spikeWire(t *testing.T, p *protocol, run string, opts spikeOptions) []byte {
	t.Helper()
	header := map[string]any{
		"kind": "frontend", "schema": 1, "suite": "spike", "run": run, "golden": false,
		"inputs_sha256": testInputs, "protocol_sha256": sha256Hex(repoProtocolBytes(t)),
		"sources_sha256": "", "lock_sha256": sha256Hex([]byte("synthetic lock fixture\n")),
		"bun": "1.4.3", "browser": "chromium-test",
		"start_unix_ms": (testBase + 2) * 1000, "end_unix_ms": (testBase + 8) * 1000,
	}
	var payload []map[string]any
	if !opts.noBursts {
		for i, phase := range p.Spike.Phases {
			median := opts.aaMedian
			if phase == "aa2" {
				median = opts.aa2Median
			}
			if phase == "measured" {
				median = opts.median
			}
			var eventKey []int
			var eventMS []float64
			for j := 0; j < opts.events; j++ {
				eventKey = append(eventKey, j%4)
				eventMS = append(eventMS, math.Round(float64(j)*opts.window/float64(maxInt(opts.events-1, 1))))
			}
			var refetch []map[string]any
			for k := 0; k < 4; k++ {
				for at := 0.0; at <= opts.window; at += opts.refetchGap {
					refetch = append(refetch, map[string]any{"key": k, "ms": at})
				}
			}
			var keypress []map[string]any
			for j := range opts.presses {
				ms := float64(100 + j*150)
				if opts.pressOut && j == 4 {
					ms = opts.window + 500
				}
				id := j
				if opts.dupPressID && j == opts.presses-1 {
					id = 0
				}
				keypress = append(keypress, map[string]any{"id": id, "ms": ms, "inp_ms": median})
			}
			payload = append(payload, map[string]any{
				"kind": "burst", "visit": i + 1, "phase": phase, "cpu_rate": 4,
				"active_keys": []int{0, 1, 2, 3}, "event_key": eventKey, "event_ms": eventMS,
				"refetch": refetch, "keypress": keypress,
			})
		}
	}
	sample := func(seq int, metric string, value float64, unit string, cpu int) map[string]any {
		return map[string]any{
			"kind": "sample", "visit": 3, "phase": "measured", "metric": metric, "value": value,
			"unit": unit, "cpu_rate": cpu, "sequence": seq, "interaction_id": 0, "start_ms": 0, "end_ms": 0,
		}
	}
	rowsSample := sample(0, "rows", opts.rows, "count", 4)
	switch opts.badSample {
	case "metric":
		rowsSample["metric"] = "row_count"
	case "unit":
		rowsSample["unit"] = "ms"
	case "phase":
		rowsSample["phase"] = "warmup"
	case "cpu_rate":
		rowsSample["cpu_rate"] = 2
	}
	payload = append(payload, rowsSample, sample(1, "posters", opts.posters, "count", 4))
	if !opts.noBursts {
		payload = append(payload, sample(3, "heap_bytes", opts.heap, "bytes", 4))
		if opts.dupMetric {
			payload = append(payload, sample(4, "heap_bytes", 150000001, "bytes", 4))
		}
		if !opts.noFling {
			payload = append(payload, sample(5, "fling_ms", opts.fling, "ms", 6))
		}
	}
	return wireBytes(t, header, payload)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// wireBytes serializes header/payload/terminal with the production key order
// the judge requires; the terminal hash covers the payload lines.
func wireBytes(t *testing.T, header map[string]any, payload []map[string]any) []byte {
	t.Helper()
	headerLine := orderedJSON(t, []string{
		"kind", "schema", "suite", "run", "golden", "inputs_sha256", "protocol_sha256", "sources_sha256", "lock_sha256",
		"bun", "browser", "start_unix_ms", "end_unix_ms",
	}, header)
	var payloadBytes []byte
	var lines [][]byte
	lines = append(lines, headerLine)
	for _, record := range payload {
		line := recordJSON(t, record)
		lines = append(lines, line)
		payloadBytes = append(payloadBytes, line...)
		payloadBytes = append(payloadBytes, '\n')
	}
	terminal := orderedJSON(t, []string{"kind", "complete", "records", "payload_sha256"}, map[string]any{
		"kind": "terminal", "complete": true, "records": len(lines) + 1, "payload_sha256": sha256Hex(payloadBytes),
	})
	lines = append(lines, terminal)
	var out []byte
	for _, line := range lines {
		out = append(out, line...)
		out = append(out, '\n')
	}
	return out
}

func orderedJSON(t *testing.T, keys []string, values map[string]any) []byte {
	t.Helper()
	data, err := orderedMap(keys, values).MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// recordJSON writes one payload record with its kind's fixed key order.
func recordJSON(t *testing.T, record map[string]any) []byte {
	t.Helper()
	var keys []string
	switch record["kind"] {
	case "sample":
		keys = sampleKeys
	case "burst":
		keys = []string{"kind", "visit", "phase", "cpu_rate", "active_keys", "event_key", "event_ms", "refetch", "keypress"}
	case "geometry":
		keys = []string{"kind", "name", "viewport", "png_sha256", "regions"}
	case "png":
		keys = []string{"kind", "name", "index", "data"}
	case "host":
		keys = []string{"kind", "facts", "sources_sha256", "protocol_sha256", "lock_sha256"}
	default:
		t.Fatalf("unknown record kind %v", record["kind"])
	}
	return orderedJSON(t, keys, record)
}

// ---- synthetic screenshot wire --------------------------------------------------------

// The literal owned-mask fixture: desktop union is lockup 80x50 plus top bar
// 150x40 (search nested, health coincident), phone union is top bar 200x35
// plus tabs 150x20 — 10000 owned pixels at every viewport, hand-counted.
func desktopRegions() []map[string]any {
	return []map[string]any{
		{"id": "rail-lockup", "visible": true, "rect": []int{0, 0, 80, 50}},
		{"id": "top-bar", "visible": true, "rect": []int{80, 0, 150, 40}},
		{"id": "search-stub", "visible": true, "rect": []int{100, 10, 50, 20}},
		{"id": "health-chip", "visible": true, "rect": []int{0, 0, 80, 50}},
		{"id": "phone-tabs", "visible": false, "rect": []int{}},
	}
}

func phoneRegions() []map[string]any {
	return []map[string]any{
		{"id": "rail-lockup", "visible": false, "rect": []int{}},
		{"id": "top-bar", "visible": true, "rect": []int{0, 0, 200, 35}},
		{"id": "search-stub", "visible": true, "rect": []int{10, 5, 100, 20}},
		{"id": "health-chip", "visible": false, "rect": []int{}},
		{"id": "phone-tabs", "visible": true, "rect": []int{0, 35, 150, 20}},
	}
}

func regionsFor(viewport string) []map[string]any {
	if viewport == "390x844" {
		return phoneRegions()
	}
	return desktopRegions()
}

// solidPNG encodes one deterministic full-viewport PNG; changed flips the
// first n pixels row-major inside the viewport's owned diff rectangle, and
// outsideChanged flips pixels outside every owned rectangle.
func solidPNG(t *testing.T, width, height int, changed int, viewport string, outsideChanged int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	base := color.RGBA{17, 25, 95, 255}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, base)
		}
	}
	flip := color.RGBA{255, 181, 71, 255}
	rectW := 80
	if viewport == "390x844" {
		rectW = 200
	}
	for i := range changed {
		img.SetRGBA(i%rectW, i/rectW, flip)
	}
	for i := range outsideChanged {
		img.SetRGBA(500+i, 500, flip)
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

type screenshotOptions struct {
	changed      int
	outside      bool
	hideActual   string
	badPNGHash   bool
	badDimension bool
	dupGeometry  bool
	chunkGap     bool
	hiddenRect   bool
	outsideExtra int
	wrongName    bool
	aliasName    bool
}

func screenshotWire(t *testing.T, p *protocol, run string, opts screenshotOptions) []byte {
	t.Helper()
	header := map[string]any{
		"kind": "frontend", "schema": 1, "suite": "screenshot", "run": run, "golden": false,
		"inputs_sha256": testInputs, "protocol_sha256": sha256Hex(repoProtocolBytes(t)),
		"sources_sha256": "", "lock_sha256": sha256Hex([]byte("synthetic lock fixture\n")),
		"bun": "1.4.3", "browser": "chromium-test",
		"start_unix_ms": (testBase + 2) * 1000, "end_unix_ms": (testBase + 8) * 1000,
	}
	var payload []map[string]any
	for _, viewport := range p.Geometry.ViewportOrder {
		size := p.Geometry.Viewports[viewport]
		for _, side := range []string{"baseline", "actual"} {
			changed, outsideChanged := 0, 0
			if side == "actual" {
				if opts.outside {
					outsideChanged = opts.changed
				} else {
					changed = opts.changed
				}
				outsideChanged += opts.outsideExtra
			}
			pngBytes := solidPNG(t, size[0], size[1], changed, viewport, outsideChanged)
			if opts.badDimension && side == "actual" && viewport == "1440x900" {
				pngBytes = solidPNG(t, size[0]-1, size[1], 0, viewport, 0)
			}
			hash := sha256Hex(pngBytes)
			if opts.badPNGHash && side == "actual" {
				hash = strings.Repeat("c", 64)
			}
			regions := regionsFor(viewport)
			if side == "actual" && opts.hideActual != "" {
				for _, region := range regions {
					if region["id"] == opts.hideActual {
						region["visible"] = false
						region["rect"] = []int{}
					}
				}
			}
			if side == "baseline" && opts.hiddenRect {
				regions[0]["visible"] = false
				regions[0]["rect"] = []int{0, 0, 80, 50}
			}
			name := side + "-" + viewport + ".png"
			if side == "baseline" && viewport == "1440x900" {
				if opts.wrongName {
					name = viewport + ".png"
				}
				if opts.aliasName {
					name = "baseline-actual-" + viewport + ".png"
				}
			}
			payload = append(payload, map[string]any{
				"kind": "geometry", "name": name, "viewport": viewport, "png_sha256": hash, "regions": regions,
			})
			if opts.dupGeometry && side == "baseline" && viewport == "1440x900" {
				payload = append(payload, map[string]any{
					"kind": "geometry", "name": name, "viewport": viewport, "png_sha256": hash, "regions": regions,
				})
			}
			for i := 0; i < len(pngBytes); i += 6144 {
				end := minInt(i+6144, len(pngBytes))
				index := i / 6144
				if opts.chunkGap && side == "actual" && viewport == "1440x900" && index == 1 {
					index = 2
				}
				payload = append(payload, map[string]any{
					"kind": "png", "name": name, "index": index,
					"data": base64.StdEncoding.EncodeToString(pngBytes[i:end]),
				})
			}
		}
	}
	return wireBytes(t, header, payload)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// sourcesSubsetHash computes the staged manifest's admitted subset fingerprint
// independently of the judge's helper.
func sourcesSubsetHash(t *testing.T, img *benchprofile.Image) string {
	t.Helper()
	var rows []string
	for _, line := range strings.Split(string(img.Manifest), "\n") {
		if len(line) < 67 {
			continue
		}
		rel := line[66+5:]
		if strings.HasPrefix(rel, "bench/frontend/") || rel == "web/bun.lock" {
			rows = append(rows, line[:64]+"  "+rel)
		}
	}
	// sort ascending by path
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0 && rows[j][66:] < rows[j-1][66:]; j-- {
			rows[j], rows[j-1] = rows[j-1], rows[j]
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(rows, "\n") + "\n"))
	return hex.EncodeToString(sum[:])
}

// fillSources sets the header's sources hash to the staged manifest's admitted
// subset.
func fillSources(t *testing.T, img *benchprofile.Image, samples []byte) []byte {
	t.Helper()
	hash := sourcesSubsetHash(t, img)
	return bytes.Replace(samples, []byte(`"sources_sha256":""`), []byte(`"sources_sha256":"`+hash+`"`), 1)
}

// stageRun publishes facts and samples for one run and returns the image.
func stageRun(t *testing.T, run string, samples []byte, recs [3]benchprofile.Facts) *benchprofile.Image {
	t.Helper()
	img, _ := testEnv(t)
	syncManifest(t, img)
	samples = fillSources(t, img, samples)
	files := map[string][]byte{"samples/samples.jsonl": samples}
	for i, stage := range benchprofile.FactStages {
		files[stage+".json"] = factsJSON(t, recs[i])
	}
	publishRun(t, img, run, files)
	return img
}

func judgeWithImage(t *testing.T, img *benchprofile.Image, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	// The CLI path: run() resolves the image through the environment exactly
	// as the runner child does.
	root := img.Root
	manifestPath := filepath.Join(root, "inputs.sha256")
	if err := os.WriteFile(manifestPath, img.Manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	syncManifest(t, img)
	if err := os.WriteFile(manifestPath, img.Manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXSET_FRONTEND_IMAGE_ROOT", root)
	t.Setenv("BOXSET_FRONTEND_MANIFEST", manifestPath)
	code := run(args, &out, &out)
	return code, out.String()
}

// ---- contract ------------------------------------------------------------------------

func TestProtocolContractLoads(t *testing.T) {
	p := testProtocol(t)
	if p.Spike.Rows != 100000 || p.Spike.Posters != 10000 || p.Spike.Events != 1000 ||
		p.Spike.RefetchWindowMS != 250 || p.Spike.INPMedianCapMS != 100 ||
		p.Spike.AASpreadStopMS != 100 || p.Spike.HeapCapBytes != 150000000 ||
		p.Spike.FlingCPURate != 6 || p.Golden.Run != goldenRun {
		t.Fatal("sole protocol constants drifted")
	}
	if !p.sourceIDRE.MatchString("q-2026-10-17-001") {
		t.Fatal("compiled source_id_pattern refuses a valid id")
	}
	bad := bytes.Replace(repoProtocolBytes(t),
		[]byte(`"source_id_pattern": "^q-[0-9]{4}-[0-9]{2}-[0-9]{2}-[0-9]{3}$"`),
		[]byte(`"source_id_pattern": "("`), 1)
	if _, err := loadProtocol(bad); err == nil {
		t.Fatal("uncompilable source_id_pattern accepted")
	}
}

// ---- spike numeric judgment -------------------------------------------------------------

func TestSpikeJudgePass(t *testing.T) {
	p := testProtocol(t)
	img := stageRun(t, testRun, spikeWire(t, p, testRun, defaultSpikeOptions()), validFactSet())
	code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "spike")
	if code != exitPass || !strings.Contains(out, "GATE AC-010 median-inp") {
		t.Fatalf("code=%d out=%s", code, out)
	}
}

func TestSpikeBoundaries(t *testing.T) {
	p := testProtocol(t)
	cases := []struct {
		name   string
		mutate func(*spikeOptions)
		code   int
		reason string
	}{
		{"median just below cap", func(o *spikeOptions) { o.median = 99 }, exitPass, ""},
		{"median at cap", func(o *spikeOptions) { o.median = 100 }, exitPass, ""},
		{"median above cap", func(o *spikeOptions) { o.median = 101 }, exitFail, "median_inp"},
		{"aa spread just below stop", func(o *spikeOptions) { o.aaMedian = 140; o.aa2Median = 41; o.median = 41 }, exitPass, ""},
		{"aa spread exactly stop", func(o *spikeOptions) { o.aaMedian = 140; o.aa2Median = 40; o.median = 40 }, exitFail, "aa_spread"},
		{"heap at cap", func(o *spikeOptions) { o.heap = 150000000 }, exitPass, ""},
		{"heap above cap", func(o *spikeOptions) { o.heap = 150000001 }, exitFail, "heap_cap"},
		{"fling missing", func(o *spikeOptions) { o.noFling = true }, exitFail, "fling_missing"},
		{"fling zero", func(o *spikeOptions) { o.fling = 0 }, exitFail, "fling_missing"},
		{"fling large has no cap", func(o *spikeOptions) { o.fling = 60000 }, exitPass, ""},
		{"refetch gap 249", func(o *spikeOptions) { o.refetchGap = 249 }, exitFail, "refetch_cap"},
		{"refetch gap 250", func(o *spikeOptions) { o.refetchGap = 250 }, exitPass, ""},
		{"refetch gap 251", func(o *spikeOptions) { o.refetchGap = 251 }, exitPass, ""},
		{"999 events", func(o *spikeOptions) { o.events = 999 }, exitFail, "burst_events"},
		{"burst slower than 1 s", func(o *spikeOptions) { o.window = 1001 }, exitFail, "burst_window"},
		{"rows short", func(o *spikeOptions) { o.rows = 99999 }, exitFail, "scale_rows"},
		{"posters over", func(o *spikeOptions) { o.posters = 10001 }, exitFail, "scale_posters"},
		{"keypress outside burst", func(o *spikeOptions) { o.pressOut = true }, exitInvalid, "burst_malformed"},
		{"five idle visits without bursts", func(o *spikeOptions) { o.noBursts = true }, exitInvalid, "wire_incomplete"},
		{"four keypresses", func(o *spikeOptions) { o.presses = 4 }, exitInvalid, "burst_malformed"},
		{"duplicate keypress id", func(o *spikeOptions) { o.dupPressID = true }, exitInvalid, "burst_malformed"},
		{"duplicate heap metric", func(o *spikeOptions) { o.dupMetric = true }, exitInvalid, "wire_duplicate"},
		{"unknown sample metric", func(o *spikeOptions) { o.badSample = "metric" }, exitInvalid, "record_malformed"},
		{"wrong sample unit", func(o *spikeOptions) { o.badSample = "unit" }, exitInvalid, "record_malformed"},
		{"unknown sample phase", func(o *spikeOptions) { o.badSample = "phase" }, exitInvalid, "record_malformed"},
		{"unknown sample cpu rate", func(o *spikeOptions) { o.badSample = "cpu_rate" }, exitInvalid, "record_malformed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := defaultSpikeOptions()
			tc.mutate(&opts)
			img := stageRun(t, testRun, spikeWire(t, p, testRun, opts), validFactSet())
			code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "spike")
			if code != tc.code {
				t.Fatalf("code=%d want=%d out=%s", code, tc.code, out)
			}
			if tc.reason != "" && !strings.Contains(out, "reason="+tc.reason) {
				t.Fatalf("missing reason %s in %s", tc.reason, out)
			}
			if tc.code == exitPass && !strings.Contains(out, "GATE AC-010 median-inp") {
				t.Fatalf("pass without gate: %s", out)
			}
			if tc.code != exitPass && strings.Contains(out, "GATE AC-010") {
				t.Fatalf("gate on non-pass: %s", out)
			}
		})
	}
}

func TestSpikeEligibilityRefusals(t *testing.T) {
	p := testProtocol(t)
	cases := []struct {
		name   string
		mutate func(*[3]benchprofile.Facts)
		reason string
	}{
		{"swap activity", func(r *[3]benchprofile.Facts) { r[1].SwapInEnd = 8 }, "swap"},
		{"foreign overlap", func(r *[3]benchprofile.Facts) { r[1].ForeignRunnableMax = 1 }, "overlap"},
		{"smt sibling runnable", func(r *[3]benchprofile.Facts) { r[1].SiblingRunnableMax = 1 }, "smt"},
		{"memory short", func(r *[3]benchprofile.Facts) { r[1].MemAvailableKiBMin = 1024 }, "memory"},
		{"numa spread", func(r *[3]benchprofile.Facts) { r[1].NUMANodes = 2 }, "numa"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recs := validFactSet()
			tc.mutate(&recs)
			img := stageRun(t, testRun, spikeWire(t, p, testRun, defaultSpikeOptions()), recs)
			code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "spike")
			if code != exitInvalid || !strings.Contains(out, "reason="+tc.reason) {
				t.Fatalf("code=%d out=%s", code, out)
			}
		})
	}
}

// ---- screenshot judgment ---------------------------------------------------------------

func TestScreenshotBoundaries(t *testing.T) {
	p := testProtocol(t)
	cases := []struct {
		name    string
		opts    screenshotOptions
		code    int
		reason  string
		counts  string
	}{
		{"199 of 10000 passes", screenshotOptions{changed: 199}, exitPass, "", "numerator=199 denominator=10000"},
		{"200 of 10000 passes", screenshotOptions{changed: 200}, exitPass, "", "numerator=200 denominator=10000"},
		{"201 of 10000 fails", screenshotOptions{changed: 201}, exitFail, "screenshot_diff", "numerator=201 denominator=10000"},
		{"excluded-only changes count zero", screenshotOptions{changed: 500, outside: true}, exitPass, "", "numerator=0 denominator=10000"},
		{"missing actual chrome", screenshotOptions{changed: 0, hideActual: "health-chip"}, exitFail, "shell_region_missing", ""},
		{"wrong png hash", screenshotOptions{changed: 0, badPNGHash: true}, exitInvalid, "geometry_malformed", ""},
		{"wrong dimension", screenshotOptions{changed: 0, badDimension: true}, exitInvalid, "png_malformed", ""},
		{"duplicate geometry", screenshotOptions{changed: 0, dupGeometry: true}, exitInvalid, "wire_duplicate", ""},
		{"chunk index gap", screenshotOptions{changed: 0, chunkGap: true}, exitInvalid, "png_malformed", ""},
		{"hidden region with rect", screenshotOptions{changed: 0, hiddenRect: true}, exitInvalid, "geometry_malformed", ""},
		{"201 owned plus excluded changes", screenshotOptions{changed: 201, outsideExtra: 500}, exitFail, "screenshot_diff", "numerator=201 denominator=10000"},
		{"wrong png name", screenshotOptions{changed: 0, wrongName: true}, exitInvalid, "geometry_malformed", ""},
		{"alias png name", screenshotOptions{changed: 0, aliasName: true}, exitInvalid, "geometry_malformed", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := stageRun(t, testRun, screenshotWire(t, p, testRun, tc.opts), validFactSet())
			code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
			if code != tc.code {
				t.Fatalf("code=%d want=%d out=%s", code, tc.code, out)
			}
			if tc.reason != "" && !strings.Contains(out, "reason="+tc.reason) {
				t.Fatalf("missing reason %s in %s", tc.reason, out)
			}
			if tc.counts != "" && !strings.Contains(out, tc.counts) {
				t.Fatalf("missing counts %s in %s", tc.counts, out)
			}
			if tc.code == exitPass && !strings.Contains(out, "GATE AC-001 within-0.02") {
				t.Fatalf("pass without gate: %s", out)
			}
			if tc.code != exitPass && strings.Contains(out, "GATE AC-001") {
				t.Fatalf("gate on non-pass: %s", out)
			}
			// The nested search and coincident health chip never inflate the
			// denominator: union, not summed area.
			if strings.Contains(out, "denominator=") && !strings.Contains(out, "denominator=10000") {
				t.Fatalf("denominator drifted from the literal union: %s", out)
			}
		})
	}
}

func TestScreenshotSubjectIdentity(t *testing.T) {
	p := testProtocol(t)
	imgA := stageRun(t, testRun, screenshotWire(t, p, testRun, screenshotOptions{changed: 201}), validFactSet())
	_, outA := judgeWithImage(t, imgA, "-judge", imgA.RunPath(testRun), "-suite", "screenshot")
	imgB := stageRun(t, testRun, screenshotWire(t, p, testRun, screenshotOptions{changed: 202}), validFactSet())
	_, outB := judgeWithImage(t, imgB, "-judge", imgB.RunPath(testRun), "-suite", "screenshot")
	subjectA := extractField(t, outA, "subject_sha256=")
	subjectB := extractField(t, outB, "subject_sha256=")
	if subjectA == subjectB {
		t.Fatal("one altered viewport count left the subject unchanged")
	}
	if want := recomputedSubjectSHA(t, p, imgA, testRun); subjectA != want {
		t.Fatalf("subject is not the protocol-order canonical bytes: got %s want %s", subjectA, want)
	}
}

func extractField(t *testing.T, out, prefix string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		idx := strings.Index(line, prefix)
		if idx >= 0 {
			rest := line[idx+len(prefix):]
			if end := strings.IndexAny(rest, " \n"); end >= 0 {
				return rest[:end]
			}
			return rest
		}
	}
	t.Fatalf("field %s not found in %s", prefix, out)
	return ""
}

// recomputedSubjectSHA rebuilds the canonical subject of the 201/10000 fixture
// run from the staged wire and the test's own host facts alone: geometry lines
// and PNG bytes are hashed as they sit in the wire, the owned mask is a
// test-local union fill, counts are the hand-counted literals, and the key
// order comes from the sole protocol. The judge's subject must equal it.
func recomputedSubjectSHA(t *testing.T, p *protocol, img *benchprofile.Image, run string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(img.RunPath(run), "samples", "samples.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	var header map[string]any
	if err := json.Unmarshal(lines[0], &header); err != nil {
		t.Fatal(err)
	}
	geomLines := map[string][]byte{}
	pngBytes := map[string][]byte{}
	regions := map[string][]any{}
	for _, line := range lines[1 : len(lines)-1] {
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			t.Fatal(err)
		}
		name, _ := rec["name"].(string)
		switch rec["kind"] {
		case "geometry":
			geomLines[name] = line
			regions[name], _ = rec["regions"].([]any)
		case "png":
			chunk, err := base64.StdEncoding.DecodeString(rec["data"].(string))
			if err != nil {
				t.Fatal(err)
			}
			pngBytes[name] = append(pngBytes[name], chunk...)
		}
	}
	var viewports []any
	for _, viewport := range p.Geometry.ViewportOrder {
		size := p.Geometry.Viewports[viewport]
		baseName, actName := "baseline-"+viewport+".png", "actual-"+viewport+".png"
		baseHash, actHash := sha256Hex(pngBytes[baseName]), sha256Hex(pngBytes[actName])
		membership := make([]byte, size[0]*size[1])
		for _, raw := range regions[baseName] {
			region := raw.(map[string]any)
			if region["visible"] != true {
				continue
			}
			rect := region["rect"].([]any)
			x, y := int(rect[0].(float64)), int(rect[1].(float64))
			w, h := int(rect[2].(float64)), int(rect[3].(float64))
			for row := y; row < y+h; row++ {
				for col := x; col < x+w; col++ {
					membership[row*size[0]+col] = 1
				}
			}
		}
		mask := sha256Hex(append([]byte(viewport+"\n"+baseHash+"\n"+actHash+"\n"), membership...))
		viewports = append(viewports, orderedMap(p.Screenshot.SubjectViewportKeys, map[string]any{
			"viewport":                 viewport,
			"baseline_png_sha256":      baseHash,
			"actual_png_sha256":        actHash,
			"baseline_geometry_sha256": sha256Hex(geomLines[baseName]),
			"actual_geometry_sha256":   sha256Hex(geomLines[actName]),
			"mask_sha256":              mask,
			"numerator":                int64(201),
			"denominator":              int64(10000),
			"verdict":                  "FAIL",
			"reason":                   "screenshot_diff",
		}))
	}
	recs := validFactSet()
	headerStr := func(key string) string { return header[key].(string) }
	subject := orderedMap(p.Screenshot.SubjectKeys, map[string]any{
		"schema":          1,
		"suite":           "screenshot",
		"run":             run,
		"image":           testImage,
		"inputs_sha256":   headerStr("inputs_sha256"),
		"sources_sha256":  headerStr("sources_sha256"),
		"protocol_sha256": headerStr("protocol_sha256"),
		"lock_sha256":     headerStr("lock_sha256"),
		"bun":             headerStr("bun"),
		"browser":         headerStr("browser"),
		"before_sha256":   sha256Hex(factsJSON(t, recs[0])),
		"during_sha256":   sha256Hex(factsJSON(t, recs[1])),
		"after_sha256":    sha256Hex(factsJSON(t, recs[2])),
		"samples_sha256":  sha256Hex(data),
		"raw_verdict":     "FAIL",
		"raw_reason":      "screenshot_diff",
		"qualification":   "eligible",
		"viewports":       viewports,
	})
	out, err := subject.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return sha256Hex(append(out, '\n'))
}

// ---- wire and identity mutants -----------------------------------------------------------

func TestWireMutants(t *testing.T) {
	p := testProtocol(t)
	base := screenshotWire(t, p, testRun, screenshotOptions{changed: 0})
	cases := []struct {
		name   string
		mutate func([]byte) []byte
		reason string
	}{
		{"duplicate header key", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1)
		}, "header_duplicate"},
		{"unknown header key", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":1,"extra":0`), 1)
		}, "header_malformed"},
		{"null value", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"schema":1`), []byte(`"schema":null`), 1)
		}, "header_malformed"},
		{"nonfinite value", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"start_unix_ms":`), []byte(`"start_unix_ms":1e999,"x":`), 1)
		}, "header_malformed"},
		{"terminal missing", func(b []byte) []byte {
			idx := bytes.LastIndex(b, []byte("\n"))
			return b[:idx]
		}, "wire_malformed"},
		{"wrong payload hash", func(b []byte) []byte {
			idx := bytes.Index(b, []byte(`"payload_sha256":"`))
			start := idx + len(`"payload_sha256":"`)
			out := append([]byte(nil), b...)
			copy(out[start:start+64], []byte(strings.Repeat("0", 64)))
			return out
		}, "wire_hash"},
		{"wrong records count", func(b []byte) []byte {
			lines := bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n"))
			return bytes.Replace(b, []byte(fmt.Sprintf(`"records":%d`, len(lines))), []byte(`"records":999999`), 1)
		}, "wire_hash"},
		{"oversized line", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"bun":"1.4.3"`), []byte(`"bun":"`+strings.Repeat("x", 17000)+`"`), 1)
		}, "wire_malformed"},
		{"suite mismatch", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"suite":"screenshot"`), []byte(`"suite":"shell"`), 1)
		}, "header_malformed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := stageRun(t, testRun, tc.mutate(base), validFactSet())
			code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
			if code != exitInvalid || !strings.Contains(out, "reason="+tc.reason) {
				t.Fatalf("code=%d out=%s", code, out)
			}
		})
	}
}

func TestIdentityMutants(t *testing.T) {
	p := testProtocol(t)
	base := screenshotWire(t, p, testRun, screenshotOptions{changed: 0})
	cases := []struct {
		name   string
		mutate func([]byte) []byte
		reason string
	}{
		{"wrong inputs", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"inputs_sha256":"`+testInputs), []byte(`"inputs_sha256":"`+strings.Repeat("c", 64)), 1)
		}, "inputs_mismatch"},
		{"wrong protocol", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"protocol_sha256":"`+sha256Hex(repoProtocolBytes(t))), []byte(`"protocol_sha256":"`+strings.Repeat("c", 64)), 1)
		}, "protocol_mismatch"},
		{"wrong lock", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"lock_sha256":"`+sha256Hex([]byte("synthetic lock fixture\n"))), []byte(`"lock_sha256":"`+strings.Repeat("c", 64)), 1)
		}, "lock_mismatch"},
		{"stale sources", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"sources_sha256":""`), []byte(`"sources_sha256":"`+strings.Repeat("c", 64)+`"`), 1)
		}, "sources_mismatch"},
		{"window outside host observation", func(b []byte) []byte {
			return bytes.Replace(b, []byte(fmt.Sprintf(`"end_unix_ms":%d`, (testBase+8)*1000)), []byte(fmt.Sprintf(`"end_unix_ms":%d`, (testBase+20)*1000)), 1)
		}, "window_mismatch"},
		{"golden mark leak on a measured run", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"golden":false`), []byte(`"golden":true`), 1)
		}, "golden_mismatch"},
		{"header run names another directory", func(b []byte) []byte {
			return bytes.Replace(b, []byte(`"run":"`+testRun+`"`), []byte(`"run":"bench-20261017T101501Z"`), 1)
		}, "run_mismatch"},
		{"embedded host on a measured run", func(b []byte) []byte {
			recs := validFactSet()
			host := map[string]any{
				"kind":            "host",
				"facts":           []json.RawMessage{factsJSON(t, recs[0]), factsJSON(t, recs[1]), factsJSON(t, recs[2])},
				"sources_sha256":  strings.Repeat("c", 64),
				"protocol_sha256": sha256Hex(repoProtocolBytes(t)),
				"lock_sha256":     sha256Hex([]byte("synthetic lock fixture\n")),
			}
			return insertHostRecord(t, b, host)
		}, "identity_mixed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			img := stageRun(t, testRun, tc.mutate(base), validFactSet())
			code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
			if code != exitInvalid || !strings.Contains(out, "reason="+tc.reason) {
				t.Fatalf("code=%d out=%s", code, out)
			}
		})
	}
}

// insertHostRecord splices one host record into the payload and rebuilds the
// terminal hash and count, the way a forged envelope would arrive.
func insertHostRecord(t *testing.T, b []byte, host map[string]any) []byte {
	t.Helper()
	lines := bytes.Split(bytes.TrimSuffix(b, []byte("\n")), []byte("\n"))
	payload := append([][]byte{}, lines[1:len(lines)-1]...)
	payload = append(payload, recordJSON(t, host))
	var payloadBytes []byte
	for _, line := range payload {
		payloadBytes = append(payloadBytes, line...)
		payloadBytes = append(payloadBytes, '\n')
	}
	terminal := orderedJSON(t, terminalKeys, map[string]any{
		"kind": "terminal", "complete": true, "records": len(payload) + 2, "payload_sha256": sha256Hex(payloadBytes),
	})
	out := append([]byte(nil), lines[0]...)
	out = append(out, '\n')
	for _, line := range payload {
		out = append(out, line...)
		out = append(out, '\n')
	}
	out = append(out, terminal...)
	return append(out, '\n')
}

// A golden-marked header naming the committed golden run but staged in another
// run's directory must never reach golden self-consistency: the embedded
// envelope carries the directory run's facts, and the header run is bound to
// the located directory run for every run.
func TestGoldenHeaderRunBinding(t *testing.T) {
	p := testProtocol(t)
	recs := validFactSet()
	probe, _ := testEnv(t)
	syncManifest(t, probe)
	host := map[string]any{
		"kind":            "host",
		"facts":           []json.RawMessage{factsJSON(t, recs[0]), factsJSON(t, recs[1]), factsJSON(t, recs[2])},
		"sources_sha256":  sourcesSubsetHash(t, probe),
		"protocol_sha256": sha256Hex(repoProtocolBytes(t)),
		"lock_sha256":     sha256Hex([]byte("synthetic lock fixture\n")),
	}
	w := screenshotWire(t, p, goldenRun, screenshotOptions{changed: 0})
	w = bytes.Replace(w, []byte(`"golden":false`), []byte(`"golden":true`), 1)
	w = insertHostRecord(t, w, host)
	img := stageRun(t, testRun, w, recs)
	code, out := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
	if code != exitInvalid || !strings.Contains(out, "reason=run_mismatch") {
		t.Fatalf("forged golden header judged: code=%d out=%s", code, out)
	}
}

// ---- acceptance (J7A) ---------------------------------------------------------------------

func receiptBytes(t *testing.T, subjectSHA, run string) []byte {
	t.Helper()
	return orderedJSON(t, []string{"schema", "kind", "subject_sha256", "decision", "source_id", "owner_words"}, map[string]any{
		"schema": 1, "kind": "screenshot-owner-approval", "subject_sha256": subjectSHA,
		"decision": "approve-exact-diff", "source_id": "q-2026-10-17-001",
		"owner_words": "I approve the exact 201/10000 diff of " + run + " at all three viewports.",
	})
}

func TestAcceptNativePassNeedsNoReceipt(t *testing.T) {
	p := testProtocol(t)
	img := stageRun(t, testRun, screenshotWire(t, p, testRun, screenshotOptions{changed: 200}), validFactSet())
	code, out := judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", "")
	if code != exitPass || !strings.Contains(out, "GATE AC-001 accepted") ||
		!strings.Contains(out, `"reason":"native-pass"`) || !strings.Contains(out, `"approval_sha256":""`) {
		t.Fatalf("code=%d out=%s", code, out)
	}
	rawCode, rawOut := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
	if rawCode != exitPass || !strings.Contains(rawOut, "GATE AC-001 within-0.02") {
		t.Fatalf("raw pass changed: %d %s", rawCode, rawOut)
	}
}

func TestAcceptLargerDiffWithoutApprovalFails(t *testing.T) {
	p := testProtocol(t)
	img := stageRun(t, testRun, screenshotWire(t, p, testRun, screenshotOptions{changed: 201}), validFactSet())
	code, out := judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", "")
	if code != exitFail || !strings.Contains(out, `"reason":"approval_required"`) || strings.Contains(out, "GATE AC-001 accepted") {
		t.Fatalf("code=%d out=%s", code, out)
	}
	// A self-asserted receipt with no controller pin is still refused.
	_, rawOut := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
	subject := extractField(t, rawOut, "subject_sha256=")
	dir := img.RunPath(testRun)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "approval.json"), receiptBytes(t, subject, testRun), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	syncManifest(t, img)
	code, out = judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", "")
	if code != exitFail || !strings.Contains(out, `"reason":"approval_required"`) {
		t.Fatalf("self-attestation accepted: %d %s", code, out)
	}
}

func TestAcceptExactApprovalPreservesRawFail(t *testing.T) {
	p := testProtocol(t)
	img := stageRun(t, testRun, screenshotWire(t, p, testRun, screenshotOptions{changed: 201}), validFactSet())
	rawCode, rawOut := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
	if rawCode != exitFail {
		t.Fatalf("raw code=%d out=%s", rawCode, rawOut)
	}
	subject := extractField(t, rawOut, "subject_sha256=")
	receipt := receiptBytes(t, subject, testRun)
	dir := img.RunPath(testRun)
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "approval.json"), receipt, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	syncManifest(t, img)
	pin := sha256Hex(receipt)
	code, out := judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", pin)
	if code != exitPass || !strings.Contains(out, "GATE AC-001 accepted") ||
		!strings.Contains(out, `"reason":"exact-owner-approval"`) || !strings.Contains(out, `"raw_verdict":"FAIL"`) ||
		!strings.Contains(out, `"approval_sha256":"`+pin+`"`) {
		t.Fatalf("code=%d out=%s", code, out)
	}
	// The raw judgment is unchanged: identical FAIL, counts and subject.
	rawCode2, rawOut2 := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
	if rawCode2 != rawCode || rawOut2 != rawOut {
		t.Fatalf("raw evidence changed under acceptance:\n%s\n%s", rawOut, rawOut2)
	}
	// A pin for one valid receipt rejects an attacker-modified receipt.
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	altered := bytes.Replace(receipt, []byte("201/10000"), []byte("202/10000"), 1)
	if err := os.Remove(filepath.Join(dir, "approval.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "approval.json"), altered, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	syncManifest(t, img)
	code, out = judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", pin)
	if code != exitInvalid || !strings.Contains(out, "reason=approval_invalid") || strings.Contains(out, "GATE AC-001 accepted") {
		t.Fatalf("stale pin accepted: %d %s", code, out)
	}
}

func TestAcceptRefusals(t *testing.T) {
	p := testProtocol(t)
	base := screenshotWire(t, p, testRun, screenshotOptions{changed: 201})
	img := stageRun(t, testRun, base, validFactSet())
	_, rawOut := judgeWithImage(t, img, "-judge", img.RunPath(testRun), "-suite", "screenshot")
	subject := extractField(t, rawOut, "subject_sha256=")
	good := receiptBytes(t, subject, testRun)
	dir := img.RunPath(testRun)
	writeReceipt := func(t *testing.T, data []byte, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, "approval.json")
		_ = os.Remove(p)
		if data != nil {
			if err := os.WriteFile(p, data, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(p, mode); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		syncManifest(t, img)
	}
	cases := []struct {
		name   string
		data   []byte
		mode   os.FileMode
		pin    string
		detail string
	}{
		{"missing receipt", nil, 0o444, sha256Hex(good), "approval_missing"},
		{"mutable receipt", good, 0o644, sha256Hex(good), "record_mutable"},
		{"oversize receipt", append(append([]byte(nil), good...), bytes.Repeat([]byte(" "), 17000)...), 0o444, sha256Hex(good), "approval_invalid"},
		{"wrong kind", bytes.Replace(good, []byte(`"screenshot-owner-approval"`), []byte(`"screenshot-owner-approval-x"`), 1), 0o444, "", "approval_invalid"},
		{"wrong decision", bytes.Replace(good, []byte(`"approve-exact-diff"`), []byte(`"approve-any-diff"`), 1), 0o444, "", "approval_invalid"},
		{"unbound subject", bytes.Replace(good, []byte(subject), []byte(strings.Repeat("f", 64)), 1), 0o444, "", "approval_invalid"},
		{"foreign run words", bytes.Replace(good, []byte(testRun), []byte("bench-20261017T101501Z"), 1), 0o444, "", "approval_invalid"},
		{"placeholder words", bytes.Replace(good, []byte("I approve the exact 201/10000 diff of "+testRun+" at all three viewports."), []byte("approved"), 1), 0o444, "", "approval_invalid"},
		{"forged answered_by key", bytes.Replace(good, []byte(`"schema":1`), []byte(`"schema":1,"answered_by":"agent"`), 1), 0o444, "", "approval_invalid"},
		{"forged approved key", bytes.Replace(good, []byte(`"schema":1`), []byte(`"schema":1,"approved":true`), 1), 0o444, "", "approval_invalid"},
		{"duplicate key", bytes.Replace(good, []byte(`"schema":1`), []byte(`"schema":1,"schema":1`), 1), 0o444, "", "approval_invalid"},
		{"bad source id", bytes.Replace(good, []byte("q-2026-10-17-001"), []byte("q-004"), 1), 0o444, "", "approval_invalid"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeReceipt(t, tc.data, tc.mode)
			pin := tc.pin
			if pin == "" && tc.data != nil {
				pin = sha256Hex(tc.data)
			}
			code, out := judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", pin)
			if code != exitInvalid || !strings.Contains(out, "reason=approval_invalid") || strings.Contains(out, "GATE AC-001 accepted") {
				t.Fatalf("code=%d out=%s", code, out)
			}
			if tc.detail != "" && !strings.Contains(out, tc.detail) {
				t.Fatalf("missing detail %s in %s", tc.detail, out)
			}
		})
	}
	t.Run("linked receipt", func(t *testing.T) {
		writeReceipt(t, nil, 0o444)
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "receipt.json")
		if err := os.WriteFile(target, good, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "approval.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		syncManifest(t, img)
		code, out := judgeWithImage(t, img, "-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", sha256Hex(good))
		if code != exitInvalid || !strings.Contains(out, "approval_nonregular") {
			t.Fatalf("link accepted: %d %s", code, out)
		}
	})
	t.Run("structural failure cannot be approved", func(t *testing.T) {
		missing := screenshotWire(t, p, testRun, screenshotOptions{hideActual: "health-chip"})
		img2 := stageRun(t, testRun, missing, validFactSet())
		_, rawOut2 := judgeWithImage(t, img2, "-judge", img2.RunPath(testRun), "-suite", "screenshot")
		subject2 := extractField(t, rawOut2, "subject_sha256=")
		receipt2 := receiptBytes(t, subject2, testRun)
		dir2 := img2.RunPath(testRun)
		if err := os.Chmod(dir2, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir2, "approval.json"), receipt2, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir2, 0o555); err != nil {
			t.Fatal(err)
		}
		syncManifest(t, img2)
		code, out := judgeWithImage(t, img2, "-accept", img2.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", sha256Hex(receipt2))
		if code != exitFail || !strings.Contains(out, `"reason":"approval_required"`) || strings.Contains(out, "GATE AC-001 accepted") {
			t.Fatalf("structural failure approved: %d %s", code, out)
		}
	})
	t.Run("ineligible run with receipt stays INVALID", func(t *testing.T) {
		recs := validFactSet()
		recs[1].SwapInEnd = 8
		img3 := stageRun(t, testRun, base, recs)
		code, out := judgeWithImage(t, img3, "-accept", img3.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", sha256Hex(good))
		if code != exitInvalid || !strings.Contains(out, "reason=swap") || strings.Contains(out, "acceptance") {
			t.Fatalf("ineligible accepted: %d %s", code, out)
		}
	})
	t.Run("non-manifest look-alike", func(t *testing.T) {
		writeReceipt(t, good, 0o444)
		// Replace the bytes without re-listing them: the image manifest still
		// names the previous receipt, so these bytes are not the image's.
		if err := os.Chmod(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(dir, "approval.json"))
		lookalike := append(append([]byte(nil), good...), byte('\n'))
		if err := os.WriteFile(filepath.Join(dir, "approval.json"), lookalike, 0o444); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		manifestPath := filepath.Join(img.Root, "inputs.sha256")
		if err := os.WriteFile(manifestPath, img.Manifest, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BOXSET_FRONTEND_IMAGE_ROOT", img.Root)
		t.Setenv("BOXSET_FRONTEND_MANIFEST", manifestPath)
		var buf bytes.Buffer
		code := run([]string{"-accept", dir, "-suite", "screenshot", "-owner-approval-sha256", sha256Hex(lookalike)}, &buf, &buf)
		if code != exitInvalid || !strings.Contains(buf.String(), "image_mismatch") || strings.Contains(buf.String(), "GATE AC-001 accepted") {
			t.Fatalf("non-manifest look-alike accepted: %d %s", code, buf.String())
		}
	})
	t.Run("uid-1000-owned look-alike refused", func(t *testing.T) {
		if _, err := os.ReadFile(inputsManifest); err != nil {
			t.Skip("no immutable image manifest")
		}
		if os.Getuid() == 0 {
			t.Skip("root cannot stage a foreign-owned look-alike")
		}
		staged, root := testEnv(t)
		syncManifest(t, staged)
		samples := fillSources(t, staged, screenshotWire(t, p, testRun, screenshotOptions{changed: 201}))
		files := map[string][]byte{
			"samples/samples.jsonl": samples,
			"approval.json":         good,
		}
		for _, stage := range benchprofile.FactStages {
			files[stage+".json"] = factsJSON(t, validFacts(stage))
		}
		publishRun(t, staged, testRun, files)
		// The production image is root-owned; every staged file here belongs to
		// the uid-1000 judge process, so none of it is the image's evidence.
		foreign := benchprofile.NewImage(root, 0, staged.Manifest)
		manifestPath := filepath.Join(root, "inputs.sha256")
		if err := os.WriteFile(manifestPath, foreign.Manifest, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BOXSET_FRONTEND_IMAGE_ROOT", root)
		t.Setenv("BOXSET_FRONTEND_MANIFEST", manifestPath)
		t.Setenv("BOXSET_FRONTEND_IMAGE_UID", "0")
		var buf bytes.Buffer
		code := run([]string{"-accept", foreign.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", sha256Hex(good)}, &buf, &buf)
		if code != exitInvalid || !strings.Contains(buf.String(), "record_mutable") || strings.Contains(buf.String(), "acceptance") {
			t.Fatalf("uid-1000-owned look-alike accepted: %d %s", code, buf.String())
		}
	})
}

func TestUsage(t *testing.T) {
	img, _ := testEnv(t)
	cases := [][]string{
		{},
		{"-judge", img.RunPath(testRun)},
		{"-judge", img.RunPath(testRun), "-accept", img.RunPath(testRun), "-suite", "screenshot"},
		{"-accept", img.RunPath(testRun), "-suite", "spike"},
		{"-accept", img.RunPath(testRun), "-suite", "screenshot", "-owner-approval-sha256", "/etc/passwd"},
	}
	for _, args := range cases {
		var out bytes.Buffer
		if code := run(args, &out, &out); code != exitUsage {
			t.Fatalf("args=%v code=%d out=%s", args, code, out.String())
		}
	}
}

// ---- the committed synthetic golden fixture ------------------------------------------------

// TestGoldenFixture reads the committed sealed run through the production
// uid-0 image, the existing image-owner regression convention: outside the
// immutable dev image there is nothing root-owned to read, so it skips. The
// fixture is fixed synthetic evidence (golden=true, self-consistent header to
// envelope identity), never a real owner approval.
func TestGoldenFixture(t *testing.T) {
	manifest, err := os.ReadFile(inputsManifest)
	if err != nil {
		t.Skip("no immutable image manifest")
	}
	img := benchprofile.NewImage("/src", 0, manifest)
	approvalPath := filepath.Join(img.RunPath(goldenRun), "approval.json")
	fi, err := os.Lstat(approvalPath)
	if err != nil || fi.Mode().Perm()&0o222 != 0 {
		t.Skip("no sealed root-owned golden receipt")
	}
	p := testProtocol(t)
	if p.Golden.Run != goldenRun {
		t.Fatal("protocol golden mark drifted")
	}
	runDir := img.RunPath(goldenRun)
	code, out := judgeWithImageDirect(t, img, "-judge", runDir, "-suite", "screenshot")
	if code != exitFail || !strings.Contains(out, "reason=screenshot_diff") {
		t.Fatalf("golden raw code=%d out=%s", code, out)
	}
	for _, viewport := range p.Geometry.ViewportOrder {
		if !strings.Contains(out, "viewport="+viewport+" numerator=201 denominator=10000") {
			t.Fatalf("golden counts drifted: %s", out)
		}
	}
	subject := extractField(t, out, "subject_sha256=")
	approval, err := img.ReadImported(approvalPath, maxReceiptBytesConst, "approval")
	if err != nil {
		t.Fatalf("golden receipt unreadable: %v", err)
	}
	if !bytes.Contains(approval, []byte(subject)) {
		t.Fatal("golden receipt not bound to the recomputed subject")
	}
	pin := sha256Hex(approval)
	accCode, accOut := judgeWithImageDirect(t, img, "-accept", runDir, "-suite", "screenshot", "-owner-approval-sha256", pin)
	if accCode != exitPass || !strings.Contains(accOut, "GATE AC-001 accepted") ||
		!strings.Contains(accOut, `"reason":"exact-owner-approval"`) || !strings.Contains(accOut, `"raw_verdict":"FAIL"`) {
		t.Fatalf("golden acceptance code=%d out=%s", accCode, accOut)
	}
	// The raw judgment stays byte-identical with the receipt present.
	code2, out2 := judgeWithImageDirect(t, img, "-judge", runDir, "-suite", "screenshot")
	if code2 != code || out2 != out {
		t.Fatal("golden raw evidence changed under acceptance")
	}
	// A self-owned or writable look-alike is refused, never accepted.
	t.Run("mutable look-alike refused", func(t *testing.T) {
		staged, root := testEnv(t)
		data, err := os.ReadFile(filepath.Join("/src", "docs", "spikes", "data", goldenRun, "samples", "samples.jsonl"))
		if err != nil {
			t.Skip("golden samples unreadable")
		}
		dir := staged.RunPath(goldenRun)
		if err := os.MkdirAll(filepath.Join(dir, "samples"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "samples", "samples.jsonl"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "approval.json"), approval, 0o644); err != nil {
			t.Fatal(err)
		}
		syncManifest(t, staged)
		manifestPath := filepath.Join(root, "inputs.sha256")
		if err := os.WriteFile(manifestPath, staged.Manifest, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("BOXSET_FRONTEND_IMAGE_ROOT", root)
		t.Setenv("BOXSET_FRONTEND_MANIFEST", manifestPath)
		var buf bytes.Buffer
		code := run([]string{"-accept", dir, "-suite", "screenshot", "-owner-approval-sha256", pin}, &buf, &buf)
		if code != exitInvalid || !strings.Contains(buf.String(), "record_mutable") {
			t.Fatalf("mutable look-alike accepted: %d %s", code, buf.String())
		}
	})
}

const maxReceiptBytesConst = 16384

// judgeWithImageDirect exercises the CLI with an explicit image (the
// production uid-0 path), bypassing the staged-environment helper.
func judgeWithImageDirect(t *testing.T, img *benchprofile.Image, args ...string) (int, string) {
	t.Helper()
	var out bytes.Buffer
	manifestPath := filepath.Join(t.TempDir(), "inputs.sha256")
	if err := os.WriteFile(manifestPath, img.Manifest, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOXSET_FRONTEND_IMAGE_ROOT", img.Root)
	t.Setenv("BOXSET_FRONTEND_MANIFEST", manifestPath)
	t.Setenv("BOXSET_FRONTEND_IMAGE_UID", "0")
	code := run(args, &out, &out)
	return code, out.String()
}
