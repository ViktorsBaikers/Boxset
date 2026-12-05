//go:build !integration

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/media"
	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

var builtBinary string

// TestMain builds the production command once for the artwork worker cases.
// The managed worker entry runs the test binary itself, so it must not build.
func TestMain(m *testing.M) {
	if handled, code := child.Enter(os.Args[1:]); handled {
		os.Exit(code)
	}
	if os.Getenv(child.Name) == "1" || !needsArtworkBinary() {
		os.Exit(m.Run())
	}
	if os.Getenv("BOXSET_ARTWORK_PREPARED") != "1" {
		self, err := os.Executable()
		if err != nil {
			os.Exit(3)
		}
		cmd := exec.Command(self, os.Args[1:]...)
		cmd.Env = append(os.Environ(), "BOXSET_ARTWORK_PREPARED=1")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			if exit, ok := err.(*exec.ExitError); ok {
				os.Exit(exit.ExitCode())
			}
			os.Exit(3)
		}
		os.Exit(0)
	}
	if err := child.PrepareManagedOwner(); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(3)
	}
	dir, err := os.MkdirTemp("", "boxset-artwork-bin-")
	if err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n")
		os.Exit(1)
	}
	builtBinary = filepath.Join(dir, "boxset")
	build := exec.Command("go", "build", "-tags=nodynamic", "-o", builtBinary, ".")
	if output, err := build.CombinedOutput(); err != nil {
		_, _ = os.Stderr.WriteString(err.Error() + "\n" + string(output) + "\n")
		os.Exit(1)
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

// TestArtworkWorker requires the production binary's managed worker entry to
// encode a prepared poster pair and return verified outputs.
func TestArtworkWorker(t *testing.T) {
	binary := builtBinary
	if binary == "" {
		t.Fatal("no built binary")
	}
	dir := t.TempDir()
	attempt := newAttempt(t)
	attempts, err := media.NewAttempts(filepath.Join(dir, "attempts"))
	if err != nil {
		t.Fatal(err)
	}
	runner := &media.Runner{
		WorkerPath:        binary,
		StageRoot:         filepath.Join(dir, "stage"),
		Attempts:          attempts,
		Budget:            media.NewBudget(media.PreparationCost() + 4<<20),
		WorkerReservation: 1 << 20,
		Timeout:           3 * time.Minute,
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	batch, err := runner.Encode(ctx, bytes.NewReader(workerJPEG(t, 320, 480)), media.KindPoster, attempt)
	if err != nil {
		t.Fatal(err)
	}
	wantAVIF := media.TargetAdmitsAVIF() && media.CompilerWitness()
	want := [][2]uint32{{200, 300}, {400, 600}}
	if len(batch.Variants) != 2 {
		t.Fatalf("variants = %d", len(batch.Variants))
	}
	for i, variant := range batch.Variants {
		if variant.Width != want[i][0] || variant.Height != want[i][1] {
			t.Fatalf("variant %d = %dx%d", i, variant.Width, variant.Height)
		}
		if digest := sha256.Sum256(variant.Bytes); digest != variant.SHA256 {
			t.Fatalf("variant %d digest mismatch", i)
		}
		if wantAVIF {
			if variant.Codec != media.CodecAVIF || string(variant.Bytes[4:8]) != "ftyp" || !bytes.Contains(variant.Bytes[:64], []byte("avif")) {
				t.Fatalf("variant %d is not the admitted AVIF still: codec=%d", i, variant.Codec)
			}
		} else {
			if variant.Codec != media.CodecJPEG {
				t.Fatalf("variant %d codec = %d, want the genuine H08 JPEG", i, variant.Codec)
			}
			config, err := jpeg.DecodeConfig(bytes.NewReader(variant.Bytes))
			if err != nil || uint32(config.Width) != variant.Width || uint32(config.Height) != variant.Height {
				t.Fatalf("variant %d jpeg %dx%d: %v", i, config.Width, config.Height, err)
			}
		}
	}
	if state, err := attempts.State(attempt); err != nil || state != media.StateComplete {
		t.Fatalf("attempt = %q, %v", state, err)
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "stage")); err != nil || len(entries) != 0 {
		t.Fatalf("staging = %v, %v", entries, err)
	}
}

// TestArtworkIdleExit requires the worker itself, not a parent timeout, to end
// an initial-idle run after 30 seconds.
func TestArtworkIdleExit(t *testing.T) {
	binary := builtBinary
	if binary == "" {
		t.Fatal("no built binary")
	}
	readEnd, writeEnd, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writeEnd.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	started := time.Now()
	proc, err := child.Start(ctx, child.Spec{
		Path:      binary,
		Args:      []string{media.WorkerEntry},
		Dir:       t.TempDir(),
		Timeout:   35 * time.Second,
		AttemptID: newAttempt(t),
	}, readEnd)
	_ = readEnd.Close()
	if err != nil {
		t.Fatal(err)
	}
	result, _ := proc.Wait()
	elapsed := time.Since(started)
	if result.Exit != 0 || result.Completion.State != child.TreeQuiescent {
		t.Fatalf("idle worker: exit=%d completion=%s output=%s", result.Exit, result.Completion.State, redact.String(result.Output))
	}
	if elapsed < 29*time.Second || elapsed > 36*time.Second {
		t.Fatalf("idle exit after %s, want 30s", elapsed)
	}
}

func newAttempt(t *testing.T) child.AttemptID {
	t.Helper()
	id, err := media.NewAttemptID()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func workerJPEG(t *testing.T, width, height int) []byte {
	t.Helper()
	img := workerImage(width, height)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func workerImage(width, height int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.Set(x, y, color.RGBA{R: uint8(x % 251), G: uint8(y % 251), B: uint8((x + y) % 251), A: 255})
		}
	}
	return img
}

// needsArtworkBinary limits the build to a run that selects an artwork case.
func needsArtworkBinary() bool {
	for _, arg := range os.Args[1:] {
		if strings.HasPrefix(arg, "-test.run=") {
			pattern := strings.TrimPrefix(arg, "-test.run=")
			if pattern == "" {
				return true
			}
			return strings.Contains(pattern, "Artwork")
		}
	}
	return true
}
