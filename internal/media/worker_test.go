package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tetratelabs/wazero"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// TestAdmitEngine pins the complete literal target policy: only targets
// wazero's Compiler covers admit AVIF; every other target is the genuine H08
// JPEG route. Both lists are explicit, so deleting any positive pair reds.
func TestAdmitEngine(t *testing.T) {
	avif := Engine{Codec: CodecAVIF, Reason: ReasonNone}
	jpeg := Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}
	positive := map[string]bool{
		"linux/arm64": true, "darwin/arm64": true, "freebsd/arm64": true,
		"netbsd/arm64": true, "windows/arm64": true,
		"linux/amd64": true, "darwin/amd64": true, "freebsd/amd64": true,
		"netbsd/amd64": true, "windows/amd64": true, "dragonfly/amd64": true,
		"solaris/amd64": true, "illumos/amd64": true,
	}
	gooses := []string{
		"linux", "darwin", "freebsd", "netbsd", "windows",
		"dragonfly", "solaris", "illumos", "openbsd", "aix", "plan9",
		"android", "ios", "js", "wasip1",
	}
	goarches := []string{
		"amd64", "arm64", "arm", "386", "riscv64", "ppc64", "loong64",
		"mips", "mips64", "mips64le", "mipsle", "ppc64le", "s390x", "wasm",
	}
	for _, goos := range gooses {
		for _, goarch := range goarches {
			want := jpeg
			if positive[goos+"/"+goarch] {
				want = avif
			}
			if got := AdmitEngine(goos, goarch); got != want {
				t.Fatalf("AdmitEngine(%s/%s) = %+v, want %+v", goos, goarch, got, want)
			}
		}
	}
}

// TestArtworkDispatchWitness requires a positive witness to imply the CPU
// features it depends on, and the witness to agree with the production
// forced-compiler runtime attempt. The converse does not hold: a host can
// report SSE4.1/LSE and still deny the executable mmap that the compiler needs,
// and the product correctly falls back to H08 JPEG there.
func TestArtworkDispatchWitness(t *testing.T) {
	if CompilerWitness() && !TargetAdmitsAVIF() {
		t.Fatalf("CompilerWitness = true but the independent CPU features do not admit AVIF")
	}
	if !TargetAdmitsAVIF() {
		return
	}
	probe := compilerRuntimeProbe(context.Background())
	if witness := CompilerWitness(); witness != probe {
		t.Fatalf("CompilerWitness = %v but the forced-compiler runtime attempt = %v", witness, probe)
	}
}

