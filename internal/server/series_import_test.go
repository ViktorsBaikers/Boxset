package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// seriesSearchFixture builds one monitored series with desired episodes
// S01E01/S01E02 (S01E03 on disk, S02E01 unmonitored) and one tested indexer
// whose feed the test counts. The feed carries an in-scope S01E02 release
// and an out-of-scope S01E09 release.
func seriesSearchFixture(t *testing.T) (*installation, *http.Cookie, *atomic.Int64) {
	t.Helper()
	in, cookie := signedIn(t, "")
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO library (id, name, default_monitored, default_naming_language, default_search_language, default_profile)
				VALUES (1, 'Series', 1, 'en', 'en', '1080p')`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:77', 'series', 'Night Court')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
				VALUES (9, 1, '1080p', '1080p', '1080p', 1, 'local', 1, 'en', 'en')`,
			`INSERT INTO library_title (library_id, title_id) VALUES (1, 1)`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (101, 1, 1, 1, 1, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (102, 1, 2, 1, 2, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (103, 1, 3, 1, 3, 'unknown')`,
			`INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (201, 1, 4, 2, 1, 'unknown')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 101, 1, 1, 1, 'missing')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 102, 1, 2, 1, 'missing')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 103, 1, 3, 1, 'on_disk')`,
			`INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state) VALUES (9, 201, 1, 4, 0, 'missing')`,
			`INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence) VALUES (501, 1, 102, 1, 'main', '{}')`,
			`INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes) VALUES (701, 9, 'root', 'Night Court S01E02.mkv', 0)`,
			`INSERT INTO episode_file_part (episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
				VALUES (102, 1, 501, 9, 701, 'receipt-1', 'member-1', 1, 1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(t.Context(), stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int64
	feed := `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<item><title>Night.Court.S01E02.1080p.WEB-DL.x264-GRP</title><link>https://peer/1</link><guid>g-1</guid>
<newznab:attr name="size" value="1000"/></item>
<item><title>Night.Court.S01E09.1080p.WEB-DL.x264-GRP</title><link>https://peer/2</link><guid>g-2</guid>
<newznab:attr name="size" value="2000"/></item>
</channel></rss>`
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, feed)
	}))
	t.Cleanup(peer.Close)
	client := outbound.New(outbound.Config{
		Slot:    func(context.Context) (func(), error) { return func() {}, nil },
		Version: "test",
		Now:     func() time.Time { return time.Unix(1000, 0) },
		After: func(time.Duration) <-chan time.Time {
			ready := make(chan time.Time, 1)
			ready <- time.Unix(1000, 0)
			return ready
		},
	})
	source := indexer.New(in.db, client, secret.New(in.db, t.TempDir()), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	inInput := indexer.SaveInput{
		Key: "news", Name: "News", Kind: "newznab", BaseURL: peer.URL, APIPath: "/api",
		APIKey: "secret-key", APILimit: 10, APIWindowSeconds: 60, GrabLimit: 5, GrabWindowSeconds: 60,
	}
	saved, err := source.Save(t.Context(), inInput)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.db.Write(t.Context(), func(tx *sql.Tx) error {
		return storedb.New(tx).UpsertIndexerStatus(t.Context(), storedb.UpsertIndexerStatusParams{
			SourceID: int64(saved.ID), State: "ok", ConfigRevision: saved.ConfigRevision,
		})
	}); err != nil {
		t.Fatal(err)
	}
	inInput.ID, inInput.ExpectedRevision, inInput.APIKey, inInput.Enabled = saved.ID, saved.ConfigRevision, "", true
	if _, err := source.Save(t.Context(), inInput); err != nil {
		t.Fatal(err)
	}
	backend := *in.s.backend.Load()
	backend.Indexer = source
	backend.Library = library.New(in.db)
	in.s.Attach(backend)
	return in, cookie, &calls
}

func seriesSearchBody(t *testing.T, in *installation, cookie *http.Cookie, body string) *httptest.ResponseRecorder {
	t.Helper()
	return request(in.h, "POST", "/api/v1/series/1/searches", body, "Cookie", cookie.Name+"="+cookie.Value)
}

type seriesSearchCheckpointBody struct {
	ID        int64  `json:"id"`
	State     string `json:"state"`
	Outcome   string `json:"outcome"`
	Mode      string `json:"mode"`
	ScopeKind string `json:"scopeKind"`
	SlotID    int64  `json:"slotId"`
	Targets   []struct {
		EpisodeID int64 `json:"episodeId"`
		Season    int   `json:"season"`
		Number    int   `json:"number"`
	} `json:"targets"`
	Queries []struct {
		State       string `json:"state"`
		ResultCount int    `json:"resultCount"`
	} `json:"queries"`
}

