package identify

import (
	"context"
	"database/sql"
	"errors"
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
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/parse"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func newIdentifier(t *testing.T) *Identifier {
	t.Helper()
	parser, err := parse.NewParser(parse.Options{})
	if err != nil {
		t.Fatal(err)
	}
	return NewIdentifier(parser, decision.NewEngine(parser, func() time.Time { return time.Unix(1000, 0) }))
}

// TestIdentify proves the labelled corpus resolves through the actual evidence
// matrix: unique generic and numbered positives accept; orphan, wrong-client,
// conflicting, two-feature and multiple-feature inputs stay reviewable with
// their own reason; samples, trailers and extras are explicit non-media.
func TestIdentify(t *testing.T) {
	identifier := newIdentifier(t)
	cases := readCases(t)
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			input := Input{
				SelectedWorkID: 1, SelectionRevision: 1, TitleID: c.Title, SlotID: c.Slot,
				Ordinal: 1, MemberCount: c.Members, ClientID: c.Client,
				ObservationClientID: c.ObservationClient, CompletedObservations: c.Completed,
				MaterialCount: c.Materials, ReleaseName: c.Release, Filename: c.Filename,
				ContentPath: "/media/" + c.Filename, SizeBytes: 24, ExecutionID: 1,
				TargetSetID: c.TargetSet, TargetSetRevision: c.TargetRevision,
				CurrentTargetSetID: c.CurrentTargetSet, CurrentTargetRevision: c.CurrentRevision,
			}
			result := identifier.Assess(context.Background(), input, ProbeResult{Reason: CodeProbeUnadmitted})
			if result.Outcome != c.Expect || result.Code != c.ExpectCode {
				t.Fatalf("outcome = %s/%s, want %s/%s", result.Outcome, result.Code, c.Expect, c.ExpectCode)
			}
			if result.Outcome == OutcomeAccepted && result.Binding.EvidenceSHA256 == "" {
				t.Fatal("accepted binding has no evidence digest")
			}
			if result.Outcome == OutcomeNonMedia && result.Binding.EvidenceSHA256 == "" {
				t.Fatal("non-media decision has no evidence identity")
			}
		})
	}
}

