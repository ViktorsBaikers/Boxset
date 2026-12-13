package library

import (
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// TestM05VersionState proves AC-008/009/023/024/025 (slice part): one slot's
// wanted standing, satisfaction, queue/file counts and indexer restrictions
// are projected from that slot's own facts only. Sibling slots never move,
// an empty restriction intersection pauses only the affected slot and writes
// no hold, spine windows never replace full counts, a private
// accepted-request need never moves the public projection, and verified
// missing coverage never changes standing intent.
func TestM05VersionState(t *testing.T) {
	ctx := t.Context()
	w := applyS2Eligible(t)
	movieTitle := w.titles["tmdb:603"]
	hd := w.slotID("tmdb:603", "hd")
	dc := w.slotID("tmdb:603", "dc")

	mustMovie(t, w.lib, hd, "on_disk", 700)
	if err := w.lib.RecordFile(ctx, FileRecord{SlotID: hd, RootKey: "movies", RelativePath: "Synthetic Movie A/hd.mkv", SizeBytes: 700}); err != nil {
		t.Fatalf("RecordFile: %v", err)
	}

	// Satisfied movie slot: own counts only.
	st, err := w.lib.ReadVersionState(ctx, hd)
	if err != nil {
		t.Fatalf("ReadVersionState hd: %v", err)
	}
	if st.Status != "satisfied" || !st.Standing || !st.Satisfied || st.OnDisk != 1 || st.Missing != 0 ||
		st.Files != 1 || st.SizeBytes != 700 || st.Episodes != 1 || st.Restrictions.Paused || len(st.Restrictions.Causes) != 0 {
		t.Fatalf("hd state = %+v, want satisfied standing with 1 file on disk", st)
	}
	// Sibling dc is still wanted-missing and untouched.
	dcState, err := w.lib.ReadVersionState(ctx, dc)
	if err != nil || dcState.Status != "wanted" || !dcState.Standing || dcState.OnDisk != 0 || dcState.Files != 0 {
		t.Fatalf("dc state = %+v err %v, want wanted sibling untouched", dcState, err)
	}

	// Series slot: full counts past the 24-mark spine window.
	seriesTitle, seriesSlots := mustSeries(t, w, "Series", "tvdb:9100", 30)
	sHD := seriesSlots[0]
	mustSet(t, w.lib, sHD, 1, true, "on_disk", 100)
	mustSet(t, w.lib, sHD, 2, true, "live", 0)
	sSt, err := w.lib.ReadVersionState(ctx, sHD)
	if err != nil {
		t.Fatalf("ReadVersionState series: %v", err)
	}
	if sSt.Episodes != 30 || sSt.SpineFull != 30 || len(sSt.Spine) > 24 || sSt.OnDisk != 1 || sSt.Missing != 28 || sSt.Live != 1 {
		t.Fatalf("series state = %+v, want 30 full counts, bounded spine, 1 on disk, 28 missing, 1 live", sSt)
	}
	if sSt.Status != "partial" || !sSt.Standing || sSt.Satisfied {
		t.Fatalf("series status = %q standing %v satisfied %v, want partial", sSt.Status, sSt.Standing, sSt.Satisfied)
	}
	// Independent recomputation from the slot's own rows.
	var oEpisodes, oOnDisk, oMissing, oSize int64
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*),
			COALESCE(SUM(state = 'on_disk'), 0), COALESCE(SUM(state = 'missing'), 0),
			COALESCE(SUM(size_bytes), 0) FROM slot_episode WHERE slot_id = ?`, int64(sHD)).
			Scan(&oEpisodes, &oOnDisk, &oMissing, &oSize)
	}); err != nil {
		t.Fatalf("oracle read: %v", err)
	}
	if sSt.Episodes != oEpisodes || sSt.OnDisk != oOnDisk || sSt.Missing != oMissing || sSt.SizeBytes != oSize {
		t.Fatalf("series state counts %d/%d/%d/%d, oracle %d/%d/%d/%d",
			sSt.Episodes, sSt.OnDisk, sSt.Missing, sSt.SizeBytes, oEpisodes, oOnDisk, oMissing, oSize)
	}
	_ = seriesTitle

	// Empty indexer intersection pauses only hd; reading writes no hold.
	movies, kids := w.libs["Movies"], w.libs["Kids"]
	if err := w.lib.SetLibraryIndexers(ctx, movies, []string{"idx-a", "idx-b"}); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetLibraryIndexers(ctx, kids, []string{"idx-c"}); err != nil {
		t.Fatal(err)
	}
	holdsBefore := queryInt(t, w.db, `SELECT count(*) FROM review_hold WHERE reason_code = 'restriction_empty_intersection'`)
	paused, err := w.lib.ReadVersionState(ctx, hd)
	if err != nil {
		t.Fatalf("ReadVersionState paused: %v", err)
	}
	if paused.Status != "restricted" || !paused.Restrictions.Paused || !paused.Restrictions.Restricted ||
		len(paused.Restrictions.Allowed) != 0 || !paused.Standing {
		t.Fatalf("paused state = %+v, want restricted with standing intent kept", paused)
	}
	wantSources := []string{fmt.Sprintf("library:%d", movies), fmt.Sprintf("library:%d", kids)}
	slices.Sort(wantSources)
	var gotSources []string
	for _, c := range paused.Restrictions.Causes {
		gotSources = append(gotSources, c.Source)
		if c.Reason != string(ReasonRestrictionEmptyIntersection) || len(c.Indexers) == 0 {
			t.Fatalf("cause = %+v, want restriction_empty_intersection with its indexers", c)
		}
	}
	slices.Sort(gotSources)
	if !slices.Equal(gotSources, wantSources) {
		t.Fatalf("cause sources = %v, want %v", gotSources, wantSources)
	}
	if got := queryInt(t, w.db, `SELECT count(*) FROM review_hold WHERE reason_code = 'restriction_empty_intersection'`); got != holdsBefore {
		t.Fatalf("projection wrote holds: %d -> %d, want read-only", holdsBefore, got)
	}
	// The dc sibling (Collector only) stays usable.
	dcAfter, err := w.lib.ReadVersionState(ctx, dc)
	if err != nil || dcAfter.Restrictions.Paused || dcAfter.Status != "wanted" {
		t.Fatalf("dc after sibling pause = %+v err %v, want still wanted", dcAfter, err)
	}
	// A shared indexer lifts the pause and names the intersection.
	if err := w.lib.SetLibraryIndexers(ctx, kids, []string{"idx-b", "idx-c"}); err != nil {
		t.Fatal(err)
	}
	lifted, err := w.lib.ReadVersionState(ctx, hd)
	if err != nil || lifted.Restrictions.Paused || !slices.Equal(lifted.Restrictions.Allowed, []string{"idx-b"}) || lifted.Status != "satisfied" {
		t.Fatalf("lifted = %+v err %v, want allowed [idx-b] satisfied", lifted, err)
	}
	if err := w.lib.SetLibraryIndexers(ctx, movies, nil); err != nil {
		t.Fatal(err)
	}
	if err := w.lib.SetLibraryIndexers(ctx, kids, nil); err != nil {
		t.Fatal(err)
	}

	// Private accepted-request need/revision churn never moves the public
	// projection: same whole state, same rollup revision.
	before, err := w.lib.ReadVersionState(ctx, hd)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO version_need
			(id, revision, slot_id, title_id, target_set_id, target_set_revision, state,
			 quality_policy_id, quality_revision, edition_state, source_kind, source_reference, source_revision)
			VALUES (?, 1, ?, ?, 1, 1, 'active', 1, 1, 'unknown', 'accepted_request', 'requester-1', 1)`,
			queryInt(t, w.db, `SELECT COALESCE(MAX(id),0)+1 FROM version_need`), int64(hd), int64(movieTitle)); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE version_policy SET needs_revision = needs_revision + 1 WHERE slot_id = ?`, int64(hd))
		return err
	}); err != nil {
		t.Fatalf("private need insert: %v", err)
	}
	afterPrivate, err := w.lib.ReadVersionState(ctx, hd)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, afterPrivate) {
		t.Fatalf("private need moved public state:\nbefore %+v\nafter  %+v", before, afterPrivate)
	}

	// Verified missing coverage changes the state, never standing intent:
	// the policy revision and wanted scope stay exactly as they were.
	polRev := before.Policy.Revision
	mustMovie(t, w.lib, hd, "missing", 0)
	missingSt, err := w.lib.ReadVersionState(ctx, hd)
	if err != nil {
		t.Fatal(err)
	}
	if missingSt.Status != "wanted" || missingSt.Satisfied || missingSt.Policy.Revision != polRev ||
		!missingSt.Standing || !missingSt.Policy.Wanted.Existing || missingSt.RollupRevision <= before.RollupRevision {
		t.Fatalf("missing state = %+v, want wanted at unchanged policy revision %d with moved rollup", missingSt, polRev)
	}
	dcFinal, err := w.lib.ReadVersionState(ctx, dc)
	if err != nil || !reflect.DeepEqual(dcState, dcFinal) {
		t.Fatalf("dc changed by hd work: %+v vs %+v err %v", dcFinal, dcState, err)
	}

	// Title list returns one state per slot in slot order; unknown slot refuses.
	list, err := w.lib.ListTitleVersionStates(ctx, movieTitle)
	if err != nil {
		t.Fatal(err)
	}
	if want := queryInt(t, w.db, `SELECT count(*) FROM slot WHERE title_id = ?`, int64(movieTitle)); len(list) != want {
		t.Fatalf("list len = %d, want %d slots", len(list), want)
	}
	for i := 1; i < len(list); i++ {
		if list[i].Policy.SlotID <= list[i-1].Policy.SlotID {
			t.Fatalf("list not in slot order: %+v", list)
		}
	}
	if _, err := w.lib.ReadVersionState(ctx, SlotID(999999999)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown slot err = %v, want ErrNotFound", err)
	}
}
