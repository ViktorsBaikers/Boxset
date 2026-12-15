package server

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/onboarding"
)

func dirEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	slices.Sort(names)
	return names
}

// TestOnboardingRouteComposition proves the concrete Server resolves one
// exact configured root from the producer's cached observation: current
// when fresh, unknown after the root changes, and refusing an unknown id.
// Reading the route creates nothing: no probe, no inventory change.
func TestOnboardingRouteComposition(t *testing.T) {
	root := t.TempDir()
	reg := fileplace.NewRegistry()
	if err := reg.Register(fileplace.RootID("media"), root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(t.Context(), fileplace.RootID("media")); err != nil {
		t.Fatal(err)
	}
	srv, err := New("")
	if err != nil {
		t.Fatal(err)
	}
	srv.Attach(Backend{Roots: reg})

	before := dirEntries(t, root)
	capability, err := srv.ReadOnboardingRoute(t.Context(), auth.Actor{}, "media")
	if err != nil {
		t.Fatal(err)
	}
	if capability.Capability != onboarding.CapabilityCurrent || capability.State != "available" {
		t.Fatalf("route = %+v, want current available", capability)
	}
	if capability.RootID != "media" || capability.Revision != 1 || capability.ObservedRevision != 1 {
		t.Fatalf("route identity = %+v", capability)
	}
	if after := dirEntries(t, root); !slices.Equal(before, after) {
		t.Fatalf("route read mutated the root: before %v after %v", before, after)
	}

	// Unknown and prefix-neighbour ids refuse exactly; never a guess.
	for _, id := range []string{"media2", "missing"} {
		if _, err := srv.ReadOnboardingRoute(t.Context(), auth.Actor{}, id); !errors.Is(err, onboarding.ErrRouteNotFound) {
			t.Fatalf("route %q err = %v, want ErrRouteNotFound", id, err)
		}
	}

	// Reconfiguring the root advances its revision and invalidates the
	// cached observation: the route reads unknown, never the old current.
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(fileplace.RootID("media"), other); err != nil {
		t.Fatal(err)
	}
	changed, err := srv.ReadOnboardingRoute(t.Context(), auth.Actor{}, "media")
	if err != nil {
		t.Fatal(err)
	}
	if changed.Capability == onboarding.CapabilityCurrent || changed.Capability != onboarding.CapabilityUnknown {
		t.Fatalf("changed route = %+v, want unknown", changed)
	}
	if changed.Revision != 2 {
		t.Fatalf("changed revision = %d, want 2", changed.Revision)
	}
	m14Marker(t, "M14-R2-PASS")
}
