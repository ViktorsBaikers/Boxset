package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/install"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func seedRecoveryRow(t *testing.T, db *store.DB, namespace string, id int64, blocker, state string, ordinal int64) {
	t.Helper()
	err := db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO client_recovery_attempt
			(operation_namespace, operation_id, blocker_kind, evidence_revision, environment_revision,
			 ordinal, revision, state, due_at, reserved_at)
			VALUES (?, ?, ?, 7, 10, ?, 1, ?, 1000, 900)`, namespace, id, blocker, ordinal, state)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func recoveryGET(t *testing.T, in *installation, cookieHeader string) (api.ScopedRecovery, int, string) {
	t.Helper()
	w := request(in.h, http.MethodGet, "/api/v1/system/recovery", "", "Cookie", cookieHeader)
	var out api.ScopedRecovery
	if w.Code == http.StatusOK {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, w.Code, w.Body.String()
}

func TestOpsScopedRecovery(t *testing.T) {
	t.Run("admin_sees_grouped_divergence_member_sees_no_private_counts", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		admin := cookie.Name + "=" + cookie.Value
		seedRecoveryRow(t, in.db, "fileplace.file_operation", 42, queue.RecoveryRoot, queue.RecoveryUnknown, 1)
		seedRecoveryRow(t, in.db, "fileplace.file_operation", 43, queue.RecoveryRoot, queue.RecoveryUnknown, 1)
		seedRecoveryRow(t, in.db, "fileplace.file_operation", 44, queue.RecoverySpace, queue.RecoveryReview, 3)
		seedRecoveryRow(t, in.db, "fileplace.file_operation", 45, queue.RecoveryProbe, queue.RecoverySucceeded, 1)

		got, code, _ := recoveryGET(t, in, admin)
		if code != http.StatusOK {
			t.Fatalf("admin GET = %d", code)
		}
		if got.State != "ready" || !got.ReadReady || got.OverallReady || !got.ReviewRequired {
			t.Fatalf("admin recovery = %+v, want read-ready but not overall ready with review", got)
		}
		if len(got.Groups) != 2 {
			t.Fatalf("groups = %+v, want root/unknown x2 and space/review x1 (succeeded excluded)", got.Groups)
		}
		if got.Groups[0].BlockerKind != "root" || got.Groups[0].State != "unknown" ||
			got.Groups[0].NextAction != "reconciling" || got.Groups[0].Count != 2 {
			t.Fatalf("first group = %+v, want grouped root divergence with reconciling action", got.Groups[0])
		}
		if got.Groups[1].BlockerKind != "space" || got.Groups[1].State != "review" ||
			got.Groups[1].NextAction != "review" || got.Groups[1].Count != 1 {
			t.Fatalf("second group = %+v, want grouped space review with review action", got.Groups[1])
		}

		// The affected key stays fenced by its real owner: reserving the
		// unchanged ambiguity charges nothing and returns the same row.
		key := queue.RecoveryKey{OperationNamespace: "fileplace.file_operation", OperationID: 42,
			BlockerKind: queue.RecoveryRoot, EvidenceRevision: 7, EnvironmentRevision: 10}
		var again queue.RecoveryAttempt
		var created bool
		err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
			var err error
			again, created, err = queue.ReserveRecovery(t.Context(), tx, key, 2000)
			return err
		})
		if err != nil || created || again.State != queue.RecoveryUnknown {
			t.Fatalf("reserve unchanged = %+v created=%v err=%v, want fenced existing unknown row", again, created, err)
		}

		member := func() string {
			t.Helper()
			if _, err := auth.CreateUser(t.Context(), in.db, auth.NewHasher(), "recovery-member", password, auth.RoleMember); err != nil {
				t.Fatal(err)
			}
			w := request(in.h, "POST", "/api/v1/session", credentials("recovery-member"))
			if w.Code != http.StatusCreated || len(w.Result().Cookies()) != 1 {
				t.Fatalf("member sign in = %d", w.Code)
			}
			return w.Result().Cookies()[0].Name + "=" + w.Result().Cookies()[0].Value
		}()
		mgot, mcode, mbody := recoveryGET(t, in, member)
		if mcode != http.StatusOK {
			t.Fatalf("member GET = %d body=%s", mcode, mbody)
		}
		if !mgot.ReadReady || mgot.OverallReady || !mgot.ReviewRequired {
			t.Fatalf("member recovery = %+v, want truthful readiness without detail", mgot)
		}
		if len(mgot.Groups) != 0 || strings.Contains(mbody, "groups") || strings.Contains(mbody, `"count"`) ||
			strings.Contains(mbody, "fileplace") || strings.Contains(mbody, "root") {
			t.Fatalf("member body leaks private recovery detail: %s", mbody)
		}

		if _, code, _ := recoveryGET(t, in, ""); code != http.StatusUnauthorized {
			t.Fatalf("anonymous GET = %d, want 401", code)
		}
	})

	t.Run("clean_ledger_is_overall_ready", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		seedRecoveryRow(t, in.db, "fileplace.file_operation", 45, queue.RecoveryProbe, queue.RecoverySucceeded, 1)
		got, code, _ := recoveryGET(t, in, cookie.Name+"="+cookie.Value)
		if code != http.StatusOK || !got.ReadReady || !got.OverallReady || got.ReviewRequired || len(got.Groups) != 0 {
			t.Fatalf("recovery = %+v code=%d, want overall ready with no groups", got, code)
		}
	})

	t.Run("restart_recovers_accepted_work_and_known_inventory_stays_readable", func(t *testing.T) {
		ctx := t.Context()
		dir := t.TempDir()
		layout := install.Layout{Dir: dir}
		db, err := store.Open(ctx, layout.DB(), store.Options{})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:603', 'movie', 'Synthetic Movie')`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		lib := library.New(db)
		active, err := lib.StageGeneration(ctx, "dataset-a")
		if err != nil {
			t.Fatal(err)
		}
		if err := lib.SetAliases(ctx, 1, &active, []string{"Alpha Alias"}); err != nil {
			t.Fatal(err)
		}
		if err := lib.ActivateGeneration(ctx, active); err != nil {
			t.Fatal(err)
		}
		staging, err := lib.StageGeneration(ctx, "dataset-a")
		if err != nil {
			t.Fatal(err)
		}
		if err := lib.SetAliases(ctx, 1, &staging, []string{"Bravo Alias"}); err != nil {
			t.Fatal(err)
		}
		if err := lib.ActivateGeneration(ctx, staging); err != nil {
			t.Fatal(err)
		}
		seedRecoveryRow(t, db, "fileplace.file_operation", 42, queue.RecoveryRoot, queue.RecoveryUnknown, 1)
		claimed, ok, err := db.ClaimJob(ctx, store.JobBackground, "earlier-boot", time.Now().Unix())
		if err != nil || !ok {
			t.Fatalf("seed claim: ok %v err %v", ok, err)
		}
		if err := db.Close(); err != nil {
			t.Fatalf("seed Close: %v", err)
		}

		serving, err := Start(ctx, ServeConfig{
			DataDir:      dir,
			Port:         "0",
			Version:      "test",
			SetupHint:    "boxset setup-token",
			Log:          testLog,
			CrashMonitor: func(string) (func(), error) { return func() {}, nil },
			CloseStore:   func(db *store.DB) error { return db.Close() },
			Boot:         "this-boot",
		})
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		defer func() { _ = serving.Stop(context.Background()) }()
		if serving.State != Ready {
			t.Fatalf("State = %q, want ready after owners reconciled", serving.State)
		}
		// The real jobs owner recovered the earlier boot's accepted work
		// before Start returned, and the known inventory stays readable.
		row, err := serving.Effects.DB.ReadJob(ctx, claimed.ID)
		if err != nil {
			t.Fatal(err)
		}
		if row.LeaseOwner == "earlier-boot" || row.Revision <= claimed.Revision {
			t.Fatalf("job after restart = %+v, want recovered by the real owner", row)
		}
		var names int
		if err := serving.Effects.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT count(*) FROM title WHERE id = 1`).Scan(&names)
		}); err != nil {
			t.Fatal(err)
		}
		if names != 1 {
			t.Fatalf("known inventory titles = %d, want 1 readable after restart", names)
		}
	})
}
