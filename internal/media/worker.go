// Package media prepares bounded artwork planes and encodes them in the
// server's own binary, under the child containment the rest of the process uses.
// The parent keeps source decode and resize; the worker only receives tightly
// packed RGBA planes and returns fixed-ordinal outputs plus a bounded Reply.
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
	"image/draw"
	"image/jpeg"
	"io"
	"io/fs"
	"os"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gen2brain/avif"
	"github.com/tetratelabs/wazero"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/sys/cpu"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
)

// The Work and Reply framing is fixed: little-endian multi-byte integers, no
// native struct padding, and one finite batch per worker start.
const (
	workMagic  = "BSWA"
	replyMagic = "BSWR"

	protocolVersion = 1
	// policyD26 names the admitted D-26/H08 codec policy carried by every Work.
	policyD26 = 1

	workHeaderSize  = 64
	planeHeaderSize = 48
	replyHeaderSize = 64
	replySlotSize   = 49

	// The Work policy byte carries the D-26 policy version in its high nibble
	// and the codec the parent admitted in its low nibble, so the worker never
	// recomputes the codec decision in a different environment.
	workPolicyShift = 4
	workPolicyMask  = 0x0f

	// MaxVariantBytes bounds one encoded variant on disk and in transit.
	MaxVariantBytes = ingest.MaxImageBytes
	// RecipeVersion identifies this fixed prepared-plane recipe.
	RecipeVersion = 1
	// IdleTimeout is how long a worker waits for its first input byte.
	IdleTimeout = 30 * time.Second
	// WorkerEntry is the same-binary subcommand the guardian launches.
	WorkerEntry = "artwork-worker"
)

// ErrIdle reports that no batch arrived inside IdleTimeout. The worker exits
// successfully; a parent timeout is a different, failed outcome.
var ErrIdle = errors.New("media: worker idle")

// ErrAdmission reports that the admitted memory budget cannot hold the next
// preparation or worker.
var ErrAdmission = errors.New("media: admission_refused")

// ErrProtocol reports a malformed Work frame.
var ErrProtocol = errors.New("media: protocol_invalid")

// ErrUncertain reports that a prior attempt's containment was not established.
var ErrUncertain = errors.New("media: attempt_uncertain")

// Kind is one artwork role; the numeric value is the Work kind byte.
type Kind uint8

const (
	KindPoster Kind = iota + 1
	KindBackdrop
	KindStill
	KindProfile
	KindLogo
)

func (k Kind) valid() bool { return k >= KindPoster && k <= KindLogo }

// widths returns the fixed recipe widths for a kind.
func (k Kind) widths() []uint32 {
	switch k {
	case KindPoster:
		return []uint32{200, 400}
	case KindBackdrop:
		return []uint32{780, 1280}
	case KindStill:
		return []uint32{300}
	case KindProfile:
		return []uint32{185}
	case KindLogo:
		return []uint32{400}
	default:
		return nil
	}
}

// Codec is the encoded variant's format; the numeric value is the Reply codec
// byte.
type Codec uint8

const (
	CodecAVIF Codec = iota + 1
	CodecJPEG
)

func (c Codec) extension() string {
	switch c {
	case CodecAVIF:
		return ".avif"
	case CodecJPEG:
		return ".jpg"
	default:
		return ""
	}
}

// Reason is the closed Reply reason byte.
type Reason uint8

const (
	ReasonNone Reason = iota
	ReasonCompilerUnavailable
)

// Engine is the admitted codec decision for one target.
type Engine struct {
	Codec  Codec
	Reason Reason
}

// AdmitEngine decides the target's build policy: AVIF only where wazero's
// Compiler is compiled for the target, and the genuine H08 JPEG route
// everywhere else. The running process must also pass CompilerWitness before
// AVIF is used; see admittedEngine.
func AdmitEngine(goos, goarch string) Engine {
	switch goos {
	case "linux", "darwin", "freebsd", "netbsd", "windows":
		if goarch == "arm64" {
			return Engine{Codec: CodecAVIF, Reason: ReasonNone}
		}
	}
	switch goos {
	case "linux", "darwin", "freebsd", "netbsd", "windows", "dragonfly", "solaris", "illumos":
		if goarch == "amd64" {
			return Engine{Codec: CodecAVIF, Reason: ReasonNone}
		}
	}
	return Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}
}

// TargetAdmitsAVIF reports whether this target's build policy and the CPU
// features the pinned compiler needs permit AVIF. It is an independent oracle
// for the codec route; the runtime CompilerWitness decides whether this process
// can actually use the compiler.
func TargetAdmitsAVIF() bool {
	if AdmitEngine(runtime.GOOS, runtime.GOARCH).Codec != CodecAVIF {
		return false
	}
	switch runtime.GOARCH {
	case "amd64":
		return cpu.X86.HasSSE41
	case "arm64":
		return cpu.ARM64.HasATOMICS
	default:
		return false
	}
}

