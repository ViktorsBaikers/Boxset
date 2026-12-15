//go:build e2e && unix

package server

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// TestOpsOperationsUIHealthProfiles is the SLICE-006 health contribution to
// the mounted operations UI: a signed-in admin downloads one bounded
// runtime profile from the Health control over the real served handler in a
// real browser, with no profile body preview. TestOpsOperationsUI itself is
// already declared by ops_ui_test.go (the P023-R recovery/Health subset with
// its five-case browser run); the root six-area join folds this case into
// that run and raises its expected count. Run after `bun --cwd=web run
// build` in the same runner child:
//
//	scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -tags=e2e -count=1 -timeout=570s -v ./internal/server -run "^TestOpsOperationsUIHealthProfiles$"'
func TestOpsOperationsUIHealthProfiles(t *testing.T) {
	in := newBrowserStreamInstallation(t, "", "owner", nil)

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	cmd := browserCommand(
		ctx,
		"bun",
		filepath.Join("node_modules", "@playwright", "test", "cli.js"),
		"test",
		"operations.spec.ts",
		"-g",
		"runtime profile",
	)
	cmd.Dir = filepath.Join("..", "..", "web")
	cmd.Env = append(browserEnv(), "BOXSET_OPERATIONS_URL="+in.loopback)
	runSessionBrowser(t, cmd, 1, nil)
	t.Logf("OPS-UI passed=1 health=profile-download")
}
