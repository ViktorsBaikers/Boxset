package library

import (
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestM05Retirement proves exact single-version standing-intent retirement:
// preview discloses the complete current loss via EvaluateProtection, accept
// binds preview/consequence/loss grant/history/execution atomically, history
// is preserved (never invented for intent-only retirement), an unchanged
// echo is suppressed, explicit renewal restores standing at a new
// retirement revision, and finite search state is never touched.
func TestM05Retirement(t *testing.T) {
	ctx := t.Context()
	w := applyS2Eligible(t)
	hd := w.slotID("tmdb:603", "hd")
	titleID := w.titles["tmdb:603"]
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: hd, RootKey: "movies", RelativePath: "Synthetic Movie A/hd.mkv", SizeBytes: 700}); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: hd, RootKey: "movies", RelativePath: "Synthetic Movie A/hd-alt.mkv", SizeBytes: 700}); err != nil {
		t.Fatal(err)
	}
	fileID := int64(queryInt(t, w.db, `SELECT id FROM file WHERE relative_path = 'Synthetic Movie A/hd.mkv'`))
	altID := int64(queryInt(t, w.db, `SELECT id FROM file WHERE relative_path = 'Synthetic Movie A/hd-alt.mkv'`))
	// Exhausted finite search: retirement must never refill or erase it.
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		return insertVersionPolicyRow(ctx, tx, int64(hd), int64(titleID), "unknown", nil, "movie", 1, 0, nil, nil, 1, 1, 1, int64(7), "exhausted")
	}); err != nil {
		t.Fatalf("seed version_policy: %v", err)
	}
	finite := func() (int64, string) {
		var id int64
		var st string
		if err := w.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT finite_search_id, finite_state FROM version_policy WHERE slot_id = ?`, int64(hd)).Scan(&id, &st)
		}); err != nil {
			t.Fatalf("finite read: %v", err)
		}
		return id, st
	}
	monitored := func() int { return queryInt(t, w.db, `SELECT monitored FROM slot WHERE id = ?`, int64(hd)) }
	retired := func() int { return queryInt(t, w.db, `SELECT retired FROM version_policy WHERE slot_id = ?`, int64(hd)) }
	retRev := func() int { return queryInt(t, w.db, `SELECT retirement_revision FROM version_policy WHERE slot_id = ?`, int64(hd)) }
	if monitored() != 1 {
		t.Fatalf("fixture slot monitored = %d, want standing intent", monitored())
	}

	need, _, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(101), SlotID: hd, TargetSetID: 1, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-1", SourceRevision: 1,
	})
	if err != nil {
		t.Fatalf("CreateNeed: %v", err)
	}
	keep, _, err := w.lib.CreateKeep(ctx, KeepCreate{
		RequestID: reqID(102), FileID: fileID,
		ArtifactIdentityDigest: strings.Repeat("a", 64), OwnerAuthorityRef: 1,
	})
	if err != nil {
		t.Fatalf("CreateKeep: %v", err)
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO version_coverage_witness
			(need_id, need_revision, file_id, publication_receipt_id, assignment_revision,
			 facts_revision, covered_target_set_id, covered_target_set_revision, state)
			VALUES (?, 1, ?, 1, 1, 1, 1, 1, 'satisfied')`, need.ID, fileID)
		return err
	}); err != nil {
		t.Fatalf("witness: %v", err)
	}
	// Genuine applicable history and an unrelated title's history.
	otherTitle := int64(queryInt(t, w.db, `SELECT min(id) FROM title WHERE id != ?`, int64(titleID)))
	var genuineHist, unrelatedHist int64
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		r, err := tx.ExecContext(ctx, `INSERT INTO movie_history (title_id, slot_id, kind, detail, created_at)
			VALUES (?, ?, 'grabbed', 'synthetic', 1)`, int64(titleID), int64(hd))
		if err != nil {
			return err
		}
		genuineHist, _ = r.LastInsertId()
		r, err = tx.ExecContext(ctx, `INSERT INTO movie_history (title_id, slot_id, kind, detail, created_at)
			VALUES (?, NULL, 'grabbed', 'synthetic', 1)`, otherTitle)
		if err != nil {
			return err
		}
		unrelatedHist, _ = r.LastInsertId()
		return nil
	}); err != nil {
		t.Fatalf("history seed: %v", err)
	}
	histCount := func() int { return queryInt(t, w.db, `SELECT count(*) FROM movie_history`) }
	if histCount() != 2 {
		t.Fatalf("history rows = %d, want 2 seeded", histCount())
	}

	mkGrant := func(req int, op int64, needs []int64) LossGrant {
		g, _, err := w.lib.CreateLossGrant(ctx, LossGrantCreate{
			RequestID: reqID(req), OperationNamespace: "library.movie_action", OperationID: op,
			NeedIDs: needs, KeepIDs: []int64{keep.ID}, ArtifactIDs: []int64{fileID, altID},
		})
		if err != nil {
			t.Fatalf("CreateLossGrant op %d: %v", op, err)
		}
		return g
	}
	mkExec := func(id int64) {
		hex64 := strings.Repeat("b", 64)
		if err := w.db.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `INSERT INTO auth_execution
				(id, installation_id, origin, operation_kind, operation_id, resource_kind, resource_id,
				 subject_kind, subject_key, subject_user_id, credential_kind, credential_revision,
				 permission_revision, identity_config_revision, restore_epoch, accepted_rights, payload_sha256, binding_sha256, expires_at, created_at)
				VALUES (?, '0123456789ab', 'user_execution', 'library.retire', ?, 'slot', ?,
				 'user', ?, 1, 'key', 1, 1, 1, 1, '{}', ?, ?, 4102444800, 1)`,
				id, id, int64(hd), strings.Repeat("c", 64), hex64, hex64)
			return err
		}); err != nil {
			t.Fatalf("execution %d: %v", id, err)
		}
	}
	accept := func(req int, p RetirementPreview, grant *int64, hist *int64, exec int64) (RetirementReceipt, error) {
		return w.lib.RetireVersion(ctx, RetirementAccept{
			RequestID: reqID(req), PreviewID: p.ID, PreviewRevision: p.Revision,
			ExecutionRef: exec, LossGrantID: grant, HistoryRef: hist,
			SourceKind: "owner", SourceIdentity: "owner-1",
		})
	}

	retRev0 := retRev()
	preview, err := w.lib.PreviewRetirement(ctx, RetirementPreviewInput{
		RequestID: reqID(103), SlotID: hd, OperationID: 1001,
		SourceKind: "owner", SourceIdentity: "owner-1",
	})
	if err != nil {
		t.Fatalf("PreviewRetirement: %v", err)
	}
	if !preview.Sealed || preview.ScopeKind != "entire_version" ||
		!slices.Equal(preview.LostNeeds, []int64{need.ID}) ||
		!slices.Equal(preview.KeptArtifacts, []int64{fileID}) || preview.AcceptedWork != 1 {
		t.Fatalf("preview = %+v, want sealed entire_version losing need %d keeping %d accepted 1", preview, need.ID, fileID)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_retirement_scope WHERE preview_id = ? AND entire_version = 1 AND existing = 1 AND future = 0`, preview.ID); got != 1 {
		t.Fatalf("persisted scope rows = %d, want 1 entire_version row", got)
	}

	// Prepared preview is not execution: without exact loss authorization
	// accept refuses and nothing changes.
	if _, err := accept(104, preview, nil, nil, 88); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("ungranted accept err = %v, want ErrRequestConflict", err)
	}
	grant := mkGrant(105, 1001, []int64{need.ID})
	mkExec(88)
	// Unrelated history rejects the whole accept; grant stays unconsumed.
	if _, err := accept(106, preview, &grant.ID, &unrelatedHist, 88); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("unrelated-history accept err = %v, want ErrRequestConflict", err)
	}
	if got := queryInt(t, w.db, `SELECT consumed FROM version_loss_grant WHERE id = ?`, grant.ID); got != 0 {
		t.Fatalf("grant consumed after refused accept = %d, want 0 (rollback)", got)
	}
	if monitored() != 1 || retired() != 0 || histCount() != 2 {
		t.Fatalf("refused accept mutated state: monitored=%d retired=%d history=%d", monitored(), retired(), histCount())
	}

	receipt, err := accept(107, preview, &grant.ID, &genuineHist, 88)
	if err != nil {
		t.Fatalf("RetireVersion: %v", err)
	}
	if receipt.HistoryRef == nil || *receipt.HistoryRef != genuineHist ||
		receipt.AcceptedWorkRetained != 1 || receipt.SuppressionRevision != int64(retRev0+1) {
		t.Fatalf("receipt = %+v, want genuine history ref, accepted 1, suppression rev %d", receipt, retRev0+1)
	}
	if monitored() != 0 || retired() != 1 || retRev() != retRev0+1 {
		t.Fatalf("after retire monitored=%d retired=%d retRev=%d, want 0/1/%d", monitored(), retired(), retRev(), retRev0+1)
	}
	if id, st := finite(); id != 7 || st != "exhausted" {
		t.Fatalf("finite after retire = %d/%s, want untouched 7/exhausted", id, st)
	}
	if histCount() != 2 {
		t.Fatalf("history rows after retire = %d, want 2 preserved unchanged", histCount())
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM file WHERE slot_id = ?`, int64(hd)); got != 2 {
		t.Fatalf("files after retire = %d, want 2 preserved (intent only)", got)
	}
	if got := queryInt(t, w.db, `SELECT consumed FROM version_loss_grant WHERE id = ?`, grant.ID); got != 1 {
		t.Fatalf("grant consumed = %d, want 1 bound to execution", got)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_retirement_suppression WHERE slot_id = ? AND active = 1 AND standing_intent_revision = ?`, int64(hd), retRev0); got != 1 {
		t.Fatalf("active suppressions at standing rev %d = %d, want 1", retRev0, got)
	}
	// Replay returns the original receipt; no duplicate suppression.
	again, err := accept(107, preview, &grant.ID, &genuineHist, 88)
	if err != nil || again.ID != receipt.ID {
		t.Fatalf("replay accept = %+v err %v, want original receipt %d", again, err, receipt.ID)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_retirement_suppression WHERE slot_id = ?`, int64(hd)); got != 1 {
		t.Fatalf("suppression rows after replay = %d, want 1", got)
	}

	// Unchanged echo from the same source is suppressed.
	if _, err := w.lib.PreviewRetirement(ctx, RetirementPreviewInput{
		RequestID: reqID(108), SlotID: hd, OperationID: 1002,
		SourceKind: "owner", SourceIdentity: "owner-1",
	}); !errors.Is(err, ErrRetirementSuppressed) {
		t.Fatalf("echo preview err = %v, want ErrRetirementSuppressed", err)
	}

	// Explicit renewed intent restores standing at a new retirement
	// revision, deactivates suppression, and never refills finite state.
	if _, err := w.lib.RenewRetirementIntent(ctx, RetirementRenew{RequestID: reqID(109), SlotID: hd}); err != nil {
		t.Fatalf("RenewRetirementIntent: %v", err)
	}
	if monitored() != 1 || retired() != 0 || retRev() != retRev0+2 {
		t.Fatalf("after renew monitored=%d retired=%d retRev=%d, want 1/0/%d", monitored(), retired(), retRev(), retRev0+2)
	}
	if id, st := finite(); id != 7 || st != "exhausted" {
		t.Fatalf("finite after renew = %d/%s, want untouched 7/exhausted", id, st)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_retirement_suppression WHERE slot_id = ? AND active = 1`, int64(hd)); got != 0 {
		t.Fatalf("active suppressions after renew = %d, want 0", got)
	}

	// Fresh preview after renewal; a need created after that preview
	// changes the consequence, so accepting the stale preview refuses.
	preview2, err := w.lib.PreviewRetirement(ctx, RetirementPreviewInput{
		RequestID: reqID(110), SlotID: hd, OperationID: 1003,
		SourceKind: "owner", SourceIdentity: "owner-1",
	})
	if err != nil || !preview2.Sealed {
		t.Fatalf("preview2 = %+v err %v, want sealed", preview2, err)
	}
	need2, _, err := w.lib.CreateNeed(ctx, NeedCreate{
		RequestID: reqID(111), SlotID: hd, TargetSetID: 2, TargetSetRevision: 1,
		QualityPolicyID: 1, QualityRevision: 1, SourceKind: "owner",
		SourceReference: "owner-2", SourceRevision: 1,
	})
	if err != nil {
		t.Fatalf("CreateNeed2: %v", err)
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO version_coverage_witness
			(need_id, need_revision, file_id, publication_receipt_id, assignment_revision,
			 facts_revision, covered_target_set_id, covered_target_set_revision, state)
			VALUES (?, 1, ?, 1, 1, 1, 2, 1, 'satisfied')`, need2.ID, fileID)
		return err
	}); err != nil {
		t.Fatalf("witness2: %v", err)
	}
	grant2 := mkGrant(112, 1003, []int64{need.ID})
	mkExec(89)
	if _, err := accept(113, preview2, &grant2.ID, nil, 89); !errors.Is(err, ErrRequestConflict) {
		t.Fatalf("stale-preview accept err = %v, want ErrRequestConflict", err)
	}
	if got := queryInt(t, w.db, `SELECT consumed FROM version_loss_grant WHERE id = ?`, grant2.ID); got != 0 {
		t.Fatalf("stale grant consumed = %d, want 0", got)
	}
	if monitored() != 1 || retired() != 0 {
		t.Fatalf("stale accept mutated standing: monitored=%d retired=%d", monitored(), retired())
	}

	// Series-preview pin: retirement scope binds the exact original
	// Series preview; intent-only (no history) succeeds with omitted ref.
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO scope_operation
			(id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed)
			VALUES (55, 1, ?, ?, '{}', 0, ?, 1)`, int64(titleID), int64(hd), strings.Repeat("d", 64))
		return err
	}); err != nil {
		t.Fatalf("series preview seed: %v", err)
	}
	pid, prev := int64(55), int64(1)
	preview3, err := w.lib.PreviewRetirement(ctx, RetirementPreviewInput{
		RequestID: reqID(114), SlotID: hd, OperationID: 1004,
		SourceKind: "owner", SourceIdentity: "owner-1",
		SeriesPreviewID: &pid, SeriesPreviewRevision: &prev,
	})
	if err != nil || !preview3.Sealed || preview3.ScopeKind != "series_previews" {
		t.Fatalf("series preview = %+v err %v, want sealed series_previews", preview3, err)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM version_retirement_scope WHERE preview_id = ? AND series_preview_id = 55 AND entire_version = 0`, preview3.ID); got != 1 {
		t.Fatalf("series scope pin rows = %d, want 1", got)
	}
	grant3 := mkGrant(115, 1004, []int64{need.ID, need2.ID})
	mkExec(90)
	receipt3, err := accept(116, preview3, &grant3.ID, nil, 90)
	if err != nil {
		t.Fatalf("series RetireVersion (no history): %v", err)
	}
	if receipt3.HistoryRef != nil {
		t.Fatalf("no-history receipt historyRef = %v, want omitted", *receipt3.HistoryRef)
	}
	if histCount() != 2 {
		t.Fatalf("history rows after intent-only retire = %d, want 2 (no invented event)", histCount())
	}
	if monitored() != 0 || retired() != 1 {
		t.Fatalf("after series retire monitored=%d retired=%d, want standing retired", monitored(), retired())
	}
	// Sibling slots of the title are untouched.
	for _, s := range w.slots("tmdb:603") {
		if s.ID != hd {
			if got := queryInt(t, w.db, `SELECT monitored FROM slot WHERE id = ?`, int64(s.ID)); got != 1 {
				t.Fatalf("sibling slot %d monitored = %d, want preserved 1", int64(s.ID), got)
			}
		}
	}
}
