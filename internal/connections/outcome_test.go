package connections_test

import (
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/connections"
)

func outcomeFixture(t *testing.T) []connections.Record {
	t.Helper()
	raw, err := os.ReadFile("testdata/outcome.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []connections.Record
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestOutcomeCorrelation(t *testing.T) {
	views := connections.Correlate(outcomeFixture(t))
	if len(views) != 3 {
		t.Fatalf("views = %d, want 3 rows kept", len(views))
	}
	for _, v := range views {
		if !v.CorrelationKnown || v.ProblemRef != "problem:41" || v.ReportRef != "report:9" {
			t.Fatalf("correlation lost: %+v", v)
		}
	}
	// Missing correlation reads unknown, never invented; hostile refs drop.
	hostile := connections.Correlate([]connections.Record{{
		Identity: "x", Kind: "event", State: "unknown",
		ProblemRef:  "https://user:hunter2@hooks.example.com/notify?key=abc",
		ArtifactRef: "file with spaces",
	}})
	if hostile[0].CorrelationKnown || hostile[0].ProblemRef != "" || hostile[0].ArtifactRef != "" {
		t.Fatalf("hostile ref kept: %+v", hostile[0])
	}
	if got := connections.Correlate(nil); len(got) != 0 {
		t.Fatalf("nil input views = %d", len(got))
	}
}

func TestOutcomePartialFollowUpCounts(t *testing.T) {
	rows := outcomeFixture(t)
	got := connections.Totals(rows)
	want := connections.Counts{Selected: 13, Completed: 7, Skipped: 1, Remaining: 7}
	if got != want {
		t.Fatalf("totals = %+v, want %+v (digest replay must not double-count)", got, want)
	}
	views := connections.Correlate(rows)
	if !views[2].Duplicate {
		t.Fatalf("replayed digest identity not labelled duplicate: %+v", views[2])
	}
	if views[2].Counts.Selected != 0 {
		t.Fatalf("duplicate carries counts: %+v", views[2].Counts)
	}
}

func TestOutcomeReplacementNotSymptom(t *testing.T) {
	open := connections.Correlate([]connections.Record{{
		Identity: "r1", Kind: "replacement", State: "delivered", ReplacementAdded: true,
		Symptom: connections.SymptomPersists, ProblemRef: "problem:41",
	}})[0]
	if open.SymptomClosed {
		t.Fatalf("replacement publication closed the symptom: %+v", open)
	}
	fixed := connections.Correlate([]connections.Record{{
		Identity: "r2", Kind: "replacement", State: "delivered", ReplacementAdded: true,
		Symptom: connections.SymptomFixed,
	}})[0]
	if !fixed.SymptomClosed {
		t.Fatalf("verified-fixed symptom not closed: %+v", fixed)
	}
}

func TestOutcomeReplacementContext(t *testing.T) {
	v := connections.Correlate([]connections.Record{{
		Identity: "r1", Kind: "replacement", State: "unknown", ReplacementAdded: true,
		Symptom: "persists", ProblemRef: "problem:41", ReportRef: "report:9", ArtifactRef: "artifact:file-77",
	}})[0]
	if v.ProblemRef != "problem:41" || v.ReportRef != "report:9" || v.ArtifactRef != "artifact:file-77" {
		t.Fatalf("replacement context lost: %+v", v)
	}
	link, err := connections.ResolveDeepLink("https://box.example.com/base", v, []string{"connections:read"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"problem=problem%3A41", "report=report%3A9", "artifact=artifact%3Afile-77"} {
		if !strings.Contains(link.Path, want) {
			t.Fatalf("link %q missing %q", link.Path, want)
		}
	}
}

func TestOutcomeDeepLinkAuthorized(t *testing.T) {
	v := connections.Correlate([]connections.Record{{
		Identity: "op-1", Kind: "partial", State: "delivered", ProblemRef: "problem:41",
	}})[0]
	if _, err := connections.ResolveDeepLink("", v, nil); err == nil {
		t.Fatal("deep link resolved without the read right")
	}
	if _, err := connections.ResolveDeepLink("https://user:pass@box.example.com/", v, []string{"connections:read"}); err == nil {
		t.Fatal("deep link resolved under a credentialed base")
	}
	if _, err := connections.ResolveDeepLink("https://box.example.com/?token=sekrit", v, []string{"connections:read"}); err == nil {
		t.Fatal("deep link resolved under a query-carrying base")
	}
	link, err := connections.ResolveDeepLink("/box", v, []string{"connections:read"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(link.Path, "/box/notifications?") || strings.Contains(link.Path, "sekrit") {
		t.Fatalf("link = %q", link.Path)
	}
}

func TestOutcomeGetNoAction(t *testing.T) {
	rows := outcomeFixture(t)
	before := append([]connections.Record(nil), rows...)
	v := connections.Correlate(rows)[0]
	link, err := connections.ResolveDeepLink("", v, []string{"connections:read"})
	if err != nil {
		t.Fatal(err)
	}
	if link.Method != http.MethodGet || link.Action != "none" || link.ReopenPath != "" {
		t.Fatalf("navigational link acts: %+v", link)
	}
	if !reflect.DeepEqual(before, rows) {
		t.Fatal("resolving/correlating mutated the records")
	}
	reopen, err := connections.ExplicitReopen(v, []string{"connections:read"})
	if err != nil || !strings.Contains(reopen, "problem%3A41") {
		t.Fatalf("explicit reopen = %q, %v", reopen, err)
	}
	if _, err := connections.ExplicitReopen(v, nil); err == nil {
		t.Fatal("explicit reopen without rights")
	}
	at := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	rec := connections.FromAttempt(connections.Connection{ID: 3, Name: "Desk"},
		connections.Attempt{ID: 9, Status: connections.AttemptUnknown, Reason: "timeout", At: at})
	if rec.Identity != "connection-attempt:9" || rec.State != "unknown" || rec.DestinationName != "Desk" || rec.Selected != 1 {
		t.Fatalf("attempt record = %+v", rec)
	}
}
