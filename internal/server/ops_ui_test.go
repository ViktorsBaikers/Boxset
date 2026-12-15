//go:build e2e && unix

package server

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"
)

// TestOpsOperationsUI is the P023-R recovery/Health subset: the mounted
// operations panels (Updates, Backups, key recovery, restore preview and
// Restart recovery) render over the real served handler in a real
// browser, signed in as the installation's first admin. This slice owns
// the recovery/Health contribution only; the full six-area matrix closes
// with the final operations slice. Run after `bun --cwd=web run build`
// in the same runner child:
//
//	scripts/dev-run.sh -- sh -euc 'bun --cwd=web run build; exec env CGO_ENABLED=0 go test -tags=e2e -count=1 -timeout=570s -v ./internal/server -run "^TestOpsOperationsUI$"'
func TestOpsOperationsUI(t *testing.T) {
	in := newBrowserStreamInstallation(t, "", "owner", nil)
	// One unresolved divergence: the signed-in admin's Restart recovery
	// panel must show the grouped reason/action, never a recovered state.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO client_recovery_attempt
			(operation_namespace, operation_id, blocker_kind, evidence_revision, environment_revision,
			 ordinal, revision, state, due_at, reserved_at)
			VALUES ('fileplace.file_operation', 42, 'root', 7, 10, 1, 1, 'unknown', 1000, 900)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	cmd := browserCommand(ctx, "bun", filepath.Join("node_modules", "@playwright", "test", "cli.js"), "test", "operations.spec.ts")
	cmd.Dir = filepath.Join("..", "..", "web")
	cmd.Env = append(browserEnv(), "BOXSET_OPERATIONS_URL="+in.loopback)
	runSessionBrowser(t, cmd, 7, nil)
	t.Logf("OPS-UI passed=7 recovery=grouped+partial")
}