func newImportFixture(t *testing.T) (*store.DB, *fileplace.Registry, string) {
	t.Helper()
	ctx := t.Context()
	db, err := store.Open(ctx, filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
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
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return db, reg, media
}

// seedImportWork inserts one complete movie work, its release, intent,
// submission, observation and pending queue outcome.
func seedImportWork(t *testing.T, db *store.DB, workID int64, withObservation bool) {
	t.Helper()
	ctx := t.Context()
	if err := db.Write(ctx, func(tx *sql.Tx) error {
		name := "Movie " + strconv.FormatInt(workID, 10)
		release := name + " 2021 1080p BluRay x264-GROUP"
		statements := []string{
			`INSERT INTO title (id, metadata_id, kind, name, year) VALUES (` + strconv.FormatInt(workID, 10) + `, 'tmdb:` + strconv.FormatInt(workID, 10) + `', 'movie', '` + name + `', 2021)`,
			`INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language, media_state, size_bytes)
			 VALUES (` + strconv.FormatInt(workID, 10) + `, ` + strconv.FormatInt(workID, 10) + `, 'primary', '` + name + `', 'HD-1080p', 1, 'local', 1, 'en', 'en', 'missing', NULL)`,
			`INSERT INTO release_cache (id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
			 VALUES (` + strconv.FormatInt(workID, 10) + `, 1, 1, 1, 'rel-` + strconv.FormatInt(workID, 10) + `', 1, 'torrent', '` + release + `', 1, '{"title":"` + release + `"}', 1)`,
			`INSERT INTO selected_work (id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key,
				protocol, release_key, state, revision, created_at, updated_at)
			 VALUES (` + strconv.FormatInt(workID, 10) + `, 'cinema', ` + strconv.FormatInt(workID, 10) + `, 1,
				(SELECT install_id FROM installation WHERE id = 1), 'user', '` + strings.Repeat("a", 64) + `',
				'torrent', 'rel-` + strconv.FormatInt(workID, 10) + `', 'submitted', 1, 1, 1)`,
			`INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state)
			 VALUES (` + strconv.FormatInt(workID, 10) + `, ` + strconv.FormatInt(workID, 10) + `, 1, 'admitted')`,
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (` + strconv.FormatInt(workID, 10) + `, ` + strconv.FormatInt(workID, 10) + `, 'cinema', ` + strconv.FormatInt(workID, 10) + `, 1, 1, 1,
				1, 1, 'torrent', 'torrent', '` + release + `', '` + strings.Repeat("d", 64) + `', '` + strings.Repeat("e", 64) + `', 'submitted', 1, 1, 1)`,
			`INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
			 VALUES (` + strconv.FormatInt(workID, 10) + `, ` + strconv.FormatInt(workID, 10) + `, 1, 'submitted', 'item-` + strconv.FormatInt(workID, 10) + `', '', 1, 1, 1)`,
			`INSERT INTO download_item (client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason,
				completed_at, import_started_at, revision, created_at, updated_at)
			 VALUES ('cinema', ` + strconv.FormatInt(workID, 10) + `, 'item-` + strconv.FormatInt(workID, 10) + `', 'torrent', '` + release + `', 24,
				'import_pending', 'completed', 1000, NULL, 1, 1000, 1000)`,
			`INSERT INTO download_observation (client_id, item_id, generation, sequence, state, reason, observed_at)
			 VALUES ('cinema', 'item-` + strconv.FormatInt(workID, 10) + `', 0, ` + strconv.FormatInt(workID, 10) + `, 'completed', '', 1000)`,
		}
		if withObservation {
			statements = append(statements, `INSERT INTO grab_observation (id, submission_id, ordinal, item_id, name, size_bytes, state, observed_at)
				VALUES (`+strconv.FormatInt(workID, 10)+`, `+strconv.FormatInt(workID, 10)+`, 0, 'item-`+strconv.FormatInt(workID, 10)+`', 'feature', 24, 'completed', 1000)`)
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return err
			}
		}
		return queue.EnsureOutcomes(ctx, tx, workID, 1000)
	}); err != nil {
		t.Fatal(err)
	}
}

// TestMemberAdmission proves one accepted decision records its own immutable
// admission row and a later review records its own, without mutating the
// selected member or a different member's cause.
func TestMemberAdmission(t *testing.T) {
	db, _, _ := newImportFixture(t)
	seedImportWork(t, db, 1, true)
	input := Input{SelectedWorkID: 1, SelectionRevision: 1, TitleID: 1, SlotID: 1, Ordinal: 1,
		MemberCount: 1, ObservationID: 1, ExecutionID: 1, ReleaseName: "Movie 1 2021 1080p BluRay", Filename: "movies.mp4"}
	accepted := Result{Outcome: OutcomeAccepted, Code: CodeUniqueContext, Binding: input.Binding()}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		return recordAdmission(t.Context(), tx, 1, 1, 1, accepted, 1000)
	}); err != nil {
		t.Fatal(err)
	}
	var decisionValue, reason, digest string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT decision, reason, evidence_sha256 FROM member_admission
			WHERE selected_work_id = 1 AND slot_id = 1`).Scan(&decisionValue, &reason, &digest)
	}); err != nil {
		t.Fatal(err)
	}
	if decisionValue != "admitted" || reason != CodeUniqueContext || digest != accepted.Binding.EvidenceSHA256 {
		t.Fatalf("admission = %s/%s/%s", decisionValue, reason, digest)
	}
	reviewed := Result{Outcome: OutcomeReview, Code: CodeOrphan, Binding: input.Binding()}
	refused := db.Write(t.Context(), func(tx *sql.Tx) error {
		return recordAdmission(t.Context(), tx, 1, 1, 1, reviewed, 1001)
	})
	if !errors.Is(refused, errAdmissionFinal) {
		t.Fatalf("second write on an admitted member = %v, want refusal", refused)
	}
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(t.Context(), `SELECT decision, reason FROM member_admission
			WHERE selected_work_id = 1 AND slot_id = 1`).Scan(&decisionValue, &reason); err != nil {
			return err
		}
		var memberState string
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM selected_member
			WHERE selected_work_id = 1 AND slot_id = 1`).Scan(&memberState); err != nil {
			return err
		}
		if memberState != "admitted" {
			t.Fatalf("selected member mutated to %q", memberState)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if decisionValue != "admitted" || reason != CodeUniqueContext {
		t.Fatalf("admitted admission changed to %s/%s", decisionValue, reason)
	}
}

// nearestRankP95 sorts the samples and picks ceil(0.95*n). A single slow tail
// above the rank never decides the percentile; a value at the rank does.
func nearestRankP95(delays []int64) int64 {
	if len(delays) == 0 {
		return 0
	}
	sorted := slices.Clone(delays)
	slices.Sort(sorted)
	rank := (95*len(sorted) + 99) / 100
	return sorted[rank-1]
}

func TestNearestRankP95Discriminates(t *testing.T) {
	zeros := make([]int64, 18)
	passing := append(append([]int64{5}, zeros...), 100)
	if got := nearestRankP95(passing); got != 5 {
		t.Fatalf("p95 = %d, want 5 (the slow tail is above the rank)", got)
	}
	failing := append(append([]int64{6}, zeros...), 100)
	if got := nearestRankP95(failing); got != 6 {
		t.Fatalf("p95 = %d, want 6", got)
	}
	if got := nearestRankP95([]int64{7}); got != 7 {
		t.Fatalf("single sample p95 = %d, want 7", got)
	}
}

// TestCompletionToImportingCohort drives the direct completion→Identify→Place
// path over a finite healthy cohort. The poll handler starts that path in the
// observation pass; this cohort keeps its own p95 arithmetic over the durable
// Importing instant and the observed completion instants. A member whose source
// is outside the media root is a separate unhealthy cause, never a healthy
// sample.
func TestCompletionToImportingCohort(t *testing.T) {
	db, reg, media := newImportFixture(t)
	ctx := t.Context()
	const works = 20
	paths := make(map[int64]string, works)
	for id := int64(1); id <= works; id++ {
		seedImportWork(t, db, id, false)
		path := filepath.Join(media, "Incoming", "feature-"+strconv.FormatInt(id, 10)+".mkv")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("movie bytes"), 0o644); err != nil {
			t.Fatal(err)
		}
		paths[id] = path
	}
	lib := library.New(db)
	placer := fileplace.NewPlacer(reg, db)
	identifier := newIdentifier(t)
	importer := &Importer{DB: db, Identifier: identifier, Library: lib, Roots: reg, Placer: placer,
		Now: func() time.Time { return time.Unix(1002, 0) }}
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
	report, err := importer.StartClient(ctx, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if report.Placed != works {
		var states []string
		_ = db.Read(ctx, func(tx *sql.Tx) error {
			rows, err := tx.QueryContext(ctx, `SELECT item_id, state, reason FROM download_item ORDER BY id`)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var id, state, reason string
				if err := rows.Scan(&id, &state, &reason); err != nil {
					return err
				}
				states = append(states, id+"="+state+"/"+reason)
			}
			return rows.Err()
		})
		t.Fatalf("placed = %d of %d (blocked %d): %s", report.Placed, works, report.Blocked, strings.Join(states, ", "))
	}
	var delays []int64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT d.import_started_at - o.observed_at
			FROM download_item d JOIN download_observation o
				ON o.client_id = d.client_id AND o.item_id = d.item_id
			WHERE d.import_started_at IS NOT NULL AND o.state = 'completed' ORDER BY d.id`)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var delay int64
			if err := rows.Scan(&delay); err != nil {
				return err
			}
			delays = append(delays, delay)
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	if len(delays) != works {
		t.Fatalf("healthy cohort = %d, want %d", len(delays), works)
	}
	// Wiring/placement only: this cohort uses authored clocks (Importer.Now
	// fixed above), so its p95 asserts the import starts and stamps, not
	// real elapsed time. Production timing is carried by the production
	// composition cohort (queue cohort test, AC-010).
	if p95 := nearestRankP95(delays); p95 > 5 {
		t.Fatalf("completion to importing p95 = %ds, want <=5s", p95)
	}
	// A real physical effect followed: each destination exists and the queue
	// outcome records its verified placement.
	var imported int
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_outcome WHERE state = 'imported'`).Scan(&imported)
	}); err != nil {
		t.Fatal(err)
	}
	if imported != works {
		t.Fatalf("imported outcomes = %d, want %d", imported, works)
	}
}

func importPathFixture(t *testing.T) (*store.DB, *fileplace.Registry, string, string) {
	t.Helper()
	db, reg, media := newImportFixture(t)
	seedImportWork(t, db, 1, false)
	path := filepath.Join(media, "Incoming", "feature.mkv")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("movie bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	return db, reg, media, path
}

func locateAt(path string) LocateFunc {
	return func(_ context.Context, clientID, itemID string) (client.SelectedMember, error) {
		return client.SelectedMember{
			ItemRef: client.ItemRef{ClientID: clientID, ItemID: itemID}, Name: "feature",
			SizeBytes: 11, State: client.ItemCompleted, ContentPath: path,
		}, nil
	}
}

func TestRestartImportsPending(t *testing.T) {
	db, reg, _, path := importPathFixture(t)
	importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
		Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
	importer.Locate = locateAt(path)
	// No poll observed a fresh completion: the row is exactly the import_pending
	// state a crash leaves behind, and a fresh pass must resume it.
	report, err := importer.StartClient(t.Context(), "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if report.Placed != 1 || report.Blocked != 0 {
		t.Fatalf("restart report = %+v, want one placed", report)
	}
	var state string
	var started sql.NullInt64
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state, import_started_at FROM download_item WHERE item_id = 'item-1'`).
			Scan(&state, &started)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "imported" || !started.Valid {
		t.Fatalf("restarted item = %q start %+v", state, started)
	}
}

