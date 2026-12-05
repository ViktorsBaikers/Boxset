package media

import (
	"bytes"
	"context"
	stddebug "debug/elf"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gen2brain/avif"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
)

// SPIKE-001 is the bounded, source-instrumented capability matrix. It runs only
// through the annex command, one case per process, inside an admitted enclosing
// domain. Ordinary tests never select it.
var (
	matrixWorker = flag.String("artwork-worker", "", "covered boxset test binary used as the worker")
	matrixCase   = flag.String("artwork-case", "", "one closed SPIKE-001 case id")
	matrixRun    = flag.String("artwork-run", "", "owned directory for observations and coverage")
)

var matrixCases = map[string]bool{
	"C01": true, "C02": true, "C03": true, "C04": true, "C05": true,
	"C06": true, "C07": true, "C08": true, "C09": true, "C10": true,
	"C11": true, "C12": true, "C13": true, "C14": true, "C15": true,
	"C16": true, "C17": true, "C18": true, "C19": true, "C20": true,
	"C21a": true, "C21b": true, "C21c": true, "C21d": true,
	"C22": true, "C23": true, "C24": true, "C25": true,
}

// TestArtworkCapabilityMatrix is the SPIKE-001 entry point.
func TestArtworkCapabilityMatrix(t *testing.T) {
	if *matrixCase == "" {
		t.Skip("SPIKE-001 runs only through the annex command")
	}
	if !matrixCases[*matrixCase] {
		t.Fatalf("unknown SPIKE-001 case %q", *matrixCase)
	}
	if *matrixWorker == "" || *matrixRun == "" {
		t.Fatal("SPIKE-001 needs -artwork-worker and -artwork-run")
	}
	if absolute, err := filepath.Abs(*matrixRun); err == nil {
		*matrixRun = absolute
	}
	*matrixWorker = resolveWorker(*matrixWorker)
	if err := os.MkdirAll(*matrixRun, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Logf("SPIKE-CASE %s start", *matrixCase)
	switch *matrixCase {
	case "C01":
		matrixThreePairs(t)
	case "C02":
		matrixAlphaOutput(t)
	case "C03":
		matrixFirstFrame(t)
	case "C04":
		matrixEncodeSource(t, pngImage(t, 4000, 4000), KindPoster)
	case "C05":
		matrixEncodeSource(t, pngImage(t, 8192, 1), KindPoster)
	case "C06":
		_, err := Prepare(t.Context(), NewBudget(PreparationCost()), bytes.NewReader(pngImage(t, 1, 8192)), KindPoster, mustAttemptID(t))
		if err == nil || !strings.Contains(err.Error(), "exceeds the image bounds") {
			t.Fatalf("1x8192 = %v, want the recipe bound", err)
		}
		if _, statErr := os.Stat(filepath.Join(*matrixRun, "stage")); statErr == nil {
			t.Fatal("a refused preparation left staging")
		}
	case "C07":
		matrixEncodeSource(t, paddedPNG(t, 1, 1, int(ingest.MaxImageBytes)), KindPoster)
	case "C08":
		_, err := Prepare(t.Context(), NewBudget(PreparationCost()), bytes.NewReader(paddedPNG(t, 1, 1, int(ingest.MaxImageBytes)+1)), KindPoster, mustAttemptID(t))
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "image_too_large" {
			t.Fatalf("10MiB+1 = %v", err)
		}
	case "C09":
		_, err := Prepare(t.Context(), NewBudget(PreparationCost()), bytes.NewReader(pngHeader(8193, 1)), KindPoster, mustAttemptID(t))
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "image_dimensions_invalid" {
			t.Fatalf("side 8193 = %v", err)
		}
	case "C10":
		_, err := Prepare(t.Context(), NewBudget(PreparationCost()), bytes.NewReader(pngHeader(4000, 4001)), KindPoster, mustAttemptID(t))
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "image_pixels_exceeded" {
			t.Fatalf("4000x4001 = %v", err)
		}
	case "C11":
		source := jpegSource(t, 500, 750)
		_, err := Prepare(t.Context(), NewBudget(PreparationCost()), bytes.NewReader(source[:len(source)/2]), KindPoster, mustAttemptID(t))
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "image_malformed" {
			t.Fatalf("truncated jpeg = %v", err)
		}
	case "C12":
		_, err := Prepare(t.Context(), newBudget(), bytes.NewReader(gifFrameOutsideScreen(t)), KindPoster, mustAttemptID(t))
		var refused *ingest.Error
		if !errors.As(err, &refused) || refused.Reason != "image_malformed" {
			t.Fatalf("gif frame outside screen = %v", err)
		}
	case "C13":
		var calls int
		image.RegisterFormat("spike-sentinel", "\x00SPK", func(io.Reader) (image.Image, error) {
			calls++
			return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
		}, func(io.Reader) (image.Config, error) {
			calls++
			return image.Config{Width: 1, Height: 1}, nil
		})
		_, err := Prepare(t.Context(), newBudget(), strings.NewReader("\x00SPK"+strings.Repeat("\x00", 32)), KindPoster, mustAttemptID(t))
		if err == nil || calls != 0 {
			t.Fatalf("sentinel: err=%v calls=%d", err, calls)
		}
	case "C14":
		var calls int
		image.RegisterFormat("spike-avif-sentinel", "\x00\x00\x00\x18ftypavif", func(io.Reader) (image.Image, error) {
			calls++
			return image.NewRGBA(image.Rect(0, 0, 1, 1)), nil
		}, func(io.Reader) (image.Config, error) {
			calls++
			return image.Config{Width: 1, Height: 1}, nil
		})
		var box bytes.Buffer
		box.Write([]byte{0, 0, 0, 24})
		box.WriteString("ftypavifmif1")
		_, err := Prepare(t.Context(), newBudget(), &box, KindPoster, mustAttemptID(t))
		var refused *ingest.Error
		var source interface{ DiagnosticBoundary() string }
		if !errors.As(err, &refused) || refused.Reason != "image_malformed" || refused.Params["stage"] != "format" || !errors.As(err, &source) || source.DiagnosticBoundary() != "BC-ART-SRC:execution:ingest:source:format_admission:identity" {
			t.Fatalf("AVIF source = %v", err)
		}
		if calls != 0 {
			t.Fatalf("an AVIF callback ran %d times", calls)
		}
	case "C15", "C16":
		matrixFrameRefusal(t, *matrixCase)
	case "C17":
		matrixWriteFailure(t)
	case "C18":
		matrixH08(t)
	case "C19":
		var reads int
		reader := &countingReader{data: jpegSource(t, 64, 64), reads: &reads}
		if _, err := Prepare(t.Context(), NewBudget(PreparationCost()-1), reader, KindPoster, mustAttemptID(t)); !errors.Is(err, ErrAdmission) || reads != 0 {
			t.Fatalf("denied admission: err=%v reads=%d", err, reads)
		}
		matrixEncodeSource(t, jpegSource(t, 64, 64), KindPoster)
	case "C20":
		empty := filepath.Join(*matrixRun, "empty-observation")
		if err := os.MkdirAll(empty, 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := engineWitness(empty, time.Now()); err == nil {
			t.Fatal("missing coverage was accepted as an engine witness")
		}
		mixed := filepath.Join(*matrixRun, "mixed-observation")
		if err := os.MkdirAll(mixed, 0o700); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"covmeta.aaaaaaaa", "covmeta.bbbbbbbb"} {
			if err := os.WriteFile(filepath.Join(mixed, name), []byte("stale\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := engineWitness(mixed, time.Now()); err == nil {
			t.Fatal("mixed coverage metadata was accepted as an engine witness")
		}
		stale := filepath.Join(*matrixRun, "stale-observation")
		if err := os.MkdirAll(stale, 0o700); err != nil {
			t.Fatal(err)
		}
		hash := "0123456789abcdef"
		if err := os.WriteFile(filepath.Join(stale, "covmeta."+hash), []byte("stale\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		old := time.Now().Add(-time.Hour).UnixNano()
		counter := fmt.Sprintf("covcounters.%s.1.%d", hash, old)
		if err := os.WriteFile(filepath.Join(stale, counter), []byte("stale\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := engineWitness(stale, time.Now()); err == nil || !strings.Contains(err.Error(), "predates this run") {
			t.Fatalf("a single-meta observation from an earlier run = %v, want the freshness refusal", err)
		}
		foreign := filepath.Join(*matrixRun, "foreign-observation")
		if err := os.MkdirAll(foreign, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(foreign, "covmeta.0123456789abcdef"), []byte("meta\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		counter = fmt.Sprintf("covcounters.fedcba9876543210.1.%d", time.Now().UnixNano())
		if err := os.WriteFile(filepath.Join(foreign, counter), []byte("counter\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := engineWitness(foreign, time.Now()); err == nil || !strings.Contains(err.Error(), "does not belong to build") {
			t.Fatalf("a foreign counter build = %v, want the build-identity refusal", err)
		}
	case "C21a", "C21b", "C21c", "C21d":
		matrixParentDeath(t, *matrixCase)
	case "C22":
		dir := filepath.Join(*matrixRun, "c22")
		attempts, err := NewAttempts(dir)
		if err != nil {
			t.Fatal(err)
		}
		active := mustAttemptID(t)
		if err := attempts.Begin(active); err != nil {
			t.Fatal(err)
		}
		if err := attempts.RecordReservation(active, 4096); err != nil {
			t.Fatal(err)
		}
		foreign := matrixGuardianResult(t, mustAttemptID(t))
		if state, err := attempts.Observe(foreign); err == nil || state != StateUnknown {
			t.Fatalf("foreign observation = %q, %v, want refused uncertainty", state, err)
		}
		if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
			t.Fatalf("foreign completion admitted a retry: %v", err)
		}
		uncertain := matrixGuardianResult(t, active)
		uncertain.Completion.State = child.CompletionUnknown
		if state, err := attempts.Observe(uncertain); err != nil || state != StateUnknown {
			t.Fatalf("matching non-quiescent observation = %q, %v, want unknown", state, err)
		}
		if reserved, err := attempts.Reserved(active); err != nil || reserved != 4096 {
			t.Fatalf("uncertain survivor reservation = %d, %v", reserved, err)
		}
		if outstanding, err := attempts.OutstandingReservation(); err != nil || outstanding != 4096 {
			t.Fatalf("uncertain survivor charge = %d, %v", outstanding, err)
		}
		if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
			t.Fatalf("uncertain survivor admitted a retry: %v", err)
		}
		if !strings.Contains(fmt.Sprint(attemptsUncertainty(t, attempts)), "attempt_uncertain") {
			t.Fatal("uncertainty is not distinguishable in diagnostics")
		}
	case "C23":
		matrixIdle(t)
	case "C25":
		matrixWorkCodecRefusal(t)
	case "C24":
		dir := filepath.Join(*matrixRun, "c24")
		attempts, err := NewAttempts(dir)
		if err != nil {
			t.Fatal(err)
		}
		old := mustAttemptID(t)
		if err := attempts.Begin(old); err != nil {
			t.Fatal(err)
		}
		launch, err := attempts.MarkLaunched(old)
		if err != nil {
			t.Fatal(err)
		}
		if err := attempts.Complete(old, launch, matrixGuardianResult(t, old)); err != nil {
			t.Fatal(err)
		}
		if err := attempts.Begin(mustAttemptID(t)); err != nil {
			t.Fatalf("matching old completion did not permit one replacement: %v", err)
		}
	}
	t.Logf("SPIKE-CASE %s complete", *matrixCase)
}

// matrixThreePairs runs C01's three sequential poster pairs. C01 measures each
// pair's parent-observed start→Reply window, from the child start to the intact
// Reply, through the production seams; it is not an encode-only span, so
// AC-008's encode trigger stays reserved-domain. A window over one second is a
// D-26 revisit observation and fails the case instead of counting as complete.
// The reservation breach is recorded as refused; a granted breach is also a
// revisit.
func matrixThreePairs(t *testing.T) {
	t.Helper()
	source := jpegSource(t, 500, 750)
	runStarted := time.Now()
	revisit := false
	for run := 1; run <= 3; run++ {
		elapsed := matrixPairWindow(t, source, KindPoster)
		outcome := "within-budget"
		if elapsed > time.Second {
			outcome = "D26-REVISIT"
			revisit = true
		}
		record := fmt.Sprintf(`{"case":"C01","pair":%d,"window":"start-to-reply","elapsed_ns":%d,"outcome":%q}`+"\n", run, elapsed.Nanoseconds(), outcome)
		appendMatrixRecord(t, record)
	}
	breach := NewBudget(PreparationCost() - 1)
	if err := breach.Reserve(PreparationCost()); !errors.Is(err, ErrAdmission) {
		appendMatrixRecord(t, `{"case":"C01","observation":"memory-breach-negative-control","outcome":"D26-REVISIT"}`+"\n")
		revisit = true
	} else {
		appendMatrixRecord(t, `{"case":"C01","observation":"memory-breach-negative-control","outcome":"refused"}`+"\n")
	}
	witness, err := engineWitness(filepath.Join(*matrixRun, "coverage"), runStarted)
	if err != nil {
		t.Fatal(err)
	}
	if witness.avifInitialize == 0 || witness.compilerBranch == 0 || witness.interpBranch != 0 {
		t.Fatalf("compiler witness = %+v", witness)
	}
	if revisit {
		t.Fatalf("C01 recorded a D26-REVISIT observation")
	}
}

// matrixPairWindow encodes one pair and returns the worker window the production
// seams observe, from the child start to the intact Reply before verification.
func matrixPairWindow(t *testing.T, source []byte, kind Kind) time.Duration {
	t.Helper()
	previousStart, previousReply := startChild, afterReply
	started := time.Time{}
	window := time.Duration(0)
	startedObserved, replyObserved := false, false
	startChild = func(ctx context.Context, spec child.Spec, in io.Reader) (*child.Proc, error) {
		startedObserved = true
		started = time.Now()
		return previousStart(ctx, spec, in)
	}
	afterReply = func(child.AttemptID) {
		replyObserved = true
		window = time.Since(started)
	}
	defer func() { startChild, afterReply = previousStart, previousReply }()
	matrixEncodeSource(t, source, kind)
	if !startedObserved || !replyObserved || window <= 0 {
		t.Fatalf("pair window not observed: start=%v reply=%v window=%s", startedObserved, replyObserved, window)
	}
	return window
}

func appendMatrixRecord(t *testing.T, record string) {
	t.Helper()
	file, err := os.OpenFile(filepath.Join(*matrixRun, "c01.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(record); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func matrixGuardianResult(t *testing.T, id child.AttemptID) child.Result {
	t.Helper()
	result, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: id,
	})
	if err != nil || result.Completion.AttemptID != id || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("guardian result = %+v, %v", result.Completion, err)
	}
	return result
}

func matrixEncodeSource(t *testing.T, source []byte, kind Kind) Batch {
	t.Helper()
	runner, attempt := matrixRunner(t, kind)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	batch, err := runner.Encode(ctx, bytes.NewReader(source), kind, attempt)
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Variants) == 0 {
		t.Fatal("no variants")
	}
	return batch
}

// matrixAlphaOutput requires the parent preparation to retain source alpha and
// an AVIF variant to still carry partial alpha; the JPEG fallback flattens it.
func matrixAlphaOutput(t *testing.T) {
	t.Helper()
	source := alphaPNG(t, 500, 750)
	prepared, err := Prepare(t.Context(), newBudget(), bytes.NewReader(source), KindPoster, mustAttemptID(t))
	if err != nil {
		t.Fatal(err)
	}
	hasAlpha := false
	for i := 3; i < len(prepared.Planes[0].Bytes); i += 4 {
		if prepared.Planes[0].Bytes[i] != 0xFF {
			hasAlpha = true
			break
		}
	}
	prepared.Close()
	if !hasAlpha {
		t.Fatal("parent preparation dropped the source alpha")
	}
	batch := matrixEncodeSource(t, source, KindPoster)
	for _, variant := range batch.Variants {
		switch variant.Codec {
		case CodecAVIF:
			decoded, err := avif.Decode(bytes.NewReader(variant.Bytes))
			if err != nil {
				t.Fatalf("AVIF decode: %v", err)
			}
			opaque := image.NewNRGBA(decoded.Bounds())
			draw.Draw(opaque, opaque.Bounds(), decoded, decoded.Bounds().Min, draw.Src)
			partial := false
			for i := 3; i < len(opaque.Pix); i += 4 {
				if opaque.Pix[i] != 0xFF {
					partial = true
					break
				}
			}
			if !partial {
				t.Fatal("AVIF variant dropped the prepared alpha")
			}
		case CodecJPEG:
			if _, err := jpeg.DecodeConfig(bytes.NewReader(variant.Bytes)); err != nil {
				t.Fatalf("JPEG fallback output: %v", err)
			}
		}
	}
}

// matrixFirstFrame requires the animated source to prepare and encode exactly
// one still per recipe width, with no animation expansion.
func matrixFirstFrame(t *testing.T) {
	t.Helper()
	source := animatedGIF(t, 500, 750)
	prepared, err := Prepare(t.Context(), newBudget(), bytes.NewReader(source), KindPoster, mustAttemptID(t))
	if err != nil {
		t.Fatal(err)
	}
	planes := len(prepared.Planes)
	prepared.Close()
	if planes != len(KindPoster.widths()) {
		t.Fatalf("animated source prepared %d planes, want one still per width", planes)
	}
	batch := matrixEncodeSource(t, source, KindPoster)
	if len(batch.Variants) != len(KindPoster.widths()) {
		t.Fatalf("animated source produced %d variants, want one still per width", len(batch.Variants))
	}
	for i, variant := range batch.Variants {
		want := [][2]uint32{{200, 300}, {400, 600}}[i]
		if variant.Width != want[0] || variant.Height != want[1] {
			t.Fatalf("variant %d = %dx%d, want %dx%d", i, variant.Width, variant.Height, want[0], want[1])
		}
		if variant.Codec == CodecAVIF {
			decoded, err := avif.DecodeAll(bytes.NewReader(variant.Bytes))
			if err != nil {
				t.Fatalf("variant %d animation decode: %v", i, err)
			}
			if len(decoded.Image) != 1 {
				t.Fatalf("variant %d holds %d frames, want one still", i, len(decoded.Image))
			}
		}
	}
}

func matrixRunner(t *testing.T, kind Kind) (*Runner, child.AttemptID) {
	t.Helper()
	dir := filepath.Join(*matrixRun, "attempts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(*matrixRun, "stage")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	attempts, err := NewAttempts(dir)
	if err != nil {
		t.Fatal(err)
	}
	cover := filepath.Join(*matrixRun, "coverage")
	if err := os.MkdirAll(cover, 0o700); err != nil {
		t.Fatal(err)
	}
	return &Runner{
		WorkerPath:        *matrixWorker,
		StageRoot:         stage,
		Attempts:          attempts,
		Budget:            NewBudget(PreparationCost() + 256<<20),
		WorkerReservation: 64 << 20,
		Timeout:           9 * time.Minute,
		workerArgs:        []string{WorkerEntry, cover},
	}, mustAttemptID(t)
}

func newBudget() *Budget { return NewBudget(PreparationCost() + 4<<20) }

// resolveWorker makes a relative plan-command worker path absolute against the
// repository root the test process may run below.
func resolveWorker(path string) string {
	if path == "" || filepath.IsAbs(path) {
		return path
	}
	current, err := os.Getwd()
	if err != nil {
		return path
	}
	for {
		candidate := filepath.Join(current, path)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(current)
		if parent == current {
			return path
		}
		current = parent
	}
}

// matrixFrameRefusal requires short and trailing frames to be refused before a
// successful Reply exists.
func matrixFrameRefusal(t *testing.T, which string) {
	t.Helper()
	attempt := mustAttemptID(t)
	frame := twoOnePixelPlanes(t, attempt)
	if which == "C15" {
		frame = frame[:len(frame)-2]
	} else {
		frame = append(frame, 'x')
	}
	t.Chdir(t.TempDir())
	err := RunWorker(bytes.NewReader(frame))
	if !errors.Is(err, ErrProtocol) {
		t.Fatalf("%s = %v", which, err)
	}
	if _, err := os.Stat("reply.bin"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("%s wrote a Reply", which)
	}
}

// matrixWorkCodecRefusal requires a Work header naming a codec outside the
// admitted AVIF/JPEG set to be refused at the header stage as a bounded protocol
// error with no Reply and no plane read.
func matrixWorkCodecRefusal(t *testing.T) {
	t.Helper()
	attempt := mustAttemptID(t)
	prepared, err := Prepare(t.Context(), newBudget(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	var frame bytes.Buffer
	if err := prepared.writeWork(&frame, Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}); err != nil {
		t.Fatal(err)
	}
	for _, codec := range []byte{0, 3} {
		raw := append([]byte(nil), frame.Bytes()...)
		raw[6] = raw[6]&^workPolicyMask | codec
		source := &consumedReader{data: raw}
		t.Chdir(t.TempDir())
		if err := RunWorker(source); !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), "Work kind, policy or codec") {
			t.Fatalf("Work codec %d = %v, want the header-stage protocol refusal", codec, err)
		}
		if source.used != workHeaderSize {
			t.Fatalf("Work codec %d read %d bytes, want only the %d-byte header", codec, source.used, workHeaderSize)
		}
		if _, err := os.Stat("reply.bin"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Work codec %d wrote a Reply", codec)
		}
	}
}

// consumedReader counts the bytes a reader handed to its consumer.
type consumedReader struct {
	data []byte
	used int
}

func (r *consumedReader) Read(p []byte) (int, error) {
	if r.used >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.used:])
	r.used += n
	return n, nil
}

// matrixWriteFailure requires a worker whose output cannot be written to fail
// without publishing a Reply. A root runner bypasses directory permissions, so
// the case is not claimed there.
func matrixWriteFailure(t *testing.T) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Fatal("C17 NOT-RUN: root bypasses directory permissions; rerun as a non-root user")
	}
	attempt := mustAttemptID(t)
	prepared, err := Prepare(t.Context(), NewBudget(PreparationCost()), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	var frame bytes.Buffer
	if err := prepared.writeWork(&frame, admittedEngine()); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	t.Chdir(dir)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if err := RunWorker(bytes.NewReader(frame.Bytes())); err == nil {
		t.Fatal("a worker with an unwritable output root succeeded")
	}
}

// matrixH08 requires a genuine H08 domain: the covered worker itself is built
// for an interpreter-only target (386 or arm/v7), driven directly with a
// prepared JPEG Work frame, and its own pinned dispatch records the interpreter
// branch with zero compiler and zero AVIF initialization. The worker target is
// read from the invoked binary, not from the harness, so a compiler-host test
// process cannot disqualify an executable H08 worker.
func matrixH08(t *testing.T) {
	t.Helper()
	machine, err := workerMachine(*matrixWorker)
	if err != nil {
		t.Fatalf("C18 worker target: %v", err)
	}
	if machine != stddebug.EM_386 && machine != stddebug.EM_ARM {
		t.Fatalf("C18 NOT-RUN: %s is %v, not an interpreter-only worker", *matrixWorker, machine)
	}
	attempt := mustAttemptID(t)
	prepared, err := Prepare(t.Context(), newBudget(), bytes.NewReader(jpegSource(t, 500, 750)), KindPoster, attempt)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	cover := filepath.Join(*matrixRun, "coverage-h08")
	if err := os.MkdirAll(cover, 0o700); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	var frame bytes.Buffer
	if err := prepared.writeWork(&frame, Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	argv := []string{*matrixWorker, WorkerEntry, cover}
	if machine == stddebug.EM_ARM {
		qemu, err := exec.LookPath("qemu-arm")
		if err != nil {
			t.Fatalf("C18 EM_ARM worker needs qemu-arm: %v", err)
		}
		argv = append([]string{qemu}, argv...)
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{child.Marker}
	cmd.Stdin = bytes.NewReader(frame.Bytes())
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("C18 worker: %v\n%s", err, output)
	}
	for i, want := range [][2]uint32{{200, 300}, {400, 600}} {
		raw, err := os.ReadFile(filepath.Join(dir, variantName(i, CodecJPEG)))
		if err != nil {
			t.Fatalf("C18 variant %d: %v", i, err)
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || uint32(config.Width) != want[0] || uint32(config.Height) != want[1] {
			t.Fatalf("C18 variant %d = %dx%d %v, want %dx%d", i, config.Width, config.Height, err, want[0], want[1])
		}
	}
	witness, err := engineWitness(cover, started)
	if err != nil {
		t.Fatal(err)
	}
	if witness.avifInitialize != 0 || witness.compilerBranch != 0 || witness.interpBranch == 0 {
		t.Fatalf("H08 witness = %+v", witness)
	}
}

// workerMachine reads the invoked worker binary's ELF target.
func workerMachine(path string) (stddebug.Machine, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = file.Close() }()
	info, err := stddebug.NewFile(file)
	if err != nil {
		return 0, err
	}
	return info.Machine, nil
}

// matrixParentDeath starts a helper that dies in the named window and requires
// the durable outcome that window leaves behind.
func matrixParentDeath(t *testing.T, which string) {
	t.Helper()
	dir := filepath.Join(*matrixRun, which)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "source.jpg")
	if err := os.WriteFile(source, jpegSource(t, 500, 750), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(*matrixRun, "coverage"), 0o700); err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	modes := map[string]string{"C21a": "prelaunch", "C21b": "launch", "C21c": "verify", "C21d": "complete"}
	cmd := exec.Command(os.Args[0], "-test.run=^TestArtworkMatrixParentDeath$",
		"-artwork-worker", *matrixWorker, "-artwork-run", *matrixRun, "--",
		modes[which], filepath.Join(dir, "attempts"), filepath.Join(dir, "stage"), source,
		hex.EncodeToString(attempt[:]))
	cmd.Env = append(os.Environ(), "BOXSET_ARTWORK_MATRIX_DEATH=1")
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 9 {
		t.Fatalf("%s helper: %v\n%s", which, err, output)
	}
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	switch which {
	case "C21a":
		if err := attempts.Begin(mustAttemptID(t)); err != nil {
			t.Fatalf("pre-launch death blocked redispatch: %v", err)
		}
	case "C21b", "C21c":
		if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
			t.Fatalf("%s admitted a replacement: %v", which, err)
		}
		if reserved, err := attempts.Reserved(attempt); err != nil || reserved <= 0 {
			t.Fatalf("%s persisted reservation = %d, %v", which, reserved, err)
		}
		if which == "C21b" {
			// The launch seam is before any Work byte, so the death reached the
			// launched window and no Reply can exist; C21c owns the full Reply
			// and variant assertion.
			if _, err := os.Stat(filepath.Join(dir, "launch-reached")); err != nil {
				t.Fatalf("C21b did not reach the launched window: %v", err)
			}
			assertStageWithoutReply(t, filepath.Join(dir, "stage"))
		} else {
			assertRetainedStaging(t, filepath.Join(dir, "stage"), attempt)
		}
	case "C21d":
		if state, err := attempts.State(attempt); err != nil || state != StateComplete {
			t.Fatalf("%s durable state = %q, %v", which, state, err)
		}
		if err := attempts.Begin(mustAttemptID(t)); err != nil {
			t.Fatalf("%s did not reconcile the committed attempt: %v", which, err)
		}
	}
}

// assertStageWithoutReply requires some staging to remain after a death before
// any Work byte, and no Reply in it.
func assertStageWithoutReply(t *testing.T, stageRoot string) {
	t.Helper()
	entries, err := os.ReadDir(stageRoot)
	if err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatalf("retained staging = %v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(stageRoot, entries[0].Name(), "reply.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("launch-window staging holds a Reply: %v", err)
	}
}

func matrixIdle(t *testing.T) {
	t.Helper()
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writeEnd.Close() }()
	dir := t.TempDir()
	idleCover := filepath.Join(*matrixRun, "coverage-idle")
	if err := os.MkdirAll(idleCover, 0o700); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	proc, err := child.Start(t.Context(), child.Spec{
		Path:      *matrixWorker,
		Args:      []string{WorkerEntry, idleCover},
		Dir:       dir,
		Timeout:   40 * time.Second,
		AttemptID: mustAttemptID(t),
	}, readEnd)
	_ = readEnd.Close()
	if err != nil {
		t.Fatal(err)
	}
	result, _ := proc.Wait()
	elapsed := time.Since(started)
	if result.Exit != 0 || result.Completion.State != child.TreeQuiescent || elapsed < 29*time.Second || elapsed > 40*time.Second {
		t.Fatalf("idle exit: exit=%d completion=%s elapsed=%s", result.Exit, result.Completion.State, elapsed)
	}
}

