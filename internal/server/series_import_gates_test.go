// SPDX-License-Identifier: GPL-3.0

package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// seriesGatesCounts snapshots the durable effect rows a restart, poll or
// replay must never duplicate.
func seriesGatesCounts(t *testing.T, db *store.DB) map[string]int64 {
	t.Helper()
	ctx := t.Context()
	queries := map[string]string{
		"operations":   `SELECT COUNT(*) FROM fileplace_file_operation`,
		"receipts":     `SELECT COUNT(*) FROM fileplace_publication_receipt`,
		"carry":        `SELECT COUNT(*) FROM series_selection_carry`,
		"attestations": `SELECT COUNT(*) FROM series_member_outcome_attestation`,
		"removals":     `SELECT COUNT(*) FROM download_removal`,
		"cleanupJobs":  `SELECT COUNT(*) FROM job WHERE kind = 'client.cleanup'`,
		"grabs":        `SELECT COUNT(*) FROM grab_intent`,
	}
	out := make(map[string]int64, len(queries))
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for name, q := range queries {
			var n int64
			if err := tx.QueryRowContext(ctx, q).Scan(&n); err != nil {
				return err
			}
			out[name] = n
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func seriesGatesAssertCounts(t *testing.T, db *store.DB, want map[string]int64) {
	t.Helper()
	got := seriesGatesCounts(t, db)
	for name, wantN := range want {
		if got[name] != wantN {
			t.Fatalf("effect count %s = %d, want %d (all: %v)", name, got[name], wantN, got)
		}
	}
}

// seriesGatesWorld builds seedSeriesSelection's work 1 (slot 11 imported and
// attested, slot 12 skipped through the real route) plus work 2, a changed
// selection over slots 11, 12 and the genuinely new slot 13, and converges
// it under the exact attestation evidence. It returns the convergence.
func seriesGatesWorld(t *testing.T, in *installation, cookie *http.Cookie, removedHeld bool) queue.SeriesConvergence {
	t.Helper()
	ctx := t.Context()
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	skipBody := fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, strings.Repeat("b", 64))
	if w := request(in.h, "POST", "/api/v1/series/1/selections/1/members/12/skip", skipBody, "Cookie", header, "Content-Type", "application/json"); w.Code != 200 {
		t.Fatalf("skip slot 12 = %d (%s)", w.Code, w.Body.String())
	}
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		var installationID string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installationID); err != nil {
			return err
		}
		stmts := []string{
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (109, 1, 9, 1, 9, NULL, 'unknown')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (13, 1, 'new-13', 'Show new', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (13, 109, 1, 9, 1, 'missing', 0, NULL)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (2, 1, 1, 1, 'rel-2', 1, 'torrent', 'Show pack 2', 1, '{}', 1)`,
			fmt.Sprintf(`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (2, 'cinema', 2, 1, '%s', 'user', '%s', 'torrent', 'rel-2', 'submitted', 1, 1, 1)`, installationID, strings.Repeat("a", 64)),
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 11, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 12, 2, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 13, 3, 'admitted')`,
		}
		if removedHeld {
			stmts = append(stmts,
				`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (110, 1, 10, 1, 10, NULL, 'unknown')`,
				`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
				 VALUES (14, 1, 'held-14', 'Show held', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
				`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (14, 110, 1, 10, 1, 'missing', 0, NULL)`,
				`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 14, 3, 'admitted')`,
				`INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
				 VALUES (1, 14, 1, 3, 'pending', '', 1, 1300, 1300)`,
			)
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		_, err := queue.AcceptSeriesSelection(ctx, tx, 2, 1, 1302)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var conv queue.SeriesConvergence
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		conv, err = queue.ConvergeSeriesSelection(ctx, tx, 1, 2, strings.Repeat("c", 64), 1400)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return conv
}

func seriesGatesReopen(t *testing.T, in *installation) *store.DB {
	t.Helper()
	if err := in.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(t.Context(), in.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	backend := *in.s.backend.Load()
	backend.DB = reopened
	backend.Library = library.New(reopened)
	in.s.Attach(backend)
	in.db = reopened
	return reopened
}

// TestSeriesImportRestartCompletedSelection proves a completed selection
// cannot be reopened by poll, restart, empty/root-lost moved-source,
// seeding or subtitle observations, or a lost-ack completion replay: every
// such path leaves the durable outcomes and effect counts untouched.
func TestSeriesImportRestartCompletedSelection(t *testing.T) {
	in, cookie := signedIn(t, "")
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()
	conv := seriesGatesWorld(t, in, cookie, false)
	if len(conv.Carried) != 2 || len(conv.Added) != 1 || conv.Added[0] != 13 || len(conv.RemovedHeld) != 0 {
		t.Fatalf("convergence = %+v, want carried[11 12] added[13]", conv)
	}

	// Terminal completion of the source selection through the real route.
	w := request(in.h, "POST", "/api/v1/series/1/selections/1/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"completed":true`) {
		t.Fatalf("complete = %d (%s)", w.Code, w.Body.String())
	}
	before := seriesGatesCounts(t, in.db)

	// Poll: repeated status reads keep the terminal accounting.
	for i := range 3 {
		w = request(in.h, "GET", "/api/v1/series/1/selections/1", "", "Cookie", header)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"remainingWanted":8`) {
			t.Fatalf("poll %d = %d (%s), want completed status with 8 wanted", i, w.Code, w.Body.String())
		}
	}
	// Lost acknowledgment: replaying the completion returns the retained
	// result and writes nothing second.
	replay := request(in.h, "POST", "/api/v1/series/1/selections/1/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json")
	if replay.Code != 200 || !strings.Contains(replay.Body.String(), `"alreadyComplete":true`) ||
		!strings.Contains(replay.Body.String(), `"importedMembers":1`) || !strings.Contains(replay.Body.String(), `"skippedMembers":1`) {
		t.Fatalf("completion replay = %d (%s), want retained already-complete accounting", replay.Code, replay.Body.String())
	}
	// Empty moved source, lost root and a subtitle-only (nonmedia)
	// observation naming a resolved member refuse the recovery report and
	// fabricate no failed-import reopening.
	for _, obs := range []queue.SeriesBlockerObservation{
		{SlotID: 11, Kind: queue.SeriesBlockerZero, EvidenceRevision: 1, EnvironmentRevision: 1},
		{SlotID: 11, Kind: queue.SeriesBlockerRootLost, EvidenceRevision: 1, EnvironmentRevision: 1},
		{SlotID: 12, Kind: queue.SeriesBlockerNonMedia, EvidenceRevision: 1, EnvironmentRevision: 1},
	} {
		err := in.db.Read(ctx, func(tx *sql.Tx) error {
			_, err := queue.GetSeriesRecoveryReport(ctx, tx, 1, []queue.SeriesBlockerObservation{obs})
			return err
		})
		if !errors.Is(err, queue.ErrSeriesRecoveryInvalid) {
			t.Fatalf("observation %+v on completed work = %v, want recovery-invalid refusal", obs, err)
		}
	}
	// Seeding/custody: the completed work holds nothing and sends nothing.
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		rep, err := queue.GetSeriesCustody(ctx, tx, 1, nil)
		if err != nil {
			return err
		}
		if rep.Held || rep.WorkState != "completed" || len(rep.Unresolved) != 0 {
			t.Fatalf("custody after completion = %+v, want clear and completed", rep)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	seriesGatesAssertCounts(t, in.db, before)

	// Restart: close and reopen the real store. The same convergence and
	// completion replay return without a second carry, attestation, grab,
	// probe, publication, seeding removal or cleanup job.
	db := seriesGatesReopen(t, in)
	var conv2 queue.SeriesConvergence
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		conv2, err = queue.ConvergeSeriesSelection(ctx, tx, 1, 2, strings.Repeat("c", 64), 1500)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(conv2.Carried) != fmt.Sprint(conv.Carried) || fmt.Sprint(conv2.Added) != fmt.Sprint(conv.Added) {
		t.Fatalf("convergence after restart = %+v, want %+v", conv2, conv)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		st, err := queue.GetSeriesSelectionStatus(ctx, tx, 1)
		if err != nil {
			return err
		}
		if st.WorkState != "completed" || len(st.Members) != 2 ||
			st.Members[0].OutcomeState != queue.OutcomeImported || st.Members[1].OutcomeState != queue.OutcomeIgnored {
			t.Fatalf("status after restart = %+v, want completed with durable outcomes intact", st)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	seriesGatesAssertCounts(t, db, before)
}

// TestSeriesSelectionRestartChangedSelection proves a changed selection
// carries only the proven final intersection, adds only the genuinely new
// obligation, and holds removed members in the source; wrong evidence
// refuses the whole convergence leaving no carry row.
func TestSeriesSelectionRestartChangedSelection(t *testing.T) {
	in, cookie := signedIn(t, "")
	header := cookie.Name + "=" + cookie.Value
	seedSeriesSelection(t, in)
	skipBody := fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, strings.Repeat("b", 64))
	if w := request(in.h, "POST", "/api/v1/series/1/selections/1/members/12/skip", skipBody, "Cookie", header, "Content-Type", "application/json"); w.Code != 200 {
		t.Fatalf("skip slot 12 = %d (%s)", w.Code, w.Body.String())
	}

	// Build work 2 by hand here so wrong-evidence refusal precedes carry.
	ctx := t.Context()
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		var installationID string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installationID); err != nil {
			return err
		}
		stmts := []string{
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (109, 1, 9, 1, 9, NULL, 'unknown')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (13, 1, 'new-13', 'Show new', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (13, 109, 1, 9, 1, 'missing', 0, NULL)`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (110, 1, 10, 1, 10, NULL, 'unknown')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (14, 1, 'held-14', 'Show held', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (14, 110, 1, 10, 1, 'missing', 0, NULL)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 14, 3, 'admitted')`,
			`INSERT INTO series_import_member (selected_work_id, slot_id, title_id, ordinal, state, reason, revision, created_at, updated_at)
			 VALUES (1, 14, 1, 3, 'pending', '', 1, 1300, 1300)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (2, 1, 1, 1, 'rel-2', 1, 'torrent', 'Show pack 2', 1, '{}', 1)`,
			fmt.Sprintf(`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (2, 'cinema', 2, 1, '%s', 'user', '%s', 'torrent', 'rel-2', 'submitted', 1, 1, 1)`, installationID, strings.Repeat("a", 64)),
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 11, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 12, 2, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (2, 13, 3, 'admitted')`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		_, err := queue.AcceptSeriesSelection(ctx, tx, 2, 1, 1302)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	physical := seriesGatesCounts(t, in.db)

	err := in.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := queue.ConvergeSeriesSelection(ctx, tx, 1, 2, strings.Repeat("d", 64), 1400)
		return err
	})
	if !errors.Is(err, queue.ErrCompletionConflict) {
		t.Fatalf("wrong-evidence convergence = %v, want completion conflict", err)
	}
	var carries int64
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_selection_carry WHERE to_work_id = 2`).Scan(&carries)
	}); err != nil {
		t.Fatal(err)
	}
	if carries != 0 {
		t.Fatalf("wrong-evidence convergence left %d carry rows, want 0", carries)
	}

	var conv queue.SeriesConvergence
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		conv, err = queue.ConvergeSeriesSelection(ctx, tx, 1, 2, strings.Repeat("c", 64), 1401)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(conv.Carried) != "[11 12]" || fmt.Sprint(conv.Added) != "[13]" || fmt.Sprint(conv.RemovedHeld) != "[14]" || len(conv.Unresolved) != 0 {
		t.Fatalf("convergence = %+v, want carried[11 12] added[13] removedHeld[14]", conv)
	}
	// The added member is the only new obligation in work 2, and the
	// removed-held member stays pending only in the source.
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		st2, err := queue.GetSeriesSelectionStatus(ctx, tx, 2)
		if err != nil {
			return err
		}
		if len(st2.Members) != 3 || st2.Members[2].SlotID != 13 || st2.Members[2].OutcomeState != queue.OutcomePending || st2.Members[2].Attested != 0 {
			t.Fatalf("dest status = %+v, want only slot 13 as new pending work", st2)
		}
		st1, err := queue.GetSeriesSelectionStatus(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(st1.Members) != 3 || st1.Members[2].SlotID != 14 || st1.Members[2].OutcomeState != queue.OutcomePending {
			t.Fatalf("source status = %+v, want removed-held slot 14 retained pending", st1)
		}
		var inDest int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_import_member WHERE selected_work_id = 2 AND slot_id = 14`).Scan(&inDest); err != nil {
			return err
		}
		if inDest != 0 {
			t.Fatal("removed-held slot materialized in dest work")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Convergence itself created no physical, probe, grab or cleanup effect.
	for _, name := range []string{"operations", "receipts", "grabs", "removals", "cleanupJobs"} {
		if physical[name] != seriesGatesCounts(t, in.db)[name] {
			t.Fatalf("effect count %s changed by convergence: before=%v after=%v", name, physical, seriesGatesCounts(t, in.db))
		}
	}

	// Resolving only the added obligation lets work 2 complete with the
	// carried accounting; old operation/receipt counts stay untouched.
	skip13 := fmt.Sprintf(`{"reason":"not_wanted","evidenceSha256":%q}`, strings.Repeat("e", 64))
	if w := request(in.h, "POST", "/api/v1/series/1/selections/2/members/13/skip", skip13, "Cookie", header, "Content-Type", "application/json"); w.Code != 200 {
		t.Fatalf("skip added slot 13 = %d (%s)", w.Code, w.Body.String())
	}
	w := request(in.h, "POST", "/api/v1/series/1/selections/2/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"importedMembers":1`) || !strings.Contains(w.Body.String(), `"skippedMembers":2`) {
		t.Fatalf("dest completion = %d (%s), want 1 carried import + 2 skips", w.Code, w.Body.String())
	}
	after := seriesGatesCounts(t, in.db)
	for _, name := range []string{"operations", "receipts", "grabs", "removals", "cleanupJobs"} {
		if after[name] != physical[name] {
			t.Fatalf("effect count %s = %d after changed-selection completion, want %d", name, after[name], physical[name])
		}
	}
}