// TestAdmittedEngineRoute requires a failed witness to be the only route from a
// compiler target to the genuine H08 JPEG codec.
func TestAdmittedEngineRoute(t *testing.T) {
	avif := Engine{Codec: CodecAVIF, Reason: ReasonNone}
	jpeg := Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}
	for _, tc := range []struct {
		name    string
		engine  Engine
		witness bool
		want    Engine
	}{
		{"avif witness", avif, true, avif},
		{"avif without witness", avif, false, jpeg},
		{"jpeg without witness", jpeg, false, jpeg},
		{"jpeg with witness", jpeg, true, jpeg},
	} {
		if got := routeEngine(tc.engine, tc.witness); got != tc.want {
			t.Fatalf("%s = %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// TestArtworkWorker requires a real JPEG source to be prepared and encoded by
// the same-binary worker, with every output verified against the Reply before
// the attempt commits and the budget returns to zero. On a target that passes
// the build policy the output must be a real AVIF still only when this process
// passes the runtime Compiler witness; otherwise it must be the genuine H08
// JPEG, never a relabelled failure.
func TestArtworkWorker(t *testing.T) {
	attempt := mustAttemptID(t)
	dir := t.TempDir()
	budget := NewBudget(PreparationCost() + 4<<20)
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	batch, err := runner.Encode(ctx, bytes.NewReader(jpegSource(t, 500, 750)), KindPoster, attempt)
	if err != nil {
		t.Fatal(err)
	}
	wantAVIF := TargetAdmitsAVIF() && CompilerWitness()
	if len(batch.Variants) != 2 {
		t.Fatalf("variants = %d, want 2", len(batch.Variants))
	}
	want := [][2]uint32{{200, 300}, {400, 600}}
	for i, variant := range batch.Variants {
		if variant.Width != want[i][0] || variant.Height != want[i][1] {
			t.Fatalf("variant %d = %dx%d, want %dx%d", i, variant.Width, variant.Height, want[i][0], want[i][1])
		}
		if digest := sha256.Sum256(variant.Bytes); digest != variant.SHA256 {
			t.Fatalf("variant %d digest does not match its bytes", i)
		}
		if wantAVIF {
			if variant.Codec != CodecAVIF {
				t.Fatalf("variant %d codec = %d, want the admitted AVIF", i, variant.Codec)
			}
			if string(variant.Bytes[4:8]) != "ftyp" || !bytes.Contains(variant.Bytes[:64], []byte("avif")) {
				t.Fatalf("variant %d is not an AVIF still", i)
			}
			if width, height := avifStillSize(t, variant.Bytes); width != variant.Width || height != variant.Height {
				t.Fatalf("variant %d encodes %dx%d, Reply says %dx%d", i, width, height, variant.Width, variant.Height)
			}
		} else {
			if variant.Codec != CodecJPEG {
				t.Fatalf("variant %d codec = %d, want the genuine H08 JPEG", i, variant.Codec)
			}
			config, err := jpeg.DecodeConfig(bytes.NewReader(variant.Bytes))
			if err != nil || uint32(config.Width) != variant.Width || uint32(config.Height) != variant.Height {
				t.Fatalf("variant %d jpeg: %dx%d %v", i, config.Width, config.Height, err)
			}
		}
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("budget still reserves %d bytes", used)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateComplete {
		t.Fatalf("attempt state = %q, %v", state, err)
	}
	assertEmptyDir(t, filepath.Join(dir, "stage"))
}

// TestArtworkAttemptRecovery requires a parent death after Reply to retain the
// attempt, its reservation and its complete staging; a matching completion
// committed before death is the only thing that lets the next attempt start.
func TestArtworkAttemptRecovery(t *testing.T) {
	verifyDir := t.TempDir()
	attempt := runParentDeathHelper(t, verifyDir, "verify")
	attempts, err := NewAttempts(filepath.Join(verifyDir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("redispatch after parent death = %v, want uncertainty", err)
	}
	if reserved, err := attempts.Reserved(attempt); err != nil || reserved <= 0 {
		t.Fatalf("persisted reservation = %d, %v", reserved, err)
	}
	assertRetainedStaging(t, filepath.Join(verifyDir, "stage"), attempt)

	completeDir := t.TempDir()
	completed := runParentDeathHelper(t, completeDir, "complete")
	completedAttempts, err := NewAttempts(filepath.Join(completeDir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	if state, err := completedAttempts.State(completed); err != nil || state != StateComplete {
		t.Fatalf("committed state = %q, %v", state, err)
	}
	foreign := mustAttemptID(t)
	result, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: foreign,
	})
	if err != nil || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("probe guardian result = %+v, %v", result.Completion, err)
	}
	if state, err := completedAttempts.Observe(result); err == nil || state != StateUnknown {
		t.Fatalf("foreign completion = %q, %v, want refused uncertainty", state, err)
	}
	if state, err := completedAttempts.State(completed); err != nil || state != StateComplete {
		t.Fatalf("foreign completion changed the committed attempt = %q, %v", state, err)
	}
	if err := completedAttempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("redispatch after a foreign completion = %v", err)
	}
}

// TestArtworkAdmission requires the parent to reserve before the first source
// read and the worker to refuse a short, digest-mismatched or trailing frame
// before it can publish a successful Reply.
func TestArtworkAdmission(t *testing.T) {
	attempt := mustAttemptID(t)
	t.Run("reservation is refused before the source is read", func(t *testing.T) {
		var reads int
		reader := &countingReader{data: jpegSource(t, 64, 64), reads: &reads}
		_, err := Prepare(t.Context(), NewBudget(PreparationCost()-1), reader, KindPoster, attempt)
		if !errors.Is(err, ErrAdmission) {
			t.Fatalf("prepare = %v, want admission refusal", err)
		}
		if !strings.Contains(err.Error(), fmt.Sprintf("need=%d", PreparationCost())) {
			t.Fatalf("prepare refusal does not charge the preparation: %v", err)
		}
		if reads != 0 {
			t.Fatalf("the source was read %d times before admission", reads)
		}
	})
	t.Run("short plane is refused", func(t *testing.T) {
		frame := append(workHeader(attempt, 2), make([]byte, planeHeaderSize)...)
		binary.LittleEndian.PutUint32(frame[workHeaderSize:], 1)
		binary.LittleEndian.PutUint32(frame[workHeaderSize+4:], 1)
		binary.LittleEndian.PutUint64(frame[workHeaderSize+8:], 4)
		t.Chdir(t.TempDir())
		err := RunWorker(bytes.NewReader(frame))
		if !errors.Is(err, ErrProtocol) {
			t.Fatalf("short plane = %v, want protocol refusal", err)
		}
	})
	t.Run("digest mismatch is refused", func(t *testing.T) {
		frame := append(workHeader(attempt, 2), make([]byte, planeHeaderSize+4)...)
		binary.LittleEndian.PutUint32(frame[workHeaderSize:], 1)
		binary.LittleEndian.PutUint32(frame[workHeaderSize+4:], 1)
		binary.LittleEndian.PutUint64(frame[workHeaderSize+8:], 4)
		t.Chdir(t.TempDir())
		err := RunWorker(bytes.NewReader(frame))
		if !errors.Is(err, ErrProtocol) {
			t.Fatalf("digest mismatch = %v, want protocol refusal", err)
		}
	})
	t.Run("trailing frame data is refused", func(t *testing.T) {
		frame := twoOnePixelPlanes(t, attempt)
		frame = append(frame, 'x')
		dir := t.TempDir()
		t.Chdir(dir)
		if err := RunWorker(bytes.NewReader(frame)); !errors.Is(err, ErrProtocol) {
			t.Fatalf("trailing data = %v, want protocol refusal", err)
		}
		if _, err := os.Stat("reply.bin"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a refused batch wrote a Reply: %v", err)
		}
	})
	t.Run("a file over the output cap is refused", func(t *testing.T) {
		dir := t.TempDir()
		name := filepath.Join(dir, "oversize.bin")
		if err := os.WriteFile(name, []byte("12345"), 0o600); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		if _, err := readBounded(root, "oversize.bin", 4); !errors.Is(err, ErrProtocol) {
			t.Fatalf("oversize = %v, want protocol refusal", err)
		}
	})
	t.Run("a foreign reply is refused", func(t *testing.T) {
		prepared := &Prepared{AttemptID: attempt, SourceSHA256: [32]byte{1}, Planes: []Plane{{Width: 1, Height: 1}}}
		reply := make([]byte, replyHeaderSize+replySlotSize)
		copy(reply[0:4], replyMagic)
		reply[4] = protocolVersion
		reply[6] = byte(CodecAVIF)
		reply[7] = 1
		copy(reply[8:24], attempt[:])
		binary.LittleEndian.PutUint32(reply[24:28], 1)
		copy(reply[28:60], prepared.SourceSHA256[:])
		binary.LittleEndian.PutUint32(reply[60:64], RecipeVersion)
		reply[replyHeaderSize+1] = 1
		if _, err := parseReply(reply, mustAttemptID(t), prepared); !errors.Is(err, ErrProtocol) {
			t.Fatalf("foreign reply = %v, want protocol refusal", err)
		}
	})
}

// TestArtworkPlaneBounds requires the worker's plane header to refuse an
// oversized side, an oversized area and a byte length that is not the packed
// RGBA size before any plane bytes are accepted.
func TestArtworkPlaneBounds(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width, height uint32
		byteLength    uint64
		want          string
	}{
		{"side", 8193, 1, uint64(int64(8193) * 4), "plane dimensions"},
		{"area", 4001, 4000, uint64(int64(4001) * 4000 * 4), "plane area"},
		{"byte_length", 1, 1, 8, "plane length"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := workHeader(mustAttemptID(t), 2)
			header := make([]byte, planeHeaderSize)
			binary.LittleEndian.PutUint32(header[0:4], tc.width)
			binary.LittleEndian.PutUint32(header[4:8], tc.height)
			binary.LittleEndian.PutUint64(header[8:16], tc.byteLength)
			frame = append(frame, header...)
			t.Chdir(t.TempDir())
			err := RunWorker(bytes.NewReader(frame))
			if !errors.Is(err, ErrProtocol) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("plane %s = %v, want protocol refusal naming %q", tc.name, err, tc.want)
			}
			if _, err := os.Stat("reply.bin"); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("plane %s wrote a Reply", tc.name)
			}
		})
	}
}

