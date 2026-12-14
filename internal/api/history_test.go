package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// historyService is the real queue machine behind the generated activity
// routes; the embedded fake answers the operations this test never calls.
type historyService struct {
	fakeService
	machine *queue.Machine
}

func (s historyService) Queue(ctx context.Context, after int64, limit int, reviewAfter int64, reviewLimit int) (queue.QueuePage, error) {
	return s.machine.Queue(ctx, after, limit)
}
func (s historyService) History(ctx context.Context, q queue.HistoryQuery) (queue.HistoryPage, error) {
	return s.machine.History(ctx, q)
}
func (s historyService) Blocklist(ctx context.Context, after int64, limit int) (queue.BlocklistPage, error) {
	return s.machine.Blocklist(ctx, after, limit)
}

func decodeHistoryPage(t *testing.T, body []byte) library.EverydayHistoryPage {
	t.Helper()
	var page library.EverydayWorkGroupPage
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if page.Group != "history" || page.History == nil {
		t.Fatalf("history group page = %+v", page)
	}
	return *page.History
}

func decodeQueuePage(t *testing.T, body []byte) library.EverydayWorkPage {
	t.Helper()
	var page library.EverydayWorkGroupPage
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatal(err)
	}
	if page.Group != "queue" || page.Queue == nil {
		t.Fatalf("queue group page = %+v", page)
	}
	return *page.Queue
}

