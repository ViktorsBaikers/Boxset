// SPDX-License-Identifier: GPL-3.0

package queue

import (
	"database/sql"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// seedSeriesCustodyWaiting builds a client-backed series work completed
// through CommitSeriesSelectedCompletion under a saved policy of the given
// effect, returning the waiting cleanup intent the completion handed off.
// Completion itself sends no removal.
func seedSeriesCustodyWaiting(t *testing.T, f queueFixture, effect string) int64 {
	t.Helper()
	ctx := t.Context()
	var installation string
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_config_saved_policy
			(client_id, branch, revision, config_revision, subject_kind, subject_id, installation_id, restore_epoch,
			 scope_revision, scope_digest, source_contract_sha256, capability_digest, effect, provenance_digest)
			VALUES ('cinema', 'completed', 1, 1, 'user', 1, ?, 1, 1, ?, ?, ?, ?, ?)`,
			installation, strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64), effect, strings.Repeat("d", 64))
		return err
	}); err != nil {
		t.Fatal(err)
	}
	insertItem(t, f)
	seedSeriesWorld(t, f, true)
	importSeriesMember(t, f, 1, 101, 1011, 1)
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := SkipSeriesOutcome(ctx, tx, 1, 2, "unreachable_member", strings.Repeat("b", 64), 1201)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := commitSeries(t, f, "", 1202)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Completed || result.Cleanup.Variant != CleanupWaiting || result.Cleanup.CleanupIntentID == nil {
		t.Fatalf("series completion handoff = %+v, want waiting cleanup intent", result.Cleanup)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM download_removal`); got != 0 {
		t.Fatalf("completion sent %d removals, want 0 (completion never calls Remove)", got)
	}
	return *result.Cleanup.CleanupIntentID
}

