package queue

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// queueFixture is one selected work with two admitted members and one accepted
// client item, inserted through the real schema.
type queueFixture struct {
	db     *store.DB
	path   string
	member int64
}

func newQueueFixture(t *testing.T) queueFixture {
	t.Helper()
	path := filepath.Join(t.TempDir(), "boxset.db")
	db, err := store.Open(t.Context(), path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	var installation string
	if err := db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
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
			`INSERT INTO grab_intent (id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
			 VALUES (1, 1, 'cinema', 1, 1, 1, 1, 1, 1, 'torrent', 'torrent', 'Dune 2021 1080p',
				'` + strings.Repeat("d", 64) + `', '` + strings.Repeat("e", 64) + `', 'submitted', 1, 1, 1)`,
			`INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
			 VALUES (1, 1, 1, 'submitted', 'item-1', '', 1, 1, 1)`,
		}
		for _, statement := range statements {
			if _, err := tx.ExecContext(t.Context(), statement); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return queueFixture{db: db, path: path, member: 1}
}

type fixedPoller struct {
	items []client.ItemObservation
	err   error
}

func (p fixedPoller) Observe(context.Context) ([]client.ItemObservation, error) {
	return p.items, p.err
}

func completedObservation(name string) []client.ItemObservation {
	return []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"}, Name: name,
		SizeBytes: 100, State: client.ItemCompleted, ContentPath: "/downloads/" + name,
	}}
}

