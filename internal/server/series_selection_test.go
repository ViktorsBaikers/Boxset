// SPDX-License-Identifier: GPL-3.0

package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// seedSeriesSelection seeds one series selected work (slots 11/12) with
// accepted membership, assigned targets, one imported+attested member and
// eight monitored missing episodes on slot 11 (101 linked) plus 102 on
// slot 12, so 8 episodes remain Wanted throughout.
func seedSeriesSelection(t *testing.T, in *installation) {
	t.Helper()
	ctx := t.Context()
	var installationID string
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installationID)
	}); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("c", 64)
	if err := in.db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (1, 1, 'movie', 'Neutral Show', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 1, 1, 'rel-1', 1, 'torrent', 'Neutral Show pack', 1, '{"title":"Neutral Show pack"}', 1)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installationID + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (11, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (12, 1, 'alt-4k', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installationID + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 11, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 12, 2, 'admitted')`,
			`INSERT INTO fileplace_file_operation
				(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			 VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/ep.mkv', 'media', 'Show/ep101.mkv', 1, 1)`,
			fmt.Sprintf(`INSERT INTO fileplace_publication_receipt
				(id, operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode, bytes_read, bytes_written, source_sha256, destination_sha256, sha256, state, verified_at, committed_at)
			 VALUES (1, 1, 'import', NULL, 'media', 'in/ep.mkv', 'media', 'Show/ep101.mkv', 'copy', 10, 10, '%[1]s', '%[1]s', '%[1]s', 'verified', 1, 1)`, sha),
		}
		for ep := int64(101); ep <= 108; ep++ {
			stmts = append(stmts,
				fmt.Sprintf(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (%d, 1, %d, 1, %d, NULL, 'unknown')`, ep, ep-100, ep-100),
				fmt.Sprintf(`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (%d, 1, %d, 1, 'main', '{}')`, ep*10+1, ep),
				fmt.Sprintf(`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (11, %d, 1, %d, 1, 'missing', 0, NULL)`, ep, ep-100),
			)
		}
		stmts = append(stmts,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (12, 102, 1, 2, 1, 'missing', 0, NULL)`,
		)
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		if _, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000); err != nil {
			return err
		}
		for _, s := range []string{
			fmt.Sprintf(`INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
			 VALUES (1, 11, 1, 101, 1011, 1, 1, 1, 1, '%s', 1001)`, sha),
			fmt.Sprintf(`INSERT INTO series_member_target (selected_work_id, slot_id, title_id, episode_id, required_part_id, season, number, mapping_revision, authority_revision, evidence_sha256, assigned_at)
			 VALUES (1, 12, 1, 102, 1021, 1, 2, 1, 1, '%s', 1001)`, sha),
		} {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		var fileID int64
		if err := tx.QueryRowContext(ctx,
			`INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (11, 'media', 'Show/ep101.mkv', 10) RETURNING id`).Scan(&fileID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
			VALUES (101, 1, 1011, 11, ?, '1', '1:1', 1, 1)`, fileID); err != nil {
			return err
		}
		op, receipt := int64(1), int64(1)
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 11, queue.OutcomeImporting, "", queue.Placement{}, 1100); err != nil {
			return err
		}
		outcome, err := queue.AdvanceOutcome(ctx, tx, 1, 11, queue.OutcomeImported, "", queue.Placement{
			OperationID: &op, PublicationReceiptID: &receipt, EvidenceSHA256: sha, CheckState: "verified",
		}, 1101)
		if err != nil {
			return err
		}
		return queue.AttestSeriesOutcome(ctx, tx, outcome.ID, 1, 11, 101, 1011, &receipt, sha, 1102)
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportSelectionNative drives the real selected-management routes:
// status shows the retained set with remaining Wanted separate, the skip
// route resolves only the reviewed member, and completion clears the work
// while the skipped episode stays Wanted.
func TestSeriesImportSelectionNative(t *testing.T) {
	in, cookie := signedIn(t, "")
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()

	// Unauthenticated and wrong-title requests are refused/current-checked.
	if w := request(in.h, "GET", "/api/v1/series/1/selections/1", ""); w.Code != 401 {
		t.Fatalf("anonymous status = %d, want 401", w.Code)
	}
	if w := request(in.h, "GET", "/api/v1/series/2/selections/1", "", "Cookie", header); w.Code != 404 {
		t.Fatalf("wrong-title status = %d, want 404 (%s)", w.Code, w.Body.String())
	}

	w := request(in.h, "GET", "/api/v1/series/1/selections/1", "", "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("status = %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"remainingWanted":8`) || !strings.Contains(w.Body.String(), `"outcomeState":"imported"`) {
		t.Fatalf("status body = %s, want imported member and 8 remaining wanted", w.Body.String())
	}

	skipBody := fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, strings.Repeat("b", 64))
	w = request(in.h, "POST", "/api/v1/series/1/selections/1/members/12/skip", skipBody, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 200 {
		t.Fatalf("skip = %d (%s)", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"skipped":true`) {
		t.Fatalf("skip body = %s, want skipped member", w.Body.String())
	}

	w = request(in.h, "POST", "/api/v1/series/1/selections/1/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 200 {
		t.Fatalf("complete = %d (%s)", w.Code, w.Body.String())
	}
	var completed struct {
		Completed       bool   `json:"completed"`
		ImportedMembers int64  `json:"importedMembers"`
		SkippedMembers  int64  `json:"skippedMembers"`
		RemainingWanted int64  `json:"remainingWanted"`
		CleanupVariant  string `json:"cleanupVariant"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &completed); err != nil {
		t.Fatal(err)
	}
	if !completed.Completed || completed.ImportedMembers != 1 || completed.SkippedMembers != 1 ||
		completed.RemainingWanted != 8 || completed.CleanupVariant != queue.CleanupNoClient {
		t.Fatalf("completion = %+v, want 1 imported + 1 skipped, 8 wanted, clientless", completed)
	}
	var workState string
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState)
	}); err != nil {
		t.Fatal(err)
	}
	if workState != "completed" {
		t.Fatalf("work state = %q, want completed (queue cleared)", workState)
	}
}

