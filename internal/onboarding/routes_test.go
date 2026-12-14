package onboarding

import (
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

var routeNow = time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)

func routeObs(state string) fileplace.RootObservation {
	return fileplace.RootObservation{
		ID: "media", Revision: 3, ObservedAt: routeNow.Add(-time.Minute),
		State: state, Case: "sensitive", Normalize: "none",
		Hardlink: "supported", BinRename: "same_filesystem",
		InodeStable: true, Writable: true,
	}
}

func reasonCodes(cap RouteCapability) []string {
	out := []string{}
	for _, r := range cap.Reasons {
		out = append(out, r.Code)
	}
	return out
}

func hasReason(cap RouteCapability, code string) bool {
	for _, c := range reasonCodes(cap) {
		if c == code {
			return true
		}
	}
	return false
}

func TestProjectRouteCurrentOnlyWhenFreshAndRevisionMatches(t *testing.T) {
	cap := ProjectRoute(routeObs("available"), true, 3, routeNow)
	if cap.Capability != CapabilityCurrent {
		t.Fatalf("capability = %s, want current (reasons %v)", cap.Capability, reasonCodes(cap))
	}
	if cap.State != "available" || !cap.Writable || cap.Hardlink != "supported" || !cap.InodeStable {
		t.Fatalf("facts not carried independently: %+v", cap)
	}
	if cap.Revision != 3 || cap.ObservedRevision != 3 {
		t.Fatalf("revisions = %d/%d, want 3/3", cap.Revision, cap.ObservedRevision)
	}
}

func TestProjectRouteDiscriminates(t *testing.T) {
	// Unobserved root: unknown, never an empty success.
	unobs := ProjectRoute(fileplace.RootObservation{}, false, 3, routeNow)
	if unobs.Capability != CapabilityUnknown || !hasReason(unobs, "route_unobserved") {
		t.Fatalf("unobserved = %+v", unobs)
	}
	// Changed root (revision moved since observation): stale, facts kept
	// but never current.
	changed := ProjectRoute(routeObs("available"), true, 4, routeNow)
	if changed.Capability != CapabilityStale || !hasReason(changed, "route_revision") {
		t.Fatalf("changed root = %+v", changed)
	}
	if changed.Revision != 4 || changed.ObservedRevision != 3 {
		t.Fatalf("changed revisions = %d/%d, want 4/3", changed.Revision, changed.ObservedRevision)
	}
	// Read-only: partial, writable false, write-dependent facts stay unknown.
	ro := routeObs("read_only")
	ro.Writable, ro.Hardlink, ro.BinRename = false, "unknown", "unknown"
	roCap := ProjectRoute(ro, true, 3, routeNow)
	if roCap.Capability != CapabilityPartial || !hasReason(roCap, "route_read_only") {
		t.Fatalf("read-only = %+v", roCap)
	}
	if roCap.Writable || roCap.Hardlink != "unknown" {
		t.Fatalf("read-only facts invented: %+v", roCap)
	}
	// Unavailable/non-root: failed with the producer evidence kept as a residual.
	un := routeObs("unavailable")
	un.Evidence = "not_a_directory"
	unCap := ProjectRoute(un, true, 3, routeNow)
	if unCap.Capability != CapabilityFailed || !hasReason(unCap, "route_unavailable") {
		t.Fatalf("unavailable = %+v", unCap)
	}
	if !hasReason(unCap, "route_residual") {
		t.Fatalf("unavailable residual missing: %+v", unCap)
	}
	found := false
	for _, r := range unCap.Reasons {
		if r.Code == "route_residual" && len(r.Params) == 1 && r.Params[0] == "not_a_directory" {
			found = true
		}
	}
	if !found {
		t.Fatalf("residual param = %v", unCap.Reasons)
	}
	// Stale observation ages out of current even at the matching revision.
	old := routeObs("available")
	old.ObservedAt = routeNow.Add(-RouteFreshnessWindow - time.Minute)
	stale := ProjectRoute(old, true, 3, routeNow)
	if stale.Capability != CapabilityStale || !hasReason(stale, "route_stale") {
		t.Fatalf("stale = %+v", stale)
	}
	// Zero observed time is never current.
	zero := routeObs("available")
	zero.ObservedAt = time.Time{}
	if c := ProjectRoute(zero, true, 3, routeNow); c.Capability == CapabilityCurrent {
		t.Fatalf("zero-time observation certified current: %+v", c)
	}
}

