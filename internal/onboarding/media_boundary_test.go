package onboarding

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// fakeEvidenceProducer is an admitted-producer double at the files seam:
// it records whether it was called, so a denied admission can prove no
// producer ran. It never opens the secondary reference a stream claims.
type fakeEvidenceProducer struct {
	calls int
	ev    files.MediaEvidence
}

func (f *fakeEvidenceProducer) MediaEvidence(_ context.Context, _ files.InspectionInput) (files.MediaEvidence, error) {
	f.calls++
	return f.ev, nil
}

// TestM14AdoptionInspectionBoundary proves the inspection boundary the
// adoption wizard consumes: with no admitted producer wired the honest
// answer is unsupported with the file's own rooted facts, never fabricated
// streams; a stream claiming a secondary source is denied as evidence and
// a selection naming it is flagged; symlinks and root escapes are denied
// before any producer runs; an unavailable root reads unavailable.
func TestM14AdoptionInspectionBoundary(t *testing.T) {
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "store.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	svc := files.New(db, files.Config{})

	root := filepath.Join(dir, "media")
	nested := filepath.Join(root, "Movies", "Film")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(nested, "Film.mkv")
	if err := os.WriteFile(target, []byte("movie-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	// No admitted producer: unsupported, rooted facts preserved, no
	// fabricated streams — the checkpoint stays honestly blocked.
	out, err := svc.Inspect(t.Context(), root, "Movies/Film/Film.mkv")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if out.State != files.InspectUnsupported || out.Reason != "producer_unavailable" {
		t.Fatalf("no-producer inspection = %+v, want unsupported/producer_unavailable", out)
	}
	if !out.Seekable || out.SizeBytes != 11 || out.SHA256 == "" || len(out.Streams) != 0 {
		t.Fatalf("no-producer facts = %+v, want seekable rooted facts with no streams", out)
	}

	// Admitted producer: a stream claiming a secondary local/network
	// source is denied as display evidence and a selection of it is
	// flagged, never opened.
	language := "en"
	producer := &fakeEvidenceProducer{ev: files.MediaEvidence{
		Streams: []files.StreamEvidence{
			{Index: 0, Kind: files.StreamVideo, Codec: "av1"},
			{Index: 1, Kind: files.StreamAudio, Language: &language, Reference: "https://example.invalid/audio.mka"},
		},
		Selected:   []int{0, 1},
		Provenance: "fixture",
	}}
	inspector := files.NewInspector(svc, producer)
	out, err = inspector.Inspect(t.Context(), root, "Movies/Film/Film.mkv")
	if err != nil {
		t.Fatalf("Inspect with producer: %v", err)
	}
	if out.State != files.InspectComplete || producer.calls != 1 {
		t.Fatalf("inspection = %+v calls %d, want complete with one producer call", out, producer.calls)
	}
	if len(out.Streams) != 2 || !out.Streams[1].DeniedSecondary || out.Streams[0].DeniedSecondary {
		t.Fatalf("streams = %+v, want only the secondary-claiming stream denied", out.Streams)
	}
	found := false
	for _, c := range out.Conflicts {
		if c == "selected_secondary_denied" {
			found = true
		}
	}
	if !found {
		t.Fatalf("conflicts = %v, want selected_secondary_denied", out.Conflicts)
	}

	// Symlink and escape are denied before the producer runs.
	link := filepath.Join(nested, "Link.mkv")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	callsBefore := producer.calls
	out, err = inspector.Inspect(t.Context(), root, "Movies/Film/Link.mkv")
	if err != nil {
		t.Fatalf("Inspect symlink: %v", err)
	}
	if out.State != files.InspectDenied || out.Reason != "symlink_denied" || producer.calls != callsBefore {
		t.Fatalf("symlink inspection = %+v calls %d, want denied/symlink_denied with no producer call", out, producer.calls)
	}
	out, err = inspector.Inspect(t.Context(), root, "../store.db")
	if err != nil {
		t.Fatalf("Inspect escape: %v", err)
	}
	if out.State != files.InspectDenied || out.Reason != "escapes_root" || producer.calls != callsBefore {
		t.Fatalf("escape inspection = %+v, want denied/escapes_root with no producer call", out)
	}

	// Unavailable root reads unavailable, never as an empty file list.
	out, err = inspector.Inspect(t.Context(), filepath.Join(dir, "gone"), "Movies/Film/Film.mkv")
	if err != nil {
		t.Fatalf("Inspect missing root: %v", err)
	}
	if out.State != files.InspectUnavailable || out.Reason != "root_unavailable" {
		t.Fatalf("missing-root inspection = %+v, want unavailable/root_unavailable", out)
	}
}
