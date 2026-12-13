package interop

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type delayFixture struct {
	Baseline []DelayReleaseRow      `json:"baseline"`
	Local    []DelayReleaseLocalRow `json:"local"`
	Remote   []DelayReleaseRow      `json:"remote"`
}

func loadDelayFixture(t *testing.T) delayFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_delay.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx delayFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

func findDelayDiff(t *testing.T, diffs []DelayReleaseFieldDiff, sourceID string) DelayReleaseFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == sourceID {
			return d
		}
	}
	t.Fatalf("diff %s not found in %+v", sourceID, diffs)
	return DelayReleaseFieldDiff{}
}

func mustPlanDelay(t *testing.T, fx delayFixture, mode string) []DelayReleaseFieldDiff {
	t.Helper()
	diffs, err := PlanDelayRelease("inst-1", mode, nil, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	return diffs
}

func TestPlanDelayReleaseFourModes(t *testing.T) {
	fx := loadDelayFixture(t)
	pull := mustPlanDelay(t, fx, "pull")
	if d := findDelayDiff(t, pull, "delay:1"); d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("delay:1 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "delay:2"); d.Change != "local_only" || d.Action != "skip_mode" {
		t.Fatalf("delay:2 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "release:3"); d.Change != "both_changed" || d.Action != "conflict" {
		t.Fatalf("release:3 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "release:1"); d.Change != "unchanged" || d.Action != "none" {
		t.Fatalf("release:1 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "delay:5"); d.Change != "unmapped" || d.Action != "blocked_unmapped" {
		t.Fatalf("delay:5 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "delay:7"); d.Action != "blocked_unsupported" || !strings.Contains(strings.Join(d.Unsupported, ","), "remote_deletion_unsupported") {
		t.Fatalf("delay:7 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "delay:6"); d.Action != "blocked_unsupported" || len(d.Unsupported) == 0 {
		t.Fatalf("delay:6 pull = %+v", d)
	}
	if d := findDelayDiff(t, pull, "local:release:Mine"); d.Action != "none_retained" || !d.Unmanaged {
		t.Fatalf("unmanaged pull = %+v", d)
	}

	push := mustPlanDelay(t, fx, "push")
	if d := findDelayDiff(t, push, "delay:2"); d.Action != "push" {
		t.Fatalf("delay:2 push = %+v", d)
	}
	if d := findDelayDiff(t, push, "delay:1"); d.Action != "skip_mode" {
		t.Fatalf("delay:1 push = %+v", d)
	}

	off := mustPlanDelay(t, fx, "off")
	if d := findDelayDiff(t, off, "delay:1"); d.Action != "skip_mode" {
		t.Fatalf("delay:1 off = %+v", d)
	}
	if d := findDelayDiff(t, off, "local:release:Mine"); d.Action != "none_retained" {
		t.Fatalf("unmanaged off = %+v", d)
	}

	twoWay := mustPlanDelay(t, fx, "two_way")
	if d := findDelayDiff(t, twoWay, "delay:1"); d.Action != "pull" {
		t.Fatalf("delay:1 two_way = %+v", d)
	}
	if d := findDelayDiff(t, twoWay, "delay:2"); d.Action != "push" {
		t.Fatalf("delay:2 two_way = %+v", d)
	}
}

func TestPlanDelayReleaseStructuralFields(t *testing.T) {
	fx := loadDelayFixture(t)
	diffs := mustPlanDelay(t, fx, "two_way")
	d := findDelayDiff(t, diffs, "delay:1")
	found := false
	for _, f := range d.Fields {
		if f.Field == "torrentDelayMinutes" && f.Local == "30" && f.Remote == "45" {
			found = true
		}
	}
	if !found {
		t.Fatalf("delay:1 fields = %+v", d.Fields)
	}
	d = findDelayDiff(t, diffs, "release:3")
	found = false
	for _, f := range d.Fields {
		if f.Field == "indexerSourceIds" && f.Local == "6" && f.Remote == "9" {
			found = true
		}
	}
	if !found {
		t.Fatalf("release:3 fields = %+v", d.Fields)
	}
	// Delay and release source id 1 are distinct profiles.
	if findDelayDiff(t, diffs, "delay:1").Kind != "delay" || findDelayDiff(t, diffs, "release:1").Kind != "release" {
		t.Fatal("kind namespaces collapsed")
	}
}

func TestPlanDelayReleaseSelectedScopeOnly(t *testing.T) {
	fx := loadDelayFixture(t)
	diffs, err := PlanDelayRelease("inst-1", "pull", []string{"delay:1"}, fx.Baseline, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].SourceID != "delay:1" {
		t.Fatalf("selected diffs = %+v", diffs)
	}
}

func TestPlanDelayReleaseFirstSyncAdoptsLocal(t *testing.T) {
	fx := loadDelayFixture(t)
	diffs, err := PlanDelayRelease("inst-1", "pull", nil, nil, fx.Local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findDelayDiff(t, diffs, "delay:1"); d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("first sync delay:1 = %+v", d)
	}
}

func TestBuildDelayReleaseSnapshotBoundaries(t *testing.T) {
	delay := DelayReleaseRow{Kind: "delay", SourceID: "1", Name: "D", UsenetDelayMinutes: 60}
	release := DelayReleaseRow{Kind: "release", SourceID: "1", Name: "R", Enabled: true, ReleaseKind: "series"}
	// Same numeric id in both kinds is two profiles, not a duplicate.
	if _, err := BuildDelayReleaseSnapshot("inst-1", []DelayReleaseRow{delay, release}, true); err != nil {
		t.Fatalf("mixed kinds: %v", err)
	}
	if _, err := BuildDelayReleaseSnapshot("inst-1", []DelayReleaseRow{delay, delay}, true); err == nil {
		t.Fatal("duplicate delay:1 accepted")
	}
	if _, err := BuildDelayReleaseSnapshot("inst-1", []DelayReleaseRow{delay}, false); err == nil {
		t.Fatal("incomplete snapshot accepted")
	}
	bad := delay
	bad.UsenetDelayMinutes = maxDelayMinutes + 1
	if _, err := BuildDelayReleaseSnapshot("inst-1", []DelayReleaseRow{bad}, true); err == nil {
		t.Fatal("over-bound delay accepted")
	}
	badRel := release
	badRel.RequiredTerms = []DelayTermRow{{Text: strings.Repeat("x", 4097), Match: "substring"}}
	if _, err := BuildDelayReleaseSnapshot("inst-1", []DelayReleaseRow{badRel}, true); err == nil {
		t.Fatal("over-bound term accepted")
	}
}

// Every material field must move the digest: a dropped delay minute,
// flipped bypass, changed score, term, indexer or grace value is a
// field-loss mutant the diff must catch.
func TestDelayReleaseDigestCatchesFieldLoss(t *testing.T) {
	score, grace := int64(5), int64(-2)
	base := DelayReleaseRow{
		Kind: "delay", SourceID: "1", Name: "D", Global: true, UsenetEnabled: true,
		TorrentEnabled: true, PreferredProtocol: "usenet", UsenetDelayMinutes: 60,
		TorrentDelayMinutes: 30, BypassHighestQuality: true, BypassFormatScore: true,
		MinimumFormatScore: &score, Order: 3, Tags: []string{"10"},
	}
	mutations := []func(r *DelayReleaseRow){
		func(r *DelayReleaseRow) { r.Name = "E" },
		func(r *DelayReleaseRow) { r.Global = false },
		func(r *DelayReleaseRow) { r.UsenetEnabled = false },
		func(r *DelayReleaseRow) { r.TorrentEnabled = false },
		func(r *DelayReleaseRow) { r.PreferredProtocol = "torrent" },
		func(r *DelayReleaseRow) { r.UsenetDelayMinutes = 61 },
		func(r *DelayReleaseRow) { r.TorrentDelayMinutes = 31 },
		func(r *DelayReleaseRow) { r.BypassHighestQuality = false },
		func(r *DelayReleaseRow) { r.BypassFormatScore = false },
		func(r *DelayReleaseRow) { r.MinimumFormatScore = nil },
		func(r *DelayReleaseRow) { r.Order = 4 },
		func(r *DelayReleaseRow) { r.Tags = []string{"11"} },
		func(r *DelayReleaseRow) { r.Unsupported = []string{"minimum_age_unsupported"} },
	}
	for i, mut := range mutations {
		r := base
		mut(&r)
		if delayReleaseDigest(r) == delayReleaseDigest(base) {
			t.Fatalf("delay mutation %d did not move digest", i)
		}
	}
	rel := DelayReleaseRow{
		Kind: "release", SourceID: "1", Name: "R", Enabled: true, ReleaseKind: "series",
		RequiredTerms:    []DelayTermRow{{Text: "a", Match: "substring"}},
		IgnoredTerms:     []DelayTermRow{{Text: "b", Match: "regex", Flags: "i"}},
		IndexerSourceIDs: []string{"7"}, Tags: []string{"1"}, ExcludedTags: []string{"2"},
		AirDateGraceHours: &grace, EarlyPackDays: nil,
	}
	zero := int64(0)
	relMutations := []func(r *DelayReleaseRow){
		func(r *DelayReleaseRow) { r.Enabled = false },
		func(r *DelayReleaseRow) { r.ReleaseKind = "movie" },
		func(r *DelayReleaseRow) { r.RequiredTerms[0].Text = "z" },
		func(r *DelayReleaseRow) { r.IgnoredTerms[0].Match = "substring" },
		func(r *DelayReleaseRow) { r.IgnoredTerms[0].Flags = "" },
		func(r *DelayReleaseRow) { r.IndexerSourceIDs = []string{"8"} },
		func(r *DelayReleaseRow) { r.Tags = nil },
		func(r *DelayReleaseRow) { r.ExcludedTags = nil },
		func(r *DelayReleaseRow) { r.AirDateGraceHours = &zero },
		func(r *DelayReleaseRow) { r.EarlyPackDays = &zero },
	}
	for i, mut := range relMutations {
		r := rel
		// Copy slices so mutations cannot leak into the base row.
		r.RequiredTerms = append([]DelayTermRow{}, rel.RequiredTerms...)
		r.IgnoredTerms = append([]DelayTermRow{}, rel.IgnoredTerms...)
		mut(&r)
		if delayReleaseDigest(r) == delayReleaseDigest(rel) {
			t.Fatalf("release mutation %d did not move digest", i)
		}
	}
}

func TestTranslateRemoteDelayUnitsAndUnsupported(t *testing.T) {
	row, err := translateRemoteDelay(rawRemoteDelay{
		ID: new(int64(1)), Name: "D", Global: new(true), UsenetEnabled: new(true), TorrentEnabled: new(false),
		PreferredProtocol: "torrent", UsenetDelaySeconds: new(int64(5400)), TorrentDelaySeconds: new(int64(1800)),
		BypassHighestQuality: new(true), MinimumFormatScore: new(int64(-5)), Order: new(int64(2)),
		Tags: []int64{10, 11},
	})
	if err != nil {
		t.Fatal(err)
	}
	if row.UsenetDelayMinutes != 90 || row.TorrentDelayMinutes != 30 || len(row.Unsupported) != 0 {
		t.Fatalf("exact seconds row = %+v", row)
	}
	if row.Tags[0] != "10" || row.MinimumFormatScore == nil || *row.MinimumFormatScore != -5 {
		t.Fatalf("tags/score = %+v", row)
	}

	// Nonintegral seconds are unsupported, never rounded to minutes.
	row, err = translateRemoteDelay(rawRemoteDelay{
		ID: new(int64(2)), Name: "D", UsenetEnabled: new(true), TorrentEnabled: new(true),
		UsenetDelaySeconds: new(int64(5430)), MinimumAgeSeconds: new(int64(3600)),
		PreferredProtocol: "bogus",
	})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(row.Unsupported, ",")
	for _, code := range []string{"usenet_delay_seconds_unsupported", "minimum_age_unsupported", "preferred_protocol_unsupported"} {
		if !strings.Contains(joined, code) {
			t.Fatalf("missing %s in %v", code, row.Unsupported)
		}
	}
	if row.PreferredProtocol != "bogus" {
		t.Fatalf("unknown protocol not preserved: %q", row.PreferredProtocol)
	}

	// Zero minimum age carries no source-only semantics to drop.
	row, _ = translateRemoteDelay(rawRemoteDelay{
		ID: new(int64(3)), Name: "D", UsenetEnabled: new(true), TorrentEnabled: new(true),
		MinimumAgeSeconds: new(int64(0)),
	})
	if strings.Contains(strings.Join(row.Unsupported, ","), "minimum_age_unsupported") {
		t.Fatalf("zero minimum age marked unsupported: %v", row.Unsupported)
	}
}

func TestTranslateRemoteReleaseTermsAndIndexers(t *testing.T) {
	movie, err := translateRemoteRelease(rawRemoteRelease{
		ID: new(int64(1)), Name: "M", Enabled: new(true), Kind: new("movie"),
		RequiredTerms:     []rawRemoteTerm{{Text: "2160p", Match: "substring"}},
		IgnoredTerms:      []rawRemoteTerm{{Text: "cam", Match: "regex", Flags: "ix"}},
		IndexerID:         new(int64(4)),
		AirDateGraceHours: new(int64(-12)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(movie.IndexerSourceIDs) != 1 || movie.IndexerSourceIDs[0] != "4" {
		t.Fatalf("movie single indexer = %+v", movie.IndexerSourceIDs)
	}
	if !strings.Contains(strings.Join(movie.Unsupported, ","), "term_flags_unsupported") {
		t.Fatalf("unknown regex flag x not unsupported: %v", movie.Unsupported)
	}
	if movie.AirDateGraceHours == nil || *movie.AirDateGraceHours != -12 {
		t.Fatalf("signed grace not preserved: %+v", movie.AirDateGraceHours)
	}

	// A movie indexer set and a series single indexer are distinct
	// semantics; both stay explicit unsupported, never normalized.
	movieSet, _ := translateRemoteRelease(rawRemoteRelease{
		ID: new(int64(2)), Name: "M", Enabled: new(true), Kind: new("movie"), IndexerIDs: []int64{1, 2},
	})
	if !strings.Contains(strings.Join(movieSet.Unsupported, ","), "movie_indexer_set_unsupported") {
		t.Fatalf("movie set = %v", movieSet.Unsupported)
	}
	seriesSingle, _ := translateRemoteRelease(rawRemoteRelease{
		ID: new(int64(3)), Name: "S", Enabled: new(true), Kind: new("series"), IndexerID: new(int64(1)),
		PreferredTerms: []rawRemoteTerm{{Text: "hdr", Match: "substring"}},
	})
	joined := strings.Join(seriesSingle.Unsupported, ",")
	if !strings.Contains(joined, "series_single_indexer_unsupported") || !strings.Contains(joined, "preferred_terms_unsupported") {
		t.Fatalf("series unsupported = %v", seriesSingle.Unsupported)
	}

	// Bare string terms are substrings; unknown match kinds survive.
	row, _ := translateRemoteRelease(rawRemoteRelease{
		ID: new(int64(4)), Name: "S", Enabled: new(true), Kind: new("series"),
		RequiredTerms: []rawRemoteTerm{{Text: "foo", Match: "glob"}},
	})
	if row.RequiredTerms[0].Match != "glob" || !strings.Contains(strings.Join(row.Unsupported, ","), "term_match_unsupported") {
		t.Fatalf("unknown match = %+v %v", row.RequiredTerms, row.Unsupported)
	}
	var term rawRemoteTerm
	if err := json.Unmarshal([]byte(`"bare"`), &term); err != nil || term.Match != "substring" || term.Text != "bare" {
		t.Fatalf("bare term = %+v err=%v", term, err)
	}
	if err := json.Unmarshal([]byte(`{"text":"a","match":"regex","flags":"i","bogus":1}`), &term); err == nil {
		t.Fatal("unknown term field accepted")
	}
}

func TestDecodeDelaySourceRefusesUnknownFields(t *testing.T) {
	var delays []rawRemoteDelay
	if err := decodeDelaySource([]byte(`[{"id":1,"name":"D","surprise":true}]`), &delays); err == nil {
		t.Fatal("unknown delay field accepted")
	}
	if err := decodeDelaySource([]byte(`[{"id":1,"name":"D","usenetEnabled":true}]`), &delays); err != nil {
		t.Fatalf("known delay fields refused: %v", err)
	}
}
