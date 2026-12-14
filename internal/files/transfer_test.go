package files

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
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

// TestM07TransferReceiptTruth proves the actual-mode label always comes
// from the producer receipt: a copy receipt is copied-not-linked even when
// a hardlink was previewed, and a hardlink-only preview whose receipt is a
// copy is flagged as a fallback violation, never as a link.
func TestM07TransferReceiptTruth(t *testing.T) {
	copyResult := fileplace.Result{State: "published", Transfer: &fileplace.TransferReceipt{Mode: fileplace.ModeCopy}}
	p := Admit(diag("available", "supported", "same_filesystem", true), new(int64(0)), AdmissionInput{HardlinkOnly: true})
	o := OutcomeFromReceipt(p, copyResult)
	if o.ActualMode != TransferCopy || o.Label != "copied_not_linked" || o.Reason != "hardlink_only_fallback" || !o.Fallback {
		t.Fatalf("hardlink-only copy outcome = %+v, want flagged copied-not-linked fallback", o)
	}
	auto := Admit(diag("available", "supported", "same_filesystem", true), new(int64(0)), AdmissionInput{})
	o = OutcomeFromReceipt(auto, fileplace.Result{State: "published", Transfer: &fileplace.TransferReceipt{Mode: TransferHardlink}})
	if o.ActualMode != TransferHardlink || o.Label != "linked" || o.Fallback {
		t.Fatalf("hardlink outcome = %+v, want linked without fallback", o)
	}
	blocked := OutcomeFromReceipt(auto, fileplace.Result{State: "blocked", Reasons: []fileplace.Reason{{Code: fileplace.ReasonNoSpace}}})
	if blocked.ActualMode != TransferNone || blocked.Reason != fileplace.ReasonNoSpace {
		t.Fatalf("blocked outcome = %+v, want no_space refusal", blocked)
	}
	// A read-only root admits no mode, however much free space it claims.
	p = Admit(diag("read_only", "unknown", "unknown", false), new(int64(1<<40)), AdmissionInput{})
	if p.Mode != TransferNone || p.Reason != "read_only" {
		t.Fatalf("read-only preview = %+v, want refusal", p)
	}
	// An expected digest never matches an evidence-free (empty) digest.
	p = Admit(PathReport{State: "available", Hardlink: "supported", InodeStable: true}, new(int64(0)), AdmissionInput{ExpectedRootDigest: "digest-1"})
	if p.Mode != TransferNone || p.Reason != "root_changed" {
		t.Fatalf("empty-digest preview = %+v, want root_changed refusal", p)
	}
}