// TestSeriesImportRightsCurrentnessWantedDenied proves expired and
// terminated source rights withhold provider-derived Wanted content before
// any read, conditional (304/cache) reuse or restart reread, while the
// independently owned canonical title, monitoring, committed file and
// coverage stay intact.
func TestSeriesImportRightsCurrentnessWantedDenied(t *testing.T) {
	in, cookie, _ := seriesSearchFixture(t)
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()
	const sentinelDate = "1999-12-31"
	const futureExpiry = int64(4102444800) // 2100-01-01

	seedRights := func(eligibility string) {
		t.Helper()
		if err := in.db.Write(ctx, func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(ctx,
				`UPDATE episode SET air_precision = 'date', air_source_date = '2026-01-01' WHERE id = 101`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM series_provider_link WHERE title_id = 1`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO series_provider_link
					(revision, title_id, provider, provider_id, verified_at, payload, origin,
					 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision, expires_at)
				VALUES (1, 1, 'tmdb', '77', 1700000000, '{}', 'source', 'fixture', 1, 1, ?, 1, ?)`, eligibility, futureExpiry); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM episode_metadata_active WHERE title_id = 1`); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM episode_metadata_observation WHERE title_id = 1`); err != nil {
				return err
			}
			res, err := tx.ExecContext(ctx, `
				INSERT INTO episode_metadata_observation
					(revision, title_id, episode_id, provider, provider_id, air_precision, air_source_date, air_utc_seconds, air_source_zone,
					 payload, origin, admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision, acquired_at, expires_at)
				VALUES (1, 1, 101, 'tmdb', '101', 'date', ?, NULL, 'UTC',
					 ?, 'source', 'fixture', 1, 1, ?, 1, 1700000000, ?)`,
				sentinelDate, `{"sentinel":"`+sentinelDate+`"}`, eligibility, futureExpiry)
			if err != nil {
				return err
			}
			obsID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO episode_metadata_active (episode_id, title_id, observation_id, observation_revision) VALUES (101, 1, ?, 1)`, obsID); err != nil {
				return err
			}
			return library.SyncSeriesWantedProjection(ctx, tx, 1, 9, 1000, "UTC")
		}); err != nil {
			t.Fatal(err)
		}
	}
	wantedPath := "/api/v1/series/1/wanted?slotId=9&limit=50"

	// Valid-rights control: the same rows serve undenied.
	seedRights("current")
	w := request(in.h, "GET", wantedPath, "", "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("valid-rights wanted = %d (%s)", w.Code, w.Body.String())
	}
	var validPage apiSeriesWantedPage
	if err := json.Unmarshal(w.Body.Bytes(), &validPage); err != nil {
		t.Fatal(err)
	}
	for _, row := range validPage.Items {
		if row.HeaderDenied {
			t.Fatalf("valid-rights row denied = %+v, want served", row)
		}
	}

	// Expired, then terminated: provider-derived content is withheld on
	// the plain read and on a conditional reuse of the earlier ETag.
	for _, eligibility := range []string{"expired", "terminated"} {
		seedRights(eligibility)
		denied := request(in.h, "GET", wantedPath, "", "Cookie", header)
		if denied.Code != 200 {
			t.Fatalf("%s-rights wanted = %d (%s)", eligibility, denied.Code, denied.Body.String())
		}
		if strings.Contains(denied.Body.String(), sentinelDate) {
			t.Fatalf("%s-rights wanted leaked withheld content: %s", eligibility, denied.Body.String())
		}
		var page apiSeriesWantedPage
		if err := json.Unmarshal(denied.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Items) == 0 {
			t.Fatalf("%s-rights wanted items empty, want withheld rows retained", eligibility)
		}
		for _, row := range page.Items {
			if !row.HeaderDenied || row.Reason != "header_denied" || row.Air.Precision != "unknown" || row.Air.SourceDate != "" {
				t.Fatalf("%s-rights row = %+v, want header-denied with air withheld", eligibility, row)
			}
		}
		etag := denied.Header().Get("ETag")
		if etag != "" {
			cond := request(in.h, "GET", wantedPath, "", "Cookie", header, "If-None-Match", etag)
			if cond.Code != 200 && cond.Code != http.StatusNotModified {
				t.Fatalf("%s-rights conditional = %d (%s)", eligibility, cond.Code, cond.Body.String())
			}
			if strings.Contains(cond.Body.String(), sentinelDate) {
				t.Fatalf("%s-rights conditional leaked withheld content: %s", eligibility, cond.Body.String())
			}
			if cond.Code == 200 {
				var again apiSeriesWantedPage
				if err := json.Unmarshal(cond.Body.Bytes(), &again); err != nil {
					t.Fatal(err)
				}
				for _, row := range again.Items {
					if !row.HeaderDenied {
						t.Fatalf("%s-rights conditional row resurrected = %+v", eligibility, row)
					}
				}
			}
		}

		// Independently owned canonical identity, monitoring, media and
		// coverage survive untouched and stay readable.
		if err := in.db.Read(ctx, func(tx *sql.Tx) error {
			var name, kind, metadataID string
			if err := tx.QueryRowContext(ctx, `SELECT name, kind, metadata_id FROM title WHERE id = 1`).Scan(&name, &kind, &metadataID); err != nil {
				return err
			}
			if name != "Night Court" || kind != "series" || metadataID != "tmdb:77" {
				t.Fatalf("canonical title = %q/%q/%q, want intact", name, kind, metadataID)
			}
			var mon int64
			var state string
			if err := tx.QueryRowContext(ctx, `SELECT monitored, state FROM slot_episode WHERE slot_id = 9 AND episode_id = 102`).Scan(&mon, &state); err != nil {
				return err
			}
			if mon != 1 || state != "missing" {
				t.Fatalf("monitoring = %d/%q, want intact", mon, state)
			}
			var files, parts int64
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM file WHERE id = 701`).Scan(&files); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM episode_file_part WHERE episode_id = 102`).Scan(&parts); err != nil {
				return err
			}
			if files != 1 || parts != 1 {
				t.Fatalf("committed media files=%d parts=%d, want intact", files, parts)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		ful := request(in.h, "GET", "/api/v1/series/1/episodes/102/fulfillment?slotId=9", "", "Cookie", header)
		if ful.Code != 200 || !strings.Contains(ful.Body.String(), `"sizeBytes":"0"`) {
			t.Fatalf("fulfillment under %s rights = %d (%s), want committed media readable", eligibility, ful.Code, ful.Body.String())
		}
	}

	// Restart: the reopened store still withholds the same content.
	db := seriesGatesReopen(t, in)
	page, err := library.New(db).Wanted(ctx, library.WantedQuery{
		TitleID: 1, SlotID: 9, Limit: 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) == 0 {
		t.Fatal("wanted after restart empty, want withheld rows retained")
	}
	for _, row := range page.Items {
		if !row.HeaderDenied || row.Air.SourceDate != "" {
			t.Fatalf("row after restart resurrected content = %+v", row)
		}
	}
}

// TestSeriesImportCorrectionResumesUnresolved proves current correction
// (the recovery reserve) resumes only the unresolved member behind the
// authorized status read: the imported sibling is never charged, an
// unchanged observation dedupes, a repaired environment earns one fresh
// charge, and observations for the resolved member, an unretained member
// or a zero revision refuse whole without fabricating skip/completion.
func TestSeriesImportCorrectionResumesUnresolved(t *testing.T) {
	in, cookie := signedIn(t, "")
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()

	if w := request(in.h, "GET", "/api/v1/series/1/selections/1", ""); w.Code != 401 {
		t.Fatalf("anonymous status = %d, want 401", w.Code)
	}
	if w := request(in.h, "GET", "/api/v1/series/1/selections/1", "", "Cookie", header); w.Code != 200 ||
		!strings.Contains(w.Body.String(), `"outcomeState":"imported"`) {
		t.Fatalf("authorized status = %d (%s), want imported sibling visible", w.Code, w.Body.String())
	}

	reserve := func(obs []queue.SeriesBlockerObservation, now int64) (queue.SeriesRecoveryReport, error) {
		t.Helper()
		var rep queue.SeriesRecoveryReport
		err := in.db.Write(ctx, func(tx *sql.Tx) error {
			var rerr error
			rep, rerr = queue.ReserveSeriesRecovery(ctx, tx, 1, obs, now)
			return rerr
		})
		return rep, err
	}
	attempts := func() int64 {
		t.Helper()
		var n int64
		if err := in.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM client_recovery_attempt`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	rootLost := queue.SeriesBlockerObservation{
		SlotID: 12, Kind: queue.SeriesBlockerRootLost, Reason: "media root missing",
		EvidenceRevision: 5, EnvironmentRevision: 7,
	}
	rep, err := reserve([]queue.SeriesBlockerObservation{rootLost}, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Complete || fmt.Sprint(rep.Resolved) != "[11]" || len(rep.Unresolved) != 1 ||
		rep.Unresolved[0].SlotID != 12 || !rep.Unresolved[0].Charged ||
		rep.Unresolved[0].Attempt == nil || rep.Unresolved[0].Attempt.Ordinal != 1 {
		t.Fatalf("correction report = %+v, want only unresolved 12 charged once, 11 resolved", rep)
	}
	if attempts() != 1 {
		t.Fatalf("attempts = %d, want exactly the one unresolved member charged", attempts())
	}
	rep, err = reserve([]queue.SeriesBlockerObservation{rootLost}, 2100)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Unresolved[0].Charged || attempts() != 1 {
		t.Fatalf("unchanged observation = %+v attempts=%d, want deduped payload replay", rep.Unresolved[0], attempts())
	}
	repaired := rootLost
	repaired.EnvironmentRevision = 8
	rep, err = reserve([]queue.SeriesBlockerObservation{repaired}, 2200)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Unresolved[0].Charged || rep.Unresolved[0].Attempt == nil || attempts() != 2 {
		t.Fatalf("repaired-environment correction = %+v attempts=%d, want one fresh charge", rep.Unresolved[0], attempts())
	}

	for name, obs := range map[string][]queue.SeriesBlockerObservation{
		"resolved member":   {{SlotID: 11, Kind: queue.SeriesBlockerRootLost, EvidenceRevision: 5, EnvironmentRevision: 8}},
		"unretained member": {{SlotID: 99, Kind: queue.SeriesBlockerRootLost, EvidenceRevision: 5, EnvironmentRevision: 8}},
		"stale revision":    {{SlotID: 12, Kind: queue.SeriesBlockerRootLost, EvidenceRevision: 0, EnvironmentRevision: 8}},
	} {
		if _, err := reserve(obs, 2300); !errors.Is(err, queue.ErrSeriesRecoveryInvalid) {
			t.Fatalf("%s correction = %v, want recovery-invalid refusal", name, err)
		}
	}
	if attempts() != 2 {
		t.Fatalf("attempts after refusals = %d, want 2 (refusals charge nothing)", attempts())
	}
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		var skips, attestations int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_skip_member`).Scan(&skips); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_outcome_attestation WHERE slot_id = 12`).Scan(&attestations); err != nil {
			return err
		}
		var workState, outcome12 string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT state FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 12`).Scan(&outcome12); err != nil {
			return err
		}
		if skips != 0 || attestations != 0 || workState == "completed" || outcome12 != queue.OutcomePending {
			t.Fatalf("correction fabricated resolution: skips=%d attestations12=%d work=%q outcome12=%q", skips, attestations, workState, outcome12)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// apiSeriesWantedPage mirrors the wire page the rights test consumes.
type apiSeriesWantedPage struct {
	Items []struct {
		EpisodeID    int64  `json:"episodeId"`
		HeaderDenied bool   `json:"headerDenied"`
		Reason       string `json:"reason"`
		Air          struct {
			Precision  string `json:"precision"`
			SourceDate string `json:"sourceDate"`
		} `json:"air"`
	} `json:"items"`
}