// TestArtworkMatrixParentDeath is the helper that dies in one parent window.
func TestArtworkMatrixParentDeath(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_MATRIX_DEATH") != "1" {
		t.Skip("not the matrix parent-death helper")
	}
	values := helperValues()
	if len(values) != 5 {
		os.Exit(3)
	}
	mode := values[0]
	attemptID, err := parseAttemptID(values[4])
	if err != nil {
		os.Exit(3)
	}
	source, err := os.Open(values[3])
	if err != nil {
		os.Exit(3)
	}
	defer func() { _ = source.Close() }()
	attempts, err := NewAttempts(values[1])
	if err != nil {
		os.Exit(3)
	}
	runner := &Runner{
		WorkerPath:        resolveWorker(*matrixWorker),
		StageRoot:         values[2],
		Attempts:          attempts,
		Budget:            NewBudget(PreparationCost() + 256<<20),
		WorkerReservation: 64 << 20,
		Timeout:           9 * time.Minute,
		workerArgs:        []string{WorkerEntry, filepath.Join(*matrixRun, "coverage")},
	}
	die := func() { os.Exit(9) }
	switch mode {
	case "prelaunch":
		beforeLaunch = func(child.AttemptID) {
			time.Sleep(100 * time.Millisecond)
			die()
		}
	case "launch":
		afterLaunch = func(child.AttemptID) {
			marker := filepath.Join(filepath.Dir(values[1]), "launch-reached")
			file, err := os.OpenFile(marker, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
			if err != nil {
				os.Exit(3)
			}
			_, _ = file.WriteString("launched\n")
			_ = file.Sync()
			_ = file.Close()
			die()
		}
	case "reply":
		afterReply = func(child.AttemptID) { die() }
	case "verify":
		beforeComplete = func(Batch, child.Completion) { die() }
	case "complete":
		afterComplete = func(child.AttemptID) { die() }
	default:
		os.Exit(3)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if _, err := runner.Encode(ctx, source, KindPoster, attemptID); err != nil {
		os.Exit(3)
	}
	os.Exit(4)
}

type coverageWitness struct {
	avifInitialize int64
	compilerBranch int64
	interpBranch   int64
}

// parseCounterName reads the build hash and run timestamp from a
// covcounters.<hash>.<pid>.<unixnano> name.
func parseCounterName(name string) (string, time.Time, error) {
	parts := strings.Split(name, ".")
	if len(parts) != 4 || parts[0] != "covcounters" || parts[1] == "" {
		return "", time.Time{}, fmt.Errorf("coverage counter %q is not a run observation", name)
	}
	nanos, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || nanos <= 0 {
		return "", time.Time{}, fmt.Errorf("coverage counter %q has no run time", name)
	}
	return parts[1], time.Unix(0, nanos), nil
}

// engineWitness converts the worker's runtime coverage into the exact dispatch
// observation. Missing metadata, missing blocks, a mixed engine, a counter from
// another build, or a counter written before since is invalid.
func engineWitness(coverDir string, since time.Time) (coverageWitness, error) {
	var witness coverageWitness
	entries, err := os.ReadDir(coverDir)
	if err != nil {
		return witness, err
	}
	metaName := ""
	counterNames := make([]string, 0, 1)
	for _, entry := range entries {
		switch {
		case strings.HasPrefix(entry.Name(), "covmeta."):
			if metaName != "" {
				return witness, fmt.Errorf("coverage metadata is mixed: %s and %s", metaName, entry.Name())
			}
			metaName = entry.Name()
		case strings.HasPrefix(entry.Name(), "covcounters."):
			counterNames = append(counterNames, entry.Name())
		}
	}
	// One build identity and at least one counter file: a directory mixing runs
	// (or holding no observation at all) is stale, not fresh evidence.
	meta := 0
	if metaName != "" {
		meta = 1
	}
	if meta != 1 || len(counterNames) == 0 {
		return witness, fmt.Errorf("coverage metadata is not one fresh run: meta=%d counters=%d", meta, len(counterNames))
	}
	metaHash := strings.TrimPrefix(metaName, "covmeta.")
	for _, name := range counterNames {
		hash, stamp, err := parseCounterName(name)
		if err != nil {
			return witness, err
		}
		if hash != metaHash {
			return witness, fmt.Errorf("coverage counter %s does not belong to build %s", name, metaHash)
		}
		if stamp.Before(since) {
			return witness, fmt.Errorf("coverage counter %s predates this run", name)
		}
	}
	profile := filepath.Join(coverDir, "cover.txt")

	cmd := exec.Command("go", "tool", "covdata", "textfmt", "-i", coverDir, "-o", profile)
	if output, err := cmd.CombinedOutput(); err != nil {
		return witness, fmt.Errorf("covdata: %w: %s", err, output)
	}
	raw, err := os.ReadFile(profile)
	if err != nil {
		return witness, err
	}
	witness, foundAvif, foundCompiler, foundInterp := parseCoverageWitness(string(raw))
	if !foundAvif || !foundCompiler || !foundInterp {
		return witness, fmt.Errorf("coverage does not hold the pinned avif/wazero blocks")
	}
	return witness, nil
}

// parseCoverageWitness sums the pinned source blocks. Coverage profiles name
// dependencies by import path, so the predicate matches the module import path
// (and the module-cache spelling some toolchains emit), never a bare filename.
func parseCoverageWitness(raw string) (witness coverageWitness, foundAvif, foundCompiler, foundInterp bool) {
	for _, line := range strings.Split(raw, "\n") {
		path, start, end, count, ok := parseCoverLine(line)
		if !ok {
			continue
		}
		switch {
		case pinnedPath(path, "github.com/gen2brain/avif/avif_wazero.go", "avif@v0.6.0/avif_wazero.go") && start <= 420 && end >= 392:
			foundAvif = true
			witness.avifInitialize += count
		// runtime.go:157 is the shared CompilerSupports condition, which runs on
		// both engines. The dispatch is the assignment block it selects:
		// compiler starts at 158, interpreter at 160.
		case pinnedPath(path, "github.com/tetratelabs/wazero/runtime.go", "wazero@v1.12.0/runtime.go") && start == 158:
			foundCompiler = true
			witness.compilerBranch += count
		case pinnedPath(path, "github.com/tetratelabs/wazero/runtime.go", "wazero@v1.12.0/runtime.go") && start == 160:
			foundInterp = true
			witness.interpBranch += count
		}
	}
	return witness, foundAvif, foundCompiler, foundInterp
}

func pinnedPath(path, importPath, modulePath string) bool {
	return strings.HasSuffix(path, importPath) || strings.HasSuffix(path, modulePath)
}

// TestEngineWitnessProfile pins the predicate against profile lines derived from
// real `go tool covdata textfmt` output for both dispatch directions on
// go1.27.4/amd64 (the interpreter direction was produced with
// GODEBUG=cpu.sse41=off); only the two dispatch counts are substituted. The
// shared condition at 157 runs on both and is not a dispatch observation.
func TestEngineWitnessProfile(t *testing.T) {
	const (
		avifBlock    = "github.com/gen2brain/avif/avif_wazero.go:420.3,421.1 1 0"
		avifSeen     = "github.com/gen2brain/avif/avif_wazero.go:420.3,421.1 1 1"
		condition    = "github.com/tetratelabs/wazero/runtime.go:157.3,157.56 1 1"
		compilerLine = "github.com/tetratelabs/wazero/runtime.go:158.4,159.1 1 %d"
		interpLine   = "github.com/tetratelabs/wazero/runtime.go:160.4,161.1 1 %d"
	)
	for _, tc := range []struct {
		name             string
		raw              string
		avif             int64
		compiler, interp int64
	}{
		{"compiler", strings.Join([]string{avifBlock, condition, fmt.Sprintf(compilerLine, 1), fmt.Sprintf(interpLine, 0)}, "\n"), 0, 1, 0},
		{"interpreter", strings.Join([]string{avifBlock, condition, fmt.Sprintf(compilerLine, 0), fmt.Sprintf(interpLine, 1)}, "\n"), 0, 0, 1},
		// Positive avif initialization: dropping the accumulation reds here.
		{"avif count", strings.Join([]string{avifSeen, condition, fmt.Sprintf(compilerLine, 0), fmt.Sprintf(interpLine, 0)}, "\n"), 1, 0, 0},
	} {
		witness, foundAvif, foundCompiler, foundInterp := parseCoverageWitness(tc.raw)
		if !foundAvif || !foundCompiler || !foundInterp {
			t.Fatalf("%s: found = %v/%v/%v", tc.name, foundAvif, foundCompiler, foundInterp)
		}
		if witness.avifInitialize != tc.avif || witness.compilerBranch != tc.compiler || witness.interpBranch != tc.interp {
			t.Fatalf("%s: witness = %+v", tc.name, witness)
		}
	}
}

func parseCoverLine(line string) (path string, start, end int, count int64, ok bool) {
	colon := strings.LastIndex(line, ":")
	if colon < 0 {
		return "", 0, 0, 0, false
	}
	path = line[:colon]
	fields := strings.Fields(line[colon+1:])
	if len(fields) != 3 {
		return "", 0, 0, 0, false
	}
	parts := strings.Split(fields[0], ",")
	if len(parts) != 2 {
		return "", 0, 0, 0, false
	}
	startField := strings.Split(parts[0], ".")
	endField := strings.Split(parts[1], ".")
	if len(startField) != 2 || len(endField) != 2 {
		return "", 0, 0, 0, false
	}
	var err error
	start, err = strconv.Atoi(startField[0])
	if err != nil {
		return "", 0, 0, 0, false
	}
	end, err = strconv.Atoi(endField[0])
	if err != nil {
		return "", 0, 0, 0, false
	}
	count, err = strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return "", 0, 0, 0, false
	}
	return path, start, end, count, true
}

