package server

import (
	"database/sql"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// seedAnimeSelectionWork inserts one selected work with three admitted
// members (slots 1-3) through the real schema, mirroring the queue
// completion fixture. The cour's other five wanted slots (4-8) are not
// members of this work and are never touched.
func seedAnimeSelectionWork(t *testing.T, db *store.DB) {
	t.Helper()
	ctx := t.Context()
	var installation string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		statements := []string{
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
			 VALUES (1, 1, 'movie', 'Dune', 'complete', 1, 1, '', 1)`,
			`INSERT INTO release_artifact (id, kind, sha256, infohash_v1, infohash_v2, size_bytes, expires_at, staging, locator, decoded_length, created_at)
			 VALUES (1, 'torrent', NULL, NULL, NULL, NULL, NULL, 'unknown', '', NULL, 1)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (1, 1, 1, 1, 'rel-1', 1, 'torrent', 'Dune 2021 1080p', 1,
				'{"title":"Dune 2021 1080p","protocol":"torrent"}', 1)`,
			`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Dune')`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (1, 1, 'primary', 'Dune', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (2, 1, 'alternate', 'Dune', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (3, 1, 'third', 'Dune', 'any', 0, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (1, 'cinema', 1, 1, '` + installation + `', 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-1', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 1, 1, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 2, 2, 'admitted')`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (1, 3, 3, 'admitted')`,
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (1, 1, 'cinema', 1, 1, 1, 1, 1, 1, 'torrent', 'torrent', 'Dune 2021 1080p',
				'` + strings.Repeat("d", 64) + `', '` + strings.Repeat("e", 64) + `', 'submitted', 1, 1, 1)`,
			`INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
			 VALUES (1, 1, 1, 'submitted', 'item-1', '', 1, 1, 1)`,
			`INSERT INTO fileplace_file_operation
				(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
				VALUES (1, 1, 'import', 'committed', 1, 'media', 'in/one.mkv', 'media', 'Movies/Dune (2021)/one.mkv', 1, 1)`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func animeSelectionFinishSlot(t *testing.T, db *store.DB, slotID int64, imported bool) {
	t.Helper()
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		if err := queue.EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		if imported {
			op := int64(1)
			if _, err := queue.AdvanceOutcome(ctx, tx, 1, slotID, queue.OutcomeImporting, "", queue.Placement{}, 110); err != nil {
				return err
			}
			_, err := queue.AdvanceOutcome(ctx, tx, 1, slotID, queue.OutcomeImported, "imported",
				queue.Placement{OperationID: &op, EvidenceSHA256: strings.Repeat("a", 64), CheckState: "verified"}, 120)
			return err
		}
		_, err := queue.AdvanceOutcome(ctx, tx, 1, slotID, queue.OutcomeIgnored, "non_media", queue.Placement{}, 120)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAnimeSelectedCompletion(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	seedAnimeSelectionWork(t, db)
	wanted := []int64{1, 2, 3, 4, 5, 6, 7, 8}
	req := queue.CompletionRequest{WorkID: 1, ExecutionID: 1, Now: 200}

	// Slot 3 still pending: not terminal, work stays uncompleted, and the
	// pending slot stays actionable alongside the five unselected Wanted.
	animeSelectionFinishSlot(t, db, 1, true)
	animeSelectionFinishSlot(t, db, 2, true)
	var pending AnimeSelectionCompletion
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		pending, err = CompleteAnimeSelection(ctx, tx, req, wanted)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if pending.Selection.Complete || pending.Committed || !slices.Contains(pending.Selection.Actionable, 3) {
		t.Fatalf("pending selection = %+v, want actionable incomplete", pending)
	}

	animeSelectionFinishSlot(t, db, 3, false)
	var done AnimeSelectionCompletion
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		done, err = CompleteAnimeSelection(ctx, tx, req, wanted)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !done.Selection.Complete || !done.Committed || !done.Completion.Completed {
		t.Fatalf("completed selection = %+v, want terminal commit", done)
	}
	if !slices.Equal(done.Selection.RemainingWanted, []int64{4, 5, 6, 7, 8}) {
		t.Fatalf("remainingWanted = %v, want unselected five", done.Selection.RemainingWanted)
	}

	// Repeat poll is idempotent: already complete, same outcome, no reopen.
	var again AnimeSelectionCompletion
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		again, err = CompleteAnimeSelection(ctx, tx, req, wanted)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !again.Completion.AlreadyComplete || !again.Selection.Complete {
		t.Fatalf("repeat = %+v, want already-complete terminal", again)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	// Restart: receipts survive reopen and recompute the same terminal
	// outcome; the five unselected slots stay Wanted.
	db, err = store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var reopened AnimeSelectionCompletion
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		reopened, err = ClassifyAnimeSelection(ctx, tx, 1, wanted)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if !reopened.Selection.Complete || !slices.Equal(reopened.Selection.RemainingWanted, []int64{4, 5, 6, 7, 8}) {
		t.Fatalf("reopened = %+v, want same terminal outcome", reopened)
	}
}