// TestSeriesImportSkipRoute proves the skip route refuses a member outside
// the retained set and creates no skip receipt for it.
func TestSeriesImportSkipRoute(t *testing.T) {
	in, cookie := signedIn(t, "")
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	body := fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, strings.Repeat("b", 64))
	w := request(in.h, "POST", "/api/v1/series/1/selections/1/members/99/skip", body, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 422 {
		t.Fatalf("skip of unretained member = %d (%s), want 422", w.Code, w.Body.String())
	}
	var skips int64
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM series_skip_member`).Scan(&skips)
	}); err != nil {
		t.Fatal(err)
	}
	if skips != 0 {
		t.Fatalf("skip receipts = %d, want 0", skips)
	}
}

// TestSeriesImportCustody proves the selected-management route's custody
// fence: while member 12 is unresolved the work's payload custody is held
// on exactly that member; after the real skip and complete routes resolve
// it, custody reads clear and the terminal work is never reopened by a
// custody read.
func TestSeriesImportCustody(t *testing.T) {
	in, cookie := signedIn(t, "")
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()
	custody := func() queue.SeriesCustodyReport {
		t.Helper()
		var report queue.SeriesCustodyReport
		if err := in.db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			report, err = queue.GetSeriesCustody(ctx, tx, 1, nil)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return report
	}

	before := custody()
	if !before.Held || len(before.Unresolved) != 1 || before.Unresolved[0] != 12 {
		t.Fatalf("custody before skip = %+v, want held on unresolved member 12", before)
	}

	skipBody := fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, strings.Repeat("b", 64))
	if w := request(in.h, "POST", "/api/v1/series/1/selections/1/members/12/skip", skipBody, "Cookie", header, "Content-Type", "application/json"); w.Code != 200 {
		t.Fatalf("skip = %d (%s)", w.Code, w.Body.String())
	}
	if w := request(in.h, "POST", "/api/v1/series/1/selections/1/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json"); w.Code != 200 {
		t.Fatalf("complete = %d (%s)", w.Code, w.Body.String())
	}

	after := custody()
	if after.Held || len(after.Unresolved) != 0 || after.WorkState != "completed" {
		t.Fatalf("custody after completion = %+v, want clear on the completed work", after)
	}
	again := custody()
	if again.WorkState != "completed" || again.Held {
		t.Fatalf("custody re-read = %+v, want terminal work never reopened", again)
	}
	var removals int64
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_removal`).Scan(&removals)
	}); err != nil {
		t.Fatal(err)
	}
	if removals != 0 {
		t.Fatalf("removals after custody reads = %d, want 0 (custody never sends removal)", removals)
	}
}

