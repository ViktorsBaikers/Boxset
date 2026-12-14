package library

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestCorrectEverydayRootRecovery(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	req := EverydayCorrectionRequest{
		RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "recheck_root",
		OperationNamespace: "fileplace.file_operation", OperationID: 42,
		ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
	}
	correct := func(r EverydayCorrectionRequest, now int64) (EverydayCorrectionResult, error) {
		var out EverydayCorrectionResult
		err := db.Write(ctx, func(tx *sql.Tx) error {
			var err2 error
			out, err2 = CorrectEveryday(ctx, tx, r, now)
			return err2
		})
		return out, err
	}

	bad := req
	bad.RemedyID = "retry_publication"
	if _, err := correct(bad, 1000); !errors.Is(err, ErrEverydayUnsupported) {
		t.Fatalf("unsupported remedy err = %v, want ErrEverydayUnsupported", err)
	}
	bad = req
	bad.OperationNamespace = "unknown.owner"
	if _, err := correct(bad, 1000); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad namespace err = %v, want ErrInvalidInput", err)
	}

	sib := req
	sib.OperationID = 43
	if _, err := correct(sib, 999); err != nil {
		t.Fatalf("sibling correct: %v", err)
	}

	got, err := correct(req, 1000)
	if err != nil {
		t.Fatalf("correct: %v", err)
	}
	if !got.Charged || got.CorrectionID != 1 || got.State != "reserved" ||
		got.DueAt != 1001 || got.NextAction != "retry_affected" || got.BlockerKind != "root" {
		t.Fatalf("first correct = %+v", got)
	}
	again, err := correct(req, 1005)
	if err != nil || again.Charged || again.CorrectionID != 1 || again.Revision != got.Revision {
		t.Fatalf("unchanged correct = %+v err=%v", again, err)
	}
	repaired := req
	repaired.ExpectedEnvironmentRevision = 11
	fresh, err := correct(repaired, 1006)
	if err != nil || !fresh.Charged || fresh.CorrectionID != 1 || fresh.EnvironmentRevision != 11 {
		t.Fatalf("repaired correct = %+v err=%v", fresh, err)
	}

	inspect := func(ns string, id, correctionID int64) (EverydayCorrectionInspection, error) {
		var out EverydayCorrectionInspection
		err := db.Read(ctx, func(tx *sql.Tx) error {
			var err2 error
			out, err2 = ReadEverydayCorrection(ctx, tx, ns, id, correctionID)
			return err2
		})
		return out, err
	}
	insp, err := inspect(req.OperationNamespace, 42, 0)
	if err != nil || insp.LatestAcceptedCorrection == nil ||
		insp.LatestAcceptedCorrection.EnvironmentRevision != 11 || len(insp.Attempts) != 2 {
		t.Fatalf("inspection = %+v err=%v", insp, err)
	}
	if _, err := inspect(req.OperationNamespace, 42, 9); !errors.Is(err, ErrEverydayCorrectionNotFound) {
		t.Fatalf("selected missing err = %v, want not found", err)
	}
	sibInsp, err := inspect(req.OperationNamespace, 43, 0)
	if err != nil || sibInsp.LatestAcceptedCorrection == nil || sibInsp.LatestAcceptedCorrection.Revision != 1 {
		t.Fatalf("sibling inspection = %+v err=%v", sibInsp, err)
	}
}
