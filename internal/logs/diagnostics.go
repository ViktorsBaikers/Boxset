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
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// Diagnostics caps: the expanded archive (manifest, status, the full safe
// retained projection and both crash projections) and its gzip form are
// each bounded independently. The retained ring is at most LogRingCap and
// each crash record at most CrashCap, so these caps admit every complete
// archive the retained owners can produce while refusing planted growth.
const (
	DiagnosticsExpandedCap   = 16 << 20
	DiagnosticsCompressedCap = 8 << 20
)

var (
	ErrDiagnosticsTooLarge    = errors.New("logs: diagnostics archive exceeds its size cap")
	ErrDiagnosticsIncomplete  = errors.New("logs: diagnostics retained records are incomplete")
	ErrDiagnosticsUnsafe      = errors.New("logs: diagnostics archive entry is unsafe")
	ErrDiagnosticsUnavailable = errors.New("logs: diagnostics source is unavailable")
	ManifestName              = "manifest.json"
	StatusName                = "status.json"
	LogsName                  = "logs.json"
)

type diagCaps struct {
	Expanded   int
	Compressed int
}

type diagEntry struct {
	Name string
	Body []byte
}

func defaultCaps(caps diagCaps) diagCaps {
	if caps.Expanded <= 0 {
		caps.Expanded = DiagnosticsExpandedCap
	}
	if caps.Compressed <= 0 {
		caps.Compressed = DiagnosticsCompressedCap
	}
	return caps
}

// snapshot projects every retained record, without the page limit: an
// export that silently dropped records past a page window would not be
// the complete archive it claims to be.
func (h *RingHandler) snapshot() Page {
	raws := h.ring.Entries()
	total := h.st.seq.Load()
	first := total - int64(len(raws)) + 1
	if first < 1 {
		first = 1
	}
	page := Page{Boot: h.st.boot, Watermark: total, Entries: []Entry{}}
	for i, raw := range raws {
		entry, ok := parseEntry(raw, first+int64(i))
		if !ok {
			page.Gap = true
			continue
		}
		page.Entries = append(page.Entries, entry)
	}
	return page
}

// Diagnostics assembles the complete fixed five-entry archive in memory
// and returns it only whole: manifest.json, status.json, logs.json and
// the redacted crash projections. Nothing is streamed, so a cancelled
// assembly yields no bytes at all, never a truncated archive.
func (h *RingHandler) Diagnostics(ctx context.Context, dir string, status []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	page := h.snapshot()
	if page.Gap {
		return nil, ErrDiagnosticsIncomplete
	}
	crash, err := readCrash(dir, CrashName)
	if err != nil {
		return nil, err
	}
	previous, err := readCrash(dir, CrashPreviousName)
	if err != nil {
		return nil, err
	}
	extra := []diagEntry{{Name: CrashName, Body: crash}, {Name: CrashPreviousName, Body: previous}}
	return assemble(ctx, page, status, extra, diagCaps{})
}

// readCrash returns the exportable projection of one published crash
// record: the file itself is never copied verbatim, its lines are
// redacted again on the way out. A missing record is an empty entry (no
// crash has happened in this installation yet); a symlink or a
// non-regular file refuses the export, and an oversize record is a
// bounded too-large refusal.
func readCrash(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, DirName, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return []byte{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiagnosticsUnavailable, err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrDiagnosticsUnsafe
	}
	if info.Size() > CrashCap {
		return nil, ErrDiagnosticsTooLarge
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiagnosticsUnavailable, err)
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, CrashCap+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiagnosticsUnavailable, err)
	}
	if len(body) > CrashCap {
		return nil, ErrDiagnosticsTooLarge
	}
	var out strings.Builder
	for _, line := range strings.SplitAfter(string(body), "\n") {
		out.WriteString(redact.String(line))
	}
	return []byte(out.String()), nil
}

// validateEntryName admits only the flat fixed names the archive is
// built from: no absolute or drive paths, no traversal, no directories.
func validateEntryName(name string) error {
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") || strings.ContainsRune(name, '\x00') {
		return ErrDiagnosticsUnsafe
	}
	if len(name) > 1 && name[1] == ':' {
		return ErrDiagnosticsUnsafe
	}
	for _, seg := range strings.Split(name, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return ErrDiagnosticsUnsafe
		}
	}
	return nil
}

type manifestEntry struct {
	Name   string `json:"name"`
	Bytes  int    `json:"bytes"`
	SHA256 string `json:"sha256"`
}

type manifest struct {
	Format    string          `json:"format"`
	Version   int             `json:"version"`
	Boot      string          `json:"boot"`
	Watermark int64           `json:"watermark"`
	Entries   []manifestEntry `json:"entries"`
}

type diagBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (w *diagBuffer) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.limit {
		return 0, ErrDiagnosticsTooLarge
	}
	return w.buf.Write(p)
}

// assemble builds the gzip tar from the fixed entries. The manifest is
// computed over the other entries and written first; both caps are
// enforced during assembly, before any byte leaves the server.
func assemble(ctx context.Context, page Page, status []byte, extra []diagEntry, caps diagCaps) ([]byte, error) {
	caps = defaultCaps(caps)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(status) == 0 {
		status = []byte("{}")
	}
	logsBody, err := json.Marshal(page)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiagnosticsUnavailable, err)
	}
	others := []diagEntry{
		{Name: StatusName, Body: status},
		{Name: LogsName, Body: logsBody},
	}
	others = append(others, extra...)

	seen := map[string]bool{ManifestName: true}
	expanded := 0
	mf := manifest{Format: "boxset-diagnostics", Version: 1, Boot: page.Boot, Watermark: page.Watermark, Entries: make([]manifestEntry, 0, len(others))}
	for _, e := range others {
		if err := validateEntryName(e.Name); err != nil {
			return nil, err
		}
		if seen[e.Name] {
			return nil, ErrDiagnosticsUnsafe
		}
		seen[e.Name] = true
		sum := sha256.Sum256(e.Body)
		mf.Entries = append(mf.Entries, manifestEntry{Name: e.Name, Bytes: len(e.Body), SHA256: hex.EncodeToString(sum[:])})
		expanded += len(e.Body)
	}
	manifestBody, err := json.Marshal(mf)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiagnosticsUnavailable, err)
	}
	expanded += len(manifestBody)
	if expanded > caps.Expanded {
		return nil, ErrDiagnosticsTooLarge
	}
	entries := append([]diagEntry{{Name: ManifestName, Body: manifestBody}}, others...)

	out := &diagBuffer{limit: caps.Compressed}
	gz := gzip.NewWriter(out)
	tw := tar.NewWriter(gz)
	epoch := time.Unix(0, 0).UTC()
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr := &tar.Header{Name: e.Name, Mode: 0o600, Size: int64(len(e.Body)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, mapDiagErr(err)
		}
		if _, err := tw.Write(e.Body); err != nil {
			return nil, mapDiagErr(err)
		}
	}
	if err := tw.Close(); err != nil {
		return nil, mapDiagErr(err)
	}
	if err := gz.Close(); err != nil {
		return nil, mapDiagErr(err)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out.buf.Bytes(), nil
}

func mapDiagErr(err error) error {
	if errors.Is(err, ErrDiagnosticsTooLarge) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrDiagnosticsUnavailable, err)
}
