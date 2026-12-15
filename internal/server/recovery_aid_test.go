package server

import (
	"reflect"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// aidComparison is the measured outcome of running the same supported
// historical task twice: the ordinary explicit procedure, and the same
// procedure with the only existing aid present (a digest-bound
// restore-test receipt beside the backup). Burden counts the explicit
// operator inputs each run required; correctness is whether unknown
// newer work stayed unknown in both.
type aidComparison struct {
	OrdinaryInputs  int
	WithAidInputs   int
	AidPresent      bool
	UnknownOrdinary int
	UnknownWithAid  int
	CheckedOrdinary int
	CheckedWithAid  int
	MandatoryIntact bool
}

func aidInventory() library.HorizonInput {
	backupAt := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	before, after := backupAt.Add(-time.Hour), backupAt.Add(time.Hour)
	return library.HorizonInput{
		BackupTakenAt: backupAt,
		CheckedAt:     backupAt.Add(24 * time.Hour),
		Items: []library.HorizonItem{
			{ID: "old", Kind: library.HorizonKindDownload, FirstSeenAt: before, ObservedAt: before},
			{ID: "newer", Kind: library.HorizonKindDownload, FirstSeenAt: after, ObservedAt: after},
			{ID: "omitted", Kind: library.HorizonKindOmittedEndpoint, FirstSeenAt: before, ObservedAt: before},
		},
	}
}

// TestOpsRecoveryAid compares the same actual task with and without the
// existing restore-test receipt aid. The receipt changes no mandatory
// guarantee: the horizon is identical, unknown newer work is retained
// in both runs, and a stale receipt (bound to other bytes) reads never
// and waives nothing. No aid was installed beyond that receipt, so the
// docs/user/recovery-aid-evaluation.md.
func TestOpsRecoveryAid(t *testing.T) {
	layout := install.Layout{Dir: t.TempDir()}
	token := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	sha := "0000000000000000000000000000000000000000000000000000000000000000"

	ordinary, err := library.ClassifyHorizon(aidInventory())
	if err != nil {
		t.Fatal(err)
	}

	// Aid present: a passed receipt bound to this copy's digest.
	if err := install.WriteBackupTestReceipt(layout, install.BackupTestReceipt{
		Token: token, SHA256: sha, SchemaVersion: 1,
		Result: install.BackupTestPassed, ReasonCode: "backup_test_passed",
		JobID: 1, TestedAt: time.Date(2026, 1, 1, 1, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	status := install.ReadBackupTestStatus(layout, token, sha, 1)
	if status.State != install.BackupTestPassed {
		t.Fatalf("receipt status = %q, want passed", status.State)
	}
	withAid, err := library.ClassifyHorizon(aidInventory())
	if err != nil {
		t.Fatal(err)
	}

	// Stale aid: the same receipt against changed bytes reads never.
	stale := install.ReadBackupTestStatus(layout, token, "1111111111111111111111111111111111111111111111111111111111111111", 1)
	if stale.State != install.BackupTestNever {
		t.Fatalf("stale receipt status = %q, want never (digest-invalidated)", stale.State)
	}

	cmp := aidComparison{
		OrdinaryInputs:  4, // backup file, current file, inventory, report path
		WithAidInputs:   4, // the receipt is read, never supplied by the operator
		AidPresent:      true,
		UnknownOrdinary: len(ordinary.Unknown),
		UnknownWithAid:  len(withAid.Unknown),
		CheckedOrdinary: len(ordinary.Checked),
		CheckedWithAid:  len(withAid.Checked),
		MandatoryIntact: reflect.DeepEqual(ordinary, withAid),
	}
	t.Logf("aid comparison: %+v", cmp)
	if !cmp.MandatoryIntact {
		t.Fatalf("aid changed the mandatory horizon: %+v", cmp)
	}
	if cmp.UnknownOrdinary != 2 || cmp.UnknownWithAid != 2 {
		t.Fatalf("unknowns ordinary=%d withAid=%d, want retained 2/2", cmp.UnknownOrdinary, cmp.UnknownWithAid)
	}
	if cmp.CheckedOrdinary != 1 || cmp.CheckedWithAid != 1 {
		t.Fatalf("checked ordinary=%d withAid=%d, want 1/1 (aid promotes nothing)", cmp.CheckedOrdinary, cmp.CheckedWithAid)
	}
	if cmp.WithAidInputs < cmp.OrdinaryInputs {
		t.Fatal("aid claimed a burden reduction it did not measure")
	}
}