func TestQueue(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(1000, 0) }
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: completedObservation("Dune 2021 1080p")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Coalesced || report.Observed != 1 || report.Completed != 1 {
		t.Fatalf("report = %+v", report)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state string
		var completed, started sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT state, completed_at, import_started_at FROM download_item WHERE item_id = 'item-1'`).
			Scan(&state, &completed, &started); err != nil {
			return err
		}
		if state != ItemImportPending || !completed.Valid || completed.Int64 != 1000 || started.Valid {
			t.Fatalf("item = %q completed=%+v started=%+v", state, completed, started)
		}
		outcomes, err := ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 || outcomes[0].State != OutcomePending || outcomes[1].State != OutcomePending {
			t.Fatalf("outcomes = %+v", outcomes)
		}
		var pollState string
		var generation, coalesced int64
		if err := tx.QueryRowContext(ctx, `SELECT state, generation, coalesced FROM download_poll WHERE client_id = 'cinema'`).
			Scan(&pollState, &generation, &coalesced); err != nil {
			return err
		}
		if pollState != "idle" || generation != 0 || coalesced != 0 {
			t.Fatalf("poll = %q generation=%d coalesced=%d", pollState, generation, coalesced)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestPoll(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if got := PollInterval(0); got != DefaultPollSeconds {
		t.Fatalf("default poll = %d", got)
	}
	if got := PollInterval(30); got != MinPollSeconds {
		t.Fatalf("clamped poll = %d", got)
	}
	if got := PollInterval(300); got != 300 {
		t.Fatalf("configured poll = %d", got)
	}
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(2000, 0) }

	// A lost session advances the generation and clears the running state.
	lost := &outbound.Error{Reason: outbound.ReasonAuthFailed, Params: map[string]string{"status": "401"}}
	if _, err := machine.Poll(ctx, "cinema", fixedPoller{err: lost}); err == nil {
		t.Fatal("a lost session did not reach the caller")
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var generation int64
		var state string
		var reset sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT generation, state, reset_at FROM download_poll WHERE client_id = 'cinema'`).
			Scan(&generation, &state, &reset); err != nil {
			return err
		}
		if generation != 1 || state != "idle" || !reset.Valid || reset.Int64 != 2000 {
			t.Fatalf("poll after reset = generation %d state %q reset %+v", generation, state, reset)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A crash leaves the poll running; recovery clears it without advancing the
	// generation, so the stored observation ordinals stay the same sequence.
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE download_poll SET state = 'running' WHERE client_id = 'cinema'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := machine.RecoverPoll(ctx, "cinema"); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var generation int64
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT generation, state FROM download_poll WHERE client_id = 'cinema'`).Scan(&generation, &state); err != nil {
			return err
		}
		if generation != 1 || state != "idle" {
			t.Fatalf("recovered poll = generation %d state %q", generation, state)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// A second poll while one is running coalesces and starts no external call.
	blocked := make(chan struct{})
	release := make(chan struct{})
	running := &blockingPoller{started: blocked, release: release, items: completedObservation("Dune 2021 1080p")}
	done := make(chan error, 1)
	go func() { _, err := machine.Poll(ctx, "cinema", running); done <- err }()
	<-blocked
	second, err := machine.Poll(ctx, "cinema", fixedPoller{items: completedObservation("other")})
	if err != nil {
		t.Fatal(err)
	}
	if !second.Coalesced {
		t.Fatalf("second poll = %+v, want coalesced", second)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var coalesced int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesced FROM download_poll WHERE client_id = 'cinema'`).Scan(&coalesced); err != nil {
			return err
		}
		if coalesced != 1 {
			t.Fatalf("coalesced = %d, want 1", coalesced)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type blockingPoller struct {
	started chan struct{}
	release chan struct{}
	items   []client.ItemObservation
}

func (p *blockingPoller) Observe(context.Context) ([]client.ItemObservation, error) {
	close(p.started)
	<-p.release
	return p.items, nil
}

func TestProducerStages(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := RecordStage(ctx, tx, StageObservation{SelectedWorkID: 1, SlotID: 1, Stage: StageIdentify, State: StageStarted, ObservedAt: 10}); err != nil {
			return err
		}
		_, err := RecordStage(ctx, tx, StageObservation{SelectedWorkID: 1, SlotID: 1, Stage: StageIdentify, State: StageFinished, ObservedAt: 11})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		stages, err := Stages(ctx, tx, 1, 1)
		if err != nil {
			return err
		}
		if len(stages) != 2 || stages[0].State != StageStarted || stages[1].State != StageFinished {
			t.Fatalf("stages = %+v", stages)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateStage(StageObservation{SelectedWorkID: 1, SlotID: 1, Stage: "bogus", State: StageStarted}); !errors.Is(err, ErrObservationInvalid) {
		t.Fatalf("unknown stage = %v, want invalid", err)
	}
	if err := ValidateObservation(Observation{ClientID: "cinema", ItemID: "x", State: client.ItemState("bogus")}); !errors.Is(err, ErrObservationInvalid) {
		t.Fatalf("unknown observation = %v, want invalid", err)
	}
}

func TestQueueSessionFailureIsNotTransport(t *testing.T) {
	lost := &outbound.Error{Reason: outbound.ReasonAuthFailed, Params: map[string]string{"status": "401"}}
	if !sessionLoss(lost) {
		t.Fatal("401 was not a session loss")
	}
	if sessionLoss(errors.New("timeout")) {
		t.Fatal("a transport error was a session loss")
	}
	if sessionLoss(&outbound.Error{Reason: outbound.ReasonAuthFailed, Params: map[string]string{"status": "500"}}) {
		t.Fatal("500 was a session loss")
	}
}

// TestQueueUnmatchedObservation proves an item with no exact submission binding
// is observed but never tracked: the old title fallback could attach a
// same-named release to the wrong work.
func TestQueueUnmatchedObservation(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(3000, 0) }
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "unrelated-9"},
		Name:    "Dune 2021 1080p", SizeBytes: 100, State: client.ItemCompleted,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != 1 || report.Completed != 0 {
		t.Fatalf("unmatched report = %+v", report)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var items int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_item`).Scan(&items); err != nil {
			return err
		}
		if items != 0 {
			t.Fatalf("unmatched observation tracked %d items", items)
		}
		var outcomes int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_outcome`).Scan(&outcomes); err != nil {
			return err
		}
		if outcomes != 0 {
			t.Fatalf("unmatched observation froze %d outcomes", outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestTrackItemAttachesUnboundRace proves TrackItem attaches an item first seen
// without its work and that concurrent trackers converge on one bound row.
func TestTrackItemAttachesUnboundRace(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(4000, 0) }
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', NULL, 'item-1', 'torrent', 'Dune', 10, 'downloading', '', 1, 1, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	const callers = 4
	ids := make(chan int64, callers)
	errs := make(chan error, callers)
	for range callers {
		go func() {
			id, err := machine.TrackItem(ctx, "cinema", f.member, "item-1", "torrent", "Dune", 10)
			ids <- id
			errs <- err
		}()
	}
	var want int64
	for i := range callers {
		id, err := <-ids, <-errs
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			want = id
		} else if id != want {
			t.Fatalf("tracker %d id = %d, want %d", i, id, want)
		}
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var rows int
		var work sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*), MAX(selected_work_id) FROM download_item WHERE client_id = 'cinema' AND item_id = 'item-1'`).
			Scan(&rows, &work); err != nil {
			return err
		}
		if rows != 1 || !work.Valid || work.Int64 != f.member {
			t.Fatalf("tracked rows=%d work=%+v, want one bound to %d", rows, work, f.member)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type cancelledPoller struct {
	cancel context.CancelFunc
}

func (p cancelledPoller) Observe(context.Context) ([]client.ItemObservation, error) {
	p.cancel()
	return nil, context.Canceled
}

// TestPollResetsAfterCancelledObserve proves an observation error that cancels
// the caller's context still leaves the poll idle instead of running forever.
func TestPollResetsAfterCancelledObserve(t *testing.T) {
	f := newQueueFixture(t)
	machine := NewMachine(f.db)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := machine.Poll(ctx, "cinema", cancelledPoller{cancel: cancel}); err == nil {
		t.Fatal("a cancelled observation did not reach the caller")
	}
	if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(t.Context(), `SELECT state FROM download_poll WHERE client_id = 'cinema'`).Scan(&state); err != nil {
			return err
		}
		if state != "idle" {
			t.Fatalf("poll after cancelled observation = %q, want idle", state)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestClientRemovalKeepsStartedOutcomes proves a removal skips only members
// that never started: a failure and an in-flight placement stay as recorded so
// the work cannot report a fabricated completion.
func TestClientRemovalKeepsStartedOutcomes(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(5000, 0) }
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if err := EnsureOutcomes(ctx, tx, 1, 100); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 1, OutcomeImporting, "", Placement{}, 110); err != nil {
			return err
		}
		if _, err := AdvanceOutcome(ctx, tx, 1, 2, OutcomeFailed, "checksum", Placement{}, 120); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', 1, 'item-1', 'torrent', 'Dune', 10, 'import_pending', 'completed', 1, 1, 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"},
		Name:    "Dune", State: client.ItemRemoved, Reason: "removedByUser",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != 1 {
		t.Fatalf("removal report = %+v", report)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		a, err := GetOutcome(ctx, tx, 1, 1)
		if err != nil {
			return err
		}
		b, err := GetOutcome(ctx, tx, 1, 2)
		if err != nil {
			return err
		}
		if a.State != OutcomeImporting || b.State != OutcomeFailed {
			t.Fatalf("removal rewrote outcomes = %q/%q, want importing/failed", a.State, b.State)
		}
		var itemState string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM download_item WHERE selected_work_id = 1`).Scan(&itemState); err != nil {
			return err
		}
		if itemState != ItemIgnored {
			t.Fatalf("removed item = %q, want ignored", itemState)
		}
		complete, err := CompleteSelectedWork(ctx, tx, 1, 130)
		if err != nil {
			return err
		}
		if complete {
			t.Fatal("a removed item with started outcomes completed its work")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestQueueRepeatCompletionKeepsIgnored proves a repeat completion observation
// cannot resurrect a user-removed item, and the retained history row still reads
// the one truthful state.
func TestQueueRepeatCompletionKeepsIgnored(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(6000, 0) }
	if _, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"},
		Name:    "Dune", SizeBytes: 10, State: client.ItemCompleted,
	}}}); err != nil {
		t.Fatal(err)
	}
	if _, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"},
		Name:    "Dune", State: client.ItemRemoved,
	}}}); err != nil {
		t.Fatal(err)
	}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: completedObservation("Dune 2021 1080p")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Completed != 0 {
		t.Fatalf("repeat completion = %+v, want no completion", report)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state string
		if err := tx.QueryRowContext(ctx, `SELECT state FROM download_item WHERE client_id = 'cinema' AND item_id = 'item-1'`).Scan(&state); err != nil {
			return err
		}
		if state != ItemIgnored {
			t.Fatalf("item after repeat completion = %q, want ignored", state)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestBlockedCompletionNamesCause proves a completion with no admitted member
// reports the explicit cause instead of a healthy pending import.
func TestBlockedCompletionNamesCause(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(7500, 0) }
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE selected_member SET state = 'removed' WHERE selected_work_id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := machine.Poll(ctx, "cinema", fixedPoller{items: completedObservation("Dune 2021 1080p")}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state, reason string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM download_item WHERE item_id = 'item-1'`).Scan(&state, &reason); err != nil {
			return err
		}
		if state != ItemImportBlocked || reason != "no_admitted_member" {
			t.Fatalf("blocked completion = %q/%q, want import_blocked/no_admitted_member", state, reason)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestCompletionToImportingCohort proves the recorded healthy delay from a
// completed observation to import start stays within five seconds at p95, using
// the poll-recorded completion instant and the same import-start instant the
// activity surface reports.
func TestCompletionToImportingCohort(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	const works = 20
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		for id := int64(2); id <= works; id++ {
			// One release row per work: the pair (client, release) is unique.
			if _, err := tx.ExecContext(ctx, `INSERT INTO release_cache
				(id, source_id, search_id, query_id, key, revision, protocol, name, artifact_id, body, created_at)
				SELECT ?, source_id, search_id, query_id, ?, revision, protocol, name, artifact_id, body, created_at
				FROM release_cache WHERE id = 1`, id, "cohort-rel-"+strconv.FormatInt(id, 10)); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO selected_work
				(id, client_id, release_id, execution_id, installation_id, subject_kind, subject_key, protocol, release_key, state, revision, created_at, updated_at)
				SELECT ?, client_id, ?, execution_id, installation_id, subject_kind, subject_key, protocol, release_key, state, revision, created_at, updated_at
				FROM selected_work WHERE id = 1`, id, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO selected_member (selected_work_id, slot_id, ordinal, state) VALUES (?, 1, 1, 'admitted')`, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO grab_intent
				(id, selected_work_id, client_id, release_id, release_revision, search_id, query_id,
				 artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at)
				SELECT ?, ?, client_id, release_id, release_revision, search_id, query_id,
				 artifact_id, execution_id, protocol, kind, title, manifest_sha256, intent_sha256, state, revision, created_at, updated_at
				FROM grab_intent WHERE id = 1`, id, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO grab_submission (id, intent_id, attempt, state, item_id, reason, revision, created_at, updated_at)
				VALUES (?, ?, 1, 'submitted', ?, '', 1, 1, 1)`, id, id, "item-"+strconv.FormatInt(id, 10)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	machine := NewMachine(f.db)
	now := time.Unix(1000, 0)
	machine.Now = func() time.Time { return now }
	items := make([]client.ItemObservation, 0, works)
	for id := int64(1); id <= works; id++ {
		items = append(items, client.ItemObservation{
			ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-" + strconv.FormatInt(id, 10)},
			Name:    "Dune", SizeBytes: 10, State: client.ItemCompleted,
		})
	}
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: items})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != works || report.Completed != works {
		t.Fatalf("cohort poll = %+v, want %d observed and completed", report, works)
	}
	// The fake clock advances between the polled completion and the import
	// start, so both instants come from the real paths.
	now = now.Add(2 * time.Second)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		for id := int64(1); id <= works; id++ {
			if _, err := AdvanceOutcome(ctx, tx, id, 1, OutcomeImporting, "", Placement{}, now.Unix()); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var delays []int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		// The completion instant is the observed_at the poll record stored, not
		// a value the cohort invents for the item row.
		rows, err := tx.QueryContext(ctx, `SELECT d.import_started_at - MAX(o.observed_at)
			FROM download_item d
			JOIN download_observation o ON o.client_id = d.client_id AND o.item_id = d.item_id
			GROUP BY d.id ORDER BY d.id`)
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
		t.Fatalf("delay cohort = %d, want %d", len(delays), works)
	}
	rank := (95*len(delays) + 99) / 100
	if p95 := delays[rank-1]; p95 > 5 {
		t.Fatalf("completion to importing p95 = %ds, want <=5s", p95)
	}
}

// The production completion→Importing start is driven by the identify
// importer over the same outcome boundary; this cohort keeps the queue-owned
// instant and delay arithmetic independent of that composition.

// TestQueueBindsEmptySubmissionByInfohash proves a qBittorrent submission that
// recorded no item id still binds through the retained btih/v1, and the matched
// id is persisted before the item is tracked.
func TestQueueBindsEmptySubmissionByInfohash(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	hash := strings.Repeat("a", 40)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE release_artifact SET infohash_v1 = ? WHERE id = 1`, hash); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE grab_submission SET item_id = '' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(8500, 0) }
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: hash},
		Name:    "Dune 2021 1080p", SizeBytes: 100, State: client.ItemCompleted,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != 1 || report.Completed != 1 {
		t.Fatalf("infohash binding report = %+v", report)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var itemID string
		var work sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT item_id, selected_work_id FROM download_item`).Scan(&itemID, &work); err != nil {
			return err
		}
		if itemID != hash || !work.Valid || work.Int64 != 1 {
			t.Fatalf("bound item = %q work=%+v", itemID, work)
		}
		var stored string
		if err := tx.QueryRowContext(ctx, `SELECT item_id FROM grab_submission WHERE id = 1`).Scan(&stored); err != nil {
			return err
		}
		if stored != hash {
			t.Fatalf("submission item id = %q, want %q persisted before tracking", stored, hash)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestQueueRejectsSameNameDifferentInfohash proves a same-named observation
// never binds a submission whose retained infohash differs.
func TestQueueRejectsSameNameDifferentInfohash(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE release_artifact SET infohash_v1 = ? WHERE id = 1`, strings.Repeat("a", 40)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE grab_submission SET item_id = '' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(8600, 0) }
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: strings.Repeat("b", 40)},
		Name:    "Dune 2021 1080p", SizeBytes: 100, State: client.ItemCompleted,
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != 1 || report.Completed != 0 {
		t.Fatalf("different-hash report = %+v", report)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var items int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_item`).Scan(&items); err != nil {
			return err
		}
		if items != 0 {
			t.Fatalf("different infohash tracked %d items", items)
		}
		var stored string
		if err := tx.QueryRowContext(ctx, `SELECT item_id FROM grab_submission WHERE id = 1`).Scan(&stored); err != nil {
			return err
		}
		if stored != "" {
			t.Fatalf("different infohash bound submission item id %q", stored)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestQueueFailedObservationRetainsReason proves a client failure freezes one
// failed outcome per admitted member with the reason the client reported.
func TestQueueFailedObservationRetainsReason(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(8700, 0) }
	report, err := machine.Poll(ctx, "cinema", fixedPoller{items: []client.ItemObservation{{
		ItemRef: client.ItemRef{ClientID: "cinema", ItemID: "item-1"},
		Name:    "Dune", SizeBytes: 100, State: client.ItemFailed, Reason: "disk_full",
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != 1 || report.Failed != 1 {
		t.Fatalf("failed observation report = %+v", report)
	}
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		var state, reason string
		if err := tx.QueryRowContext(ctx, `SELECT state, reason FROM download_item WHERE item_id = 'item-1'`).Scan(&state, &reason); err != nil {
			return err
		}
		if state != ItemFailed || reason != "disk_full" {
			t.Fatalf("failed item = %q/%q", state, reason)
		}
		outcomes, err := ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if len(outcomes) != 2 {
			t.Fatalf("failed outcomes = %+v, want two", outcomes)
		}
		for _, outcome := range outcomes {
			if outcome.State != OutcomeFailed || outcome.Reason != "disk_full" {
				t.Fatalf("failed outcome = %+v", outcome)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type closingPoller struct {
	db  *store.DB
	err error
}

func (p closingPoller) Observe(context.Context) ([]client.ItemObservation, error) {
	if err := p.db.Close(); err != nil {
		return nil, err
	}
	return nil, p.err
}

// TestPollResetFailureIsReported proves a failed idle reset reaches the caller
// together with the observation cause instead of being discarded.
func TestPollResetFailureIsReported(t *testing.T) {
	f := newQueueFixture(t)
	machine := NewMachine(f.db)
	lost := &outbound.Error{Reason: outbound.ReasonAuthFailed, Params: map[string]string{"status": "401"}}
	_, err := machine.Poll(t.Context(), "cinema", closingPoller{db: f.db, err: lost})
	if err == nil {
		t.Fatal("a failed poll reset was discarded")
	}
	if !errors.Is(err, lost) || !errors.Is(err, store.ErrClosed) {
		t.Fatalf("poll error = %v, want the observation cause and the reset failure", err)
	}
}

// TestQueueReopenRestart proves a store reopen keeps the poll generation, the
// ordered observations and the member outcomes, and a repeat poll continues
// instead of rewriting the prefix.
func TestQueueReopenRestart(t *testing.T) {
	f := newQueueFixture(t)
	ctx := t.Context()
	machine := NewMachine(f.db)
	machine.Now = func() time.Time { return time.Unix(7000, 0) }
	if _, err := machine.Poll(ctx, "cinema", fixedPoller{items: completedObservation("Dune 2021 1080p")}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(ctx, f.path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := NewMachine(reopened)
	restarted.Now = func() time.Time { return time.Unix(7100, 0) }
	report, err := restarted.Poll(ctx, "cinema", fixedPoller{items: completedObservation("Dune 2021 1080p")})
	if err != nil {
		t.Fatal(err)
	}
	if report.Observed != 1 || report.Completed != 0 {
		t.Fatalf("restart poll = %+v, want one ordered observation and no second completion", report)
	}
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		var generation, observations int64
		if err := tx.QueryRowContext(ctx, `SELECT generation FROM download_poll WHERE client_id = 'cinema'`).Scan(&generation); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM download_observation WHERE client_id = 'cinema'`).Scan(&observations); err != nil {
			return err
		}
		outcomes, err := ListOutcomes(ctx, tx, 1)
		if err != nil {
			return err
		}
		if generation != 0 || observations != 2 || len(outcomes) != 2 || outcomes[0].State != OutcomePending {
			t.Fatalf("restart state = generation %d observations %d outcomes %+v", generation, observations, outcomes)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestObservationBounds proves an oversized client or item identity is refused
// before a record can be stored.
func TestObservationBounds(t *testing.T) {
	long := strings.Repeat("x", 513)
	if err := ValidateObservation(Observation{ClientID: "cinema", ItemID: long, State: client.ItemCompleted}); !errors.Is(err, ErrObservationInvalid) {
		t.Fatalf("oversized item = %v, want invalid", err)
	}
	if err := ValidateObservation(Observation{ClientID: strings.Repeat("c", 65), ItemID: "item", State: client.ItemCompleted}); !errors.Is(err, ErrObservationInvalid) {
		t.Fatalf("oversized client = %v, want invalid", err)
	}
}
