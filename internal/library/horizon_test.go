package library

import (
	"testing"
	"time"
)

func horizonFixture() HorizonInput {
	backup := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	before := backup.Add(-time.Hour)
	after := backup.Add(time.Hour)
	return HorizonInput{
		BackupTakenAt: backup,
		CheckedAt:     backup.Add(24 * time.Hour),
		Items: []HorizonItem{
			{ID: "old-download", Kind: HorizonKindDownload, FirstSeenAt: before, ObservedAt: before},
			{ID: "new-download", Kind: HorizonKindDownload, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-replacement", Kind: HorizonKindReplacement, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-bin", Kind: HorizonKindBin, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-root", Kind: HorizonKindRoot, FirstSeenAt: after, ObservedAt: after},
			{ID: "new-pending", Kind: HorizonKindPending, FirstSeenAt: after, ObservedAt: after},
			{ID: "old-client", Kind: HorizonKindUnknownClient, FirstSeenAt: before, ObservedAt: before, Stale: true},
			{ID: "gone", Kind: HorizonKindRetired, FirstSeenAt: before, ObservedAt: after},
			{ID: "endpoint", Kind: HorizonKindOmittedEndpoint, FirstSeenAt: before, ObservedAt: before},
		},
	}
}

func TestClassifyHorizon(t *testing.T) {
	report, err := ClassifyHorizon(horizonFixture())
	if err != nil {
		t.Fatal(err)
	}
	bucket := func(id string) string {
		for _, list := range [][]ClassifiedHorizonItem{report.Checked, report.Excluded, report.Unknown} {
			for _, item := range list {
				if item.ID == id {
					return item.Bucket + ":" + item.ReasonCode
				}
			}
		}
		return ""
	}
	want := map[string]string{
		"old-download":    "checked:covered_by_backup",
		"new-download":    "unknown:newer_than_backup",
		"new-replacement": "unknown:newer_than_backup",
		"new-bin":         "unknown:newer_than_backup",
		"new-root":        "unknown:newer_than_backup",
		"new-pending":     "unknown:newer_than_backup",
		"old-client":      "unknown:stale_observation",
		"gone":            "excluded:retired",
		"endpoint":        "unknown:omitted_from_backup",
	}
	for id, w := range want {
		if got := bucket(id); got != w {
			t.Errorf("%s = %q, want %q", id, got, w)
		}
	}
	if len(report.Checked) != 1 || len(report.Excluded) != 1 || len(report.Unknown) != 7 {
		t.Fatalf("buckets checked=%d excluded=%d unknown=%d, want 1/1/7",
			len(report.Checked), len(report.Excluded), len(report.Unknown))
	}
}

func TestClassifyHorizonRefusesInvalidInventory(t *testing.T) {
	cases := map[string]func(HorizonInput) HorizonInput{
		"missing_backup_instant": func(in HorizonInput) HorizonInput { in.BackupTakenAt = time.Time{}; return in },
		"duplicate_id": func(in HorizonInput) HorizonInput {
			in.Items = append(in.Items, in.Items[0])
			return in
		},
		"unknown_kind": func(in HorizonInput) HorizonInput { in.Items[0].Kind = "mystery"; return in },
		"observed_before_seen": func(in HorizonInput) HorizonInput {
			in.Items[0].ObservedAt = in.Items[0].FirstSeenAt.Add(-time.Minute)
			return in
		},
	}
	for name, mutate := range cases {
		if _, err := ClassifyHorizon(mutate(horizonFixture())); err == nil {
			t.Errorf("%s: classified without refusal", name)
		}
	}
}