// TestArtworkStagingRefusal requires each verified-output invariant to refuse:
// digest, byte length, ordinal, prepared size, extra entry, a missing variant
// and a variant whose leading bytes do not match the claimed codec. One worker
// that publishes an unverifiable set must leave no staging and release the
// whole reservation.
func TestArtworkStagingRefusal(t *testing.T) {
	attempt := mustAttemptID(t)
	prepared := &Prepared{
		AttemptID:    attempt,
		Kind:         KindPoster,
		SourceSHA256: sha256.Sum256([]byte("source")),
		Planes:       []Plane{{Width: 1, Height: 1}, {Width: 1, Height: 1}},
	}
	// JPEG leading bytes: at least the 8 bytes the AVIF length clause needs, and
	// no ftyp box, so the AVIF discriminator itself must refuse it.
	payload := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 0x4A, 0x46, 0x49, 0x46, 0x00, 0x01}

	makeStage := func(t *testing.T, engine Engine, mutate func(dir string)) *os.Root {
		t.Helper()
		dir := t.TempDir()
		var work Work
		work.AttemptID = attempt
		work.OperationOrdinal = 1
		work.SourceSHA256 = prepared.SourceSHA256
		work.RecipeVersion = RecipeVersion
		slots := []replySlot{
			{width: 1, height: 1, byteLength: uint64(len(payload)), sha256: sha256.Sum256(payload)},
			{width: 1, height: 1, byteLength: uint64(len(payload)), sha256: sha256.Sum256(payload)},
		}
		t.Chdir(dir)
		if err := writeReply(work, engine, slots); err != nil {
			t.Fatal(err)
		}
		for i := range slots {
			if err := writeOutput(variantName(i, engine.Codec), payload); err != nil {
				t.Fatal(err)
			}
		}
		if mutate != nil {
			mutate(dir)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = root.Close() })
		return root
	}

	for _, tc := range []struct {
		name   string
		mutate func(string)
	}{
		{"digest", func(dir string) {
			bad := append([]byte{}, payload...)
			bad[4] ^= 0xFF
			_ = os.WriteFile(filepath.Join(dir, variantName(0, CodecJPEG)), bad, 0o600)
		}},
		{"byte_length", func(dir string) {
			_ = os.WriteFile(filepath.Join(dir, variantName(0, CodecJPEG)), append(append([]byte{}, payload...), 0), 0o600)
		}},
		{"ordinal", func(dir string) {
			path := filepath.Join(dir, "reply.bin")
			raw, _ := os.ReadFile(path)
			raw[replyHeaderSize] = 9
			_ = os.WriteFile(path, raw, 0o600)
		}},
		{"prepared_size", func(dir string) {
			path := filepath.Join(dir, "reply.bin")
			raw, _ := os.ReadFile(path)
			binary.LittleEndian.PutUint32(raw[replyHeaderSize+1:], 2)
			_ = os.WriteFile(path, raw, 0o600)
		}},
		{"reply_codec", func(dir string) {
			path := filepath.Join(dir, "reply.bin")
			raw, _ := os.ReadFile(path)
			raw[5] = byte(ReasonNone)
			raw[6] = byte(CodecAVIF)
			_ = os.WriteFile(path, raw, 0o600)
		}},
		{"reply_reason", func(dir string) {
			path := filepath.Join(dir, "reply.bin")
			raw, _ := os.ReadFile(path)
			raw[5] = byte(ReasonNone)
			_ = os.WriteFile(path, raw, 0o600)
		}},
		{"extra_entry", func(dir string) { _ = os.WriteFile(filepath.Join(dir, "extra.bin"), []byte{1}, 0o600) }},
		{"missing_variant", func(dir string) { _ = os.Remove(filepath.Join(dir, variantName(1, CodecJPEG))) }},
		{"codec_signature", func(dir string) {
			bad := bytes.Repeat([]byte{0}, len(payload))
			_ = os.WriteFile(filepath.Join(dir, variantName(0, CodecJPEG)), bad, 0o600)
			path := filepath.Join(dir, "reply.bin")
			raw, _ := os.ReadFile(path)
			copy(raw[replyHeaderSize+17:replyHeaderSize+49], sha256Sum(bad))
			_ = os.WriteFile(path, raw, 0o600)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}
			root := makeStage(t, engine, tc.mutate)
			if _, err := verifyStaging(root, prepared, engine, attempt); !errors.Is(err, ErrProtocol) {
				t.Fatalf("verifyStaging = %v, want protocol refusal", err)
			}
		})
	}

	// A stage labelled AVIF while holding JPEG bytes passes the Reply, length
	// and digest checks; only the codec signature can refuse it.
	t.Run("avif_labelled_jpeg_bytes", func(t *testing.T) {
		engine := Engine{Codec: CodecAVIF}
		root := makeStage(t, engine, nil)
		if _, err := verifyStaging(root, prepared, engine, attempt); !errors.Is(err, ErrProtocol) {
			t.Fatalf("verifyStaging = %v, want protocol refusal", err)
		}
	})

	t.Run("worker failure leaves no staging and releases the reservation", func(t *testing.T) {
		dir := t.TempDir()
		budget := NewBudget(PreparationCost() + 4<<20)
		attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
		if err != nil {
			t.Fatal(err)
		}
		runner := &Runner{
			WorkerPath:        os.Args[0],
			StageRoot:         filepath.Join(dir, "stage"),
			Attempts:          attempts,
			Budget:            budget,
			WorkerReservation: 1 << 20,
			Timeout:           3 * time.Minute,
			workerArgs:        []string{"-test.run=^TestArtworkBadWorkerProcess$"},
		}
		if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); err == nil {
			t.Fatal("a worker with an unverifiable output set succeeded")
		}
		if used := budget.Used(); used != 0 {
			t.Fatalf("budget still reserves %d bytes", used)
		}
		assertEmptyDir(t, filepath.Join(dir, "stage"))
		if state, err := attempts.State(attempt); err != nil || state != StateReleased {
			t.Fatalf("attempt state = %q, %v", state, err)
		}
	})
}

// TestArtworkH08JPEG requires the genuine H08 target route to produce JPEG at
// the requested widths. It runs where the admitted engine is JPEG (linux/arm/v7
// under the target smoke) and is skipped where a Compiler is admitted.
func TestArtworkH08JPEG(t *testing.T) {
	if engine := AdmitEngine(runtime.GOOS, runtime.GOARCH); engine.Codec != CodecJPEG {
		t.Skip("compiler target; H08 runs on the arm/v7 smoke")
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost())
	prepared, err := Prepare(t.Context(), budget, bytes.NewReader(jpegSource(t, 500, 750)), KindPoster, attempt)
	if err != nil {
		t.Fatal(err)
	}
	defer prepared.Close()
	var frame bytes.Buffer
	if err := prepared.writeWork(&frame, Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}); err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := RunWorker(bytes.NewReader(frame.Bytes())); err != nil {
		t.Fatal(err)
	}
	for i, want := range [][2]uint32{{200, 300}, {400, 600}} {
		raw, err := os.ReadFile(variantName(i, CodecJPEG))
		if err != nil {
			t.Fatal(err)
		}
		config, err := jpeg.DecodeConfig(bytes.NewReader(raw))
		if err != nil || uint32(config.Width) != want[0] || uint32(config.Height) != want[1] {
			t.Fatalf("variant %d = %dx%d %v, want %dx%d jpeg", i, config.Width, config.Height, err, want[0], want[1])
		}
	}
}

