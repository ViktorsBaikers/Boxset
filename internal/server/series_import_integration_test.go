// SPDX-License-Identifier: GPL-3.0

package server

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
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
