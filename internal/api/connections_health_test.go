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

type healthFake struct {
	fakeService
	snap connections.Degradation
}

func (f *healthFake) ConnectionHealth(context.Context) (connections.Degradation, error) {
	return f.snap, nil
}

// TestConnectionsHealthContract proves the health wire contract: a
// degraded snapshot lists the failed destination, the available
// sibling and a usable local inventory under their own labels, no
// URL or credential appears, and the read needs the connections
// read right.
func TestConnectionsHealthContract(t *testing.T) {
	at := time.Date(2026, 12, 14, 12, 1, 0, 0, time.UTC)
	fake := &healthFake{snap: connections.ProjectDegradation(connections.DegradationInputs{
		Destinations: []connections.Connection{
			{ID: 1, Name: "Front desk", Enabled: true, LastTest: &connections.Attempt{Status: connections.AttemptDelivered, At: at}},
			{ID: 2, Name: "Cellar hook", Enabled: true, LastTest: &connections.Attempt{Status: connections.AttemptFailed, Reason: "http_500", At: at}},
		},
		InventoryUsable:      true,
		IndependentDelivered: true,
	})}
	mux := http.NewServeMux()
	New(mux, fake)

	w := settingsRequest(t, mux, "GET", "/connections/health", "", connReadRights, "cookie")
	if w.Code != http.StatusOK {
		t.Fatalf("health = %d %s", w.Code, w.Body.String())
	}
	var snap ConnectionHealth
	if err := json.Unmarshal(w.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Overall != "degraded" || !snap.LocalInventoryUsable || !snap.IndependentWorkAdvances || snap.FailedDestinations != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	states := map[string]string{}
	for _, dep := range snap.Dependencies {
		states[dep.Key] = dep.State
	}
	if states["destination:1"] != "available" || states["destination:2"] != "failed" || states["local-inventory"] != "available" {
		t.Fatalf("dependency states = %v", states)
	}
	if strings.Contains(w.Body.String(), "hooks.example.com") {
		t.Fatalf("health leaks a destination URL: %s", w.Body.String())
	}

	w = settingsRequest(t, mux, "GET", "/connections/health", "", []string{"status:read"}, "cookie")
	if w.Code != http.StatusForbidden {
		t.Fatalf("unprivileged health = %d %s, want forbidden", w.Code, w.Body.String())
	}
}