// TestArtworkLaunchIntentBeforeStart requires the durable launch intent to be
// present at the instant the child start is invoked: a record read through a
// fresh handle must already be launched with a token. Moving MarkLaunched after
// Start fails here.
func TestArtworkLaunchIntentBeforeStart(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            NewBudget(PreparationCost() + 4<<20),
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	previous := startChild
	observed := false
	startChild = func(ctx context.Context, spec child.Spec, in io.Reader) (*child.Proc, error) {
		reopened, err := NewAttempts(filepath.Join(dir, "attempts"))
		if err != nil {
			t.Fatalf("reopen attempts at start: %v", err)
		}
		record, err := reopened.readRecord(attempt)
		if err != nil {
			t.Fatalf("read attempt at start: %v", err)
		}
		if !record.Launched || record.Launch == (child.AttemptID{}) {
			t.Fatalf("child started before the launch intent was durable: %+v", record)
		}
		observed = true
		return previous(ctx, spec, in)
	}
	t.Cleanup(func() { startChild = previous })
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); err != nil {
		t.Fatal(err)
	}
	if !observed {
		t.Fatal("the launch seam was never invoked")
	}
}

// TestArtworkStartErrorReleasesPreEffect requires a child start that fails
// before any effect to resolve the launched record to released, return the
// reservation and clear the lock. The record is already launched, so a
// guarded Release would refuse and wedge admission.
func TestArtworkStartErrorReleasesPreEffect(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	wantErr := errors.New("child start refused")
	previous := startChild
	startChild = func(context.Context, child.Spec, io.Reader) (*child.Proc, error) {
		return nil, wantErr
	}
	t.Cleanup(func() { startChild = previous })
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, wantErr) {
		t.Fatalf("Encode with a refused start = %v, want the start error", err)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateReleased {
		t.Fatalf("start-error state = %q, %v, want released", state, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("start-error release refused the next admission: %v", err)
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("start-error budget = %d, want 0", used)
	}
}

// TestArtworkStartUnknownRetains requires a start that reports completion
// unknown to keep the launched record, its reservation and its staging: the
// guardian was not reaped, so a process may still be alive and releasing is
// forbidden. Only a start that plainly failed can release before any effect.
func TestArtworkStartUnknownRetains(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	previous := startChild
	startChild = func(context.Context, child.Spec, io.Reader) (*child.Proc, error) {
		return nil, fmt.Errorf("guardian not joined: %w", child.ErrCompletionUnknown)
	}
	t.Cleanup(func() { startChild = previous })
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Encode with an unjoined start = %v, want uncertainty", err)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateRunning {
		t.Fatalf("unjoined-start state = %q, %v, want running", state, err)
	}
	if reserved, err := attempts.Reserved(attempt); err != nil || reserved <= 0 {
		t.Fatalf("unjoined start recorded reservation = %d, %v, want retained", reserved, err)
	}
	if used := budget.Used(); used == 0 {
		t.Fatal("unjoined start dropped the reservation budget")
	}
	entries, err := os.ReadDir(stageRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unjoined start did not retain staging = %v, %v", entries, err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Begin after an unjoined start = %v, want uncertainty", err)
	}
}

// TestArtworkReleaseFailureRetainsStaging requires an unresolved quiescent
// release to keep the worker reservation and staging: destroying the evidence
// would leave the next admission blocked with nothing to reconcile.
func TestArtworkReleaseFailureRetainsStaging(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkBadWorkerProcess$"},
	}
	previousRead, previousReply := readActiveLock, afterReply
	afterReply = func(child.AttemptID) {
		readActiveLock = func(string) ([]byte, error) { return nil, errors.New("lock read refused") }
	}
	t.Cleanup(func() {
		readActiveLock = previousRead
		afterReply = previousReply
	})
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Encode with a refused release = %v, want uncertainty", err)
	}
	if used := budget.Used(); used == 0 {
		t.Fatal("refused release dropped the worker reservation")
	}
	entries, err := os.ReadDir(filepath.Join(dir, "stage"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("refused release did not retain staging = %v, %v", entries, err)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateRunning {
		t.Fatalf("refused release changed state = %q, %v", state, err)
	}
}

// TestArtworkReleaseNonzeroExitRetainsStaging requires a quiescent worker that
// exits non-zero to keep its reservation and staging when the release is
// refused. This is the exit branch, distinct from a failed verification.
func TestArtworkReleaseNonzeroExitRetainsStaging(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	exitResult := matchingGuardianResult(t, attempt)
	exitResult.Exit = 3
	previousWait, previousRead, previousLaunch := waitProc, readActiveLock, afterLaunch
	waitProc = func(proc *child.Proc) (child.Result, error) {
		if _, err := proc.Wait(); err != nil {
			return child.Result{}, err
		}
		return exitResult, nil
	}
	afterLaunch = func(child.AttemptID) {
		readActiveLock = func(string) ([]byte, error) { return nil, errors.New("lock read refused") }
	}
	t.Cleanup(func() {
		waitProc, readActiveLock, afterLaunch = previousWait, previousRead, previousLaunch
	})
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Encode with a refused release = %v, want uncertainty", err)
	}
	if used := budget.Used(); used == 0 {
		t.Fatal("refused release dropped the worker reservation")
	}
	entries, err := os.ReadDir(stageRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("refused release did not retain staging = %v, %v", entries, err)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateRunning {
		t.Fatalf("refused release changed state = %q, %v", state, err)
	}
	readActiveLock = previousRead
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Begin after a refused release = %v, want uncertainty", err)
	}
}

// TestArtworkReleaseIgnoresPostCommitCleanupFailure requires a directory-sync
// failure after the released record's rename to count as committed: the record
// already moved, so the reservation is refunded and staging removed instead of
// being retained as unresolved.
func TestArtworkReleaseIgnoresPostCommitCleanupFailure(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attemptsDir := filepath.Join(dir, "attempts")
	attempts, err := NewAttempts(attemptsDir)
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	exitResult := matchingGuardianResult(t, attempt)
	exitResult.Exit = 3
	previousWait, previousLaunch, previousSync := waitProc, afterLaunch, syncRecordDir
	waitProc = func(proc *child.Proc) (child.Result, error) {
		if _, err := proc.Wait(); err != nil {
			return child.Result{}, err
		}
		return exitResult, nil
	}
	// Only the sync after the released record's rename fails; the rename itself
	// is already durable enough to be read back.
	syncFailed := false
	afterLaunch = func(child.AttemptID) {
		syncRecordDir = func(string) error {
			syncFailed = true
			return errors.New("record sync refused")
		}
	}
	t.Cleanup(func() {
		waitProc, afterLaunch, syncRecordDir = previousWait, previousLaunch, previousSync
	})
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); err == nil || errors.Is(err, ErrUncertain) {
		t.Fatalf("Encode with a post-commit sync failure = %v, want the worker error", err)
	}
	syncRecordDir = previousSync
	if !syncFailed {
		t.Fatal("the post-rename sync seam was never reached")
	}
	if state, err := attempts.State(attempt); err != nil || state != StateReleased {
		t.Fatalf("post-commit sync failure state = %q, %v, want released", state, err)
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("committed release kept %d reserved bytes", used)
	}
	assertEmptyDir(t, stageRoot)
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("committed release refused the next admission: %v", err)
	}
}