// CompilerWitness reports whether this process can use wazero's Compiler: the
// CPU features the pinned engine requires (SSE4.1 on amd64, LSE atomics on
// arm64, because the AVIF runtime enables threads) and an executable mmap that
// the forced-compiler runtime creation proves. A target that passes the build
// policy but not this witness falls back to H08 JPEG, never an interpreted AVIF
// reported as accepted.
func CompilerWitness() bool {
	return compilerWitnessOnce()
}

var compilerWitnessOnce = sync.OnceValue(func() bool {
	ctx := context.Background()
	switch runtime.GOARCH {
	case "amd64":
		if !cpu.X86.HasSSE41 {
			return false
		}
	case "arm64":
		if !cpu.ARM64.HasATOMICS {
			return false
		}
	}
	// Every other architecture reaches the real compiler attempt: wazero
	// panics when its compiler is unavailable there, and the recovery below is
	// the observation, not a static GOARCH answer.
	return compilerRuntimeProbe(ctx)
})

// compilerRuntimeProbe attempts the production runtime construction and reads a
// panic as a failed probe.
func compilerRuntimeProbe(ctx context.Context) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	return compilerRuntimeAttempt(ctx) == nil
}

// newAutoRuntime and newForcedCompilerRuntime are the two runtime constructions
// the witness performs. newRuntimeWithConfig is the forced factory's config
// entry, so a test can prove which config production hands wazero instead of
// substituting the whole attempt.
var (
	newAutoRuntime = func(ctx context.Context) wazero.Runtime {
		return wazero.NewRuntime(ctx)
	}
	newRuntimeWithConfig     = wazero.NewRuntimeWithConfig
	newForcedCompilerRuntime = func(ctx context.Context) wazero.Runtime {
		return newRuntimeWithConfig(ctx, wazero.NewRuntimeConfigCompiler())
	}
)

// compilerRuntimeAttempt creates one automatic runtime, which records the pinned
// dispatch this process makes without initializing the AVIF package, and one
// forced-compiler runtime. Both are inside CompilerWitness's recovery because
// the compiler engine panics when an executable mmap is denied.
func compilerRuntimeAttempt(ctx context.Context) error {
	auto := newAutoRuntime(ctx)
	_ = auto.Close(ctx)
	forced := newForcedCompilerRuntime(ctx)
	return forced.Close(ctx)
}

// compilerWitness is the production witness, injectable so the encode route can
// be proved with a failed witness on a compiler host.
var compilerWitness = CompilerWitness

// admittedEngine is the codec this process actually encodes with. The target
// build policy decides the possible route; the runtime witness decides whether
// AVIF is usable here.
func admittedEngine() Engine {
	return admittedEngineWith(compilerWitness())
}

// AdmittedEngine reports the codec this process encodes with, after the target
// build policy and the runtime witness are applied.
func AdmittedEngine() Engine {
	return admittedEngine()
}

// admittedEngineWith applies one witness observation to the target policy.
func admittedEngineWith(witness bool) Engine {
	return routeEngine(AdmitEngine(runtime.GOOS, runtime.GOARCH), witness)
}

// engineForCodec returns the only reason a codec can carry.
func engineForCodec(codec Codec) Engine {
	if codec == CodecJPEG {
		return Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}
	}
	return Engine{Codec: codec}
}

// routeEngine applies the runtime witness to the target build policy. AVIF is
// the only codec a failed witness can turn into the genuine H08 JPEG route.
func routeEngine(engine Engine, witness bool) Engine {
	if engine.Codec == CodecAVIF && !witness {
		return Engine{Codec: CodecJPEG, Reason: ReasonCompilerUnavailable}
	}
	return engine
}

// Budget is the installation's admitted memory capacity. A reservation exists
// before the work it pays for, and is released only when that work is resolved.
type Budget struct {
	mu    sync.Mutex
	limit int64
	used  int64
}

// NewBudget returns a budget of limit bytes.
func NewBudget(limit int64) *Budget { return &Budget{limit: limit} }

