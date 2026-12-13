package interop

import (
	"encoding/json"
	"os"
	"testing"
)

type tagsFixture struct {
	Baseline     []TagRow      `json:"baseline"`
	BaseTitles   []string      `json:"baseTitles"`
	LocalTitles  []TagTitle    `json:"localTitles"`
	Local        []TagLocalRow `json:"local"`
	Remote       []TagRow      `json:"remote"`
	RemoteTitles []string      `json:"remoteTitles"`
}

func loadTagsFixture(t *testing.T) tagsFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_tags.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx tagsFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func findTagDiff(t *testing.T, diffs []TagsFieldDiff, source, tag string) TagsFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == source && d.TagSourceID == tag {
			return d
		}
	}
	t.Fatalf("diff %s/%s missing in %+v", source, tag, diffs)
	return TagsFieldDiff{}
}

func TestPlanTagsFourModes(t *testing.T) {
	fx := loadTagsFixture(t)
	plan := func(mode string) []TagsFieldDiff {
		t.Helper()
		diffs, err := PlanTags("inst", mode, nil, fx.Baseline, fx.BaseTitles, fx.LocalTitles, fx.Local, fx.Remote, fx.RemoteTitles)
		if err != nil {
			t.Fatal(err)
		}
		return diffs
	}

	// Off: changed fields skip, unmanaged still retained.
	for _, d := range plan("off") {
		if d.Change == "unchanged" {
			continue
		}
		if d.Unmanaged {
			if d.Action != "none_retained" {
				t.Fatalf("off unmanaged = %+v", d)
			}
			continue
		}
		if d.Action != "skip_mode" && d.Change != "unmapped" {
			t.Fatalf("off action = %+v", d)
		}
	}

	// Pull: remote attach pulls; remote tag removal needs confirm;
	// local edit does not pull; unmapped blocks.
	pull := plan("pull")
	if d := findTagDiff(t, pull, "21", "4"); d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("pull attach = %+v", d)
	}
	if d := findTagDiff(t, pull, "21", "2"); d.Action != "needs_confirm_soft_delete" {
		t.Fatalf("pull removal = %+v, want needs_confirm_soft_delete", d)
	}
	if d := findTagDiff(t, pull, "21", "5"); d.Action != "skip_mode" {
		t.Fatalf("pull local edit = %+v, want skip_mode (retained)", d)
	}
	if d := findTagDiff(t, pull, "23", "1"); d.Action != "blocked_unmapped" {
		t.Fatalf("pull unmapped = %+v, want blocked_unmapped", d)
	}
	if d := findTagDiff(t, pull, "21", "local:mine"); !d.Unmanaged || d.Action != "none_retained" {
		t.Fatalf("pull unmanaged = %+v, want retained", d)
	}

	// Push: local edit pushes; remote attach does not pull.
	push := plan("push")
	if d := findTagDiff(t, push, "21", "5"); d.Change != "local_only" || d.Action != "push" {
		t.Fatalf("push local edit = %+v", d)
	}
	if d := findTagDiff(t, push, "21", "4"); d.Action != "skip_mode" {
		t.Fatalf("push remote attach = %+v, want skip_mode", d)
	}

	// Two-way: both directions, conflict and retained unmanaged.
	two := plan("two_way")
	if d := findTagDiff(t, two, "21", "4"); d.Action != "pull" {
		t.Fatalf("two_way attach = %+v", d)
	}
	if d := findTagDiff(t, two, "21", "5"); d.Action != "push" {
		t.Fatalf("two_way edit = %+v", d)
	}
	if d := findTagDiff(t, two, "22", "1"); d.Change != "both_changed" || d.Action != "conflict" {
		t.Fatalf("two_way both-changed = %+v, want conflict", d)
	}
	if d := findTagDiff(t, two, "21", "local:mine"); d.Action != "none_retained" {
		t.Fatalf("two_way unmanaged = %+v, want none_retained", d)
	}

	// Identity is the SourceKey, never the name.
	if d := findTagDiff(t, two, "21", "1"); d.TagKey != "inst|tag|1" {
		t.Fatalf("tag key = %+v, want inst|tag|1", d)
	}

	// Explicit mode required.
	if _, err := PlanTags("inst", "", nil, fx.Baseline, fx.BaseTitles, fx.LocalTitles, fx.Local, fx.Remote, fx.RemoteTitles); err == nil {
		t.Fatal("empty mode admitted")
	}
}

func TestPlanTagsSelectedScopeOnly(t *testing.T) {
	fx := loadTagsFixture(t)
	diffs, err := PlanTags("inst", "two_way", []string{"4"}, fx.Baseline, fx.BaseTitles, fx.LocalTitles, fx.Local, fx.Remote, fx.RemoteTitles)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].TagSourceID != "4" {
		t.Fatalf("selected scope diffs = %+v, want only tag 4", diffs)
	}
}

func TestPlanTagsFirstSyncAndKnownEmpty(t *testing.T) {
	fx := loadTagsFixture(t)
	// No baseline: local is the baseline, remote movement is remote_only.
	diffs, err := PlanTags("inst", "pull", nil, nil, nil, fx.LocalTitles, fx.Local, fx.Remote, fx.RemoteTitles)
	if err != nil {
		t.Fatal(err)
	}
	if d := findTagDiff(t, diffs, "21", "4"); d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("first-sync attach = %+v", d)
	}
	if d := findTagDiff(t, diffs, "21", "5"); d.Change != "remote_only" {
		t.Fatalf("first-sync local tag = %+v, want remote_only (baseline=local, remote absent)", d)
	}
	// Known-empty remote (title present, no tags) differs from unknown
	// (title absent): known-empty removal needs confirm, absent title
	// with a local detach is both-changed.
	diffs, err = PlanTags("inst", "pull", []string{"2"}, fx.Baseline, fx.BaseTitles, fx.LocalTitles, fx.Local, nil, []string{"21", "22"})
	if err != nil {
		t.Fatal(err)
	}
	if d := findTagDiff(t, diffs, "21", "2"); d.Remote == nil || *d.Remote {
		t.Fatalf("known-empty remote = %+v, want *false", d)
	}
}

func TestBuildTagsSnapshotBoundaries(t *testing.T) {
	if _, err := BuildTagsSnapshot("i", []TagRow{{SourceID: "1", TagSourceID: "1"}}, false); err == nil {
		t.Fatal("incomplete snapshot admitted")
	}
	if _, err := BuildTagsSnapshot("i", []TagRow{
		{SourceID: "1", TagSourceID: "1"}, {SourceID: "1", TagSourceID: "1"},
	}, true); err == nil {
		t.Fatal("duplicate attachment admitted")
	}
	if _, err := BuildTagsSnapshot("i", []TagRow{{SourceID: "1", TagSourceID: "1", TagName: "same"}, {SourceID: "2", TagSourceID: "1", TagName: "renamed"}}, true); err != nil {
		t.Fatalf("same source id with different labels refused: %v (identity is SourceKey, label is display)", err)
	}
	a, err := BuildTagsSnapshot("i", []TagRow{{SourceID: "2", TagSourceID: "1"}, {SourceID: "1", TagSourceID: "9"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	b, err := BuildTagsSnapshot("i", []TagRow{{SourceID: "1", TagSourceID: "9"}, {SourceID: "2", TagSourceID: "1"}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if a.Digest != b.Digest {
		t.Fatal("snapshot digest depends on input order")
	}
	if _, err := BuildTagsSnapshot("i", []TagRow{{SourceID: "1", TagSourceID: "1", TagName: string(make([]byte, 65))}}, true); err == nil {
		t.Fatal("over-long label admitted")
	}
}