// TestArtworkStagingRefusalIgnoresPostCommitCleanupFailure requires a
// directory-sync failure after the released record's rename on the
// verification-failure branch to count as committed: the record already moved,
// so the reservation is refunded and staging removed instead of retained.
func TestArtworkStagingRefusalIgnoresPostCommitCleanupFailure(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	attempt := mustAttemptID(t)
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkBadWorkerProcess$"},
	}
	previousReply, previousSync := afterReply, syncRecordDir
	syncFailed := false
	afterReply = func(child.AttemptID) {
		syncRecordDir = func(string) error {
			syncFailed = true
			return errors.New("record sync refused")
		}
	}
	t.Cleanup(func() { afterReply, syncRecordDir = previousReply, previousSync })
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, ErrProtocol) {
		t.Fatalf("Encode with a post-commit sync failure = %v, want the verification refusal", err)
	}
	syncRecordDir = previousSync
	if !syncFailed {
		t.Fatal("the post-rename sync seam was never reached")
	}
	if state, err := attempts.State(attempt); err != nil || state != StateReleased {
		t.Fatalf("post-commit sync failure state = %q, %v, want released", state, err)
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("committed release kept %d reserved bytes", used)
	}
	assertEmptyDir(t, stageRoot)
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("committed release refused the next admission: %v", err)
	}
}

// TestArtworkWitnessRouteAtEncode requires a failed witness to reach the
// encoding route itself: the frame the worker receives must carry the JPEG the
// parent admitted, so a mutant that ignores the witness produces AVIF here.
func TestArtworkWitnessRouteAtEncode(t *testing.T) {
	previous := compilerWitness
	compilerWitness = func() bool { return false }
	t.Cleanup(func() { compilerWitness = previous })
	if got := admittedEngine(); got.Codec != CodecJPEG || got.Reason != ReasonCompilerUnavailable {
		t.Fatalf("failed witness admitted %+v", got)
	}
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            NewBudget(PreparationCost() + 4<<20),
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	batch, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, mustAttemptID(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(batch.Variants) != 2 {
		t.Fatalf("variants = %d", len(batch.Variants))
	}
	for i, variant := range batch.Variants {
		if variant.Codec != CodecJPEG {
			t.Fatalf("variant %d codec = %d, want the admitted JPEG", i, variant.Codec)
		}
		if _, err := jpeg.DecodeConfig(bytes.NewReader(variant.Bytes)); err != nil {
			t.Fatalf("variant %d is not JPEG: %v", i, err)
		}
	}
}

// mmapDeniedMarker is printed by the denied-mmap child once it observed the
// failed witness, so the parent never mistakes a skip for a pass.
const mmapDeniedMarker = "ARTWORK-MMAP-DENIED"

// TestArtworkCompilerWitnessDeniedMmap requires the production witness to build
// both runtimes and to read a panicking compiler-runtime constructor as a failed
// witness that routes to H08 JPEG. The witness is a sync.Once, so the case runs
// in its own process with the forced constructor denied. The parent proves the
// host capable before starting the child, then requires the child's marker and
// PASS; a child skip on a capable host is a failure.
func TestArtworkCompilerWitnessDeniedMmap(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_MMAP_DENY") != "1" {
		if AdmitEngine(runtime.GOOS, runtime.GOARCH).Codec != CodecAVIF {
			t.Skip("the probe needs a compiler-policy target")
		}
		if !TargetAdmitsAVIF() {
			t.Skip("the probe needs the compiler's CPU features")
		}
		cmd := exec.Command(os.Args[0], "-test.v", "-test.run=^TestArtworkCompilerWitnessDeniedMmap$")
		cmd.Env = append(os.Environ(), "BOXSET_ARTWORK_MMAP_DENY=1")
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("denied-mmap helper: %v\n%s", err, output)
		}
		if bytes.Contains(output, []byte("--- SKIP")) {
			t.Fatalf("denied-mmap helper skipped on a capable host:\n%s", output)
		}
		if !bytes.Contains(output, []byte(mmapDeniedMarker)) {
			t.Fatalf("denied-mmap helper did not print %s:\n%s", mmapDeniedMarker, output)
		}
		if !bytes.Contains(output, []byte("--- PASS: TestArtworkCompilerWitnessDeniedMmap")) {
			t.Fatalf("denied-mmap helper did not report PASS:\n%s", output)
		}
		return
	}
	previousAuto, previousRuntime := newAutoRuntime, newRuntimeWithConfig
	autoRuntimes, compilerRuntimes := 0, 0
	newAutoRuntime = func(ctx context.Context) wazero.Runtime {
		autoRuntimes++
		return previousAuto(ctx)
	}
	newRuntimeWithConfig = func(context.Context, wazero.RuntimeConfig) wazero.Runtime {
		compilerRuntimes++
		panic("executable mmap denied")
	}
	defer func() { newAutoRuntime, newRuntimeWithConfig = previousAuto, previousRuntime }()
	if CompilerWitness() {
		t.Fatal("a panicking compiler-runtime constructor passed the witness")
	}
	if autoRuntimes != 1 || compilerRuntimes != 1 {
		t.Fatalf("production runtimes = auto %d, compiler %d, want one of each", autoRuntimes, compilerRuntimes)
	}
	if engine := admittedEngine(); engine.Codec != CodecJPEG || engine.Reason != ReasonCompilerUnavailable {
		t.Fatalf("denied mmap admitted %+v", engine)
	}
	fmt.Println(mmapDeniedMarker)
}

// TestArtworkCompilerRuntimeForcedConfig requires the production forced-compiler
// factory to hand wazero the forced Compiler config through the runtime seam. A
// one-line swap to the interpreter or automatic config, or a direct wazero call
// that bypasses the seam, fails here while every behavioural test stays green:
// the interpreter also constructs and runs the same way.
func TestArtworkCompilerRuntimeForcedConfig(t *testing.T) {
	previous := newRuntimeWithConfig
	var captured wazero.RuntimeConfig
	var want wazero.Runtime
	newRuntimeWithConfig = func(_ context.Context, config wazero.RuntimeConfig) wazero.Runtime {
		captured = config
		want = wazero.NewRuntimeWithConfig(context.Background(), wazero.NewRuntimeConfigInterpreter())
		return want
	}
	defer func() { newRuntimeWithConfig = previous }()
	rt := newForcedCompilerRuntime(context.Background())
	defer func() {
		if want != nil && want != rt {
			_ = want.Close(context.Background())
		}
		if rt != nil {
			_ = rt.Close(context.Background())
		}
	}()
	if captured == nil {
		t.Fatal("the forced factory bypassed the config seam")
	}
	if !reflect.DeepEqual(captured, wazero.NewRuntimeConfigCompiler()) {
		t.Fatalf("the forced factory config = %#v, want the Compiler config", captured)
	}
	// The factory must return the runtime the seam built, not an automatic
	// runtime that would select the interpreter on a denied-mmap host.
	if rt != want {
		t.Fatalf("the forced factory returned %p, want the seam's runtime %p", rt, want)
	}
}

