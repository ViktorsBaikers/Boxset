package files

import (
	"os"
	"path/filepath"
	"sync"
	"testing"
)

// TestM07Path proves one live rooted diagnosis: dated case/normalization/
// hardlink/bin/inode evidence on a real throwaway root, the unavailable and
// read-only refusals staying explicit, a recreated root changing identity,
// and concurrent probes agreeing (P09 + local P19/P20 controls).
func TestM07Path(t *testing.T) {
	svc, _, dir := catalogueTestService(t)
	ctx := t.Context()

	t.Run("positive live diagnosis", func(t *testing.T) {
		root := filepath.Join(dir, "media")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		report, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if report.State != "available" || !report.Writable || report.ObservedAt != 1705028645 {
			t.Fatalf("report = %+v", report)
		}
		if report.Case != "sensitive" {
			t.Fatalf("case = %q, want sensitive on this host", report.Case)
		}
		if report.Hardlink != "supported" || !report.InodeStable {
			t.Fatalf("hardlink/inode = %q stable %v, want supported+stable", report.Hardlink, report.InodeStable)
		}
		if report.BinRename != "same_filesystem" {
			t.Fatalf("binRename = %q, want same_filesystem", report.BinRename)
		}
		if report.Device == 0 || report.Inode == 0 || report.RootDigest == "" || !report.SelfSameFile {
			t.Fatalf("identity = dev %d ino %d digest %q self %v", report.Device, report.Inode, report.RootDigest, report.SelfSameFile)
		}
		// Probe artefacts are cleaned up: only the bin directory remains.
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if e.Name() != ".boxset-recycle" {
				t.Fatalf("probe left %q behind in the root", e.Name())
			}
		}
		// A reprobe of the unchanged root carries the same identity.
		again, err := svc.DiagnosePath(ctx, root)
		if err != nil || again.RootDigest != report.RootDigest {
			t.Fatalf("reprobe digest = %q err %v, want the same %q", again.RootDigest, err, report.RootDigest)
		}
	})

	t.Run("unavailable roots are explicit, never empty success", func(t *testing.T) {
		report, err := svc.DiagnosePath(ctx, filepath.Join(dir, "missing"))
		if err != nil {
			t.Fatal(err)
		}
		if report.State != "unavailable" || report.Evidence != "root_unavailable" || report.RootDigest != "" {
			t.Fatalf("missing root report = %+v", report)
		}
		file := filepath.Join(dir, "afile")
		if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		report, err = svc.DiagnosePath(ctx, file)
		if err != nil {
			t.Fatal(err)
		}
		if report.State != "unavailable" || report.Evidence != "not_a_directory" {
			t.Fatalf("file root report = %+v", report)
		}
	})

	t.Run("read-only root reports read_only with unknown write facts", func(t *testing.T) {
		root := filepath.Join(dir, "locked")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(root, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
		report, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if report.State != "read_only" || report.Writable || report.Case != "unknown" || report.Hardlink != "unknown" {
			t.Fatalf("read-only report = %+v, want write-dependent facts unknown", report)
		}
	})

	t.Run("recreated root changes identity", func(t *testing.T) {
		root := filepath.Join(dir, "changing")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		before, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(root); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		after, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if before.RootDigest == "" || after.RootDigest == before.RootDigest {
			t.Fatalf("digests before %q after %q, want a changed identity after recreate", before.RootDigest, after.RootDigest)
		}
	})

	t.Run("concurrent probes agree on the full route", func(t *testing.T) {
		root := filepath.Join(dir, "media")
		var wg sync.WaitGroup
		reports := make(chan PathReport, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				report, err := svc.DiagnosePath(ctx, root)
				if err != nil {
					t.Errorf("concurrent probe: %v", err)
					return
				}
				reports <- report
			}()
		}
		wg.Wait()
		close(reports)
		var digest string
		for report := range reports {
			if report.State != "available" || report.Hardlink != "supported" || !report.InodeStable || report.BinRename != "same_filesystem" {
				t.Fatalf("concurrent report = %+v, want full supported route", report)
			}
			if digest == "" {
				digest = report.RootDigest
			} else if report.RootDigest != digest {
				t.Fatalf("concurrent digests disagree: %q vs %q", report.RootDigest, digest)
			}
		}
	})

	t.Run("permission-denied root is permission truth, not a guess", func(t *testing.T) {
		root := filepath.Join(dir, "sealed")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(root, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(root, 0o755) })
		if os.Geteuid() == 0 {
			t.Skip("root bypasses permission bits")
		}
		report, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if report.State != "unavailable" || report.Evidence != "permission_denied" || report.RootDigest != "" {
			t.Fatalf("sealed root report = %+v, want unavailable/permission_denied", report)
		}
	})

	t.Run("bin entry that is a file is unsupported, never same_filesystem", func(t *testing.T) {
		root := filepath.Join(dir, "binfile")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".boxset-recycle"), []byte("not a dir"), 0o644); err != nil {
			t.Fatal(err)
		}
		report, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if report.BinRename != "unsupported" {
			t.Fatalf("binRename = %q, want unsupported for a file at the bin path", report.BinRename)
		}
	})

	t.Run("bin symlink to a same-device directory stays same_filesystem", func(t *testing.T) {
		root := filepath.Join(dir, "binsymlink")
		if err := os.MkdirAll(filepath.Join(root, "realbin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("realbin", filepath.Join(root, ".boxset-recycle")); err != nil {
			t.Fatal(err)
		}
		report, err := svc.DiagnosePath(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		if report.BinRename != "same_filesystem" {
			t.Fatalf("binRename = %q, want same_filesystem for same-device bin dir", report.BinRename)
		}
	})
}
