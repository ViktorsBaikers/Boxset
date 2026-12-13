package compat_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// importAdapter is the canonical seam in tests: it delegates to the
// real library import paths (tracked association check included)
// and counts calls so replay proofs can show completed files are
// never re-effected. failPath injects one canonical refusal.
type importAdapter struct {
	lib      *library.Library
	calls    int
	failPath string
}

func (a *importAdapter) RecordImportFile(ctx context.Context, tracked bool, f compat.ImportFile) (string, error) {
	a.calls++
	if a.failPath != "" && f.Path == a.failPath {
		return "", errors.New("synthetic canonical refusal")
	}
	rec := library.FileRecord{
		SlotID: library.SlotID(f.SlotID), RootKey: f.RootKey,
		RelativePath: f.Path, SizeBytes: f.SizeBytes,
	}
	if tracked {
		return a.lib.ImportTrackedFile(ctx, f.ClientKey, f.DownloadKey, rec)
	}
	return a.lib.ImportUntrackedFile(ctx, rec)
}

type importWorld struct {
	personaWorld
	ad      *importAdapter
	hdSlot  int64
	uhdSlot int64
}

func newImportWorld(t *testing.T) *importWorld {
	t.Helper()
	w := &importWorld{personaWorld: newPersonaWorld(t)}
	w.ad = &importAdapter{lib: w.lib}
	ctx := t.Context()
	m, err := w.lib.AddMembership(ctx, library.MembershipRequest{
		LibraryID: library.LibraryID(w.libID), MetadataID: "tmdb:603",
		Kind: "movie", Name: "Synthetic Movie A",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.SlotIDs) != 2 {
		t.Fatalf("membership slots = %v, want hd+uhd", m.SlotIDs)
	}
	w.hdSlot, w.uhdSlot = int64(m.SlotIDs[0]), int64(m.SlotIDs[1])
	if _, err := w.lib.RequestAcquisition(ctx, library.AcquisitionRequest{
		ClientID: "qbit", ReleaseKey: "Synthetic.Movie.A.2160p.WEB-DL-GRP",
		Slots: []library.SlotID{library.SlotID(w.hdSlot)},
	}); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *importWorld) count(t *testing.T, table string) int64 {
	t.Helper()
	var n int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT count(*) FROM " + table).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *importWorld) trackedFile(path string) compat.ImportFile {
	return compat.ImportFile{
		ClientKey: "qbit", DownloadKey: "Synthetic.Movie.A.2160p.WEB-DL-GRP",
		SlotID: w.hdSlot, RootKey: "movies", Path: path, SizeBytes: 4096,
	}
}

func (w *importWorld) trackedRequest(op string, files ...compat.ImportFile) compat.ImportRequest {
	return compat.ImportRequest{
		ScopeKey: "owner:movie-1080p:hd", OperationKey: op, Tracked: true, Files: files,
	}
}

func receiptFields(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("receipt %q: %v", raw, err)
	}
	return m
}

func TestCompatAC010TrackedImport(t *testing.T) {
	w := newImportWorld(t)
	f1 := w.trackedFile("Synthetic Movie A/a.mkv")
	f2 := w.trackedFile("Synthetic Movie A/a2.mkv")
	snap, err := compat.ExecuteImport(t.Context(), w.run, w.ad, w.trackedRequest("op-1", f1, f2))
	if err != nil {
		t.Fatal(err)
	}
	if snap.State != "completed" || snap.OperationID <= 0 || len(snap.Files) != 2 {
		t.Fatalf("snapshot = %+v", snap)
	}
	for i, fr := range snap.Files {
		if fr.State != "completed" || fr.ClientKey != "qbit" || fr.SlotID != w.hdSlot {
			t.Fatalf("file %d = %+v", i, fr)
		}
		rec := receiptFields(t, fr.Receipt)
		if rec["receipt"] != "movies/"+fr.Path+"@4096" || rec["downloadKey"] != f1.DownloadKey {
			t.Fatalf("file %d receipt = %v", i, rec)
		}
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("canonical file rows = %d, want 2", got)
	}
	// Durable read-back (lost-response correlation).
	back, err := compat.ReadImport(t.Context(), w.run, "owner:movie-1080p:hd", "op-1")
	if err != nil || back.OperationID != snap.OperationID || back.State != "completed" {
		t.Fatalf("readback = %+v, %v", back, err)
	}

	// Missing per-file provenance refuses before any row or effect.
	before := w.ad.calls
	bad := f1
	bad.Path, bad.DownloadKey = "Synthetic Movie A/bad.mkv", ""
	if _, err := compat.ExecuteImport(t.Context(), w.run, w.ad, w.trackedRequest("op-bad", bad)); !errors.Is(err, compat.ErrImportProvenanceMissing) {
		t.Fatalf("missing download = %v, want provenance missing", err)
	}
	if w.ad.calls != before || w.count(t, "file") != 2 || w.count(t, "compat_operation") != 1 {
		t.Fatalf("refusal leaked effects: calls %d->%d files %d ops %d", before, w.ad.calls, w.count(t, "file"), w.count(t, "compat_operation"))
	}
	// Wrong-slot tracked association: canonical refuses, the file
	// and operation record the failure, no file row, no success.
	wrong := f1
	wrong.SlotID, wrong.Path = w.uhdSlot, "Synthetic Movie A/wrong.mkv"
	if _, ferr := compat.ExecuteImport(t.Context(), w.run, w.ad, w.trackedRequest("op-wrong", wrong)); !errors.Is(ferr, compat.ErrImportFailed) {
		t.Fatalf("wrong-slot = %v, want import failed", ferr)
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("file rows = %d after canonical refusal, want 2", got)
	}
	// Unknown slot refuses before the operation row exists.
	ghost := f1
	ghost.SlotID, ghost.Path = 999999, "Synthetic Movie A/ghost.mkv"
	ops := w.count(t, "compat_operation")
	if _, err := compat.ExecuteImport(t.Context(), w.run, w.ad, w.trackedRequest("op-ghost", ghost)); !errors.Is(err, compat.ErrImportSlotUnknown) {
		t.Fatalf("unknown slot = %v, want slot unknown", err)
	}
	if got := w.count(t, "compat_operation"); got != ops {
		t.Fatalf("operation rows %d -> %d after unknown-slot refusal", ops, got)
	}
}

