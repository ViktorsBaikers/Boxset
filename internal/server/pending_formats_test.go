package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestOpsPendingFormats proves prior-supported pending work survives as the
// same accepted work in the private recovery projection: exact job and
// recovery-attempt identities, revisions and retry spend are retained,
// unknown-kind (unknown version/provenance) work is explicit review, and a
// restart neither refills the spend nor resets the work.
func TestOpsPendingFormats(t *testing.T) {
	type jobSpec struct {
		ID          int64  `json:"id"`
		Kind        string `json:"kind"`
		State       string `json:"state"`
		Attempts    int64  `json:"attempts"`
		MaxAttempts int64  `json:"maxAttempts"`
		Revision    int64  `json:"revision"`
		Review      bool   `json:"review"`
		Reason      string `json:"reason"`
	}
	type attemptSpec struct {
		ID          int64  `json:"id"`
		Namespace   string `json:"namespace"`
		Blocker     string `json:"blocker"`
		State       string `json:"state"`
		Ordinal     int64  `json:"ordinal"`
		MaxAttempts int64  `json:"maxAttempts"`
		Review      bool   `json:"review"`
	}
	var fixture struct {
		Jobs             []jobSpec     `json:"jobs"`
		RecoveryAttempts []attemptSpec `json:"recoveryAttempts"`
	}
	raw, err := os.ReadFile("testdata/ops-pending-formats.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Jobs) != 3 || len(fixture.RecoveryAttempts) != 2 {
		t.Fatalf("fixture = %+v, want 3 jobs and 2 attempts", fixture)
	}

	seedJobs := func(t *testing.T, db *store.DB) {
		t.Helper()
		err := db.Write(t.Context(), func(tx *sql.Tx) error {
			for i, j := range fixture.Jobs {
				class := "required"
				if j.State == "failed" {
					class = "optional"
				}
				reason := sql.NullString{}
				if j.Reason != "" {
					reason = sql.NullString{String: j.Reason, Valid: true}
				}
				lease := sql.NullString{}
				if j.State == "review" {
					lease = sql.NullString{String: "earlier-boot", Valid: true}
				}
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO job
					(id, kind, class, lane, dedupe_key, concurrency_key, params, state, reason_code,
					 attempts, max_attempts, due_at, lease_owner, created_at, updated_at, revision)
					VALUES (?, ?, ?, 'background', ?, ?, '{}', ?, ?, ?, ?, 1000, ?, 900, 950, ?)`,
					j.ID, j.Kind, class, "pending-format-"+j.Kind, "pending-format-"+j.Kind,
					j.State, reason, j.Attempts, j.MaxAttempts, lease, j.Revision); err != nil {
					return err
				}
				_ = i
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seedAttempts := func(t *testing.T, db *store.DB) {
		t.Helper()
		for _, a := range fixture.RecoveryAttempts {
			seedRecoveryRow(t, db, a.Namespace, a.ID, a.Blocker, a.State, a.Ordinal)
		}
	}

	t.Run("projection_retains_exact_pending_identities_and_spend", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		seedJobs(t, in.db)
		seedAttempts(t, in.db)

		got, code, body := recoveryGET(t, in, cookie.Name+"="+cookie.Value)
		if code != 200 {
			t.Fatalf("GET = %d body=%s", code, body)
		}
		if got.OverallReady || !got.ReviewRequired {
			t.Fatalf("recovery = %+v, want not overall-ready with explicit review", got)
		}
		if got.PendingTotal != int64(len(fixture.Jobs)+len(fixture.RecoveryAttempts)) {
			t.Fatalf("pending total = %d, want %d retained rows (denominator)", got.PendingTotal, len(fixture.Jobs)+len(fixture.RecoveryAttempts))
		}
		jobs := map[int64]struct {
			kind, state, reason     string
			attempts, max, revision int64
			review                  bool
		}{}
		attempts := map[int64]struct {
			ns, blocker, state string
			ordinal, max       int64
			review             bool
		}{}
		for _, p := range got.Pending {
			switch p.Family {
			case "job":
				jobs[p.ID] = struct {
					kind, state, reason     string
					attempts, max, revision int64
					review                  bool
				}{p.Name, p.State, p.Reason, p.Attempts, p.MaxAttempts, p.Revision, p.Review}
			case "recovery_attempt":
				attempts[p.ID] = struct {
					ns, blocker, state string
					ordinal, max       int64
					review             bool
				}{p.OperationNamespace, p.Name, p.State, p.Attempts, p.MaxAttempts, p.Review}
			default:
				t.Fatalf("pending family = %q, want job or recovery_attempt", p.Family)
			}
		}
		for _, j := range fixture.Jobs {
			row, ok := jobs[j.ID]
			if !ok {
				t.Fatalf("pending jobs = %+v, missing job %d", got.Pending, j.ID)
			}
			if row.kind != j.Kind || row.attempts != j.Attempts || row.max != j.MaxAttempts || row.revision != j.Revision || row.review != j.Review {
				t.Fatalf("job %d = %+v, want kind %s attempts %d/%d revision %d review %v", j.ID, row, j.Kind, j.Attempts, j.MaxAttempts, j.Revision, j.Review)
			}
			// The unknown-kind reconciling row may already have been
			// finished to review by the runtime's reconcile sweep; both
			// states are explicit review and neither resets attempts.
			if row.state != j.State && (j.State != "reconciling" || row.state != "review") {
				t.Fatalf("job %d state = %q, want %q (or its reconciled review)", j.ID, row.state, j.State)
			}
			if j.Reason == "handler_missing" && row.reason != "handler_missing" {
				t.Fatalf("job %d reason = %q, want handler_missing retained", j.ID, row.reason)
			}
		}
		for _, a := range fixture.RecoveryAttempts {
			row, ok := attempts[a.ID]
			if !ok {
				t.Fatalf("pending attempts = %+v, missing operation %d", got.Pending, a.ID)
			}
			if row.ns != a.Namespace || row.blocker != a.Blocker || row.state != a.State ||
				row.ordinal != a.Ordinal || row.max != a.MaxAttempts || row.review != a.Review {
				t.Fatalf("attempt %d = %+v, want %+v", a.ID, row, a)
			}
		}
	})

	t.Run("restart_keeps_retry_spend_and_pending_rows", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		seedJobs(t, db)
		seedAttempts(t, db)
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		serving, err := Start(ctx, ServeConfig{
			DataDir:      dir,
			Port:         "0",
			Version:      "test",
			SetupHint:    "boxset setup-token",
			Log:          testLog,
			CrashMonitor: func(string) (func(), error) { return func() {}, nil },
			CloseStore:   func(db *store.DB) error { return db.Close() },
			Boot:         "second-boot",
		})
		if err != nil {
			t.Fatalf("restart Start: %v", err)
		}
		defer func() { _ = serving.Stop(context.Background()) }()

		// Retry spend survived: reserving the unchanged recovery key
		// returns the spent row and charges nothing (no ordinal refill,
		// no fresh budget), for both the mid-budget and exhausted keys.
		for _, a := range fixture.RecoveryAttempts {
			key := queue.RecoveryKey{OperationNamespace: a.Namespace, OperationID: a.ID,
				BlockerKind: a.Blocker, EvidenceRevision: 7, EnvironmentRevision: 10}
			var again queue.RecoveryAttempt
			var created bool
			err := serving.Effects.DB.Write(ctx, func(tx *sql.Tx) error {
				var werr error
				again, created, werr = queue.ReserveRecovery(ctx, tx, key, time.Now().Unix()+5000)
				return werr
			})
			exhausted := errors.Is(err, queue.ErrRecoveryExhausted)
			if (err != nil && !exhausted) || created || again.Ordinal != a.Ordinal || exhausted != (a.State == "review" && a.Ordinal >= a.MaxAttempts) {
				t.Fatalf("reserve after restart = %+v created=%v err=%v, want spent ordinal %d retained", again, created, err, a.Ordinal)
			}
		}
		// The retained review job is the same accepted work: same id,
		// attempts, max and revision after the restart's owners ran.
		row, err := serving.Effects.DB.ReadJob(ctx, fixture.Jobs[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		want := fixture.Jobs[0]
		if row.Kind != want.Kind || row.Attempts != int(want.Attempts) || row.MaxAttempts != int(want.MaxAttempts) || row.State != "review" {
			t.Fatalf("review job after restart = %+v, want %s attempts %d/%d review", row, want.Kind, want.Attempts, want.MaxAttempts)
		}
	})
}