// Reserve takes n bytes or refuses without taking any.
func (b *Budget) Reserve(n int64) error {
	if n <= 0 {
		return fmt.Errorf("media: reservation %d is not positive", n)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.used+n > b.limit {
		return fmt.Errorf("%w: need=%d available=%d", ErrAdmission, n, b.limit-b.used)
	}
	b.used += n
	return nil
}

// Release returns n bytes to the budget.
func (b *Budget) Release(n int64) {
	if n <= 0 {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used = max(0, b.used-n)
}

// Used reports the currently reserved bytes.
func (b *Budget) Used() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

// PreparationCost is the conservative maximum a preparation reserves before it
// reads a source byte: encoded input, the largest decoded canvas, the scaler
// workspace and the two prepared planes.
func PreparationCost() int64 {
	const maxRecipeWidth = 1280
	const decodedBytesPerPixel = 8
	const scalerFactor = 32
	return int64(ingest.MaxImageBytes) +
		int64(ingest.MaxImagePixels)*decodedBytesPerPixel +
		int64(scalerFactor)*maxRecipeWidth*int64(ingest.MaxImageSide) +
		int64(ingest.MaxImagePixels)*4*2
}

// Plane is one prepared, tightly packed premultiplied RGBA plane.
type Plane struct {
	Width  uint32
	Height uint32
	Bytes  []byte
	SHA256 [32]byte
}

// Prepared is one encoded-ready batch. Close releases its retained reservation.
type Prepared struct {
	AttemptID    child.AttemptID
	Kind         Kind
	SourceSHA256 [32]byte
	Planes       []Plane

	budget   *Budget
	reserved int64
	once     sync.Once
}

// Close releases the prepared planes' reservation once.
func (p *Prepared) Close() {
	p.once.Do(func() { p.budget.Release(p.reserved) })
}

// Prepare decodes one JPEG, PNG or GIF source under the ingest limits, reserves
// its conservative maximum before the first read, and returns the fixed recipe
// planes. The source hash is over the exact encoded bytes read.
func Prepare(ctx context.Context, budget *Budget, source io.Reader, kind Kind, attempt child.AttemptID) (*Prepared, error) {
	if budget == nil || source == nil || !kind.valid() || attempt == (child.AttemptID{}) {
		return nil, fmt.Errorf("media: prepare arguments are incomplete")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cost := PreparationCost()
	if err := budget.Reserve(cost); err != nil {
		return nil, err
	}
	prepared := &Prepared{AttemptID: attempt, Kind: kind, budget: budget}
	released := false
	defer func() {
		if !released {
			budget.Release(cost)
		}
	}()

	hasher := sha256.New()
	decoded, _, err := ingest.Image(io.TeeReader(source, hasher))
	if err != nil {
		return nil, err
	}
	copy(prepared.SourceSHA256[:], hasher.Sum(nil))
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	rgba := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(rgba, rgba.Bounds(), decoded, bounds.Min, draw.Src)

	for _, targetWidth := range kind.widths() {
		targetHeight := int((int64(height)*int64(targetWidth) + int64(width)/2) / int64(width))
		targetHeight = max(1, targetHeight)
		if int64(targetWidth)*int64(targetHeight) > ingest.MaxImagePixels || targetHeight > ingest.MaxImageSide {
			return nil, fmt.Errorf("media: recipe %dx%d exceeds the image bounds", targetWidth, targetHeight)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		dst := image.NewRGBA(image.Rect(0, 0, int(targetWidth), targetHeight))
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), rgba, rgba.Bounds(), draw.Src, nil)
		plane := Plane{Width: uint32(targetWidth), Height: uint32(targetHeight), Bytes: dst.Pix}
		plane.SHA256 = sha256.Sum256(plane.Bytes)
		prepared.Planes = append(prepared.Planes, plane)
	}

	prepared.reserved = 0
	for _, plane := range prepared.Planes {
		prepared.reserved += int64(len(plane.Bytes))
	}
	budget.Release(cost - prepared.reserved)
	released = true
	return prepared, nil
}

// writeWork writes the Work header and each plane sequentially.
func (p *Prepared) writeWork(w io.Writer, engine Engine) error {
	header := make([]byte, workHeaderSize)
	copy(header[0:4], workMagic)
	header[4] = protocolVersion
	header[5] = byte(p.Kind)
	header[6] = byte(policyD26<<workPolicyShift) | byte(engine.Codec&Codec(workPolicyMask))
	header[7] = byte(len(p.Planes))
	copy(header[8:24], p.AttemptID[:])
	binary.LittleEndian.PutUint32(header[24:28], 1)
	copy(header[28:60], p.SourceSHA256[:])
	binary.LittleEndian.PutUint32(header[60:64], RecipeVersion)
	if _, err := w.Write(header); err != nil {
		return err
	}
	for _, plane := range p.Planes {
		planeHeader := make([]byte, planeHeaderSize)
		binary.LittleEndian.PutUint32(planeHeader[0:4], plane.Width)
		binary.LittleEndian.PutUint32(planeHeader[4:8], plane.Height)
		binary.LittleEndian.PutUint64(planeHeader[8:16], uint64(len(plane.Bytes)))
		copy(planeHeader[16:48], plane.SHA256[:])
		if _, err := w.Write(planeHeader); err != nil {
			return err
		}
		if _, err := w.Write(plane.Bytes); err != nil {
			return err
		}
	}
	return nil
}

// Runner launches one prepared batch in this binary and verifies its outputs.
type Runner struct {
	// WorkerPath is the executable; "" means the running binary.
	WorkerPath string
	// StageRoot holds one private 0700 staging directory per attempt.
	StageRoot string
	// Attempts is the durable attempt ownership record.
	Attempts *Attempts
	// Budget is the same installation budget used by Prepare.
	Budget *Budget
	// WorkerReservation is the caller-admitted cost of the worker domain.
	WorkerReservation int64
	// Timeout bounds the whole worker run.
	Timeout time.Duration

	// workerArgs overrides the worker entry in tests that re-exec a test binary.
	workerArgs []string
}

// Batch is one verified successful encode.
type Batch struct {
	AttemptID    child.AttemptID
	Kind         Kind
	SourceSHA256 [32]byte
	Variants     []Variant
}

// Variant is one verified output file.
type Variant struct {
	Width  uint32
	Height uint32
	Codec  Codec
	Bytes  []byte
	SHA256 [32]byte
}

// Encode prepares source, runs the managed worker, verifies the complete output
// set and commits the attempt. A containment uncertainty keeps the reservation
// and staging for reconciliation and refuses the next attempt.
func (r *Runner) Encode(ctx context.Context, source io.Reader, kind Kind, attempt child.AttemptID) (Batch, error) {
	var batch Batch
	if r == nil || r.Attempts == nil || r.Budget == nil || r.StageRoot == "" || r.WorkerReservation <= 0 {
		return batch, fmt.Errorf("media: runner is not admitted")
	}
	if err := child.PrepareManagedOwner(); err != nil {
		return batch, err
	}
	engine := admittedEngine()
	if err := r.Attempts.Begin(attempt); err != nil {
		return batch, err
	}
	// Begin refuses every running or unknown record and OutstandingReservation
	// skips terminal ones, so no survivor can remain to charge here.
	prepared, err := Prepare(ctx, r.Budget, source, kind, attempt)
	if err != nil {
		_ = r.Attempts.releasePreEffect(attempt)
		return batch, err
	}
	defer prepared.Close()

	if err := r.Budget.Reserve(r.WorkerReservation); err != nil {
		_ = r.Attempts.releasePreEffect(attempt)
		return batch, err
	}
	if err := r.Attempts.RecordReservation(attempt, r.Budget.Used()); err != nil {
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		return batch, err
	}
	if err := os.MkdirAll(r.StageRoot, 0o700); err != nil {
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		return batch, err
	}
	stage, err := os.MkdirTemp(r.StageRoot, "artwork-"+hex.EncodeToString(attempt[:4])+"-")
	if err != nil {
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		return batch, err
	}
	root, err := os.OpenRoot(stage)
	if err != nil {
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		_ = os.RemoveAll(stage)
		return batch, err
	}
	defer func() { _ = root.Close() }()

	executable := r.WorkerPath
	if executable == "" {
		executable, err = os.Executable()
		if err != nil {
			r.Budget.Release(r.WorkerReservation)
			_ = r.Attempts.releasePreEffect(attempt)
			_ = os.RemoveAll(stage)
			return batch, err
		}
	}
	args := r.workerArgs
	if args == nil {
		args = []string{WorkerEntry}
	}
	timeout := r.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		_ = os.RemoveAll(stage)
		return batch, err
	}
	beforeLaunch(attempt)
	// The launch intent is durable before any child exists, so a parent death
	// between Start and this marker cannot leave a live tree under a record
	// that reconcilePreLaunch would release. MarkLaunched also issues the
	// identity the completion must carry.
	launch, err := r.Attempts.MarkLaunched(attempt)
	if err != nil {
		_ = writeEnd.Close()
		_ = readEnd.Close()
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		_ = os.RemoveAll(stage)
		return batch, err
	}
	proc, err := startChild(ctx, child.Spec{
		Path:      executable,
		Args:      args,
		Dir:       stage,
		Timeout:   timeout,
		AttemptID: attempt,
	}, readEnd)
	_ = readEnd.Close()
	if err != nil {
		_ = writeEnd.Close()
		if errors.Is(err, child.ErrCompletionUnknown) {
			// Start reports completion unknown when its guardian could not be
			// reaped in time; a process may still be alive, so nothing is
			// released. The Work config was never written, but containment
			// stays unknown.
			return batch, fmt.Errorf("%w: start: %v", ErrUncertain, err)
		}
		// A plain start error is pre-effect: the config never reached the
		// child and the guardian left no live child, so releasing the
		// already-launched record needs no join.
		r.Budget.Release(r.WorkerReservation)
		_ = r.Attempts.releasePreEffect(attempt)
		_ = os.RemoveAll(stage)
		return batch, err
	}
	// The launched window starts with the child and before any Work byte is
	// sent, so a death here leaves a worker that can never publish a Reply.
	afterLaunch(attempt)
	writeErr := make(chan error, 1)
	go func() {
		err := prepared.writeWork(writeEnd, engine)
		_ = writeEnd.Close()
		writeErr <- err
	}()
	result, waitErr := waitProc(proc)
	transportErr := <-writeErr

	completion := result.Completion
	if completion.AttemptID != attempt || completion.State != child.TreeQuiescent {
		_, _ = r.Attempts.Observe(result)
		return batch, fmt.Errorf("%w: attempt=%x completion=%s exit=%d", ErrUncertain, attempt[:], completion.State, result.Exit)
	}
	if waitErr != nil || transportErr != nil || result.Exit != 0 {
		if err := r.Attempts.ReleaseQuiescent(attempt, result); err != nil && !r.Attempts.recordCommitted(attempt, StateReleased) {
			// The release is not observed committed: keep the reservation and
			// staging for reconciliation.
			return batch, fmt.Errorf("%w: release: %v", ErrUncertain, err)
		}
		r.Budget.Release(r.WorkerReservation)
		_ = root.Close()
		_ = os.RemoveAll(stage)
		if waitErr != nil {
			return batch, waitErr
		}
		if transportErr != nil {
			return batch, transportErr
		}
		return batch, fmt.Errorf("media: worker exited %d: %s", result.Exit, strings.TrimSpace(result.Output))
	}

	afterReply(attempt)
	variants, err := verifyStaging(root, prepared, engine, attempt)
	if err != nil {
		if releaseErr := r.Attempts.ReleaseQuiescent(attempt, result); releaseErr != nil && !r.Attempts.recordCommitted(attempt, StateReleased) {
			// Same rule as above: an uncommitted release keeps its reservation
			// and staging instead of being released on a write failure.
			return Batch{}, fmt.Errorf("%w: release: %v", ErrUncertain, releaseErr)
		}
		r.Budget.Release(r.WorkerReservation)
		_ = root.Close()
		_ = os.RemoveAll(stage)
		return Batch{}, err
	}
	batch = Batch{AttemptID: attempt, Kind: kind, SourceSHA256: prepared.SourceSHA256, Variants: variants}
	beforeComplete(batch, completion)
	if err := r.Attempts.Complete(attempt, launch, result); err != nil && !r.Attempts.recordCommitted(attempt, StateComplete) {
		// The completion is not observed committed: keep the worker
		// reservation and staging for reconciliation.
		return Batch{}, err
	}
	afterComplete(attempt)
	defer r.Budget.Release(r.WorkerReservation)
	_ = root.Close()
	// The completion is durable, so a cleanup failure leaves verified, already
	// committed staging behind; it never retracts the batch.
	_ = removeCommittedStaging(stage)
	return batch, nil
}

// beforeLaunch is the pre-launch proof seam: it runs after admission and before
// any child exists. Production is a no-op.
var beforeLaunch = func(child.AttemptID) {}

// afterLaunch is the parent-death proof seam for the launched window, between
// the child start and the first Work byte. Production is a no-op.
var afterLaunch = func(child.AttemptID) {}

// startChild is the launch seam: a test reads the durable record at the moment
// the child is started and requires the launch intent to be present already.
var startChild = child.Start

// waitProc is the completion seam: production waits on the launched worker.
var waitProc = func(proc *child.Proc) (child.Result, error) { return proc.Wait() }

// removeCommittedStaging removes the staging of a committed batch. Its failure
// never retracts the batch or the release of the worker reservation.
var removeCommittedStaging = os.RemoveAll

// afterReply is the parent-death proof seam after the worker exited with its
// Reply intact and before verification. Production is a no-op.
var afterReply = func(child.AttemptID) {}

// beforeComplete is the parent-death proof seam after complete verification and
// before the durable completion commit. Production is a no-op.
var beforeComplete = func(Batch, child.Completion) {}

// afterComplete is the parent-death proof seam after the durable commit and
// before staging removal. Production is a no-op.
var afterComplete = func(child.AttemptID) {}

// verifyStaging requires the exact output and Reply set, the matching Reply
// identity, and each file's length and digest, before any completion commit.
func verifyStaging(root *os.Root, prepared *Prepared, engine Engine, attempt child.AttemptID) ([]Variant, error) {
	replyRaw, err := readBounded(root, "reply.bin", int64(replyHeaderSize+replySlotSize*len(prepared.Planes)))
	if err != nil {
		return nil, err
	}
	reply, err := parseReply(replyRaw, attempt, prepared)
	if err != nil {
		return nil, err
	}
	if reply.codec != engine.Codec || reply.reason != engine.Reason {
		return nil, fmt.Errorf("%w: reply codec/reason %d/%d, admitted %d/%d", ErrProtocol, reply.codec, reply.reason, engine.Codec, engine.Reason)
	}
	expected := map[string]bool{"reply.bin": true}
	for i := range prepared.Planes {
		expected[variantName(i, engine.Codec)] = true
	}
	entries, err := readEntryNames(root)
	if err != nil {
		return nil, err
	}
	if len(entries) != len(expected) {
		return nil, fmt.Errorf("%w: staging holds %v", ErrProtocol, entries)
	}
	for _, name := range entries {
		if !expected[name] {
			return nil, fmt.Errorf("%w: unexpected staging entry %q", ErrProtocol, name)
		}
	}
	variants := make([]Variant, 0, len(prepared.Planes))
	for i, slot := range reply.slots {
		raw, err := readBounded(root, variantName(i, engine.Codec), MaxVariantBytes)
		if err != nil {
			return nil, err
		}
		if uint64(len(raw)) != slot.byteLength {
			return nil, fmt.Errorf("%w: %s holds %d bytes, Reply says %d", ErrProtocol, variantName(i, engine.Codec), len(raw), slot.byteLength)
		}
		if digest := sha256.Sum256(raw); digest != slot.sha256 {
			return nil, fmt.Errorf("%w: %s digest does not match Reply", ErrProtocol, variantName(i, engine.Codec))
		}
		if !codecSignature(engine.Codec, raw) {
			return nil, fmt.Errorf("%w: %s does not carry the claimed %d signature", ErrProtocol, variantName(i, engine.Codec), engine.Codec)
		}
		plane := prepared.Planes[i]
		if slot.width != plane.Width || slot.height != plane.Height {
			return nil, fmt.Errorf("%w: %s is %dx%d, prepared %dx%d", ErrProtocol, variantName(i, engine.Codec), slot.width, slot.height, plane.Width, plane.Height)
		}
		variants = append(variants, Variant{Width: slot.width, Height: slot.height, Codec: engine.Codec, Bytes: raw, SHA256: slot.sha256})
	}
	return variants, nil
}

// reply is the verified Reply header and slots.
type reply struct {
	codec  Codec
	reason Reason
	slots  []replySlot
}

type replySlot struct {
	width      uint32
	height     uint32
	byteLength uint64
	sha256     [32]byte
}

func parseReply(raw []byte, attempt child.AttemptID, prepared *Prepared) (reply, error) {
	var parsed reply
	if len(raw) < replyHeaderSize || string(raw[0:4]) != replyMagic || raw[4] != protocolVersion {
		return parsed, fmt.Errorf("%w: Reply header", ErrProtocol)
	}
	parsed.reason = Reason(raw[5])
	if parsed.reason != ReasonNone && parsed.reason != ReasonCompilerUnavailable {
		return parsed, fmt.Errorf("%w: Reply reason %d", ErrProtocol, raw[5])
	}
	parsed.codec = Codec(raw[6])
	count := int(raw[7])
	if count != len(prepared.Planes) || parsed.codec.extension() == "" {
		return parsed, fmt.Errorf("%w: Reply codec=%d count=%d", ErrProtocol, parsed.codec, count)
	}
	if parsed.codec == CodecAVIF && parsed.reason != ReasonNone || parsed.codec == CodecJPEG && parsed.reason != ReasonCompilerUnavailable {
		return parsed, fmt.Errorf("%w: Reply codec=%d reason=%d", ErrProtocol, parsed.codec, parsed.reason)
	}
	if !bytes.Equal(raw[8:24], attempt[:]) {
		return parsed, fmt.Errorf("%w: Reply attempt does not match", ErrProtocol)
	}
	if binary.LittleEndian.Uint32(raw[24:28]) != 1 || !bytes.Equal(raw[28:60], prepared.SourceSHA256[:]) {
		return parsed, fmt.Errorf("%w: Reply batch identity does not match", ErrProtocol)
	}
	if binary.LittleEndian.Uint32(raw[60:64]) != RecipeVersion {
		return parsed, fmt.Errorf("%w: Reply recipe does not match", ErrProtocol)
	}
	if len(raw) != replyHeaderSize+replySlotSize*count {
		return parsed, fmt.Errorf("%w: Reply length %d", ErrProtocol, len(raw))
	}
	for i := range count {
		slotRaw := raw[replyHeaderSize+i*replySlotSize:]
		if slotRaw[0] != byte(i) {
			return parsed, fmt.Errorf("%w: Reply ordinal %d", ErrProtocol, slotRaw[0])
		}
		slot := replySlot{
			width:      binary.LittleEndian.Uint32(slotRaw[1:5]),
			height:     binary.LittleEndian.Uint32(slotRaw[5:9]),
			byteLength: binary.LittleEndian.Uint64(slotRaw[9:17]),
		}
		copy(slot.sha256[:], slotRaw[17:49])
		if slot.byteLength < 1 || slot.byteLength > MaxVariantBytes {
			return parsed, fmt.Errorf("%w: Reply output %d length %d", ErrProtocol, i, slot.byteLength)
		}
		parsed.slots = append(parsed.slots, slot)
	}
	return parsed, nil
}

// readBounded reads one named regular non-link file under the root, at most max
// bytes.
func readBounded(root *os.Root, name string, max int64) ([]byte, error) {
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%w: %s is not a regular file", ErrProtocol, name)
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrProtocol, name, max)
	}
	return data, nil
}