// TestArtworkCommittedBatchRetained requires a post-commit cleanup failure to
// leave the verified batch returned, the attempt complete and the reservation
// released; cleanup never retracts a durable completion.
func TestArtworkCommittedBatchRetained(t *testing.T) {
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	previous := removeCommittedStaging
	removeCommittedStaging = func(string) error { return errors.New("cleanup refused") }
	defer func() { removeCommittedStaging = previous }()
	attempt := mustAttemptID(t)
	batch, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt)
	if err != nil {
		t.Fatalf("post-commit cleanup failure retracted the batch: %v", err)
	}
	if len(batch.Variants) != 2 {
		t.Fatalf("variants = %d, want the committed pair", len(batch.Variants))
	}
	if state, err := attempts.State(attempt); err != nil || state != StateComplete {
		t.Fatalf("attempt state = %q, %v", state, err)
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("budget still reserves %d bytes", used)
	}
	assertRetainedStaging(t, runner.StageRoot, attempt)
}

// TestArtworkCompleteIgnoresPostCommitRecordSyncFailure requires a
// directory-sync failure after the complete record's rename to count as
// committed: the verified batch is delivered, the reservation refunded and the
// staging removed instead of being retained as unresolved.
func TestArtworkCompleteIgnoresPostCommitRecordSyncFailure(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	previousComplete, previousSync := beforeComplete, syncRecordDir
	syncFailed := false
	beforeComplete = func(Batch, child.Completion) {
		syncRecordDir = func(string) error {
			syncFailed = true
			return errors.New("record sync refused")
		}
	}
	t.Cleanup(func() { beforeComplete, syncRecordDir = previousComplete, previousSync })
	attempt := mustAttemptID(t)
	batch, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt)
	if err != nil {
		t.Fatalf("post-commit sync failure retracted the batch: %v", err)
	}
	syncRecordDir = previousSync
	if !syncFailed {
		t.Fatal("the post-rename sync seam was never reached")
	}
	if len(batch.Variants) != 2 {
		t.Fatalf("variants = %d, want the committed pair", len(batch.Variants))
	}
	if state, err := attempts.State(attempt); err != nil || state != StateComplete {
		t.Fatalf("attempt state = %q, %v", state, err)
	}
	if used := budget.Used(); used != 0 {
		t.Fatalf("budget still reserves %d bytes", used)
	}
	assertEmptyDir(t, stageRoot)
	if err := attempts.Begin(mustAttemptID(t)); err != nil {
		t.Fatalf("committed completion refused the next admission: %v", err)
	}
}

// TestArtworkCompleteFailureRetainsStaging requires a Complete refusal that did
// not write its record to keep the verified staging, the worker reservation and
// the running record: only an observed committed completion delivers the batch.
func TestArtworkCompleteFailureRetainsStaging(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	previousRead, previousComplete := readActiveLock, beforeComplete
	beforeComplete = func(Batch, child.Completion) {
		readActiveLock = func(string) ([]byte, error) { return nil, errors.New("lock read refused") }
	}
	t.Cleanup(func() { readActiveLock, beforeComplete = previousRead, previousComplete })
	attempt := mustAttemptID(t)
	batch, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt)
	if err == nil {
		t.Fatal("Encode with an uncommitted completion succeeded")
	}
	readActiveLock = previousRead
	if len(batch.Variants) != 0 {
		t.Fatalf("variants = %d, want none for an uncommitted completion", len(batch.Variants))
	}
	if state, err := attempts.State(attempt); err != nil || state != StateRunning {
		t.Fatalf("attempt state = %q, %v, want running", state, err)
	}
	if used := budget.Used(); used == 0 {
		t.Fatal("uncommitted completion dropped the worker reservation")
	}
	assertRetainedStaging(t, stageRoot, attempt)
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Begin after an uncommitted completion = %v, want uncertainty", err)
	}
}

// TestArtworkRunnerUnknownRetention requires a non-quiescent completion to keep
// the worker reservation and the complete staging, record the attempt unknown,
// and refuse the next Begin. A mutant that releases the budget or removes the
// stage before that return fails here.
func TestArtworkRunnerUnknownRetention(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	attempt := mustAttemptID(t)
	unknown, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: attempt,
	})
	if err != nil || unknown.Completion.AttemptID != attempt {
		t.Fatalf("guardian result = %+v, %v", unknown.Completion, err)
	}
	// A real guardian result carries the knowledge flags; only the tree verdict
	// is replaced with the non-quiescent observation this branch owns.
	unknown.Completion.State = child.CompletionUnknown
	if !guardianKnown(unknown) {
		t.Fatal("the non-quiescent result is not a guardian observation")
	}
	previous := waitProc
	reservedDuring := int64(0)
	waitProc = func(proc *child.Proc) (child.Result, error) {
		if _, err := proc.Wait(); err != nil {
			return child.Result{}, err
		}
		reservedDuring, err = attempts.Reserved(attempt)
		if err != nil {
			return child.Result{}, err
		}
		return unknown, nil
	}
	t.Cleanup(func() { waitProc = previous })
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Encode = %v, want ErrUncertain", err)
	}
	if used := budget.Used(); used != runner.WorkerReservation {
		t.Fatalf("budget = %d, want the retained worker reservation %d", used, runner.WorkerReservation)
	}
	if reservedDuring <= runner.WorkerReservation {
		t.Fatalf("recorded reservation = %d, want the prepared and worker cost", reservedDuring)
	}
	if reserved, err := attempts.Reserved(attempt); err != nil || reserved != reservedDuring {
		t.Fatalf("persisted reservation = %d, %v, want %d intact", reserved, err, reservedDuring)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateUnknown {
		t.Fatalf("attempt state = %q, %v, want unknown", state, err)
	}
	assertRetainedStaging(t, stageRoot, attempt)
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Begin after unknown = %v, want uncertainty", err)
	}
}

