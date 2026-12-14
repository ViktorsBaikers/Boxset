package connections_test

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/connections"
)

type degradeRow struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	LastTest *struct {
		Status string    `json:"status"`
		Reason string    `json:"reason"`
		At     time.Time `json:"at"`
	} `json:"lastTest"`
}

func degradeFixture(t *testing.T) []connections.Connection {
	t.Helper()
	raw, err := os.ReadFile("testdata/degrade.json")
	if err != nil {
		t.Fatal(err)
	}
	var rows []degradeRow
	if err := json.Unmarshal(raw, &rows); err != nil {
		t.Fatal(err)
	}
	out := make([]connections.Connection, 0, len(rows))
	for _, r := range rows {
		c := connections.Connection{ID: r.ID, Name: r.Name, Enabled: r.Enabled}
		if r.LastTest != nil {
			c.LastTest = &connections.Attempt{Status: r.LastTest.Status, Reason: r.LastTest.Reason, At: r.LastTest.At}
		}
		out = append(out, c)
	}
	return out
}

// TestConnectionsOutageIsolation proves one failed destination is
// isolated: the overall label degrades and the failed count names it,
// while the delivered sibling stays available, independent delivered
// work advances, and known local inventory stays usable. Unknown and
// untested stay their own states; a disabled destination's old failure
// counts for nothing.
func TestConnectionsOutageIsolation(t *testing.T) {
	snap := connections.ProjectDegradation(connections.DegradationInputs{
		Destinations:         degradeFixture(t),
		InventoryUsable:      true,
		IndependentDelivered: true,
	})
	if snap.Overall != connections.OverallDegraded {
		t.Fatalf("overall = %q, want degraded", snap.Overall)
	}
	if !snap.LocalInventoryUsable || !snap.IndependentWorkAdvances {
		t.Fatalf("inventory/independent = %v/%v, want usable/advancing", snap.LocalInventoryUsable, snap.IndependentWorkAdvances)
	}
	if snap.FailedDestinations != 1 {
		t.Fatalf("failed destinations = %d, want 1 (enabled failures only)", snap.FailedDestinations)
	}
	want := map[string]string{
		"local-inventory": connections.DepAvailable,
		"destination:1":   connections.DepAvailable,
		"destination:2":   connections.DepFailed,
		"destination:3":   connections.DepUnknown,
		"destination:4":   connections.DepUntested,
		"destination:5":   connections.DepDisabled,
	}
	if len(snap.Dependencies) != len(want) {
		t.Fatalf("dependencies = %d, want %d: %+v", len(snap.Dependencies), len(want), snap.Dependencies)
	}
	for _, dep := range snap.Dependencies {
		if dep.State != want[dep.Key] {
			t.Fatalf("%s state = %q, want %q", dep.Key, dep.State, want[dep.Key])
		}
	}

	// Inventory down degrades honestly on its own label, and no
	// independent work is claimed without a delivered producer.
	down := connections.ProjectDegradation(connections.DegradationInputs{
		Destinations:    degradeFixture(t)[:1],
		InventoryUsable: false,
	})
	if down.Overall != connections.OverallDegraded || down.LocalInventoryUsable || down.IndependentWorkAdvances {
		t.Fatalf("inventory-down snapshot = %+v", down)
	}
	if down.Dependencies[0].State != connections.DepFailed || down.Dependencies[0].Reason != "local_inventory_unavailable" {
		t.Fatalf("inventory dependency = %+v", down.Dependencies[0])
	}

	// No enabled destination with a usable inventory is unconfigured,
	// never operational.
	none := connections.ProjectDegradation(connections.DegradationInputs{InventoryUsable: true})
	if none.Overall != connections.OverallUnconfigured {
		t.Fatalf("empty overall = %q, want unconfigured", none.Overall)
	}

	// All delivered is operational.
	ok := connections.ProjectDegradation(connections.DegradationInputs{
		Destinations:         degradeFixture(t)[:1],
		InventoryUsable:      true,
		IndependentDelivered: true,
	})
	if ok.Overall != connections.OverallOperational || !ok.IndependentWorkAdvances {
		t.Fatalf("healthy snapshot = %+v", ok)
	}
}
