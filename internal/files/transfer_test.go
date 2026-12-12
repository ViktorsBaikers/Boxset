package files

import (
	"os"
	"path/filepath"
	"testing"
)

func diag(state, hardlink, bin string, stable bool) PathReport {
	return PathReport{
		State: state, Case: "sensitive", Normalize: "none",
		Hardlink: hardlink, BinRename: bin, InodeStable: stable,
		ObservedAt: 1705028645, RootDigest: "digest-1",
	}
}

// TestM07Transfer proves truthful mode admission: hardlink-only never
// silently falls back, a copy is charged copy+headroom and labelled
// copied-not-linked, unknown or insufficient capacity refuses, rename
// needs one filesystem, and a changed root identity forces re-admission.
func TestM07Transfer(t *testing.T) {
	const size = int64(830_512_414)
	base := AdmissionInput{RootPath: "/media", SourcePath: "a.mkv", DestinationPath: "b.mkv", SizeBytes: size}

	t.Run("auto admits the hardlink when the root truly links", func(t *testing.T) {
		p := Admit(diag("available", "supported", "same_filesystem", true), new(int64(0)), base)
		if p.Mode != TransferHardlink || p.RequiredBytes != 0 || !p.Sufficient || !p.SufficientKnown {
			t.Fatalf("preview = %+v, want zero-charge hardlink", p)
		}
	})

	t.Run("auto copies with the real charge when linking is unsupported", func(t *testing.T) {
		p := Admit(diag("available", "unsupported", "same_filesystem", false), new(size+1<<20), base)
		if p.Mode != TransferCopy || p.Reason != "copied_not_linked" {
			t.Fatalf("preview = %+v, want truthful copied-not-linked", p)
		}
		if p.RequiredBytes != size+(1<<20) || !p.Sufficient || !p.SufficientKnown {
			t.Fatalf("charge = %d sufficient %v known %v", p.RequiredBytes, p.Sufficient, p.SufficientKnown)
		}
	})

	t.Run("hardlink-only never silently falls back to a copy", func(t *testing.T) {
		in := base
		in.HardlinkOnly = true
		p := Admit(diag("available", "unsupported", "same_filesystem", false), new(int64(1<<40)), in)
		if p.Mode != TransferNone || p.Reason != "hardlink_unavailable" {
			t.Fatalf("preview = %+v, want refusal despite ample copy space", p)
		}
		// Unknown inode identity is not hardlink proof either.
		p = Admit(diag("available", "supported", "same_filesystem", false), new(int64(1<<40)), in)
		if p.Mode != TransferNone || p.Reason != "hardlink_unavailable" {
			t.Fatalf("unstable-inode preview = %+v, want refusal", p)
		}
	})

	t.Run("unknown capacity is never sufficient", func(t *testing.T) {
		p := Admit(diag("available", "unsupported", "same_filesystem", false), nil, base)
		if p.Mode != TransferNone || p.Reason != "capacity_unknown" || p.Sufficient || p.SufficientKnown {
			t.Fatalf("preview = %+v, want capacity_unknown refusal", p)
		}
		// …but a hardlink allocates nothing, so unknown capacity cannot block it.
		p = Admit(diag("available", "supported", "same_filesystem", true), nil, base)
		if p.Mode != TransferHardlink || !p.Sufficient {
			t.Fatalf("hardlink under unknown capacity = %+v", p)
		}
	})

	t.Run("near-full refuses the copy charge", func(t *testing.T) {
		p := Admit(diag("available", "unsupported", "same_filesystem", false), new(size), base)
		if p.Mode != TransferNone || p.Reason != "insufficient_capacity" || !p.SufficientKnown {
			t.Fatalf("preview = %+v, want insufficient_capacity (size alone does not cover staging+bin)", p)
		}
	})

	t.Run("explicit copy is charged even where linking works", func(t *testing.T) {
		in := base
		in.RequestedMode = "copy"
		p := Admit(diag("available", "supported", "same_filesystem", true), new(int64(10<<30)), in)
		if p.Mode != TransferCopy || p.RequiredBytes != size+(1<<20) {
			t.Fatalf("preview = %+v", p)
		}
	})

	t.Run("rename needs one filesystem", func(t *testing.T) {
		in := base
		in.RequestedMode = "rename"
		p := Admit(diag("available", "supported", "same_filesystem", true), new(int64(0)), in)
		if p.Mode != TransferRename || p.RequiredBytes != 0 {
			t.Fatalf("same-fs rename = %+v", p)
		}
		p = Admit(diag("available", "supported", "cross_filesystem", true), new(int64(10<<30)), in)
		if p.Mode != TransferNone || p.Reason != "rename_cross_filesystem" {
			t.Fatalf("cross-fs rename = %+v, want refusal", p)
		}
	})

	t.Run("unavailable root and changed identity refuse", func(t *testing.T) {
		p := Admit(diag("unavailable", "unknown", "unknown", false), nil, base)
		if p.Mode != TransferNone || p.Reason != "root_unavailable" {
			t.Fatalf("preview = %+v", p)
		}
		in := base
		in.ExpectedRootDigest = "stale-digest"
		p = Admit(diag("available", "supported", "same_filesystem", true), new(int64(0)), in)
		if p.Mode != TransferNone || p.Reason != "root_changed" {
			t.Fatalf("changed-root preview = %+v, want re-admission refusal", p)
		}
	})

	t.Run("live preview over a real root, then stale after recreate", func(t *testing.T) {
		svc, _, dir := catalogueTestService(t)
		root := filepath.Join(dir, "media")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		p, err := svc.PreviewTransfer(t.Context(), baseWithRoot(root, size))
		if err != nil {
			t.Fatal(err)
		}
		if p.Mode != TransferHardlink || p.RootDigest == "" || !p.Sufficient {
			t.Fatalf("live preview = %+v", p)
		}
		if err := os.RemoveAll(root); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		stale := baseWithRoot(root, size)
		stale.ExpectedRootDigest = p.RootDigest
		p2, err := svc.PreviewTransfer(t.Context(), stale)
		if err != nil {
			t.Fatal(err)
		}
		if p2.Mode != TransferNone || p2.Reason != "root_changed" {
			t.Fatalf("stale preview = %+v, want root_changed after recreate", p2)
		}
		// A missing root previews unavailable, never an empty success.
		p3, err := svc.PreviewTransfer(t.Context(), baseWithRoot(filepath.Join(dir, "missing"), size))
		if err != nil {
			t.Fatal(err)
		}
		if p3.Mode != TransferNone || p3.Reason != "root_unavailable" || p3.SufficientKnown {
			t.Fatalf("missing-root preview = %+v", p3)
		}
	})
}

func baseWithRoot(root string, size int64) AdmissionInput {
	return AdmissionInput{
		RootPath: root, SourcePath: "a.mkv", DestinationPath: "b.mkv",
		SizeBytes: size, RequestedMode: "auto",
	}
}
