package onboarding

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/files"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestM14Publication proves the reachable first-publication chain end
// to end: current capacity evidence admits the exact selected copy,
// the governed transfer publishes it and retains a verified receipt,
// and the library links that receipt to the registered file and slot
// only under the receipt's own root, path, size and evidence —
// replaying the commit charges no second link. An interrupted second
// member parks in the durable recovery ledger: the unknown attempt
// latches its unchanged key across a store close/reopen (restart), so
// no successor is charged until the original attempt is reconciled;
// only then does the next ordinal charge, exactly once, and an early
// begin still refuses on the backoff. Unselected siblings and the
// publish source stay byte-identical throughout. The admitted real
// timing observations (P26/P27) are separately gated in
// observation_test.go and are never claimed here.
func TestM14Publication(t *testing.T) {
	db, lib, svc, roots, root, slotA, _ := adoptionWorld(t)
	dbPath := filepath.Join(filepath.Dir(root), "store.db")

	selectedPath, selectedSize := adoptionWrite(t, root, "incoming/Film.mkv", "downloaded-bytes")
	unselectedPath, _ := adoptionWrite(t, root, "incoming/extra.mkv", "unselected-bytes")
	originals := map[string]string{selectedPath: "downloaded-bytes", unselectedPath: "unselected-bytes"}

	_, revision, ok := roots.Lookup("media")
	if !ok {
		t.Fatal("media root not registered")
	}

	// Capacity recheck: the live producer preview under current
	// evidence, carried through the onboarding projection verbatim.
	preview, err := svc.PreviewTransfer(t.Context(), files.AdmissionInput{
		RootPath: root, SourcePath: "incoming/Film.mkv", DestinationPath: "Movies/Film/Film.mkv",
		SizeBytes: selectedSize, RequestedMode: "copy",
	})
	if err != nil {
		t.Fatalf("PreviewTransfer: %v", err)
	}
	evidence := ProjectCapacity(preview, time.Unix(preview.ObservedAt, 0))
	if evidence.State != CapacitySufficient || evidence.Mode != files.TransferCopy ||
		!evidence.Sufficient || evidence.RequiredBytes != preview.RequiredBytes {
		t.Fatalf("capacity evidence = %+v, preview = %+v", evidence, preview)
	}

	// Governed publication of the exact selected member only.
	placer := fileplace.NewPlacer(roots, db)
	outcome, err := svc.PublishTransfer(t.Context(), placer, files.AdmissionInput{
		RootPath: root, SourcePath: "incoming/Film.mkv", DestinationPath: "Movies/Film/Film.mkv",
		SizeBytes: selectedSize, RequestedMode: "copy",
	}, fileplace.Request{
		OperationID: 41, WorkKind: fileplace.WorkImport,
		Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1, SelectedFileID: 1, AdmissionID: 1, AdmissionRevision: 1},
		Source:         fileplace.PathRef{RootID: "media", RootRevision: revision, RelativePath: "incoming/Film.mkv"},
		Destination:    fileplace.PathRef{RootID: "media", RootRevision: revision, RelativePath: "Movies/Film/Film.mkv"},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: selectedSize},
		Mode:           fileplace.ModeCopy,
	})
	if err != nil {
		t.Fatalf("PublishTransfer: %v", err)
	}
	res := outcome.Result
	if res.State != "published" || res.Transfer == nil || res.Transfer.Mode != fileplace.ModeCopy ||
		outcome.ActualMode != fileplace.ModeCopy {
		t.Fatalf("outcome = %+v, want published copy", outcome)
	}
	if res.Publication == nil || res.Publication.ID <= 0 || res.Publication.SHA256 == "" {
		t.Fatalf("publication receipt = %+v, want retained verified receipt", res.Publication)
	}
	if body, err := os.ReadFile(filepath.Join(root, "Movies", "Film", "Film.mkv")); err != nil || string(body) != "downloaded-bytes" {
		t.Fatalf("published bytes = %q err %v", body, err)
	}

	// Library link: register the published file, refuse a mismatched
	// link, commit the matching one, and replay without a second row.
	if err := lib.RecordFile(t.Context(), library.FileRecord{
		SlotID: slotA, RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: selectedSize,
	}); err != nil {
		t.Fatalf("RecordFile: %v", err)
	}
	fileID, owner, ok := adoptionFileOwner(t, db, "Movies/Film/Film.mkv")
	if !ok || owner != slotA {
		t.Fatalf("published owner = %d ok %v, want slot %d", owner, ok, slotA)
	}
	link := library.PublicationLink{
		ReceiptID: res.Publication.ID, OperationID: 41, FileID: fileID, SlotID: slotA,
		RootKey: "media", RelativePath: "Movies/Film/Film.mkv", SizeBytes: selectedSize,
		EvidenceSHA256: res.Publication.SHA256,
	}
	wrong := link
	wrong.RelativePath = "Movies/Film/Wrong.mkv"
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return library.CommitPublication(t.Context(), tx, wrong)
	}); !errors.Is(err, library.ErrIdentityConflict) {
		t.Fatalf("mismatched link err = %v, want identity conflict", err)
	}
	for range 2 {
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			return library.CommitPublication(t.Context(), tx, link)
		}); err != nil {
			t.Fatalf("CommitPublication: %v", err)
		}
	}
	var links int
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(),
			`SELECT COUNT(*) FROM library_publication_link WHERE receipt_id = ?`, res.Publication.ID).Scan(&links)
	}); err != nil {
		t.Fatal(err)
	}
	if links != 1 {
		t.Fatalf("publication links = %d, want exactly 1 after replay", links)
	}

	// Interrupted second member: charge ordinal 1 for the exact key,
	// begin it when due, and lose its outcome to unknown.
	key := queue.RecoveryKey{
		OperationNamespace: "onboarding-publication", OperationID: 42,
		BlockerKind: queue.RecoveryIncomplete, EvidenceRevision: 1, EnvironmentRevision: 1,
	}
	reserve := func(now int64) (queue.RecoveryAttempt, bool) {
		var attempt queue.RecoveryAttempt
		var created bool
		err := db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			attempt, created, err = queue.ReserveRecovery(t.Context(), tx, key, now)
			return err
		})
		if err != nil {
			t.Fatalf("ReserveRecovery(%d): %v", now, err)
		}
		return attempt, created
	}
	attempt, created := reserve(1000)
	if !created || attempt.Ordinal != 1 || attempt.State != queue.RecoveryReserved {
		t.Fatalf("first reserve = %+v created %v", attempt, created)
	}
	act := func(now int64, fn func(tx *sql.Tx) (queue.RecoveryAttempt, error)) queue.RecoveryAttempt {
		var out queue.RecoveryAttempt
		if err := db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			out, err = fn(tx)
			return err
		}); err != nil {
			t.Fatalf("recovery transition at %d: %v", now, err)
		}
		return out
	}
	if got := act(1001, func(tx *sql.Tx) (queue.RecoveryAttempt, error) {
		return queue.BeginRecovery(t.Context(), tx, key, 1, 1001)
	}); got.State != queue.RecoveryRunning {
		t.Fatalf("begun = %+v", got)
	}
	if got := act(1002, func(tx *sql.Tx) (queue.RecoveryAttempt, error) {
		return queue.MarkRecoveryUnknown(t.Context(), tx, key, 1, 1002, "outcome lost")
	}); got.State != queue.RecoveryUnknown {
		t.Fatalf("unknown = %+v", got)
	}
	// The latch: reserving the unchanged key charges nothing new.
	if again, created := reserve(1003); created || again.Ordinal != 1 || again.State != queue.RecoveryUnknown {
		t.Fatalf("latched reserve = %+v created %v, want same unknown ordinal 1", again, created)
	}

	// Restart: close and reopen the store on the same path. The
	// unknown attempt survives and still latches — no duplicate
	// charge, no resend of the unknown dispatch.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(t.Context(), dbPath, store.Options{})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = db.Close() }()
	countKey := func() int {
		var n int
		if err := db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(),
				`SELECT COUNT(*) FROM client_recovery_attempt WHERE operation_namespace = ? AND operation_id = ?`,
				key.OperationNamespace, key.OperationID).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if after, created := reserve(1004); created || after.Ordinal != 1 || after.State != queue.RecoveryUnknown {
		t.Fatalf("after restart reserve = %+v created %v", after, created)
	}
	if n := countKey(); n != 1 {
		t.Fatalf("attempts after restart = %d, want 1", n)
	}

	// Reconcile the original attempt, then — and only then — charge
	// ordinal 2 exactly once; an early begin refuses on backoff, a
	// due begin runs, and success closes the exact scope.
	if got := act(1010, func(tx *sql.Tx) (queue.RecoveryAttempt, error) {
		return queue.ReconcileRecovery(t.Context(), tx, key, 1, 1010, "reconciled")
	}); got.State != queue.RecoveryReconciled {
		t.Fatalf("reconciled = %+v", got)
	}
	second, created := reserve(1010)
	if !created || second.Ordinal != 2 || second.State != queue.RecoveryReserved {
		t.Fatalf("second reserve = %+v created %v", second, created)
	}
	if again, created := reserve(1011); created || again.Ordinal != 2 {
		t.Fatalf("second replay = %+v created %v, want same ordinal 2", again, created)
	}
	var earlyErr error
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, earlyErr = queue.BeginRecovery(t.Context(), tx, key, 2, 1011)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(earlyErr, queue.ErrRecoveryNotDue) {
		t.Fatalf("early begin err = %v, want not due", earlyErr)
	}
	if got := act(second.DueAt, func(tx *sql.Tx) (queue.RecoveryAttempt, error) {
		return queue.BeginRecovery(t.Context(), tx, key, 2, second.DueAt)
	}); got.State != queue.RecoveryRunning {
		t.Fatalf("second begun = %+v", got)
	}
	if got := act(second.DueAt+1, func(tx *sql.Tx) (queue.RecoveryAttempt, error) {
		return queue.FinishRecovery(t.Context(), tx, key, 2, second.DueAt+1, true)
	}); got.State != queue.RecoverySucceeded {
		t.Fatalf("finished = %+v", got)
	}
	if again, created := reserve(second.DueAt + 2); created || again.Ordinal != 2 || again.State != queue.RecoverySucceeded {
		t.Fatalf("post-success reserve = %+v created %v, want same succeeded ordinal 2", again, created)
	}
	if n := countKey(); n != 2 {
		t.Fatalf("attempts = %d, want exactly 2 (one per ordinal)", n)
	}

	// Preservation: the copy source and the unselected sibling are
	// byte-identical, and the published file was never re-recorded
	// under another slot.
	for path, wantBody := range originals {
		body, err := os.ReadFile(path)
		if err != nil || string(body) != wantBody {
			t.Fatalf("%s bytes = %q err %v, want %q", path, body, err, wantBody)
		}
	}
	if _, owner, ok := adoptionFileOwner(t, db, "Movies/Film/Film.mkv"); !ok || owner != slotA {
		t.Fatalf("published owner after recovery = %d ok %v, want %d", owner, ok, slotA)
	}
	marker(t, "M14-I3-PASS")
	marker(t, "M14-C2-PASS")
}
