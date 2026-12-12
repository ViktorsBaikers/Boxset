package fileplace

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func testRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	root := t.TempDir()
	reg := NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	return reg, root
}

func writeFile(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, root, relative string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(root, relative))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestRoot proves the real root probe: available, writable, same-filesystem bin
// and a positive free-space fact.
func TestRoot(t *testing.T) {
	reg, _ := testRegistry(t)
	obs, err := reg.ObserveRoot(t.Context(), "media")
	if err != nil {
		t.Fatal(err)
	}
	if obs.State != "available" || !obs.Writable || obs.Revision <= 0 {
		t.Fatalf("observation = %+v", obs)
	}
	if obs.Case == "unknown" || obs.Hardlink == "unknown" || obs.BinRename == "unknown" {
		t.Fatalf("semantics unknown: %+v", obs)
	}
	if obs.FreeBytes <= 0 {
		t.Fatalf("free bytes = %d", obs.FreeBytes)
	}
	if err := reg.Register("media", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(t.Context(), "missing"); err == nil {
		t.Fatal("unknown root observed")
	}
}

// TestPlace proves bin-first preservation, no-overwrite collision handling,
// hardlink and copy modes and the untouched source on refusal.
func TestPlace(t *testing.T) {
	reg, root := testRegistry(t)
	placer := NewPlacer(reg, nil)
	writeFile(t, root, "incoming/movie.mkv", "new bytes")
	req := Request{
		OperationID: 1, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/movie.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/movie.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 9},
		Mode:           ModeAuto, CanMoveFiles: true,
	}
	result, err := placer.Place(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "published" || result.Transfer == nil || result.Transfer.Mode != "hardlink" {
		t.Fatalf("hardlink result = %+v", result)
	}
	if got := readFile(t, root, "Movie (2026)/movie.mkv"); got != "new bytes" {
		t.Fatalf("destination bytes = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "incoming/movie.mkv")); err != nil {
		t.Fatalf("import source removed: %v", err)
	}

	// A replacement preserves the old destination before publishing the new one.
	writeFile(t, root, "incoming/replace.mkv", "replacement")
	writeFile(t, root, "Movie (2026)/movie.mkv", "old bytes")
	req.Source.RelativePath = "incoming/replace.mkv"
	req.SourceIdentity = FileIdentity{SizeBytes: 11}
	if _, err := placer.Place(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, root, "Movie (2026)/movie.mkv"); got != "replacement" {
		t.Fatalf("replacement bytes = %q", got)
	}
	bin, err := os.ReadDir(filepath.Join(root, ".boxset-recycle"))
	if err != nil || len(bin) != 1 {
		t.Fatalf("bin entries = %v, %v", bin, err)
	}
	if got := readFile(t, root, filepath.Join(".boxset-recycle", bin[0].Name())); got != "old bytes" {
		t.Fatalf("preserved bytes = %q", got)
	}

	// A copy mode keeps a distinct inode and writes the whole payload.
	writeFile(t, root, "incoming/copy.mkv", "copy bytes")
	copyReq := req
	copyReq.Source.RelativePath = "incoming/copy.mkv"
	copyReq.Destination.RelativePath = "Copy (2026)/copy.mkv"
	copyReq.SourceIdentity = FileIdentity{SizeBytes: 10}
	copyReq.Mode = ModeCopy
	copied, err := placer.Place(t.Context(), copyReq)
	if err != nil {
		t.Fatal(err)
	}
	if copied.Transfer == nil || copied.Transfer.Mode != "copy" {
		t.Fatalf("copy result = %+v", copied)
	}
	if got := readFile(t, root, "Copy (2026)/copy.mkv"); got != "copy bytes" {
		t.Fatalf("copy bytes = %q", got)
	}

	// An unavailable bin blocks destruction and leaves both files untouched.
	if err := os.RemoveAll(filepath.Join(root, ".boxset-recycle")); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "Movie (2026)/movie.mkv")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, ".boxset-recycle", "not a directory")
	writeFile(t, root, "Movie (2026)/movie.mkv", "keep me")
	writeFile(t, root, "incoming/replace.mkv", "incoming")
	req.SourceIdentity = FileIdentity{SizeBytes: 8}
	blocked, err := placer.Place(t.Context(), req)
	if err == nil {
		t.Fatal("full bin accepted")
	}
	if blocked.State != "blocked" {
		t.Fatalf("blocked state = %q", blocked.State)
	}
	if len(blocked.Reasons) != 1 || blocked.Reasons[0].Code != ReasonBinUnavailable {
		t.Fatalf("blocked reasons = %+v, want one %q", blocked.Reasons, ReasonBinUnavailable)
	}
	if got := readFile(t, root, "Movie (2026)/movie.mkv"); got != "keep me" {
		t.Fatalf("destination changed on refusal: %q", got)
	}
	if got := readFile(t, root, "incoming/replace.mkv"); got != "incoming" {
		t.Fatalf("source changed on refusal: %q", got)
	}
}