// readEntryNames lists the staging directory's entry names.
func readEntryNames(root *os.Root) ([]string, error) {
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, err
	}
	names := make([]string, len(entries))
	for i, entry := range entries {
		names[i] = entry.Name()
	}
	return names, nil
}

func variantName(ordinal int, codec Codec) string {
	return "variant-" + fmt.Sprint(ordinal) + codec.extension()
}

// codecSignature reports whether raw begins with the claimed codec's leading
// bytes: JPEG's SOI, or an ISOBMFF ftyp box for AVIF.
func codecSignature(codec Codec, raw []byte) bool {
	switch codec {
	case CodecJPEG:
		return len(raw) >= 3 && raw[0] == 0xFF && raw[1] == 0xD8 && raw[2] == 0xFF
	case CodecAVIF:
		return len(raw) >= 8 && string(raw[4:8]) == "ftyp"
	default:
		return false
	}
}

// Work is the parsed worker-side batch header.
type Work struct {
	AttemptID        child.AttemptID
	Kind             Kind
	Codec            Codec
	PlaneCount       int
	OperationOrdinal uint32
	SourceSHA256     [32]byte
	RecipeVersion    uint32
}

// RunWorker executes one finite Work batch from stdin and writes fixed-ordinal
// outputs plus reply.bin in the current directory. ErrIdle means no batch
// arrived and is a successful lifetime end.
func RunWorker(stdin io.Reader) error {
	// Record this process's engine dispatch once on every route, including the
	// genuine H08 JPEG route, so the annex witness observes interpreter-only
	// with zero compiler blocks instead of an unobserved runtime.
	_ = CompilerWitness()
	header, err := readWorkHeader(stdin)
	if err != nil {
		return err
	}
	work, err := parseWorkHeader(header)
	if err != nil {
		return err
	}
	engine := engineForCodec(work.Codec)
	slots := make([]replySlot, 0, work.PlaneCount)
	for i := range work.PlaneCount {
		plane, err := readPlane(stdin, work.RecipeVersion)
		if err != nil {
			return err
		}
		data, err := encodePlane(plane, engine.Codec)
		if err != nil {
			return err
		}
		if len(data) > MaxVariantBytes {
			return fmt.Errorf("%w: variant %d encoded to %d bytes", ErrProtocol, i, len(data))
		}
		if err := writeOutput(variantName(i, engine.Codec), data); err != nil {
			return err
		}
		slots = append(slots, replySlot{
			width:      plane.Width,
			height:     plane.Height,
			byteLength: uint64(len(data)),
			sha256:     sha256.Sum256(data),
		})
	}
	var extra [1]byte
	if n, err := stdin.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing frame data", ErrProtocol)
	}
	if err := writeReply(work, engine, slots); err != nil {
		return err
	}
	return nil
}

