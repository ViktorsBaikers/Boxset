package interop

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

type clientsFixture struct {
	Baseline []ClientRow `json:"baseline"`
	Remote   []ClientRow `json:"remote"`
}

func loadClientsFixture(t *testing.T) clientsFixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/sync_clients.json")
	if err != nil {
		t.Fatal(err)
	}
	var fx clientsFixture
	if err := json.Unmarshal(raw, &fx); err != nil {
		t.Fatal(err)
	}
	return fx
}

// clientsLocal builds mapped local rows from the baseline (ids 1-3,
// id 3 renamed locally) plus one unmanaged sentinel. Local rows carry
// a category outside Row, as the store read does.
func clientsLocal(t *testing.T, fx clientsFixture) []ClientLocalRow {
	t.Helper()
	rows := make([]ClientLocalRow, 0, len(fx.Baseline)+1)
	for i, r := range fx.Baseline {
		lr := ClientLocalRow{Key: r.SourceID, SourceID: r.SourceID, LocalID: "cl" + r.SourceID, Revision: int64(i + 1), Row: r, Category: "boxset-cat", Mapped: true}
		if r.SourceID == "3" {
			lr.Row.Name = "Both Local"
			lr.Row.Priority = 6
		}
		rows = append(rows, lr)
	}
	rows = append(rows, ClientLocalRow{
		Key: "local:cl9", LocalID: "cl9", Revision: 1, Category: "boxset-cat",
		Row: ClientRow{Kind: "sabnzbd", Name: "Mine", Implementation: "sabnzbd", Version: "4.0.0", APIVersion: "3",
			Enabled: true, Priority: 5, OriginScheme: "http", OriginHost: "127.0.0.1", OriginPort: 8090,
			Secrets: []ClientSecretState{{Field: "apiKey", State: "configured"}}},
	})
	return rows
}

func findClientDiff(t *testing.T, diffs []ClientFieldDiff, sourceID string) ClientFieldDiff {
	t.Helper()
	for _, d := range diffs {
		if d.SourceID == sourceID {
			return d
		}
	}
	t.Fatalf("diff %s missing in %+v", sourceID, diffs)
	return ClientFieldDiff{}
}

func TestPlanClientsFourModes(t *testing.T) {
	fx := loadClientsFixture(t)
	local := clientsLocal(t, fx)
	plan := func(mode string) []ClientFieldDiff {
		t.Helper()
		diffs, err := PlanClients("inst1", mode, nil, fx.Baseline, local, fx.Remote)
		if err != nil {
			t.Fatalf("plan %s: %v", mode, err)
		}
		return diffs
	}

	pull := plan("pull")
	if d := findClientDiff(t, pull, "1"); d.Action != "pull" || d.Change != "remote_only" {
		t.Fatalf("pull id1 = %+v, want pull/remote_only", d)
	}
	if d := findClientDiff(t, pull, "2"); d.Action != "needs_confirm_soft_delete" {
		t.Fatalf("pull id2 (remote deletion) = %+v, want needs_confirm_soft_delete", d)
	}
	if d := findClientDiff(t, pull, "3"); d.Action != "conflict" || d.Change != "both_changed" {
		t.Fatalf("pull id3 = %+v, want conflict/both_changed", d)
	}
	if d := findClientDiff(t, pull, "4"); d.Action != "pull" || d.Mapped {
		t.Fatalf("pull id4 create = %+v, want unmapped pull", d)
	}
	if d := findClientDiff(t, pull, "5"); d.Action != "blocked_unsupported" {
		t.Fatalf("pull id5 unknown kind = %+v, want blocked_unsupported", d)
	}
	if d := findClientDiff(t, pull, "6"); d.Action != "pull" || d.CategoryBearing {
		t.Fatalf("pull id6 blackhole = %+v, want pull and not category-bearing", d)
	}
	if d := findClientDiff(t, pull, "local:cl9"); d.Action != "none_retained" || !d.Unmanaged {
		t.Fatalf("unmanaged = %+v, want none_retained", d)
	}
	if d := findClientDiff(t, pull, "1"); !d.CategoryBearing || d.CategoryBlock != "" {
		t.Fatalf("id1 bearing/block = %+v, want bearing with no planner block", d)
	}

	push := plan("push")
	if d := findClientDiff(t, push, "1"); d.Action != "skip_mode" {
		t.Fatalf("push id1 = %+v, want skip_mode (remote_only not pushed)", d)
	}
	if d := findClientDiff(t, push, "4"); d.Action != "skip_mode" {
		t.Fatalf("push id4 create = %+v, want skip_mode", d)
	}

	twoWay := plan("two_way")
	if d := findClientDiff(t, twoWay, "1"); d.Action != "pull" {
		t.Fatalf("two_way id1 = %+v, want pull", d)
	}
	if d := findClientDiff(t, twoWay, "3"); d.Action != "conflict" {
		t.Fatalf("two_way id3 = %+v, want conflict", d)
	}

	off := plan("off")
	for _, d := range off {
		if d.Action == "pull" || d.Action == "push" {
			t.Fatalf("off id%s action = %s, want no writes", d.SourceID, d.Action)
		}
	}
	if _, err := PlanClients("inst1", "", nil, fx.Baseline, local, fx.Remote); err == nil {
		t.Fatal("empty mode admitted, want refusal (defaultOff is not implicit permission)")
	}
}

