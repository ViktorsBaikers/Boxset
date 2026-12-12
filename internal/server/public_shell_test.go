//go:build e2e && unix

package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestPublicShellWorker runs web/e2e/restoration.spec.ts against the real
// production servers at the root base and under /media: the worker script is
// served no-cache and rewritten, the activated worker's caches hold public
// build assets only, and the public shell reopens while offline. Run after
// `bun --cwd=web run build` in the same runner child.
func TestPublicShellWorker(t *testing.T) {
	env := os.Environ()
	for name, base := range map[string]string{
		"BOXSET_RESTORATION_DEV_URL":     "",
		"BOXSET_RESTORATION_PREVIEW_URL": "/media",
	} {
		s, err := New(base)
		if err != nil {
			t.Fatalf("New(%q): %v (run `bun --cwd=web run build` first)", base, err)
		}
		s.SetState(Ready)
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() { _ = s.Serve(ln) }()
		t.Cleanup(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = s.Shutdown(ctx)
		})
		env = append(env, fmt.Sprintf("%s=http://%s%s/", name, ln.Addr().String(), base))
	}
	web := filepath.Join("..", "..", "web")
	report := filepath.Join(web, "test-results", "report.json")
	if err := os.RemoveAll(report); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"), "test", "restoration.spec.ts")
	cmd.Dir = web
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("playwright: %v\n%s", err, out)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Stats struct{ Expected, Unexpected, Skipped, Flaky int }
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Stats.Expected < 2 || got.Stats.Unexpected != 0 || got.Stats.Skipped != 0 || got.Stats.Flaky != 0 {
		t.Fatalf("playwright stats %+v: want both bases passed and none failed, skipped or flaky", got.Stats)
	}
	t.Logf("PUBLIC-SHELL-WORKER passed=%d bases=\"\",/media", got.Stats.Expected)
}
