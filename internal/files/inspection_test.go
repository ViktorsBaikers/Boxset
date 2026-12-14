package files

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeProducer struct {
	calls    int
	header   []byte
	evidence MediaEvidence
	err      error
}

func (f *fakeProducer) MediaEvidence(_ context.Context, in InspectionInput) (MediaEvidence, error) {
	f.calls++
	f.header = in.Header
	return f.evidence, f.err
}

func completeEvidence() MediaEvidence {
	return MediaEvidence{
		Streams: []StreamEvidence{
			{Index: 0, Kind: StreamVideo, Codec: "h264", BitDepth: new(10), HDR: new("HDR10"), DurationSeconds: new(3600.5), Bitrate: new(int64(8_000_000))},
			{Index: 1, Kind: StreamAudio, Codec: "aac", Language: new("eng"), Channels: new(2), Bitrate: new(int64(192_000))},
			{Index: 2, Kind: StreamAudio, Codec: "ac3", Language: new("jpn"), Bitrate: new(int64(0))},
			{Index: 3, Kind: StreamSubtitle},
		},
		Selected:   []int{0, 1},
		Provenance: "fake-m04-producer",
		Conflicts:  []string{"hdr_side_data_conflict"},
	}
}

// TestM07Inspection proves the admitted-evidence consumer: one rooted
// regular seekable file in, complete all-stream evidence out with
// provenance/unknowns preserved; symlink/non-regular/escaping inputs
// denied before any producer runs; secondary references never opened;
// no producer wired means an honest unsupported, never fabricated streams.
func TestM07Inspection(t *testing.T) {
	svc, _, dir := catalogueTestService(t)
	ctx := t.Context()
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	movie := filepath.Join(root, "Movie.2024.mkv")
	if err := os.WriteFile(movie, []byte("fake-matroska-header-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Run("self-contained complete evidence preserved verbatim", func(t *testing.T) {
		producer := &fakeProducer{evidence: completeEvidence()}
		insp := NewInspector(svc, producer)
		out, err := insp.Inspect(ctx, root, "Movie.2024.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectComplete || !out.Seekable || out.SHA256 == "" {
			t.Fatalf("result = %+v", out)
		}
		if producer.calls != 1 || !strings.HasPrefix(string(producer.header), "fake-matroska") {
			t.Fatalf("producer calls %d header %q", producer.calls, producer.header)
		}
		if len(out.Streams) != 4 {
			t.Fatalf("streams = %+v, want all four preserved incl. unselected", out.Streams)
		}
		if out.Streams[2].Bitrate == nil || *out.Streams[2].Bitrate != 0 {
			t.Fatalf("known-zero bitrate = %+v, want known 0 not missing", out.Streams[2].Bitrate)
		}
		if out.Streams[3].Codec != "" || out.Streams[3].Language != nil {
			t.Fatalf("unknown subtitle facts invented: %+v", out.Streams[3])
		}
		if len(out.Selected) != 2 || out.Selected[0] != 0 || out.Selected[1] != 1 {
			t.Fatalf("selected = %v, want producer indices verbatim", out.Selected)
		}
		if out.Provenance != "fake-m04-producer" || len(out.Conflicts) != 1 || out.Conflicts[0] != "hdr_side_data_conflict" {
			t.Fatalf("provenance/conflicts = %q %v", out.Provenance, out.Conflicts)
		}
	})

	t.Run("seek-dependent producer and denied secondary reference", func(t *testing.T) {
		evidence := completeEvidence()
		evidence.Streams[1].Reference = "https://peer.test/remote-track.mka"
		evidence.Selected = []int{0, 99}
		insp := NewInspector(svc, &fakeProducer{evidence: evidence})
		out, err := insp.Inspect(ctx, root, "Movie.2024.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectComplete {
			t.Fatalf("result = %+v", out)
		}
		if !out.Streams[1].DeniedSecondary {
			t.Fatalf("secondary-reference stream not denied: %+v", out.Streams[1])
		}
		found := false
		for _, c := range out.Conflicts {
			found = found || c == "selected_index_unknown"
		}
		if !found {
			t.Fatalf("conflicts = %v, want selected_index_unknown for index 99", out.Conflicts)
		}
	})

	t.Run("no producer wired is unsupported, never fabricated", func(t *testing.T) {
		out, err := svc.Inspect(ctx, root, "Movie.2024.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectUnsupported || out.Reason != "producer_unavailable" || len(out.Streams) != 0 {
			t.Fatalf("result = %+v", out)
		}
		if out.SizeBytes == 0 || out.SHA256 == "" {
			t.Fatalf("rooted facts lost: %+v", out)
		}
	})

	t.Run("producer error is unknown, facts preserved", func(t *testing.T) {
		insp := NewInspector(svc, &fakeProducer{err: errors.New("boom")})
		out, err := insp.Inspect(ctx, root, "Movie.2024.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectUnknown || out.Reason != "producer_error" {
			t.Fatalf("result = %+v", out)
		}
	})

	t.Run("symlink, directory, escape and missing are denied before the producer", func(t *testing.T) {
		producer := &fakeProducer{evidence: completeEvidence()}
		insp := NewInspector(svc, producer)
		if err := os.Symlink(movie, filepath.Join(root, "link.mkv")); err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]string{
			"link.mkv": "symlink_denied", ".": "not_regular", "../outside.mkv": "escapes_root",
		} {
			out, err := insp.Inspect(ctx, root, name)
			if err != nil {
				t.Fatal(err)
			}
			if out.State != InspectDenied || out.Reason != want {
				t.Fatalf("%s = %+v, want denied/%s", name, out, want)
			}
		}
		out, err := insp.Inspect(ctx, root, "missing.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectUnavailable {
			t.Fatalf("missing = %+v, want unavailable", out)
		}
		if producer.calls != 0 {
			t.Fatalf("producer ran %d times on denied/unavailable inputs", producer.calls)
		}
	})

	t.Run("empty producer evidence is unknown, never complete", func(t *testing.T) {
		insp := NewInspector(svc, &fakeProducer{evidence: MediaEvidence{Provenance: "empty-producer"}})
		out, err := insp.Inspect(ctx, root, "Movie.2024.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectUnknown || out.Reason != "producer_empty" || len(out.Streams) != 0 {
			t.Fatalf("result = %+v, want unknown/producer_empty", out)
		}
		if out.Provenance != "empty-producer" || out.SizeBytes == 0 || out.SHA256 == "" {
			t.Fatalf("provenance/rooted facts lost: %+v", out)
		}
	})

	t.Run("duplicate indices and denied selected stream are conflicts", func(t *testing.T) {
		evidence := completeEvidence()
		evidence.Streams = append(evidence.Streams, StreamEvidence{Index: 1, Kind: StreamSubtitle})
		evidence.Streams[1].Reference = "https://peer.test/remote-track.mka"
		evidence.Selected = []int{1, 1, -3}
		insp := NewInspector(svc, &fakeProducer{evidence: evidence})
		out, err := insp.Inspect(ctx, root, "Movie.2024.mkv")
		if err != nil {
			t.Fatal(err)
		}
		if out.State != InspectComplete || len(out.Streams) != 5 {
			t.Fatalf("result = %+v streams %d, want complete with every stream preserved", out, len(out.Streams))
		}
		for _, want := range []string{"duplicate_stream_index", "duplicate_selected_index", "selected_index_unknown", "selected_secondary_denied"} {
			found := false
			for _, c := range out.Conflicts {
				found = found || c == want
			}
			if !found {
				t.Fatalf("conflicts = %v, want %s", out.Conflicts, want)
			}
		}
	})

	t.Run("inspection leaves the catalogue quiescent", func(t *testing.T) {
		before, err := svc.Catalogue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		insp := NewInspector(svc, &fakeProducer{evidence: completeEvidence()})
		if _, err := insp.Inspect(ctx, root, "Movie.2024.mkv"); err != nil {
			t.Fatal(err)
		}
		after, err := svc.Catalogue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if (before.Generation == nil) != (after.Generation == nil) {
			t.Fatalf("catalogue mutated by inspection: before %+v after %+v", before.Generation, after.Generation)
		}
		if before.Generation != nil && after.Generation.ID != before.Generation.ID {
			t.Fatalf("generation changed under inspection: %d -> %d", before.Generation.ID, after.Generation.ID)
		}
	})
}