func attemptsUncertainty(t *testing.T, attempts *Attempts) error {
	t.Helper()
	return attempts.Begin(mustAttemptID(t))
}

func alphaPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 200, A: uint8(x % 256)})
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, img); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func animatedGIF(t *testing.T, width, height int) []byte {
	t.Helper()
	palette := color.Palette{color.Black, color.White, color.RGBA{R: 200, G: 20, B: 20, A: 255}}
	frames := make([]*image.Paletted, 2)
	for i := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, width, height), palette)
		for y := range height {
			for x := range width {
				frame.SetColorIndex(x, y, uint8((x+y+i)%3))
			}
		}
		frames[i] = frame
	}
	var out bytes.Buffer
	if err := gif.EncodeAll(&out, &gif.GIF{Image: frames, Delay: []int{2, 2}, LoopCount: 2}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// gifFrameOutsideScreen patches a valid GIF's logical screen smaller than its
// first frame, which the standard decoder refuses.
func gifFrameOutsideScreen(t *testing.T) []byte {
	t.Helper()
	raw := animatedGIF(t, 10, 10)
	if len(raw) < 10 {
		t.Fatal("short gif")
	}
	binary.LittleEndian.PutUint16(raw[6:8], 1)
	binary.LittleEndian.PutUint16(raw[8:10], 1)
	return raw
}

func pngImage(t *testing.T, width, height int) []byte {
	t.Helper()
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewGray(image.Rect(0, 0, width, height))); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// paddedPNG returns a valid PNG of exactly size bytes.
func paddedPNG(t *testing.T, width, height, size int) []byte {
	t.Helper()
	raw := pngImage(t, width, height)
	end := len(raw) - 12
	pad := size - len(raw) - 12
	if pad < 0 {
		t.Fatalf("png is %d bytes, above %d", len(raw), size)
	}
	padded := append([]byte{}, raw[:end]...)
	padded = append(padded, pngChunk("prVt", make([]byte, pad))...)
	return append(padded, raw[end:]...)
}

func pngHeader(width, height uint32) []byte {
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], width)
	binary.BigEndian.PutUint32(ihdr[4:], height)
	ihdr[8] = 8
	ihdr[9] = 0
	data := []byte("\x89PNG\r\n\x1a\n")
	data = append(data, pngChunk("IHDR", ihdr)...)
	return append(data, pngChunk("IEND", nil)...)
}

// pngChunk returns one CRC-correct PNG chunk.
func pngChunk(kind string, data []byte) []byte {
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(data)))
	chunk = append(chunk, kind...)
	chunk = append(chunk, data...)
	return binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(append([]byte(kind), data...)))
}
