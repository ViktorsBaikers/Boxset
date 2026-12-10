package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const wantedEvalAt = int64(1700000000) // 2023-11-14 UTC

type wantedWorld struct {
	db       *store.DB
	lib      *Library
	seq      int64
	evidence map[int64]string
}

func newWantedWorld(t *testing.T) *wantedWorld {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "wanted.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &wantedWorld{db: db, lib: New(db), evidence: map[int64]string{}}
	w.exec(t, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:101', 'series', 'Wanted Show')`)
	w.exec(t, `INSERT INTO series_authority
		(title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
		VALUES (1, 3, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (11, 1, 'uhd', 'UHD', 'UHD-2160p', 0, 'local', 1, 'en', 'en')`)
	return w
}

func (w *wantedWorld) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func (w *wantedWorld) execTx(t *testing.T, fn func(tx *sql.Tx) error) {
	t.Helper()
	if err := w.db.Write(t.Context(), fn); err != nil {
		t.Fatal(err)
	}
}

// episode seeds one canonical episode and its two slot rows. monitored10/11
// and states are per slot.
func (w *wantedWorld) episode(t *testing.T, id int64, season, number int, precision, date, zone string, utc int64, mon10, mon11 bool, state10, state11 string) {
	t.Helper()
	var utcArg, dateArg, zoneArg any
	if precision == AirInstant {
		utcArg = utc
	}
	if precision == AirDate {
		dateArg = date
	}
	if zone != "" {
		zoneArg = zone
	}
	w.exec(t, `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?)`, id, id, season, number, utcArg, precision, dateArg, zoneArg)
	w.exec(t, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
		VALUES (10, ?, 1, ?, ?, ?, 0, ?)`, id, id, b2i(mon10), state10, utcArg)
	w.exec(t, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
		VALUES (11, ?, 1, ?, ?, ?, 0, ?)`, id, id, b2i(mon11), state11, utcArg)
}

func (w *wantedWorld) part(t *testing.T, partID, episodeID int64, label string) {
	t.Helper()
	w.exec(t, `INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence)
		VALUES (?, 1, ?, 1, ?, '{}')`, partID, episodeID, label)
}

func (w *wantedWorld) requirement(t *testing.T, episodeID int64, knowledge string) {
	t.Helper()
	w.exec(t, `INSERT INTO episode_requirement (episode_id, title_id, mapping_revision, knowledge, revision)
		VALUES (?, 1, 1, ?, 1)`, episodeID, knowledge)
}

// fileWithReceipt seeds one file and its verified publication receipt with
// the committed library linkage, returning the decimal receipt reference.
func (w *wantedWorld) fileWithReceipt(t *testing.T, fileID, slotID, size int64, quality, group, path string) string {
	t.Helper()
	w.exec(t, `INSERT INTO file (id, slot_id, root_key, relative_path, size_bytes, quality, edition, release_group)
		VALUES (?, ?, 'media', ?, ?, ?, '', ?)`, fileID, slotID, path, size, quality, group)
	return w.receiptFor(t, fileID, path, true, true)
}

func (w *wantedWorld) receiptFor(t *testing.T, fileID int64, path string, verified, linked bool) string {
	t.Helper()
	w.seq++
	opID := 1000 + w.seq
	evidence := fmt.Sprintf("%064x", fileID*7+w.seq)
	if _, done := w.evidence[fileID]; !done {
		w.evidence[fileID] = evidence
	}
	var receiptID int64
	err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_file_operation
			(id, revision, work_kind, state, authority_id, source_root, source_path, destination_root, destination_path, created_at, updated_at)
			VALUES (?, 1, 'import', 'committed', 0, 'media', 'in/a.mkv', 'media', ?, 1, 1)`, opID, path); err != nil {
			return err
		}
		res, err := tx.ExecContext(t.Context(), `INSERT INTO fileplace_publication_receipt
			(operation_id, work_kind, file_id, source_root, source_path, destination_root, destination_path, transfer_mode,
			 bytes_read, bytes_written, sha256, state, verified_at, committed_at)
			VALUES (?, 'import', ?, 'media', 'in/a.mkv', 'media', ?, 'copy', 1, 1, ?, ?, 1, 1)`,
			opID, fileID, path, evidence, map[bool]string{true: "verified", false: "unknown"}[verified])
		if err != nil {
			return err
		}
		receiptID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		if linked {
			_, err = tx.ExecContext(t.Context(), `INSERT INTO library_publication_link
				(receipt_id, operation_id, file_id, selection_id, selection_revision, selected_file_id, evidence_sha256, committed_at) VALUES (?, ?, ?, ?, 1, ?, ?, 1)`,
				receiptID, opID, fileID, selectionIDFor(fileID), fileID, evidence)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%d", receiptID)
}

func (w *wantedWorld) commitLink(t *testing.T, link CoverageLink) error {
	t.Helper()
	return w.db.Write(t.Context(), func(tx *sql.Tx) error {
		return CommitCoverageLink(t.Context(), tx, link)
	})
}

func (w *wantedWorld) commitBatch(t *testing.T, links []CoverageLink) error {
	t.Helper()
	return w.db.Write(t.Context(), func(tx *sql.Tx) error {
		return CommitCoverageLinks(t.Context(), tx, links)
	})
}

func (w *wantedWorld) sync(t *testing.T, slotID int64) {
	t.Helper()
	w.execTx(t, func(tx *sql.Tx) error {
		return SyncSeriesWantedProjection(t.Context(), tx, 1, slotID, wantedEvalAt, "UTC")
	})
}

func (w *wantedWorld) count(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), query, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// observe installs one active episode observation header carrying the same
// air scalars as the episode, under the given eligibility and expiry.
func (w *wantedWorld) observe(t *testing.T, episodeID int64, eligibility string, expiresAt int64) {
	t.Helper()
	w.execTx(t, func(tx *sql.Tx) error {
		var prec string
		var date, zone sql.NullString
		var utc sql.NullInt64
		if err := tx.QueryRowContext(t.Context(),
			`SELECT air_precision, air_source_date, air_utc, air_source_zone FROM episode WHERE id = ?`, episodeID).
			Scan(&prec, &date, &utc, &zone); err != nil {
			return err
		}
		res, err := tx.ExecContext(t.Context(), `
			INSERT INTO episode_metadata_observation
				(revision, title_id, episode_id, provider, provider_id, air_precision, air_source_date, air_utc_seconds, air_source_zone,
				 payload, origin, admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision, acquired_at, expires_at)
			VALUES (1, 1, ?, 'tmdb', ?, ?, ?, ?, ?, '{}', 'source', 'test', 1, 1, ?, 1, ?, ?)`,
			episodeID, fmt.Sprintf("%d", episodeID), prec, date, utc, zone, eligibility, wantedEvalAt-100000, nullableExpiry(expiresAt))
		if err != nil {
			return err
		}
		obsID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `
			INSERT INTO episode_metadata_active (episode_id, title_id, observation_id, observation_revision)
			VALUES (?, 1, ?, 1)`, episodeID, obsID); err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `UPDATE episode SET air_observation_id = ?, air_observation_revision = 1 WHERE id = ?`, obsID, episodeID)
		return err
	})
}

func nullableExpiry(v int64) any {
	if v == 0 {
		return nil
	}
	return v
}

// coverageScenario builds the shared two-slot scenario. Slot 10: ep1 fully
// covered by pack file 100 (also ep2), ep5 link with unknown knowledge,
// ep6 covered by two distinct files. Slot 11: ep1 video only (partial).
func coverageScenario(t *testing.T) (*wantedWorld, map[string]string) {
	t.Helper()
	w := newWantedWorld(t)
	w.episode(t, 1, 1, 1, AirInstant, "", "", wantedEvalAt-10000, true, true, "missing", "missing")
	w.episode(t, 2, 1, 2, AirInstant, "", "", wantedEvalAt+10000, true, false, "missing", "missing")
	w.episode(t, 3, 2, 1, AirDate, "2023-01-01", "", 0, true, true, "missing", "missing")
	w.episode(t, 4, 2, 2, AirDate, "2024-01-01", "", 0, true, false, "missing", "missing")
	w.episode(t, 5, 1, 3, AirUnknown, "", "", 0, true, false, "missing", "missing")
	w.episode(t, 6, 0, 1, AirDate, "2023-06-01", "", 0, true, false, "missing", "missing")
	w.episode(t, 7, 2, 3, AirInstant, "", "", wantedEvalAt, true, false, "missing", "missing")
	w.episode(t, 8, 1, 4, AirDate, "2023-11-14", "", 0, true, false, "missing", "missing")
	for _, p := range []struct {
		id, ep int64
		label  string
	}{
		{901, 1, "video"}, {902, 1, "subtitle"}, {903, 2, "video"}, {904, 3, "video"},
		{905, 4, "video"}, {906, 5, "video"}, {907, 6, "video"}, {910, 6, "subtitle"},
		{908, 7, "video"}, {909, 8, "video"},
	} {
		w.part(t, p.id, p.ep, p.label)
	}
	for ep := int64(1); ep <= 8; ep++ {
		knowledge := "known"
		if ep == 5 {
			knowledge = "unknown"
		}
		w.requirement(t, ep, knowledge)
	}
	refs := map[string]string{}
	refs["f100"] = w.fileWithReceipt(t, 100, 10, 1000, "bluray-1080p", "GROUPA", "media/pack.mkv")
	refs["f101"] = w.fileWithReceipt(t, 101, 10, 200, "", "", "media/ep5.mkv")
	refs["f102"] = w.fileWithReceipt(t, 102, 10, 500, "webdl-1080p", "GROUPB", "media/ep6.mkv")
	refs["f103"] = w.fileWithReceipt(t, 103, 10, 1000, "bluray-1080p", "GROUPA", "media/ep6-sub.mkv")
	refs["f110"] = w.fileWithReceipt(t, 110, 11, 700, "bluray-2160p", "GROUPA", "media/uhd-ep1.mkv")
	w.fixRollup(t)
	return w, refs
}

// fixRollup recomputes the rollup counters from the seeded slot_episode
// rows, as the production slot-state writers would have maintained them.
func (w *wantedWorld) fixRollup(t *testing.T) {
	t.Helper()
	for _, slot := range []int64{10, 11} {
		w.exec(t, `UPDATE title_rollup SET
			episodes = (SELECT count(*) FROM slot_episode WHERE slot_id = ?),
			monitored = (SELECT COALESCE(sum(monitored), 0) FROM slot_episode WHERE slot_id = ?),
			on_disk = (SELECT count(*) FROM slot_episode WHERE slot_id = ? AND state = 'on_disk'),
			missing = (SELECT count(*) FROM slot_episode WHERE slot_id = ? AND state = 'missing'),
			size_bytes = (SELECT COALESCE(sum(size_bytes), 0) FROM slot_episode WHERE slot_id = ?),
			spine_full = (SELECT count(*) FROM slot_episode WHERE slot_id = ?),
			spine_omitted = (SELECT count(*) FROM slot_episode WHERE slot_id = ?)
			WHERE slot_id = ?`, slot, slot, slot, slot, slot, slot, slot, slot)
	}
}

func selectionIDFor(fileID int64) int64 { return 7000 + fileID }

func linkFor(titleID, slotID, epID, partID, fileID int64, ref string) CoverageLink {
	return CoverageLink{TitleID: titleID, SlotID: slotID, EpisodeID: epID, PartID: partID,
		FileID: fileID, SelectionID: selectionIDFor(fileID), SelectionRevision: 1, SelectedFileID: fileID,
		PublicationReceiptRef: ref, SelectionMemberRef: fmt.Sprintf("%d:1:%d", selectionIDFor(fileID), fileID), MappingRevision: 1}
}

func commitScenarioLinks(t *testing.T, w *wantedWorld, refs map[string]string) {
	t.Helper()
	// One pack batch: file 100 spans ep1 (S1) and ep2 (S1); file 102/103
	// cover the two parts of ep6 (S0).
	if err := w.commitBatch(t, []CoverageLink{
		linkFor(1, 10, 1, 901, 100, refs["f100"]),
		linkFor(1, 10, 1, 902, 100, refs["f100"]),
		linkFor(1, 10, 2, 903, 100, refs["f100"]),
		linkFor(1, 10, 5, 906, 101, refs["f101"]),
		linkFor(1, 10, 6, 907, 102, refs["f102"]),
		linkFor(1, 10, 6, 910, 103, refs["f103"]),
		linkFor(1, 11, 1, 901, 110, refs["f110"]),
	}); err != nil {
		t.Fatalf("commit scenario links: %v", err)
	}
	w.sync(t, 10)
	w.sync(t, 11)
}

func wantedRowByID(t *testing.T, w *wantedWorld, slotID, episodeID int64) WantedRow {
	t.Helper()
	page, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: slotID, Limit: 500, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range page.Items {
		if row.EpisodeID == episodeID {
			return row
		}
	}
	t.Fatalf("episode %d missing from slot %d page", episodeID, slotID)
	return WantedRow{}
}

func TestSeriesCoverage(t *testing.T) {
	t.Run("TrustedReceipt", func(t *testing.T) {
		w, refs := coverageScenario(t)
		good := linkFor(1, 10, 1, 901, 100, refs["f100"])
		if err := w.commitLink(t, good); err != nil {
			t.Fatalf("verified receipt refused: %v", err)
		}
		if n := w.count(t, `SELECT count(*) FROM episode_file_part WHERE episode_id = 1 AND required_part_id = 901`); n != 1 {
			t.Fatalf("link rows = %d, want 1", n)
		}
		// Duplicate identical commit is a no-op.
		if err := w.commitLink(t, good); err != nil {
			t.Fatalf("duplicate commit refused: %v", err)
		}
		if n := w.count(t, `SELECT count(*) FROM episode_file_part WHERE episode_id = 1 AND required_part_id = 901`); n != 1 {
			t.Fatalf("duplicate wrote a row: %d", n)
		}
		// Conflicting duplicate (different file) refuses and writes nothing.
		conflict := good
		conflict.FileID = 101
		conflict.SelectionID = selectionIDFor(101)
		conflict.SelectedFileID = 101
		conflict.PublicationReceiptRef = refs["f101"]
		if err := w.commitLink(t, conflict); !errors.Is(err, ErrCoverageConflict) {
			t.Fatalf("conflicting duplicate = %v, want ErrCoverageConflict", err)
		}
		// File existence alone, an unverified receipt, a receipt attested
		// for another file, and a verified receipt with no committed
		// linkage each refuse.
		unverified := w.receiptFor(t, 101, "media/ep5.mkv", false, true)
		if err := w.commitLink(t, linkFor(1, 10, 3, 904, 101, unverified)); !errors.Is(err, ErrCoverageReceipt) {
			t.Fatalf("unverified receipt = %v, want ErrCoverageReceipt", err)
		}
		unlinked := w.receiptFor(t, 101, "media/ep5.mkv", true, false)
		if err := w.commitLink(t, linkFor(1, 10, 3, 904, 101, unlinked)); !errors.Is(err, ErrCoverageReceipt) {
			t.Fatalf("unlinked receipt = %v, want ErrCoverageReceipt", err)
		}
		if err := w.commitLink(t, linkFor(1, 10, 3, 904, 101, refs["f100"])); !errors.Is(err, ErrCoverageReceipt) {
			t.Fatalf("other-file receipt = %v, want ErrCoverageReceipt", err)
		}
		if err := w.commitLink(t, linkFor(1, 10, 3, 904, 101, "caller-asserted")); !errors.Is(err, ErrCoverageReceipt) {
			t.Fatalf("caller flag = %v, want ErrCoverageReceipt", err)
		}
		if n := w.count(t, `SELECT count(*) FROM episode_file_part WHERE episode_id = 3`); n != 0 {
			t.Fatalf("refused receipts wrote %d links", n)
		}
		// Stale mapping and cross-slot file leakage refuse.
		stale := linkFor(1, 10, 3, 904, 101, refs["f101"])
		stale.MappingRevision = 99
		if err := w.commitLink(t, stale); !errors.Is(err, ErrCoverageConflict) {
			t.Fatalf("stale mapping = %v, want ErrCoverageConflict", err)
		}
		if err := w.commitLink(t, linkFor(1, 11, 3, 904, 101, refs["f101"])); !errors.Is(err, ErrCoverageConflict) {
			t.Fatalf("cross-slot file = %v, want ErrCoverageConflict", err)
		}
		// Wrong typed member against a verified receipt for this file refuses
		// with zero writes.
		wrongMember := linkFor(1, 10, 3, 904, 101, refs["f101"])
		wrongMember.SelectionID = 999999
		if err := w.commitLink(t, wrongMember); !errors.Is(err, ErrCoverageReceipt) {
			t.Fatalf("wrong member = %v, want ErrCoverageReceipt", err)
		}
		if n := w.count(t, `SELECT count(*) FROM episode_file_part WHERE episode_id = 3`); n != 0 {
			t.Fatalf("wrong-member commit wrote %d links", n)
		}
		// Evidence-digest form of the same receipt attests, and replaying it
		// is a no-op.
		byEvidence := linkFor(1, 10, 3, 904, 101, w.evidence[101])
		if err := w.commitLink(t, byEvidence); err != nil {
			t.Fatalf("evidence-form receipt refused: %v", err)
		}
		if err := w.commitLink(t, byEvidence); err != nil {
			t.Fatalf("evidence-form replay refused: %v", err)
		}
		if n := w.count(t, `SELECT count(*) FROM episode_file_part WHERE episode_id = 3 AND required_part_id = 904`); n != 1 {
			t.Fatalf("evidence-form rows = %d, want 1", n)
		}
	})
	t.Run("PartialPartsNotAvailable", func(t *testing.T) {
		w, refs := coverageScenario(t)
		if err := w.commitLink(t, linkFor(1, 10, 1, 901, 100, refs["f100"])); err != nil {
			t.Fatal(err)
		}
		w.sync(t, 10)
		row := wantedRowByID(t, w, 10, 1)
		if row.Available || row.State != WantedPartial || !row.Remaining {
			t.Fatalf("partial row = %+v, want unavailable partial remaining", row)
		}
		if err := w.commitLink(t, linkFor(1, 10, 1, 902, 100, refs["f100"])); err != nil {
			t.Fatal(err)
		}
		row = wantedRowByID(t, w, 10, 1)
		if !row.Available || row.State != WantedAvailable || row.Remaining {
			t.Fatalf("complete row = %+v, want available", row)
		}
	})
	t.Run("PackBatch", func(t *testing.T) {
		w, refs := coverageScenario(t)
		before := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`)
		batch := []CoverageLink{
			linkFor(1, 10, 1, 901, 100, refs["f100"]),
			linkFor(1, 10, 1, 902, 100, refs["f100"]),
			linkFor(1, 10, 2, 903, 100, refs["f100"]),
			linkFor(1, 10, 1, 901, 100, refs["f100"]), // identical duplicate collapses
		}
		batchBefore := append([]CoverageLink{}, batch...)
		if err := w.commitBatch(t, batch); err != nil {
			t.Fatalf("pack batch refused: %v", err)
		}
		for i := range batchBefore {
			if batch[i] != batchBefore[i] {
				t.Fatalf("commit mutated caller slice at %d", i)
			}
		}
		if n := w.count(t, `SELECT count(DISTINCT file_id) FROM episode_file_part WHERE slot_id = 10`); n != 1 {
			t.Fatalf("pack files = %d, want the one spanning file", n)
		}
		after := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`)
		if after-before > 1 {
			t.Fatalf("coverage revision moved %d times in one batch commit, want at most 1", after-before)
		}
		// A conflicting duplicate inside one batch refuses the batch.
		bad := []CoverageLink{
			linkFor(1, 10, 3, 904, 101, refs["f101"]),
			linkFor(1, 10, 3, 904, 100, refs["f100"]),
		}
		if err := w.commitBatch(t, bad); !errors.Is(err, ErrCoverageConflict) {
			t.Fatalf("conflicting batch = %v, want ErrCoverageConflict", err)
		}
		if n := w.count(t, `SELECT count(*) FROM episode_file_part WHERE episode_id = 3`); n != 0 {
			t.Fatalf("refused batch wrote %d links", n)
		}
	})
	t.Run("NoOpNoChurn", func(t *testing.T) {
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		pageBefore, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 500, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		revBefore := w.count(t, `SELECT row_revision FROM series_wanted_projection WHERE slot_id = 10 AND episode_id = 1`)
		// Duplicate commit and a redundant sync churn nothing.
		if err := w.commitLink(t, linkFor(1, 10, 1, 901, 100, refs["f100"])); err != nil {
			t.Fatal(err)
		}
		w.sync(t, 10)
		pageAfter, err := w.lib.Wanted(context.Background(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 500, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if pageAfter.CollectionRevision != pageBefore.CollectionRevision || pageAfter.CoverageRevision != pageBefore.CoverageRevision {
			t.Fatalf("revisions churned on no-op: %d/%d -> %d/%d", pageBefore.CollectionRevision, pageBefore.CoverageRevision, pageAfter.CollectionRevision, pageAfter.CoverageRevision)
		}
		if rev := w.count(t, `SELECT row_revision FROM series_wanted_projection WHERE slot_id = 10 AND episode_id = 1`); rev != revBefore {
			t.Fatalf("row revision churned: %d -> %d", revBefore, rev)
		}
	})
	t.Run("HeaderGateDenied", func(t *testing.T) {
		for _, eligibility := range []string{"expired", "terminated", "unknown"} {
			w, refs := coverageScenario(t)
			commitScenarioLinks(t, w, refs)
			w.observe(t, 1, eligibility, wantedEvalAt-100)
			w.observe(t, 7, "current", wantedEvalAt+100000)
			row := wantedRowByID(t, w, 10, 1)
			if row.Air.Precision != AirUnknown || row.Air.SourceDate != "" || row.Air.SourceUTC != 0 || row.Released.Known {
				t.Fatalf("%s: facet present in %+v", eligibility, row)
			}
			if !row.Available || row.Desired != true || row.Remaining {
				t.Fatalf("%s: independent coverage dropped: %+v", eligibility, row)
			}
			// Current header on ep7 keeps its facet; earliest deadline is
			// the denied ep1 header's expiry is not applicable, ep7's is.
			row7 := wantedRowByID(t, w, 10, 7)
			if row7.Air.Precision != AirInstant || !row7.Released.Known || !row7.Released.Value {
				t.Fatalf("%s: current facet lost: %+v", eligibility, row7)
			}
			stats, err := w.lib.SeriesSlotStatistics(t.Context(), SeriesStatisticsScope{TitleID: 1, SlotIDs: []int64{10}, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
			if err != nil {
				t.Fatal(err)
			}
			if stats[0].DownloadedEpisodes != 3 {
				t.Fatalf("%s: downloaded = %d, want 3 (coverage survives gate)", eligibility, stats[0].DownloadedEpisodes)
			}
			if stats[0].PreviousAiring == nil || stats[0].PreviousAiring.SourceUTC != wantedEvalAt {
				t.Fatalf("%s: previous airing = %+v, want ep7 instant at boundary", eligibility, stats[0].PreviousAiring)
			}
		}
		// Earliest applicable deadline: ep1 current expiring first denies
		// at and after it; ep7 current with a later deadline keeps facet.
		w, refs := coverageScenario(t)
		commitScenarioLinks(t, w, refs)
		w.observe(t, 1, "current", wantedEvalAt-5)
		w.observe(t, 7, "current", wantedEvalAt+5000)
		row := wantedRowByID(t, w, 10, 1)
		if row.Air.Precision == AirInstant {
			t.Fatalf("past earliest deadline kept facet: %+v", row)
		}
		page, err := w.lib.Wanted(t.Context(), WantedQuery{TitleID: 1, SlotID: 10, Limit: 500, EvaluatedAt: wantedEvalAt, EvaluationZone: "UTC"})
		if err != nil {
			t.Fatal(err)
		}
		if page.EarliestDeadline == nil || *page.EarliestDeadline != wantedEvalAt+5000 {
			t.Fatalf("earliest deadline = %v, want %d", page.EarliestDeadline, wantedEvalAt+5000)
		}
		// Stored-current unaffected by a revision move.
		w.exec(t, `UPDATE episode_metadata_observation SET eligibility_revision = 9, admission_revision = 9 WHERE episode_id = 7`)
		if row := wantedRowByID(t, w, 10, 7); row.Air.Precision != AirInstant {
			t.Fatalf("stored-current with moved revision lost facet: %+v", row)
		}
		// Foreign title header does not deny this title.
		w.exec(t, `INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tmdb:202', 'series', 'Foreign')`)
		w.exec(t, `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision) VALUES (901, 2, 1, 1, 1, ?, 'instant')`, wantedEvalAt-100)
		w.execTx(t, func(tx *sql.Tx) error {
			res, err := tx.ExecContext(t.Context(), `INSERT INTO episode_metadata_observation
				(revision, title_id, episode_id, provider, provider_id, air_precision, air_utc_seconds, payload, origin, eligibility, eligibility_revision, acquired_at, expires_at)
				VALUES (1, 2, 901, 'tmdb', '901', 'instant', ?, '{}', 'source', 'terminated', 1, 1, ?)`, wantedEvalAt-100, wantedEvalAt-100)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(t.Context(), `INSERT INTO episode_metadata_active (episode_id, title_id, observation_id, observation_revision) VALUES (901, 2, ?, 1)`, id)
			return err
		})
		if row := wantedRowByID(t, w, 10, 7); row.Air.Precision != AirInstant {
			t.Fatalf("foreign header denied local facet: %+v", row)
		}
	})
}

var _ = strings.TrimSpace
