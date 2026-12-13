package interop

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type rootFixture struct {
	Baseline []RootRow      `json:"baseline"`
	Local    []RootLocalRow `json:"local"`
	Remote   []RootRow      `json:"remote"`
}

func loadRootFixture(t *testing.T) rootFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_roots.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx rootFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func findRootDiff(t *testing.T, diffs []RootFieldDiff, sourceID string) RootFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == sourceID {
			return d
		}
	}
	t.Fatalf("diff %s not found in %+v", sourceID, diffs)
	return RootFieldDiff{}
}

func mustPlanRoots(t *testing.T, fx rootFixture, mode string) []RootFieldDiff {
	t.Helper()
	diffs, err := PlanRoots("inst-1", mode, nil, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	return diffs
}

func TestPlanRootsFourModes(t *testing.T) {
	fx := loadRootFixture(t)
	pull := mustPlanRoots(t, fx, "pull")
	if d := findRootDiff(t, pull, "root:1"); d.Action != "pull" || d.Change != "remote_only" {
		t.Fatalf("root:1 pull = %+v", d)
	}
	if d := findRootDiff(t, pull, "root:2"); d.Action != "skip_mode" || d.Change != "local_only" {
		t.Fatalf("root:2 pull = %+v", d)
	}
	if d := findRootDiff(t, pull, "root:3"); d.Action != "conflict" || d.Change != "both_changed" {
		t.Fatalf("root:3 pull = %+v", d)
	}
	if d := findRootDiff(t, pull, "root:5"); d.Action != "blocked_unmapped" {
		t.Fatalf("root:5 pull = %+v", d)
	}
	if d := findRootDiff(t, pull, "root:6"); d.Action != "blocked_unsupported" || len(d.Unsupported) == 0 || d.Unsupported[0] != "root_unverified" {
		t.Fatalf("root:6 pull = %+v", d)
	}
	if d := findRootDiff(t, pull, "root:7"); d.Action != "blocked_unsupported" {
		t.Fatalf("root:7 pull = %+v", d)
	}
	foundSoft := false
	for _, c := range findRootDiff(t, pull, "root:7").Unsupported {
		if c == "remote_deletion_unsupported" {
			foundSoft = true
		}
	}
	if !foundSoft {
		t.Fatalf("root:7 missing soft-deletion block: %+v", findRootDiff(t, pull, "root:7").Unsupported)
	}
	if d := findRootDiff(t, pull, "local:Mine"); d.Action != "none_retained" || !d.Unmanaged {
		t.Fatalf("local:Mine pull = %+v", d)
	}

	push := mustPlanRoots(t, fx, "push")
	if d := findRootDiff(t, push, "root:2"); d.Action != "push" {
		t.Fatalf("root:2 push = %+v", d)
	}
	if d := findRootDiff(t, push, "root:1"); d.Action != "skip_mode" {
		t.Fatalf("root:1 push = %+v", d)
	}
	if d := findRootDiff(t, push, "root:7"); d.Action != "skip_mode" {
		t.Fatalf("root:7 push = %+v", d)
	}

	off := mustPlanRoots(t, fx, "off")
	for _, d := range off {
		if d.Unmanaged {
			continue
		}
		if d.Action != "skip_mode" && d.Change != "unchanged" && d.Action != "none" {
			t.Fatalf("off mode action = %+v", d)
		}
	}

	two := mustPlanRoots(t, fx, "two_way")
	if d := findRootDiff(t, two, "root:1"); d.Action != "pull" {
		t.Fatalf("root:1 two_way = %+v", d)
	}
	if d := findRootDiff(t, two, "root:2"); d.Action != "push" {
		t.Fatalf("root:2 two_way = %+v", d)
	}
	if d := findRootDiff(t, two, "root:3"); d.Action != "conflict" {
		t.Fatalf("root:3 two_way = %+v", d)
	}
}

func TestPlanRootsStructuralFields(t *testing.T) {
	fx := loadRootFixture(t)
	d := findRootDiff(t, mustPlanRoots(t, fx, "pull"), "root:1")
	var rel *RootFieldChange
	for i := range d.Fields {
		if d.Fields[i].Field == "relativePath" {
			rel = &d.Fields[i]
		}
	}
	if rel == nil || rel.Local != "movies" || rel.Remote != "movies-renamed" {
		t.Fatalf("root:1 fields = %+v", d.Fields)
	}
}

func TestPlanRootsSelectedScopeOnly(t *testing.T) {
	fx := loadRootFixture(t)
	diffs, err := PlanRoots("inst-1", "pull", []string{"root:1"}, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].SourceID != "root:1" {
		t.Fatalf("selected scope = %+v", diffs)
	}
}

func TestPlanRootsFirstSyncAdoptsLocal(t *testing.T) {
	fx := loadRootFixture(t)
	diffs, err := PlanRoots("inst-1", "pull", nil, nil, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findRootDiff(t, diffs, "root:2"); d.Change != "remote_only" {
		// First sync: local becomes baseline, so the remote row
		// differing from local shows as remote_only.
		t.Fatalf("root:2 first sync = %+v", d)
	}
	if d := findRootDiff(t, diffs, "root:1"); d.Change != "remote_only" {
		t.Fatalf("root:1 first sync = %+v", d)
	}
}

func TestBuildRootSnapshotBoundaries(t *testing.T) {
	good := RootRow{SourceID: "1", Path: "/data/x", RootID: "media", RelativePath: "x", RootRevision: 1, Verified: true}
	if _, err := BuildRootSnapshot("inst-1", []RootRow{good}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildRootSnapshot("inst-1", []RootRow{good}, false); err == nil {
		t.Fatal("incomplete accepted")
	}
	if _, err := BuildRootSnapshot("inst-1", []RootRow{good, good}, true); err == nil {
		t.Fatal("duplicate accepted")
	}
	bad := good
	bad.Path = ""
	if _, err := BuildRootSnapshot("inst-1", []RootRow{bad}, true); err == nil {
		t.Fatal("empty path accepted")
	}
	bad = good
	bad.Path = strings.Repeat("a", maxRootSourcePathBytes+1)
	if _, err := BuildRootSnapshot("inst-1", []RootRow{bad}, true); err == nil {
		t.Fatal("over-cap source path accepted")
	}
	// Source text at the 4096 cap is admissible as a snapshot row;
	// the 1024-byte rooted capability is enforced by the planner.
	bad = good
	bad.Path = strings.Repeat("a", maxRootSourcePathBytes)
	if _, err := BuildRootSnapshot("inst-1", []RootRow{bad}, true); err != nil {
		t.Fatalf("at-cap source path refused: %v", err)
	}
}

// Every material field must move the digest.
func TestRootDigestCatchesFieldLoss(t *testing.T) {
	base := RootRow{SourceID: "1", Name: "Movies", Path: "/data/movies", RootID: "media", RelativePath: "movies", RootRevision: 2, Verified: true, Host: "nas"}
	mutants := []RootRow{
		{SourceID: "2", Name: base.Name, Path: base.Path, RootID: base.RootID, RelativePath: base.RelativePath, RootRevision: base.RootRevision, Verified: base.Verified, Host: base.Host},
		{SourceID: base.SourceID, Name: "Other", Path: base.Path, RootID: base.RootID, RelativePath: base.RelativePath, RootRevision: base.RootRevision, Verified: base.Verified, Host: base.Host},
		{SourceID: base.SourceID, Name: base.Name, Path: "/data/other", RootID: base.RootID, RelativePath: base.RelativePath, RootRevision: base.RootRevision, Verified: base.Verified, Host: base.Host},
		{SourceID: base.SourceID, Name: base.Name, Path: base.Path, RootID: "other", RelativePath: base.RelativePath, RootRevision: base.RootRevision, Verified: base.Verified, Host: base.Host},
		{SourceID: base.SourceID, Name: base.Name, Path: base.Path, RootID: base.RootID, RelativePath: "other", RootRevision: base.RootRevision, Verified: base.Verified, Host: base.Host},
		{SourceID: base.SourceID, Name: base.Name, Path: base.Path, RootID: base.RootID, RelativePath: base.RelativePath, RootRevision: 3, Verified: base.Verified, Host: base.Host},
		{SourceID: base.SourceID, Name: base.Name, Path: base.Path, RootID: base.RootID, RelativePath: base.RelativePath, RootRevision: base.RootRevision, Verified: false, Host: base.Host},
		{SourceID: base.SourceID, Name: base.Name, Path: base.Path, RootID: base.RootID, RelativePath: base.RelativePath, RootRevision: base.RootRevision, Verified: base.Verified, Host: "other"},
	}
	seen := map[string]bool{rootDigest(base): true}
	for i, m := range mutants {
		d := rootDigest(m)
		if seen[d] {
			t.Fatalf("mutant %d digest collides with base", i)
		}
		seen[d] = true
	}
}

func TestRootCapabilityRefusals(t *testing.T) {
	base := RootRow{SourceID: "1", Path: "/data/x", RootID: "media", RelativePath: "x", RootRevision: 1, Verified: true}
	cases := []struct {
		name   string
		mutate func(r *RootRow)
		want   string
	}{
		{"escape", func(r *RootRow) { r.RelativePath = "../escape" }, "path_outside_root"},
		{"absolute", func(r *RootRow) { r.RelativePath = "/etc/passwd" }, "path_outside_root"},
		{"dotdot segment", func(r *RootRow) { r.RelativePath = "a/../b" }, "path_outside_root"},
		{"unclean", func(r *RootRow) { r.RelativePath = "a//b" }, "path_outside_root"},
		{"backslash", func(r *RootRow) { r.RelativePath = `a\b` }, "path_outside_root"},
		{"over capability", func(r *RootRow) { r.RelativePath = strings.Repeat("a", maxRootRelativeBytes+1) }, "path_over_capability"},
		{"unmapped", func(r *RootRow) { r.RootID = "" }, "root_unmapped"},
		{"unverified", func(r *RootRow) { r.Verified = false }, "root_unverified"},
		{"no revision", func(r *RootRow) { r.RootRevision = 0 }, "root_revision_missing"},
	}
	for _, tc := range cases {
		r := base
		tc.mutate(&r)
		issues := rootCapabilityIssues(r)
		found := false
		for _, c := range issues {
			if c == tc.want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s: issues %v missing %s", tc.name, issues, tc.want)
		}
		// A capability refusal must block pull in the planner even
		// when digest movement alone would plan a pull.
		fx := rootFixture{
			Baseline: []RootRow{base},
			Local:    []RootLocalRow{{Key: "root:1", SourceID: "1", Name: "x", Revision: 1, Row: base}},
			Remote:   []RootRow{r},
		}
		d := findRootDiff(t, mustPlanRoots(t, fx, "pull"), "root:1")
		if d.Action == "pull" {
			t.Fatalf("%s: planner allowed pull of incapable root: %+v", tc.name, d)
		}
	}
	// Exactly at capability is admissible.
	r := base
	r.RelativePath = strings.Repeat("a", maxRootRelativeBytes)
	if issues := rootCapabilityIssues(r); len(issues) != 0 {
		t.Fatalf("at-capability row issues = %v", issues)
	}
}

func TestTranslateRemoteRoot(t *testing.T) {
	id := int64(3)
	row, err := translateRemoteRoot(rawRemoteRoot{ID: &id, Path: "/data/movies"})
	if err != nil {
		t.Fatal(err)
	}
	if row.SourceID != "3" || row.Path != "/data/movies" || row.RootID != "" {
		t.Fatalf("translated = %+v", row)
	}
	if _, err := translateRemoteRoot(rawRemoteRoot{Path: "/data/x"}); err == nil {
		t.Fatal("missing id accepted")
	}
	if _, err := translateRemoteRoot(rawRemoteRoot{ID: &id}); err == nil {
		t.Fatal("missing path accepted")
	}
	long := strings.Repeat("a", maxRootSourcePathBytes+1)
	if _, err := translateRemoteRoot(rawRemoteRoot{ID: &id, Path: long}); err == nil {
		t.Fatal("over-cap path accepted")
	}
}

func TestDecodeRootSourceRefusesUnknownFields(t *testing.T) {
	var rows []rawRemoteRoot
	if err := decodeRootSource([]byte(`[{"id":1,"path":"/x","bogus":true}]`), &rows); err == nil {
		t.Fatal("unknown field accepted")
	}
	if err := decodeRootSource([]byte(`[{"id":1,"path":"/x"}]`), &rows); err != nil {
		t.Fatalf("known shape refused: %v", err)
	}
}

func TestApplyRootMappingsOverlayOnly(t *testing.T) {
	rows := []RootRow{{SourceID: "1", Path: "/data/a"}, {SourceID: "2", Path: "/data/b"}}
	applyRootMappings(rows, []RootMappingInput{
		{SourceID: "1", RootID: "media", RelativePath: "a", RootRevision: 2, Verified: true},
		{SourceID: "9", RootID: "media", RelativePath: "ghost", RootRevision: 1, Verified: true},
	})
	if rows[0].RootID != "media" || !rows[0].Verified {
		t.Fatalf("mapped row = %+v", rows[0])
	}
	if rows[1].RootID != "" {
		t.Fatalf("unlisted row gained a mapping: %+v", rows[1])
	}
	if issues := rootCapabilityIssues(rows[1]); len(issues) == 0 {
		t.Fatal("unmapped row has no capability issue")
	}
}