// TestSeriesImportAssembly is the assembled closure over the reached
// producers on one real installation: the retained selection reads
// through the generated routes, completion refuses while a member is
// unresolved, recovery and custody name exactly that member without
// fabricating a resolution, and the authored skip plus completion
// clear the work while the unselected episodes stay Wanted.
func TestSeriesImportAssembly(t *testing.T) {
	in, cookie := signedIn(t, "")
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()

	w := request(in.h, "GET", "/api/v1/series/1/selections/1", "", "Cookie", header)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"remainingWanted":8`) {
		t.Fatalf("assembled status = %d %s, want retained set with 8 wanted", w.Code, w.Body.String())
	}
	// Terminal completion cannot close over the pending sibling.
	w = request(in.h, "POST", "/api/v1/series/1/selections/1/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 409 {
		t.Fatalf("complete with unresolved member = %d (%s), want 409", w.Code, w.Body.String())
	}
	var workState string
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState)
	}); err != nil {
		t.Fatal(err)
	}
	if workState == "completed" {
		t.Fatal("work completed with member 12 unresolved")
	}

	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		rep, err := queue.GetSeriesRecoveryReport(ctx, tx, 1, nil)
		if err != nil {
			return err
		}
		if rep.Complete || len(rep.Resolved) != 1 || rep.Resolved[0] != 11 ||
			len(rep.Unresolved) != 1 || rep.Unresolved[0].SlotID != 12 {
			t.Fatalf("recovery = %+v, want only member 12 unresolved", rep)
		}
		custody, err := queue.GetSeriesCustody(ctx, tx, 1, nil)
		if err != nil {
			return err
		}
		if !custody.Held || len(custody.Unresolved) != 1 || custody.Unresolved[0] != 12 {
			t.Fatalf("custody = %+v, want held on member 12 only", custody)
		}
		var skips int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_skip_member`).Scan(&skips); err != nil {
			return err
		}
		if skips != 0 {
			t.Fatalf("recovery/custody fabricated %d skip receipts", skips)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	skipBody := fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, strings.Repeat("b", 64))
	if w := request(in.h, "POST", "/api/v1/series/1/selections/1/members/12/skip", skipBody, "Cookie", header, "Content-Type", "application/json"); w.Code != 200 {
		t.Fatalf("assembled skip = %d (%s)", w.Code, w.Body.String())
	}
	w = request(in.h, "POST", "/api/v1/series/1/selections/1/complete", `{"executionId":1}`, "Cookie", header, "Content-Type", "application/json")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"remainingWanted":8`) {
		t.Fatalf("assembled complete = %d %s, want completed with 8 still wanted", w.Code, w.Body.String())
	}
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState); err != nil {
			return err
		}
		if workState != "completed" {
			t.Fatalf("work state = %q, want completed", workState)
		}
		var removals int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_removal`).Scan(&removals); err != nil {
			return err
		}
		if removals != 0 {
			t.Fatalf("assembled chain sent %d removals, want 0 (completion never removes)", removals)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportFakeIntegrationNegative proves fabricated or
// out-of-set inputs against the real routes create no receipts, no
// coverage and no completion: anonymous and wrong-title reads, a skip
// of the already-imported member, a skip with forged evidence, and a
// skip naming no retained member.
func TestSeriesImportFakeIntegrationNegative(t *testing.T) {
	in, cookie := signedIn(t, "")
	seedSeriesSelection(t, in)
	header := cookie.Name + "=" + cookie.Value
	ctx := t.Context()

	if w := request(in.h, "GET", "/api/v1/series/1/selections/1", ""); w.Code != 401 {
		t.Fatalf("anonymous status = %d, want 401", w.Code)
	}
	if w := request(in.h, "GET", "/api/v1/series/2/selections/1", "", "Cookie", header); w.Code != 404 {
		t.Fatalf("wrong-title status = %d, want 404", w.Code)
	}
	good := strings.Repeat("b", 64)
	cases := []struct {
		name string
		path string
		body string
		want int
	}{
		{"skip already-imported member", "/api/v1/series/1/selections/1/members/11/skip", fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, good), 409},
		{"skip with forged evidence", "/api/v1/series/1/selections/1/members/12/skip", `{"reason":"unreachable_member","evidenceSha256":"not-a-sha"}`, 422},
		{"skip unretained member", "/api/v1/series/1/selections/1/members/99/skip", fmt.Sprintf(`{"reason":"unreachable_member","evidenceSha256":%q}`, good), 422},
	}
	for _, c := range cases {
		w := request(in.h, "POST", c.path, c.body, "Cookie", header, "Content-Type", "application/json")
		if w.Code != c.want {
			t.Fatalf("%s = %d (%s), want %d", c.name, w.Code, w.Body.String(), c.want)
		}
	}
	if err := in.db.Read(ctx, func(tx *sql.Tx) error {
		var skips, attestations12 int64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_skip_member`).Scan(&skips); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_outcome_attestation WHERE slot_id = 12`).Scan(&attestations12); err != nil {
			return err
		}
		if skips != 0 || attestations12 != 0 {
			t.Fatalf("negatives created skips=%d attestations12=%d, want 0/0", skips, attestations12)
		}
		var workState string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState); err != nil {
			return err
		}
		if workState == "completed" {
			t.Fatal("negatives completed the work")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportWanted reads the Wanted projection for the search
// fixture slot through the real route: the desired, remaining
// episodes are named, and an anonymous read is refused.
func TestSeriesImportWanted(t *testing.T) {
	in, cookie, _ := seriesSearchFixture(t)
	header := cookie.Name + "=" + cookie.Value
	// The route reads the synced projection, as the scope-apply path
	// leaves it; sync the fixture slot through the real library seam.
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		return library.SyncSeriesWantedProjection(t.Context(), tx, 1, 9, 1000, "UTC")
	}); err != nil {
		t.Fatal(err)
	}
	w := request(in.h, "GET", "/api/v1/series/1/wanted?slotId=9&limit=50", "", "Cookie", header)
	if w.Code != 200 {
		t.Fatalf("wanted = %d (%s), want 200", w.Code, w.Body.String())
	}
	var page struct {
		Total int `json:"total"`
		Items []struct {
			EpisodeID int64 `json:"episodeId"`
			Remaining bool  `json:"remaining"`
		} `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total == 0 || len(page.Items) == 0 {
		t.Fatalf("wanted page = %+v, want the fixture desired rows", page)
	}
	found101 := false
	for _, item := range page.Items {
		if item.EpisodeID == 101 && item.Remaining {
			found101 = true
		}
	}
	if !found101 {
		t.Fatalf("wanted items = %+v, want remaining episode 101", page.Items)
	}
	if denied := request(in.h, "GET", "/api/v1/series/1/wanted?slotId=9&limit=50", ""); denied.Code != 401 {
		t.Fatalf("anonymous wanted = %d, want 401", denied.Code)
	}
}
