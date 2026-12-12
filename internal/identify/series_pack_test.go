// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
)

func sha(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

func packFixture() ([]SeriesPackMember, []SeriesPackTarget, SeriesPackPolicy) {
	targets := []SeriesPackTarget{
		{SeriesEpisodeKey{SlotID: 11, EpisodeID: 101, Season: 1, Number: 1}},
		{SeriesEpisodeKey{SlotID: 11, EpisodeID: 102, Season: 1, Number: 2}},
		{SeriesEpisodeKey{SlotID: 11, EpisodeID: 103, Season: 1, Number: 3}},
		{SeriesEpisodeKey{SlotID: 11, EpisodeID: 201, Season: 2, Number: 1}},
		{SeriesEpisodeKey{SlotID: 11, EpisodeID: 901, Season: 0, Number: 1}},                     // special
		{SeriesEpisodeKey{SlotID: 12, EpisodeID: 101, Season: 1, Number: 1}},                     // second slot, same episode
		{SeriesEpisodeKey{SlotID: 11, EpisodeID: 104, RequiredPartID: 55, Season: 1, Number: 4}}, // required part
	}
	mk := func(ord, slot int64, file string, claims []SeriesEpisodeClaim, quality string) SeriesPackMember {
		return SeriesPackMember{Ordinal: ord, SlotID: slot, Filename: file, RelativePath: "incoming/" + file,
			SizeBytes: 12, SourceSHA256: sha(file), Quality: quality, Claims: claims}
	}
	members := []SeriesPackMember{
		mk(1, 11, "a.mkv", []SeriesEpisodeClaim{{Season: 1, Number: 1}}, "1080p"),
		mk(2, 11, "b.mkv", []SeriesEpisodeClaim{{Season: 2, Number: 1}}, "1080p"),
		mk(3, 12, "c.mkv", []SeriesEpisodeClaim{{Season: 1, Number: 1}}, "1080p"),
		mk(4, 11, "d.mkv", []SeriesEpisodeClaim{{Season: 0, Number: 1}}, "1080p"),
		mk(5, 11, "e.mkv", []SeriesEpisodeClaim{{Season: 1, Number: 2}}, "480p"),  // quality held
		mk(6, 11, "f.mkv", []SeriesEpisodeClaim{{EpisodeID: 104}}, "1080p"),       // required part missing
		mk(7, 11, "g.mkv", []SeriesEpisodeClaim{{Season: 9, Number: 9}}, "1080p"), // outside scope
		mk(8, 11, "h.mkv", []SeriesEpisodeClaim{{Season: 1, Number: 3}}, "1080p"),
	}
	members[7].AmbiguousReason = "two_contexts" // ambiguous sibling held
	policy := SeriesPackPolicy{TitleID: 1, WorkID: 7, Revision: 3, SeriesFolder: "Neutral Show", AllowedQualities: []string{"1080p"}}
	return members, targets, policy
}

func TestSeriesPackPlanIndependentProgress(t *testing.T) {
	members, targets, policy := packFixture()
	plan, err := BuildSeriesPackPlan(members, targets, policy)
	if err != nil {
		t.Fatal(err)
	}
	wantEligible := map[int64]string{1: PackEligible, 2: PackEligible, 3: PackEligible, 4: PackEligible,
		5: PackHeld, 6: PackHeld, 7: PackHeld, 8: PackHeld}
	for _, m := range plan.Members {
		if got := wantEligible[m.Member.Ordinal]; m.Disposition != got {
			t.Fatalf("ordinal %d disposition=%s (%s) want %s", m.Member.Ordinal, m.Disposition, m.Reason, got)
		}
	}
	byOrd := map[int64]SeriesMemberPlan{}
	for _, m := range plan.Members {
		byOrd[m.Member.Ordinal] = m
	}
	if byOrd[5].Reason != PackReasonQuality || byOrd[6].Reason != PackReasonRequiredPart ||
		byOrd[7].Reason != PackReasonOutsideScope || byOrd[8].Reason != PackReasonAmbiguous {
		t.Fatalf("reasons: %+v", plan.Members)
	}
	// Complete accepted membership: 7 targets, 4 eligible-covered, 3 remaining.
	if len(plan.Accepted) != 7 || len(plan.EligibleKeys) != 4 || len(plan.RemainingKeys) != 3 {
		t.Fatalf("accepted=%d eligible=%d remaining=%d", len(plan.Accepted), len(plan.EligibleKeys), len(plan.RemainingKeys))
	}
	if plan.Complete() {
		t.Fatal("partial pack claims complete")
	}
	// Both slots cover S01E01 independently; special (season 0) is eligible.
	if !keySet(plan.EligibleKeys)[SeriesEpisodeKey{SlotID: 12, EpisodeID: 101, Season: 1, Number: 1}] {
		t.Fatalf("second slot missing from eligible: %v", plan.EligibleKeys)
	}
	// Hashes: stable for identical inputs, sensitive to source and policy.
	again, _ := BuildSeriesPackPlan(members, targets, policy)
	if again.PlanSHA256 != plan.PlanSHA256 || again.InputSHA256 != plan.InputSHA256 ||
		again.SourceSHA256 != plan.SourceSHA256 || again.PolicySHA256 != plan.PolicySHA256 {
		t.Fatal("identical inputs give different hashes")
	}
	changed := append([]SeriesPackMember(nil), members...)
	changed[0].SourceSHA256 = sha("other")
	cplan, _ := BuildSeriesPackPlan(changed, targets, policy)
	if cplan.SourceSHA256 == plan.SourceSHA256 || cplan.InputSHA256 == plan.InputSHA256 {
		t.Fatal("source change did not change source/input hash")
	}
	policy2 := policy
	policy2.Revision++
	pplan, _ := BuildSeriesPackPlan(members, targets, policy2)
	if pplan.PolicySHA256 == plan.PolicySHA256 {
		t.Fatal("policy change did not change policy hash")
	}
	// Duplicate claim holds both claimants, never publishes twice.
	dup := []SeriesPackMember{members[0], members[0]}
	dup[1].Ordinal = 99
	dplan, _ := BuildSeriesPackPlan(dup, targets, policy)
	for _, m := range dplan.Members {
		if m.Disposition != PackHeld || m.Reason != PackReasonConflict {
			t.Fatalf("duplicate claimant published: %+v", m)
		}
	}
}

type packFixtureLine struct {
	Filename string `json:"filename"`
	Season   int    `json:"season"`
	Numbers  []int  `json:"numbers"`
}

func TestSeriesPackFilenameClaims(t *testing.T) {
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "import", "series-pack.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	raw := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(raw) != 5 {
		t.Fatalf("fixture lines=%d want 5", len(raw))
	}
	for _, line := range raw {
		var fx packFixtureLine
		if err := json.Unmarshal([]byte(line), &fx); err != nil {
			t.Fatal(err)
		}
		claims, reason := SeriesClaimsFromFilename(parser, fx.Filename)
		if reason != "" || len(claims) != len(fx.Numbers) {
			t.Fatalf("%s claims=%v reason=%q", fx.Filename, claims, reason)
		}
		for i, c := range claims {
			if c.Season != fx.Season || c.Number != fx.Numbers[i] {
				t.Fatalf("%s claim %d = %+v want s%de%d", fx.Filename, i, c, fx.Season, fx.Numbers[i])
			}
		}
	}
}

