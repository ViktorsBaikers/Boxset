//go:build integration && unix

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/server"
)

// The H11 finite proof: real production binaries built with and without the
// linker channel, plus the in-process loader precedence the serve handoff
// uses. Sentinel values are synthetic and distinctive; the linked binary is
// expected to carry its sentinel (the accepted extractability trade-off),
// while no public build report may carry it.

const (
	seriesKeySentinel   = "series-key-sentinel-linked-9f27c1"
	seriesKeyDevValue   = "series-key-dev-env-41bd08"
	seriesKeyWrongValue = "series-key-sentinel-wrong-77aa10"
)

func buildSeriesKeyBinary(t *testing.T, ldflags string) string {
	t.Helper()
	out := filepath.Join(t.TempDir(), "boxset-keyed")
	args := []string{"build", "-trimpath", "-o", out}
	if ldflags != "" {
		args = append(args, "-ldflags", ldflags)
	}
	args = append(args, ".")
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if combined, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build (%s): %v\n%s", ldflags, err, combined)
	}
	return out
}

func containsBytes(path string, needle string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	return bytes.Contains(data, []byte(needle))
}

func TestSeriesKeyLinkedDestination(t *testing.T) {
	linked := buildSeriesKeyBinary(t, "-X main.tvdbProjectKey="+seriesKeySentinel)
	if !containsBytes(linked, seriesKeySentinel) {
		t.Fatal("linked binary does not carry the sentinel: the -X destination is not main.tvdbProjectKey")
	}
	if containsBytes(binary, seriesKeySentinel) {
		t.Fatal("default binary carries the linked sentinel")
	}

	// A wrong-symbol (or omitted) linker input must not satisfy the linked
	// destination: either the build refuses it or the sentinel never lands.
	wrong := buildSeriesKeyBinary(t, "-X main.tvdbProjectKeyWrong="+seriesKeyWrongValue)
	if containsBytes(wrong, seriesKeyWrongValue) {
		t.Fatal("wrong-symbol build carried its sentinel")
	}
	if containsBytes(wrong, seriesKeySentinel) {
		t.Fatal("wrong-symbol build somehow carries the linked sentinel")
	}
}

func TestSeriesKeyBuildMetadata(t *testing.T) {
	linked := buildSeriesKeyBinary(t, "-X main.tvdbProjectKey="+seriesKeySentinel)
	data, err := os.ReadFile(linked)
	if err != nil {
		t.Fatal(err)
	}
	subject := sha256.Sum256(data)
	if got := hex.EncodeToString(subject[:]); len(got) != 64 {
		t.Fatalf("subject digest = %q", got)
	}
	out, err := exec.Command("go", "version", "-m", linked).CombinedOutput()
	if err != nil {
		t.Fatalf("go version -m: %v\n%s", err, out)
	}
	report := string(out)
	if bytes.Contains(out, []byte(seriesKeySentinel)) {
		t.Fatal("build report carries the linked sentinel")
	}
	if bytes.Contains(out, []byte("-ldflags")) {
		t.Fatalf("build report exposes -ldflags:\n%s", report)
	}
	if !bytes.Contains(out, []byte("mod\tgithub.com/ViktorsBaikers/Boxset")) {
		t.Fatalf("build report does not name the module:\n%s", report)
	}
}

func TestSeriesKeyMainConfigBridge(t *testing.T) {
	old := tvdbProjectKey
	t.Cleanup(func() { tvdbProjectKey = old })

	// Development only: the dedicated environment key selects development.
	tvdbProjectKey = ""
	t.Setenv("BOXSET_TVDB_API_KEY", seriesKeyDevValue)
	cfg := applySeriesProject(server.ServeConfig{DataDir: "data", MetadataEnvKey: "tmdb-env"})
	if cfg.TVDBChannel != "development" || cfg.TVDBProjectKey != seriesKeyDevValue {
		t.Fatalf("development cfg = channel %q key %q", cfg.TVDBChannel, cfg.TVDBProjectKey)
	}
	if cfg.MetadataEnvKey != "tmdb-env" || cfg.DataDir != "data" {
		t.Fatalf("loader disturbed preserved fields: %+v", cfg)
	}

	// Linked release wins over a different development value.
	tvdbProjectKey = seriesKeySentinel
	cfg = applySeriesProject(server.ServeConfig{DataDir: "data"})
	if cfg.TVDBChannel != "release" || cfg.TVDBProjectKey != seriesKeySentinel {
		t.Fatalf("release cfg = channel %q key %q, want linked release", cfg.TVDBChannel, cfg.TVDBProjectKey)
	}

	// Neither input: unavailable, empty key.
	tvdbProjectKey = ""
	t.Setenv("BOXSET_TVDB_API_KEY", "")
	cfg = applySeriesProject(server.ServeConfig{DataDir: "data"})
	if cfg.TVDBChannel != "unavailable" || cfg.TVDBProjectKey != "" {
		t.Fatalf("unavailable cfg = channel %q key %q", cfg.TVDBChannel, cfg.TVDBProjectKey)
	}
}
