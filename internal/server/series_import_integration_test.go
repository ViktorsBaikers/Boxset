// SPDX-License-Identifier: GPL-3.0

package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/naming"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// TestSeriesImportPackNativeBoundary seeds a real series title with two
// slots and canonical episodes in the production store, reads the accepted
// target set back from that store, and publishes the eligible pack members
// through the native identify/fileplace boundary. Ambiguous and protected
// siblings stay held, and monitoring scope in the store is unchanged.
func TestSeriesImportPackNativeBoundary(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	type ep struct {
		id, season, number int64
	}
	episodes := []ep{{101, 1, 1}, {102, 1, 2}, {201, 2, 1}, {901, 0, 1}}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (11, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (12, 1, 'alt-4k', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
		}
		for i, e := range episodes {
			stmts = append(stmts, fmt.Sprintf(
				`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (%d, 1, %d, %d, %d, NULL, 'unknown')`,
				e.id, i+1, e.season, e.number))
			for _, slot := range []int64{11, 12} {
				stmts = append(stmts, fmt.Sprintf(
					`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (%d, %d, 1, %d, 1, 'missing', 0, NULL)`,
					slot, e.id, e.season*100+e.number))
			}
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Accepted membership read back from the production store, per slot.
	var targets []identify.SeriesPackTarget
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT se.slot_id, e.id, e.season, e.number
			FROM slot_episode se JOIN episode e ON e.id = se.episode_id
			WHERE se.title_id = 1 ORDER BY se.slot_id, e.season, e.number`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var tg identify.SeriesPackTarget
			if err := rows.Scan(&tg.SlotID, &tg.EpisodeID, &tg.Season, &tg.Number); err != nil {
				return err
			}
			targets = append(targets, tg)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(targets) != 8 {
		t.Fatalf("accepted targets from store = %d, want 8 (4 episodes x 2 slots)", len(targets))
	}

	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	writeSrc := func(rel, body string) (string, int64) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(body))
		return hex.EncodeToString(sum[:]), int64(len(body))
	}
	mkMember := func(ord, slot int64, file, body string) identify.SeriesPackMember {
		claims, reason := identify.SeriesClaimsFromFilename(parser, file)
		rel := fmt.Sprintf("incoming/%d/%s", ord, file)
		hash, size := writeSrc(rel, body)
		m := identify.SeriesPackMember{Ordinal: ord, SlotID: slot, Filename: file, RelativePath: rel,
			SizeBytes: size, SourceSHA256: hash, Quality: "1080p", Claims: claims}
		if reason != "" {
			m.AmbiguousReason = reason
		}
		return m
	}
	members := []identify.SeriesPackMember{
		mkMember(1, 11, "Neutral.Show.S01E01.1080p.WEB-DL.x264-GRP.mkv", "s01e01-bytes"),
		mkMember(2, 11, "Neutral.Show.S02E01.1080p.WEB-DL.x264-GRP.mkv", "s02e01-bytes"),
		mkMember(3, 12, "Neutral.Show.S01E01.2160p.WEB-DL.x264-GRP.mkv", "slot2-s01e01-bytes"),
		mkMember(4, 11, "Neutral.Show.S00E01.1080p.WEB-DL.x264-GRP.mkv", "special-bytes"),
		mkMember(5, 11, "Neutral.Show.S01E02.1080p.WEB-DL.x264-GRP.mkv", "ambiguous-bytes"),
	}
	members[4].AmbiguousReason = "two_contexts" // ambiguous sibling
	protected := mkMember(6, 12, "Neutral.Show.S01E02.1080p.WEB-DL.x264-GRP.mkv", "protected-bytes")
	protected.Protected = true // protected sibling
	members = append(members, protected)

	policy := identify.SeriesPackPolicy{TitleID: 1, WorkID: 1, Revision: 1, SeriesFolder: "Neutral Show"}
	plan, err := identify.BuildSeriesPackPlan(members, targets, policy)
	if err != nil {
		t.Fatal(err)
	}
	progress, err := identify.PublishSeriesPack(ctx, plan, fileplace.NewPlacer(reg, nil), reg)
	if err != nil {
		t.Fatal(err)
	}
	byOrd := map[int64]identify.SeriesPackMemberResult{}
	for _, r := range progress.Results {
		byOrd[r.Ordinal] = r
	}
	for _, ord := range []int64{1, 2, 3, 4} {
		r := byOrd[ord]
		if r.Disposition != "published" || r.ReceiptSHA256 == "" {
			t.Fatalf("ordinal %d = %+v, want published with receipt", ord, r)
		}
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(r.Destination)))
		if err != nil {
			t.Fatal(err)
		}
		if sha256.Sum256(data) == [32]byte{} {
			t.Fatal("empty destination")
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != r.ReceiptSHA256 {
			t.Fatalf("ordinal %d receipt %s != destination hash", ord, r.ReceiptSHA256)
		}
	}
	if byOrd[5].Disposition != "held" || byOrd[5].Reason != identify.PackReasonAmbiguous {
		t.Fatalf("ambiguous sibling = %+v, want held", byOrd[5])
	}
	if byOrd[6].Disposition != "held" || byOrd[6].Reason != identify.PackReasonProtected {
		t.Fatalf("protected sibling = %+v, want held", byOrd[6])
	}
	if len(progress.PublishedKeys) != 4 || len(progress.RemainingKeys) != 4 {
		t.Fatalf("published=%d remaining=%d want 4/4", len(progress.PublishedKeys), len(progress.RemainingKeys))
	}
	if progress.PlanSHA256 != plan.PlanSHA256 || progress.SourceSHA256 != plan.SourceSHA256 || progress.PolicySHA256 != plan.PolicySHA256 {
		t.Fatal("progress hashes differ from plan hashes")
	}
	// Acquisition/monitoring scope unchanged: both slots still monitor all
	// four episodes, and no new slot_episode rows appeared.
	var monitored, rows int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM slot_episode WHERE title_id = 1 AND monitored = 1`).Scan(&monitored); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM slot_episode WHERE title_id = 1`).Scan(&rows)
	}); err != nil {
		t.Fatal(err)
	}
	if monitored != 8 || rows != 8 {
		t.Fatalf("store scope changed: monitored=%d rows=%d want 8/8", monitored, rows)
	}
}

// TestSeriesImportIntegration is the reached native-boundary chain later
// import slices extend: scoped search acceptance commits the frozen scope,
// the retained page names the exact in-scope release, and the public
// fulfillment reader joins the committed file for the same episode. Every
// hop is the real HTTP surface over the real store and indexer fixture.
func TestSeriesImportIntegration(t *testing.T) {
	in, cookie, calls := seriesSearchFixture(t)
	header := cookie.Name + "=" + cookie.Value

	resp := request(in.h, "POST", "/api/v1/series/1/searches",
		`{"slotId":9,"mode":"automatic","scope":{"kind":"episode","episodeIds":[102]},"requestId":"0123456789abcdef0123456789abcdef"}`,
		"Cookie", header)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var checkpoint seriesSearchCheckpointBody
	if err := json.Unmarshal(resp.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends = %d, want 1", calls.Load())
	}

	pageResp := request(in.h, "GET", fmt.Sprintf("/api/v1/series/1/searches/%d", checkpoint.ID), "", "Cookie", header)
	if pageResp.Code != http.StatusOK {
		t.Fatalf("search page = %d %s, want 200", pageResp.Code, pageResp.Body.String())
	}
	var page seriesSearchPageBody
	if err := json.Unmarshal(pageResp.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	foundAccepted := false
	for _, item := range page.Items {
		if item.Outcome == "accepted" && len(item.EpisodeIDs) == 1 && item.EpisodeIDs[0] == 102 {
			foundAccepted = true
		}
	}
	if !foundAccepted {
		t.Fatalf("page items = %+v, want the accepted E02 release", page.Items)
	}

	fulfillment := request(in.h, "GET", "/api/v1/series/1/episodes/102/fulfillment?slotId=9", "", "Cookie", header)
	if fulfillment.Code != http.StatusOK {
		t.Fatalf("fulfillment = %d %s, want 200", fulfillment.Code, fulfillment.Body.String())
	}
	var facts struct {
		EpisodeID string `json:"episodeId"`
		Files     []struct {
			Path      string `json:"path"`
			SizeBytes string `json:"sizeBytes"`
		} `json:"files"`
	}
	if err := json.Unmarshal(fulfillment.Body.Bytes(), &facts); err != nil {
		t.Fatal(err)
	}
	if facts.EpisodeID != "102" || len(facts.Files) != 1 || facts.Files[0].Path != "Night Court S01E02.mkv" {
		t.Fatalf("fulfillment = %+v, want the committed E02 file", facts)
	}
}

// TestSeriesImportReplacementNativeBoundary merges two single-episode files
// into one combined file through the native fileplace boundary over the real
// store: the run stops after the link commit, the store is reopened, and
// reconciliation finishes it. New links name the combined bytes and both old
// bodies survive in the bin; monitoring scope is unchanged.
func TestSeriesImportReplacementNativeBoundary(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "boxset.db")
	db, err := store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(root, "lib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	hashOf := func(body string) (string, int64) {
		sum := sha256.Sum256([]byte(body))
		return hex.EncodeToString(sum[:]), int64(len(body))
	}
	writeBody := func(rel, body string) fileplace.FileIdentity {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		sha, size := hashOf(body)
		return fileplace.FileIdentity{SizeBytes: size, SHA256: sha}
	}
	old1 := writeBody("lib/ep1.mkv", "old-episode-one")
	old2 := writeBody("lib/ep2.mkv", "old-episode-two")
	combined := writeBody("incoming/combined.mkv", "combined-episode-one-two")
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (11, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'on_disk', NULL)`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (101, 1, 1, 1, 1, NULL, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (102, 1, 2, 1, 2, NULL, 'unknown')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (11, 101, 1, 1, 1, 'on_disk', 15, NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (11, 102, 1, 2, 1, 'on_disk', 15, NULL)`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (901, 1, 101, 1, 'whole', '{}')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (902, 1, 102, 1, 'whole', '{}')`,
			fmt.Sprintf(`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes) VALUES (1, 11, 'media', 'lib/ep1.mkv', %d)`, old1.SizeBytes),
			fmt.Sprintf(`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes) VALUES (2, 11, 'media', 'lib/ep2.mkv', %d)`, old2.SizeBytes),
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
			 VALUES (101, 1, 901, 11, 1, 'old-receipt-1', 'seed', 1, 1)`,
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
			 VALUES (102, 1, 902, 11, 2, 'old-receipt-2', 'seed', 1, 1)`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	commitLinks := func(cur *store.DB) func(context.Context, []fileplace.SeriesLinkAssignment) error {
		return func(ctx context.Context, assignments []fileplace.SeriesLinkAssignment) error {
			return cur.Write(ctx, func(tx *sql.Tx) error {
				for _, a := range assignments {
					var fileID int64
					if err := tx.QueryRowContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes)
						VALUES (?, ?, ?, ?) ON CONFLICT (root_key, relative_path) DO UPDATE SET size_bytes = excluded.size_bytes
						RETURNING id`, a.Key.SlotID, string(a.RootID), a.Path, a.SizeBytes).Scan(&fileID); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx, `INSERT INTO episode_file_part
						(episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
						VALUES (?, 1, ?, ?, ?, ?, 'series-replace', 1, 1)
						ON CONFLICT (episode_id, required_part_id, slot_id) DO UPDATE SET
						file_id = excluded.file_id, publication_receipt_ref = excluded.publication_receipt_ref,
						selection_member_ref = excluded.selection_member_ref, revision = episode_file_part.revision + 1`,
						a.Key.EpisodeID, a.Key.RequiredPartID, a.Key.SlotID, fileID, a.ReceiptSHA); err != nil {
						return err
					}
				}
				return nil
			})
		}
	}
	ref := func(rel string) fileplace.PathRef {
		return fileplace.PathRef{RootID: "media", RootRevision: 1, RelativePath: rel}
	}
	ep1 := fileplace.SeriesLinkKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
	ep2 := fileplace.SeriesLinkKey{SlotID: 11, EpisodeID: 102, RequiredPartID: 902}
	req := fileplace.SeriesReplaceRequest{
		Direction: fileplace.ReplaceMerge, Mode: fileplace.ModeAuto,
		Selection:  &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1},
		LinkCommit: commitLinks(db),
		Barrier: func(phase string) error {
			if phase == fileplace.ReplaceAfterLink {
				return fmt.Errorf("simulated interruption after link commit")
			}
			return nil
		},
		NewFiles: []fileplace.SeriesReplacedFile{{
			OperationID: 71, Source: ref("incoming/combined.mkv"), Destination: ref("lib/combined.mkv"),
			SourceIdentity: combined, Links: []fileplace.SeriesLinkKey{ep1, ep2},
		}},
		OldFiles: []fileplace.SeriesRetiredFile{
			{Path: ref("lib/ep1.mkv"), Identity: old1, Links: []fileplace.SeriesLinkKey{ep1}},
			{Path: ref("lib/ep2.mkv"), Identity: old2, Links: []fileplace.SeriesLinkKey{ep2}},
		},
	}
	if _, err := fileplace.NewPlacer(reg, db).ReplaceSeriesFiles(ctx, req); err == nil {
		t.Fatal("after-link barrier did not stop replacement")
	}
	// Links committed but old media not yet preserved: both byte sets exist.
	for _, rel := range []string{"lib/combined.mkv", "lib/ep1.mkv", "lib/ep2.mkv"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("after interruption %s missing: %v", rel, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	req.LinkCommit = commitLinks(db)
	req.Barrier = nil
	res, err := fileplace.NewPlacer(reg, db).ReconcileSeriesReplacement(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.State != "replaced" || len(res.Links) != 2 {
		t.Fatalf("reconcile = %+v", res)
	}
	// Independent oracle: DB links, on-disk bytes and bin contents agree.
	var paths []string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT f.relative_path FROM episode_file_part p
			JOIN file f ON f.id = p.file_id WHERE p.title_id = 1 ORDER BY p.episode_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				return err
			}
			paths = append(paths, p)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != "lib/combined.mkv" || paths[1] != "lib/combined.mkv" {
		t.Fatalf("db links = %v, want both combined", paths)
	}
	data, err := os.ReadFile(filepath.Join(root, "lib/combined.mkv"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "combined-episode-one-two" {
		t.Fatalf("combined bytes = %q", data)
	}
	binEntries, err := os.ReadDir(filepath.Join(root, fileplace.BinDirectory))
	if err != nil {
		t.Fatal(err)
	}
	binned := map[string]bool{}
	for _, e := range binEntries {
		body, err := os.ReadFile(filepath.Join(root, fileplace.BinDirectory, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		binned[string(body)] = true
	}
	if !binned["old-episode-one"] || !binned["old-episode-two"] {
		t.Fatalf("bin bodies = %v, want both old bodies preserved", binned)
	}
	for _, rel := range []string{"lib/ep1.mkv", "lib/ep2.mkv"} {
		if _, err := os.Stat(filepath.Join(root, rel)); err == nil {
			t.Fatalf("old path %s still present after reconciliation", rel)
		}
	}
	var monitored int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM slot_episode WHERE title_id = 1 AND monitored = 1`).Scan(&monitored)
	}); err != nil {
		t.Fatal(err)
	}
	if monitored != 2 {
		t.Fatalf("monitored = %d, want 2 unchanged", monitored)
	}
}

// TestSeriesImportMembershipNativeImport drives accept -> assign -> close/reopen ->
// rooted Place -> outcome/link between assignment and publication; every row must survive.
func TestSeriesImportMembershipNativeImport(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "boxset.db")
	db, err := store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	seed := func(tx *sql.Tx) error {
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
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (11, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (12, 1, 'alt-4k', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 11, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 12, 2, 'admitted')`,
		}
		eps := []struct{ id, season, number int64 }{{101, 1, 1}, {102, 1, 2}, {201, 2, 1}}
		for i, e := range eps {
			stmts = append(stmts,
				fmt.Sprintf(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (%d, 1, %d, %d, %d, NULL, 'unknown')`, e.id, i+1, e.season, e.number),
				fmt.Sprintf(`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (%d, 1, %d, 1, 'main', '{}')`, e.id*10+1, e.id))
			for _, slot := range []int64{11, 12} {
				stmts = append(stmts, fmt.Sprintf(
					`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (%d, %d, 1, %d, 1, 'missing', 0, NULL)`,
					slot, e.id, e.season*100+e.number))
			}
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		n, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		if err == nil && n != 2 {
			err = fmt.Errorf("accepted %d members, want complete 2", n)
		}
		return err
	}
	if err := db.Write(ctx, seed); err != nil {
		t.Fatal(err)
	}
	// Reverse-order assignment: B (bare ordinal) first, A (labelled) second.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		b, err := identify.AssignSeriesMember(ctx, tx, 1, 12, "Neutral.Show.02.1080p.mkv", 1001)
		if err != nil {
			return err
		}
		if b.State != "ambiguous" || b.Reason != identify.CodeSeriesSeasonUnlabelled {
			t.Fatalf("member B = %+v, want ambiguous season_unlabelled", b)
		}
		a, err := identify.AssignSeriesMember(ctx, tx, 1, 11, "tvshow s01 02.mkv", 1002)
		if err != nil {
			return err
		}
		if a.State != "assigned" || len(a.Targets) != 1 || a.Targets[0].EpisodeID != 102 || a.Targets[0].RequiredPartID != 1021 {
			t.Fatalf("member A = %+v, want assigned E02/part 1021", a)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Interruption: reopen proves assignment durability before publication.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	body := "real s01e02 bytes"
	srcRel := "incoming/tvshow s01 02.mkv"
	if err := os.MkdirAll(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(srcRel)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	srcSHA := hex.EncodeToString(sum[:])
	rootID, ok := reg.Default()
	if !ok {
		t.Fatal("no default root")
	}
	_, rootRev, ok := reg.Lookup(rootID)
	if !ok {
		t.Fatal("root lookup failed")
	}
	dest, err := reg.ResolveMovieDestination(ctx, rootID, rootRev, "Neutral Show/Season 01", "tvshow s01 02.mkv", 1)
	if err != nil {
		t.Fatal(err)
	}
	var fileID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT state FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 11`).Scan(new(string)); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (11, 'media', ?, ?)`, dest.RelativePath, len(body))
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = queue.AdvanceOutcome(ctx, tx, 1, 11, queue.OutcomeImporting, "", queue.Placement{}, 1003)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placed, err := fileplace.NewPlacer(reg, db).Place(ctx, fileplace.Request{
		OperationID: 5001,
		WorkKind:    fileplace.WorkImport,
		FileID:      &fileID,
		Selection: &fileplace.SelectionBinding{
			SelectionID: 1, SelectionRevision: 1,
		},
		Source: fileplace.PathRef{
			RootID: rootID, RootRevision: rootRev, RelativePath: srcRel,
		},
		Destination: fileplace.PathRef{
			RootID: rootID, RootRevision: rootRev, RelativePath: dest.RelativePath,
		},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: int64(len(body)), SHA256: srcSHA},
		Mode:           fileplace.ModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.Transfer == nil || placed.Transfer.Destination.SHA256 != srcSHA || placed.Publication == nil {
		t.Fatalf("placed = %+v transfer=%+v, want verified receipt", placed, placed.Transfer)
	}
	receiptID := placed.Publication.ID
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 11, queue.OutcomeImported, "", queue.Placement{
			OperationID: &placed.OperationID, PublicationReceiptID: &receiptID,
			EvidenceSHA256: placed.Publication.SHA256, CheckState: "verified",
		}, 1004); err != nil {
			return err
		}
		var outcomeID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 11`).Scan(&outcomeID); err != nil {
			return err
		}
		if err := queue.AttestSeriesOutcome(ctx, tx, outcomeID, 1, 11, 102, 1021, &receiptID, placed.Publication.SHA256, 1005); err != nil {
			return err
		}
		return identify.RecordSeriesEpisodeLink(ctx, tx, 1, 11, 102, 1021, fileID, 1, 1, 1006, receiptID)
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("published bytes = %q, want %q", data, body)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var stateA, stateB string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 11`).Scan(&stateA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT state FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 12`).Scan(&stateB); err != nil {
			return err
		}
		if stateA != "published" || stateB != "ambiguous" {
			t.Fatalf("members A=%s B=%s, want published/ambiguous", stateA, stateB)
		}
		var atReceipt int64
		if err := tx.QueryRowContext(ctx, `SELECT publication_receipt_id FROM series_member_outcome_attestation WHERE outcome_id = (SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 11)`).Scan(&atReceipt); err != nil {
			return err
		}
		if atReceipt != receiptID {
			t.Fatalf("attestation receipt = %d, want real receipt %d", atReceipt, receiptID)
		}
		var linkedFile int64
		if err := tx.QueryRowContext(ctx, `SELECT file_id FROM episode_file_part WHERE episode_id = 102 AND slot_id = 11`).Scan(&linkedFile); err != nil {
			return err
		}
		if linkedFile != fileID {
			t.Fatalf("episode link file = %d, want %d", linkedFile, fileID)
		}
		outcomes, err := queue.ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 || outcomes[0].State != queue.OutcomeImported || outcomes[1].State != queue.OutcomePending {
			t.Fatalf("outcomes = %+v, want A imported / B still pending", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Restart + moved empty source: the source file disappears and the
	// store reopens; durable status is identical and no physical, probe
	// or grab effect is created.
	var opsBefore, receiptsBefore, grabsBefore int64
	counts := `SELECT
		(SELECT COUNT(*) FROM fileplace_file_operation),
		(SELECT COUNT(*) FROM fileplace_publication_receipt),
		(SELECT COUNT(*) FROM grab_intent)`
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, counts).Scan(&opsBefore, &receiptsBefore, &grabsBefore)
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(srcRel))); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var opsAfter, receiptsAfter, grabsAfter int64
		if err := tx.QueryRowContext(ctx, counts).Scan(&opsAfter, &receiptsAfter, &grabsAfter); err != nil {
			return err
		}
		if opsAfter != opsBefore || receiptsAfter != receiptsBefore || grabsAfter != grabsBefore {
			return fmt.Errorf("effects after restart ops=%d/%d receipts=%d/%d grabs=%d/%d", opsAfter, opsBefore, receiptsAfter, receiptsBefore, grabsAfter, grabsBefore)
		}
		st, err := queue.GetSeriesSelectionStatus(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(st.Members) != 2 || st.Members[0].State != "published" || st.Members[0].OutcomeState != queue.OutcomeImported || st.Members[0].Attested != 1 ||
			st.Members[1].State != "ambiguous" || st.Members[1].OutcomeState != queue.OutcomePending {
			return fmt.Errorf("status after restart = %+v", st)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("published bytes after restart = %q, want %q", data, body)
	}
}

// TestSeriesImportUnicodeNativeImport drives the same accept -> assign ->
// rooted Place path as the membership boundary with multilingual names:
// the exact bare-ordinal Cyrillic file and the cross-script conflict stay
// ambiguous with no target row, while CJK-compact, RTL word-form and
// numeric-title files assign to S01E02, and one publishes for real.
func TestSeriesImportUnicodeNativeImport(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "boxset.db")
	db, err := store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	slots := []int64{31, 32, 33, 34, 35}
	files := map[int64]string{
		31: "01. Жизнь заново.2026.WEB-DL 1080p.Files-x.mkv",
		32: "Жизнь заново.第1季第2集.1080p.mkv",
		33: "حياة جديدة.الموسم ١ الحلقة ٢.mkv",
		34: "24.Жизнь заново.S01E02.2026.mkv",
		35: "Show.S01E02.第2季第1集.mkv",
	}
	wantState := map[int64][2]string{
		31: {"ambiguous", identify.CodeSeriesSeasonUnlabelled},
		32: {"assigned", ""},
		33: {"assigned", ""},
		34: {"assigned", ""},
		35: {"ambiguous", identify.CodeSeriesConflictingLabels},
	}
	seed := func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'Newznab', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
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
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
		}
		eps := []struct{ id, season, number int64 }{{101, 1, 1}, {102, 1, 2}, {201, 2, 1}}
		for si, slot := range slots {
			primary := 0
			if si == 0 {
				primary = 1
			}
			stmts = append(stmts, fmt.Sprintf(
				`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
				 VALUES (%d, 1, 'slot-%d', 'Neutral Show', 'HD-1080p', %d, 'local', 1, 'en', 'en', 'missing', NULL)`, slot, slot, primary))
			stmts = append(stmts, fmt.Sprintf(`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, %d, %d, 'admitted')`, slot, slot-30))
		}
		for i, e := range eps {
			stmts = append(stmts,
				fmt.Sprintf(`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (%d, 1, %d, %d, %d, NULL, 'unknown')`, e.id, i+1, e.season, e.number),
				fmt.Sprintf(`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (%d, 1, %d, 1, 'main', '{}')`, e.id*10+1, e.id))
			for _, slot := range slots {
				stmts = append(stmts, fmt.Sprintf(
					`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (%d, %d, 1, %d, 1, 'missing', 0, NULL)`,
					slot, e.id, e.season*100+e.number))
			}
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		n, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		if err == nil && n != len(slots) {
			err = fmt.Errorf("accepted %d members, want complete %d", n, len(slots))
		}
		return err
	}
	if err := db.Write(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, slot := range slots {
			got, err := identify.AssignSeriesMember(ctx, tx, 1, slot, files[slot], 1001)
			if err != nil {
				return err
			}
			want := wantState[slot]
			if got.State != want[0] || got.Reason != want[1] {
				t.Fatalf("slot %d (%q) = %+v, want %s/%q", slot, files[slot], got, want[0], want[1])
			}
			if want[0] == "assigned" && (len(got.Targets) != 1 || got.Targets[0].EpisodeID != 102 || got.Targets[0].RequiredPartID != 1021) {
				t.Fatalf("slot %d targets = %+v, want E02/part 1021", slot, got.Targets)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	body := "real unicode s01e02 bytes"
	srcRel := "incoming/" + files[32]
	if err := os.MkdirAll(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(srcRel)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	srcSHA := hex.EncodeToString(sum[:])
	rootID, ok := reg.Default()
	if !ok {
		t.Fatal("no default root")
	}
	_, rootRev, ok := reg.Lookup(rootID)
	if !ok {
		t.Fatal("root lookup failed")
	}
	dest, err := reg.ResolveMovieDestination(ctx, rootID, rootRev, "Neutral Show/Season 01", files[32], 1)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dest.RelativePath) != files[32] {
		t.Fatalf("destination base = %q, want original name %q unrewritten", filepath.Base(dest.RelativePath), files[32])
	}
	var fileID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (32, 'media', ?, ?)`, dest.RelativePath, len(body))
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = queue.AdvanceOutcome(ctx, tx, 1, 32, queue.OutcomeImporting, "", queue.Placement{}, 1003)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placed, err := fileplace.NewPlacer(reg, db).Place(ctx, fileplace.Request{
		OperationID: 5002,
		WorkKind:    fileplace.WorkImport,
		FileID:      &fileID,
		Selection:   &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1},
		Source: fileplace.PathRef{
			RootID: rootID, RootRevision: rootRev, RelativePath: srcRel,
		},
		Destination: fileplace.PathRef{
			RootID: rootID, RootRevision: rootRev, RelativePath: dest.RelativePath,
		},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: int64(len(body)), SHA256: srcSHA},
		Mode:           fileplace.ModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.Transfer == nil || placed.Transfer.Destination.SHA256 != srcSHA || placed.Publication == nil {
		t.Fatalf("placed = %+v transfer=%+v, want verified receipt", placed, placed.Transfer)
	}
	receiptID := placed.Publication.ID
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 32, queue.OutcomeImported, "", queue.Placement{
			OperationID: &placed.OperationID, PublicationReceiptID: &receiptID,
			EvidenceSHA256: placed.Publication.SHA256, CheckState: "verified",
		}, 1004); err != nil {
			return err
		}
		var outcomeID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 32`).Scan(&outcomeID); err != nil {
			return err
		}
		if err := queue.AttestSeriesOutcome(ctx, tx, outcomeID, 1, 32, 102, 1021, &receiptID, placed.Publication.SHA256, 1005); err != nil {
			return err
		}
		return identify.RecordSeriesEpisodeLink(ctx, tx, 1, 32, 102, 1021, fileID, 1, 1, 1006, receiptID)
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("published bytes = %q, want %q", data, body)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for _, slot := range slots {
			var state, reason string
			var targets int
			if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 1 AND slot_id = ?`, slot).Scan(&state, &reason); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 1 AND slot_id = ?`, slot).Scan(&targets); err != nil {
				return err
			}
			switch slot {
			case 32:
				if state != "published" || targets != 1 {
					t.Fatalf("slot 32 state=%s targets=%d, want published/1", state, targets)
				}
			case 31, 35:
				if state != "ambiguous" || targets != 0 {
					t.Fatalf("slot %d state=%s targets=%d, want ambiguous/0", slot, state, targets)
				}
			default:
				if state != "assigned" || targets != 1 {
					t.Fatalf("slot %d state=%s targets=%d, want assigned/1", slot, state, targets)
				}
			}
		}
		var atReceipt int64
		if err := tx.QueryRowContext(ctx, `SELECT publication_receipt_id FROM series_member_outcome_attestation WHERE outcome_id = (SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 32)`).Scan(&atReceipt); err != nil {
			return err
		}
		if atReceipt != receiptID {
			t.Fatalf("attestation receipt = %d, want real receipt %d", atReceipt, receiptID)
		}
		var linkedFile int64
		if err := tx.QueryRowContext(ctx, `SELECT file_id FROM episode_file_part WHERE episode_id = 102 AND slot_id = 32`).Scan(&linkedFile); err != nil {
			return err
		}
		if linkedFile != fileID {
			t.Fatalf("episode link file = %d, want %d", linkedFile, fileID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportNamingNativeImport proves the metadata-independent
// boundary on the durable rows: with wait_for_title set, an assigned
// member with no truthful episode title is retained held with its target
// and pending outcome intact and nothing placed; with the flag off the
// same assignment publishes through the rooted placer at the safe
// coordinate fallback, and a late-arriving descriptive title changes no
// destination, file row or receipt.
func TestSeriesImportNamingNativeImport(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	seed := func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, NULL, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'Newznab', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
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
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (41, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (42, 1, 'alt-4k', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 41, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 42, 2, 'admitted')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (102, 1, 2, 1, 2, NULL, 'unknown')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1021, 1, 102, 1, 'main', '{}')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (41, 102, 1, 102, 1, 'missing', 0, NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (42, 102, 1, 102, 1, 'missing', 0, NULL)`,
			`UPDATE file_naming_config SET wait_for_title = 1, revision = revision + 1 WHERE id = 1`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		n, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		if err == nil && n != 2 {
			err = fmt.Errorf("accepted %d members, want complete 2", n)
		}
		return err
	}
	if err := db.Write(ctx, seed); err != nil {
		t.Fatal(err)
	}
	const srcName = "Neutral.Show.S01E02.1080p.mkv"
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, slot := range []int64{41, 42} {
			got, err := identify.AssignSeriesMember(ctx, tx, 1, slot, srcName, 1001)
			if err != nil {
				return err
			}
			if got.State != "assigned" || len(got.Targets) != 1 || got.Targets[0].EpisodeID != 102 {
				t.Fatalf("slot %d = %+v, want assigned E02", slot, got)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	readCfg := func() naming.NamingConfig {
		var cfg naming.NamingConfig
		var seriesName string
		if err := db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			cfg, err = naming.ReadConfig(ctx, tx)
			if err != nil {
				return err
			}
			return tx.QueryRowContext(ctx, `SELECT name FROM title WHERE id = 1`).Scan(&seriesName)
		}); err != nil {
			t.Fatal(err)
		}
		if seriesName != "Neutral Show" {
			t.Fatalf("series title from store = %q, want Neutral Show", seriesName)
		}
		return cfg
	}
	input := func(epTitle metadata.Fact[string]) naming.SeriesInput {
		return naming.SeriesInput{
			SeriesTitle:  metadata.Fact[string]{State: metadata.FactKnown, Value: "Neutral Show"},
			EpisodeTitle: epTitle,
			Season:       1,
			Number:       2,
		}
	}

	// Explicit wait: retained held candidate, target and outcome intact,
	// nothing placed.
	cfg := readCfg()
	if !cfg.WaitForTitle {
		t.Fatal("wait_for_title = off, want seeded on by this test")
	}
	waitDecision, err := naming.SeriesNamingDecision(cfg, input(metadata.Fact[string]{}))
	if err != nil {
		t.Fatal(err)
	}
	if waitDecision.Publish || !waitDecision.Wait || waitDecision.Reason.Code != naming.SeriesWaitReason {
		t.Fatalf("wait decision = %+v, want retained %q", waitDecision, naming.SeriesWaitReason)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE series_import_member SET state = 'held', reason = ?, revision = revision + 1, updated_at = 1002
			WHERE selected_work_id = 1 AND slot_id = 41 AND state = 'assigned'`, naming.SeriesWaitReason)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return fmt.Errorf("wait retention updated %d members, want 1", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var state, reason string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 41`).Scan(&state, &reason); err != nil {
			return err
		}
		if state != "held" || reason != naming.SeriesWaitReason {
			t.Fatalf("slot 41 member = %s/%q, want held/%q", state, reason, naming.SeriesWaitReason)
		}
		var targets, files, receipts int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 1 AND slot_id = 41`).Scan(&targets); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM file WHERE slot_id = 41`).Scan(&files); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_publication_receipt`).Scan(&receipts); err != nil {
			return err
		}
		if targets != 1 || files != 0 || receipts != 0 {
			t.Fatalf("wait state targets=%d files=%d receipts=%d, want 1/0/0 (candidate retained, nothing placed)", targets, files, receipts)
		}
		var epState string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM slot_episode WHERE slot_id = 41 AND episode_id = 102`).Scan(&epState); err != nil {
			return err
		}
		if epState != "missing" {
			t.Fatalf("slot 41 episode = %q, want still missing (wait invents no coverage)", epState)
		}
		outcomes, err := queue.ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 || outcomes[0].State != queue.OutcomePending || outcomes[1].State != queue.OutcomePending {
			t.Fatalf("outcomes under wait = %+v, want both pending (upgrade eligibility retained)", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Default policy: the same assignment publishes at the safe fallback.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE file_naming_config SET wait_for_title = 0, revision = revision + 1 WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	cfg = readCfg()
	if cfg.WaitForTitle {
		t.Fatal("wait_for_title = on after flip, want off")
	}
	decision, err := naming.SeriesNamingDecision(cfg, input(metadata.Fact[string]{}))
	if err != nil {
		t.Fatal(err)
	}
	if !decision.Publish || !decision.Fallback || decision.Folder != "Neutral Show/Season 01" || decision.File != "S01E02" {
		t.Fatalf("fallback decision = %+v, want publish fallback Neutral Show/Season 01 + S01E02", decision)
	}

	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	body41 := "waiting candidate bytes"
	body42 := "real fallback s01e02 bytes"
	srcRel41 := "incoming/wait41/" + srcName
	srcRel42 := "incoming/pub42/" + srcName
	for rel, body := range map[string]string{srcRel41: body41, srcRel42: body42} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, filepath.FromSlash(rel))), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(rel)), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sum42 := sha256.Sum256([]byte(body42))
	srcSHA42 := hex.EncodeToString(sum42[:])
	rootID, ok := reg.Default()
	if !ok {
		t.Fatal("no default root")
	}
	_, rootRev, ok := reg.Lookup(rootID)
	if !ok {
		t.Fatal("root lookup failed")
	}
	dest, err := reg.ResolveMovieDestination(ctx, rootID, rootRev, decision.Folder, decision.File+".mkv", cfg.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if dest.RelativePath != "Neutral Show/Season 01/S01E02.mkv" {
		t.Fatalf("destination = %q, want Neutral Show/Season 01/S01E02.mkv", dest.RelativePath)
	}
	var fileID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (42, 'media', ?, ?)`, dest.RelativePath, len(body42))
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = queue.AdvanceOutcome(ctx, tx, 1, 42, queue.OutcomeImporting, "", queue.Placement{}, 1003)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placed, err := fileplace.NewPlacer(reg, db).Place(ctx, fileplace.Request{
		OperationID:    5004,
		WorkKind:       fileplace.WorkImport,
		FileID:         &fileID,
		Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1},
		Source:         fileplace.PathRef{RootID: rootID, RootRevision: rootRev, RelativePath: srcRel42},
		Destination:    fileplace.PathRef{RootID: rootID, RootRevision: rootRev, RelativePath: dest.RelativePath},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: int64(len(body42)), SHA256: srcSHA42},
		Mode:           fileplace.ModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.Transfer == nil || placed.Transfer.Destination.SHA256 != srcSHA42 || placed.Publication == nil {
		t.Fatalf("placed = %+v transfer=%+v, want verified receipt", placed, placed.Transfer)
	}
	receiptID := placed.Publication.ID
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 42, queue.OutcomeImported, "", queue.Placement{
			OperationID: &placed.OperationID, PublicationReceiptID: &receiptID,
			EvidenceSHA256: placed.Publication.SHA256, CheckState: "verified",
		}, 1004); err != nil {
			return err
		}
		var outcomeID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 42`).Scan(&outcomeID); err != nil {
			return err
		}
		if err := queue.AttestSeriesOutcome(ctx, tx, outcomeID, 1, 42, 102, 1021, &receiptID, placed.Publication.SHA256, 1005); err != nil {
			return err
		}
		return identify.RecordSeriesEpisodeLink(ctx, tx, 1, 42, 102, 1021, fileID, 1, 1, 1006, receiptID)
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body42 {
		t.Fatalf("published bytes = %q, want %q", data, body42)
	}
	waitSrc, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(srcRel41)))
	if err != nil || string(waitSrc) != body41 {
		t.Fatalf("waiting candidate source = %q, %v; want untouched %q", waitSrc, err, body41)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var state42 string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 42`).Scan(&state42); err != nil {
			return err
		}
		if state42 != "published" {
			t.Fatalf("slot 42 member = %s, want published", state42)
		}
		var atReceipt int64
		if err := tx.QueryRowContext(ctx, `SELECT publication_receipt_id FROM series_member_outcome_attestation WHERE outcome_id = (SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 42)`).Scan(&atReceipt); err != nil {
			return err
		}
		if atReceipt != receiptID {
			t.Fatalf("attestation receipt = %d, want real receipt %d", atReceipt, receiptID)
		}
		var linkedFile int64
		if err := tx.QueryRowContext(ctx, `SELECT file_id FROM episode_file_part WHERE episode_id = 102 AND slot_id = 42`).Scan(&linkedFile); err != nil {
			return err
		}
		if linkedFile != fileID {
			t.Fatalf("episode link file = %d, want %d", linkedFile, fileID)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Late cosmetic title: identical destination, no new grab effect —
	// file rows, receipts and outcomes are exactly as published.
	late := naming.NamingConfig{ID: cfg.ID, Revision: cfg.Revision, WaitForTitle: true}
	lateDecision, err := naming.SeriesNamingDecision(late, input(metadata.Fact[string]{State: metadata.FactKnown, Value: "Late Cosmetic Title"}))
	if err != nil {
		t.Fatal(err)
	}
	if !lateDecision.Publish || lateDecision.Folder != decision.Folder || lateDecision.File != decision.File {
		t.Fatalf("late-title decision = %+v, want same destination as %+v", lateDecision, decision)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var files42, receipts, outcomes int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM file WHERE slot_id = 42`).Scan(&files42); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM fileplace_publication_receipt`).Scan(&receipts); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_outcome WHERE selected_work_id = 1`).Scan(&outcomes); err != nil {
			return err
		}
		if files42 != 1 || receipts != 1 || outcomes != 2 {
			t.Fatalf("after late title files=%d receipts=%d outcomes=%d, want 1/1/2 unchanged", files42, receipts, outcomes)
		}
		var state41, reason41 string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 41`).Scan(&state41, &reason41); err != nil {
			return err
		}
		if state41 != "held" || reason41 != naming.SeriesWaitReason {
			t.Fatalf("slot 41 after late title = %s/%q, want still held/%q", state41, reason41, naming.SeriesWaitReason)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	dataAfter, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil || string(dataAfter) != body42 {
		t.Fatalf("published bytes after late title = %q, %v; want unchanged", dataAfter, err)
	}
}

// TestSeriesImportRecoveryNativeBoundary drives the unresolved-recovery
// boundary over the real store and a real media root: one member imports
// and attests, its ambiguous sibling stays pending, the media root is
// lost and later restored, and the recovery reserve names exactly that
// sibling — once per unchanged observation, with no skip, blocklist row,
// completion or disposal fabricated.
func TestSeriesImportRecoveryNativeBoundary(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "boxset.db")
	db, err := store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("c", 64)
	seed := func(tx *sql.Tx) error {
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
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (11, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (12, 1, 'alt-4k', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 11, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 12, 2, 'admitted')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (101, 1, 1, 1, 1, NULL, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (102, 1, 2, 1, 2, NULL, 'unknown')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1011, 1, 101, 1, 'main', '{}')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1021, 1, 102, 1, 'main', '{}')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (11, 101, 1, 1, 1, 'missing', 0, NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (11, 102, 1, 2, 1, 'missing', 0, NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (12, 102, 1, 2, 1, 'missing', 0, NULL)`,
			`INSERT INTO fileplace_file_operation
				(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			 VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/ep.mkv', 'media', 'Show/ep102.mkv', 1, 1)`,
			fmt.Sprintf(`INSERT INTO fileplace_publication_receipt
				(id, operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode, bytes_read, bytes_written, source_sha256, destination_sha256, sha256, state, verified_at, committed_at)
			 VALUES (1, 1, 'import', NULL, 'media', 'in/ep.mkv', 'media', 'Show/ep102.mkv', 'copy', 10, 10, '%s', '%s', '%s', 'verified', 1, 1)`, sha, sha, sha),
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		if _, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000); err != nil {
			return err
		}
		if _, err := identify.AssignSeriesMember(ctx, tx, 1, 11, "tvshow s01 02.mkv", 1001); err != nil {
			return err
		}
		b, err := identify.AssignSeriesMember(ctx, tx, 1, 12, "Neutral.Show.02.mkv", 1002)
		if err != nil {
			return err
		}
		if b.State != "ambiguous" {
			return fmt.Errorf("member B = %+v, want ambiguous", b)
		}
		return nil
	}
	if err := db.Write(ctx, seed); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	obs, err := reg.ObserveRoot(ctx, "media")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err == nil {
		t.Fatal("lost root still observes healthy")
	}
	// Restart: accepted membership and assignments survive the reopen.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rootLost := []queue.SeriesBlockerObservation{{
		SlotID: 12, Kind: queue.SeriesBlockerRootLost, Reason: "media root missing",
		EvidenceRevision: 1002, EnvironmentRevision: obs.Revision,
	}}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		op := int64(1)
		receipt := int64(1)
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 11, queue.OutcomeImporting, "", queue.Placement{}, 1100); err != nil {
			return err
		}
		outcome, err := queue.AdvanceOutcome(ctx, tx, 1, 11, queue.OutcomeImported, "", queue.Placement{
			OperationID: &op, PublicationReceiptID: &receipt, EvidenceSHA256: sha, CheckState: "verified",
		}, 1100)
		if err != nil {
			return err
		}
		return queue.AttestSeriesOutcome(ctx, tx, outcome.ID, 1, 11, 102, 1021, &receipt, sha, 1100)
	}); err != nil {
		t.Fatal(err)
	}
	reserve := func(now int64) queue.SeriesRecoveryReport {
		t.Helper()
		var rep queue.SeriesRecoveryReport
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			var rerr error
			rep, rerr = queue.ReserveSeriesRecovery(ctx, tx, 1, rootLost, now)
			return rerr
		}); err != nil {
			t.Fatal(err)
		}
		return rep
	}
	rep := reserve(1100)
	if rep.Complete || len(rep.Resolved) != 1 || rep.Resolved[0] != 11 ||
		len(rep.Unresolved) != 1 || rep.Unresolved[0].SlotID != 12 ||
		rep.Unresolved[0].BlockerKind != queue.SeriesBlockerRootLost ||
		rep.Unresolved[0].BlockerClass != "local" ||
		rep.Unresolved[0].NextAction != "restore_root" ||
		!rep.Unresolved[0].Charged || rep.Unresolved[0].Attempt == nil || rep.Unresolved[0].Attempt.Ordinal != 1 {
		t.Fatalf("recovery report = %+v, want slot 11 resolved and slot 12 root_lost charged once", rep)
	}
	rep = reserve(1200)
	if rep.Unresolved[0].Charged {
		t.Fatalf("unchanged root observation re-charged: %+v", rep.Unresolved[0])
	}
	// The root returns: the sibling is still simply unresolved, now
	// re-observable — recovery fabricates no assignment, skip or closure.
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatalf("restored root does not observe: %v", err)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		again, err := queue.GetSeriesRecoveryReport(ctx, tx, 1, nil)
		if err != nil {
			return err
		}
		if again.Complete || len(again.Unresolved) != 1 || again.Unresolved[0].SlotID != 12 ||
			again.Unresolved[0].BlockerKind != queue.SeriesBlockerUnmatched || len(again.Resolved) != 1 || again.Resolved[0] != 11 {
			t.Fatalf("post-restore report = %+v, want only slot 12 unresolved/unmatched", again)
		}
		outcome, err := queue.GetOutcome(ctx, tx, 1, 12)
		if err != nil {
			return err
		}
		if outcome.State != queue.OutcomePending {
			t.Fatalf("slot 12 outcome = %q, want still pending", outcome.State)
		}
		counts := map[string]int64{}
		for name, query := range map[string]string{
			"attempts":  `SELECT COUNT(*) FROM client_recovery_attempt`,
			"blocklist": `SELECT COUNT(*) FROM blocklist`,
			"skips":     `SELECT COUNT(*) FROM series_skip_member`,
			"bin":       `SELECT COUNT(*) FROM fileplace_bin_entry`,
		} {
			var n int64
			if err := tx.QueryRowContext(ctx, query).Scan(&n); err != nil {
				return err
			}
			counts[name] = n
		}
		if counts["attempts"] != 1 || counts["blocklist"] != 0 || counts["skips"] != 0 || counts["bin"] != 0 {
			t.Fatalf("counts = %v, want attempts 1 and no blocklist/skip/bin rows", counts)
		}
		var workState string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM selected_work WHERE id = 1`).Scan(&workState); err != nil {
			return err
		}
		if workState == "completed" {
			t.Fatal("work completed with slot 12 unresolved")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportDailyNativeImport drives the same accept -> assign ->
// rooted Place path with a source-date daily name: the date-precision
// episode assigns and publishes for real with its stored Air evidence
// unchanged, while the impossible-date sibling stays ambiguous with no
// target row.
func TestSeriesImportDailyNativeImport(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	seed := func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'Newznab', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (1, 1, 'movie', 'Neutral Show', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 1, 1, 'rel-1', 1, 'torrent', 'Neutral Show daily', 1, '{"title":"Neutral Show"}', 1)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (41, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (42, 1, 'alt-4k', 'Neutral Show 4K', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 41, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 42, 2, 'admitted')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
			 VALUES (102, 1, 102, 0, 9, NULL, 'date', '2024-03-09', NULL)`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1021, 1, 102, 1, 'main', '{}')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (41, 102, 1, 102, 1, 'missing', 0, NULL)`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (42, 102, 1, 102, 1, 'missing', 0, NULL)`,
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		n, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		if err == nil && n != 2 {
			err = fmt.Errorf("accepted %d members, want complete 2", n)
		}
		return err
	}
	if err := db.Write(ctx, seed); err != nil {
		t.Fatal(err)
	}
	const srcName = "Neutral.Show.2024.03.09.1080p.WEB-DL.mkv"
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		got, err := identify.AssignSeriesMember(ctx, tx, 1, 41, srcName, 1001)
		if err != nil {
			return err
		}
		if got.State != "assigned" || len(got.Targets) != 1 || got.Targets[0].EpisodeID != 102 || got.Targets[0].RequiredPartID != 1021 {
			t.Fatalf("slot 41 daily = %+v, want assigned episode 102 part 1021", got)
		}
		bad, err := identify.AssignSeriesMember(ctx, tx, 1, 42, "Neutral.Show.2024.02.30.1080p.WEB-DL.mkv", 1002)
		if err != nil {
			return err
		}
		if bad.State != "ambiguous" || bad.Reason != identify.CodeSeriesDailyInvalidDate || len(bad.Targets) != 0 {
			t.Fatalf("slot 42 invalid daily = %+v, want ambiguous %q", bad, identify.CodeSeriesDailyInvalidDate)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	body := "real daily bytes"
	srcRel := "incoming/" + srcName
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(srcRel)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	srcSHA := hex.EncodeToString(sum[:])
	rootID, ok := reg.Default()
	if !ok {
		t.Fatal("no default root")
	}
	_, rootRev, ok := reg.Lookup(rootID)
	if !ok {
		t.Fatal("root lookup failed")
	}
	var cfgRevision int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		cfg, err := naming.ReadConfig(ctx, tx)
		cfgRevision = cfg.Revision
		return err
	}); err != nil {
		t.Fatal(err)
	}
	dest, err := reg.ResolveMovieDestination(ctx, rootID, rootRev, "Neutral Show/Season 00", "2024-03-09.mkv", cfgRevision)
	if err != nil {
		t.Fatal(err)
	}
	var fileID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (41, 'media', ?, ?)`, dest.RelativePath, len(body))
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = queue.AdvanceOutcome(ctx, tx, 1, 41, queue.OutcomeImporting, "", queue.Placement{}, 1003)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placed, err := fileplace.NewPlacer(reg, db).Place(ctx, fileplace.Request{
		OperationID:    5005,
		WorkKind:       fileplace.WorkImport,
		FileID:         &fileID,
		Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1},
		Source:         fileplace.PathRef{RootID: rootID, RootRevision: rootRev, RelativePath: srcRel},
		Destination:    fileplace.PathRef{RootID: rootID, RootRevision: rootRev, RelativePath: dest.RelativePath},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: int64(len(body)), SHA256: srcSHA},
		Mode:           fileplace.ModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.Transfer == nil || placed.Transfer.Destination.SHA256 != srcSHA || placed.Publication == nil {
		t.Fatalf("placed = %+v transfer=%+v, want verified receipt", placed, placed.Transfer)
	}
	receiptID := placed.Publication.ID
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 41, queue.OutcomeImported, "", queue.Placement{
			OperationID: &placed.OperationID, PublicationReceiptID: &receiptID,
			EvidenceSHA256: placed.Publication.SHA256, CheckState: "verified",
		}, 1004); err != nil {
			return err
		}
		var outcomeID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 41`).Scan(&outcomeID); err != nil {
			return err
		}
		if err := queue.AttestSeriesOutcome(ctx, tx, outcomeID, 1, 41, 102, 1021, &receiptID, placed.Publication.SHA256, 1005); err != nil {
			return err
		}
		return identify.RecordSeriesEpisodeLink(ctx, tx, 1, 41, 102, 1021, fileID, 1, 1, 1006, receiptID)
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("published bytes = %q, want %q", data, body)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var state41, reason41 string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 41`).Scan(&state41, &reason41); err != nil {
			return err
		}
		if state41 != "published" {
			t.Fatalf("slot 41 member = %s/%q, want published", state41, reason41)
		}
		var state42, reason42 string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 1 AND slot_id = 42`).Scan(&state42, &reason42); err != nil {
			return err
		}
		if state42 != "ambiguous" || reason42 != identify.CodeSeriesDailyInvalidDate {
			t.Fatalf("slot 42 member = %s/%q, want ambiguous %q", state42, reason42, identify.CodeSeriesDailyInvalidDate)
		}
		var targets42 int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 1 AND slot_id = 42`).Scan(&targets42); err != nil {
			return err
		}
		if targets42 != 0 {
			t.Fatalf("slot 42 targets = %d, want 0", targets42)
		}
		var linkedFile int64
		if err := tx.QueryRowContext(ctx, `SELECT file_id FROM episode_file_part WHERE episode_id = 102 AND slot_id = 41`).Scan(&linkedFile); err != nil {
			return err
		}
		if linkedFile != fileID {
			t.Fatalf("episode link file = %d, want %d", linkedFile, fileID)
		}
		// Stored source Air evidence is unchanged by the whole import:
		// date precision, no invented instant, no zone.
		var prec string
		var dateArg, utcArg, zoneArg any
		if err := tx.QueryRowContext(ctx, `SELECT air_precision, air_source_date, air_utc, air_source_zone FROM episode WHERE id = 102`).Scan(&prec, &dateArg, &utcArg, &zoneArg); err != nil {
			return err
		}
		if prec != "date" || dateArg != "2024-03-09" || utcArg != nil || zoneArg != nil {
			t.Fatalf("episode air after import = %q/%v/%v/%v, want date/2024-03-09/nil/nil", prec, dateArg, utcArg, zoneArg)
		}
		outcomes, err := queue.ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		found := false
		for _, o := range outcomes {
			if o.SlotID == 42 {
				found = true
				if o.State != queue.OutcomePending {
					t.Fatalf("slot 42 outcome = %q, want still pending", o.State)
				}
			}
		}
		if len(outcomes) != 2 || !found {
			t.Fatalf("outcomes = %+v, want complete 2 with slot 42 pending", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestSeriesImportCorrespondenceNativeImport drives the native import path
// under a reviewed parent mapping: the descriptive-only episode assigns,
// publishes through rooted Place and links under the current mapping
// revision; the same-number unknown-recut sibling stays ambiguous with no
// target; and a member assigned under a superseded generation refuses to
// link stale, leaving the complete prior association set untouched.
func TestSeriesImportCorrespondenceNativeImport(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	seed := func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('cinema', 1, 'qbittorrent', 'Cinema', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
				'http', '127.0.0.1', 8080, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'Newznab', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (1, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (1, 1, 'movie', 'Neutral Show', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 1, 1, 'rel-1', 1, 'torrent', 'Neutral Show correspondence', 1, '{"title":"Neutral Show"}', 1)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (1, 'tmdb:1', 'series', 'Neutral Show', 2026)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (51, 1, 'primary', 'Neutral Show', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (52, 1, 'alt-uhd', 'Neutral Show UHD', 'UHD-2160p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (53, 1, 'alt-sd', 'Neutral Show SD', 'SD-576p', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 51, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 52, 2, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 53, 3, 'admitted')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (101, 1, 101, 1, 1, NULL, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (102, 1, 102, 1, 2, NULL, 'unknown')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1011, 1, 101, 1, 'main', '{}')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (1021, 1, 102, 1, 'main', '{}')`,
			`INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			 VALUES (1, 1, 'active', 'tmdb', 'tmdb_default', 2, '{}')`,
			`INSERT INTO mapping_generation (id, revision, title_id, base_authority_revision, base_mapping_revision, source_digest, active, prepare_operation_id)
			 VALUES (9001, 1, 1, 1, 2, '` + strings.Repeat("d", 64) + `', 1, NULL)`,
			`INSERT INTO mapping_entry (generation_id, generation_revision, id, ordinal, disposition, evidence) VALUES
			 (9001, 1, 1, 0, 'matched', '{"provider":"tmdb","providerId":"102","season":1,"number":2,"episodeIds":[102],"equivalence":"descriptive_only"}')`,
			`INSERT INTO mapping_entry (generation_id, generation_revision, id, ordinal, disposition, evidence) VALUES
			 (9001, 1, 2, 1, 'ambiguous', '{"provider":"tmdb","providerId":"101","season":1,"number":1,"episodeIds":[101],"equivalence":"unknown"}')`,
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
			 VALUES (101, 1, 1011, 51, 888, 'pre-existing', '0/51', 2, 1)`,
		}
		for _, ep := range []struct{ id, ord int64 }{{101, 101}, {102, 102}} {
			for _, slot := range []int64{51, 52, 53} {
				stmts = append(stmts, fmt.Sprintf(
					`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc) VALUES (%d, %d, 1, %d, 1, 'missing', 0, NULL)`,
					slot, ep.id, ep.ord))
			}
		}
		for _, s := range stmts {
			if _, err := tx.ExecContext(ctx, s); err != nil {
				return err
			}
		}
		n, err := queue.AcceptSeriesSelection(ctx, tx, 1, 1, 1000)
		if err == nil && n != 3 {
			err = fmt.Errorf("accepted %d members, want complete 3", n)
		}
		return err
	}
	if err := db.Write(ctx, seed); err != nil {
		t.Fatal(err)
	}
	const srcName = "Neutral.Show.S01E02.1080p.WEB-DL.mkv"
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		got, err := identify.AssignSeriesMember(ctx, tx, 1, 51, srcName, 1001)
		if err != nil {
			return err
		}
		if got.State != "assigned" || len(got.Targets) != 1 || got.Targets[0].EpisodeID != 102 || got.Targets[0].RequiredPartID != 1021 {
			t.Fatalf("slot 51 descriptive = %+v, want assigned episode 102 part 1021", got)
		}
		var storedRev int64
		if err := tx.QueryRowContext(ctx, `SELECT mapping_revision FROM series_member_target WHERE selected_work_id = 1 AND slot_id = 51`).Scan(&storedRev); err != nil {
			return err
		}
		if storedRev != 2 {
			t.Fatalf("slot 51 stored mapping revision = %d, want authority 2", storedRev)
		}
		bad, err := identify.AssignSeriesMember(ctx, tx, 1, 52, "Neutral.Show.S01E01.1080p.WEB-DL.mkv", 1002)
		if err != nil {
			return err
		}
		if bad.State != "ambiguous" || bad.Reason != identify.CodeSeriesCorrespondenceUnknown || len(bad.Targets) != 0 {
			t.Fatalf("slot 52 unknown recut = %+v, want ambiguous %q", bad, identify.CodeSeriesCorrespondenceUnknown)
		}
		stale, err := identify.AssignSeriesMember(ctx, tx, 1, 53, srcName, 1003)
		if err != nil {
			return err
		}
		if stale.State != "assigned" || len(stale.Targets) != 1 {
			t.Fatalf("slot 53 = %+v, want assigned under revision 2", stale)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "media")
	if err := os.MkdirAll(filepath.Join(root, "incoming"), 0o755); err != nil {
		t.Fatal(err)
	}
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", root); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}
	body := "real correspondence bytes"
	srcRel := "incoming/" + srcName
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(srcRel)), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(body))
	srcSHA := hex.EncodeToString(sum[:])
	rootID, ok := reg.Default()
	if !ok {
		t.Fatal("no default root")
	}
	_, rootRev, ok := reg.Lookup(rootID)
	if !ok {
		t.Fatal("root lookup failed")
	}
	var cfgRevision int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		cfg, err := naming.ReadConfig(ctx, tx)
		cfgRevision = cfg.Revision
		return err
	}); err != nil {
		t.Fatal(err)
	}
	dest, err := reg.ResolveMovieDestination(ctx, rootID, rootRev, "Neutral Show/Season 01", "s01e02.mkv", cfgRevision)
	if err != nil {
		t.Fatal(err)
	}
	var fileID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (51, 'media', ?, ?)`, dest.RelativePath, len(body))
		if err != nil {
			return err
		}
		fileID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = queue.AdvanceOutcome(ctx, tx, 1, 51, queue.OutcomeImporting, "", queue.Placement{}, 1004)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	placed, err := fileplace.NewPlacer(reg, db).Place(ctx, fileplace.Request{
		OperationID:    5011,
		WorkKind:       fileplace.WorkImport,
		FileID:         &fileID,
		Selection:      &fileplace.SelectionBinding{SelectionID: 1, SelectionRevision: 1},
		Source:         fileplace.PathRef{RootID: rootID, RootRevision: rootRev, RelativePath: srcRel},
		Destination:    fileplace.PathRef{RootID: rootID, RootRevision: rootRev, RelativePath: dest.RelativePath},
		SourceIdentity: fileplace.FileIdentity{SizeBytes: int64(len(body)), SHA256: srcSHA},
		Mode:           fileplace.ModeAuto,
	})
	if err != nil {
		t.Fatal(err)
	}
	if placed.Transfer == nil || placed.Transfer.Destination.SHA256 != srcSHA || placed.Publication == nil {
		t.Fatalf("placed = %+v transfer=%+v, want verified receipt", placed, placed.Transfer)
	}
	receiptID := placed.Publication.ID
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := queue.AdvanceOutcome(ctx, tx, 1, 51, queue.OutcomeImported, "", queue.Placement{
			OperationID: &placed.OperationID, PublicationReceiptID: &receiptID,
			EvidenceSHA256: placed.Publication.SHA256, CheckState: "verified",
		}, 1005); err != nil {
			return err
		}
		var outcomeID int64
		if err := tx.QueryRowContext(ctx, `SELECT id FROM download_outcome WHERE selected_work_id = 1 AND slot_id = 51`).Scan(&outcomeID); err != nil {
			return err
		}
		if err := queue.AttestSeriesOutcome(ctx, tx, outcomeID, 1, 51, 102, 1021, &receiptID, placed.Publication.SHA256, 1006); err != nil {
			return err
		}
		if err := identify.RecordSeriesEpisodeLink(ctx, tx, 1, 51, 102, 1021, fileID, 2, 1, 1007, receiptID); err != nil {
			t.Fatalf("slot 51 link under current revision: %v", err)
		}
		// A reviewed generation supersedes revision 2; slot 53 was assigned
		// under it and must now refuse to link stale.
		if _, err := tx.ExecContext(ctx, `UPDATE series_authority SET mapping_revision = 3 WHERE title_id = 1`); err != nil {
			return err
		}
		err := identify.RecordSeriesEpisodeLink(ctx, tx, 1, 53, 102, 1021, 9999, 2, 1, 1008, receiptID)
		if err == nil || !strings.Contains(err.Error(), identify.CodeSeriesCorrespondenceStale) {
			t.Fatalf("slot 53 stale link err = %v, want refusal naming %q", err, identify.CodeSeriesCorrespondenceStale)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(dest.RelativePath)))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != body {
		t.Fatalf("published bytes = %q, want %q", data, body)
	}
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		for slot, want := range map[int64][2]string{
			51: {"published", ""},
			52: {"ambiguous", identify.CodeSeriesCorrespondenceUnknown},
			53: {"assigned", ""},
		} {
			var state, reason string
			if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM series_import_member WHERE selected_work_id = 1 AND slot_id = ?`, slot).Scan(&state, &reason); err != nil {
				return err
			}
			if state != want[0] || reason != want[1] {
				t.Fatalf("slot %d member = %s/%q, want %s/%q", slot, state, reason, want[0], want[1])
			}
		}
		var targets52 int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM series_member_target WHERE selected_work_id = 1 AND slot_id = 52`).Scan(&targets52); err != nil {
			return err
		}
		if targets52 != 0 {
			t.Fatalf("slot 52 targets = %d, want 0", targets52)
		}
		// Complete association set: the pre-existing E01 link and the new
		// E02 link only; the stale slot-53 attempt added nothing.
		rows, err := tx.QueryContext(ctx, `SELECT episode_id, slot_id, file_id FROM episode_file_part ORDER BY episode_id, slot_id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		var links [][3]int64
		for rows.Next() {
			var l [3]int64
			if err := rows.Scan(&l[0], &l[1], &l[2]); err != nil {
				return err
			}
			links = append(links, l)
		}
		want := [][3]int64{{101, 51, 888}, {102, 51, fileID}}
		if len(links) != len(want) || links[0] != want[0] || links[1] != want[1] {
			t.Fatalf("links = %v, want complete %v", links, want)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
}