func TestSeriesImportPackPublishesEligibleWithReceipts(t *testing.T) {
	members, targets, policy := packFixture()
	plan, err := BuildSeriesPackPlan(members, targets, policy)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	root := t.TempDir()
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	// Real source bytes for every member; member 1 (eligible) is then removed
	// so its placement fails while later eligible siblings still publish.
	for _, m := range members {
		p := filepath.Join(root, filepath.FromSlash(m.RelativePath))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(m.Filename), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	realHash := map[int64]string{}
	for _, m := range members {
		data, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(m.RelativePath)))
		realHash[m.Ordinal] = sha(string(data))
	}
	for i := range members {
		members[i].SourceSHA256 = realHash[members[i].Ordinal]
		members[i].SizeBytes = int64(len(plan.Members[i].Member.Filename))
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(members[0].RelativePath))); err != nil {
		t.Fatal(err)
	}
	plan, err = BuildSeriesPackPlan(members, targets, policy)
	if err != nil {
		t.Fatal(err)
	}
	placer := fileplace.NewPlacer(reg, nil)
	progress, err := PublishSeriesPack(ctx, plan, placer, reg)
	if err != nil {
		t.Fatal(err)
	}
	byOrd := map[int64]SeriesPackMemberResult{}
	for _, r := range progress.Results {
		byOrd[r.Ordinal] = r
	}
	if byOrd[1].Disposition != "held" || byOrd[1].Reason != "place_failed" {
		t.Fatalf("missing-source member = %+v, want held/place_failed", byOrd[1])
	}
	for _, ord := range []int64{2, 3, 4} {
		r := byOrd[ord]
		if r.Disposition != "published" || r.ReceiptSHA256 == "" || r.BytesWritten == 0 {
			t.Fatalf("ordinal %d = %+v, want published with receipt", ord, r)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(r.Destination)))
		if err != nil {
			t.Fatalf("ordinal %d destination: %v", ord, err)
		}
		if sha(string(data)) != r.ReceiptSHA256 {
			t.Fatalf("ordinal %d receipt hash %s != destination bytes %s", ord, r.ReceiptSHA256, sha(string(data)))
		}
	}
	for _, ord := range []int64{5, 6, 7, 8} {
		if byOrd[ord].Disposition != "held" {
			t.Fatalf("held ordinal %d published: %+v", ord, byOrd[ord])
		}
	}
	if len(progress.PublishedKeys) != 3 || len(progress.RemainingKeys) != 4 {
		t.Fatalf("published=%d remaining=%d want 3/4", len(progress.PublishedKeys), len(progress.RemainingKeys))
	}
	if progress.PlanSHA256 != plan.PlanSHA256 || progress.SourceSHA256 != plan.SourceSHA256 || progress.PolicySHA256 != plan.PolicySHA256 {
		t.Fatalf("progress hashes do not carry plan hashes: %+v vs %s/%s/%s", progress, plan.SourceSHA256, plan.PolicySHA256, plan.PlanSHA256)
	}
}