func TestClassifyRootsSegmentBoundary(t *testing.T) {
	cases := []struct {
		a, b string
		want RootRelation
	}{
		{"/media", "/media", RootRelationEqual},
		{"/media/movies", "/media", RootRelationNested},
		{"/media", "/media/movies", RootRelationNested},
		{"/media2", "/media", RootRelationPrefixCollision},
		{"/media", "/media2", RootRelationPrefixCollision},
		{"/movies", "/media", RootRelationUnrelated},
		{"/media/", "/media", RootRelationEqual},
		{"relative/path", "/media", RootRelationInvalid},
		{"", "/media", RootRelationInvalid},
		{"/", "/media", RootRelationNested},
	}
	for _, tc := range cases {
		if got := ClassifyRoots(tc.a, tc.b); got != tc.want {
			t.Errorf("ClassifyRoots(%q,%q) = %s, want %s", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestSameMountIdentity(t *testing.T) {
	if !SameMountIdentity(8, 42, 8, 42) {
		t.Fatal("same device+inode via different spellings must be one mount identity")
	}
	if SameMountIdentity(8, 42, 9, 42) {
		t.Fatal("different device must not alias")
	}
	if SameMountIdentity(8, 42, 8, 43) {
		t.Fatal("different inode must not alias")
	}
	if SameMountIdentity(0, 0, 0, 0) {
		t.Fatal("zero identity is unknown, never an alias")
	}
}

func TestM14RoutePolicyDiagnostics(t *testing.T) {
	ids := RouteDiagnosticIDs()
	seen := map[string]bool{}
	for _, id := range ids {
		if seen[id] {
			t.Fatalf("duplicate diagnostic seam %q", id)
		}
		seen[id] = true
		if got, ok := RouteDiagnostic(id); !ok || got != id {
			t.Fatalf("RouteDiagnostic(%q) = %q,%v", id, got, ok)
		}
	}
	for _, id := range []string{
		"M14.route_policy.route_authority",
		"M14.route_policy.route_revision",
		"M14.route_policy.route_projection",
		"M14.route_policy.route_residual",
		"M14.route_policy.capacity_projection",
		"M14.route_policy.capacity_stale",
	} {
		if !seen[id] {
			t.Fatalf("owned seam %q missing from table %v", id, ids)
		}
	}
	// Collision pairs and unknown/hostile ids reject, never alias.
	for _, id := range []string{
		"M14.route_policy.route_projection ", // trailing space
		"route_revision",
		"M14.route_policy.downloader_schema",
		"",
		"M14.route_policy.route_authorit",
		"M14.route_policy.downloader_mapping",
		"M14.route_policy.downloader_schemamapping",
		"M14.route_policy.downloader_mapping_schema",
		"M14.route_policy.capacity_projection_stale",
		"M14.route_policy.capacity_stale_projection",
		"M14.route_policy.capacity_projection ",
		"M14.route_policy.capacity_projectioncapacity_stale",
		"M14.route_policy.indexer_schema",
		"M14.route_policy.indexer_preview",
		"M14.route_policy.indexer_schemapreview",
		"M14.route_policy.indexer_preview_schema",
		"M14.route_policy.indexer_schema ",
		"M14.route_policy.indexer_previewindexer_schema",
		"M14.route_policy.policy_shape",
		"M14.route_policy.policy_shape ",
		"M14.route_policy.policy_shapepolicy_shape",
		"M14.route_policy.comparison_capture",
		"M14.route_policy.comparison_generation",
		"M14.route_policy.comparison_capturegeneration",
		"M14.route_policy.comparison_generation_capture",
		"M14.route_policy.comparison_capture ",
		"M14.route_policy.comparison_capturecomparison_generation",
		"M14.route_policy.media_schema",
		"M14.route_policy.media_generation",
		"M14.route_policy.media_schemageneration",
		"M14.route_policy.media_generation_schema",
		"M14.route_policy.media_schema ",
		"M14.route_policy.media_generationmedia_schema",
	} {
		if _, ok := RouteDiagnostic(id); ok {
			t.Fatalf("RouteDiagnostic(%q) accepted, want reject", id)
		}
	}
}
