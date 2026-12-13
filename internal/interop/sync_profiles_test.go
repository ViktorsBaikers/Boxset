package interop

import (
	"encoding/json"
	"os"
	"testing"
)

type profilesFixture struct {
	Baseline []ProfileRow      `json:"baseline"`
	Local    []ProfileLocalRow `json:"local"`
	Remote   []ProfileRow      `json:"remote"`
}

func loadProfilesFixture(t *testing.T) profilesFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_profiles.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx profilesFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func findProfileDiff(t *testing.T, diffs []ProfilesFieldDiff, sourceID string) ProfilesFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == sourceID {
			return d
		}
	}
	t.Fatalf("diff %s missing in %+v", sourceID, diffs)
	return ProfilesFieldDiff{}
}

func TestPlanProfilesFourModes(t *testing.T) {
	fx := loadProfilesFixture(t)
	cases := []struct {
		mode         string
		sourceID     string
		change, want string
	}{
		{"pull", "1", "remote_only", "pull"},
		{"off", "1", "remote_only", "skip_mode"},
		{"push", "1", "remote_only", "skip_mode"},
		{"push", "2", "local_only", "push"},
		{"two_way", "2", "local_only", "push"},
		{"pull", "2", "local_only", "skip_mode"},
		{"two_way", "3", "both_changed", "conflict"},
		{"pull", "local:Mine", "unmanaged", "none_retained"},
		{"push", "local:Mine", "unmanaged", "none_retained"},
		{"pull", "5", "unmapped", "blocked_unmapped"},
		{"push", "5", "unmapped", "skip_mode"},
		{"pull", "6", "remote_only", "blocked_unsupported"},
		{"pull", "7", "remote_only", "blocked_unsupported"},
	}
	for _, c := range cases {
		diffs, err := PlanProfiles("inst", c.mode, nil, fx.Baseline, fx.Local, fx.Remote)
		if err != nil {
			t.Fatalf("mode %s: %v", c.mode, err)
		}
		d := findProfileDiff(t, diffs, c.sourceID)
		if d.Change != c.change || d.Action != c.want {
			t.Fatalf("mode=%s id=%s = %s/%s, want %s/%s", c.mode, c.sourceID, d.Change, d.Action, c.change, c.want)
		}
	}
}

func TestPlanProfilesStructuralFields(t *testing.T) {
	fx := loadProfilesFixture(t)
	diffs, err := PlanProfiles("inst", "pull", nil, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	hd := findProfileDiff(t, diffs, "1")
	var cutoff, added bool
	for _, f := range hd.Fields {
		if f.Field == "cutoff" && f.Local == "bluray-720p" && f.Remote == "bluray-1080p" {
			cutoff = true
		}
		if f.Field == "items.bluray-1080p" && f.Local == "absent" {
			added = true
		}
	}
	if !cutoff || !added {
		t.Fatalf("HD structural fields = %+v, want cutoff change and added item", hd.Fields)
	}
	scored := findProfileDiff(t, diffs, "6")
	if len(scored.Unsupported) == 0 || scored.Unsupported[0] != "score_unsupported" {
		t.Fatalf("scored unsupported = %v, want score_unsupported first", scored.Unsupported)
	}
	gone := findProfileDiff(t, diffs, "7")
	if gone.Action != "blocked_unsupported" {
		t.Fatalf("remote-deleted profile action = %s, want blocked_unsupported", gone.Action)
	}
	mine := findProfileDiff(t, diffs, "local:Mine")
	if !mine.Unmanaged || mine.Mapped {
		t.Fatalf("local-only profile = %+v, want unmanaged/unmapped", mine)
	}
}

func TestPlanProfilesSelectedScopeOnly(t *testing.T) {
	fx := loadProfilesFixture(t)
	diffs, err := PlanProfiles("inst", "two_way", []string{"3"}, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].SourceID != "3" || diffs[0].Action != "conflict" {
		t.Fatalf("selected scope diffs = %+v, want only conflicting profile 3", diffs)
	}
}

func TestPlanProfilesFirstSyncAdoptsLocal(t *testing.T) {
	fx := loadProfilesFixture(t)
	diffs, err := PlanProfiles("inst", "pull", nil, nil, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	hd := findProfileDiff(t, diffs, "1")
	if hd.Change != "remote_only" || hd.Baseline == nil || hd.Local == nil || *hd.Baseline != *hd.Local {
		t.Fatalf("first-sync HD = %+v, want local adopted as baseline, remote_only", hd)
	}
	sd := findProfileDiff(t, diffs, "2")
	if sd.Change != "remote_only" || sd.Baseline == nil || sd.Local == nil || *sd.Baseline != *sd.Local {
		t.Fatalf("first-sync SD = %+v, want local adopted as baseline, remote_only", sd)
	}
}

func TestBuildProfilesSnapshotBoundaries(t *testing.T) {
	row := ProfileRow{SourceID: "1", Name: "HD", Cutoff: "sdtv", Items: []ProfileItemRow{{Quality: "sdtv", Allowed: true}}}
	if _, err := BuildProfilesSnapshot("inst", []ProfileRow{row}, false); err == nil {
		t.Fatal("non-complete snapshot admitted")
	}
	if _, err := BuildProfilesSnapshot("inst", []ProfileRow{row, row}, true); err == nil {
		t.Fatal("duplicate source id admitted")
	}
	snap, err := BuildProfilesSnapshot("inst", []ProfileRow{row}, true)
	if err != nil || !snap.Complete || snap.Digest == "" {
		t.Fatalf("snapshot = %+v err=%v, want sealed complete snapshot", snap, err)
	}
}

func TestTranslateRemoteProfileUnsupportedFields(t *testing.T) {
	truthy := true
	score := int32(50)
	row, err := translateRemoteProfile(rawRemoteProfile{
		ID: new(int64(1)), Name: "HD", Cutoff: "bluray-1080p",
		UpgradeAllowed: new(true), MinFormatScore: &score, UpgradeUntilQualityID: new(int64(9)),
		Items: []rawRemoteProfileItem{
			{Quality: &rawProfileQuality{Name: "bluray-1080p"}, Allowed: &truthy, AverageScore: &score},
			{Quality: &rawProfileQuality{Name: "CAM"}, Allowed: &truthy},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"upgrade_allowed_unsupported": false, "min_format_score_unsupported": false,
		"upgrade_until_unsupported": false, "score_unsupported": false, "unsupported_quality": false,
	}
	for _, c := range row.Unsupported {
		want[c] = true
	}
	for code, seen := range want {
		if !seen {
			t.Fatalf("unsupported codes = %v, missing %s", row.Unsupported, code)
		}
	}
	if len(row.Items) != 2 || row.Items[0].CustomFormatScore != 50 {
		t.Fatalf("translated items = %+v, want score preserved for inspection", row.Items)
	}
}