// readWorkHeader reads the fixed header, ending successfully as idle when the
// first read carries no batch inside IdleTimeout.
func readWorkHeader(stdin io.Reader) ([]byte, error) {
	type readResult struct {
		header []byte
		n      int
		err    error
	}
	done := make(chan readResult, 1)
	go func() {
		header := make([]byte, workHeaderSize)
		n, err := io.ReadFull(stdin, header)
		done <- readResult{header: header, n: n, err: err}
	}()
	select {
	case <-time.After(IdleTimeout):
		return nil, ErrIdle
	case result := <-done:
		if result.n == 0 && (errors.Is(result.err, io.EOF) || errors.Is(result.err, io.ErrUnexpectedEOF)) {
			return nil, ErrIdle
		}
		if result.err != nil {
			return nil, fmt.Errorf("%w: Work header: %v", ErrProtocol, result.err)
		}
		return result.header, nil
	}
}

func parseWorkHeader(header []byte) (Work, error) {
	var work Work
	if len(header) != workHeaderSize || string(header[0:4]) != workMagic || header[4] != protocolVersion {
		return work, fmt.Errorf("%w: Work header", ErrProtocol)
	}
	work.Kind = Kind(header[5])
	work.Codec = Codec(header[6] & workPolicyMask)
	if !work.Kind.valid() || int(header[6]>>workPolicyShift) != policyD26 || (work.Codec != CodecAVIF && work.Codec != CodecJPEG) {
		return work, fmt.Errorf("%w: Work kind, policy or codec", ErrProtocol)
	}
	work.PlaneCount = int(header[7])
	if work.PlaneCount != len(work.Kind.widths()) {
		return work, fmt.Errorf("%w: Work plane count %d", ErrProtocol, work.PlaneCount)
	}
	copy(work.AttemptID[:], header[8:24])
	work.OperationOrdinal = binary.LittleEndian.Uint32(header[24:28])
	copy(work.SourceSHA256[:], header[28:60])
	work.RecipeVersion = binary.LittleEndian.Uint32(header[60:64])
	if work.AttemptID == (child.AttemptID{}) || work.OperationOrdinal == 0 || work.RecipeVersion != RecipeVersion {
		return work, fmt.Errorf("%w: Work identity", ErrProtocol)
	}
	return work, nil
}