func TestCompatAC011UntrackedImport(t *testing.T) {
	w := newImportWorld(t)
	f := compat.ImportFile{
		SlotID: w.hdSlot, RootKey: "movies",
		Path: "Synthetic Movie A/manual.mkv", SizeBytes: 2048,
	}
	req := compat.ImportRequest{
		ScopeKey: "owner:movie-1080p:hd", OperationKey: "op-manual",
		UntrackedConfirmed: true, Files: []compat.ImportFile{f},
	}
	acqBefore, dlBefore := w.count(t, "acquisition"), w.count(t, "download_slot")
	snap, err := compat.ExecuteImport(t.Context(), w.run, w.ad, req)
	if err != nil {
		t.Fatal(err)
	}
	if snap.State != "completed" || len(snap.Files) != 1 || snap.Files[0].State != "completed" {
		t.Fatalf("snapshot = %+v", snap)
	}
	rec := receiptFields(t, snap.Files[0].Receipt)
	if rec["clientKey"] != "" || rec["downloadKey"] != "" || rec["receipt"] != "movies/Synthetic Movie A/manual.mkv@2048" {
		t.Fatalf("untracked receipt invented provenance: %v", rec)
	}
	if w.count(t, "acquisition") != acqBefore || w.count(t, "download_slot") != dlBefore {
		t.Fatalf("untracked import created acquisition/provenance rows")
	}
	if got := w.count(t, "file"); got != 1 {
		t.Fatalf("file rows = %d, want 1", got)
	}

	// Without preview confirmation: refused, nothing created.
	unconfirmed := req
	unconfirmed.OperationKey, unconfirmed.UntrackedConfirmed = "op-unconfirmed", false
	unconfirmed.Files = []compat.ImportFile{{SlotID: w.hdSlot, RootKey: "movies", Path: "Synthetic Movie A/no.mkv", SizeBytes: 1}}
	if _, err := compat.ExecuteImport(t.Context(), w.run, w.ad, unconfirmed); !errors.Is(err, compat.ErrImportConfirmationMissing) {
		t.Fatalf("unconfirmed = %v, want confirmation missing", err)
	}
	// Provenance at the wrong level on an untracked import refuses.
	wrongLevel := req
	wrongLevel.OperationKey = "op-wronglevel"
	wrongLevel.Files = []compat.ImportFile{{ClientKey: "qbit", SlotID: w.hdSlot, RootKey: "movies", Path: "Synthetic Movie A/wl.mkv", SizeBytes: 1}}
	if _, err := compat.ExecuteImport(t.Context(), w.run, w.ad, wrongLevel); !errors.Is(err, compat.ErrImportInvalid) {
		t.Fatalf("wrong-level provenance = %v, want invalid", err)
	}
	if got := w.count(t, "file"); got != 1 {
		t.Fatalf("file rows = %d after untracked refusals, want 1", got)
	}
}

