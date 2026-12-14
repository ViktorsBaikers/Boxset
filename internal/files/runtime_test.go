package files

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/install"
)

func publicationFixture(t *testing.T) (*Service, *fileplace.Registry, string, int64) {
	t.Helper()
	svc, _, dir := catalogueTestService(t)
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	_, revision, ok := reg.Lookup("media")
	if !ok {
		t.Fatal("root not registered")
	}
	return svc, reg, root, revision
}

func publicationRequest(revision int64, src, dst, body string) fileplace.Request {
	return fileplace.Request{
		OperationID: 1, WorkKind: fileplace.WorkImport,
		Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         fileplace.PathRef{RootID: "media", RootRevision: revision, RelativePath: src},
		Destination:    fileplace.PathRef{RootID: "media", RootRevision: revision, RelativePath: dst},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: int64(len(body))},
		Mode:           fileplace.ModeAuto, CanMoveFiles: true,
	}
}

func putRooted(t *testing.T, root, rel, body string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func rootedBody(t *testing.T, root, rel string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestM07Publication proves the files consumer publishes through the sole
// fileplace producer: hardlink publish, replacement preserving the old
// destination in the bin, copy mode, and refusals (unavailable bin, stale
// root revision, missing placer) leaving source and destination untouched.
func TestM07Publication(t *testing.T) {
	svc, reg, root, revision := publicationFixture(t)
	ctx := t.Context()
	placer := fileplace.NewPlacer(reg, nil)

	putRooted(t, root, "incoming/movie.mkv", "new bytes")
	result, err := svc.Publish(ctx, placer, publicationRequest(revision, "incoming/movie.mkv", "Movie (2026)/movie.mkv", "new bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "published" || result.Transfer == nil || result.Transfer.Mode != "hardlink" {
		t.Fatalf("publish result = %+v", result)
	}
	if got := rootedBody(t, root, "Movie (2026)/movie.mkv"); got != "new bytes" {
		t.Fatalf("published bytes = %q", got)
	}
	if got := rootedBody(t, root, "incoming/movie.mkv"); got != "new bytes" {
		t.Fatalf("import source changed: %q", got)
	}

	// Replacement: the old destination is preserved in the bin before publish.
	putRooted(t, root, "incoming/replace.mkv", "replacement")
	result, err = svc.Publish(ctx, placer, publicationRequest(revision, "incoming/replace.mkv", "Movie (2026)/movie.mkv", "replacement"))
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "published" {
		t.Fatalf("replace state = %q", result.State)
	}
	if got := rootedBody(t, root, "Movie (2026)/movie.mkv"); got != "replacement" {
		t.Fatalf("replaced bytes = %q", got)
	}
	bin, err := os.ReadDir(filepath.Join(root, ".boxset-recycle"))
	if err != nil || len(bin) != 1 {
		t.Fatalf("bin entries = %v, %v", bin, err)
	}
	if got := rootedBody(t, root, filepath.Join(".boxset-recycle", bin[0].Name())); got != "new bytes" {
		t.Fatalf("preserved bytes = %q, want the replaced destination", got)
	}

	// Copy mode publishes the whole payload under a distinct name.
	putRooted(t, root, "incoming/copy.mkv", "copy bytes")
	copyReq := publicationRequest(revision, "incoming/copy.mkv", "Copy (2026)/copy.mkv", "copy bytes")
	copyReq.Mode = fileplace.ModeCopy
	copied, err := svc.Publish(ctx, placer, copyReq)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Transfer == nil || copied.Transfer.Mode != "copy" {
		t.Fatalf("copy result = %+v", copied)
	}
	if got := rootedBody(t, root, "Copy (2026)/copy.mkv"); got != "copy bytes" {
		t.Fatalf("copied bytes = %q", got)
	}

	// An unavailable bin blocks the replacement and preserves both files.
	// Removing the destination first breaks its hardlink to the earlier source.
	if err := os.RemoveAll(filepath.Join(root, ".boxset-recycle")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "Movie (2026)/movie.mkv")); err != nil {
		t.Fatal(err)
	}
	putRooted(t, root, ".boxset-recycle", "not a directory")
	putRooted(t, root, "Movie (2026)/movie.mkv", "keep me")
	putRooted(t, root, "incoming/replace.mkv", "incoming")
	blocked, err := svc.Publish(ctx, placer, publicationRequest(revision, "incoming/replace.mkv", "Movie (2026)/movie.mkv", "incoming"))
	if err == nil {
		t.Fatal("unavailable bin accepted a replacement")
	}
	if blocked.State != "blocked" || len(blocked.Reasons) != 1 || blocked.Reasons[0].Code != fileplace.ReasonBinUnavailable {
		t.Fatalf("blocked = %+v, want one %q reason", blocked, fileplace.ReasonBinUnavailable)
	}
	if got := rootedBody(t, root, "Movie (2026)/movie.mkv"); got != "keep me" {
		t.Fatalf("destination changed on refusal: %q", got)
	}
	if got := rootedBody(t, root, "incoming/replace.mkv"); got != "incoming" {
		t.Fatalf("source changed on refusal: %q", got)
	}

	// A stale root revision refuses before any effect; a missing placer too.
	stale := publicationRequest(revision+1, "incoming/copy.mkv", "Stale (2026)/copy.mkv", "copy bytes")
	if _, err := svc.Publish(ctx, placer, stale); !errors.Is(err, fileplace.ErrStale) {
		t.Fatalf("stale publish error = %v, want ErrStale", err)
	}
	if _, err := svc.Publish(ctx, nil, publicationRequest(revision, "incoming/copy.mkv", "Stale (2026)/copy.mkv", "copy bytes")); !errors.Is(err, ErrPlacerUnavailable) {
		t.Fatalf("missing placer error = %v, want ErrPlacerUnavailable", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Stale (2026)/copy.mkv")); !os.IsNotExist(err) {
		t.Fatalf("refused publish created destination: %v", err)
	}

	// Restart: a fresh consumer and placer over the same root publish again.
	if err := os.Remove(filepath.Join(root, ".boxset-recycle")); err != nil {
		t.Fatal(err)
	}
	fresh := New(nil, Config{})
	again, err := fresh.Publish(ctx, fileplace.NewPlacer(reg, nil), publicationRequest(revision, "incoming/copy.mkv", "Again (2026)/copy.mkv", "copy bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if again.State != "published" || rootedBody(t, root, "Again (2026)/copy.mkv") != "copy bytes" {
		t.Fatalf("post-restart publish = %+v", again)
	}
}

// TestM07SourceCopyJournalConsumer proves the files consumer reads the SAME
// install-owned source-copy journal record only through install.Dispatch:
// the material record survives a codec round-trip unchanged, each phase is
// independent, legacy-field and misdispatch refusals hold, and the legacy
// restore record still dispatches untouched. No second journal or store.
func TestM07SourceCopyJournalConsumer(t *testing.T) {
	record := install.Recovery{Kind: install.JournalKindSourceCopy, SourceCopy: &install.SourceCopyRecovery{
		OperationID: "op-m07", Phase: install.SourceCopyPhasePublish, BoundaryID: "files001.source_copy.publish",
		OldDigest: strings.Repeat("a", 64), NewDigest: strings.Repeat("b", 64), Holders: []string{"holder-m07"},
	}}
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	var read install.Recovery
	if err := json.Unmarshal(body, &read); err != nil {
		t.Fatal(err)
	}
	kind, err := install.Dispatch(read)
	if err != nil || kind != install.JournalKindSourceCopy {
		t.Fatalf("consumer dispatch = %q, %v", kind, err)
	}
	if read.KindOf() != install.JournalKindSourceCopy || read.SourceCopy == nil ||
		read.SourceCopy.OperationID != "op-m07" || read.SourceCopy.Phase != install.SourceCopyPhasePublish ||
		read.SourceCopy.OldDigest != record.SourceCopy.OldDigest || read.SourceCopy.NewDigest != record.SourceCopy.NewDigest ||
		len(read.SourceCopy.Holders) != 1 || read.SourceCopy.Holders[0] != "holder-m07" {
		t.Fatalf("round-tripped record = %+v", read.SourceCopy)
	}
	if read.Phase != "" || read.SnapshotSHA256 != "" || read.RecoveryPath != "" || read.RecoverySHA256 != "" {
		t.Fatal("a source-copy record supplied legacy replacement fields")
	}

	// Every phase dispatches independently; dispatch does not mutate its input.
	for _, phase := range []string{install.SourceCopyPhaseClassify, install.SourceCopyPhaseProject, install.SourceCopyPhaseValidate, install.SourceCopyPhasePublish, install.SourceCopyPhaseRetire} {
		arm := install.SourceCopyRecovery{OperationID: "op-" + phase, Phase: phase, BoundaryID: "files001.source_copy." + phase}
		if _, err := install.Dispatch(install.Recovery{Kind: install.JournalKindSourceCopy, SourceCopy: &arm}); err != nil {
			t.Fatalf("phase %q dispatch = %v", phase, err)
		}
		if arm.OperationID != "op-"+phase {
			t.Fatalf("dispatch mutated phase %q record", phase)
		}
	}

	// Refusals: legacy fields on a source-copy record, a bad phase, an absent
	// kind carrying the arm, and an unknown kind are all refused.
	withLegacy := read
	withLegacy.Phase = install.PhaseBeforeReplace
	if _, err := install.Dispatch(withLegacy); !errors.Is(err, install.ErrJournalKind) {
		t.Fatalf("source-copy with legacy phase = %v, want ErrJournalKind", err)
	}
	badPhase := install.SourceCopyRecovery{OperationID: "op", Phase: "done", BoundaryID: "b"}
	if err := badPhase.Validate(); !errors.Is(err, install.ErrJournalInvalid) {
		t.Fatalf("bad phase = %v, want ErrJournalInvalid", err)
	}
	if _, err := install.Dispatch(install.Recovery{SourceCopy: &install.SourceCopyRecovery{OperationID: "op", Phase: install.SourceCopyPhaseProject, BoundaryID: "b"}}); !errors.Is(err, install.ErrJournalKind) {
		t.Fatalf("absent kind with arm = %v, want ErrJournalKind", err)
	}
	if _, err := install.Dispatch(install.Recovery{Kind: "other"}); !errors.Is(err, install.ErrJournalKind) {
		t.Fatalf("unknown kind = %v, want ErrJournalKind", err)
	}

	// Legacy restore journal unchanged: it still dispatches as legacy.
	legacy := install.Recovery{Phase: install.PhaseBeforeReplace, SnapshotSHA256: strings.Repeat("c", 64), Epoch: 1}
	if kind, err := install.Dispatch(legacy); err != nil || kind != install.JournalKindLegacy {
		t.Fatalf("legacy dispatch = %q, %v", kind, err)
	}
}
