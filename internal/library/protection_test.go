package library

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func reqID(n int) string { return fmt.Sprintf("%032x", n) }

// TestM05Protection proves AC-008/012/013/014/023/024/026 (slice part):
// removing the only satisfied artifact of an active need, or an exact-
// kept artifact, blocks; an exact loss grant for that precise operation
// allows; a mismatched grant, unknown coverage and stale target-set
// revision never allow. Need/keep creation bumps the slot set revisions
// (first insert included), replays return the original row, stale CAS
// refuses, and last-membership removal preserves needs/keeps untouched.
func TestM05Protection(t *testing.T) {
	ctx := t.Context()
	w := applyS2Eligible(t)
	hd := w.slotID("tmdb:603", "hd")
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: hd, RootKey: "movies", RelativePath: "Synthetic Movie A/hd.mkv", SizeBytes: 700}); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: hd, RootKey: "movies", RelativePath: "Synthetic Movie A/hd-alt.mkv", SizeBytes: 700}); err != nil {
		t.Fatal(err)
	}
	fileID := int64(queryInt(t, w.db, `SELECT id FROM file WHERE relative_path = 'Synthetic Movie A/hd.mkv'`))
	altID := int64(queryInt(t, w.db, `SELECT id FROM file WHERE relative_path = 'Synthetic Movie A/hd-alt.mkv'`))
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		return insertVersionPolicyRow(ctx, tx, int64(hd), int64(w.titles["tmdb:603"]), "unknown", nil, "movie", 1, 0, nil, nil, 1, 1, 1, nil, "none")
	}); err != nil {
		t.Fatalf("seed version_policy: %v", err)
	}

	needsRev0 := queryInt(t, w.db, `SELECT needs_revision FROM version_policy WHERE slot_id = ?`, int64(hd))
	need, status, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(1), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-1", SourceRevision: 1,
		AudioLanguages: []string{"en"}, SubtitleLanguages: []string{"fr"},
	})
	if err != nil || status != "created" || need.Revision != 1 || need.State != "active" {
		t.Fatalf("CreateNeed = %+v %q err %v, want created revision-1 active need", need, status, err)
	}
	if got := queryInt(t, w.db, `SELECT needs_revision FROM version_policy WHERE slot_id = ?`, int64(hd)); got != needsRev0+1 {
		t.Fatalf("needs_revision %d -> %d, want first-insert bump", needsRev0, got)
	}
	// Replay returns the original; changed payload on same request refuses.
	again, status, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(1), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-1", SourceRevision: 1,
		AudioLanguages: []string{"en"}, SubtitleLanguages: []string{"fr"},
	})
	if err != nil || status != "replayed" || again.ID != need.ID {
		t.Fatalf("replay = %+v %q err %v, want original need replayed", again, status, err)
	}
	if _, _, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(1), SlotID: hd, TargetSetID: 2, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-1", SourceRevision: 1,
	}); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("changed-payload replay err = %v, want ErrRequestConflict", err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_need WHERE slot_id = ?`, int64(hd)); got != 1 {
		t.Fatalf("needs after replays = %d, want exactly 1", got)
	}

	// Stale CAS refuses; current CAS updates and bumps the set revision.
	retired := "retired"
	if _, _, err := w.lib.UpdateNeed(ctx, need.ID, NeedUpdate{RequestID: reqID(2), ExpectedRevision: 99, State: &retired}); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("stale update err = %v, want ErrRequestConflict", err)
	}
	active := "active"
	updated, _, err := w.lib.UpdateNeed(ctx, need.ID, NeedUpdate{RequestID: reqID(3), ExpectedRevision: 1, State: &active})
	if err != nil || updated.Revision != 2 {
		t.Fatalf("UpdateNeed = %+v err %v, want revision 2", updated, err)
	}

	// Satisfied coverage solely via fileID (witness at current revision).
	insertWitness := func(needID, needRev, fid int64, state string) {
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO version_coverage_witness
				(need_id, need_revision, file_id, publication_receipt_id, assignment_revision,
				 facts_revision, covered_target_set_id, covered_target_set_revision, state)
				VALUES (?, ?, ?, 1, 1, 1, 1, 1, ?)`, needID, needRev, fid, state)
			return err
		}); err != nil {
			t.Fatalf("witness: %v", err)
		}
	}
	insertWitness(need.ID, 2, fileID, "satisfied")

	evaluate := func(in ProtectionInput) ProtectionResult {
		var res ProtectionResult
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			var err error
			res, err = w.lib.EvaluateProtection(ctx, tx, in)
			return err
		}); err != nil {
			t.Fatalf("EvaluateProtection: %v", err)
		}
		return res
	}
	res := evaluate(ProtectionInput{OperationID: 42, RemovedArtifacts: []int64{fileID}})
	if res.Decision != "block" || !slices.Equal(res.LostNeeds, []int64{need.ID}) || res.RemainingWanted != 1 {
		t.Fatalf("ungranted removal = %+v, want block losing need %d, remaining 1", res, need.ID)
	}

	// Exact keep on the same artifact blocks independently.
	keepsRev0 := queryInt(t, w.db, `SELECT keeps_revision FROM version_policy WHERE slot_id = ?`, int64(hd))
	keep, _, err := w.lib.CreateKeep(ctx, KeepCreate{
		RequestID: reqID(4), FileID: fileID,
		ArtifactIdentityDigest: strings.Repeat("a", 64), OwnerAuthorityRef: 1,
	})
	if err != nil || keep.Revision != 1 {
		t.Fatalf("CreateKeep = %+v err %v, want revision-1 keep", keep, err)
	}
	if got := queryInt(t, w.db, `SELECT keeps_revision FROM version_policy WHERE slot_id = ?`, int64(hd)); got != keepsRev0+1 {
		t.Fatalf("keeps_revision %d -> %d, want bump", keepsRev0, got)
	}
	res = evaluate(ProtectionInput{OperationID: 42, RemovedArtifacts: []int64{fileID}})
	if res.Decision != "block" || !slices.Equal(res.KeptArtifacts, []int64{fileID}) {
		t.Fatalf("exact-keep removal = %+v, want block naming kept artifact", res)
	}

	// Exact grant for operation 42 allows precisely this loss; another
	// operation, a stale target set, or no grant never reuse it.
	grant, _, err := w.lib.CreateLossGrant(ctx, LossGrantCreate{
		RequestID: reqID(5), OperationNamespace: "client.removal", OperationID: 42,
		NeedIDs: []int64{need.ID}, KeepIDs: []int64{keep.ID}, ArtifactIDs: []int64{fileID},
	})
	if err != nil || !grant.Consumed && grant.ProtectedSetDigest == "" {
		t.Fatalf("CreateLossGrant = %+v err %v, want unconsumed digested grant", grant, err)
	}
	res = evaluate(ProtectionInput{OperationID: 42, OperationNamespace: "client.removal",
		RemovedArtifacts: []int64{fileID}, LossGrantID: &grant.ID})
	if res.Decision != "allow" || len(res.LostNeeds) != 1 || len(res.KeptArtifacts) != 1 {
		t.Fatalf("granted removal = %+v, want allow with disclosed loss", res)
	}
	res = evaluate(ProtectionInput{OperationID: 43, OperationNamespace: "client.removal",
		RemovedArtifacts: []int64{fileID}, LossGrantID: &grant.ID})
	if res.Decision != "block" {
		t.Fatalf("wrong-operation grant = %+v, want block", res)
	}
	res = evaluate(ProtectionInput{OperationID: 42, AcceptedTargetSetID: 1, AcceptedTargetSetRevision: 99,
		RemovedArtifacts: []int64{fileID}, LossGrantID: &grant.ID})
	if res.Decision != "unknown" || !slices.Equal(res.Reason, []string{"stale_target_set"}) {
		t.Fatalf("stale target set = %+v, want unknown stale_target_set", res)
	}
	// Independent safe work proceeds: removing an unprotected artifact.
	res = evaluate(ProtectionInput{OperationID: 44, RemovedArtifacts: []int64{altID}})
	if res.Decision != "allow" || len(res.LostNeeds) != 0 {
		t.Fatalf("safe removal = %+v, want allow with no losses", res)
	}
	// Overbound scope fails closed.
	big := make([]int64, 501)
	for i := range big {
		big[i] = 1
	}
	res = evaluate(ProtectionInput{OperationID: 45, RemovedArtifacts: big})
	if res.Decision != "unknown" || !slices.Equal(res.Reason, []string{"selection_too_large"}) {
		t.Fatalf("overbound = %+v, want unknown selection_too_large", res)
	}

	// Unknown coverage on a second active need blocks as unknown.
	need2, _, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(6), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "standing_interest",
		SourceReference: "interest-1", SourceRevision: 1,
	})
	if err != nil {
		t.Fatalf("CreateNeed2: %v", err)
	}
	insertWitness(need2.ID, 1, fileID, "unknown")
	res = evaluate(ProtectionInput{OperationID: 46, RemovedArtifacts: []int64{fileID}})
	if res.Decision != "unknown" || !slices.Equal(res.Reason, []string{"coverage_unknown"}) {
		t.Fatalf("unknown coverage = %+v, want unknown coverage_unknown", res)
	}
	// A need also satisfied outside the removed set is not lost.
	need3, _, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(7), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-3", SourceRevision: 1,
	})
	if err != nil {
		t.Fatalf("CreateNeed3: %v", err)
	}
	insertWitness(need3.ID, 1, fileID, "satisfied")
	insertWitness(need3.ID, 1, altID, "satisfied")
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM version_coverage_witness WHERE need_id = ? AND state = 'unknown'`, need2.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	res = evaluate(ProtectionInput{OperationID: 47, RemovedArtifacts: []int64{fileID}})
	if slices.Contains(res.LostNeeds, need3.ID) {
		t.Fatalf("re-satisfied need lost = %+v, want candidate coverage to preserve it", res)
	}

	// Consumption stores the exact execution once; a second refuses.
	hex64 := strings.Repeat("b", 64)
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO auth_execution
			(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
			 subject_kind, subject_key, subject_user_id, credential_kind, credential_revision,
			 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
			VALUES (77, '0123456789ab', 'user_execution', 'client.removal', 42, 'file', ?, 'user', ?, 1, 'key', 1, 1, 1, 1, '{}', ?, ?, 4102444800, 1)`,
			fileID, strings.Repeat("c", 64), hex64, hex64)
		if err != nil {
			return err
		}
		return w.lib.ConsumeLossGrantTx(ctx, tx, grant.ID, 77)
	}); err != nil {
		t.Fatalf("ConsumeLossGrantTx: %v", err)
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		return w.lib.ConsumeLossGrantTx(ctx, tx, grant.ID, 77)
	}); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("second consume err = %v, want ErrRequestConflict", err)
	}
	// A consumed grant no longer authorizes a fresh evaluation.
	res = evaluate(ProtectionInput{OperationID: 42, OperationNamespace: "client.removal",
		RemovedArtifacts: []int64{fileID}, LossGrantID: &grant.ID})
	if res.Decision != "block" {
		t.Fatalf("consumed grant = %+v, want block", res)
	}

	// Keep release CAS + keeps/revision bump, stale refuses.
	released := "released"
	if _, _, err := w.lib.UpdateKeep(ctx, keep.ID, KeepUpdate{RequestID: reqID(8), ExpectedRevision: 99, State: &released}); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("stale keep update err = %v, want ErrRequestConflict", err)
	}
	rel, _, err := w.lib.UpdateKeep(ctx, keep.ID, KeepUpdate{RequestID: reqID(9), ExpectedRevision: 1, State: &released})
	if err != nil || rel.Revision != 2 || rel.State != "released" {
		t.Fatalf("UpdateKeep = %+v err %v, want released revision 2", rel, err)
	}

	// Last-membership removal preserves every need/keep/reference (P-01).
	needsBefore := queryInt(t, w.db, `SELECT count(*) FROM version_need WHERE slot_id = ? AND state = 'active'`, int64(hd))
	keepsBefore := queryInt(t, w.db, `SELECT count(*) FROM version_exact_keep WHERE file_id = ? AND state = 'released'`, fileID)
	movies := w.libs["Movies"]
	titleID := w.titles["tmdb:603"]
	if err := w.lib.RemoveMembership(ctx, movies, titleID); err != nil {
		t.Fatalf("RemoveMembership: %v", err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_need WHERE slot_id = ? AND state = 'active'`, int64(hd)); got != needsBefore {
		t.Fatalf("needs after membership removal = %d, want %d preserved", got, needsBefore)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_exact_keep WHERE file_id = ? AND state = 'released'`, fileID); got != keepsBefore {
		t.Fatalf("keeps after membership removal = %d, want %d preserved", got, keepsBefore)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM file WHERE id = ?`, fileID); got != 1 {
		t.Fatalf("file after membership removal = %d, want preserved", got)
	}
}