// TestM07TransferPublish proves the governed publish path: live
// re-admission immediately before the placement, hardlink admission mapped
// onto the producer's hardlink mode (no auto copy fallback), copy labelled
// copied-not-linked, rename through the move branch, and preview refusals
// (stale root, insufficient current capacity) leaving source and
// destination untouched.
func TestM07TransferPublish(t *testing.T) {
	svc, reg, root, revision := publicationFixture(t)
	ctx := t.Context()
	placer := fileplace.NewPlacer(reg, nil)
	admit := func(src, dst string, size int64) AdmissionInput {
		return AdmissionInput{RootPath: root, SourcePath: src, DestinationPath: dst, SizeBytes: size, RequestedMode: "auto"}
	}

	putRooted(t, root, "incoming/link.mkv", "link bytes")
	in := admit("incoming/link.mkv", "Linked/link.mkv", int64(len("link bytes")))
	in.HardlinkOnly = true
	o, err := svc.PublishTransfer(ctx, placer, in, publicationRequest(revision, "incoming/link.mkv", "Linked/link.mkv", "link bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if o.ActualMode != TransferHardlink || o.Label != "linked" || o.Fallback || o.Result.State != "published" {
		t.Fatalf("hardlink-only outcome = %+v", o)
	}
	if got := rootedBody(t, root, "Linked/link.mkv"); got != "link bytes" {
		t.Fatalf("linked bytes = %q", got)
	}
	if got := rootedBody(t, root, "incoming/link.mkv"); got != "link bytes" {
		t.Fatalf("hardlink source changed: %q", got)
	}

	putRooted(t, root, "incoming/copy2.mkv", "copy bytes")
	in = admit("incoming/copy2.mkv", "Copied/copy2.mkv", int64(len("copy bytes")))
	in.RequestedMode = "copy"
	o, err = svc.PublishTransfer(ctx, placer, in, publicationRequest(revision, "incoming/copy2.mkv", "Copied/copy2.mkv", "copy bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if o.ActualMode != TransferCopy || o.Label != "copied_not_linked" || o.Fallback {
		t.Fatalf("copy outcome = %+v, want truthful copied-not-linked", o)
	}
	if got := rootedBody(t, root, "Copied/copy2.mkv"); got != "copy bytes" {
		t.Fatalf("copied bytes = %q", got)
	}

	putRooted(t, root, "incoming/move.mkv", "move bytes")
	in = admit("incoming/move.mkv", "Moved/move.mkv", int64(len("move bytes")))
	in.RequestedMode = "rename"
	moveReq := publicationRequest(revision, "incoming/move.mkv", "Moved/move.mkv", "move bytes")
	moveReq.WorkKind = fileplace.WorkRename
	moveReq.Selection = nil
	fileID := int64(7)
	moveReq.FileID = &fileID
	o, err = svc.PublishTransfer(ctx, placer, in, moveReq)
	if err != nil {
		t.Fatal(err)
	}
	if o.ActualMode != TransferRename || o.Fallback {
		t.Fatalf("rename outcome = %+v, want actual rename", o)
	}
	if _, err := os.Stat(filepath.Join(root, "incoming/move.mkv")); !os.IsNotExist(err) {
		t.Fatalf("rename left source behind: %v", err)
	}
	if got := rootedBody(t, root, "Moved/move.mkv"); got != "move bytes" {
		t.Fatalf("moved bytes = %q", got)
	}

	// Stale root identity: refused at re-admission, no placement attempted.
	putRooted(t, root, "incoming/stale.mkv", "stale bytes")
	in = admit("incoming/stale.mkv", "Stale/stale.mkv", int64(len("stale bytes")))
	in.ExpectedRootDigest = "stale-digest"
	o, err = svc.PublishTransfer(ctx, placer, in, publicationRequest(revision, "incoming/stale.mkv", "Stale/stale.mkv", "stale bytes"))
	if err != nil {
		t.Fatal(err)
	}
	if o.ActualMode != TransferNone || o.Reason != "root_changed" || o.Result.OperationID != 0 {
		t.Fatalf("stale outcome = %+v, want root_changed refusal with no placement", o)
	}
	if _, err := os.Stat(filepath.Join(root, "Stale/stale.mkv")); !os.IsNotExist(err) {
		t.Fatalf("refused publish created destination: %v", err)
	}

	// Insufficient current headroom for the copy charge: refused before work.
	const huge = int64(1) << 62
	putRooted(t, root, "incoming/huge.mkv", "huge bytes")
	in = admit("incoming/huge.mkv", "Huge/huge.mkv", huge)
	in.RequestedMode = "copy"
	hugeReq := publicationRequest(revision, "incoming/huge.mkv", "Huge/huge.mkv", "huge bytes")
	hugeReq.SourceIdentity.SizeBytes = huge
	o, err = svc.PublishTransfer(ctx, placer, in, hugeReq)
	if err != nil {
		t.Fatal(err)
	}
	if o.ActualMode != TransferNone || o.Reason != "insufficient_capacity" || o.Result.OperationID != 0 {
		t.Fatalf("huge outcome = %+v, want insufficient_capacity refusal with no placement", o)
	}
	if _, err := os.Stat(filepath.Join(root, "Huge/huge.mkv")); !os.IsNotExist(err) {
		t.Fatalf("capacity-refused publish created destination: %v", err)
	}
	if got := rootedBody(t, root, "incoming/huge.mkv"); got != "huge bytes" {
		t.Fatalf("source changed on refusal: %q", got)
	}
}