// TestHistoryComposition drives the mounted Huma operation over the real store:
// the JSON a manager receives carries the complete imported detail, its plural
// mappings, the normalized profile and indexer, and no-store caching.
func TestHistoryComposition(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	profile := &queue.HistoryProfileBinding{
		ID: "hd-1080p", Revision: 1, Family: "movie", Representation: "canonical",
		ContractDigest: strings.Repeat("a", 64),
		Provenance:     queue.Provenance{Owner: "local", Source: "manual", SourceID: "p-1"},
	}
	var titleID int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
			VALUES ('tmdb:603','movie','The Matrix') RETURNING id`).Scan(&titleID); err != nil {
			return err
		}
		if _, err := queue.ImportHistory(ctx, tx, queue.HistoryEntry{
			Kind: queue.HistoryImportedSource, TitleID: titleID,
			ImportedIdentity: "event-1", ImportedMaterial: "material-1",
			EventTime: 100, ObservedAt: 100, Outcome: queue.HistoryImported,
			IndexerName: new("News"), Profile: profile,
			Detail: queue.ImportedDetail{
				Origin:   queue.ImportedOrigin{Source: "manual", SourceID: "event-1"},
				Release:  queue.ImportedReleaseFacts{Title: "The Matrix", Year: 1999, Quality: "Bluray-1080p", Protocol: "torrent"},
				Download: queue.ImportedDownloadFacts{Client: "cinema", ClientItemID: "item-1"},
				Mappings: []queue.ImportedMapping{{FilePath: "matrix.mkv", Evidence: "source"}},
			},
		}); err != nil {
			return err
		}
		var otherTitleID int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
			VALUES ('tmdb:604','movie','The Matrix Reloaded') RETURNING id`).Scan(&otherTitleID); err != nil {
			return err
		}
		_, err := queue.ImportHistory(ctx, tx, queue.HistoryEntry{
			Kind: queue.HistoryImportedSource, TitleID: otherTitleID,
			ImportedIdentity: "event-2", ImportedMaterial: "material-2",
			EventTime: 200, ObservedAt: 200, Outcome: queue.HistoryImported,
			Detail: queue.ImportedDetail{
				Origin:   queue.ImportedOrigin{Source: "manual", SourceID: "event-2"},
				Release:  queue.ImportedReleaseFacts{Title: "The Matrix Reloaded"},
				Download: queue.ImportedDownloadFacts{Client: "cinema"},
				Mappings: []queue.ImportedMapping{},
			},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	machine := queue.NewMachine(db)
	mux := http.NewServeMux()
	New(mux, &historyService{machine: machine})
	request := func(target string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, Prefix+target, nil)
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	w := request("/activity/history?titleId=1&limit=25")
	if w.Code != http.StatusOK {
		t.Fatalf("history = %d %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("history Cache-Control = %q, want no-store", got)
	}
	page := decodeHistoryPage(t, w.Body.Bytes())
	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("history page = %+v", page)
	}
	row := page.Items[0]
	if row.ImportedMaterial != "material-1" || row.Outcome != queue.HistoryImported {
		t.Fatalf("history row = %+v", row)
	}
	if row.IndexerName == nil || *row.IndexerName != "News" || row.Detail.Release.IndexerName != "News" {
		t.Fatalf("history indexer = %+v / %q", row.IndexerName, row.Detail.Release.IndexerName)
	}
	if row.Profile == nil || row.Profile.ID != "hd-1080p" || row.Detail.Profile == nil || row.Detail.Profile.ID != "hd-1080p" {
		t.Fatalf("history profile = %+v / %+v", row.Profile, row.Detail.Profile)
	}
	if len(row.Detail.Mappings) != 1 || row.Detail.Mappings[0].FilePath != "matrix.mkv" {
		t.Fatalf("history mappings = %+v", row.Detail.Mappings)
	}
	if row.Detail.Release.Title != "The Matrix" || row.Detail.Download.Client != "cinema" {
		t.Fatalf("history detail = %+v", row.Detail)
	}
	// A title filter never exposes another title's row; the unfiltered page
	// carries both.
	wide := request("/activity/history")
	all := decodeHistoryPage(t, wide.Body.Bytes())
	if all.Total != 2 || len(all.Items) != 2 {
		t.Fatalf("unfiltered history = %+v", all)
	}
	other := request("/activity/history?titleId=2")
	otherPage := decodeHistoryPage(t, other.Body.Bytes())
	if otherPage.Total != 1 || otherPage.Items[0].TitleID != 2 {
		t.Fatalf("other title page = %+v", otherPage)
	}

	// The three reads answer over the same machine: empty queue and blocklist.
	if got := request("/activity/queue").Code; got != http.StatusOK {
		t.Fatalf("queue = %d", got)
	}
	if got := request("/activity/blocklist").Code; got != http.StatusOK {
		t.Fatalf("blocklist = %d", got)
	}

	t.Run("SeriesPluralComposition", func(t *testing.T) {
		var seriesTitle, episodeA, episodeB, partA, partB int64
		if err := db.Write(ctx, func(tx *sql.Tx) error {
			if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
				VALUES ('tvdb:9401','series','Plural API Show') RETURNING id`).Scan(&seriesTitle); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
				VALUES (?, 1, 1, 1, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeA); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
				VALUES (?, 2, 1, 2, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeB); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO episode_required_part
				(id, title_id, episode_id, revision, label, evidence) VALUES (3, ?, ?, 1, 'main', '{}') RETURNING id`,
				seriesTitle, episodeA).Scan(&partA); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `INSERT INTO episode_required_part
				(id, title_id, episode_id, revision, label, evidence) VALUES (4, ?, ?, 1, 'main', '{}') RETURNING id`,
				seriesTitle, episodeB).Scan(&partB); err != nil {
				return err
			}
			entry := queue.HistoryEntry{
				Kind: queue.HistoryImportedSource, TitleID: seriesTitle,
				ImportedIdentity: "api-plural", ImportedMaterial: "api-material",
				EventTime: 500, ObservedAt: 500, Outcome: queue.HistoryImported,
				Detail: queue.ImportedDetail{
					Origin:   queue.ImportedOrigin{Source: "manual", SourceID: "api-plural"},
					Release:  queue.ImportedReleaseFacts{Title: "Plural API Show"},
					Download: queue.ImportedDownloadFacts{Client: "cinema"},
					Mappings: []queue.ImportedMapping{
						{EpisodeID: &episodeA, RequiredPartID: &partA, FilePath: "plural.mkv", Evidence: "source"},
						{EpisodeID: &episodeB, RequiredPartID: &partB, FilePath: "plural.mkv", Evidence: "source"},
					},
				},
			}
			_, err := queue.ImportHistory(ctx, tx, entry)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		w := request("/activity/history?titleId=" + strconv.FormatInt(seriesTitle, 10))
		if w.Code != http.StatusOK {
			t.Fatalf("series history = %d %s", w.Code, w.Body.String())
		}
		page := decodeHistoryPage(t, w.Body.Bytes())
		if page.Total != 1 || len(page.Items) != 1 || len(page.Items[0].Detail.Mappings) != 2 {
			t.Fatalf("series page = %+v", page)
		}
		m := page.Items[0].Detail.Mappings
		if *m[0].EpisodeID != episodeA || *m[1].EpisodeID != episodeB || *m[0].RequiredPartID != partA || *m[1].RequiredPartID != partB {
			t.Fatalf("series mappings = %+v", m)
		}
	})
}

// TestHistoryOutcome proves the registered history route's wire projection of
// a series-plural outcome: both episode associations, their required parts,
// and the row's own fields survive serialization untouched.
func TestHistoryOutcome(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var seriesTitle, episodeA, episodeB, partA, partB int64
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `INSERT INTO title (metadata_id, kind, name)
			VALUES ('tvdb:9501','series','Plural Wire Show') RETURNING id`).Scan(&seriesTitle); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
			VALUES (?, 1, 1, 1, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode (title_id, ord, season, number, air_precision)
			VALUES (?, 2, 1, 2, 'unknown') RETURNING id`, seriesTitle).Scan(&episodeB); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode_required_part
			(id, title_id, episode_id, revision, label, evidence) VALUES (1, ?, ?, 1, 'main', '{}') RETURNING id`,
			seriesTitle, episodeA).Scan(&partA); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO episode_required_part
			(id, title_id, episode_id, revision, label, evidence) VALUES (2, ?, ?, 1, 'main', '{}') RETURNING id`,
			seriesTitle, episodeB).Scan(&partB); err != nil {
			return err
		}
		_, err := queue.ImportHistory(ctx, tx, queue.HistoryEntry{
			Kind: queue.HistoryImportedSource, TitleID: seriesTitle,
			ImportedIdentity: "wire-plural", ImportedMaterial: "wire-material",
			EventTime: 700, ObservedAt: 701, Outcome: queue.HistoryImported,
			Detail: queue.ImportedDetail{
				Origin:   queue.ImportedOrigin{Source: "manual", SourceID: "wire-plural", SourceRevision: "3"},
				Release:  queue.ImportedReleaseFacts{Title: "Plural Wire Show"},
				Download: queue.ImportedDownloadFacts{Client: "cinema"},
				Mappings: []queue.ImportedMapping{
					{EpisodeID: &episodeA, RequiredPartID: &partA, FilePath: "wire.mkv", Evidence: "source"},
					{EpisodeID: &episodeB, RequiredPartID: &partB, FilePath: "wire.mkv", Evidence: "source"},
				},
			},
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	New(mux, &historyService{machine: queue.NewMachine(db)})
	t.Run("SeriesPluralWire", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, Prefix+"/activity/history?titleId="+strconv.FormatInt(seriesTitle, 10), nil)
		r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("history = %d %s", w.Code, w.Body.String())
		}
		if got := w.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q, want no-store", got)
		}
		raw := w.Body.String()
		for _, want := range []string{
			`"episodeId":` + strconv.FormatInt(episodeA, 10),
			`"episodeId":` + strconv.FormatInt(episodeB, 10),
			`"requiredPartId":` + strconv.FormatInt(partA, 10),
			`"requiredPartId":` + strconv.FormatInt(partB, 10),
			`"importedMaterial":"wire-material"`,
			`"outcome":"imported"`,
			`"filePath":"wire.mkv"`,
		} {
			if !strings.Contains(raw, want) {
				t.Fatalf("wire body missing %s: %s", want, raw)
			}
		}
		page := decodeHistoryPage(t, w.Body.Bytes())
		if page.Total != 1 || len(page.Items) != 1 {
			t.Fatalf("page = %+v, want the one series row", page)
		}
		row := page.Items[0]
		if row.TitleID != seriesTitle || row.EventTime != 700 || row.ObservedAt != 701 ||
			row.Outcome != queue.HistoryImported || row.Detail.Origin.SourceRevision != "3" {
			t.Fatalf("row = %+v origin %+v", row, row.Detail.Origin)
		}
		m := row.Detail.Mappings
		if len(m) != 2 || *m[0].EpisodeID != episodeA || *m[1].EpisodeID != episodeB ||
			*m[0].RequiredPartID != partA || *m[1].RequiredPartID != partB ||
			m[0].FilePath != "wire.mkv" || m[1].FilePath != "wire.mkv" {
			t.Fatalf("mappings = %+v", m)
		}
	})
}

type activityFake struct {
	fakeService
	err error
}

func (f *activityFake) Queue(context.Context, int64, int, int64, int) (queue.QueuePage, error) {
	return queue.QueuePage{}, f.err
}
func (f *activityFake) History(context.Context, queue.HistoryQuery) (queue.HistoryPage, error) {
	return queue.HistoryPage{}, f.err
}
func (f *activityFake) Blocklist(context.Context, int64, int) (queue.BlocklistPage, error) {
	return queue.BlocklistPage{}, f.err
}

func TestActivityRefusals(t *testing.T) {
	ctx := auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}})
	fake := &activityFake{err: queue.ErrHistoryInvalid}
	h := &handlers{svc: fake}
	_, err := h.listHistory(ctx, &HistoryListInput{})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Status != http.StatusUnprocessableEntity {
		t.Fatalf("invalid history = %v, want 422", err)
	}
	// A service without the activity capability is recovering, never a panic.
	h = &handlers{svc: fakeService{}}
	if _, err := h.listQueue(ctx, &QueueListInput{}); err == nil {
		t.Fatal("a service without activity answered a queue")
	}
	// A principal without the manage right is refused before any service call.
	if _, err := h.listQueue(t.Context(), &QueueListInput{}); err == nil {
		t.Fatal("an anonymous request answered a queue")
	}
}

// TestHandoffProjection drives the mounted queue read over a real handoff:
// the manager sees the redacted handed_off projection with unknown
// downstream state and age, never the watch path; an anonymous reader is
// refused before any handoff row is answered.
func TestHandoffProjection(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	digest := strings.Repeat("a", 64)
	subjectKey := strings.Repeat("b", 64)
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, query := range []string{
			`INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
				origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
				remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			 VALUES ('hole', 1, 'torrent_blackhole', 'Hole', 1, 'torrent', 5, 'torrent_blackhole', '1', '1',
				'https', 'blackhole.invalid', 443, NULL, '', 1, '{}', NULL, NULL, 1, 1)`,
			`INSERT INTO indexer_config (key, name, kind, base_url, api_path, secret_id, enabled, priority,
				config_revision, capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
			 VALUES ('news', 'News', 'newznab', 'https://indexer.test', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 1, 1)`,
			`INSERT INTO indexer_search (id, source_id, mode, state, accepted_at, completed_queries, total_queries,
				physical_reserved, physical_finished, revision)
			 VALUES (2, 1, 'interactive', 'complete', 1, 1, 1, 1, 1, 1)`,
			`INSERT INTO indexer_query (id, search_id, campaign_id, mode, query, state, physical_used, result_count, reason, revision)
			 VALUES (3, 2, NULL, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (4, 'magnet', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 2, 3, 'rel-1', 5, 'torrent', 'Dune', 4, '{"title":"Dune","protocol":"torrent"}', 1)`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Dune')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (1, 1, 'primary', 'Dune', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (6, 'aaaaaaaaaaaa', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + subjectKey + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + digest + `', '` + digest + `', 999999999, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'hole', 1, 6, 'aaaaaaaaaaaa', 'user', '` + subjectKey + `', 'torrent', 'rel-1', 'accepted', 1, 1, 1)`,
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (1, 1, 'hole', 1, 5, 2, 3, 4, 6, 'torrent', 'magnet', 'Dune', '` + digest + `', '` + digest + `', 'pending', 1, 1, 1)`,
			`INSERT INTO fileplace_file_operation (id, revision, work_kind, state, authority_id, source_root, source_path,
				destination_root, destination_path, created_at, updated_at)
			 VALUES (1, 1, 'handoff', 'accepted', 6, 'hole', 'magnet', 'hole', 'secret-watch/object.magnet', 1, 1)`,
			`INSERT INTO handoff (id, revision, submission_intent_id, operation_id, execution_id, client_id, kind,
				payload_digest, state, downstream_state, object_count, reason, created_at, updated_at)
			 VALUES (1, 1, 1, 1, 6, 'hole', 'magnet', '` + digest + `', 'handed_off', 'unknown', 1, 'downstream_unknown', 100, 100)`,
			`INSERT INTO handoff_object (handoff_id, ordinal, relative_path, sha256, size_bytes)
			 VALUES (1, 0, 'secret-watch/object.magnet', '` + digest + `', 42)`,
		} {
			if _, err := tx.ExecContext(ctx, query); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	machine := queue.NewMachine(db)
	mux := http.NewServeMux()
	New(mux, &historyService{machine: machine})
	request := func(principal bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, Prefix+"/activity/queue", nil)
		if principal {
			r = r.WithContext(auth.WithPrincipal(r.Context(), auth.Principal{Rights: []string{auth.RightLibraryManage}}))
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	w := request(true)
	if w.Code != http.StatusOK {
		t.Fatalf("queue = %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "secret-watch") {
		t.Fatalf("queue leaked a watch path: %s", w.Body.String())
	}
	page := decodeQueuePage(t, w.Body.Bytes())
	if len(page.Handoffs) != 1 {
		t.Fatalf("handoffs = %+v, want one projection", page.Handoffs)
	}
	got := page.Handoffs[0]
	if got.State != "handed_off" || got.DownstreamState != "unknown" || got.ClientID != "hole" || got.Kind != "magnet" || got.ObjectCount != 1 {
		t.Fatalf("projection = %+v", got)
	}
	if denied := request(false); denied.Code == http.StatusOK {
		t.Fatalf("anonymous queue answered handoffs: %s", denied.Body.String())
	}
}