func TestCompatAC012ImportReplay(t *testing.T) {
	w := newImportWorld(t)
	f1 := w.trackedFile("Synthetic Movie A/r1.mkv")
	f2 := w.trackedFile("Synthetic Movie A/r2.mkv")
	req := w.trackedRequest("op-replay", f1, f2)

	first, err := compat.ExecuteImport(t.Context(), w.run, w.ad, req)
	if err != nil {
		t.Fatal(err)
	}
	callsAfterFirst := w.ad.calls
	// Lost-response duplicate: same identity+payload reconciles to
	// the accepted outcome with no further canonical effect.
	again, err := compat.ExecuteImport(t.Context(), w.run, w.ad, req)
	if err != nil {
		t.Fatal(err)
	}
	if again.OperationID != first.OperationID || again.PayloadHash != first.PayloadHash || again.State != "completed" {
		t.Fatalf("replay = %+v, want %+v", again, first)
	}
	if w.ad.calls != callsAfterFirst {
		t.Fatalf("duplicate re-effected canonical files: calls %d -> %d", callsAfterFirst, w.ad.calls)
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("file rows = %d, want 2", got)
	}

	// Changed payload under the accepted identity refuses.
	changed := w.trackedRequest("op-replay", f1, compat.ImportFile{
		ClientKey: "qbit", DownloadKey: f2.DownloadKey, SlotID: w.uhdSlot,
		RootKey: "movies", Path: f2.Path, SizeBytes: f2.SizeBytes,
	})
	if _, err := compat.ExecuteImport(t.Context(), w.run, w.ad, changed); !errors.Is(err, compat.ErrOperationConflict) {
		t.Fatalf("changed payload = %v, want operation conflict", err)
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("file rows = %d after changed-payload refusal, want 2", got)
	}

	// Cross-principal scope: same operation key, independent
	// operation and receipt; the canonical file identity is
	// idempotent, so no second file row appears.
	cross := req
	cross.ScopeKey = "member:movie-1080p:hd"
	crossSnap, err := compat.ExecuteImport(t.Context(), w.run, w.ad, cross)
	if err != nil {
		t.Fatal(err)
	}
	if crossSnap.OperationID == first.OperationID || crossSnap.State != "completed" {
		t.Fatalf("cross-scope snapshot = %+v", crossSnap)
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("file rows = %d after cross-scope replay, want 2", got)
	}
}

func TestCompatImportRestartReconcilesPending(t *testing.T) {
	w := newImportWorld(t)
	f1 := w.trackedFile("Synthetic Movie A/p1.mkv")
	f2 := w.trackedFile("Synthetic Movie A/p2.mkv")
	req := w.trackedRequest("op-restart", f1, f2)

	// First attempt dies on the second file: first receipt is
	// durable, second is failed, no tracked success for it.
	w.ad.failPath = f2.Path
	snap, err := compat.ExecuteImport(t.Context(), w.run, w.ad, req)
	if !errors.Is(err, compat.ErrImportFailed) {
		t.Fatalf("first attempt = %v, want import failed", err)
	}
	if snap.State != "failed" || snap.Files[0].State != "completed" || snap.Files[1].State != "failed" {
		t.Fatalf("partial snapshot = %+v", snap)
	}
	if snap.Files[1].Receipt != "" {
		t.Fatalf("failed file carries a receipt: %q", snap.Files[1].Receipt)
	}
	// Simulated restart/replay reconciles only the remainder.
	w.ad.failPath = ""
	callsBefore := w.ad.calls
	done, err := compat.ExecuteImport(t.Context(), w.run, w.ad, req)
	if err != nil {
		t.Fatal(err)
	}
	if done.OperationID != snap.OperationID || done.State != "completed" {
		t.Fatalf("reconciled = %+v", done)
	}
	if w.ad.calls != callsBefore+1 {
		t.Fatalf("replay re-effected completed file: calls %d -> %d", callsBefore, w.ad.calls)
	}
	if got := w.count(t, "file"); got != 2 {
		t.Fatalf("file rows = %d, want 2", got)
	}
}

func TestCompatImportWireRefusalAfterAuth(t *testing.T) {
	w := newImportWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	records := svc.Resolve("POST", "/api/v3/manualimport")
	if len(records) == 0 {
		t.Fatal("manifest carries no manualimport POST record")
	}
	// Evidenced blocker: records exist but HZN-001 leaves every
	// advertised version unsettled, so dispatch cannot settle a
	// DTO/status without guessing.
	for _, rec := range records {
		if rec.AdvertisedVersion != "" {
			t.Fatalf("record %s/%s advertises %q while HZN-001 is open", rec.Method, rec.Path, rec.AdvertisedVersion)
		}
	}
	refusalFor := func(raw string) error {
		a, verr := verify(t, w.db, raw)
		if verr != nil {
			return verr
		}
		var refusal error
		if err := w.run(t.Context(), func(q *storedb.Queries) error {
			refusal = svc.ImportWireRefusal(t.Context(), q, a, records)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return refusal
	}
	_, raw := issue(t, w.db, "owner", "admin")
	if refusal := refusalFor(raw); !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001)", refusal)
	}
	_, rawRead := issue(t, w.db, "owner", "read")
	if refusal := refusalFor(rawRead); !errors.Is(refusal, compat.ErrCompatForbidden) {
		t.Fatalf("read-scope refusal = %v, want forbidden", refusal)
	}
	id, rawRevoked := issue(t, w.db, "owner", "admin")
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec("UPDATE compat_key SET revoked_at = 1 WHERE id = ?", id)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if refusal := refusalFor(rawRevoked); !errors.Is(refusal, compat.ErrCompatKeyInvalid) {
		t.Fatalf("revoked authority refusal = %v, want invalid key", refusal)
	}
}