func getCustody(t *testing.T, f queueFixture, workID int64, observations []SeriesBlockerObservation) SeriesCustodyReport {
	t.Helper()
	var report SeriesCustodyReport
	if err := f.db.Read(t.Context(), func(tx *sql.Tx) error {
		var err error
		report, err = GetSeriesCustody(t.Context(), tx, workID, observations)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return report
}

func custodyHas(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// TestSeriesImportCustody proves the reachable custody contract over a real
// completed series work: an unresolved member holds the work, the waiting
// hand-off is pending (never disposed), an admitted record-only removal is
// acknowledged but keeps the payload, record absence is not disposal, a
// lost ack stays unknown, and a disabled client never reads as disposal.
func TestSeriesImportCustody(t *testing.T) {
	f := newQueueFixture(t)
	seedSeriesWorld(t, f, true)
	importSeriesMember(t, f, 1, 101, 1011, 1)

	before := getCustody(t, f, 1, nil)
	if !before.Held || len(before.Unresolved) != 1 || before.Unresolved[0] != 2 || len(before.Dependencies) != 0 {
		t.Fatalf("custody before resolution = %+v, want held on unresolved slot 2, no dependencies", before)
	}
	// A root-lost observation names the same held member through the
	// recovery producer, never a fabricated resolution.
	rootLost := getCustody(t, f, 1, []SeriesBlockerObservation{{
		SlotID: 2, Kind: SeriesBlockerRootLost, EvidenceRevision: 1, EnvironmentRevision: 1,
	}})
	if !rootLost.Held || len(rootLost.Unresolved) != 1 || rootLost.Unresolved[0] != 2 {
		t.Fatalf("custody with root-lost observation = %+v, want slot 2 held", rootLost)
	}

	f2 := newQueueFixture(t)
	intentID := seedSeriesCustodyWaiting(t, f2, RemovalRecordOnly)
	waiting := getCustody(t, f2, 1, nil)
	if !waiting.Held || len(waiting.Unresolved) != 0 || len(waiting.Dependencies) != 1 {
		t.Fatalf("custody after completion = %+v, want one held pending dependency", waiting)
	}
	dep := waiting.Dependencies[0]
	if dep.IntentID != intentID || dep.ClientID != "cinema" || dep.ClientItemID != "item-1" ||
		dep.Namespace != "cinema/item-1" || dep.Disposal != CustodyNotDisposed ||
		!custodyHas(dep.Protections, CustodyPending) || custodyHas(dep.Protections, CustodySeeding) ||
		custodyHas(dep.Protections, CustodySharedPayload) {
		t.Fatalf("waiting dependency = %+v, want pending cinema/item-1, not disposed", dep)
	}
	if _, err := acceptRemoval(t, f2, intentID, RemovalRecordOnly, 300); err != nil {
		t.Fatal(err)
	}
	admitted := getCustody(t, f2, 1, nil).Dependencies[0]
	if admitted.Disposal != CustodyAcknowledged || !custodyHas(admitted.Protections, CustodyActiveOperation) ||
		!custodyHas(admitted.Protections, CustodyKeptByPolicy) || custodyHas(admitted.Protections, CustodyPending) {
		t.Fatalf("admitted dependency = %+v, want acknowledged active operation keeping payload", admitted)
	}
	if err := f2.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := RecordRemoval(t.Context(), tx, RemovalObservation{CleanupIntentID: intentID, RecordAbsent: true, Now: 310})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	absent := getCustody(t, f2, 1, nil).Dependencies[0]
	if absent.Disposal != CustodyRecordAbsent || absent.Disposal == CustodyDisposed ||
		!custodyHas(absent.Protections, CustodyKeptByPolicy) {
		t.Fatalf("record-absent dependency = %+v, want record_absent (never disposed) with payload kept", absent)
	}

	// Payload disposal is held even under a payload saved policy, and a
	// lost ack plus a disabled client stay unknown, never disposal.
	f3 := newQueueFixture(t)
	payloadIntent := seedSeriesCustodyWaiting(t, f3, RemovalRecordAndPayload)
	if _, err := acceptRemoval(t, f3, payloadIntent, RemovalRecordAndPayload, 300); !errors.Is(err, ErrRemovalHeld) {
		t.Fatalf("payload admission = %v, want ErrRemovalHeld", err)
	}
	held := getCustody(t, f3, 1, nil).Dependencies[0]
	if held.Disposal != CustodyNotDisposed || !custodyHas(held.Protections, CustodyPending) {
		t.Fatalf("held payload dependency = %+v, want still pending, not disposed", held)
	}

	f4 := newQueueFixture(t)
	unknownIntent := seedSeriesCustodyWaiting(t, f4, RemovalRecordOnly)
	if _, err := acceptRemoval(t, f4, unknownIntent, RemovalRecordOnly, 300); err != nil {
		t.Fatal(err)
	}
	if err := f4.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := RecordRemoval(t.Context(), tx, RemovalObservation{CleanupIntentID: unknownIntent, Unknown: true, Now: 310})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := f4.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE client_config SET enabled = 0 WHERE id = 'cinema'`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	unknown := getCustody(t, f4, 1, nil).Dependencies[0]
	if unknown.Disposal != CustodyUnknown || unknown.Disposal == CustodyDisposed ||
		!custodyHas(unknown.Protections, CustodyUnknownOperation) ||
		!custodyHas(unknown.Protections, CustodyClientUnavailable) {
		t.Fatalf("unknown dependency = %+v, want unknown with disabled client, never disposed", unknown)
	}
}

// TestSeriesCustodyNamespaceControls pins the exact known dependency set:
// the same client item record referenced by another intent is shared, the
// same item id under another client is an isolated namespace, a seeding
// revision and a frozen external dependency each hold, a second intent for
// the same work is compound, and only a payload-disposed completion reads
// as disposed with nothing held.
func TestSeriesCustodyNamespaceControls(t *testing.T) {
	ctx := t.Context()
	insertIntent := func(t *testing.T, f queueFixture, itemID, completionID int64, digest string) {
		t.Helper()
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO client_cleanup_intent (
				revision, removal_operation_id, item_record_id, item_revision, branch,
				completion_id, failure_history_id, producer_digest, effect, config_revision,
				policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
				seeding_revision, dependency_namespace, dependency_id, dependency_revision,
				dependency_digest, state, reason)
				VALUES (1, NULL, ?, 1, 'completed', ?, NULL, ?, NULL, 1, 'configured', 1, 1, 1,
				NULL, NULL, NULL, NULL, NULL, 'waiting_eligibility', 'waiting_cleanup')`,
				itemID, completionID, digest)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	mutateIntent := func(t *testing.T, f queueFixture, intentID int64, stmt string) {
		t.Helper()
		if err := f.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, stmt, intentID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Shared: another intent names the same item record.
	f := newQueueFixture(t)
	intentID := seedSeriesCustodyWaiting(t, f, RemovalRecordOnly)
	var itemRecord int64
	if err := f.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT item_record_id FROM client_cleanup_intent WHERE id = ?`, intentID).Scan(&itemRecord)
	}); err != nil {
		t.Fatal(err)
	}
	insertIntent(t, f, itemRecord, 2, strings.Repeat("e", 64))
	shared := getCustody(t, f, 1, nil).Dependencies[0]
	if !custodyHas(shared.Protections, CustodySharedPayload) {
		t.Fatalf("shared dependency = %+v, want shared_payload", shared)
	}

	// Isolated namespace: same client item id under another client, and a
	// different item of the same client, share nothing with this work.
	f2 := newQueueFixture(t)
	intentID2 := seedSeriesCustodyWaiting(t, f2, RemovalRecordOnly)
	var otherItem int64
	if err := f2.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO client_config (id, revision, kind, name, enabled, protocol, priority, implementation, version, api_version,
			origin_scheme, origin_host, origin_port, tls_pin_spki, category, scope_revision, settings,
			remove_completed_downloads, remove_failed_downloads, created_at, updated_at)
			VALUES ('other', 1, 'qbittorrent', 'Other', 1, 'torrent', 5, 'qbittorrent', '5.0', '2.8',
			'http', '127.0.0.1', 8081, NULL, '', 1, '{}', NULL, NULL, 1, 1)`); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('other', 1, 'item-1', 'torrent', 'Other item', 100, 'imported', 'all_members_complete', 1, 100, 100)
			RETURNING id`).Scan(&otherItem)
	}); err != nil {
		t.Fatal(err)
	}
	insertIntent(t, f2, otherItem, 2, strings.Repeat("e", 64))
	isolated := getCustody(t, f2, 1, nil).Dependencies[0]
	if custodyHas(isolated.Protections, CustodySharedPayload) {
		t.Fatalf("isolated dependency = %+v, want no shared_payload across client namespaces", isolated)
	}

	// Seeding revision and frozen external dependency each hold.
	mutateIntent(t, f2, intentID2, `UPDATE client_cleanup_intent SET seeding_revision = 7, state = 'waiting_seed' WHERE id = ?`)
	seeding := getCustody(t, f2, 1, nil).Dependencies[0]
	if !custodyHas(seeding.Protections, CustodySeeding) {
		t.Fatalf("seeding dependency = %+v, want seeding protection", seeding)
	}
	digest := strings.Repeat("f", 64)
	if err := f2.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE client_cleanup_intent
			SET dependency_namespace = 'series_selection/2', dependency_id = 2, dependency_revision = 3, dependency_digest = ?
			WHERE id = ?`, digest, intentID2)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	external := getCustody(t, f2, 1, nil).Dependencies[0]
	if !custodyHas(external.Protections, CustodyExternalDependency) ||
		external.DependencyNamespace != "series_selection/2" || external.DependencyID != 2 ||
		external.DependencyRevision != 3 || external.DependencyDigest != digest {
		t.Fatalf("external dependency = %+v, want exact frozen tuple held", external)
	}

	// Compound: a second intent for the same completed work.
	f3 := newQueueFixture(t)
	seedSeriesCustodyWaiting(t, f3, RemovalRecordOnly)
	var secondItem int64
	if err := f3.db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', 1, 'item-2', 'torrent', 'Second item', 100, 'imported', 'all_members_complete', 1, 100, 100)
			RETURNING id`).Scan(&secondItem)
	}); err != nil {
		t.Fatal(err)
	}
	insertIntent(t, f3, secondItem, 1, strings.Repeat("e", 64))
	compound := getCustody(t, f3, 1, nil)
	if len(compound.Dependencies) != 2 {
		t.Fatalf("compound dependencies = %+v, want exact set of 2", compound.Dependencies)
	}
	for _, dep := range compound.Dependencies {
		if !custodyHas(dep.Protections, CustodyCompoundPayload) {
			t.Fatalf("compound dependency = %+v, want compound_payload", dep)
		}
	}

	// Disposed: only the payload-disposed completion clears every hold.
	f4 := newQueueFixture(t)
	disposedIntent := seedSeriesCustodyWaiting(t, f4, RemovalRecordAndPayload)
	mutateIntent(t, f4, disposedIntent, `UPDATE client_cleanup_intent
		SET effect = 'record_and_payload', state = 'complete', reason = 'payload_disposed' WHERE id = ?`)
	disposed := getCustody(t, f4, 1, nil)
	if disposed.Held || len(disposed.Dependencies) != 1 || disposed.Dependencies[0].Disposal != CustodyDisposed ||
		len(disposed.Dependencies[0].Protections) != 0 {
		t.Fatalf("disposed custody = %+v, want one disposed dependency, nothing held", disposed)
	}
}

// TestSeriesImportRetentionCustody proves the reachable retention leaf: a
// faulted payload-disposal attempt leaves the durable intent untouched and
// the custody evidence byte-identical on re-read, cleanup sends nothing,
// and two compound intents keep distinct identities (no collision).
func TestSeriesImportRetentionCustody(t *testing.T) {
	f := newQueueFixture(t)
	intentID := seedSeriesCustodyWaiting(t, f, RemovalRecordAndPayload)
	stateBefore, reasonBefore, removalBefore, _ := intentRow(t, f, intentID)

	if _, err := acceptRemoval(t, f, intentID, RemovalRecordAndPayload, 300); !errors.Is(err, ErrRemovalHeld) {
		t.Fatalf("faulted payload admission = %v, want ErrRemovalHeld", err)
	}
	first := getCustody(t, f, 1, nil)
	second := getCustody(t, f, 1, nil)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("custody evidence drifted:\nfirst  = %+v\nsecond = %+v", first, second)
	}
	stateAfter, reasonAfter, removalAfter, _ := intentRow(t, f, intentID)
	if stateAfter != stateBefore || reasonAfter != reasonBefore || removalAfter != removalBefore {
		t.Fatalf("intent changed under faulted attempt: %s/%s/%+v -> %s/%s/%+v",
			stateBefore, reasonBefore, removalBefore, stateAfter, reasonAfter, removalAfter)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM download_removal`); got != 0 {
		t.Fatalf("faulted attempt sent %d removals, want 0", got)
	}
	if got := countRows(t, f, `SELECT COUNT(*) FROM auth_execution WHERE origin = 'client_policy'`); got != 0 {
		t.Fatalf("faulted attempt wrote %d policy executions, want 0", got)
	}

	// Collision control: a compound sibling is a second distinct identity,
	// never an alias of the first.
	var secondItem int64
	ctx := t.Context()
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `INSERT INTO download_item
			(client_id, selected_work_id, item_id, protocol, name, size_bytes, state, reason, revision, created_at, updated_at)
			VALUES ('cinema', 1, 'item-2', 'torrent', 'Second item', 100, 'imported', 'all_members_complete', 1, 100, 100)
			RETURNING id`).Scan(&secondItem)
	}); err != nil {
		t.Fatal(err)
	}
	var secondIntent int64
	if err := f.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO client_cleanup_intent (
			revision, removal_operation_id, item_record_id, item_revision, branch,
			completion_id, failure_history_id, producer_digest, effect, config_revision,
			policy_state, policy_config_revision, policy_revision, policy_restore_epoch,
			seeding_revision, dependency_namespace, dependency_id, dependency_revision,
			dependency_digest, state, reason)
			VALUES (1, NULL, ?, 1, 'completed', 1, NULL, ?, NULL, 1, 'configured', 1, 1, 1,
			NULL, NULL, NULL, NULL, NULL, 'waiting_eligibility', 'waiting_cleanup')`,
			secondItem, strings.Repeat("e", 64))
		if err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT id FROM client_cleanup_intent WHERE completion_id = 1 AND item_record_id = ?`, secondItem).Scan(&secondIntent)
	}); err != nil {
		t.Fatal(err)
	}
	if secondIntent == intentID {
		t.Fatal("compound sibling aliased the first intent identity")
	}
	compound := getCustody(t, f, 1, nil)
	if len(compound.Dependencies) != 2 || compound.Dependencies[0].IntentID == compound.Dependencies[1].IntentID ||
		compound.Dependencies[0].ClientItemID == compound.Dependencies[1].ClientItemID {
		t.Fatalf("compound custody = %+v, want two distinct dependencies", compound.Dependencies)
	}
}
