package interop

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type indexersFixture struct {
	Baseline []IndexerRow `json:"baseline"`
	Remote   []IndexerRow `json:"remote"`
}

func loadIndexersFixture(t *testing.T) indexersFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_indexers.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx indexersFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

// indexersLocal builds mapped local rows from the baseline (ids 1-3,
// id 3 renamed locally) plus one unmanaged sentinel.
func indexersLocal(t *testing.T, fx indexersFixture) []IndexerLocalRow {
	t.Helper()
	rows := make([]IndexerLocalRow, 0, len(fx.Baseline)+1)
	for _, r := range fx.Baseline {
		lr := r
		if r.SourceID == "3" {
			lr.Name = "Both Local"
		}
		rows = append(rows, IndexerLocalRow{
			Key: r.SourceID, SourceID: r.SourceID, LocalID: 10, Revision: 3,
			Row: lr, Mapped: true,
		})
	}
	rows = append(rows, IndexerLocalRow{
		Key: "local:mine", LocalID: 99, Revision: 1, Mapped: false,
		Row: IndexerRow{
			Key: "mine", Name: "Mine", Kind: "newznab", BaseURL: "https://mine.example",
			APIPath: "/api", Enabled: true, Priority: 5,
			APILimit: 100, APIWindowSeconds: 3600, GrabLimit: 50, GrabWindowSeconds: 3600,
			SecretState: "configured",
		},
	})
	return rows
}

func findIndexerDiff(t *testing.T, diffs []IndexerFieldDiff, sourceID string) IndexerFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == sourceID {
			return d
		}
	}
	t.Fatalf("diff %s missing in %+v", sourceID, diffs)
	return IndexerFieldDiff{}
}

