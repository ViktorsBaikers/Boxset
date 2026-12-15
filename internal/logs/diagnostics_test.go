package logs

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

type diagFixture struct {
	Entries []struct {
		Name   string `json:"name"`
		Bytes  int    `json:"bytes"`
		SHA256 string `json:"sha256"`
	} `json:"entries"`
	Boot      string `json:"boot"`
	Watermark int64  `json:"watermark"`
}

func decodeArchive(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("archive is not gzip: %v", err)
	}
	plain, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("gunzip: %v", err)
	}
	if err := gz.Close(); err != nil {
		t.Fatalf("gzip close: %v", err)
	}
	out := map[string][]byte{}
	var names []string
	tr := tar.NewReader(bytes.NewReader(plain))
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			t.Fatalf("entry %q type %q, want regular file", hdr.Name, hdr.Typeflag)
		}
		if hdr.Linkname != "" || strings.ContainsAny(hdr.Name, "\\") || strings.HasPrefix(hdr.Name, "/") {
			t.Fatalf("unsafe entry name %q link %q", hdr.Name, hdr.Linkname)
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = body
		names = append(names, hdr.Name)
	}
	var want struct {
		Entries       []string `json:"entries"`
		ExpandedCap   int      `json:"expandedCap"`
		CompressedCap int      `json:"compressedCap"`
	}
	fb, err := os.ReadFile("testdata/ops-diagnostics.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(fb, &want); err != nil {
		t.Fatal(err)
	}
	if len(names) != len(want.Entries) {
		t.Fatalf("entries = %v, want fixed %v", names, want.Entries)
	}
	for i, name := range want.Entries {
		if names[i] != name {
			t.Fatalf("entry %d = %q, want %q", i, names[i], name)
		}
	}
	total := 0
	for _, b := range out {
		total += len(b)
	}
	if total > want.ExpandedCap {
		t.Fatalf("expanded total %d over cap %d", total, want.ExpandedCap)
	}
	if len(raw) > want.CompressedCap {
		t.Fatalf("compressed %d over cap %d", len(raw), want.CompressedCap)
	}
	return out
}

func TestDiagnosticsComplete(t *testing.T) {
	const secret = "synthetic-diagnostics-secret"
	dir := t.TempDir()
	logDir := filepath.Join(dir, DirName)
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, CrashName), []byte("panic trace apikey="+secret+"\nframe ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ring := newRingHandler(slog.NewTextHandler(io.Discard, nil), func() time.Time { return now })
	log := slog.New(redact.NewHandler(ring))
	log.Info("job finished", "reason", "job_done", "apikey", secret)
	log.Warn("fetch failed https://example.invalid/x?apikey=" + secret)

	raw, err := ring.Diagnostics(context.Background(), dir, []byte(`{"state":"ready","version":"test"}`))
	if err != nil {
		t.Fatal(err)
	}
	entries := decodeArchive(t, raw)
	for name, body := range entries {
		if strings.Contains(string(body), secret) {
			t.Fatalf("secret reached archive entry %q", name)
		}
	}
	if !strings.Contains(string(entries["crash.log"]), "panic trace") {
		t.Fatalf("crash projection missing: %q", entries["crash.log"])
	}
	var manifest diagFixture
	if err := json.Unmarshal(entries["manifest.json"], &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Boot != ring.Boot() || manifest.Watermark != 2 || len(manifest.Entries) != 4 {
		t.Fatalf("manifest = %+v", manifest)
	}
	for _, e := range manifest.Entries {
		sum := sha256.Sum256(entries[e.Name])
		if e.SHA256 != hex.EncodeToString(sum[:]) || e.Bytes != len(entries[e.Name]) {
			t.Fatalf("manifest hash mismatch for %q", e.Name)
		}
	}
	var page Page
	if err := json.Unmarshal(entries["logs.json"], &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Entries) != 2 || page.Gap {
		t.Fatalf("logs entry = %+v", page)
	}
}

func TestDiagnosticsRefusals(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	ring := newRingHandler(slog.NewTextHandler(io.Discard, nil), func() time.Time { return now })
	slog.New(redact.NewHandler(ring)).Info("only record")
	status := []byte(`{"state":"ready"}`)

	t.Run("cancelled_before_assembly", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		raw, err := ring.Diagnostics(ctx, t.TempDir(), status)
		if !errors.Is(err, context.Canceled) || raw != nil {
			t.Fatalf("raw=%v err=%v, want no archive on cancel", raw, err)
		}
	})

	t.Run("gap_is_incomplete", func(t *testing.T) {
		ring.Ring().Append([]byte("not json"))
		raw, err := ring.Diagnostics(context.Background(), t.TempDir(), status)
		if !errors.Is(err, ErrDiagnosticsIncomplete) || raw != nil {
			t.Fatalf("raw=%v err=%v, want bounded incomplete refusal", raw, err)
		}
	})

	t.Run("hostile_entry_names", func(t *testing.T) {
		for _, name := range []string{"/abs/path", `C:\drive\path`, "../escape", "a/../../b", "", "sub/dir/file", "a//b", "./x"} {
			if err := validateEntryName(name); err == nil {
				t.Fatalf("entry name %q accepted", name)
			}
		}
		dup := []diagEntry{{Name: "status.json", Body: []byte("a")}, {Name: "status.json", Body: []byte("b")}}
		if _, err := assemble(context.Background(), Page{}, status, dup, diagCaps{}); !errors.Is(err, ErrDiagnosticsUnsafe) {
			t.Fatalf("duplicate entries err=%v, want unsafe refusal", err)
		}
	})

	t.Run("symlink_crash_refused", func(t *testing.T) {
		dir := t.TempDir()
		logDir := filepath.Join(dir, DirName)
		if err := os.MkdirAll(logDir, 0o700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "outside.txt")
		if err := os.WriteFile(target, []byte("outside"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(logDir, CrashName)); err != nil {
			t.Fatal(err)
		}
		clean := newRingHandler(slog.NewTextHandler(io.Discard, nil), time.Now)
		if _, err := clean.Diagnostics(context.Background(), dir, status); !errors.Is(err, ErrDiagnosticsUnsafe) {
			t.Fatalf("symlink crash err=%v, want unsafe refusal", err)
		}
	})

	t.Run("expanded_and_compressed_caps", func(t *testing.T) {
		page := Page{Boot: "b", Watermark: 1, Entries: []Entry{{Seq: 1, Time: now, Level: "info", Message: strings.Repeat("x", 4096)}}}
		extra := []diagEntry{{Name: CrashName, Body: []byte(strings.Repeat("y", 4096))}}
		if _, err := assemble(context.Background(), page, status, extra, diagCaps{Expanded: 1024, Compressed: 1 << 20}); !errors.Is(err, ErrDiagnosticsTooLarge) {
			t.Fatalf("expanded cap err=%v, want too large", err)
		}
		if _, err := assemble(context.Background(), page, status, extra, diagCaps{Expanded: 1 << 20, Compressed: 64}); !errors.Is(err, ErrDiagnosticsTooLarge) {
			t.Fatalf("compressed cap err=%v, want too large", err)
		}
	})
}
