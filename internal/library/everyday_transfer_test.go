package library

import (
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func TestCorrectEverydayTransfer(t *testing.T) {
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "store.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	seedIntent := func(id, removalOp int64, state, policy string, seeding any, itemRevision int64) {
		t.Helper()
		err := db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
					origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
					remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
				 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
					'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO download_item
				(id, client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
				VALUES (11, 'cinema', NULL, 'item-1', 'torrent', 'Dune 2021 1080p', 100, 'import_pending', 'completed', ?, 100, 100)`, itemRevision); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO client_cleanup_intent (
				revision, removal_operation_id, item_record_id, item_revision, branch,
				completion_id, failure_history_id, producer_digest, effect, config_revision,
				policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
				seeding_revision, dependency_namespace, dependency_id, dependency_revision,
				dependency_digest, state, reason)
				VALUES (1, ?, 11, ?, 'completed', ?, NULL, ?, 'record_only', 1, ?, 1, 1, 1,
				?, NULL, NULL, NULL, NULL, ?, 'removal_unknown')`,
				removalOp, itemRevision, id, strings.Repeat("a", 64), policy, seeding, state)
			return err
		})
		if err != nil {
			t.Fatalf("seed intent %d: %v", id, err)
		}
	}
	reqFor := func(op int64) EverydayCorrectionRequest {
		return EverydayCorrectionRequest{
			RequestID: "0123456789abcdef0123456789abcdef", RemedyID: "reconcile_client",
			OperationNamespace: "client.removal", OperationID: op,
			ExpectedEvidenceRevision: 7, ExpectedEnvironmentRevision: 10,
		}
	}
	correct := func(r EverydayCorrectionRequest, now int64) (EverydayCorrectionResult, error) {
		var out EverydayCorrectionResult
		err := db.Write(ctx, func(tx *sql.Tx) error {
			var err2 error
			out, err2 = CorrectEverydayTransfer(ctx, tx, r, now)
			return err2
		})
		return out, err
	}
	countAttempts := func(op int64) int64 {
		var n int64
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM client_recovery_attempt WHERE operation_namespace = 'client.removal' AND operation_id = ?`, op).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Unsupported and malformed remedies never charge.
	bad := reqFor(900)
	bad.RemedyID = "recheck_root"
	if _, err := correct(bad, 1000); !errors.Is(err, ErrEverydayUnsupported) {
		t.Fatalf("root remedy err = %v, want ErrEverydayUnsupported", err)
	}
	bad = reqFor(900)
	bad.OperationNamespace = "unknown.owner"
	if _, err := correct(bad, 1000); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("bad namespace err = %v, want ErrInvalidInput", err)
	}

	// Exact receipt required: no cleanup intent for this removal
	// operation, no charge.
	if _, err := correct(reqFor(900), 1000); !errors.Is(err, ErrEverydayCorrectionNotFound) {
		t.Fatalf("absent intent err = %v, want ErrEverydayCorrectionNotFound", err)
	}
	if n := countAttempts(900); n != 0 {
		t.Fatalf("absent intent charged %d attempts, want 0", n)
	}

	// Custody fence: pending, kept, seeding and complete payloads
	// charge nothing and are never disposed or reopened here.
	seedIntent(901, 901, "pending", "configured", nil, 1)
	seedIntent(902, 902, "unknown", "disabled", nil, 1)
	seedIntent(903, 903, "unknown", "configured", 5, 1)
	seedIntent(904, 904, "complete", "configured", nil, 1)
	for _, op := range []int64{901, 902, 903, 904} {
		if _, err := correct(reqFor(op), 1000); !errors.Is(err, ErrEverydayConflict) {
			t.Fatalf("held op %d err = %v, want ErrEverydayConflict", op, err)
		}
		if n := countAttempts(op); n != 0 {
			t.Fatalf("held op %d charged %d attempts, want 0 (fence)", op, n)
		}
	}

	// Unknown intent: one bounded observation-only charge, unchanged
	// key dedupes with no new send, intent and item untouched.
	seedIntent(905, 905, "unknown", "configured", nil, 1)
	got, err := correct(reqFor(905), 1000)
	if err != nil {
		t.Fatalf("transfer correct: %v", err)
	}
	if !got.Charged || got.CorrectionID != 1 || got.BlockerKind != "incomplete" ||
		got.State != "reserved" || got.DueAt != 1001 {
		t.Fatalf("first transfer correct = %+v", got)
	}
	again, err := correct(reqFor(905), 1005)
	if err != nil || again.Charged || again.CorrectionID != 1 {
		t.Fatalf("unchanged transfer correct = %+v err=%v", again, err)
	}
	var state string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state FROM client_cleanup_intent WHERE removal_operation_id = 905`).Scan(&state)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "unknown" {
		t.Fatalf("intent state after charge = %q, want unknown (observation only, no disposal)", state)
	}

	// Obsolete evidence conflicts and cannot clear the current row.
	stale := reqFor(905)
	stale.ExpectedEvidenceRevision = 6
	if _, err := correct(stale, 1006); !errors.Is(err, ErrEverydayConflict) {
		t.Fatalf("obsolete evidence err = %v, want ErrEverydayConflict", err)
	}

	// Exhaustion under one key parks exhausted without resetting.
	failKey := func() {
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx,
				`UPDATE client_recovery_attempt SET state = 'failed'
				 WHERE operation_namespace = 'client.removal' AND operation_id = 905 AND blocker_kind = 'incomplete'
				   AND evidence_revision = 7 AND environment_revision = 10 AND state = 'reserved'`)
			return err
		}); err != nil {
			t.Fatalf("fail reserved row: %v", err)
		}
	}
	failKey()
	if second, err := correct(reqFor(905), 1010); err != nil || !second.Charged || second.CorrectionID != 2 {
		t.Fatalf("second transfer = %+v err=%v", second, err)
	}
	failKey()
	if third, err := correct(reqFor(905), 1020); err != nil || !third.Charged || third.CorrectionID != 3 {
		t.Fatalf("third transfer = %+v err=%v", third, err)
	}
	failKey()
	if done, err := correct(reqFor(905), 1030); err != nil || done.Charged || !done.Exhausted || done.CorrectionID != 3 {
		t.Fatalf("exhausted transfer = %+v err=%v", done, err)
	}

	// Fileplace transfer (no cleanup intent) charges under its own
	// operation; sibling removal operations stay untouched.
	fileReq := reqFor(906)
	fileReq.OperationNamespace = "fileplace.file_operation"
	fileReq.OperationID = 906
	if got, err := correct(fileReq, 1000); err != nil || !got.Charged || got.BlockerKind != "incomplete" {
		t.Fatalf("fileplace transfer = %+v err=%v", got, err)
	}
	if n := countAttempts(901); n != 0 {
		t.Fatalf("sibling held op charged %d attempts, want 0", n)
	}
}