// TestPlaceCrossDevice proves the copy fallback publishes preserved bytes
// when source and destination sit on different devices. Place requires one
// shared root, so the root is "/" — the one directory spanning both device
// sets: the source temp dir lives on /dev/shm (tmpfs) and the destination
// temp dir on the test filesystem. A probe of "/" cannot write its probe
// files as an unprivileged user, so the supported-hardlink observation a
// writable spanning root would cache is seeded; the link then fails EXDEV
// and the copy fallback must publish.
func TestPlaceCrossDevice(t *testing.T) {
	srcRoot, err := os.MkdirTemp("/dev/shm", "boxset-exdev-*")
	if err != nil {
		t.Skipf("cross-device source unavailable: cannot create temp dir in /dev/shm: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(srcRoot) })
	dstRoot := t.TempDir()
	devOf := func(path string) uint64 {
		t.Helper()
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(resolved)
		if err != nil {
			t.Fatal(err)
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			t.Fatal("stat has no syscall identity")
		}
		return uint64(st.Dev)
	}
	if devOf(srcRoot) == devOf(dstRoot) {
		t.Fatalf("source %s and destination %s share st_dev %d; cross-device proof needs distinct devices", srcRoot, dstRoot, devOf(srcRoot))
	}
	reg := NewRegistry()
	// Register refuses "/" as not a usable directory, so the spanning root
	// is injected through the registry maps this in-package test owns.
	reg.paths["media"] = "/"
	reg.revisions["media"] = 1
	reg.observations["media"] = RootObservation{ID: "media", Revision: 1, State: "available",
		Case: "sensitive", Normalize: "none", Hardlink: "supported", BinRename: "same_filesystem",
		InodeStable: true, Writable: true}
	writeFile(t, srcRoot, "incoming/movie.mkv", "cross device bytes")
	srcRel, err := filepath.Rel("/", filepath.Join(srcRoot, "incoming/movie.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	dstRel, err := filepath.Rel("/", filepath.Join(dstRoot, "Movie (2026)/movie.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	result, err := NewPlacer(reg, nil).Place(t.Context(), Request{
		OperationID: 41, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: filepath.ToSlash(srcRel)},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: filepath.ToSlash(dstRel)},
		SourceIdentity: FileIdentity{SizeBytes: 18},
		Mode:           ModeAuto, CanMoveFiles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "published" || result.Transfer == nil || result.Transfer.Mode != "copy" {
		t.Fatalf("cross-device result = %+v transfers %+v, want published copy fallback", result, result.Transfer)
	}
	if got := readFile(t, dstRoot, "Movie (2026)/movie.mkv"); got != "cross device bytes" {
		t.Fatalf("destination bytes = %q", got)
	}
	if got := readFile(t, srcRoot, "incoming/movie.mkv"); got != "cross device bytes" {
		t.Fatalf("source bytes = %q, want import source preserved", got)
	}

	// Rename-mode EXDEV fallthrough: a same-root rename whose link crosses
	// devices falls through to the copy publish and removes the source.
	t.Run("rename cross device", func(t *testing.T) {
		writeFile(t, srcRoot, "incoming/rename.mkv", "rename cross bytes")
		renameSrc, err := filepath.Rel("/", filepath.Join(srcRoot, "incoming/rename.mkv"))
		if err != nil {
			t.Fatal(err)
		}
		renameDst, err := filepath.Rel("/", filepath.Join(dstRoot, "Renamed (2026)/rename.mkv"))
		if err != nil {
			t.Fatal(err)
		}
		fileID := int64(7)
		renamed, err := NewPlacer(reg, nil).Place(t.Context(), Request{
			OperationID: 42, WorkKind: WorkRename, FileID: &fileID,
			Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: filepath.ToSlash(renameSrc)},
			Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: filepath.ToSlash(renameDst)},
			SourceIdentity: FileIdentity{SizeBytes: 18},
			Mode:           ModeAuto, CanMoveFiles: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if renamed.State != "published" || renamed.Transfer == nil || renamed.Transfer.Mode != "copy" {
			t.Fatalf("rename cross-device result = %+v transfers %+v, want published copy", renamed, renamed.Transfer)
		}
		if got := readFile(t, dstRoot, "Renamed (2026)/rename.mkv"); got != "rename cross bytes" {
			t.Fatalf("renamed destination bytes = %q", got)
		}
		if _, err := os.Stat(filepath.Join(srcRoot, "incoming/rename.mkv")); !os.IsNotExist(err) {
			t.Fatalf("rename source still exists: %v", err)
		}
	})

	// A colliding destination is preserved in the bin before publishing, so
	// deleting the preserve path reds the bin-bytes assertions below.
	t.Run("preserve collision", func(t *testing.T) {
		reg2, root2 := testRegistry(t)
		writeFile(t, root2, "incoming/replace2.mkv", "new collision bytes")
		writeFile(t, root2, "Collision (2026)/movie.mkv", "old collision bytes")
		collided, err := NewPlacer(reg2, nil).Place(t.Context(), Request{
			OperationID: 43, WorkKind: WorkImport,
			Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
			Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/replace2.mkv"},
			Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Collision (2026)/movie.mkv"},
			SourceIdentity: FileIdentity{SizeBytes: 19},
			Mode:           ModeAuto, CanMoveFiles: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if collided.State != "published" || len(collided.BinEntries) != 1 {
			t.Fatalf("collision result = %+v, want published with one bin entry", collided)
		}
		if got := readFile(t, root2, collided.BinEntries[0].RelativePath); got != "old collision bytes" {
			t.Fatalf("preserved bin bytes = %q, want old destination bytes", got)
		}
		if got := readFile(t, root2, "Collision (2026)/movie.mkv"); got != "new collision bytes" {
			t.Fatalf("collision destination bytes = %q", got)
		}
		if got := readFile(t, root2, "incoming/replace2.mkv"); got != "new collision bytes" {
			t.Fatalf("collision source bytes = %q, want source preserved", got)
		}
	})

	// Cross-device preserve: the bin sits at the spanning root ("/"), so
	// renaming a destination on the test filesystem into it crosses devices
	// and must copy+flush+remove. Only environments that can create the
	// root bin dir (the dev container runs as root) can run this leg.
	t.Run("preserve cross device", func(t *testing.T) {
		if err := os.Mkdir("/.boxset-recycle", 0o700); err != nil && !os.IsExist(err) {
			t.Skipf("root bin dir not creatable unprivileged: %v", err)
		} else if err == nil {
			t.Cleanup(func() { _ = os.RemoveAll("/.boxset-recycle") })
		}
		writeFile(t, dstRoot, "Preserve (2026)/movie.mkv", "old preserved bytes")
		writeFile(t, srcRoot, "incoming/preserve.mkv", "new preserved bytes")
		preserveSrc, err := filepath.Rel("/", filepath.Join(srcRoot, "incoming/preserve.mkv"))
		if err != nil {
			t.Fatal(err)
		}
		preserveDst, err := filepath.Rel("/", filepath.Join(dstRoot, "Preserve (2026)/movie.mkv"))
		if err != nil {
			t.Fatal(err)
		}
		preservedx, err := NewPlacer(reg, nil).Place(t.Context(), Request{
			OperationID: 44, WorkKind: WorkImport,
			Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
			Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: filepath.ToSlash(preserveSrc)},
			Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: filepath.ToSlash(preserveDst)},
			SourceIdentity: FileIdentity{SizeBytes: 19},
			Mode:           ModeAuto, CanMoveFiles: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if preservedx.State != "published" || preservedx.Transfer == nil || preservedx.Transfer.Mode != "copy" || len(preservedx.BinEntries) != 1 {
			t.Fatalf("preserve cross-device result = %+v transfers %+v, want published copy with one bin entry", preservedx, preservedx.Transfer)
		}
		binPath := filepath.Join("/", preservedx.BinEntries[0].RelativePath)
		body, err := os.ReadFile(binPath)
		if err != nil {
			t.Fatal(err)
		}
		if string(body) != "old preserved bytes" {
			t.Fatalf("cross-device bin bytes = %q, want old destination bytes", body)
		}
		if preservedx.BinEntries[0].OriginalPath != filepath.ToSlash(preserveDst) {
			t.Fatalf("bin original path = %q, want %q", preservedx.BinEntries[0].OriginalPath, preserveDst)
		}
		if got := readFile(t, dstRoot, "Preserve (2026)/movie.mkv"); got != "new preserved bytes" {
			t.Fatalf("preserve destination bytes = %q", got)
		}
		if got := readFile(t, srcRoot, "incoming/preserve.mkv"); got != "new preserved bytes" {
			t.Fatalf("preserve source bytes = %q, want source preserved", got)
		}
	})
}

// TestPlaceRename proves a same-root rename verifies the moved destination, not
// the vanished source, and leaves no source behind.
func TestPlaceRename(t *testing.T) {
	reg, root := testRegistry(t)
	placer := NewPlacer(reg, nil)
	writeFile(t, root, "Movie (2026)/Old.mkv", "rename bytes")
	fileID := int64(1)
	result, err := placer.Place(t.Context(), Request{
		OperationID: 21, WorkKind: WorkRename, FileID: &fileID,
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/Old.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/New.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 12},
		Mode:           ModeAuto, CanMoveFiles: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.State != "published" || result.Transfer == nil || result.Transfer.Mode != "rename" {
		t.Fatalf("rename result = %+v", result)
	}
	if got := readFile(t, root, "Movie (2026)/New.mkv"); got != "rename bytes" {
		t.Fatalf("destination bytes = %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "Movie (2026)/Old.mkv")); !os.IsNotExist(err) {
		t.Fatalf("source still exists: %v", err)
	}
}

// TestPlaceOperationOrdinalBase proves two placements under one operation keep
// distinct step ordinals instead of colliding on the first one.
func TestPlaceOperationOrdinalBase(t *testing.T) {
	reg, root := testRegistry(t)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, root)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placer := NewPlacer(reg, db)
	for _, name := range []string{"a.mkv", "b.mkv"} {
		writeFile(t, root, "in/"+name, "bytes")
		if _, err := placer.Place(t.Context(), Request{
			OperationID: 30, WorkKind: WorkImport,
			Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
			Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "in/" + name},
			Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Out/" + name},
			SourceIdentity: FileIdentity{SizeBytes: 5}, Mode: ModeCopy,
		}); err != nil {
			t.Fatalf("place %s: %v", name, err)
		}
	}
	var steps int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fileplace_effect_step WHERE operation_id = 30`).Scan(&steps)
	}); err != nil {
		t.Fatal(err)
	}
	if steps != 2 {
		t.Fatalf("step rows = %d, want 2", steps)
	}
}

// TestPlaceIntentBeforeBinRename proves the accepted preserve step records the
// original path before the bin rename, so a crash leaves it recoverable.
func TestPlaceIntentBeforeBinRename(t *testing.T) {
	reg, root := testRegistry(t)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, root)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placer := NewPlacer(reg, db)
	writeFile(t, root, "Movie (2026)/Movie.mkv", "old bytes")
	before := FileIdentity{Root: "media", Relative: "Movie (2026)/Movie.mkv", SizeBytes: 9, SHA256: sha256Hex("old bytes")}
	openRoot, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = openRoot.Close() }()
	name, err := plannedBin(openRoot, "Movie (2026)/Movie.mkv", placer.Now())
	if err != nil {
		t.Fatal(err)
	}
	plan := &preservationPlan{dst: "Movie (2026)/Movie.mkv", name: name, digest: before.SHA256, size: before.SizeBytes}
	req := Request{OperationID: 31, WorkKind: WorkRename, FileID: new(int64),
		Source:      PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/Old.mkv"},
		Destination: PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/Movie.mkv"}}
	steps, err := placer.intent(t.Context(), req, before, plan)
	if err != nil {
		t.Fatal(err)
	}
	if steps.preserve == 0 || steps.publish == 0 {
		t.Fatalf("intent steps = %+v", steps)
	}
	if _, err := placer.preserve(openRoot, req, *plan); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, root, name); got != "old bytes" {
		t.Fatalf("bin bytes = %q", got)
	}
	// No record ran: the accepted preserve step still names the original path
	// and where it went.
	var state, source, destination string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state, source_path, destination_path
			FROM fileplace_effect_step WHERE id = ?`, steps.preserve).Scan(&state, &source, &destination)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "accepted" || source != plan.dst || destination != plan.name {
		t.Fatalf("preserve intent = %s %q -> %q", state, source, destination)
	}
}

// TestPublicationReceipt proves the committed receipt row and the required
// operation identity; a nil store claims no receipt.
func TestPublicationReceipt(t *testing.T) {
	reg, root := testRegistry(t)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	placer := NewPlacer(reg, db)
	writeFile(t, root, "incoming/a.mkv", "bytes")
	result, err := placer.Place(t.Context(), Request{
		OperationID: 7, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/a.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "A (2026)/a.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 5}, Mode: ModeCopy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Publication == nil || result.Publication.ID <= 0 {
		t.Fatalf("receipt = %+v", result.Publication)
	}
	var mode string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT transfer_mode FROM fileplace_publication_receipt WHERE id = ?`, result.Publication.ID).Scan(&mode)
	}); err != nil {
		t.Fatal(err)
	}
	if mode != "copy" {
		t.Fatalf("stored mode = %q", mode)
	}
}

// TestNamingDestination proves the production renderer composes an actual rooted
// destination and the physical publication retains the source extension once.
func TestNamingDestination(t *testing.T) {
	reg, root := testRegistry(t)
	writeFile(t, root, "incoming/source.MKV", "media")
	cfg := naming.DefaultConfig()
	year := int32(2026)
	in := naming.MovieInput{
		NamingLanguage: "en",
		Title:          metadata.Fact[string]{State: metadata.FactKnown, Value: "ABCDEFGHIJ"},
		Year:           metadata.Fact[int32]{State: metadata.FactKnown, Value: year},
		Quality:        metadata.Fact[parse.Quality]{State: metadata.FactKnown, Value: parse.Quality{Code: "webdl-1080p", Revision: parse.Revision{Version: 1}}},
	}
	tpl, err := naming.CompileMovie(naming.MovieFile, "{Movie Title:4} ({Release Year}) {Quality Full}")
	if err != nil {
		t.Fatal(err)
	}
	rendered, err := tpl.Render(in)
	if err != nil {
		t.Fatal(err)
	}
	if rendered.Component != "A... (2026) webdl-1080p" {
		t.Fatalf("component = %q", rendered.Component)
	}
	if _, err := reg.ObserveRoot(t.Context(), "media"); err != nil {
		t.Fatal(err)
	}
	destination, err := reg.ResolveMovieDestination(t.Context(), "media", 1, "ABCDEFGHIJ (2026)", rendered.Component+".MKV", cfg.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if destination.RelativePath != "ABCDEFGHIJ (2026)/A... (2026) webdl-1080p.MKV" {
		t.Fatalf("destination = %q", destination.RelativePath)
	}
	if _, err := reg.ResolveMovieDestination(t.Context(), "media", 9, "ABCDEFGHIJ (2026)", "A.MKV", cfg.Revision); err == nil {
		t.Fatal("stale root revision accepted")
	}
	if _, err := reg.ResolveMovieDestination(t.Context(), "media", 1, "..", "A.MKV", cfg.Revision); err == nil {
		t.Fatal("traversal accepted")
	}
	for _, name := range []string{"A", "A.iso", "A.mkv.exe", "sub/A.mkv", "A/../B.mkv"} {
		if _, err := reg.ResolveMovieDestination(t.Context(), "media", 1, "ABCDEFGHIJ (2026)", name, cfg.Revision); err == nil {
			t.Fatalf("unsupported file name %q accepted", name)
		}
	}
	if _, err := reg.ResolveMovieDestination(t.Context(), "media", 1, "ABCDEFGHIJ (2026)", "A.EXE", cfg.Revision); err == nil {
		t.Fatal("unsupported extension accepted")
	}
}

// testObservation installs one reported root probe, as ObserveRoot would after
// it read a real filesystem with those semantics.
func testObservation(t *testing.T, reg *Registry, obs RootObservation) {
	t.Helper()
	obs.ID, obs.Revision = "media", 1
	if obs.State == "" {
		obs.State = "available"
	}
	reg.mu.Lock()
	reg.observations["media"] = obs
	reg.mu.Unlock()
}

func sha256Hex(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// TestPlaceRootSemantics proves the reported root semantics drive placement: a
// case-only or NFD/NFC-only rename is the same file and is never binned, while
// an inode change on a stable root is re-probed and an unchanged reading on an
// unstable root is not.
func TestPlaceRootSemantics(t *testing.T) {
	t.Run("case-only rename never bins its source", func(t *testing.T) {
		reg, root := testRegistry(t)
		placer := NewPlacer(reg, nil)
		writeFile(t, root, "Movie (2026)/Film.mkv", "bytes")
		testObservation(t, reg, RootObservation{Case: "insensitive", Normalize: "none", InodeStable: true})
		fileID := int64(3)
		result, err := placer.Place(t.Context(), Request{
			OperationID: 2, WorkKind: WorkRename, FileID: &fileID,
			Source:      PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/Film.mkv"},
			Destination: PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/FILM.mkv"},
			Mode:        ModeAuto, CanMoveFiles: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Transfer == nil || result.Transfer.Mode != "already_in_place" {
			t.Fatalf("transfer = %+v", result.Transfer)
		}
		if got := readFile(t, root, "Movie (2026)/Film.mkv"); got != "bytes" {
			t.Fatalf("source bytes = %q", got)
		}
		if entries, err := os.ReadDir(filepath.Join(root, ".boxset-recycle")); err == nil && len(entries) != 0 {
			t.Fatalf("bin entries = %v", entries)
		}
		entries, err := os.ReadDir(filepath.Join(root, "Movie (2026)"))
		if err != nil || len(entries) != 1 {
			t.Fatalf("folder entries = %v, %v", entries, err)
		}
	})

	t.Run("NFD source matches NFC destination", func(t *testing.T) {
		reg, root := testRegistry(t)
		placer := NewPlacer(reg, nil)
		decomposed := "Cafe\u0301 (2026)/Cafe\u0301.mkv"
		composed := "Café (2026)/Café.mkv"
		writeFile(t, root, decomposed, "bytes")
		testObservation(t, reg, RootObservation{Case: "sensitive", Normalize: "nfd", InodeStable: true})
		fileID := int64(4)
		result, err := placer.Place(t.Context(), Request{
			OperationID: 3, WorkKind: WorkRename, FileID: &fileID,
			Source:      PathRef{RootID: "media", RootRevision: 1, RelativePath: decomposed},
			Destination: PathRef{RootID: "media", RootRevision: 1, RelativePath: composed},
			Mode:        ModeCopy,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result.Transfer == nil || result.Transfer.Mode != "already_in_place" {
			t.Fatalf("transfer = %+v", result.Transfer)
		}
		entries, err := os.ReadDir(filepath.Join(root, "Cafe\u0301 (2026)"))
		if err != nil || len(entries) != 1 {
			t.Fatalf("folder entries = %v, %v", entries, err)
		}
	})

	t.Run("inode change is ignored only when the root reports it unstable", func(t *testing.T) {
		place := func(t *testing.T, inodeStable bool) error {
			reg, root := testRegistry(t)
			placer := NewPlacer(reg, nil)
			src := "Movie (2026)/Film.mkv"
			writeFile(t, root, src, "AAAA")
			path := filepath.Join(root, src)
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			previous := identityOf(info, "media", src)
			previous.SHA256 = sha256Hex("AAAA")
			replacement := path + ".next"
			if err := os.WriteFile(replacement, []byte("BBBB"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(replacement, path); err != nil {
				t.Fatal(err)
			}
			replaced, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			next := identityOf(replaced, "media", src)
			if next.Inode == previous.Inode {
				t.Fatalf("inode unchanged after replacement: %d", next.Inode)
			}
			previous.MTimeNS = next.MTimeNS
			testObservation(t, reg, RootObservation{Case: "sensitive", Normalize: "none", InodeStable: inodeStable})
			_, err = placer.Place(t.Context(), Request{
				OperationID: 5, WorkKind: WorkImport,
				Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
				Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: src},
				Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Placed (2026)/Film.mkv"},
				SourceIdentity: previous, Mode: ModeCopy,
			})
			return err
		}
		if err := place(t, false); err != nil {
			t.Fatalf("inode-unstable unchanged reading was re-probed: %v", err)
		}
		if err := place(t, true); !errors.Is(err, ErrStale) {
			t.Fatalf("inode-stable change was not re-probed: %v", err)
		}
	})

	t.Run("a vanished root refuses instead of scanning empty", func(t *testing.T) {
		reg, root := testRegistry(t)
		placer := NewPlacer(reg, nil)
		writeFile(t, root, "Movie (2026)/Film.mkv", "bytes")
		if err := os.RemoveAll(root); err != nil {
			t.Fatal(err)
		}
		fileID := int64(6)
		_, err := placer.Place(t.Context(), Request{
			OperationID: 6, WorkKind: WorkRename, FileID: &fileID,
			Source:      PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/Film.mkv"},
			Destination: PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/Other.mkv"},
		})
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("place on a vanished root = %v", err)
		}
		files, err := reg.Scan(t.Context(), "media", 1, "Movie (2026)")
		if err == nil || files != nil {
			t.Fatalf("scan of a vanished root = %v, %v", files, err)
		}
	})
}

// TestPlaceScan proves a rescan walks the title folder itself: a nested
// addition is seen with the parent's mtime restored, an in-place overwrite
// changes the observed size, and a missing title folder is empty because the
// root is still available.
func TestPlaceScan(t *testing.T) {
	reg, root := testRegistry(t)
	folder := "Movie (2026)"
	writeFile(t, root, filepath.Join(folder, "Film.mkv"), "AAAA")
	before, err := os.Stat(filepath.Join(root, folder))
	if err != nil {
		t.Fatal(err)
	}
	files, err := reg.Scan(t.Context(), "media", 1, folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Relative != "Movie (2026)/Film.mkv" || files[0].SizeBytes != 4 {
		t.Fatalf("scan = %+v", files)
	}

	writeFile(t, root, filepath.Join(folder, "Sub", "Extra.mkv"), "BB")
	if err := os.Chtimes(filepath.Join(root, folder), before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	restored, err := os.Stat(filepath.Join(root, folder))
	if err != nil || !restored.ModTime().Equal(before.ModTime()) {
		t.Fatalf("parent mtime = %v, %v", restored, err)
	}
	files, err = reg.Scan(t.Context(), "media", 1, folder)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[1].Relative != "Movie (2026)/Sub/Extra.mkv" {
		t.Fatalf("scan after nested addition = %+v", files)
	}

	writeFile(t, root, filepath.Join(folder, "Film.mkv"), "AAAAAA")
	files, err = reg.Scan(t.Context(), "media", 1, folder)
	if err != nil {
		t.Fatal(err)
	}
	if files[0].SizeBytes != 6 {
		t.Fatalf("in-place change = %+v", files[0])
	}

	files, err = reg.Scan(t.Context(), "media", 1, "Absent (2026)")
	if err != nil || len(files) != 0 {
		t.Fatalf("missing title folder = %v, %v", files, err)
	}
	if _, err := reg.Scan(t.Context(), "media", 2, folder); !errors.Is(err, ErrStale) {
		t.Fatalf("stale revision scan = %v", err)
	}
}

// TestPlaceReadOnly proves an unreadable destination refuses with its own
// reason and leaves the source intact.
func TestPlaceReadOnly(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root may write a read-only directory")
	}
	reg, root := testRegistry(t)
	placer := NewPlacer(reg, nil)
	writeFile(t, root, "incoming/movie.mkv", "bytes")
	readonly := filepath.Join(root, "Readonly (2026)")
	if err := os.Mkdir(readonly, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(readonly, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(readonly, 0o755) })
	result, err := placer.Place(t.Context(), Request{
		OperationID: 8, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/movie.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Readonly (2026)/movie.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 5}, Mode: ModeCopy,
	})
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("read-only destination = %v", err)
	}
	if len(result.Reasons) != 1 || result.Reasons[0].Code != ReasonReadOnly {
		t.Fatalf("reasons = %+v", result.Reasons)
	}
	if got := readFile(t, root, "incoming/movie.mkv"); got != "bytes" {
		t.Fatalf("source bytes = %q", got)
	}
}

// TestPlaceHardlinkMode proves an explicit hardlink request links or refuses
// truthfully instead of copying and reporting a hardlink.
func TestPlaceHardlinkMode(t *testing.T) {
	reg, root := testRegistry(t)
	placer := NewPlacer(reg, nil)
	writeFile(t, root, "incoming/movie.mkv", "bytes")
	req := Request{
		OperationID: 11, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/movie.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Hard (2026)/movie.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 5}, Mode: ModeHardlink,
	}
	result, err := placer.Place(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if result.Transfer == nil || result.Transfer.Mode != "hardlink" {
		t.Fatalf("hardlink transfer = %+v", result.Transfer)
	}
	srcInfo, err := os.Stat(filepath.Join(root, "incoming/movie.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	dstInfo, err := os.Stat(filepath.Join(root, "Hard (2026)/movie.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(srcInfo, dstInfo) {
		t.Fatal("explicit hardlink did not link the payload")
	}

	// A root that reports no hardlink support refuses the mode instead of
	// silently copying.
	testObservation(t, reg, RootObservation{Case: "sensitive", Normalize: "none", Hardlink: "unsupported"})
	req.Destination.RelativePath = "Hard2 (2026)/movie.mkv"
	blocked, err := placer.Place(t.Context(), req)
	if err == nil {
		t.Fatal("unsupported hardlink mode accepted")
	}
	if blocked.State != "blocked" || len(blocked.Reasons) != 1 || blocked.Reasons[0].Code != ReasonUnsupported {
		t.Fatalf("unsupported result = %+v", blocked)
	}
}

// TestPlacePersistsPreservation proves the bin entry, bin receipt, preservation
// join and step rows commit with the publication receipt.
func TestPlacePersistsPreservation(t *testing.T) {
	reg, root := testRegistry(t)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_root (id, path, revision, state, created_at, updated_at)
			VALUES ('media', ?, 1, 'available', 1, 1)`, root)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placer := NewPlacer(reg, db)
	writeFile(t, root, "incoming/new.mkv", "new bytes")
	writeFile(t, root, "Movie (2026)/movie.mkv", "old bytes")
	result, err := placer.Place(t.Context(), Request{
		OperationID: 12, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/new.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "Movie (2026)/movie.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 9}, Mode: ModeCopy,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.BinEntries) != 1 || result.BinEntries[0].ID <= 0 || result.BinEntries[0].BinEntryID <= 0 {
		t.Fatalf("bin refs = %+v", result.BinEntries)
	}
	var entries, receipts, joins, steps int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fileplace_bin_entry`).Scan(&entries); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fileplace_bin_receipt`).Scan(&receipts); err != nil {
			return err
		}
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fileplace_publication_preservation`).Scan(&joins); err != nil {
			return err
		}
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM fileplace_effect_step WHERE operation_id = 12`).Scan(&steps)
	}); err != nil {
		t.Fatal(err)
	}
	if entries != 1 || receipts != 1 || joins != 1 || steps != 2 {
		t.Fatalf("rows: entries=%d receipts=%d joins=%d steps=%d", entries, receipts, joins, steps)
	}
}

// TestPlaceRefusesStaleOperation proves the operation state CAS refuses a
// blocked or foreign operation before any file is preserved.
func TestPlaceRefusesStaleOperation(t *testing.T) {
	reg, root := testRegistry(t)
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (13, 1, 'import', 'blocked', 0, 'media', 'incoming/x.mkv', 'media', 'X (2026)/x.mkv', 1, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "incoming/x.mkv", "bytes")
	writeFile(t, root, "X (2026)/x.mkv", "keep")
	_, err = NewPlacer(reg, db).Place(t.Context(), Request{
		OperationID: 13, WorkKind: WorkImport,
		Selection:      &SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         PathRef{RootID: "media", RootRevision: 1, RelativePath: "incoming/x.mkv"},
		Destination:    PathRef{RootID: "media", RootRevision: 1, RelativePath: "X (2026)/x.mkv"},
		SourceIdentity: FileIdentity{SizeBytes: 5}, Mode: ModeCopy,
	})
	if !errors.Is(err, ErrStale) {
		t.Fatalf("blocked operation = %v", err)
	}
	if got := readFile(t, root, "X (2026)/x.mkv"); got != "keep" {
		t.Fatalf("destination changed on refusal: %q", got)
	}
}

// TestRequiredSpace fixes hardlink and copy accounting.
func TestRequiredSpace(t *testing.T) {
	if got := RequiredSpace(ModeHardlink, 1<<30, true); got != 0 {
		t.Fatalf("hardlink space = %d", got)
	}
	if got := RequiredSpace(ModeAuto, 1<<20, true); got != 0 {
		t.Fatalf("auto hardlink space = %d", got)
	}
	if got := RequiredSpace(ModeAuto, 1<<20, false); got <= 1<<20 {
		t.Fatalf("copy headroom = %d", got)
	}
	if got := RequiredSpace(ModeCopy, 1<<20, true); got <= 1<<20 {
		t.Fatalf("forced copy headroom = %d", got)
	}
}
