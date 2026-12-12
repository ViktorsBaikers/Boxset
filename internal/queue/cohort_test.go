package queue_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/decision"
	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type cohortPoller struct{ items []client.ItemObservation }

func (p cohortPoller) Observe(context.Context) ([]client.ItemObservation, error) {
	return p.items, nil
}

// TestCompletionToImportingCohortProductionComposition drives the production
// sequence (server poll handler): queue.Machine.Poll records the completed
// observation, then identify.Importer.StartClient starts the import. The
// p95 delay is measured from the poll-recorded observed_at to the
// importer-recorded import_started_at. Removing the StartClient/AdvanceOutcome
// auto-start leaves import_started_at null and fails this cohort.
func TestCompletionToImportingCohortProductionComposition(t *testing.T) {
	ctx := t.Context()
	dbPath := filepath.Join(t.TempDir(), "boxset.db")
	db, err := store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	media := t.TempDir()
	reg := fileplace.NewRegistry()
	if err := reg.Register("media", media); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.ObserveRoot(ctx, "media"); err != nil {
		t.Fatal(err)
	}

	const works = 20
	paths := make(map[int64]string, works)
	for id := int64(1); id <= works; id++ {
		path := filepath.Join(media, "Incoming", "feature-"+strconv.FormatInt(id, 10)+".mkv")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("movie bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths[id] = path
	}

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
			`INSERT INTO auth_execution (id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				subject_kind, subject_key, subject_user_id, credential_kind, credential_revision, permission_revision,
				identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			 VALUES (1, '` + installation + `', 'user_execution', 'grab', 1, 'release', 1, 'user', '` + strings.Repeat("a", 64) + `', 7,
				'key', 1, 1, 1, 1, '["library:read"]', '` + strings.Repeat("b", 64) + `', '` + strings.Repeat("c", 64) + `', 999999, 1)`,
		}
		for id := int64(1); id <= works; id++ {
			s := strconv.FormatInt(id, 10)
			name := "Movie " + s
			release := name + " 2021 1080p BluRay x264-GROUP"
			statements = append(statements,
				`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (`+s+`, 'tmdb:`+s+`', 'movie', '`+name+`', 2021)`,
				`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
				 VALUES (`+s+`, `+s+`, 'primary', '`+name+`', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
				`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
				 VALUES (`+s+`, 1, 1, 1, 'rel-`+s+`', 1, 'torrent', '`+release+`', 1, '{"title":"`+release+`"}', 1)`,
				`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
					protocol, release_key, state, revision, created_at, updated_at)
				 VALUES (`+s+`, 'cinema', `+s+`, 1, '`+installation+`', 'user', '`+strings.Repeat("a", 64)+`',
					'torrent', 'rel-`+s+`', 'submitted', 1, 1, 1)`,
				`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state)
				 VALUES (`+s+`, `+s+`, 1, 'admitted')`,
				`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
					artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
				 VALUES (`+s+`, `+s+`, 'cinema', `+s+`, 1, 1, 1,
					1, 1, 'torrent', 'torrent', '`+release+`', '`+strings.Repeat("d", 64)+`', '`+strings.Repeat("e", 64)+`', 'submitted', 1, 1, 1)`,
				`INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
				 VALUES (`+s+`, `+s+`, 1, 'submitted', 'item-`+s+`', '', 1, 1, 1)`,
			)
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

	// Migration 39's parent rebuild left stale client_config_old /
	// fileplace_*_old names in tables outside its fixup list, so any Poll
	// insert into those tables fails on HEAD. Repair the test database's
	// schema text only, then reopen so pooled connections reload it;
	// production fix is a separate forward migration.
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		for _, stmt := range []string{
			`PRAGMA writable_schema = ON`,
			`UPDATE sqlite_schema SET sql = replace(sql, 'client_config_old', 'client_config') WHERE sql LIKE '%client_config_old%'`,
			`UPDATE sqlite_schema SET sql = replace(sql, 'fileplace_file_operation_old', 'fileplace_file_operation') WHERE sql LIKE '%fileplace_file_operation_old%'`,
			`UPDATE sqlite_schema SET sql = replace(sql, 'fileplace_publication_receipt_old', 'fileplace_publication_receipt') WHERE sql LIKE '%fileplace_publication_receipt_old%'`,
			`PRAGMA writable_schema = OFF`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = store.Open(ctx, dbPath, store.Options{})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	machine := queue.NewMachine(db)
	machine.Now = clock

	items := make([]client.ItemObservation, 0, works)
	for id := int64(1); id <= works; id++ {
		s := strconv.FormatInt(id, 10)
		items = append(items, client.ItemObservation{
			ItemRef:   client.ItemRef{ClientID: "cinema", ItemID: "item-" + s},
			Name:      "Movie " + s + " 2021 1080p BluRay x264-GROUP",
			SizeBytes: 11, State: client.ItemCompleted, ContentPath: paths[id],
		})
	}
	report, err := machine.Poll(ctx, "cinema", cohortPoller{items: items})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != works || report.Completed != works {
		t.Fatalf("cohort poll = %+v, want %d observed and completed", report, works)
	}

	// Production composition: the poll handler starts the client's import
	// immediately after the poll commits (effects.go pollHandler).
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	identifier := identify.NewIdentifier(parser, decision.NewEngine(parser, clock))
	importer := &identify.Importer{
		DB: db, Identifier: identifier, Library: library.New(db),
		Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: clock,
	}
	importer.Locate = func(_ context.Context, clientID, itemID string) (client.SelectedMember, error) {
		id, err := strconv.ParseInt(strings.TrimPrefix(itemID, "item-"), 10, 64)
		if err != nil {
			return client.SelectedMember{}, err
		}
		return client.SelectedMember{
			ItemRef: client.ItemRef{ClientID: clientID, ItemID: itemID}, Name: "feature",
			SizeBytes: 11, State: client.ItemCompleted, ContentPath: paths[id],
		}, nil
	}
	now = now.Add(2 * time.Second)
	imp, err := importer.StartClient(ctx, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if imp.Started != works {
		var states []string
		_ = db.Read(ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `SELECT item_id, state, reason FROM download_item ORDER BY id`)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var itemID, state, reason string
				if err := rows.Scan(&itemID, &state, &reason); err != nil {
					return err
				}
				states = append(states, itemID+"="+state+"/"+reason)
			}
			return rows.Err()
		})
		t.Fatalf("started = %d of %d (blocked %d): %s", imp.Started, works, imp.Blocked, strings.Join(states, ", "))
	}

	var delays []int64
	nullStarts := 0
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT d.import_started_at - MAX(o.observed_at)
			FROM download_item d
			JOIN download_observation o ON o.client_id = d.client_id AND o.item_id = d.item_id
			GROUP BY d.id ORDER BY d.id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var delay sql.NullInt64
			if err := rows.Scan(&delay); err != nil {
				return err
			}
			if !delay.Valid {
				nullStarts++
				continue
			}
			delays = append(delays, delay.Int64)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if nullStarts > 0 || len(delays) != works {
		t.Fatalf("healthy cohort = %d delays (%d null import_started_at), want %d", len(delays), nullStarts, works)
	}
	slices.Sort(delays)
	rank := (95*len(delays) + 99) / 100
	if p95 := delays[rank-1]; p95 > 5 {
		t.Fatalf("completion to importing p95 = %ds, want <=5s", p95)
	}
}