func seedTargetFence(t *testing.T, db *store.DB, workID, slotID, acceptedTarget, currentTarget, acceptedFence, currentFence int64) {
	t.Helper()
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		digest := strings.Repeat("a", 64)
		targets := map[int64]bool{acceptedTarget: true, currentTarget: true}
		for set := range targets {
			if set == 0 {
				continue
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_target_set
				(id, revision, count, encoded_bytes, sha256, state) VALUES (?, 1, 1, 1, ?, 'sealed')`,
				set, digest); err != nil {
				return err
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_target
				(id, target_set_id, target_set_revision, ordinal, title_id, slot_id) VALUES (?, ?, 1, 0, 1, ?)`,
				set, set, slotID); err != nil {
				return err
			}
		}
		fences := map[int64]bool{acceptedFence: true, currentFence: true}
		for set := range fences {
			if set == 0 {
				continue
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_fence_set
				(id, revision, count, encoded_bytes, sha256, state) VALUES (?, 1, 2, 1, ?, 'sealed')`,
				set, digest); err != nil {
				return err
			}
		}
		for _, set := range []int64{acceptedFence, currentFence} {
			if set == 0 {
				continue
			}
			if set == acceptedFence {
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_fence_entry
					(id, fence_set_id, fence_set_revision, ordinal, resource_kind, local_id, expected_revision)
					VALUES (?, ?, 1, 0, 'selection', ?, 1)`, set*10, set, workID); err != nil {
					return err
				}
			}
			if set == currentFence {
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_fence_entry
					(id, fence_set_id, fence_set_revision, ordinal, resource_kind, local_id, expected_revision)
					VALUES (?, ?, 1, 1, 'slot', ?, 1)`, set*10+1, set, slotID); err != nil {
					return err
				}
			}
		}
		if acceptedTarget != 0 && acceptedFence != 0 {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO library_target_fence
				(target_id, target_set_id, target_set_revision, fence_set_id, fence_set_revision)
				VALUES (?, ?, 1, ?, 1)`, acceptedTarget, acceptedTarget, acceptedFence); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestStaleTargetAndFence(t *testing.T) {
	t.Run("changed target set stays reviewable", func(t *testing.T) {
		db, reg, _, path := importPathFixture(t)
		seedTargetFence(t, db, 1, 1, 3, 4, 10, 11)
		importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
			Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
		importer.Locate = locateAt(path)
		report, err := importer.StartClient(t.Context(), "cinema")
		if err != nil {
			t.Fatal(err)
		}
		if report.Blocked != 1 {
			t.Fatalf("report = %+v, want one blocked", report)
		}
		assertBlockedReason(t, db, "target_stale")
	})

	t.Run("changed fence set stays reviewable", func(t *testing.T) {
		db, reg, _, path := importPathFixture(t)
		seedTargetFence(t, db, 1, 1, 3, 3, 10, 11)
		importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
			Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
		importer.Locate = locateAt(path)
		report, err := importer.StartClient(t.Context(), "cinema")
		if err != nil {
			t.Fatal(err)
		}
		if report.Blocked != 1 {
			t.Fatalf("report = %+v, want one blocked", report)
		}
		assertBlockedReason(t, db, "fence_conflict")
	})
}

func assertBlockedReason(t *testing.T, db *store.DB, want string) {
	t.Helper()
	var state, reason string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state, reason FROM download_item WHERE item_id = 'item-1'`).
			Scan(&state, &reason)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "import_blocked" || reason != want {
		t.Fatalf("blocked item = %q/%q, want import_blocked/%s", state, reason, want)
	}
}

func TestSourcePathValidation(t *testing.T) {
	t.Run("relative content path is refused", func(t *testing.T) {
		db, reg, _, _ := importPathFixture(t)
		importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
			Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
		importer.Locate = locateAt("Incoming/feature.mkv")
		if _, err := importer.StartClient(t.Context(), "cinema"); err != nil {
			t.Fatal(err)
		}
		assertBlockedReason(t, db, "source_not_rooted")
	})

	t.Run("out-of-root content path is refused", func(t *testing.T) {
		db, reg, _, _ := importPathFixture(t)
		importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
			Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
		importer.Locate = locateAt(filepath.Join(t.TempDir(), "outside.mkv"))
		if _, err := importer.StartClient(t.Context(), "cinema"); err != nil {
			t.Fatal(err)
		}
		assertBlockedReason(t, db, "source_outside_root")
	})

	t.Run("symlinked content path is refused", func(t *testing.T) {
		db, reg, media, _ := importPathFixture(t)
		outside := filepath.Join(t.TempDir(), "outside.mkv")
		if err := os.WriteFile(outside, []byte("outside"), 0o644); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(media, "linked.mkv")
		if err := os.Symlink(outside, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
			Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
		importer.Locate = locateAt(link)
		if _, err := importer.StartClient(t.Context(), "cinema"); err != nil {
			t.Fatal(err)
		}
		assertBlockedReason(t, db, "source_symlink")
	})

	t.Run("material directory scan is capped", func(t *testing.T) {
		root := t.TempDir()
		directory := filepath.Join(root, "download")
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
		for i := 0; i <= maxMaterialEntries; i++ {
			if err := os.WriteFile(filepath.Join(directory, "feature-"+strconv.Itoa(i)+".mkv"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		_, complete, _ := enumerateRooted(root, "download")
		if complete {
			t.Fatalf("over-bound walk reported complete, want incomplete")
		}
	})
}

func TestProbeProvenance(t *testing.T) {
	identifier := newIdentifier(t)
	input := Input{
		SelectedWorkID: 1, SelectionRevision: 1, TitleID: 1, SlotID: 1, Ordinal: 1,
		MemberCount: 1, ClientID: "cinema", ObservationClientID: "cinema", CompletedObservations: 1,
		MaterialCount: 1, ReleaseName: "Dune 2021 1080p BluRay x264-GROUP", Filename: "movies.mp4",
		ContentPath: "/media/movies.mp4", SizeBytes: 24, ExecutionID: 1,
	}
	probe := ProbeResult{Admitted: true, Fields: TechnicalFields{
		Container: "mov,mp4", Codec: "h264", Width: 1920, Height: 1080, Duration: "12.5",
	}}
	result := identifier.Assess(t.Context(), input, probe)
	if result.Outcome != OutcomeAccepted {
		t.Fatalf("outcome = %s/%s", result.Outcome, result.Code)
	}
	if result.Facts.Provenance["quality"] != "release_name" ||
		result.Facts.Provenance["codec"] != "probe" ||
		result.Facts.Provenance["container"] != "probe" ||
		result.Facts.Provenance["resolution"] != "probe" {
		t.Fatalf("provenance = %+v", result.Facts.Provenance)
	}
}

// TestBlockedCompletionNamesCause proves an unavailable source does not enter
// the healthy cohort and records its own blocking reason.
func TestBlockedCompletionNamesCause(t *testing.T) {
	db, reg, _ := newImportFixture(t)
	ctx := t.Context()
	seedImportWork(t, db, 1, false)
	importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
		Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
	importer.Locate = func(_ context.Context, clientID, itemID string) (client.SelectedMember, error) {
		return client.SelectedMember{ItemRef: client.ItemRef{ClientID: clientID, ItemID: itemID},
			Name: "feature", SizeBytes: 11, State: client.ItemCompleted,
			ContentPath: filepath.Join(t.TempDir(), "outside.mkv")}, nil
	}
	report, err := importer.StartClient(ctx, "cinema")
	if err != nil {
		t.Fatal(err)
	}
	if report.Started != 0 || report.Blocked != 1 {
		t.Fatalf("report = %+v, want one blocked and no start", report)
	}
	var state, reason string
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT state, reason FROM download_item WHERE item_id = 'item-1'`).Scan(&state, &reason)
	}); err != nil {
		t.Fatal(err)
	}
	if state != "import_blocked" || reason != "source_outside_root" {
		t.Fatalf("unhealthy completion = %q/%q", state, reason)
	}
	var started sql.NullInt64
	if err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT import_started_at FROM download_item WHERE item_id = 'item-1'`).Scan(&started)
	}); err != nil {
		t.Fatal(err)
	}
	if started.Valid {
		t.Fatal("unhealthy member recorded an import start")
	}
}

// TestNativeReadinessConsumer proves the actual importer admits only a
// complete rooted final folder: a finished folder holding one media file
// imports, while a partial sibling, a symlink or a still-downloading
// observation admits nothing and names its own blocker.
func TestNativeReadinessConsumer(t *testing.T) {
	run := func(t *testing.T, files map[string]string, link bool, state client.ItemState) (ImportReport, *store.DB) {
		t.Helper()
		db, reg, media := newImportFixture(t)
		seedImportWork(t, db, 1, false)
		dir := filepath.Join(media, "Done")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if link && os.Symlink(filepath.Join(dir, "feature.mkv"), filepath.Join(dir, "linked.mkv")) != nil {
			t.Skip("symlinks unavailable")
		}
		importer := &Importer{DB: db, Identifier: newIdentifier(t), Library: library.New(db),
			Roots: reg, Placer: fileplace.NewPlacer(reg, db), Now: func() time.Time { return time.Unix(1002, 0) }}
		importer.Locate = func(_ context.Context, clientID, itemID string) (client.SelectedMember, error) {
			return client.SelectedMember{ItemRef: client.ItemRef{ClientID: clientID, ItemID: itemID},
				Name: "Done", SizeBytes: 11, State: state, ContentPath: dir}, nil
		}
		report, err := importer.StartClient(t.Context(), "cinema")
		if err != nil {
			t.Fatal(err)
		}
		return report, db
	}
	t.Run("complete folder imports", func(t *testing.T) {
		report, _ := run(t, map[string]string{"feature.mkv": "movie bytes"}, false, client.ItemCompleted)
		if report.Placed != 1 || report.Blocked != 0 {
			t.Fatalf("report = %+v, want one placed", report)
		}
	})
	t.Run("partial sibling admits nothing", func(t *testing.T) {
		report, db := run(t, map[string]string{"feature.mkv": "movie bytes", "feature.mkv.part": "x"}, false, client.ItemCompleted)
		if report.Placed != 0 || report.Blocked != 1 {
			t.Fatalf("report = %+v, want one blocked", report)
		}
		assertBlockedReason(t, db, "incomplete_output")
	})
	t.Run("symlink member admits nothing", func(t *testing.T) {
		report, db := run(t, map[string]string{"feature.mkv": "movie bytes"}, true, client.ItemCompleted)
		if report.Placed != 0 || report.Blocked != 1 {
			t.Fatalf("report = %+v, want one blocked", report)
		}
		assertBlockedReason(t, db, "unsafe_symlink")
	})
	t.Run("still downloading admits nothing", func(t *testing.T) {
		report, _ := run(t, map[string]string{"feature.mkv": "movie bytes"}, false, client.ItemDownloading)
		if report.Placed != 0 || report.Blocked != 1 {
			t.Fatalf("report = %+v, want one blocked", report)
		}
	})
}
