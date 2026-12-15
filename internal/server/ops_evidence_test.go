package server

import (
	"encoding/json"
	"os"
	"regexp"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type opsEvidenceFixture struct {
	BackupTakenAt string `json:"backupTakenAt"`
	CheckedAt     string `json:"checkedAt"`
	Leaves        []struct {
		Leaf       string `json:"leaf"`
		ReasonCode string `json:"reasonCode"`
	} `json:"leaves"`
	Matrix []struct {
		ID                   string `json:"id"`
		Kind                 string `json:"kind"`
		FirstSeenOffsetHours int    `json:"firstSeenOffsetHours"`
		ExpectedBucket       string `json:"expectedBucket"`
		ExpectedReason       string `json:"expectedReason"`
	} `json:"matrix"`
}

var opsReasonPattern = regexp.MustCompile(`^[a-z][a-z_]*$`)

// TestOpsEvidenceContract drives the historical matrix and the report
// leaf map from the committed fixture: every newer-work kind appears,
// each cell's classification is asserted through the real classifier,
// and the leaves that produce the outer report are closed and unique.
// Fault injection at each mapped leaf and the U01 retainer stay with
// their owning checkpoints (HZN-001/HZN-009); this contract proves the
// reachable classification and report-shape leaves only.
func TestOpsEvidenceContract(t *testing.T) {
	raw, err := os.ReadFile("testdata/ops-evidence.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx opsEvidenceFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	backupAt, err := time.Parse(time.RFC3339, fx.BackupTakenAt)
	if err != nil {
		t.Fatal(err)
	}
	checkedAt, err := time.Parse(time.RFC3339, fx.CheckedAt)
	if err != nil {
		t.Fatal(err)
	}

	leaves := map[string]bool{}
	for _, leaf := range fx.Leaves {
		if leaves[leaf.Leaf] {
			t.Fatalf("duplicate evidence leaf %q", leaf.Leaf)
		}
		leaves[leaf.Leaf] = true
		if !opsReasonPattern.MatchString(leaf.ReasonCode) {
			t.Fatalf("leaf %q reason code %q is not a plain reason code", leaf.Leaf, leaf.ReasonCode)
		}
	}
	for _, want := range []string{"inventory_read", "backup_read", "isolated_restore", "horizon_classify", "report_write", "cleanup"} {
		if !leaves[want] {
			t.Fatalf("evidence leaf %q missing from fixture", want)
		}
	}

	kinds := map[string]bool{}
	input := library.HorizonInput{BackupTakenAt: backupAt, CheckedAt: checkedAt}
	for _, cell := range fx.Matrix {
		kinds[cell.Kind] = true
		first := backupAt.Add(time.Duration(cell.FirstSeenOffsetHours) * time.Hour)
		observed := first
		if cell.ExpectedBucket == library.HorizonExcluded {
			observed = backupAt.Add(time.Hour)
		}
		input.Items = append(input.Items, library.HorizonItem{
			ID: cell.ID, Kind: cell.Kind, FirstSeenAt: first, ObservedAt: observed,
		})
	}
	for _, want := range []string{
		library.HorizonKindDownload, library.HorizonKindReplacement, library.HorizonKindBin,
		library.HorizonKindRoot, library.HorizonKindPending, library.HorizonKindRetired,
		library.HorizonKindOmittedEndpoint, library.HorizonKindUnknownClient,
	} {
		if !kinds[want] {
			t.Fatalf("matrix kind %q missing from fixture", want)
		}
	}

	report, err := library.ClassifyHorizon(input)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]library.ClassifiedHorizonItem{}
	for _, list := range [][]library.ClassifiedHorizonItem{report.Checked, report.Excluded, report.Unknown} {
		for _, item := range list {
			byID[item.ID] = item
		}
	}
	for _, cell := range fx.Matrix {
		got, ok := byID[cell.ID]
		if !ok {
			t.Fatalf("matrix cell %q (%s) missing from classification", cell.ID, cell.Kind)
		}
		if got.Bucket != cell.ExpectedBucket || got.ReasonCode != cell.ExpectedReason {
			t.Fatalf("%s classified %s:%s, fixture wants %s:%s",
				cell.ID, got.Bucket, got.ReasonCode, cell.ExpectedBucket, cell.ExpectedReason)
		}
	}
}