// TestArtworkRunnerForeignCompletionRetention requires a guardian result naming
// another attempt to leave the live record running with its reservation and
// staging retained, and the next Begin refused. The runner's own identity guard
// refuses the foreign completion before verification can misclassify it.
func TestArtworkRunnerForeignCompletionRetention(t *testing.T) {
	dir := t.TempDir()
	stageRoot := filepath.Join(dir, "stage")
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	budget := NewBudget(PreparationCost() + 4<<20)
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         stageRoot,
		Attempts:          attempts,
		Budget:            budget,
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkBadWorkerProcess$"},
	}
	attempt, foreign := mustAttemptID(t), mustAttemptID(t)
	foreignResult, err := child.Run(t.Context(), child.Spec{
		Path:      os.Args[0],
		Args:      []string{"-test.run=^TestArtworkNoopProcess$"},
		Dir:       t.TempDir(),
		Timeout:   20 * time.Second,
		AttemptID: foreign,
	})
	if err != nil || foreignResult.Completion.AttemptID != foreign || foreignResult.Completion.State != child.TreeQuiescent {
		t.Fatalf("foreign guardian result = %+v, %v", foreignResult.Completion, err)
	}
	previous := waitProc
	waitProc = func(proc *child.Proc) (child.Result, error) {
		if _, err := proc.Wait(); err != nil {
			return child.Result{}, err
		}
		return foreignResult, nil
	}
	t.Cleanup(func() { waitProc = previous })
	if _, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, attempt); !errors.Is(err, ErrUncertain) || !strings.Contains(err.Error(), "completion=") || strings.Contains(err.Error(), "release:") {
		t.Fatalf("Encode = %v, want the runner's foreign completion refusal", err)
	}
	if used := budget.Used(); used != runner.WorkerReservation {
		t.Fatalf("budget = %d, want the retained worker reservation %d", used, runner.WorkerReservation)
	}
	if reserved, err := attempts.Reserved(attempt); err != nil || reserved <= runner.WorkerReservation {
		t.Fatalf("persisted reservation = %d, %v, want the prepared and worker cost retained", reserved, err)
	}
	if state, err := attempts.State(attempt); err != nil || state != StateRunning {
		t.Fatalf("attempt state = %q, %v, want running", state, err)
	}
	entries, err := os.ReadDir(stageRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("retained staging = %v, %v", entries, err)
	}
	if _, err := os.Stat(filepath.Join(stageRoot, entries[0].Name(), "reply.bin")); err != nil {
		t.Fatalf("retained staging lost the Reply: %v", err)
	}
	if err := attempts.Begin(mustAttemptID(t)); !errors.Is(err, ErrUncertain) {
		t.Fatalf("Begin after foreign completion = %v, want uncertainty", err)
	}
}

// witnessOffKnob is the GODEBUG setting that disables the CPU feature the
// compiler witness needs on this architecture.
func witnessOffKnob() string {
	if runtime.GOARCH == "arm64" {
		return "cpu.atomics=off"
	}
	return "cpu.sse41=off"
}

// TestArtworkWitnessDivergence reproduces the manager/worker environment split:
// the parent runs with the CPU feature the compiler needs disabled (SSE4.1 on
// amd64, LSE atomics on arm64) while the guardian starts the worker with only
// the child marker. The worker must obey the codec carried by Work instead of
// recomputing it from its own environment.
func TestArtworkWitnessDivergence(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_DIVERGENCE") != "1" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestArtworkWitnessDivergence$")
		cmd.Env = append(os.Environ(), "BOXSET_ARTWORK_DIVERGENCE=1", "GODEBUG="+witnessOffKnob())
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("divergence helper: %v\n%s", err, output)
		}
		return
	}
	if AdmitEngine(runtime.GOOS, runtime.GOARCH).Codec != CodecAVIF {
		t.Skip("the divergence needs an AVIF policy target")
	}
	if CompilerWitness() {
		t.Fatalf("GODEBUG=%s did not remove the compiler witness", witnessOffKnob())
	}
	dir := t.TempDir()
	attempts, err := NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            NewBudget(PreparationCost() + 4<<20),
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	batch, err := runner.Encode(t.Context(), bytes.NewReader(jpegSource(t, 64, 64)), KindPoster, mustAttemptID(t))
	if err != nil {
		t.Fatal(err)
	}
	for i, variant := range batch.Variants {
		if variant.Codec != CodecJPEG {
			t.Fatalf("variant %d codec = %d, want the parent-admitted JPEG", i, variant.Codec)
		}
	}
}

// TestArtworkWorkerProcess is the managed worker a media test re-execs.
func TestArtworkWorkerProcess(t *testing.T) {
	if os.Getenv(child.Name) != "1" {
		t.Skip("not the managed worker")
	}
	if err := RunWorker(os.Stdin); err != nil {
		os.Exit(3)
	}
	os.Exit(0)
}

// TestArtworkBadWorkerProcess drains its Work and publishes an unverifiable
// output set, so the parent's verification and cleanup run.
func TestArtworkBadWorkerProcess(t *testing.T) {
	if os.Getenv(child.Name) != "1" {
		t.Skip("not the managed worker")
	}
	_, _ = io.Copy(io.Discard, os.Stdin)
	_ = os.WriteFile("reply.bin", []byte("BSWR"), 0o600)
	_ = os.WriteFile(variantName(0, CodecJPEG), []byte("bad"), 0o600)
	os.Exit(0)
}

// TestArtworkNoopProcess is a harmless managed child the recovery test uses to
// obtain a real guardian result.
func TestArtworkNoopProcess(t *testing.T) {
	if os.Getenv(child.Name) != "1" {
		t.Skip("not the managed child")
	}
	os.Exit(0)
}

// TestArtworkParentDeathProcess runs one encode and dies in the requested
// window, leaving the durable attempt evidence behind.
func TestArtworkParentDeathProcess(t *testing.T) {
	if os.Getenv("BOXSET_ARTWORK_PARENT_DEATH") != "1" {
		t.Skip("not the parent-death helper")
	}
	values := helperValues()
	if len(values) != 5 {
		os.Exit(3)
	}
	attemptID, err := parseAttemptID(values[3])
	if err != nil {
		os.Exit(3)
	}
	source, err := os.Open(values[2])
	if err != nil {
		os.Exit(3)
	}
	defer func() { _ = source.Close() }()
	attempts, err := NewAttempts(values[0])
	if err != nil {
		os.Exit(3)
	}
	runner := &Runner{
		WorkerPath:        os.Args[0],
		StageRoot:         values[1],
		Attempts:          attempts,
		Budget:            NewBudget(PreparationCost() + 4<<20),
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
		workerArgs:        []string{"-test.run=^TestArtworkWorkerProcess$"},
	}
	if err := os.MkdirAll(values[1], 0o700); err != nil {
		os.Exit(3)
	}
	switch values[4] {
	case "verify":
		beforeComplete = func(Batch, child.Completion) { os.Exit(9) }
	case "complete":
		afterComplete = func(child.AttemptID) { os.Exit(9) }
	default:
		os.Exit(3)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	if _, err := runner.Encode(ctx, source, KindPoster, attemptID); err != nil {
		os.Exit(3)
	}
	os.Exit(4)
}

// runParentDeathHelper runs one helper process and returns its attempt id.
func runParentDeathHelper(t *testing.T, dir, mode string) child.AttemptID {
	t.Helper()
	attempt := mustAttemptID(t)
	source := filepath.Join(dir, "source.jpg")
	if err := os.WriteFile(source, jpegSource(t, 500, 750), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestArtworkParentDeathProcess$", "--",
		filepath.Join(dir, "attempts"), filepath.Join(dir, "stage"), source, hex.EncodeToString(attempt[:]), mode)
	cmd.Env = append(os.Environ(), "BOXSET_ARTWORK_PARENT_DEATH=1")
	output, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 9 {
		t.Fatalf("parent-death helper %s: %v\n%s", mode, err, output)
	}
	return attempt
}

// assertRetainedStaging requires the retained stage to hold the Reply and every
// variant with the digest the Reply claims.
func assertRetainedStaging(t *testing.T, stageRoot string, attempt child.AttemptID) {
	t.Helper()
	entries, err := os.ReadDir(stageRoot)
	if err != nil || len(entries) != 1 {
		t.Fatalf("retained staging = %v, %v", entries, err)
	}
	prefix := "artwork-" + hex.EncodeToString(attempt[:4]) + "-"
	if !strings.HasPrefix(entries[0].Name(), prefix) {
		t.Fatalf("retained stage %q does not derive from attempt %x", entries[0].Name(), attempt[:4])
	}
	dir := filepath.Join(stageRoot, entries[0].Name())
	raw, err := os.ReadFile(filepath.Join(dir, "reply.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < replyHeaderSize {
		t.Fatalf("retained Reply = %d bytes, want at least %d", len(raw), replyHeaderSize)
	}
	prepared := &Prepared{AttemptID: attempt}
	copy(prepared.SourceSHA256[:], raw[28:60])
	prepared.Planes = make([]Plane, int(raw[7]))
	parsed, err := parseReply(raw, attempt, prepared)
	if err != nil {
		t.Fatalf("retained Reply = %v", err)
	}
	for i, slot := range parsed.slots {
		name := filepath.Join(dir, variantName(i, parsed.codec))
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("retained %s: %v", name, err)
		}
		if uint64(len(data)) != slot.byteLength || sha256.Sum256(data) != slot.sha256 {
			t.Fatalf("retained %s does not match the Reply", name)
		}
	}
}

// helperValues returns the arguments after "--".
func helperValues() []string {
	for i, value := range os.Args {
		if value == "--" {
			return os.Args[i+1:]
		}
	}
	return nil
}

type countingReader struct {
	data   []byte
	offset int
	reads  *int
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.offset >= len(r.data) {
		return 0, io.EOF
	}
	n := copy(p, r.data[r.offset:])
	r.offset += n
	*r.reads = *r.reads + 1
	return n, nil
}

// jpegSource returns a gradient JPEG source of width x height.
func jpegSource(t *testing.T, width, height int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x % 251), G: uint8(y % 251), B: uint8((x + y) % 251), A: 255})
		}
	}
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

