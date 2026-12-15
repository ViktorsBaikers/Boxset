package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestOpsPreservation proves scoped recovery checks every affected
// known job/attempt path in bounded pages: a review or unknown-kind
// job beyond the first page still blocks overall readiness (no
// truncation false-clean), the pending denominator keeps the full
// count while the emitted page stays capped, and custody state
// (retired policy, needs) is preserved byte-for-byte by recovery
// reads — a retirement echo never reacquires an active need.
func TestOpsPreservation(t *testing.T) {
	type jobSpec struct {
		ID          int64  `json:"id"`
		Kind        string `json:"kind"`
		State       string `json:"state"`
		Attempts    int64  `json:"attempts"`
		MaxAttempts int64  `json:"maxAttempts"`
		Revision    int64  `json:"revision"`
	}
	type attemptSpec struct {
		ID        int64  `json:"id"`
		Namespace string `json:"namespace"`
		Blocker   string `json:"blocker"`
		State     string `json:"state"`
		Ordinal   int64  `json:"ordinal"`
	}
	type custodySpec struct {
		TitleID            int64 `json:"titleID"`
		RetiredSlotID      int64 `json:"retiredSlotID"`
		LiveSlotID         int64 `json:"liveSlotID"`
		RetirementRevision int64 `json:"retirementRevision"`
		NeedsRevision      int64 `json:"needsRevision"`
		KeepsRevision      int64 `json:"keepsRevision"`
		CoverageRevision   int64 `json:"coverageRevision"`
		RetiredNeedID      int64 `json:"retiredNeedID"`
		LiveNeedID         int64 `json:"liveNeedID"`
	}
	var fixture struct {
		FillerJobs    int64         `json:"fillerJobs"`
		FillerFirstID int64         `json:"fillerFirstID"`
		ReviewJob     jobSpec       `json:"reviewJob"`
		UnknownJob    jobSpec       `json:"unknownJob"`
		BudgetFillers int64         `json:"budgetFillers"`
		BudgetFirstID int64         `json:"budgetFirstID"`
		Attempts      []attemptSpec `json:"attempts"`
		Custody       custodySpec   `json:"custody"`
	}
	raw, err := os.ReadFile("testdata/ops-preservation.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.FillerJobs <= 500 || fixture.ReviewJob.ID <= fixture.FillerFirstID+fixture.FillerJobs {
		t.Fatalf("fixture must place the review job beyond the first page: %+v", fixture)
	}

	seedJob := func(tx *sql.Tx, j jobSpec) error {
		lease := sql.NullString{}
		if j.State == "review" {
			lease = sql.NullString{String: "earlier-boot", Valid: true}
		}
		key := fmt.Sprintf("preservation-%d", j.ID)
		_, err := tx.ExecContext(t.Context(), `INSERT INTO job
			(id, kind, class, lane, dedupe_key, concurrency_key, params, state, reason_code,
			 attempts, max_attempts, due_at, lease_owner, created_at, updated_at, revision)
			VALUES (?, ?, 'required', 'background', ?, ?, '{}', ?, NULL, ?, ?, 4102444800, ?, 900, 950, ?)`,
			j.ID, j.Kind, key, key, j.State, j.Attempts, j.MaxAttempts, lease, j.Revision)
		return err
	}
	seedFillers := func(t *testing.T, db *store.DB, firstID, count int64) {
		t.Helper()
		err := db.Write(t.Context(), func(tx *sql.Tx) error {
			for n := int64(0); n < count; n++ {
				if err := seedJob(tx, jobSpec{ID: firstID + n, Kind: "backup.create", State: "queued", MaxAttempts: 3, Revision: 1}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	seedOneJob := func(t *testing.T, db *store.DB, j jobSpec) {
		t.Helper()
		if err := db.Write(t.Context(), func(tx *sql.Tx) error { return seedJob(tx, j) }); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("multi_page_review_job_beyond_first_page_blocks_overall_ready", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		seedFillers(t, in.db, fixture.FillerFirstID, fixture.FillerJobs)
		seedOneJob(t, in.db, fixture.ReviewJob)
		got, code, body := recoveryGET(t, in, cookie.Name+"="+cookie.Value)
		if code != http.StatusOK {
			t.Fatalf("GET = %d body=%s", code, body)
		}
		if got.OverallReady || !got.ReviewRequired {
			t.Fatalf("recovery = %+v, want not overall-ready: review job beyond page 1 must be seen", got)
		}
		wantTotal := fixture.FillerJobs + 1
		if got.PendingTotal != wantTotal {
			t.Fatalf("pending total = %d, want full denominator %d", got.PendingTotal, wantTotal)
		}
		if len(got.Pending) > 500 {
			t.Fatalf("pending page = %d items, want capped at 500", len(got.Pending))
		}
	})

	t.Run("multi_page_unknown_kind_job_beyond_first_page_blocks_overall_ready", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		seedFillers(t, in.db, fixture.FillerFirstID, fixture.FillerJobs)
		seedOneJob(t, in.db, fixture.UnknownJob)
		got, code, body := recoveryGET(t, in, cookie.Name+"="+cookie.Value)
		if code != http.StatusOK {
			t.Fatalf("GET = %d body=%s", code, body)
		}
		if got.OverallReady || !got.ReviewRequired {
			t.Fatalf("recovery = %+v, want not overall-ready: unknown-kind job beyond page 1 must be seen", got)
		}
		if got.PendingTotal != fixture.FillerJobs+1 {
			t.Fatalf("pending total = %d, want %d", got.PendingTotal, fixture.FillerJobs+1)
		}
	})

	t.Run("total_work_budget_exhaustion_fails_closed_not_false_clean", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		seedFillers(t, in.db, fixture.BudgetFirstID, fixture.BudgetFillers)
		got, code, body := recoveryGET(t, in, cookie.Name+"="+cookie.Value)
		if code != http.StatusOK {
			t.Fatalf("GET = %d body=%s", code, body)
		}
		if got.OverallReady || !got.ReviewRequired {
			t.Fatalf("recovery = %+v, want fail-closed review when the scan budget runs out", got)
		}
		if got.PendingTotal != fixture.BudgetFillers {
			t.Fatalf("pending total = %d, want %d", got.PendingTotal, fixture.BudgetFillers)
		}
	})

	t.Run("custody_and_retirement_preserved_no_reacquire", func(t *testing.T) {
		in, cookie := signedIn(t, "")
		c := fixture.Custody
		err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
			stmts := []string{
				fmt.Sprintf(`INSERT INTO title (id, metadata_id, kind, name) VALUES (%d, 'tmdb:9001', 'movie', 'Preservation Movie')`, c.TitleID),
				fmt.Sprintf(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
					VALUES (%d, %d, 'primary', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`, c.RetiredSlotID, c.TitleID),
				fmt.Sprintf(`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
					VALUES (%d, %d, 'alternate', 'Alt', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`, c.LiveSlotID, c.TitleID),
				fmt.Sprintf(`INSERT INTO version_policy
					(slot_id, title_id, edition_state, wanted_kind, wanted_existing, wanted_future, upgrades_allowed,
					 cutoff_policy_id, cutoff_revision, finite_state, ownership_revision, restriction_revision,
					 retirement_revision, coverage_revision, needs_revision, keeps_revision, retired)
					VALUES (%d, %d, 'unknown', 'movie', 1, 0, 1, 1, 1, 'none', 1, 1, %d, %d, %d, %d, 1)`,
					c.RetiredSlotID, c.TitleID, c.RetirementRevision, c.CoverageRevision, c.NeedsRevision, c.KeepsRevision),
				fmt.Sprintf(`INSERT INTO version_need
					(id, revision, slot_id, title_id, target_set_id, target_set_revision, state,
					 quality_policy_id, quality_revision, edition_state, source_kind, source_reference, source_revision)
					VALUES (%d, 3, %d, %d, 1, 1, 'retired', 1, 1, 'unknown', 'owner', 'owner-retired', 1)`,
					c.RetiredNeedID, c.RetiredSlotID, c.TitleID),
				fmt.Sprintf(`INSERT INTO version_need
					(id, revision, slot_id, title_id, target_set_id, target_set_revision, state,
					 quality_policy_id, quality_revision, edition_state, source_kind, source_reference, source_revision)
					VALUES (%d, 2, %d, %d, 1, 1, 'active', 1, 1, 'unknown', 'owner', 'owner-live', 1)`,
					c.LiveNeedID, c.LiveSlotID, c.TitleID),
			}
			for _, q := range stmts {
				if _, err := tx.ExecContext(t.Context(), q); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		type custodySnapshot struct {
			retired          int64
			retRev           int64
			needsRev         int64
			keepsRev         int64
			covRev           int64
			retiredNeedState string
			retiredNeedRev   int64
			liveNeedRev      int64
			activeForRetired int64
		}
		snapshot := func() custodySnapshot {
			var snap custodySnapshot
			readErr := in.db.Read(t.Context(), func(tx *sql.Tx) error {
				if err := tx.QueryRowContext(t.Context(), `SELECT retired, retirement_revision, needs_revision, keeps_revision, coverage_revision FROM version_policy WHERE slot_id = ?`, c.RetiredSlotID).
					Scan(&snap.retired, &snap.retRev, &snap.needsRev, &snap.keepsRev, &snap.covRev); err != nil {
					return err
				}
				if err := tx.QueryRowContext(t.Context(), `SELECT state, revision FROM version_need WHERE id = ?`, c.RetiredNeedID).Scan(&snap.retiredNeedState, &snap.retiredNeedRev); err != nil {
					return err
				}
				var liveState string
				if err := tx.QueryRowContext(t.Context(), `SELECT state, revision FROM version_need WHERE id = ?`, c.LiveNeedID).Scan(&liveState, &snap.liveNeedRev); err != nil {
					return err
				}
				if liveState != "active" {
					return fmt.Errorf("live need state = %q, want active", liveState)
				}
				return tx.QueryRowContext(t.Context(), `SELECT count(*) FROM version_need WHERE slot_id = ? AND state = 'active'`, c.RetiredSlotID).Scan(&snap.activeForRetired)
			})
			if readErr != nil {
				t.Fatal(readErr)
			}
			return snap
		}
		seedRecoveryRow(t, in.db, "fileplace.file_operation", 4242, queue.RecoveryRoot, queue.RecoveryUnknown, 1)
		before := snapshot()
		for range 2 {
			got, code, body := recoveryGET(t, in, cookie.Name+"="+cookie.Value)
			if code != http.StatusOK {
				t.Fatalf("GET = %d body=%s", code, body)
			}
			if got.OverallReady {
				t.Fatalf("recovery = %+v, want fenced by the unresolved attempt", got)
			}
		}
		after := snapshot()
		if after != before {
			t.Fatalf("custody changed across recovery reads: before %+v after %+v", before, after)
		}
		if before.retired != 1 || before.retRev != c.RetirementRevision || before.needsRev != c.NeedsRevision ||
			before.keepsRev != c.KeepsRevision || before.covRev != c.CoverageRevision {
			t.Fatalf("policy snapshot = %+v, want retired with seeded revisions", before)
		}
		if before.retiredNeedState != "retired" || before.activeForRetired != 0 {
			t.Fatalf("retired slot needs = state %q active %d, want retired with no active need (no reacquire)", before.retiredNeedState, before.activeForRetired)
		}
	})
}
