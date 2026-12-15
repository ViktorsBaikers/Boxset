// Probe runs the bounded media inspection only behind the exact ffprobe
// admission DEC-016 names. Without the packaged build, publisher, integrity,
// licence, maintenance, supported target and child containment proofs, it
// refuses before any process or file is opened.
package identify

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// Admission is the exact development-tool admission DEC-016 retains. Every
// field is mandatory: a partial admission refuses instead of falling back to
// the host tool, a dynamic toolkit or a fabricated probe.
type Admission struct {
	Executable  string
	Version     string
	BuildSHA256 string
	Source      string
	Licence     string
	Maintenance string
	Target      string
	Contained   bool
}

// Ready reports the first missing admission input. Only a complete admission
// is ready; the zero value is not.
func (a Admission) Ready() (string, bool) {
	switch {
	case a.Executable == "":
		return "probe_tool_missing", false
	case !filepath.IsAbs(a.Executable):
		return "probe_tool_not_absolute", false
	case a.Version == "":
		return "probe_version_missing", false
	case !isSHA256(a.BuildSHA256):
		return "probe_build_unverified", false
	case a.Source == "":
		return "probe_source_missing", false
	case a.Licence == "":
		return "probe_licence_missing", false
	case a.Maintenance == "":
		return "probe_maintenance_missing", false
	case a.Target == "" || a.Target != runtime.GOOS:
		return "probe_target_unsupported", false
	case !a.Contained:
		return "probe_containment_missing", false
	}
	return "", true
}

// TechnicalFields is what a bounded inspection may establish: container and
// stream facts. It never carries identity, title, year or spoken language.
type TechnicalFields struct {
	Container string
	Codec     string
	Width     int
	Height    int
	Duration  string
}

// Prober runs the admitted executable through the shared bounded-child
// contract. Run is a test seam for orchestration only; production uses
// child.Run.
type Prober struct {
	Admission Admission
	Timeout   time.Duration
	Run       func(context.Context, child.Spec) (child.Result, error)
}

const (
	probeTimeout   = 3 * time.Second
	probeOutputCap = 64 << 10
)

// Inspect proves the admission and the material shape before running one
// bounded child. A refusal opens nothing: no executable, no network, no second
// resource.
func (p Prober) Inspect(ctx context.Context, material string) ProbeResult {
	if reason, ok := p.Admission.Ready(); !ok {
		return ProbeResult{Reason: reason}
	}
	if reason, ok := verifyExecutable(p.Admission.Executable, p.Admission.BuildSHA256); !ok {
		return ProbeResult{Reason: reason}
	}
	if material == "" || !filepath.IsAbs(material) {
		return ProbeResult{Reason: "probe_input_not_rooted"}
	}
	info, err := os.Lstat(material)
	if err != nil || !info.Mode().IsRegular() {
		return ProbeResult{Reason: "probe_input_not_regular"}
	}
	file, err := openMaterial(material)
	if err != nil {
		return ProbeResult{Reason: "probe_input_unreadable"}
	}
	defer func() { _ = file.Close() }()
	if sniffPlaylist(file) {
		return ProbeResult{Reason: "probe_input_playlist"}
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return ProbeResult{Reason: "probe_input_unreadable"}
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = probeTimeout
	}
	spec := child.Spec{
		Path:    p.Admission.Executable,
		Args:    probeArgs(),
		Timeout: timeout,
	}
	result, containmentUnknown, runErr := p.run(ctx, spec, file)
	if containmentUnknown {
		return ProbeResult{Admitted: true, Reason: "probe_containment_unknown"}
	}
	if result.TimedOut {
		return ProbeResult{Admitted: true, Reason: "probe_timeout"}
	}
	if runErr != nil {
		return ProbeResult{Admitted: true, Reason: "probe_child_failed"}
	}
	if result.Exit != 0 {
		return ProbeResult{Admitted: true, Reason: "probe_exit_nonzero"}
	}
	if len(result.Output) > probeOutputCap {
		return ProbeResult{Admitted: true, Reason: "probe_output_over_cap"}
	}
	fields, ok := parseTechnicalOutput(result.Output)
	if !ok {
		return ProbeResult{Admitted: true, Reason: "probe_output_invalid"}
	}
	return ProbeResult{Admitted: true, Fields: fields}
}