// workHeader returns a valid Work header for two planes.
func workHeader(attempt child.AttemptID, planes uint8) []byte {
	header := make([]byte, workHeaderSize)
	copy(header[0:4], workMagic)
	header[4] = protocolVersion
	header[5] = byte(KindPoster)
	header[6] = byte(policyD26<<workPolicyShift) | byte(CodecJPEG)
	header[7] = planes
	copy(header[8:24], attempt[:])
	binary.LittleEndian.PutUint32(header[24:28], 1)
	header[28] = 1
	binary.LittleEndian.PutUint32(header[60:64], RecipeVersion)
	return header
}

// twoOnePixelPlanes returns a complete frame of two digest-correct 1x1 planes.
func twoOnePixelPlanes(t *testing.T, attempt child.AttemptID) []byte {
	t.Helper()
	frame := workHeader(attempt, 2)
	pixels := []byte{1, 2, 3, 255}
	digest := sha256.Sum256(pixels)
	for range 2 {
		header := make([]byte, planeHeaderSize)
		binary.LittleEndian.PutUint32(header[0:4], 1)
		binary.LittleEndian.PutUint32(header[4:8], 1)
		binary.LittleEndian.PutUint64(header[8:16], 4)
		copy(header[16:48], digest[:])
		frame = append(frame, header...)
		frame = append(frame, pixels...)
	}
	return frame
}

// sha256Sum returns the digest as a fixed array for Reply patching.
func sha256Sum(data []byte) []byte {
	sum := sha256.Sum256(data)
	return sum[:]
}

func mustAttemptID(t *testing.T) child.AttemptID {
	t.Helper()
	id, err := NewAttemptID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("%s holds %v", dir, entries)
	}
}

// avifStillSize reads the first ispe extent from an AVIF still without using
// the AVIF decoder.
func avifStillSize(t *testing.T, raw []byte) (uint32, uint32) {
	t.Helper()
	index := bytes.Index(raw, []byte("ispe"))
	if index < 0 || index+16 > len(raw) {
		t.Fatalf("no ispe box in %d AVIF bytes", len(raw))
	}
	return binary.BigEndian.Uint32(raw[index+8 : index+12]), binary.BigEndian.Uint32(raw[index+12 : index+16])
}

// TestMain runs the package in a prepared owner process, matching the existing
// managed-child tests. A guardian re-exec and a managed worker are not owners.
// The arm/v7 H08 case launches no managed child, so it runs without the re-exec
// that would fail under a user-mode interpreter.
func TestMain(m *testing.M) {
	if handled, code := child.Enter(os.Args[1:]); handled {
		os.Exit(code)
	}
	if os.Getenv(child.Name) == "1" {
		os.Exit(m.Run())
	}
	if !needsPreparedOwner(os.Args[1:]) {
		os.Exit(m.Run())
	}
	if os.Getenv("BOXSET_MEDIA_PREPARED") == "1" {
		if err := child.PrepareManagedOwner(); err != nil {
			os.Exit(3)
		}
		os.Exit(m.Run())
	}
	self, err := os.Executable()
	if err != nil {
		os.Exit(3)
	}
	cmd := exec.Command(self, os.Args[1:]...)
	cmd.Env = append(os.Environ(), "BOXSET_MEDIA_PREPARED=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			os.Exit(exit.ExitCode())
		}
		os.Exit(3)
	}
	os.Exit(0)
}

// needsPreparedOwner reports whether the selected tests start a managed child.
// The H08 JPEG case prepares and runs the worker directly, so it needs none.
// Both `-test.run=PATTERN` and the two-token `-test.run PATTERN` form the
// target smoke uses are recognized.
func needsPreparedOwner(args []string) bool {
	for i := 0; i < len(args); i++ {
		var pattern string
		switch {
		case strings.HasPrefix(args[i], "-test.run="):
			pattern = strings.TrimPrefix(args[i], "-test.run=")
		case args[i] == "-test.run" && i+1 < len(args):
			i++
			pattern = args[i]
		default:
			continue
		}
		if pattern == "^TestArtworkH08JPEG$" || pattern == "TestArtworkH08JPEG" {
			return false
		}
		return true
	}
	return true
}

// TestNeedsPreparedOwner requires both argument spellings of the H08 selector
// to skip the managed-owner re-exec.
func TestNeedsPreparedOwner(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"-test.run=^TestArtworkH08JPEG$"}, false},
		{[]string{"-test.run", "^TestArtworkH08JPEG$"}, false},
		{[]string{"-test.run", "^TestArtworkWorker$"}, true},
		{[]string{"-test.v", "-test.run=^TestArtworkWorker$"}, true},
		{nil, true},
	} {
		if got := needsPreparedOwner(tc.args); got != tc.want {
			t.Fatalf("needsPreparedOwner(%q) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