func readPlane(stdin io.Reader, recipeVersion uint32) (Plane, error) {
	var plane Plane
	header := make([]byte, planeHeaderSize)
	if _, err := io.ReadFull(stdin, header); err != nil {
		return plane, fmt.Errorf("%w: plane header: %v", ErrProtocol, err)
	}
	plane.Width = binary.LittleEndian.Uint32(header[0:4])
	plane.Height = binary.LittleEndian.Uint32(header[4:8])
	byteLength := binary.LittleEndian.Uint64(header[8:16])
	copy(plane.SHA256[:], header[16:48])
	if recipeVersion != RecipeVersion {
		return plane, fmt.Errorf("%w: plane recipe", ErrProtocol)
	}
	if plane.Width < 1 || plane.Height < 1 || plane.Width > ingest.MaxImageSide || plane.Height > ingest.MaxImageSide {
		return plane, fmt.Errorf("%w: plane dimensions %dx%d", ErrProtocol, plane.Width, plane.Height)
	}
	if int64(plane.Width)*int64(plane.Height) > ingest.MaxImagePixels {
		return plane, fmt.Errorf("%w: plane area", ErrProtocol)
	}
	want := int64(plane.Width) * int64(plane.Height) * 4
	if byteLength != uint64(want) || byteLength > uint64(ingest.MaxImagePixels*4) {
		return plane, fmt.Errorf("%w: plane length %d, want %d", ErrProtocol, byteLength, want)
	}
	plane.Bytes = make([]byte, want)
	if _, err := io.ReadFull(stdin, plane.Bytes); err != nil {
		return plane, fmt.Errorf("%w: plane bytes: %v", ErrProtocol, err)
	}
	if digest := sha256.Sum256(plane.Bytes); digest != plane.SHA256 {
		return plane, fmt.Errorf("%w: plane digest", ErrProtocol)
	}
	return plane, nil
}

