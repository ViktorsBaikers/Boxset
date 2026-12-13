package queue

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

func mappingWrite(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func mappingRegister(t *testing.T, reg *fileplace.Registry, id, path string) {
	t.Helper()
	if err := reg.Register(fileplace.RootID(id), path); err != nil {
		t.Fatal(err)
	}
}

func mappingReason(t *testing.T, d MappingDecision) string {
	t.Helper()
	if len(d.Reasons) != 1 {
		t.Fatalf("decision = %+v, want exactly one reason", d)
	}
	return d.Reasons[0].Code
}

func mappingRequest() MappingRequest {
	return MappingRequest{
		RemotePrefix: "/downloads", RemotePath: "/downloads/incoming/Dune.mkv",
		SourceRoot: "downloads", DestinationRoot: "downloads",
		DestinationPath: "Library/Dune.mkv",
	}
}

// TestMapping proves a claimed remote prefix becomes transfer authority only
// through real rooted identity, revision, alias and capacity checks, and
// that the verified decision drives an actual placement.
func TestMapping(t *testing.T) {
	ctx := t.Context()
	srcDir := t.TempDir()
	mappingWrite(t, srcDir, "incoming/Dune.mkv", "new bytes")
	reg := fileplace.NewRegistry()
	mappingRegister(t, reg, "downloads", srcDir)

	// A suggestion shapes the relative path but authorizes nothing.
	sug := SuggestMapping(mappingRequest())
	if sug.State != MappingSuggested || sug.RelativePath != "incoming/Dune.mkv" || sug.Transferable() {
		t.Fatalf("suggestion = %+v", sug)
	}
	if got := SuggestMapping(MappingRequest{
		RemotePrefix: "/downloads", RemotePath: "/downloads/../etc/passwd",
		SourceRoot: "downloads", DestinationRoot: "downloads", DestinationPath: "x/y.mkv",
	}); got.State != MappingInvalid {
		t.Fatalf("escape suggestion = %+v, want invalid", got)
	}
	if got := SuggestMapping(MappingRequest{
		RemotePrefix: "/downloads", RemotePath: "/elsewhere/Dune.mkv",
		SourceRoot: "downloads", DestinationRoot: "downloads", DestinationPath: "x/y.mkv",
	}); got.State != MappingInvalid {
		t.Fatalf("outside-prefix suggestion = %+v, want invalid", got)
	}

	// Real verification over the opened root, then a real placement.
	verified, err := VerifyMapping(ctx, reg, mappingRequest())
	if err != nil {
		t.Fatal(err)
	}
	if !verified.Verified() || !verified.Transferable() || verified.SourceIdentity.SizeBytes != 9 ||
		verified.DatabaseHeadroom != "unverified" {
		t.Fatalf("verified = %+v reasons=%v", verified, verified.Reasons)
	}
	placer := fileplace.NewPlacer(reg, nil)
	placed, err := placer.Place(ctx, fileplace.Request{
		OperationID: 1, WorkKind: fileplace.WorkImport,
		Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         verified.Source,
		Destination:    verified.Destination,
		SourceIdentity: verified.SourceIdentity,
		Mode:           verified.Mode, CanMoveFiles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.State != "published" || placed.Transfer == nil || placed.Transfer.Mode != verified.Mode {
		t.Fatalf("placed = %+v mode=%q", placed, verified.Mode)
	}
	body, err := os.ReadFile(filepath.Join(srcDir, "Library/Dune.mkv"))
	if err != nil || string(body) != "new bytes" {
		t.Fatalf("destination body = %q err=%v", body, err)
	}

	// An existing destination's preserved bytes join the capacity oracle.
	mappingWrite(t, srcDir, "Library/Existing.mkv", "old bytes!")
	existingReq := mappingRequest()
	existingReq.DestinationPath = "Library/Existing.mkv"
	existing, err := VerifyMapping(ctx, reg, existingReq)
	if err != nil || !existing.Verified() {
		t.Fatalf("existing = %+v err=%v", existing, err)
	}
	want := fileplace.RequiredSpace(existing.Mode, 9, existing.Mode == fileplace.ModeHardlink) + int64(len("old bytes!"))
	if existing.RequiredBytes != want {
		t.Fatalf("required = %d, want oracle %d", existing.RequiredBytes, want)
	}

	// A remote-client custody claim has no qualified producer: held, never
	// promoted by the prefix, even though the rooted file exists.
	custodyReq := mappingRequest()
	custodyReq.ClientID = "cinema"
	custody, err := VerifyMapping(ctx, reg, custodyReq)
	if err != nil || custody.State != MappingUnavailable || mappingReason(t, custody) != "custody_unavailable" {
		t.Fatalf("custody = %+v err=%v", custody, err)
	}

	// Cross-root mapping verifies as a copy priced by the placer's oracle,
	// but the same-root placer cannot execute it yet.
	dstDir := t.TempDir()
	mappingRegister(t, reg, "library", dstDir)
	crossReq := mappingRequest()
	crossReq.DestinationRoot = "library"
	cross, err := VerifyMapping(ctx, reg, crossReq)
	if err != nil || !cross.Verified() || cross.Mode != fileplace.ModeCopy || cross.Transferable() {
		t.Fatalf("cross = %+v err=%v", cross, err)
	}
	if cross.RequiredBytes != fileplace.RequiredSpace(fileplace.ModeCopy, 9, false) {
		t.Fatalf("cross required = %d", cross.RequiredBytes)
	}

	// Two ids naming one physical directory, and nested roots, conflict.
	mappingRegister(t, reg, "alias", srcDir)
	aliasReq := mappingRequest()
	aliasReq.DestinationRoot = "alias"
	alias, err := VerifyMapping(ctx, reg, aliasReq)
	if err != nil || alias.State != MappingConflict || mappingReason(t, alias) != "aliased_roots" {
		t.Fatalf("alias = %+v err=%v", alias, err)
	}
	nestedDir := filepath.Join(srcDir, "nested")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mappingRegister(t, reg, "nested", nestedDir)
	nestedReq := mappingRequest()
	nestedReq.DestinationRoot = "nested"
	nested, err := VerifyMapping(ctx, reg, nestedReq)
	if err != nil || nested.State != MappingConflict || mappingReason(t, nested) != "nested_roots" {
		t.Fatalf("nested = %+v err=%v", nested, err)
	}

	// A sparse source larger than the destination's free headroom is held
	// with the oracle's exact byte count.
	spareDir := t.TempDir()
	mappingRegister(t, reg, "spare", spareDir)
	obs, err := reg.ObserveRoot(ctx, "spare")
	if err != nil {
		t.Fatal(err)
	}
	bigPath := filepath.Join(dstDir, "incoming", "Big.mkv")
	mappingWrite(t, dstDir, "incoming/Big.mkv", "x")
	if err := os.Truncate(bigPath, obs.FreeBytes+(1<<21)); err != nil {
		t.Fatal(err)
	}
	bigReq := MappingRequest{
		RemotePrefix: "/downloads", RemotePath: "/downloads/incoming/Big.mkv",
		SourceRoot: "library", DestinationRoot: "spare", DestinationPath: "Library/Big.mkv",
	}
	big, err := VerifyMapping(ctx, reg, bigReq)
	if err != nil || big.State != MappingUnavailable || mappingReason(t, big) != "space_insufficient" {
		t.Fatalf("big = %+v err=%v", big, err)
	}
	wantBytes := fileplace.RequiredSpace(fileplace.ModeCopy, obs.FreeBytes+(1<<21), false)
	if big.RequiredBytes != wantBytes || big.RequiredBytes <= big.FreeBytes {
		t.Fatalf("big required = %d free = %d, want oracle %d", big.RequiredBytes, big.FreeBytes, wantBytes)
	}

	// Source bytes changing after verification conflict on revalidation.
	mappingWrite(t, srcDir, "incoming/Dune.mkv", "changed bytes here")
	revalidated, err := RevalidateMapping(ctx, reg, verified)
	if err != nil || revalidated.State != MappingConflict || mappingReason(t, revalidated) != "identity_changed" {
		t.Fatalf("revalidated = %+v err=%v", revalidated, err)
	}

	// Re-registering the root advances its revision: the old decision is
	// stale and conflicts instead of transferring.
	mappingWrite(t, srcDir, "incoming/Dune.mkv", "new bytes")
	fresh, err := VerifyMapping(ctx, reg, mappingRequest())
	if err != nil || !fresh.Verified() {
		t.Fatalf("fresh = %+v err=%v", fresh, err)
	}
	mappingRegister(t, reg, "downloads", t.TempDir())
	stale, err := RevalidateMapping(ctx, reg, fresh)
	if err != nil || stale.State != MappingConflict || mappingReason(t, stale) != "root_changed" {
		t.Fatalf("stale = %+v err=%v", stale, err)
	}

	// A read-only source root still verifies for a copy-out placement; only
	// the destination must be writable.
	roDir := t.TempDir()
	mappingWrite(t, roDir, "incoming/Ro.mkv", "ro bytes")
	mappingRegister(t, reg, "readonly", roDir)
	if err := os.Chmod(roDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(roDir, 0o755) })
	ro, err := VerifyMapping(ctx, reg, MappingRequest{
		RemotePrefix: "/ro", RemotePath: "/ro/incoming/Ro.mkv",
		SourceRoot: "readonly", DestinationRoot: "library", DestinationPath: "Library/Ro.mkv",
	})
	if err != nil || !ro.Verified() || ro.Mode != fileplace.ModeCopy {
		t.Fatalf("read-only source = %+v err=%v, want verified copy", ro, err)
	}

	// An inaccessible root holds only its own mapping; the unrelated
	// library mapping still verifies against its known inventory.
	goneDir := t.TempDir()
	mappingRegister(t, reg, "gone", goneDir)
	if err := os.RemoveAll(goneDir); err != nil {
		t.Fatal(err)
	}
	goneReq := MappingRequest{
		RemotePrefix: "/gone", RemotePath: "/gone/incoming/X.mkv",
		SourceRoot: "gone", DestinationRoot: "gone", DestinationPath: "Library/X.mkv",
	}
	gone, err := VerifyMapping(ctx, reg, goneReq)
	if err != nil || gone.State != MappingUnavailable || mappingReason(t, gone) != "source_root_unavailable" {
		t.Fatalf("gone = %+v err=%v", gone, err)
	}
	if _, err := os.Stat(filepath.Join(dstDir, "incoming/Big.mkv")); err != nil {
		t.Fatalf("unrelated inventory lost: %v", err)
	}
	still, err := VerifyMapping(ctx, reg, MappingRequest{
		RemotePrefix: "/lib", RemotePath: "/lib/incoming/Big.mkv",
		SourceRoot: "library", DestinationRoot: "library", DestinationPath: "Library/Big.mkv",
	})
	if err != nil || !still.Verified() {
		t.Fatalf("unrelated = %+v err=%v, want verified against intact inventory", still, err)
	}
}

// TestMappingD06 pins the mapping vocabulary the lifecycle D06 fixture
// selects and runs one verified plus one custody-held cycle.
func TestMappingD06(t *testing.T) {
	if MappingSuggested != "suggested" || MappingVerified != "verified" ||
		MappingConflict != "conflict" || MappingUnavailable != "unavailable" || MappingInvalid != "invalid" {
		t.Fatal("mapping state vocabulary drifted")
	}
	reg := fileplace.NewRegistry()
	dir := t.TempDir()
	mappingRegister(t, reg, "downloads", dir)
	mappingWrite(t, dir, "incoming/Dune.mkv", "new bytes")
	d, err := VerifyMapping(t.Context(), reg, mappingRequest())
	if err != nil || !d.Verified() || d.DatabaseHeadroom != "unverified" {
		t.Fatalf("D06 verified = %+v err=%v", d, err)
	}
	req := mappingRequest()
	req.ClientID = "cinema"
	held, err := VerifyMapping(t.Context(), reg, req)
	if err != nil || held.State != MappingUnavailable || mappingReason(t, held) != "custody_unavailable" {
		t.Fatalf("D06 custody = %+v err=%v", held, err)
	}
}
