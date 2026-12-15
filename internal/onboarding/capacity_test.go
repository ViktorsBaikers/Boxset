package onboarding

import (
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/files"
)

func capacityDiag(hardlink, bin string, stable bool) files.PathReport {
	return files.PathReport{
		State: "available", Case: "sensitive", Normalize: "none",
		Hardlink: hardlink, BinRename: bin, InodeStable: stable,
		ObservedAt: routeNow.Unix(), RootDigest: "digest-1",
	}
}

// TestOnboardingCapacity proves the onboarding projection carries the
// producer's mode-specific requirement verbatim — never recalculated:
// hardlink and rename charge nothing extra, a copy charges size plus the
// producer's mandatory headroom, and unknown free space stays unknown
// (nil), never zero-as-sufficient. Refusals wait with demand preserved;
// a changed root or an aged observation reads stale, never sufficient.
func TestOnboardingCapacity(t *testing.T) {
	const size = int64(830_512_414)
	base := files.AdmissionInput{SizeBytes: size}

	t.Run("hardlink carries zero required verbatim", func(t *testing.T) {
		p := files.Admit(capacityDiag("supported", "same_filesystem", true), new(int64(0)), base)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacitySufficient || ev.Mode != files.TransferHardlink || ev.RequiredBytes != 0 || !ev.Sufficient {
			t.Fatalf("evidence = %+v, want sufficient hardlink at 0", ev)
		}
		if ev.FreeBytes == nil || *ev.FreeBytes != 0 || ev.SizeBytes != size || ev.RootDigest != "digest-1" {
			t.Fatalf("carried facts = %+v", ev)
		}
	})

	t.Run("copy carries the producer charge verbatim", func(t *testing.T) {
		p := files.Admit(capacityDiag("unsupported", "same_filesystem", false), new(size+(1<<20)), base)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacitySufficient || ev.Mode != files.TransferCopy || ev.RequiredBytes != size+(1<<20) {
			t.Fatalf("evidence = %+v, want copy at producer charge %d", ev, size+(1<<20))
		}
		if ev.Reason != "copied_not_linked" {
			t.Fatalf("reason = %q, want copied_not_linked carried", ev.Reason)
		}
	})

	t.Run("rename carries zero required verbatim", func(t *testing.T) {
		in := base
		in.RequestedMode = "rename"
		p := files.Admit(capacityDiag("supported", "same_filesystem", true), new(int64(0)), in)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacitySufficient || ev.Mode != files.TransferRename || ev.RequiredBytes != 0 {
			t.Fatalf("evidence = %+v, want sufficient rename at 0", ev)
		}
	})

	t.Run("unknown capacity waits and stays unknown, never zero", func(t *testing.T) {
		p := files.Admit(capacityDiag("unsupported", "same_filesystem", false), nil, base)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacityWaiting || ev.Reason != "capacity_unknown" || ev.FreeBytes != nil || ev.Sufficient || ev.SufficientKnown {
			t.Fatalf("evidence = %+v, want waiting unknown", ev)
		}
		if !ev.DemandPreserved {
			t.Fatalf("waiting demand must be preserved: %+v", ev)
		}
	})

	t.Run("insufficient capacity waits with the charge carried", func(t *testing.T) {
		p := files.Admit(capacityDiag("unsupported", "same_filesystem", false), new(size), base)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacityWaiting || ev.Reason != "insufficient_capacity" || ev.RequiredBytes != size+(1<<20) || !ev.DemandPreserved {
			t.Fatalf("evidence = %+v, want waiting insufficient at full charge", ev)
		}
	})

	t.Run("hardlink-only refusal never becomes a copy wait on space", func(t *testing.T) {
		in := base
		in.HardlinkOnly = true
		p := files.Admit(capacityDiag("unsupported", "same_filesystem", false), new(int64(1<<40)), in)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacityRefused || ev.Reason != "hardlink_unavailable" || ev.Mode != files.TransferNone || !ev.DemandPreserved {
			t.Fatalf("evidence = %+v, want refused hardlink-only, demand preserved", ev)
		}
	})

	t.Run("changed root reads stale and preserves demand", func(t *testing.T) {
		in := base
		in.ExpectedRootDigest = "stale-digest"
		p := files.Admit(capacityDiag("supported", "same_filesystem", true), new(int64(0)), in)
		ev := ProjectCapacity(p, routeNow)
		if ev.State != CapacityStale || ev.Reason != "root_changed" || !ev.DemandPreserved {
			t.Fatalf("evidence = %+v, want stale root_changed", ev)
		}
	})

	t.Run("aged sufficient evidence reads stale, not sufficient", func(t *testing.T) {
		p := files.Admit(capacityDiag("supported", "same_filesystem", true), new(int64(0)), base)
		ev := ProjectCapacity(p, routeNow.Add(RouteFreshnessWindow+time.Second))
		if ev.State != CapacityStale || !ev.Sufficient {
			t.Fatalf("evidence = %+v, want stale with producer sufficient flag carried verbatim", ev)
		}
	})

	t.Run("no preview reads unknown with demand preserved", func(t *testing.T) {
		ev := ProjectCapacity(files.TransferPreview{}, routeNow)
		if ev.State != CapacityUnknown || !ev.DemandPreserved {

			t.Fatalf("evidence = %+v, want unknown preserved", ev)
		}
	})
	// Live producer over a real temporary root: the preview the
	// projection carries came from DiagnosePath + current free space,
	// not from a fixture. Hardlink support depends on the host
	// filesystem, so only the no-recalculation invariant is asserted:
	// evidence charge and free space equal the preview's, byte for byte.
	t.Run("live preview carries verbatim", func(t *testing.T) {
		svc := files.New(nil, files.Config{Now: func() time.Time { return routeNow }})
		in := base
		in.RootPath = t.TempDir()
		p, err := svc.PreviewTransfer(t.Context(), in)
		if err != nil {
			t.Fatal(err)
		}
		ev := ProjectCapacity(p, routeNow)
		if ev.RequiredBytes != p.RequiredBytes || ev.Mode != p.Mode || ev.Reason != p.Reason || ev.SizeBytes != p.SizeBytes {
			t.Fatalf("evidence %+v != preview %+v", ev, p)
		}
		if (ev.FreeBytes == nil) != (p.FreeBytes == nil) {
			t.Fatalf("free presence differs: evidence %+v preview %+v", ev.FreeBytes, p.FreeBytes)
		}
		if ev.FreeBytes != nil && *ev.FreeBytes != *p.FreeBytes {
			t.Fatalf("free = %d, want preview %d", *ev.FreeBytes, *p.FreeBytes)
		}
	})
	marker(t, "M14-C1-PASS")
}
