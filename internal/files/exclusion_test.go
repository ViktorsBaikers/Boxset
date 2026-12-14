package files

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestM07BinExclusion proves actual bin-scope resolution: zero-config
// default, verified central and nested routes, identity-based exclusion
// (renamed bins and symlink aliases excluded, same-named strangers not),
// and honest unknown scope for an unverifiable central bin. Reader
// witnesses stay explicitly not runtime-proved (M10 owns live readers).
func TestM07BinExclusion(t *testing.T) {
	svc, _, dir := catalogueTestService(t)
	ctx := t.Context()
	root := filepath.Join(dir, "media")
	mk := func(rel string) string {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	mk(".boxset-recycle/kept.mkv")
	mk("sub/.boxset-recycle/stranger.mkv")
	mk("Movie.2024.mkv")

	t.Run("zero-config default scope excludes by identity, not spelling", func(t *testing.T) {
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root})
		if err != nil {
			t.Fatal(err)
		}
		if scope.Mode != BinDefault || scope.State != "resolved" || !scope.BinExists || scope.BinRelativePath != ".boxset-recycle" {
			t.Fatalf("scope = %+v", scope)
		}
		if excluded, known := svc.Excludes(scope, ".boxset-recycle/kept.mkv"); !excluded || !known {
			t.Fatalf("bin member excluded = %v known %v", excluded, known)
		}
		if excluded, _ := svc.Excludes(scope, "sub/.boxset-recycle/stranger.mkv"); excluded {
			t.Fatal("same-named stranger directory excluded by spelling alone")
		}
		if excluded, _ := svc.Excludes(scope, "Movie.2024.mkv"); excluded {
			t.Fatal("library media excluded")
		}
		// Symlink alias into the bin is excluded by identity.
		if err := os.Symlink(filepath.Join(root, ".boxset-recycle"), filepath.Join(root, "alias")); err != nil {
			t.Fatal(err)
		}
		if excluded, _ := svc.Excludes(scope, "alias/kept.mkv"); !excluded {
			t.Fatal("symlink alias into the bin not excluded")
		}
	})

	t.Run("central renamed bin excluded, missing central is unknown", func(t *testing.T) {
		central := filepath.Join(dir, "retained-elsewhere")
		if err := os.MkdirAll(central, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(central, "kept.mkv"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root, CentralBinPath: central})
		if err != nil {
			t.Fatal(err)
		}
		if scope.Mode != BinCentral || scope.State != "resolved" || !scope.BinExists {
			t.Fatalf("central scope = %+v", scope)
		}
		if excluded, known := svc.Excludes(scope, filepath.Join(central, "kept.mkv")); !excluded || !known {
			t.Fatalf("renamed central bin member excluded = %v known %v, want identity exclusion", excluded, known)
		}
		if excluded, _ := svc.Excludes(scope, filepath.Join(root, ".boxset-recycle/kept.mkv")); excluded {
			t.Fatal("default-named dir excluded under a central scope")
		}

		missing, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root, CentralBinPath: filepath.Join(dir, "gone")})
		if err != nil {
			t.Fatal(err)
		}
		if missing.State != "unknown" || missing.Reason != "central_unavailable" {
			t.Fatalf("missing central scope = %+v", missing)
		}
		if excluded, known := svc.Excludes(missing, filepath.Join(central, "kept.mkv")); excluded || known {
			t.Fatalf("unknown scope claimed excluded=%v known=%v, want no guessed success", excluded, known)
		}
	})

	t.Run("nested configured bin scope", func(t *testing.T) {
		mk("vault/hidden.mkv")
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root, NestedBinRel: "vault"})
		if err != nil {
			t.Fatal(err)
		}
		if scope.Mode != BinNested || scope.BinRelativePath != "vault" || scope.State != "resolved" {
			t.Fatalf("nested scope = %+v", scope)
		}
		if excluded, _ := svc.Excludes(scope, "vault/hidden.mkv"); !excluded {
			t.Fatal("nested bin member not excluded")
		}
		if excluded, _ := svc.Excludes(scope, ".boxset-recycle/kept.mkv"); excluded {
			t.Fatal("default bin excluded under a nested scope")
		}
		// A traversal spelling cannot widen the nested scope.
		escape, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root, NestedBinRel: "../outside"})
		if err != nil {
			t.Fatal(err)
		}
		if escape.Mode != BinUnknown || escape.State != "unknown" || escape.Reason != "nested_invalid" {
			t.Fatalf("escaping nested scope = %+v, want refused", escape)
		}
	})

	t.Run("reader witnesses are retained-negative, never runtime proof", func(t *testing.T) {
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root})
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for _, w := range scope.Readers {
			seen[w.Reader] = true
			if w.RuntimeProved {
				t.Fatalf("reader witness %+v claims runtime proof without a live reader", w)
			}
			if w.Mechanism == "" || w.Evidence == "" {
				t.Fatalf("reader witness %+v missing mechanism/evidence", w)
			}
		}
		for _, reader := range []string{"plex", "jellyfin", "emby"} {
			if !seen[reader] {
				t.Fatalf("no %s reader witness", reader)
			}
		}
	})

	t.Run("unavailable root is explicit", func(t *testing.T) {
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: filepath.Join(dir, "missing")})
		if err != nil {
			t.Fatal(err)
		}
		if scope.State != "unavailable" || scope.Mode != BinUnknown {
			t.Fatalf("scope = %+v", scope)
		}
		if excluded, known := svc.Excludes(scope, "anything.mkv"); excluded || known {
			t.Fatalf("unavailable scope excluded=%v known=%v", excluded, known)
		}
	})

	t.Run("renamed bin keeps captured identity, recreated stranger does not inherit scope", func(t *testing.T) {
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root})
		if err != nil {
			t.Fatal(err)
		}
		if scope.BinInode == 0 {
			t.Fatalf("scope captured no bin identity: %+v", scope)
		}
		if err := os.Rename(filepath.Join(root, ".boxset-recycle"), filepath.Join(root, "vault2")); err != nil {
			t.Fatal(err)
		}
		mk(".boxset-recycle/stranger.mkv")
		if excluded, known := svc.Excludes(scope, "vault2/kept.mkv"); !excluded || !known {
			t.Fatalf("renamed bin member excluded=%v known=%v, want captured-identity exclusion", excluded, known)
		}
		if excluded, _ := svc.Excludes(scope, ".boxset-recycle/stranger.mkv"); excluded {
			t.Fatal("recreated same-named stranger inherited the captured bin scope")
		}
		// Restore the arrangement later subtests/tests in this func rely on.
		if err := os.RemoveAll(filepath.Join(root, ".boxset-recycle")); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(filepath.Join(root, "vault2"), filepath.Join(root, ".boxset-recycle")); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("nested bin escaping the root through a symlink is unknown", func(t *testing.T) {
		outside := filepath.Join(dir, "outside-bin")
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(outside, "kept.mkv"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(root, "esclink")); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Remove(filepath.Join(root, "esclink")) }()
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root, NestedBinRel: "esclink"})
		if err != nil {
			t.Fatal(err)
		}
		if scope.State != "unknown" || scope.Reason != "nested_outside_root" {
			t.Fatalf("escaping nested scope = %+v, want unknown/nested_outside_root", scope)
		}
		if excluded, known := svc.Excludes(scope, "esclink/kept.mkv"); excluded || known {
			t.Fatalf("escaping nested scope claimed excluded=%v known=%v", excluded, known)
		}
	})

	t.Run("central bin on another filesystem warns", func(t *testing.T) {
		shmRoot, err := os.Stat("/dev/shm")
		if err != nil || !shmRoot.IsDir() {
			t.Skip("/dev/shm unavailable")
		}
		deviceOf := func(info os.FileInfo) uint64 {
			if st, ok := info.Sys().(*syscall.Stat_t); ok && st != nil {
				return uint64(st.Dev)
			}
			return 0
		}
		rootInfo, err := os.Stat(root)
		if err != nil {
			t.Fatal(err)
		}
		if deviceOf(shmRoot) == 0 || deviceOf(shmRoot) == deviceOf(rootInfo) {
			t.Skip("/dev/shm shares the root device here")
		}
		central, err := os.MkdirTemp("/dev/shm", "boxset-bin-scope-*")
		if err != nil {
			t.Skipf("/dev/shm not writable here: %v", err)
		}
		defer func() { _ = os.RemoveAll(central) }()
		scope, err := svc.ResolveBinScope(ctx, BinScopeInput{RootPath: root, CentralBinPath: central})
		if err != nil {
			t.Fatal(err)
		}
		if scope.Mode != BinCentral || scope.State != "resolved" || scope.SameFilesystem || !scope.CrossFilesystemWarning {
			t.Fatalf("cross-filesystem central scope = %+v, want resolved + warning", scope)
		}
	})
}
