package library

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestCorrectEverydayMatching(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	req := EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "retry_matching",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	}
	correct := func(r EverydayCorrectionRequest, now int64) (EverydayCorrectionResult, error) {
		var out EverydayCorrectionResult
		err := db.Write(ctx, func(tx *sql.Tx) error {
			var err2 error
			out, err2 = CorrectEverydayMatching(ctx, tx, r, now)
			return err2
		})
		return out, err
	}

	// Root remedy is not a matching remedy: visible unsupported, never routed.
	bad := req
	bad.RemedyID = "recheck_root"
	if _, err := correct(bad, 1000); !errors.Is(err, ErrEverydayUnsupported) {
		t.Fatalf("root remedy via matching err = %v, want ErrEverydayUnsupported", err)
	}
	bad = req
	bad.OperationNamespace = "unknown.owner"
	if _, err := correct(bad, 1000); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad namespace err = %v, want ErrInvalidInput", err)
	}

	got, err := correct(req, 1000)
	if err != nil {
		t.Fatalf("matching correct: %v", err)
	}
	if !got.Charged || got.CorrectionID != 1 || got.BlockerKind != "identity" ||
		got.State != "reserved" || got.DueAt != 1001 || got.NextAction != "retry_affected" {
		t.Fatalf("first matching correct = %+v", got)
	}

	// Unchanged key dedupes: no second charge, no allowance reset.
	again, err := correct(req, 1005)
	if err != nil || again.Charged || again.CorrectionID != 1 {
		t.Fatalf("unchanged matching correct = %+v err=%v", again, err)
	}

	// Probe is an independent blocker under the same operation.
	probeReq := req
	probeReq.RemedyID = "reprobe"
	probe, err := correct(probeReq, 1000)
	if err != nil || !probe.Charged || probe.BlockerKind != "probe" || probe.CorrectionID != 1 {
		t.Fatalf("probe correct = %+v err=%v", probe, err)
	}

	// Corrected evidence (newer revision) earns a fresh budget; the
	// obsolete revision then refuses and must not clear the current cause.
	corrected := req
	corrected.ExpectedEvidenceRevision = 8
	fresh, err := correct(corrected, 1006)
	if err != nil || !fresh.Charged || fresh.CorrectionID != 1 || fresh.EvidenceRevision != 8 {
		t.Fatalf("corrected matching = %+v err=%v", fresh, err)
	}
	if _, err := correct(req, 1007); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("obsolete evidence err = %v, want ErrEverydayConflict", err)
	}

	// Exhaustion under one key: three failures park in exhausted, and
	// only a newer evidence revision earns a fresh budget.
	failKey := func() {
		err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx,
				`UPDATE client_recovery_attempt SET state = 'failed'
				 WHERE operation_namespace = ? AND operation_id = ? AND blocker_kind = 'identity'
				   AND evidence_revision = 8 AND environment_revision = 10 AND state = 'reserved'`,
				req.OperationNamespace, req.OperationID)
			return err
		})
		if err != nil {
			t.Fatalf("fail reserved row: %v", err)
		}
	}
	failKey()
	second, err := correct(corrected, 1010)
	if err != nil || !second.Charged || second.CorrectionID != 2 {
		t.Fatalf("second matching = %+v err=%v", second, err)
	}
	failKey()
	third, err := correct(corrected, 1020)
	if err != nil || !third.Charged || third.CorrectionID != 3 {
		t.Fatalf("third matching = %+v err=%v", third, err)
	}
	failKey()
	done, err := correct(corrected, 1030)
	if err != nil || done.Charged || !done.Exhausted || done.CorrectionID != 3 {
		t.Fatalf("exhausted matching = %+v err=%v", done, err)
	}

	// Sibling operation untouched throughout.
	var out EverydayCorrectionInspection
	err = db.Read(ctx, func(tx *sql.Tx) error {
		var err2 error
		out, err2 = ReadEverydayCorrection(ctx, tx, req.OperationNamespace, 43, 0)
		return err2
	})
	if err != nil || len(out.Attempts) != 0 {
		t.Fatalf("sibling inspection = %+v err=%v, want no attempts", out, err)
	}
}
