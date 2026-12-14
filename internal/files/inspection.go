package files

// Admitted complete-media-evidence display. Inspection opens exactly one
// rooted regular seekable file, reads a bounded header from it, and
// displays the complete stream evidence an admitted producer (the M04
// owner) returns for that file — every stream, with its provenance and
// unknowns, and the producer's own evidence-scoped selection. This
// consumer never invents a second probe, never follows a secondary
// local/network reference a stream may claim, and never copies an
// evidence alias: when no producer is wired, the honest answer is
// unknown/unsupported with the file's own rooted facts preserved.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Inspection states.
const (
	InspectComplete    = "complete"
	InspectUnknown     = "unknown"
	InspectUnsupported = "unsupported"
	InspectDenied      = "denied"
	InspectUnavailable = "unavailable"
)

// Stream kinds as producers report them.
const (
	StreamVideo    = "video"
	StreamAudio    = "audio"
	StreamSubtitle = "subtitle"
	StreamData     = "data"
)

// EvidenceSource is the admitted M04 producer seam. Implementations
// return complete stream evidence for one already-admitted rooted file;
// selection indices they return are evidence-scoped and are displayed
// verbatim, never recomputed here.
type EvidenceSource interface {
	MediaEvidence(ctx context.Context, in InspectionInput) (MediaEvidence, error)
}

// InspectionInput is the one admitted file handed to a producer.
type InspectionInput struct {
	RootPath     string
	RelativePath string
	SizeBytes    int64
	Header       []byte
}

// StreamEvidence is one producer-reported stream. Pointer fields keep a
// known zero (e.g. a silent track's channels) distinct from missing.
type StreamEvidence struct {
	Index           int      `json:"index"`
	Kind            string   `json:"kind"`
	Codec           string   `json:"codec,omitempty"`
	Language        *string  `json:"language,omitempty"`
	Channels        *int     `json:"channels,omitempty"`
	BitDepth        *int     `json:"bitDepth,omitempty"`
	Bitrate         *int64   `json:"bitrateBps,omitempty"`
	DurationSeconds *float64 `json:"durationSeconds,omitempty"`
	HDR             *string  `json:"hdr,omitempty"`
	// Reference, when set, names a secondary local/network source the
	// stream claims. This consumer never opens it: the stream is
	// reported denied-secondary instead.
	Reference       string `json:"reference,omitempty"`
	DeniedSecondary bool   `json:"deniedSecondary,omitempty"`
}

// MediaEvidence is the complete producer result for one file.
type MediaEvidence struct {
	Streams    []StreamEvidence `json:"streams"`
	Selected   []int            `json:"selected"`
	Provenance string           `json:"provenance,omitempty"`
	Conflicts  []string         `json:"conflicts,omitempty"`
}

// InspectionResult is the display truth for one admitted file.
type InspectionResult struct {
	State        string           `json:"state"`
	Reason       string           `json:"reason,omitempty"`
	RootPath     string           `json:"rootPath"`
	RelativePath string           `json:"relativePath"`
	SizeBytes    int64            `json:"sizeBytes,omitempty"`
	MtimeNs      int64            `json:"mtimeNs,omitempty"`
	SHA256       string           `json:"sha256,omitempty"`
	Seekable     bool             `json:"seekable"`
	Streams      []StreamEvidence `json:"streams"`
	Selected     []int            `json:"selected"`
	Provenance   string           `json:"provenance,omitempty"`
	Conflicts    []string         `json:"conflicts,omitempty"`
}

const maxInspectionHeader = 64 << 10

// Inspector is the inspection consumer bound to one admitted producer
// (nil source = no producer wired: every admitted file reports
// unsupported/producer_unavailable, never fabricated streams).
type Inspector struct {
	base   *Service
	source EvidenceSource
}

// NewInspector binds a catalogue service to an evidence producer.
func NewInspector(base *Service, source EvidenceSource) *Inspector {
	return &Inspector{base: base, source: source}
}

// Inspect is the Service entry point with whatever producer the service
// was composed with (none by default in this slice's wiring).
func (s *Service) Inspect(ctx context.Context, rootPath, relativePath string) (InspectionResult, error) {
	return s.inspect(ctx, nil, rootPath, relativePath)
}