func TestPlanClientsSelectedScopeOnly(t *testing.T) {
	fx := loadClientsFixture(t)
	diffs, err := PlanClients("inst1", "pull", []string{"1"}, fx.Baseline, clientsLocal(t, fx), fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) != 1 || diffs[0].SourceID != "1" {
		t.Fatalf("selected diffs = %+v, want only id1", diffs)
	}
}

func TestPlanClientsFirstSyncAdoptsLocalBaseline(t *testing.T) {
	fx := loadClientsFixture(t)
	local := clientsLocal(t, fx)
	remote := []ClientRow{fx.Remote[0]}
	diffs, err := PlanClients("inst1", "pull", nil, nil, local, remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findClientDiff(t, diffs, "1"); d.Change != "remote_only" || d.Action != "pull" {
		t.Fatalf("first-sync id1 = %+v, want remote_only pull against adopted local baseline", d)
	}
	// Local row equal to remote on first sync is unchanged, not a push.
	same := local[0]
	same.Row = fx.Remote[0]
	diffs, err = PlanClients("inst1", "push", nil, nil, []ClientLocalRow{same}, remote)
	if err != nil {
		t.Fatal(err)
	}
	if d := findClientDiff(t, diffs, "1"); d.Change != "unchanged" || d.Action != "none" {
		t.Fatalf("first-sync equal id1 = %+v, want unchanged/none", d)
	}
}

// Category never crosses: no diff, row or field carries a category
// key or the local category value, even though local rows hold one.
func TestPlanClientsCategoryNeverInGrammar(t *testing.T) {
	fx := loadClientsFixture(t)
	diffs, err := PlanClients("inst1", "two_way", nil, fx.Baseline, clientsLocal(t, fx), fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(diffs)
	if strings.Contains(string(raw), `"category":`) {
		t.Fatalf("diff carries a category key: %s", raw)
	}
	if strings.Contains(string(raw), "boxset-cat") {
		t.Fatalf("diff carries the local category value: %s", raw)
	}
	for _, d := range diffs {
		for _, f := range d.Fields {
			if f.Field == "category" || strings.HasPrefix(f.Field, "category") {
				t.Fatalf("diff field %q is category grammar", f.Field)
			}
		}
	}
	row := fx.Remote[0]
	if issues := clientIssues(row); len(issues) != 0 {
		t.Fatalf("clean row issues = %v, want none", issues)
	}
	row.Settings = map[string]string{"category": "remote-cat"}
	found := false
	for _, code := range clientIssues(row) {
		if code == "category_in_settings" {
			found = true
		}
	}
	if !found {
		t.Fatal("category settings key not reported as category_in_settings")
	}
}

func TestClientCategoryBlockEvidence(t *testing.T) {
	if got := clientCategoryBlock(ClientCategoryCheck{}, nil); got != "category_unknown" {
		t.Fatalf("unknown evidence block = %q, want category_unknown", got)
	}
	if got := clientCategoryBlock(ClientCategoryCheck{Known: true, Distinct: false}, nil); got != "category_not_distinct" {
		t.Fatalf("equal evidence block = %q, want category_not_distinct", got)
	}
	if got := clientCategoryBlock(ClientCategoryCheck{Known: true, Distinct: true}, nil); got != "" {
		t.Fatalf("distinct evidence block = %q, want clear", got)
	}
	if got := clientCategoryBlock(ClientCategoryCheck{Known: true, Distinct: true}, errTestCheck); got != "category_unknown" {
		t.Fatalf("failed check block = %q, want category_unknown", got)
	}

	fx := loadClientsFixture(t)
	diffs, err := PlanClients("inst1", "pull", nil, fx.Baseline, clientsLocal(t, fx), fx.Remote)
	if err != nil {
		t.Fatal(err)
	}
	annotateClientCategory(diffs, ClientCategoryCheck{})
	if d := findClientDiff(t, diffs, "1"); d.CategoryBlock != "category_unknown" {
		t.Fatalf("unknown evidence id1 block = %+v, want category_unknown", d)
	}
	if d := findClientDiff(t, diffs, "6"); d.CategoryBlock != "" {
		t.Fatalf("blackhole id6 block = %+v, want clear (not category-bearing)", d)
	}
	// Block is annotation only: the planned action is unchanged, and
	// the sealed digest ignores it so execute rechecks per client.
	before := clientDiffDigest("inst1", "pull", nil, "snap", diffs)
	annotateClientCategory(diffs, ClientCategoryCheck{Known: true, Distinct: true})
	after := clientDiffDigest("inst1", "pull", nil, "snap", diffs)
	if before != after {
		t.Fatal("category annotation changed the sealed digest; execute could not recheck per client")
	}
}

var errTestCheck = errorString("check failed")

type errorString string

func (e errorString) Error() string { return string(e) }

func TestBuildClientsSnapshotBoundaries(t *testing.T) {
	fx := loadClientsFixture(t)
	snap, err := BuildClientsSnapshot("inst1", fx.Remote, true)
	if err != nil {
		t.Fatal(err)
	}
	if !snap.Complete || len(snap.Rows) != len(fx.Remote) || snap.Digest == "" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if _, err := BuildClientsSnapshot("inst1", fx.Remote, false); err == nil {
		t.Fatal("incomplete snapshot admitted")
	}
	dup := append([]ClientRow{}, fx.Remote...)
	dup = append(dup, fx.Remote[0])
	if _, err := BuildClientsSnapshot("inst1", dup, true); err == nil {
		t.Fatal("duplicate source id admitted")
	}
	cat := []ClientRow{fx.Remote[0]}
	cat[0].Settings = map[string]string{"category": "x"}
	if _, err := BuildClientsSnapshot("inst1", cat, true); err == nil {
		t.Fatal("snapshot admitted a category settings key")
	}
	many := make([]ClientRow, 0, maxClientRows+1)
	for i := 0; i <= maxClientRows; i++ {
		r := fx.Remote[0]
		r.SourceID = "s" + strings.Repeat("x", 1) + string(rune(i))
		many = append(many, r)
	}
	if _, err := BuildClientsSnapshot("inst1", many, true); err == nil {
		t.Fatal("over-bound snapshot admitted")
	}
}

func TestClientSecretGrammar(t *testing.T) {
	if !validClientSecrets("qbittorrent", map[string]string{"username": "u", "password": "p"}) {
		t.Fatal("complete qbit pair refused")
	}
	if validClientSecrets("qbittorrent", map[string]string{"username": "u"}) {
		t.Fatal("partial qbit pair admitted")
	}
	if validClientSecrets("qbittorrent", map[string]string{"username": "u", "password": "p", "apiKey": "k"}) {
		t.Fatal("extra secret field admitted")
	}
	if validClientSecrets("qbittorrent", map[string]string{"username": "u\r\n", "password": "p"}) {
		t.Fatal("control character in secret admitted")
	}
	if !validClientSecrets("sabnzbd", map[string]string{"apiKey": "k"}) {
		t.Fatal("sabnzbd apiKey refused")
	}
	if validClientSecrets("torrent_blackhole", map[string]string{"apiKey": "k"}) {
		t.Fatal("blackhole secret admitted")
	}
	row := ClientRow{Kind: "qbittorrent", Secrets: []ClientSecretState{{Field: "username", State: "configured"}, {Field: "password", State: "missing"}}}
	if clientSecretsConfigured(row) {
		t.Fatal("partially configured secrets reported configured")
	}
	row.Secrets[1].State = "configured"
	if !clientSecretsConfigured(row) {
		t.Fatal("fully configured secrets refused")
	}
	if clientSecretDigest(map[string]string{"password": "p", "username": "u"}) == "" {
		t.Fatal("secret digest empty for supplied secrets")
	}
}
