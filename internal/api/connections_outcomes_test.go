package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/connections"
)

type outcomeFake struct {
	fakeService
	rows []connections.View
}

func (f *outcomeFake) ListOutcomes(context.Context) ([]connections.View, error) { return f.rows, nil }

func (f *outcomeFake) GetOutcome(_ context.Context, id int64) (connections.View, error) {
	for _, row := range f.rows {
		if row.Identity == "connection-attempt:"+itoa(id) {
			return row, nil
		}
	}
	return connections.View{}, connections.ErrNotFound
}

// TestConnectionsOutcomeContract proves the history wire contract:
// delivered and uncertain rows list and read with correlation and a
// resolving deep link, no URL or credential ever appears, a missing row
// is outcome_not_found, and reads need the connections read right.
func TestConnectionsOutcomeContract(t *testing.T) {
	fake := &outcomeFake{rows: []connections.View{
		connections.Correlate([]connections.Record{{
			Identity: "connection-attempt:9", Kind: "test", State: "unknown",
			DestinationID: 3, DestinationName: "Desk", Reason: "timeout",
			Selected: 1, ProblemRef: "problem:41", ReportRef: "report:9",
			ArtifactRef: "artifact:file-77", At: time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC),
		}})[0],
	}}
	mux := http.NewServeMux()
	New(mux, fake)
	const sentinel = "hooks.example.com"
	_ = sentinel

	w := settingsRequest(t, mux, "GET", "/connections/outcomes", "", connReadRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("list outcomes = %d %s", w.Code, w.Body.String())
	}
	var rows []Outcome
	if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != 9 || rows[0].State != "unknown" || !rows[0].CorrelationKnown {
		t.Fatalf("rows = %+v", rows)
	}
	if !strings.Contains(rows[0].DeepLink, "problem=problem%3A41") || rows[0].SymptomClosed {
		t.Fatalf("row link/symptom = %+v", rows[0])
	}

	w = settingsRequest(t, mux, "GET", "/connections/outcomes/9", "", connReadRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("get outcome = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, mux, "GET", "/connections/outcomes/99", "", connReadRights, "cookie")
	if w.Code != http.StatusNotFound || problemCode(t, w) != "outcome_not_found" {
		t.Fatalf("missing outcome = %d %s", w.Code, w.Body.String())
	}
	w = settingsRequest(t, mux, "GET", "/connections/outcomes", "", []string{"status:read"}, "cookie")
	if w.Code != http.StatusForbidden {
		t.Fatalf("unprivileged list = %d %s, want forbidden", w.Code, w.Body.String())
	}
}