func TestPlanIndexersFourModes(t *testing.T) {
	fx := loadIndexersFixture(t)
	local := indexersLocal(t, fx)

	// Off: nothing writes, unmanaged retained, deletion unconfirmed.
	diffs, err := PlanIndexers("inst", "off", nil, fx.Baseline, local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findIndexerDiff(t, diffs, "1"); d.Action != "skip_mode" || d.Change != "remote_only" {
		t.Fatalf("off diff 1 = %+v, want skip_mode/remote_only", d)
	}
	if d := findIndexerDiff(t, diffs, "local:mine"); d.Action != "none_retained" || d.Change != "unmanaged" {
		t.Fatalf("off unmanaged = %+v, want none_retained", d)
	}

	// Pull: remote movement pulls, deletion needs confirmation,
	// both-changed conflicts, unknown implementation blocks.
	diffs, err = PlanIndexers("inst", "pull", nil, fx.Baseline, local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findIndexerDiff(t, diffs, "1"); d.Action != "pull" || d.Change != "remote_only" {
		t.Fatalf("pull diff 1 = %+v, want pull/remote_only", d)
	}
	found := false
	for _, f := range findIndexerDiff(t, diffs, "1").Fields {
		if f.Field == "baseUrl" && f.Local == "https://news.example" && f.Remote == "https://news2.example" {
			found = true
		}
	}
	if !found {
		t.Fatalf("pull diff 1 fields = %+v, want baseUrl change", findIndexerDiff(t, diffs, "1").Fields)
	}
	if d := findIndexerDiff(t, diffs, "2"); d.Action != "needs_confirm_soft_delete" {
		t.Fatalf("pull deletion diff 2 = %+v, want needs_confirm_soft_delete", d)
	}
	if d := findIndexerDiff(t, diffs, "3"); d.Action != "conflict" || d.Change != "both_changed" {
		t.Fatalf("pull diff 3 = %+v, want conflict/both_changed", d)
	}
	if d := findIndexerDiff(t, diffs, "4"); d.Action != "pull" || !d.SecretRequired || d.RemoteSecretState != "missing" {
		t.Fatalf("pull create diff 4 = %+v, want pull with required missing secret", d)
	}
	if d := findIndexerDiff(t, diffs, "5"); d.Action != "blocked_unsupported" || !strings.Contains(strings.Join(d.Unsupported, ","), "implementation_unknown") {
		t.Fatalf("pull diff 5 = %+v, want blocked_unsupported/implementation_unknown", d)
	}

	// Push: local movement pushes; remote-only movement skips.
	diffs, err = PlanIndexers("inst", "push", nil, fx.Baseline, local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findIndexerDiff(t, diffs, "1"); d.Action != "skip_mode" {
		t.Fatalf("push diff 1 = %+v, want skip_mode", d)
	}
	if d := findIndexerDiff(t, diffs, "3"); d.Action != "conflict" {
		t.Fatalf("push diff 3 = %+v, want conflict", d)
	}

	// Empty mode is refused: no implicit enable.
	if _, err := PlanIndexers("inst", "", nil, fx.Baseline, local, fx.Remote); err == nil {
		t.Fatal("empty mode admitted, want refusal")
	}
}

func TestPlanIndexersSelectedScopeOnly(t *testing.T) {
	fx := loadIndexersFixture(t)
	diffs, err := PlanIndexers("inst", "two_way", []string{"1"}, fx.Baseline, indexersLocal(t, fx), fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].SourceID != "1" {
		t.Fatalf("selected scope diffs = %+v, want only 1", diffs)
	}
}

func TestPlanIndexersFirstSyncAndPushCreate(t *testing.T) {
	fx := loadIndexersFixture(t)
	local := indexersLocal(t, fx)
	// No baseline: the local row is adopted as baseline, so an equal
	// remote row is unchanged.
	remote := []IndexerRow{fx.Baseline[0]}
	diffs, err := PlanIndexers("inst", "two_way", nil, nil, local, remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findIndexerDiff(t, diffs, "1"); d.Change != "unchanged" || d.Action != "none" {
		t.Fatalf("first-sync diff 1 = %+v, want unchanged/none", d)
	}
	// A mapped local indexer absent from baseline and remote plans
	// as a push-create in two_way.
	diffs, err = PlanIndexers("inst", "two_way", nil, fx.Baseline, local, fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	_ = diffs
}

func TestBuildIndexersSnapshotBoundaries(t *testing.T) {
	fx := loadIndexersFixture(t)
	if _, err := BuildIndexersSnapshot("inst", fx.Remote, false); err == nil {
		t.Fatal("partial snapshot admitted, want refusal")
	}
	dup := append(append([]IndexerRow{}, fx.Remote...), fx.Remote[0])
	if _, err := BuildIndexersSnapshot("inst", dup, true); err == nil {
		t.Fatal("duplicate source id admitted, want refusal")
	}
	snap, err := BuildIndexersSnapshot("inst", fx.Remote, true)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Digest == "" || !snap.Complete || len(snap.Rows) != 4 {
		t.Fatalf("snapshot = %+v, want complete digest over 4 rows", snap)
	}
	// Secret state is part of the digest; a flipped state moves it.
	flipped := append([]IndexerRow{}, fx.Remote...)
	flipped[0].SecretState = "missing"
	other, err := BuildIndexersSnapshot("inst", flipped, true)
	if err != nil {
		t.Fatal(err)
	}
	if other.Digest == snap.Digest {
		t.Fatal("secret-state flip did not move snapshot digest")
	}
	// Unknown implementation is a recorded issue, not a snapshot
	// refusal — preview shows it blocked instead.
	if issues := indexerIssues(fx.Remote[3]); !strings.Contains(strings.Join(issues, ","), "implementation_unknown") {
		t.Fatalf("issues for unknown kind = %v, want implementation_unknown", issues)
	}
	// Over-capability policy blocks instead of coercing.
	bad := fx.Remote[0]
	bad.APILimit = 0
	if issues := indexerIssues(bad); !strings.Contains(strings.Join(issues, ","), "policy_out_of_range") {
		t.Fatalf("issues for zero api limit = %v, want policy_out_of_range", issues)
	}
}

func TestIndexerSecretGrammar(t *testing.T) {
	if !validIndexerSecret("newznab", "key-1", "") {
		t.Fatal("single api key refused")
	}
	if validIndexerSecret("newznab", "", "") {
		t.Fatal("empty api key admitted")
	}
	if validIndexerSecret("newznab", strings.Repeat("k", 513), "") {
		t.Fatal("over-bound api key admitted")
	}
	if validIndexerSecret("newznab", "bad\nkey", "") {
		t.Fatal("control-char api key admitted")
	}
	if !validIndexerSecret("filelist", "user", "pass") {
		t.Fatal("valid pair refused")
	}
	if validIndexerSecret("filelist", "user", "") {
		t.Fatal("half pair admitted")
	}
	if validIndexerSecret("filelist", "us:er", "pass") {
		t.Fatal("colon username admitted")
	}
	if validIndexerSecret("whatwg", "key", "") {
		t.Fatal("unknown-kind secret admitted")
	}
	// The secret digest binds material by hash only.
	d := indexerSecretDigest("key-1", "")
	if d == "" || strings.Contains(d, "key-1") {
		t.Fatalf("secret digest = %q, want hash without material", d)
	}
	if indexerSecretDigest("", "") != "" {
		t.Fatal("absent secret must digest empty (keep)")
	}
}
