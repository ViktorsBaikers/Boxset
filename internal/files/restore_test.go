package files

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// TestM07Restore proves the files consumer restores a retained bin entry
// through the sole fileplace producer: the restored bytes publish at the
// target, a conflicting existing destination is preserved in the bin
// instead of overwritten, and unregistered-file, escaping-path and stale
// root requests refuse without touching either file.
func TestM07Restore(t *testing.T) {
	svc, reg, root, revision := publicationFixture(t)
	ctx := t.Context()
	placer := fileplace.NewPlacer(reg, nil)
	fileID := int64(11)

	restoreRequest := func(src, dst, body string) fileplace.Request {
		req := publicationRequest(revision, src, dst, body)
		req.OperationID = 41
		req.WorkKind = fileplace.WorkRestore
		req.Selection = nil
		req.FileID = &fileID
		return req
	}

	putRooted(t, root, ".boxset-recycle/kept.mkv", "restored bytes")
	putRooted(t, root, "Movie (2026)/movie.mkv", "current external")
	result, err := svc.Publish(ctx, placer, restoreRequest(".boxset-recycle/kept.mkv", "Movie (2026)/movie.mkv", "restored bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "published" {
		t.Fatalf("restore state = %q (%+v)", result.State, result)
	}
	if got := rootedBody(t, root, "Movie (2026)/movie.mkv"); got != "restored bytes" {
		t.Fatalf("restored destination = %q", got)
	}
	binEntries, err := os.ReadDir(filepath.Join(root, ".boxset-recycle"))
	if err != nil {
		t.Fatal(err)
	}
	preserved := false
	for _, entry := range binEntries {
		if rootedBody(t, root, filepath.Join(".boxset-recycle", entry.Name())) == "current external" {
			preserved = true
		}
	}
	if !preserved {
		t.Fatalf("conflicting destination not preserved in bin (%d entries)", len(binEntries))
	}

	// A restore without the registered file refuses before any effect.
	unregistered := restoreRequest(".boxset-recycle/kept.mkv", "Other (2026)/movie.mkv", "restored bytes")
	unregistered.FileID = nil
	if _, err := svc.Publish(ctx, placer, unregistered); !errors.Is(err, fileplace.ErrInvalid) {
		t.Fatalf("unregistered restore error = %v, want ErrInvalid", err)
	}
	// An escaping destination refuses.
	escaping := restoreRequest(".boxset-recycle/kept.mkv", "../escape.mkv", "restored bytes")
	if _, err := svc.Publish(ctx, placer, escaping); !errors.Is(err, fileplace.ErrInvalid) {
		t.Fatalf("escaping restore error = %v, want ErrInvalid", err)
	}
	// A stale root revision refuses before any effect.
	stale := restoreRequest(".boxset-recycle/kept.mkv", "Stale (2026)/movie.mkv", "restored bytes")
	stale.Source.RootRevision = revision + 1
	stale.Destination.RootRevision = revision + 1
	if _, err := svc.Publish(ctx, placer, stale); !errors.Is(err, fileplace.ErrStale) {
		t.Fatalf("stale restore error = %v, want ErrStale", err)
	}
	for _, rel := range []string{"Other (2026)/movie.mkv", "Stale (2026)/movie.mkv"} {
		if _, err := os.Stat(filepath.Join(root, rel)); !os.IsNotExist(err) {
			t.Fatalf("refused restore created %s: %v", rel, err)
		}
	}
	if got := rootedBody(t, root, ".boxset-recycle/kept.mkv"); got != "restored bytes" {
		t.Fatalf("retained source changed on refusals: %q", got)
	}
}