// run executes one probe child. The injected Run seam is orchestration
// only; production starts the bounded child with the material as its
// stdin regular file and requires matching tree quiescence, mirroring
// the notify script containment rule.
func (p Prober) run(ctx context.Context, spec child.Spec, file *os.File) (child.Result, bool, error) {
	if p.Run != nil {
		result, err := p.Run(ctx, spec)
		return result, false, err
	}
	if err := child.PrepareManagedOwner(); err != nil {
		return child.Result{}, true, err
	}
	id, err := randomAttemptID()
	if err != nil {
		return child.Result{}, true, err
	}
	spec.AttemptID = id
	proc, err := child.Start(ctx, spec, file)
	if err != nil {
		return child.Result{}, true, err
	}
	result, waitErr := proc.Wait()
	if result.Completion.AttemptID != id || result.Completion.State != child.TreeQuiescent {
		return result, true, waitErr
	}
	return result, false, waitErr
}

func randomAttemptID() (child.AttemptID, error) {
	var id child.AttemptID
	if _, err := rand.Read(id[:]); err != nil {
		return child.AttemptID{}, err
	}
	if id == (child.AttemptID{}) {
		id[0] = 1
	}
	return id, nil
}

// sniffPlaylist reports whether the bounded prefix is a playlist or
// concat document ffprobe must never dereference. Only the first
// 64 KiB are read; Inspect seeks back to zero before the child runs.
func sniffPlaylist(file *os.File) bool {
	buf := make([]byte, 64<<10)
	n, _ := io.ReadFull(file, buf)
	lower := strings.ToLower(string(buf[:n]))
	trimmed := strings.TrimLeft(lower, " \t\r\n")
	return strings.HasPrefix(trimmed, "ffconcat") ||
		strings.Contains(lower, "#extm3u") ||
		strings.Contains(lower, "<mpd")
}

// verifyExecutable proves the admitted build bytes, not just a claimed hash.
// A missing, unreadable, non-regular or differently hashed file refuses before
// any process starts.
func verifyExecutable(path, want string) (string, bool) {
	file, err := os.Open(path)
	if err != nil {
		return "probe_tool_unreadable", false
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "probe_tool_not_regular", false
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "probe_tool_unreadable", false
	}
	if checksum := hex.EncodeToString(digest.Sum(nil)); checksum != strings.ToLower(want) {
		return "probe_build_mismatch", false
	}
	return "", true
}

// probeArgs is the fixed minimal ffprobe invocation. The input is the
// inherited stdin descriptor (/dev/fd/0): a verified regular file the
// child can seek, never a path ffprobe could reopen, and never a
// network-capable protocol URL.
func probeArgs() []string {
	return []string{
		"-v", "error",
		"-of", "json",
		"-show_entries", "format=format_name,duration:stream=codec_type,codec_name,width,height",
		"-i", "/dev/fd/0",
	}
}

type probeDocument struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		CodecType string `json:"codec_type"`
		CodecName string `json:"codec_name"`
		Width     int    `json:"width"`
		Height    int    `json:"height"`
	} `json:"streams"`
}

// parseTechnicalOutput accepts only the fixed bounded document shape. Unknown
// or extra fields are ignored; a malformed document is invalid.
func parseTechnicalOutput(output string) (TechnicalFields, bool) {
	if len(output) == 0 || len(output) > probeOutputCap {
		return TechnicalFields{}, false
	}
	decoder := json.NewDecoder(strings.NewReader(output))
	var doc probeDocument
	if err := decoder.Decode(&doc); err != nil {
		return TechnicalFields{}, false
	}
	videos := 0
	var out TechnicalFields
	out.Container = doc.Format.FormatName
	out.Duration = doc.Format.Duration
	for _, stream := range doc.Streams {
		if stream.CodecType != "video" {
			continue
		}
		videos++
		out.Codec = stream.CodecName
		out.Width = stream.Width
		out.Height = stream.Height
	}
	return out, videos == 1
}

func isSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}
