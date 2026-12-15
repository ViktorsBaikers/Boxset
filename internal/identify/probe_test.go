package identify

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// readyAdmission writes a packaged executable whose real bytes match the
// admitted build hash. A claimed hash alone never satisfies the admission.
func readyAdmission(t *testing.T) Admission {
	t.Helper()
	executable := filepath.Join(t.TempDir(), "ffprobe")
	bytes := []byte("packaged ffprobe build")
	if err := os.WriteFile(executable, bytes, 0o755); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(bytes)
	return Admission{
		Executable: executable, Version: "7.1.1", BuildSHA256: hex.EncodeToString(digest[:]),
		Source: "packaged", Licence: "LGPL-2.1-or-later", Maintenance: "annual",
		Target: runtime.GOOS, Contained: true,
	}
}

// TestProbe proves the probe path refuses before any process without the exact
// DEC-016 admission and keeps technical fields unknown. The admitted cases use
// an injected runner to prove orchestration only; they are not AC-018 evidence.
func TestProbe(t *testing.T) {
	material := filepath.Join(t.TempDir(), "movie.mp4")
	if err := os.WriteFile(material, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	t.Run("unadmitted refuses before execution", func(t *testing.T) {
		called := false
		prober := Prober{Run: func(context.Context, child.Spec) (child.Result, error) {
			called = true
			return child.Result{Exit: 0}, nil
		}}
		result := prober.Inspect(ctx, material)
		if called {
			t.Fatal("an unadmitted probe ran a child")
		}
		if result.Admitted || result.Reason != "probe_tool_missing" || result.Fields.Codec != "" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("partial admission refuses", func(t *testing.T) {
		admission := readyAdmission(t)
		admission.Contained = false
		result := (Prober{Admission: admission}).Inspect(ctx, material)
		if result.Admitted || result.Reason != "probe_containment_missing" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("build hash must match the executable bytes", func(t *testing.T) {
		admission := readyAdmission(t)
		admission.BuildSHA256 = strings.Repeat("b", 64)
		prober := Prober{Admission: admission, Run: func(context.Context, child.Spec) (child.Result, error) {
			t.Fatal("a mismatched build reached the child")
			return child.Result{}, nil
		}}
		result := prober.Inspect(ctx, material)
		if result.Admitted || result.Reason != "probe_build_mismatch" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("disguised input is refused", func(t *testing.T) {
		prober := Prober{Admission: readyAdmission(t), Run: func(context.Context, child.Spec) (child.Result, error) {
			t.Fatal("a disguised input reached the child")
			return child.Result{}, nil
		}}
		result := prober.Inspect(ctx, t.TempDir())
		if result.Admitted || result.Reason != "probe_input_not_regular" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("orchestration parses one video stream", func(t *testing.T) {
		var spec child.Spec
		admission := readyAdmission(t)
		prober := Prober{Admission: admission, Timeout: time.Second,
			Run: func(_ context.Context, got child.Spec) (child.Result, error) {
				spec = got
				return child.Result{Exit: 0, Output: `{"format":{"format_name":"mov,mp4","duration":"12.5"},"streams":[{"codec_type":"video","codec_name":"h264","width":1920,"height":1080}]}`}, nil
			}}
		result := prober.Inspect(ctx, material)
		if !result.Admitted || result.Reason != "" || result.Fields.Codec != "h264" || result.Fields.Height != 1080 {
			t.Fatalf("result = %+v", result)
		}
		if spec.Path != admission.Executable || spec.Timeout != time.Second || !contains(spec.Args, "/dev/fd/0") || contains(spec.Args, material) {
			t.Fatalf("spec = %+v", spec)
		}
	})

	t.Run("timeout and invalid output keep unknowns", func(t *testing.T) {
		cases := []struct {
			result child.Result
			reason string
		}{
			{child.Result{TimedOut: true}, "probe_timeout"},
			{child.Result{Exit: 1, Output: "no"}, "probe_exit_nonzero"},
			{child.Result{Exit: 0, Output: "{not json"}, "probe_output_invalid"},
			{child.Result{Exit: 0, Output: `{"streams":[{"codec_type":"video"},{"codec_type":"video"}]}`}, "probe_output_invalid"},
			{child.Result{Exit: 0, Output: strings.Repeat("x", probeOutputCap+1)}, "probe_output_over_cap"},
		}
		for _, tc := range cases {
			prober := Prober{Admission: readyAdmission(t), Run: func(context.Context, child.Spec) (child.Result, error) {
				return tc.result, nil
			}}
			result := prober.Inspect(ctx, material)
			if !result.Admitted || result.Reason != tc.reason || result.Fields.Codec != "" {
				t.Fatalf("reason %s = %+v", tc.reason, result)
			}
		}
	})

	t.Run("child error dropped, reason only", func(t *testing.T) {
		prober := Prober{Admission: readyAdmission(t), Run: func(context.Context, child.Spec) (child.Result, error) {
			return child.Result{}, errors.New("child failed with secret-token-123")
		}}
		result := prober.Inspect(ctx, material)
		if !result.Admitted || result.Reason != "probe_child_failed" || strings.Contains(result.Reason, "secret") {
			t.Fatalf("child error = %+v", result)
		}
	})

	t.Run("playlist input is refused before execution", func(t *testing.T) {
		playlist := filepath.Join(t.TempDir(), "movie.m3u8")
		if err := os.WriteFile(playlist, []byte("#EXTM3U\n#EXTINF:1,\nhttp://127.0.0.1/x.mp4\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		prober := Prober{Admission: readyAdmission(t), Run: func(context.Context, child.Spec) (child.Result, error) {
			t.Fatal("a playlist input reached the child")
			return child.Result{}, nil
		}}
		result := prober.Inspect(ctx, playlist)
		if result.Admitted || result.Reason != "probe_input_playlist" {
			t.Fatalf("result = %+v", result)
		}
	})
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