type seriesSearchPageBody struct {
	Total int `json:"total"`
	Items []struct {
		ID           int64   `json:"id"`
		Name         string  `json:"name"`
		Outcome      string  `json:"outcome"`
		Reason       string  `json:"reason"`
		EpisodeIDs   []int64 `json:"episodeIds"`
		QueryID      int64   `json:"queryId"`
		Revision     int64   `json:"revision"`
		ArtifactID   int64   `json:"artifactId"`
		ArtifactKind string  `json:"artifactKind"`
	} `json:"items"`
	Checkpoint seriesSearchCheckpointBody `json:"checkpoint"`
}

func TestSeriesImportSearch(t *testing.T) {
	in, cookie, calls := seriesSearchFixture(t)
	header := "Cookie"
	// Denied control first: no credential reaches no campaign row.
	if denied := request(in.h, "POST", "/api/v1/series/1/searches", `{"slotId":9,"mode":"automatic","scope":{"kind":"episode","episodeIds":[102]},"requestId":"0123456789abcdef0123456789abcdef"}`); denied.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated search = %d %s, want 401", denied.Code, denied.Body.String())
	}
	if calls.Load() != 0 {
		t.Fatalf("denied search sent %d physical requests, want 0", calls.Load())
	}

	body := `{"slotId":9,"mode":"automatic","scope":{"kind":"episode","episodeIds":[102]},"requestId":"0123456789abcdef0123456789abcdef"}`
	resp := seriesSearchBody(t, in, cookie, body)
	if resp.Code != http.StatusAccepted {
		t.Fatalf("episode search = %d %s, want 202", resp.Code, resp.Body.String())
	}
	var checkpoint seriesSearchCheckpointBody
	if err := json.Unmarshal(resp.Body.Bytes(), &checkpoint); err != nil {
		t.Fatal(err)
	}
	if checkpoint.State != "complete" || checkpoint.Outcome != "results" || len(checkpoint.Targets) != 1 ||
		checkpoint.Targets[0].EpisodeID != 102 || checkpoint.ScopeKind != "episode" || checkpoint.Mode != "automatic" {
		t.Fatalf("checkpoint = %+v, want complete episode-scoped results over E02 only", checkpoint)
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends = %d, want 1", calls.Load())
	}
	// The physical ledger carries the frozen query text.
	var frozenQuery string
	if err := in.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT query FROM indexer_query WHERE search_id = ?`, checkpoint.ID).Scan(&frozenQuery)
	}); err != nil {
		t.Fatal(err)
	}
	if frozenQuery != "Night Court S01E02" {
		t.Fatalf("frozen query = %q, want the scoped episode text", frozenQuery)
	}

	pageResp := request(in.h, "GET", fmt.Sprintf("/api/v1/series/1/searches/%d", checkpoint.ID), "", header, cookie.Name+"="+cookie.Value)
	if pageResp.Code != http.StatusOK {
		t.Fatalf("search page = %d %s, want 200", pageResp.Code, pageResp.Body.String())
	}
	var page seriesSearchPageBody
	if err := json.Unmarshal(pageResp.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("page = %+v, want both retained releases with reasons", page)
	}
	byName := make(map[string]int)
	for i, item := range page.Items {
		byName[item.Name] = i
	}
	inScope := page.Items[byName["Night.Court.S01E02.1080p.WEB-DL.x264-GRP"]]
	if inScope.Outcome != "accepted" || len(inScope.EpisodeIDs) != 1 || inScope.EpisodeIDs[0] != 102 {
		t.Fatalf("in-scope item = %+v, want accepted over E02", inScope)
	}
	outScope := page.Items[byName["Night.Court.S01E09.1080p.WEB-DL.x264-GRP"]]
	if outScope.Outcome != "rejected" || outScope.Reason != "episode_out_of_scope" {
		t.Fatalf("out-of-scope item = %+v, want rejected with reason", outScope)
	}
	// Cross-title reads stay undisclosed 404s.
	if got := request(in.h, "GET", fmt.Sprintf("/api/v1/series/2/searches/%d", checkpoint.ID), "", header, cookie.Name+"="+cookie.Value); got.Code != http.StatusNotFound {
		t.Fatalf("cross-title search page = %d, want 404", got.Code)
	}

	// Replay: same request id and payload returns the same checkpoint with
	// zero additional physical sends; a changed payload conflicts.
	replay := seriesSearchBody(t, in, cookie, body)
	if replay.Code != http.StatusAccepted || replay.Body.String() != resp.Body.String() {
		t.Fatalf("replay = %d %s, want the original checkpoint", replay.Code, replay.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after replay = %d, want still 1 (no refill)", calls.Load())
	}
	changed := seriesSearchBody(t, in, cookie, `{"slotId":9,"mode":"automatic","scope":{"kind":"episode","episodeIds":[101]},"requestId":"0123456789abcdef0123456789abcdef"}`)
	if changed.Code != http.StatusConflict || !strings.Contains(changed.Body.String(), "request_conflict") {
		t.Fatalf("changed payload = %d %s, want 409 request_conflict", changed.Code, changed.Body.String())
	}
	if calls.Load() != 1 {
		t.Fatalf("physical sends after conflict = %d, want still 1", calls.Load())
	}

	// Season scope freezes both desired episodes (never the on-disk E03).
	seasonResp := seriesSearchBody(t, in, cookie, `{"slotId":9,"mode":"interactive","scope":{"kind":"season","season":1},"requestId":"fedcba9876543210fedcba9876543210"}`)
	if seasonResp.Code != http.StatusAccepted {
		t.Fatalf("season search = %d %s, want 202", seasonResp.Code, seasonResp.Body.String())
	}
	var seasonCheckpoint seriesSearchCheckpointBody
	if err := json.Unmarshal(seasonResp.Body.Bytes(), &seasonCheckpoint); err != nil {
		t.Fatal(err)
	}
	if len(seasonCheckpoint.Targets) != 2 || seasonCheckpoint.Targets[0].EpisodeID != 101 || seasonCheckpoint.Targets[1].EpisodeID != 102 || seasonCheckpoint.Mode != "interactive" {
		t.Fatalf("season checkpoint = %+v, want interactive targets E01+E02", seasonCheckpoint)
	}

	// Grabbing the out-of-scope release refuses with its reason before any
	// client send; an unknown release is a clean 404.
	grabURL := fmt.Sprintf("/api/v1/series/1/searches/%d/grabs", checkpoint.ID)
	grabBody := fmt.Sprintf(`{"clientId":"cinema","executionId":7,"releaseId":%d,"releaseRevision":%d,"queryId":%d,"artifactId":%d,"artifactKind":"torrent"}`,
		outScope.ID, maxInt64(outScope.Revision, 1), outScope.QueryID, maxInt64(outScope.ArtifactID, 1))
	// The retained artifact kind must name the real row kind when present.
	if outScope.ArtifactKind != "" {
		grabBody = fmt.Sprintf(`{"clientId":"cinema","executionId":7,"releaseId":%d,"releaseRevision":%d,"queryId":%d,"artifactId":%d,"artifactKind":%q}`,
			outScope.ID, maxInt64(outScope.Revision, 1), outScope.QueryID, maxInt64(outScope.ArtifactID, 1), outScope.ArtifactKind)
	}
	grabResp := request(in.h, "POST", grabURL, grabBody, header, cookie.Name+"="+cookie.Value)
	if grabResp.Code != http.StatusUnprocessableEntity || !strings.Contains(grabResp.Body.String(), "release_out_of_scope") {
		t.Fatalf("out-of-scope grab = %d %s, want 422 release_out_of_scope", grabResp.Code, grabResp.Body.String())
	}
	unknownGrab := fmt.Sprintf(`{"clientId":"cinema","executionId":7,"releaseId":999999,"releaseRevision":1,"queryId":%d,"artifactId":1,"artifactKind":"torrent"}`, outScope.QueryID)
	if got := request(in.h, "POST", grabURL, unknownGrab, header, cookie.Name+"="+cookie.Value); got.Code != http.StatusNotFound {
		t.Fatalf("unknown-release grab = %d %s, want 404", got.Code, got.Body.String())
	}
}

func maxInt64(v, floor int64) int64 {
	if v < floor {
		return floor
	}
	return v
}

func TestSeriesImportPublicProjectionHTTP(t *testing.T) {
	in, cookie, _ := seriesSearchFixture(t)
	resp := request(in.h, "GET", "/api/v1/series/1/episodes/102/fulfillment?slotId=9", "", "Cookie", cookie.Name+"="+cookie.Value)
	if resp.Code != http.StatusOK {
		t.Fatalf("fulfillment = %d %s, want 200", resp.Code, resp.Body.String())
	}
	var body struct {
		TitleID   string `json:"titleId"`
		SlotID    string `json:"slotId"`
		EpisodeID string `json:"episodeId"`
		Desired   bool   `json:"desired"`
		Remaining bool   `json:"remaining"`
		Files     []struct {
			ID        string `json:"id"`
			SizeBytes string `json:"sizeBytes"`
			Path      string `json:"path"`
		} `json:"files"`
		History []struct {
			ID string `json:"id"`
		} `json:"history"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.TitleID != "1" || body.SlotID != "9" || body.EpisodeID != "102" || !body.Desired || !body.Remaining {
		t.Fatalf("fulfillment = %+v, want the desired remaining E02 facts", body)
	}
	if body.Files == nil || body.History == nil || len(body.Files) != 1 || body.Files[0].SizeBytes != "0" {
		t.Fatalf("fulfillment files = %+v, want the one committed file with real zero size", body.Files)
	}
	// Denied control: no credential, no row.
	if denied := request(in.h, "GET", "/api/v1/series/1/episodes/102/fulfillment?slotId=9", ""); denied.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated fulfillment = %d, want 401", denied.Code)
	}
	if strings.Contains(resp.Body.String(), "secret") {
		t.Fatalf("fulfillment leaked a secret-shaped value: %s", resp.Body.String())
	}
}