// encodePlane encodes one prepared plane under the admitted codec.
func encodePlane(plane Plane, codec Codec) ([]byte, error) {
	src := &image.RGBA{Pix: plane.Bytes, Stride: int(plane.Width) * 4, Rect: image.Rect(0, 0, int(plane.Width), int(plane.Height))}
	var out bytes.Buffer
	switch codec {
	case CodecAVIF:
		if err := avif.Encode(&out, src, avif.Options{
			Quality:           55,
			QualityAlpha:      55,
			Speed:             10,
			ChromaSubsampling: image.YCbCrSubsampleRatio420,
			Lossless:          false,
			AutoRotate:        false,
		}); err != nil {
			return nil, fmt.Errorf("media: avif encode: %w", err)
		}
	case CodecJPEG:
		opaque := image.NewRGBA(src.Bounds())
		for i := range opaque.Pix {
			opaque.Pix[i] = 0xFF
		}
		draw.Draw(opaque, opaque.Bounds(), src, src.Bounds().Min, draw.Over)
		if err := jpeg.Encode(&out, opaque, &jpeg.Options{Quality: 80}); err != nil {
			return nil, fmt.Errorf("media: jpeg encode: %w", err)
		}
	default:
		return nil, fmt.Errorf("%w: codec %d", ErrProtocol, codec)
	}
	return out.Bytes(), nil
}

