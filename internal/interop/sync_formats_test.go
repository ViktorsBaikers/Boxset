package interop

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

type formatsFixture struct {
	Baseline []FormatRow      `json:"baseline"`
	Local    []FormatLocalRow `json:"local"`
	Remote   []FormatRow      `json:"remote"`
}

func loadFormatsFixture(t *testing.T) formatsFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_formats.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx formatsFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func findFormatDiff(t *testing.T, diffs []FormatsFieldDiff, sourceID string) FormatsFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == sourceID {
			return d
		}
	}
	t.Fatalf("diff %s missing in %+v", sourceID, diffs)
	return FormatsFieldDiff{}
}

func TestPlanFormatsFourModes(t *testing.T) {
	fx := loadFormatsFixture(t)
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
		diffs, err := PlanFormats("inst", c.mode, nil, fx.Baseline, fx.Local, fx.Remote)
		if err != nil {
			t.Fatalf("mode %s: %v", c.mode, err)
		}
		d := findFormatDiff(t, diffs, c.sourceID)
		if d.Change != c.change || d.Action != c.want {
			t.Fatalf("mode=%s id=%s = %s/%s, want %s/%s", c.mode, c.sourceID, d.Change, d.Action, c.change, c.want)
		}
	}
}

func TestPlanFormatsStructuralFields(t *testing.T) {
	fx := loadFormatsFixture(t)
	diffs, err := PlanFormats("inst", "pull", nil, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	hd := findFormatDiff(t, diffs, "1")
	var rename, negated bool
	for _, f := range hd.Fields {
		if f.Field == "includeWhenRenaming" && f.Local == "false" && f.Remote == "true" {
			rename = true
		}
		if f.Field == "conditions.c" && strings.Contains(f.Remote, "negate") && strings.Contains(f.Remote, "1080p") {
			negated = true
		}
	}
	if !rename || !negated {
		t.Fatalf("HD structural fields = %+v, want rename flag and negated condition", hd.Fields)
	}
	if len(hd.Conditions) != 3 {
		t.Fatalf("HD conditions = %+v, want all three bodies in preview", hd.Conditions)
	}
	eleven := findFormatDiff(t, diffs, "6")
	if len(eleven.Unsupported) == 0 || eleven.Unsupported[0] != "condition_evaluator_unbuilt" {
		t.Fatalf("eleven unsupported = %v, want condition_evaluator_unbuilt first", eleven.Unsupported)
	}
	gone := findFormatDiff(t, diffs, "7")
	if gone.Action != "blocked_unsupported" {
		t.Fatalf("remote-deleted format action = %s, want blocked_unsupported", gone.Action)
	}
	mine := findFormatDiff(t, diffs, "local:Mine")
	if !mine.Unmanaged || mine.Mapped {
		t.Fatalf("local-only format = %+v, want unmanaged/unmapped", mine)
	}
}

func TestPlanFormatsSelectedScopeOnly(t *testing.T) {
	fx := loadFormatsFixture(t)
	diffs, err := PlanFormats("inst", "two_way", []string{"3"}, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].SourceID != "3" || diffs[0].Action != "conflict" {
		t.Fatalf("selected scope diffs = %+v, want only conflicting format 3", diffs)
	}
}

func TestPlanFormatsFirstSyncAdoptsLocal(t *testing.T) {
	fx := loadFormatsFixture(t)
	diffs, err := PlanFormats("inst", "pull", nil, nil, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	hd := findFormatDiff(t, diffs, "1")
	if hd.Change != "remote_only" || hd.Baseline == nil || hd.Local == nil || *hd.Baseline != *hd.Local {
		t.Fatalf("first-sync HD = %+v, want local adopted as baseline, remote_only", hd)
	}
}

func TestBuildFormatsSnapshotBoundaries(t *testing.T) {
	cond := FormatConditionRow{ID: "a", Name: "HDTV", Kind: "ReleaseTitle", Required: true, Pattern: "hdtv"}
	row := FormatRow{SourceID: "1", Name: "HD", Conditions: []FormatConditionRow{cond}}
	if _, err := BuildFormatsSnapshot("inst", []FormatRow{row}, false); err == nil {
		t.Fatal("non-complete snapshot admitted")
	}
	if _, err := BuildFormatsSnapshot("inst", []FormatRow{row, row}, true); err == nil {
		t.Fatal("duplicate source id admitted")
	}
	many := row
	many.Conditions = make([]FormatConditionRow, 33)
	for i := range many.Conditions {
		many.Conditions[i] = cond
	}
	if _, err := BuildFormatsSnapshot("inst", []FormatRow{many}, true); err == nil {
		t.Fatal("33-condition format admitted, want canonical limit 32")
	}
	maxPat := row
	maxPat.Conditions = []FormatConditionRow{{ID: "a", Name: "P", Kind: "ReleaseTitle", Pattern: strings.Repeat("x", 8192)}}
	if _, err := BuildFormatsSnapshot("inst", []FormatRow{maxPat}, true); err != nil {
		t.Fatalf("8192-byte pattern refused: %v", err)
	}
	maxPat.Conditions[0].Pattern = strings.Repeat("x", 8193)
	if _, err := BuildFormatsSnapshot("inst", []FormatRow{maxPat}, true); err == nil {
		t.Fatal("8193-byte pattern admitted, want canonical limit 8192")
	}
	snap, err := BuildFormatsSnapshot("inst", []FormatRow{row}, true)
	if err != nil || !snap.Complete || snap.Digest == "" {
		t.Fatalf("snapshot = %+v err=%v, want sealed complete snapshot", snap, err)
	}
}

// Every material field must move the digest: a dropped condition, a
// flipped Required/Negate, a renamed kind, a changed body or the
// rename flag is a field-loss mutant the diff must catch.
func TestFormatDigestCatchesFieldLoss(t *testing.T) {
	base := FormatRow{SourceID: "1", Name: "HD", Conditions: []FormatConditionRow{
		{ID: "a", Name: "H", Kind: "ReleaseTitle", Required: true, Pattern: "hdtv"},
		{ID: "b", Name: "Y", Kind: "Year", Min: new(int64(2020)), Max: new(int64(2024))},
		{ID: "c", Name: "L", Kind: "Language", Values: []string{"en"}},
	}}
	want := formatDigest(base)
	mutants := map[string]func(*FormatRow){
		"negate":        func(r *FormatRow) { r.Conditions[0].Negate = true },
		"required":      func(r *FormatRow) { r.Conditions[1].Required = true },
		"kind":          func(r *FormatRow) { r.Conditions[0].Kind = "Edition" },
		"pattern":       func(r *FormatRow) { r.Conditions[0].Pattern = "sdtv" },
		"values":        func(r *FormatRow) { r.Conditions[2].Values = []string{"fr"} },
		"bounds":        func(r *FormatRow) { r.Conditions[1].Max = new(int64(2025)) },
		"drop":          func(r *FormatRow) { r.Conditions = r.Conditions[:2] },
		"rename_flag":   func(r *FormatRow) { r.IncludeWhenRenaming = true },
		"order":         func(r *FormatRow) { r.Conditions[0], r.Conditions[1] = r.Conditions[1], r.Conditions[0] },
		"quality_token": func(r *FormatRow) { r.Conditions[2].Kind = "QualityModifier" },
	}
	for name, mutate := range mutants {
		r := base
		r.Conditions = append([]FormatConditionRow{}, base.Conditions...)
		mutate(&r)
		if formatDigest(r) == want {
			t.Fatalf("mutant %s left digest unchanged", name)
		}
	}
	// Name-only change joins by name upstream; content digest holds.
	renamed := base
	renamed.Name = "HD2"
	if formatDigest(renamed) != want {
		t.Fatal("name-only change moved content digest")
	}
}

func TestTranslateRemoteFormatUnsupportedFields(t *testing.T) {
	row, err := translateRemoteFormat(rawRemoteFormat{
		ID: new(int64(9)), Name: "Mixed",
		Specifications: []rawRemoteFormatCondition{
			{ID: new(int64(1)), Name: "A", Type: "ReleaseTitle", Required: new(true), Negate: new(false)},
			{ID: new(int64(1)), Name: "B", Type: "Bogus", Required: new(false), Negate: new(true), Pattern: "x"},
			{Name: "C", Type: "Year", Min: new(int64(2030)), Max: new(int64(2020))},
			{Name: "D", Type: "Language"},
			{Name: "E", Type: "QualityModifier", Required: new(true), Negate: new(false), Values: []string{"bluray-1080p"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"pattern_empty": true, "unknown_condition_kind": true,
		"duplicate_condition_id": true, "bounds_inverted": true,
		"values_empty": true, "required_missing": true,
		"negate_missing": true, "condition_evaluator_unbuilt": true,
	}
	for _, c := range row.Unsupported {
		delete(want, c)
	}
	if len(want) > 0 {
		t.Fatalf("unsupported codes = %v, missing %v", row.Unsupported, want)
	}
	if len(row.Conditions) != 5 || row.Conditions[1].Kind != "Bogus" || row.Conditions[1].Negate != true {
		t.Fatalf("translated conditions = %+v, want unknown kind preserved verbatim", row.Conditions)
	}
	// ReleaseTitle-only format: no unsupported codes, evaluator-ready.
	clean, err := translateRemoteFormat(rawRemoteFormat{
		ID: new(int64(10)), Name: "Clean", IncludeWhenRenaming: new(true),
		Specifications: []rawRemoteFormatCondition{
			{ID: new(int64(1)), Name: "HDTV", Type: "ReleaseTitle", Required: new(true), Negate: new(false), Pattern: "hdtv"},
		},
	})
	if err != nil || len(clean.Unsupported) != 0 || !clean.IncludeWhenRenaming {
		t.Fatalf("clean format = %+v err=%v, want no unsupported codes and rename flag kept", clean, err)
	}
	empty, err := translateRemoteFormat(rawRemoteFormat{ID: new(int64(11)), Name: "Empty"})
	if err != nil || len(empty.Unsupported) == 0 {
		t.Fatalf("empty format = %+v err=%v, want conditions_empty unsupported, never silently empty", empty, err)
	}
}

// The supported subset (ReleaseTitle bodies) must evaluate through
// the original evaluator with unchanged grouping semantics.
func TestFormatReleaseTitleEvaluatorBoundary(t *testing.T) {
	fx := loadFormatsFixture(t)
	hd := findFormatDiff(t, mustPlan(t, fx), "1")
	var specs []parse.ConditionSpec
	for _, c := range hd.Conditions {
		if c.Kind != "ReleaseTitle" {
			t.Fatalf("HD condition kind = %s, want ReleaseTitle only in evaluator subset", c.Kind)
		}
		specs = append(specs, parse.ConditionSpec{Pattern: c.Pattern, Negate: c.Negate, Required: c.Required})
	}
	p, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := p.CompileFormats(ctx, 1, []parse.FormatSpec{{ID: "1", Conditions: specs}}); err != nil {
		t.Fatal(err)
	}
	cases := map[string]parse.Outcome{
		"Show.HDTV.720p":   parse.OutcomeMatched,
		"Show.HDTV.1080p":  parse.OutcomeNotMatched,
		"Show.WEBDL.720p":  parse.OutcomeNotMatched,
		"Show.BluRay.720p": parse.OutcomeNotMatched,
	}
	for name, want := range cases {
		results, err := p.Evaluate(ctx, name)
		if err != nil {
			t.Fatalf("evaluate %s: %v", name, err)
		}
		if len(results) != 1 || results[0].Outcome != want {
			t.Fatalf("evaluate %s = %+v, want outcome %d", name, results, want)
		}
	}
}

func mustPlan(t *testing.T, fx formatsFixture) []FormatsFieldDiff {
	t.Helper()
	diffs, err := PlanFormats("inst", "pull", nil, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	return diffs
}
