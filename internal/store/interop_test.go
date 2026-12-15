package store

import (
	"context"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

var interopTables = []string{
	"interop_snapshot", "interop_snapshot_item", "interop_snapshot_active",
	"interop_entity", "interop_preview", "interop_operation",
	"interop_operation_item", "interop_send", "interop_field_baseline",
	"interop_write_audit", "interop_quarantine", "interop_dirty_scope",
	"interop_manager_scope", "interop_manager_field", "interop_request_tombstone",
}

func TestInteropMigrationApplyReopen(t *testing.T) {
	path := newPath(t)
	closeIt(t, mustOpenSet(t, path, Options{}, mustSub(t)))
	names := tableNames(t, path)
	for _, table := range interopTables {
		if !strings.Contains(names, table) {
			t.Fatalf("fresh store missing %s:\n%s", table, names)
		}
	}
	hashes := storedHashes(t, path)
	last := hashes[len(hashes)-1]
	if want := "54|" + fileSHA(t, "migrations/00054_grab_correction_rekey.sql"); last != want {
		t.Fatalf("last stored hash = %q, want %q (all: %v)", last, want, hashes)
	}
	if got := gooseVersions(t, path); !strings.Contains(got, ",40") && !strings.HasPrefix(got, "40,") && got != "40" {
		// goose versions list every applied version; 40 must be present.
		found := false
		for _, v := range strings.Split(got, ",") {
			if v == "40" {
				found = true
			}
		}
		if !found {
			t.Fatalf("applied versions = %q, want 40 present", got)
		}
	}
	// Reopen: nothing pending, no hook needed, objects intact.
	closeIt(t, mustOpenSet(t, path, Options{}, mustSub(t)))
	if got := rawRows(t, path, "SELECT count(*) FROM interop_snapshot"); !slices.Equal(got, []string{"0"}) {
		t.Fatalf("reopened snapshot count = %v", got)
	}
}

func TestInteropMigrationPreservation(t *testing.T) {
	src := mustSub(t)
	all, err := fs.Glob(src, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	prior := fstest.MapFS{}
	for _, name := range all {
		if name == "00040_interop.sql" || name == "00041_handoff_fk_fixup.sql" || name == "00042_everyday.sql" || name == "00043_household.sql" || name == "00044_request_decision.sql" || name == "00045_calendar_feed.sql" || name == "00046_policy_dimensions.sql" || name == "00047_compat_contract.sql" || name == "00048_request_cancel.sql" || name == "00049_request_symptom.sql" || name == "00050_compat_indexer_membership.sql" || name == "00051_recovery_choice.sql" || name == "00052_household_module_state.sql" || name == "00053_identity.sql" || name == "00054_grab_correction_rekey.sql" {
			continue
		}
		body, err := fs.ReadFile(src, name)
		if err != nil {
			t.Fatal(err)
		}
		prior[name] = &fstest.MapFile{Data: body}
	}
	path := newPath(t)
	closeIt(t, mustOpenSet(t, path, Options{}, prior))
	if strings.Contains(tableNames(t, path), "interop_snapshot") {
		t.Fatal("prior chain already holds interop objects")
	}
	rawExec(t, path,
		`INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:1', 'movie', 'Kept Title')`,
	)
	before := rawRows(t, path, `SELECT id, metadata_id, kind, name FROM title ORDER BY id`)
	// Apply 00040 through 00054 behind the backup hook shape production uses.
	var pending []Pending
	closeIt(t, mustOpenSet(t, path, Options{BeforeMigrate: func(_ context.Context, p Pending) error {
		pending = append(pending, p)
		return nil
	}}, mustSub(t)))
	if len(pending) != 1 || pending[0].To != 54 {
		t.Fatalf("preservation pending = %+v, want one apply to 54", pending)
	}
	after := rawRows(t, path, `SELECT id, metadata_id, kind, name FROM title ORDER BY id`)
	if !slices.Equal(before, after) {
		t.Fatalf("whole-keyed preservation failed:\nbefore %v\nafter %v", before, after)
	}
	if !strings.Contains(tableNames(t, path), "interop_snapshot") {
		t.Fatal("interop objects did not apply after preservation open")
	}
}

const (
	dA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	dB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	dC = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

func TestInteropStorageAuditStreams(t *testing.T) {
	path := newPath(t)
	closeIt(t, mustOpenSet(t, path, Options{}, mustSub(t)))
	rawExec(t, path,
		`INSERT INTO interop_operation (id, revision, subject_digest, kind, request_id, payload_digest, resource_namespace, resource_id, state, applied, total, created_at, updated_at)
			VALUES (1, 1, '`+dA+`', 'sync', '`+strings.Repeat("1", 32)+`', '`+dB+`', 'interop', 'op-1', 'pinned', 0, 2, 100, 100)`,
		`INSERT INTO interop_entity (id, revision, instance_id, entity_kind, source_id, identity_digest, disposition, evidence_digest)
			VALUES (1, 1, 'inst-1', 'tags', '7', '`+dA+`', 'review', '`+dB+`')`,
		`INSERT INTO interop_field_baseline (id, revision, instance_id, group_code, entity_id, field_id, accepted_baseline_digest, local_revision, state, accepted_by_operation_id)
			VALUES (1, 1, 'inst-1', 'tags', 1, 'label', '`+dC+`', 1, 'known', 1)`,
		// Pull item: exactly one field/baseline/direction.
		`INSERT INTO interop_operation_item (operation_id, ordinal, canonical_item_namespace, canonical_item_id, selected_membership_digest, expected_fence_id, expected_fence_revision, expected_fence_digest, outcome, revision, sync_field_baseline_id, sync_field_id, sync_direction, audit_sequence, audit_state)
			VALUES (1, 0, 'entity', '1', '`+dA+`', 'fence', 1, '`+dB+`', 'pending', 1, 1, 'label', 'pull', 0, NULL)`,
		`INSERT INTO interop_operation_item (operation_id, ordinal, canonical_item_namespace, canonical_item_id, selected_membership_digest, expected_fence_id, expected_fence_revision, expected_fence_digest, outcome, revision, sync_field_baseline_id, sync_field_id, sync_direction, audit_sequence, audit_state)
			VALUES (1, 1, 'entity', '1', '`+dA+`', 'fence', 1, '`+dB+`', 'pending', 1, 1, 'label', 'push', 0, NULL)`,
		`INSERT INTO interop_send (id, operation_id, item_ordinal, effect_ordinal, effect_kind, target_instance_id, request_digest, correlation_digest, authority_id, state, reserved_at)
			VALUES (1, 1, 1, 0, 'field_write', 'inst-1', '`+dA+`', '`+dB+`', 'auth-1', 'reserved', 100)`,
	)
	audit := func(id, item int64, seq, prevSeq int64, prevID, sendID any, dir, state string) string {
		prevIDs, sendIDs := "NULL", "NULL"
		if prevID != nil {
			prevIDs = prevID.(string)
		}
		if sendID != nil {
			sendIDs = sendID.(string)
		}
		prevSeqs := "NULL"
		if prevSeq > 0 {
			prevSeqs = itoa(seq - 1)
		}
		return `INSERT INTO interop_write_audit (id, operation_id, item_ordinal, transition_sequence, previous_sequence, previous_audit_id, send_id, field_baseline_id, field_id, direction, before_digest, desired_digest, observed_after_digest, state, at, event_digest)
			VALUES (` + itoa(id) + `, 1, ` + itoa(item) + `, ` + itoa(seq) + `, ` + prevSeqs + `, ` + prevIDs + `, ` + sendIDs + `, 1, 'label', '` + dir + `', '` + dA + `', '` + dB + `', '` + dC + `', '` + state + `', 100, '` + dA + `')`
	}
	// Pull: sequence 1 applied is the whole legal stream.
	rawExec(t, path, audit(1, 0, 1, 0, nil, nil, "pull", "applied"))
	// Push: reserved -> unknown -> reconciled.
	rawExec(t, path, audit(2, 1, 1, 0, nil, "1", "push", "reserved"))
	if err := rawExecRefused(t, path, audit(3, 1, 2, 1, "999", "1", "push", "reconciled")); err == nil {
		t.Fatal("seq2 with wrong predecessor accepted")
	}
	rawExec(t, path, audit(3, 1, 2, 1, "2", "1", "push", "unknown"))
	if err := rawExecRefused(t, path, audit(4, 1, 3, 2, "3", "1", "push", "applied")); err == nil {
		t.Fatal("seq3 non-reconciled accepted")
	}
	rawExec(t, path, audit(4, 1, 3, 2, "3", "1", "push", "reconciled"))
	// Wrong baseline binding refuses through the composite FK.
	badBaseline := strings.Replace(audit(5, 0, 1, 0, nil, nil, "pull", "applied"), ", 1, 'label', 'pull'", ", 9, 'label', 'pull'", 1)
	if err := rawExecRefused(t, path, badBaseline); err == nil {
		t.Fatal("audit with wrong baseline accepted")
	}
	// Immutable: UPDATE and DELETE both refuse, even a no-op shaped update.
	if err := rawExecRefused(t, path, `UPDATE interop_write_audit SET state = 'applied' WHERE id = 1`); err == nil {
		t.Fatal("audit UPDATE accepted")
	}
	if err := rawExecRefused(t, path, `DELETE FROM interop_write_audit WHERE id = 1`); err == nil {
		t.Fatal("audit DELETE accepted")
	}
	if got := rawRows(t, path, `SELECT transition_sequence || ':' || state FROM interop_write_audit ORDER BY id`); !slices.Equal(got, []string{"1:applied", "1:reserved", "2:unknown", "3:reconciled"}) {
		t.Fatalf("audit stream = %v", got)
	}
	// Snapshot staging seals, then item writes refuse; partial cannot activate.
	rawExec(t, path,
		`INSERT INTO interop_snapshot (id, revision, instance_id, group_code, scope_digest, content_digest, observed_at, completeness, state, row_count, encoded_bytes, origin_side)
			VALUES (1, 1, 'inst-1', 'library', '`+dA+`', '`+dA+`', 100, 'partial', 'staging', 0, 0, 'remote')`,
		`INSERT INTO interop_snapshot_item (snapshot_id, ordinal, entity_kind, source_id, identity_digest, typed_observation, observation_digest)
			VALUES (1, 0, 'library', '11', '`+dA+`', '{}', '`+dB+`')`,
		`UPDATE interop_snapshot SET state = 'sealed', row_count = 1 WHERE id = 1`,
	)
	if err := rawExecRefused(t, path, `INSERT INTO interop_snapshot_item (snapshot_id, ordinal, entity_kind, source_id, identity_digest, typed_observation, observation_digest) VALUES (1, 1, 'library', '12', '`+dA+`', '{}', '`+dB+`')`); err == nil {
		t.Fatal("snapshot item write after seal accepted")
	}
	if err := rawExecRefused(t, path, `INSERT INTO interop_snapshot_active (instance_id, group_code, snapshot_id, snapshot_revision, scope_digest) VALUES ('inst-1', 'library', 1, 1, '`+dA+`')`); err == nil {
		t.Fatal("partial snapshot activated")
	}
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var b []byte
	for v > 0 {
		b = append([]byte{byte('0' + v%10)}, b...)
		v /= 10
	}
	if neg {
		b = append([]byte{'-'}, b...)
	}
	return string(b)
}