// writeOutput creates one fixed output exclusively, flushes and closes it.
func writeOutput(name string, data []byte) error {
	file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return err
	}
	return file.Close()
}

func writeReply(work Work, engine Engine, slots []replySlot) error {
	raw := make([]byte, replyHeaderSize+replySlotSize*len(slots))
	copy(raw[0:4], replyMagic)
	raw[4] = protocolVersion
	raw[5] = byte(engine.Reason)
	raw[6] = byte(engine.Codec)
	raw[7] = byte(len(slots))
	copy(raw[8:24], work.AttemptID[:])
	binary.LittleEndian.PutUint32(raw[24:28], work.OperationOrdinal)
	copy(raw[28:60], work.SourceSHA256[:])
	binary.LittleEndian.PutUint32(raw[60:64], RecipeVersion)
	for i, slot := range slots {
		slotRaw := raw[replyHeaderSize+i*replySlotSize:]
		slotRaw[0] = byte(i)
		binary.LittleEndian.PutUint32(slotRaw[1:5], slot.width)
		binary.LittleEndian.PutUint32(slotRaw[5:9], slot.height)
		binary.LittleEndian.PutUint64(slotRaw[9:17], slot.byteLength)
		copy(slotRaw[17:49], slot.sha256[:])
	}
	return writeOutput("reply.bin", raw)
}