// Inspect runs admission plus the bound producer.
func (in *Inspector) Inspect(ctx context.Context, rootPath, relativePath string) (InspectionResult, error) {
	return in.base.inspect(ctx, in.source, rootPath, relativePath)
}

// Inspect admits one rooted regular seekable file and displays its
// complete producer evidence. Symlinks, non-regular files and paths
// escaping the root are denied before any producer runs; only the one
// admitted file is ever opened.
func (s *Service) inspect(ctx context.Context, source EvidenceSource, rootPath, relativePath string) (InspectionResult, error) {
	out := InspectionResult{
		State: InspectUnavailable, RootPath: rootPath, RelativePath: relativePath,
		Streams: []StreamEvidence{}, Selected: []int{},
	}
	if filepath.IsAbs(relativePath) || strings.HasPrefix(filepath.ToSlash(relativePath), "../") || relativePath == ".." {
		out.State, out.Reason = InspectDenied, "escapes_root"
		return out, nil
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		out.Reason = "root_unavailable"
		return out, nil
	}
	defer func() { _ = root.Close() }()

	rel := filepath.ToSlash(relativePath)
	lst, err := root.Lstat(rel)
	if err != nil {
		out.Reason = "file_unavailable"
		return out, nil
	}
	if lst.Mode()&os.ModeSymlink != 0 {
		out.State, out.Reason = InspectDenied, "symlink_denied"
		return out, nil
	}
	if !lst.Mode().IsRegular() {
		out.State, out.Reason = InspectDenied, "not_regular"
		return out, nil
	}
	out.SizeBytes = lst.Size()
	out.MtimeNs = lst.ModTime().UnixNano()

	f, err := root.Open(rel)
	if err != nil {
		out.Reason = "file_unavailable"
		return out, nil
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Seek(0, io.SeekCurrent); err != nil {
		out.State, out.Reason = InspectUnsupported, "not_seekable"
		return out, nil
	}
	out.Seekable = true

	header := make([]byte, maxInspectionHeader)
	n, _ := io.ReadFull(f, header)
	header = header[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		out.State, out.Reason = InspectUnsupported, "not_seekable"
		return out, nil
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, f); err == nil {
		out.SHA256 = hex.EncodeToString(hash.Sum(nil))
	}

	if source == nil {
		out.State, out.Reason = InspectUnsupported, "producer_unavailable"
		return out, nil
	}
	evidence, err := source.MediaEvidence(ctx, InspectionInput{
		RootPath: rootPath, RelativePath: rel, SizeBytes: out.SizeBytes, Header: header,
	})
	if err != nil {
		out.State, out.Reason = InspectUnknown, "producer_error"
		return out, nil
	}
	out.Streams = evidence.Streams
	if out.Streams == nil {
		out.Streams = []StreamEvidence{}
	}
	out.Selected = evidence.Selected
	if out.Selected == nil {
		out.Selected = []int{}
	}
	out.Provenance = evidence.Provenance
	out.Conflicts = evidence.Conflicts
	if len(out.Streams) == 0 {
		// A producer that returns no streams has established nothing:
		// claiming complete would fabricate evidence.
		out.State, out.Reason = InspectUnknown, "producer_empty"
		return out, nil
	}
	known := map[int]bool{}
	denied := map[int]bool{}
	for i := range out.Streams {
		if known[out.Streams[i].Index] {
			out.Conflicts = append(out.Conflicts, "duplicate_stream_index")
		}
		known[out.Streams[i].Index] = true
		if out.Streams[i].Reference != "" {
			// A stream claiming a secondary local/network source is
			// denied as display evidence: this consumer opens only the
			// one admitted file, never its claimed references.
			out.Streams[i].DeniedSecondary = true
			denied[out.Streams[i].Index] = true
		}
	}
	seenSelected := map[int]bool{}
	unknownReported, dupReported, deniedReported := false, false, false
	for _, idx := range out.Selected {
		if seenSelected[idx] && !dupReported {
			out.Conflicts = append(out.Conflicts, "duplicate_selected_index")
			dupReported = true
		}
		seenSelected[idx] = true
		if !known[idx] && !unknownReported {
			out.Conflicts = append(out.Conflicts, "selected_index_unknown")
			unknownReported = true
		}
		if denied[idx] && !deniedReported {
			out.Conflicts = append(out.Conflicts, "selected_secondary_denied")
			deniedReported = true
		}
	}
	out.State = InspectComplete
	return out, nil
}
