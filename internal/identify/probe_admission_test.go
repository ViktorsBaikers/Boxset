package identify

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestPackagedAdmission proves the embedded pin completes the DEC-016
// admission exactly on the packaged linux target and refuses elsewhere.
func TestPackagedAdmission(t *testing.T) {
	prober := PackagedProber()
	a := prober.Admission
	if a.Executable != "/usr/bin/ffprobe" || a.Version != "7.1.5-0+deb13u1" ||
		a.BuildSHA256 != "cefc5f81c0b18429cdbf8fa5a89e1e9c759235e10f93f9b329ff1b2fdff26f46" ||
		a.Source == "" || a.Licence == "" || a.Maintenance == "" || !a.Contained {
		t.Fatalf("admission = %+v", a)
	}
	if _, ready := a.Ready(); ready != (runtime.GOOS == "linux") {
		t.Fatalf("ready on %s = %v", runtime.GOOS, ready)
	}
	if _, ok := packagedAdmission([]byte("path=/usr/bin/ffprobe\npath=/usr/bin/ffprobe\nversion=x\n")); ok {
		t.Fatal("duplicate pin keys admitted")
	}
	if _, ok := packagedAdmission([]byte("path=relative\nversion=x\nsha256=" + string(make([]byte, 64)) + "\n")); ok {
		t.Fatal("malformed pin admitted")
	}
}

// TestPackagedProbeRealExecutable runs the production child path against
// the real packaged ffprobe when this host carries the pinned build.
// Skipped everywhere else; refusal cases stay covered by TestProbe.
func TestPackagedProbeRealExecutable(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("packaged admission targets linux")
	}
	prober := PackagedProber()
	if _, err := os.Stat(prober.Admission.Executable); err != nil {
		t.Skip("packaged ffprobe absent on this host")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg absent for fixture minting")
	}
	material := filepath.Join(t.TempDir(), "clip.mp4")
	mint := exec.Command(ffmpeg, "-y", "-f", "lavfi", "-i", "color=c=black:s=16x16:d=0.1",
		"-frames:v", "1", "-c:v", "libx264", material)
	if out, err := mint.CombinedOutput(); err != nil {
		t.Skipf("fixture mint refused: %v (%s)", err, out)
	}
	result := prober.Inspect(context.Background(), material)
	if !result.Admitted || result.Reason != "" || result.Fields.Codec != "h264" {
		t.Fatalf("result = %+v", result)
	}
}
