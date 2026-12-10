package library

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type scopeWorld struct {
	db  *store.DB
	lib *Library
	hd  SlotID
	uhd SlotID
}

type scopeEpisodeSeed struct {
	id        int64
	season    int
	number    int
	precision string
	date      string
	zone      string
	utc       int64
	state     string
	monitored bool
}

func newScopeWorld(t *testing.T) *scopeWorld {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "scope.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &scopeWorld{db: db, lib: New(db), hd: 10, uhd: 11}
	w.exec(t, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tmdb:101', 'series', 'Scope Show')`)
	w.exec(t, `INSERT INTO series_authority
		(title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
		VALUES (1, 3, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (11, 1, 'uhd', 'UHD', 'UHD-2160p', 0, 'local', 1, 'en', 'en')`)
	return w
}

func (w *scopeWorld) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func (w *scopeWorld) episode(t *testing.T, e scopeEpisodeSeed) {
	t.Helper()
	var utc, date, zone any
	if e.precision == AirInstant {
		utc = e.utc
	}
	if e.precision == AirDate {
		date = e.date
	}
	if e.zone != "" {
		zone = e.zone
	}
	w.exec(t, `INSERT INTO episode (id, title_id, ord, season, number, air_utc, air_precision, air_source_date, air_source_zone)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?)`, e.id, e.id, e.season, e.number, utc, e.precision, date, zone)
	for _, slot := range []SlotID{w.hd, w.uhd} {
		w.exec(t, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes, air_utc)
			VALUES (?, ?, 1, ?, ?, ?, 0, ?)`, slot, e.id, e.id, b2i(e.monitored), e.state, utc)
	}
}

func (w *scopeWorld) rollup(t *testing.T) {
	t.Helper()
	for _, slot := range []SlotID{w.hd, w.uhd} {
		w.exec(t, `UPDATE title_rollup SET
			episodes = (SELECT count(*) FROM slot_episode WHERE slot_id = ?),
			monitored = (SELECT COALESCE(sum(monitored), 0) FROM slot_episode WHERE slot_id = ?),
			on_disk = (SELECT count(*) FROM slot_episode WHERE slot_id = ? AND state = 'on_disk'),
			missing = (SELECT count(*) FROM slot_episode WHERE slot_id = ? AND state = 'missing'),
			size_bytes = (SELECT COALESCE(sum(size_bytes), 0) FROM slot_episode WHERE slot_id = ?),
			next_air_utc = NULL, spine = '',
			spine_full = (SELECT count(*) FROM slot_episode WHERE slot_id = ?),
			spine_omitted = (SELECT count(*) FROM slot_episode WHERE slot_id = ?)
			WHERE slot_id = ?`, slot, slot, slot, slot, slot, slot, slot, slot)
	}
}

func (w *scopeWorld) previewAtWith(t *testing.T, slot SlotID, preset string, target TargetScope,
	future FutureRule, expected, at int64, requestID string) ScopePreview {
	t.Helper()
	preview, err := w.lib.PreviewScope(t.Context(), ScopePrincipal{Subject: "owner", Manage: true}, 1, ScopeChange{
		SlotID: int64(slot), Target: target, Preset: preset,
		FutureRule: future, EvaluationZone: "UTC",
		ExpectedRevision: expected, RequestID: requestID,
		now: func() time.Time { return time.Unix(at, 0) },
	})
	if err != nil {
		t.Fatalf("preview %s: %v", preset, err)
	}
	return preview
}

func (w *scopeWorld) previewAt(t *testing.T, slot SlotID, preset string, target TargetScope,
	expected, at int64, requestID string) ScopePreview {
	t.Helper()
	return w.previewAtWith(t, slot, preset, target, FutureRule{Kind: FutureNone}, expected, at, requestID)
}

func (w *scopeWorld) previewWith(t *testing.T, slot SlotID, preset string, target TargetScope,
	future FutureRule, expected int64, requestID string) ScopePreview {
	t.Helper()
	preview, err := w.lib.PreviewScope(t.Context(), ScopePrincipal{Subject: "owner", Manage: true}, 1, ScopeChange{
		SlotID: int64(slot), Target: target, Preset: preset,
		FutureRule: future, EvaluationZone: "UTC",
		ExpectedRevision: expected, RequestID: requestID,
	})
	if err != nil {
		t.Fatalf("preview %s: %v", preset, err)
	}
	return preview
}

func (w *scopeWorld) preview(t *testing.T, slot SlotID, preset string, target TargetScope,
	expected int64, requestID string) ScopePreview {
	t.Helper()
	return w.previewWith(t, slot, preset, target, FutureRule{Kind: FutureNone}, expected, requestID)
}

func (w *scopeWorld) apply(t *testing.T, lib *Library, preview ScopePreview, requestID string) (ScopeOperation, error) {
	t.Helper()
	return lib.ApplyScope(t.Context(), ScopePrincipal{Subject: "owner", Manage: true}, 1,
		int64(preview.ID), preview.Revision, requestID)
}

func scopeItemIDs(preview ScopePreview) []int64 {
	ids := make([]int64, len(preview.Items))
	for i, id := range preview.Items {
		ids[i] = int64(id)
	}
	return ids
}

func (w *scopeWorld) monitored(t *testing.T, slot SlotID) map[int64]bool {
	t.Helper()
	out := map[int64]bool{}
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(t.Context(), `SELECT episode_id, monitored FROM slot_episode
			WHERE slot_id = ?`, int64(slot))
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, value int64
			if err := rows.Scan(&id, &value); err != nil {
				return err
			}
			out[id] = value == 1
		}
		return rows.Err()
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (w *scopeWorld) count(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), query, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestSeriesScopeEightPresets(t *testing.T) {
	w := newScopeWorld(t)
	boundary := time.Date(2026, 5, 10, 2, 0, 0, 0, time.UTC).Unix()
	for _, e := range []scopeEpisodeSeed{
		{id: 100, season: 0, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 101, season: 1, number: 1, precision: AirDate, date: "2026-05-09", state: stateOnDisk},
		{id: 102, season: 1, number: 2, precision: AirUnknown, state: stateMissing},
		{id: 103, season: 2, number: 1, precision: AirInstant, utc: boundary + 60, state: stateMissing},
		{id: 104, season: 2, number: 2, precision: AirDate, date: "2026-05-10", state: stateMissing},
		{id: 105, season: 3, number: 1, precision: AirDate, date: "2026-05-11", state: stateMissing},
		{id: 106, season: 1, number: 3, precision: AirUnknown, state: stateUpgrade},
	} {
		w.episode(t, e)
	}
	target := TargetScope{Kind: TargetSeries, MappingRevision: 1}
	cases := []struct {
		preset string
		want   []int64
	}{
		{PresetAll, []int64{101, 102, 106, 103, 104, 105}},
		{PresetFuture, []int64{102, 106, 103, 105}},
		{PresetMissing, []int64{102, 103, 104, 105}},
		{PresetExisting, []int64{101, 106}},
		{PresetFirstSeason, []int64{101, 102, 106}},
		{PresetLatestSeason, []int64{105}},
		{PresetPilot, []int64{101}},
		{PresetNone, nil},
	}
	for _, tc := range cases {
		t.Run(tc.preset, func(t *testing.T) {
			preview := w.previewAt(t, w.hd, tc.preset, target, 0, boundary, "req-"+tc.preset)
			if got := scopeItemIDs(preview); !slices.Equal(got, tc.want) {
				t.Fatalf("%s = %v, want %v", tc.preset, got, tc.want)
			}
		})
	}
}

func TestSeriesScopeFutureBoundary(t *testing.T) {
	w := newScopeWorld(t)
	boundary := time.Date(2026, 5, 10, 2, 0, 0, 0, time.UTC).Unix()
	for _, e := range []scopeEpisodeSeed{
		{id: 201, season: 1, number: 1, precision: AirInstant, utc: boundary, state: stateMissing},
		{id: 202, season: 1, number: 2, precision: AirInstant, utc: boundary + 1, state: stateMissing},
		{id: 203, season: 2, number: 1, precision: AirDate, date: "2026-05-10", state: stateMissing},
		{id: 204, season: 2, number: 2, precision: AirDate, date: "2026-05-10", zone: "America/New_York", state: stateMissing},
		{id: 205, season: 3, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 206, season: 3, number: 2, precision: AirDate, date: "2026-05-09", zone: "America/New_York", state: stateMissing},
	} {
		w.episode(t, e)
	}
	preview := w.previewAt(t, w.hd, PresetFuture, TargetScope{Kind: TargetSeries, MappingRevision: 1},
		0, boundary, "req-future-boundary")
	if got, want := scopeItemIDs(preview), []int64{202, 204, 205}; !slices.Equal(got, want) {
		t.Fatalf("future = %v, want %v; equality and source civil date must both hold", got, want)
	}
}

func TestSeriesScopeSiblingIsolation(t *testing.T) {
	w := newScopeWorld(t)
	for _, e := range []scopeEpisodeSeed{
		{id: 100, season: 0, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 101, season: 1, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 102, season: 1, number: 2, precision: AirUnknown, state: stateMissing},
		{id: 103, season: 2, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 104, season: 2, number: 2, precision: AirUnknown, state: stateMissing},
		{id: 105, season: 3, number: 1, precision: AirUnknown, state: stateMissing},
	} {
		w.episode(t, e)
	}
	w.rollup(t)
	hd := w.previewWith(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1},
		FutureRule{Kind: FutureRegular}, 0, "req-hd-all")
	if _, err := w.apply(t, w.lib, hd, "scope-hd-all"); err != nil {
		t.Fatalf("apply hd: %v", err)
	}
	w.exec(t, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes)
		VALUES (10, 'media', 'Scope Show/S02E02.mkv', 123)`)

	uhd := w.previewWith(t, w.uhd, PresetAll, TargetScope{Kind: TargetSeason, Season: 1, MappingRevision: 1},
		FutureRule{Kind: FutureSelectedSeason, Seasons: []int{2, 3}, MappingRevision: 1}, 0, "req-uhd-season1")
	var wg sync.WaitGroup
	var uhdErr, hdErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, uhdErr = w.apply(t, w.lib, uhd, "scope-uhd-season1")
	}()
	go func() {
		defer wg.Done()
		hdErr = w.lib.SetSlotEpisode(t.Context(), SlotEpisodeChange{
			SlotID: w.hd, EpisodeID: 104, Monitored: true, State: stateOnDisk, SizeBytes: 456,
		})
	}()
	wg.Wait()
	if uhdErr != nil || hdErr != nil {
		t.Fatalf("concurrent apply/sibling change: uhd=%v hd=%v", uhdErr, hdErr)
	}

	hdMarks := w.monitored(t, w.hd)
	for _, id := range []int64{101, 102, 103, 104, 105} {
		if !hdMarks[id] {
			t.Fatalf("hd episode %d lost its scope", id)
		}
	}
	if hdMarks[100] {
		t.Fatal("hd special became monitored")
	}
	if got := w.count(t, `SELECT size_bytes FROM slot_episode WHERE slot_id = 10 AND episode_id = 104`); got != 456 {
		t.Fatalf("hd file state = %d, want 456", got)
	}
	if got := w.count(t, `SELECT count(*) FROM file WHERE slot_id = 10`); got != 1 {
		t.Fatalf("hd files = %d, want 1", got)
	}
	uhdMarks := w.monitored(t, w.uhd)
	for id, want := range map[int64]bool{100: false, 101: true, 102: true, 103: false, 104: false, 105: false} {
		if uhdMarks[id] != want {
			t.Fatalf("uhd episode %d = %v, want %v", id, uhdMarks[id], want)
		}
	}
	hdScope, err := w.lib.ReadSeriesScope(t.Context(), 1, int64(w.hd))
	if err != nil {
		t.Fatal(err)
	}
	if hdScope.Revision != 1 || hdScope.Preset != PresetAll || hdScope.FutureRule.Kind != FutureRegular {
		t.Fatalf("hd policy = %+v", hdScope)
	}
	uhdScope, err := w.lib.ReadSeriesScope(t.Context(), 1, int64(w.uhd))
	if err != nil {
		t.Fatal(err)
	}
	if uhdScope.Revision != 1 || uhdScope.Preset != PresetAll ||
		uhdScope.FutureRule.Kind != FutureSelectedSeason ||
		!slices.Equal(uhdScope.FutureRule.Seasons, []int{2, 3}) || uhdScope.FutureRule.MappingRevision != 1 {
		t.Fatalf("uhd policy = %+v", uhdScope)
	}
	var root, path string
	var size int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT root_key, relative_path, size_bytes
			FROM file WHERE slot_id = 10`).Scan(&root, &path, &size)
	}); err != nil {
		t.Fatal(err)
	}
	if root != "media" || path != "Scope Show/S02E02.mkv" || size != 123 {
		t.Fatalf("hd file = %s/%s %d bytes, want the original identity and content", root, path, size)
	}
	if got := w.count(t, `SELECT count(*) FROM file WHERE slot_id = 11`); got != 0 {
		t.Fatalf("uhd files = %d, want 0", got)
	}
}

func TestSeriesScopeProgress(t *testing.T) {
	w := newScopeWorld(t)
	for i := range 600 {
		w.episode(t, scopeEpisodeSeed{
			id: int64(1000 + i), season: 1, number: i + 1,
			precision: AirUnknown, state: stateMissing,
		})
	}
	w.rollup(t)
	preview := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-progress")
	if preview.SelectedCount != 600 || len(preview.Items) != 500 || preview.NextCursor == nil {
		t.Fatalf("preview = count %d items %d cursor %v", preview.SelectedCount, len(preview.Items), preview.NextCursor)
	}
	w.exec(t, `CREATE TRIGGER scope_test_fail BEFORE UPDATE OF monitored ON slot_episode
		WHEN NEW.episode_id = 1550
		BEGIN SELECT RAISE(ABORT, 'scope test failure'); END`)
	op, err := w.apply(t, w.lib, preview, "scope-progress")
	if err == nil {
		t.Fatal("interrupted apply succeeded")
	}
	if op.State == "succeeded" || op.Total != 600 || op.Applied != 500 {
		t.Fatalf("interrupted operation = %+v, want running 500/600", op)
	}
	if got := w.count(t, `SELECT applied FROM series_operation WHERE id = ?`, int64(op.ID)); got != 500 {
		t.Fatalf("durable prefix = %d, want 500", got)
	}
	if got := w.count(t, `SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND monitored = 1`); got != 500 {
		t.Fatalf("committed membership rows = %d, want exactly 500", got)
	}
	if w.monitored(t, w.hd)[1550] {
		t.Fatal("the rolled-back batch left episode 1550 monitored")
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	prefix, prefixErr := w.lib.scopeOperation(cancelled, 1, op.ID, context.Canceled)
	if prefix.Applied != 500 || !errors.Is(prefixErr, context.Canceled) {
		t.Fatalf("cancelled reload = %+v / %v, want the committed 500 prefix", prefix, prefixErr)
	}
	w.exec(t, `DROP TRIGGER scope_test_fail`)

	restarted := New(w.db)
	done, err := w.apply(t, restarted, preview, "scope-progress")
	if err != nil {
		t.Fatalf("restarted apply: %v", err)
	}
	if done.State != "succeeded" || done.Applied != 600 || done.Total != 600 || done.ID != op.ID {
		t.Fatalf("completed operation = %+v", done)
	}
	again, err := w.apply(t, restarted, preview, "scope-progress")
	if err != nil {
		t.Fatalf("lost acknowledgement replay: %v", err)
	}
	if again.ID != done.ID || again.Applied != 600 || again.Total != 600 {
		t.Fatalf("replay = %+v, want the same 600/600 operation", again)
	}
	if got := w.count(t, `SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND monitored = 1`); got != 600 {
		t.Fatalf("monitored rows = %d, want 600", got)
	}
	if scope, err := restarted.ReadSeriesScope(t.Context(), 1, int64(w.hd)); err != nil ||
		scope.Revision != 1 || scope.Preset != PresetAll {
		t.Fatalf("policy = %+v, err %v", scope, err)
	}
}

func TestSeriesScopeExplicitEpisodes(t *testing.T) {
	w := newScopeWorld(t)
	for _, e := range []scopeEpisodeSeed{
		{id: 500, season: 0, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 501, season: 1, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 502, season: 1, number: 2, precision: AirUnknown, state: stateMissing},
	} {
		w.episode(t, e)
	}
	w.rollup(t)
	target := TargetScope{Kind: TargetEpisodes, EpisodeIDs: []int64{500, 501}, MappingRevision: 1}
	preview := w.preview(t, w.hd, PresetAll, target, 0, "req-explicit")
	if got, want := scopeItemIDs(preview), []int64{500, 501}; !slices.Equal(got, want) {
		t.Fatalf("explicit preview = %v, want %v", got, want)
	}
	if _, err := w.apply(t, w.lib, preview, "scope-explicit"); err != nil {
		t.Fatalf("apply explicit: %v", err)
	}
	marks := w.monitored(t, w.hd)
	if !marks[500] || !marks[501] || marks[502] {
		t.Fatalf("explicit membership = %v", marks)
	}
	change := ScopeChange{
		SlotID: int64(w.hd), Target: TargetScope{Kind: TargetEpisodes, EpisodeIDs: []int64{999}, MappingRevision: 1},
		Preset: PresetAll, FutureRule: FutureRule{Kind: FutureNone}, EvaluationZone: "UTC",
		ExpectedRevision: 1, RequestID: "req-unknown-episode",
	}
	if _, err := w.lib.PreviewScope(t.Context(), ScopePrincipal{Subject: "owner", Manage: true}, 1, change); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown explicit episode = %v, want ErrNotFound", err)
	}
}

func TestSeriesScopeAlreadyEqual(t *testing.T) {
	w := newScopeWorld(t)
	for i := range 3 {
		w.episode(t, scopeEpisodeSeed{
			id: int64(601 + i), season: 1, number: i + 1,
			precision: AirUnknown, state: stateMissing, monitored: true,
		})
	}
	w.rollup(t)
	before := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`)
	preview := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-equal")
	op, err := w.apply(t, w.lib, preview, "scope-equal")
	if err != nil {
		t.Fatalf("apply already equal: %v", err)
	}
	if op.State != "succeeded" || op.Applied != 3 || op.Total != 3 {
		t.Fatalf("already-equal operation = %+v, want 3/3 counted once", op)
	}
	if after := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`); after != before {
		t.Fatalf("already-equal rows were rewritten: rollup revision %d -> %d", before, after)
	}
}

func TestSeriesScopeStaleResumeFenced(t *testing.T) {
	w := newScopeWorld(t)
	for i := range 600 {
		w.episode(t, scopeEpisodeSeed{
			id: int64(1000 + i), season: 1, number: i + 1,
			precision: AirUnknown, state: stateMissing,
		})
	}
	w.rollup(t)
	old := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-old")
	w.exec(t, `CREATE TRIGGER scope_test_stale_fail BEFORE UPDATE OF monitored ON slot_episode
		WHEN NEW.episode_id = 1550
		BEGIN SELECT RAISE(ABORT, 'scope test failure'); END`)
	op, err := w.apply(t, w.lib, old, "scope-old")
	if err == nil || op.Applied != 500 {
		t.Fatalf("old interrupted apply = %+v / %v", op, err)
	}
	newer := w.preview(t, w.hd, PresetNone, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 1, "req-newer")
	if _, err := w.apply(t, w.lib, newer, "scope-newer"); err != nil {
		t.Fatalf("newer apply: %v", err)
	}
	w.exec(t, `DROP TRIGGER scope_test_stale_fail`)
	stale, err := w.apply(t, w.lib, old, "scope-old")
	if !errors.Is(err, ErrScopeStale) {
		t.Fatalf("stale resume = %v, want ErrScopeStale", err)
	}
	if stale.ID != op.ID || stale.Applied != 500 || stale.State == "succeeded" {
		t.Fatalf("stale operation = %+v", stale)
	}
	if got := w.count(t, `SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND monitored = 1`); got != 0 {
		t.Fatalf("stale resume rewrote newer membership: %d monitored rows", got)
	}
	scope, err := w.lib.ReadSeriesScope(t.Context(), 1, int64(w.hd))
	if err != nil || scope.Revision != 2 || scope.Preset != PresetNone {
		t.Fatalf("newer policy = %+v / %v", scope, err)
	}
}

func TestSeriesScopePreviewFrozenAndRefusals(t *testing.T) {
	w := newScopeWorld(t)
	for _, e := range []scopeEpisodeSeed{
		{id: 101, season: 1, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 102, season: 2, number: 1, precision: AirUnknown, state: stateMissing},
	} {
		w.episode(t, e)
	}
	w.rollup(t)
	if err := w.lib.SetSlotEpisode(t.Context(), SlotEpisodeChange{
		SlotID: w.hd, EpisodeID: 102, Monitored: false, State: stateOnDisk, SizeBytes: 2,
	}); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Unix()
	future := FutureRule{Kind: FutureSelectedSeason, Seasons: []int{2}, MappingRevision: 1}
	preview := w.previewAtWith(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1},
		future, 0, at, "req-frozen")
	if preview.BaseCoverageRevision != 1 {
		t.Fatalf("base coverage = %d, want 1", preview.BaseCoverageRevision)
	}
	if err := w.lib.SetSlotEpisode(t.Context(), SlotEpisodeChange{
		SlotID: w.hd, EpisodeID: 101, Monitored: false, State: stateOnDisk, SizeBytes: 3,
	}); err != nil {
		t.Fatal(err)
	}
	read, err := w.lib.ReadScopePreview(t.Context(), ScopePrincipal{Subject: "owner", Manage: true},
		1, int64(preview.ID), preview.Revision, ScopePage{Limit: 1})
	if err != nil {
		t.Fatalf("read frozen preview: %v", err)
	}
	if len(read.Items) != 1 || read.NextCursor == nil || int64(read.Items[0]) != 101 {
		t.Fatalf("frozen page = %+v", read)
	}
	if read.BaseCoverageRevision != 1 || read.ExpiresAt != at+int64(scopePreviewTTL/time.Second) ||
		read.FutureRule.Kind != FutureSelectedSeason || !slices.Equal(read.FutureRule.Seasons, []int{2}) ||
		read.FutureRule.MappingRevision != 1 {
		t.Fatalf("frozen metadata = %+v", read)
	}

	expired := w.previewAt(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1},
		0, time.Now().Unix()-int64(20*time.Minute/time.Second), "req-expired")
	if _, err := w.apply(t, w.lib, expired, "scope-expired"); !errors.Is(err, ErrScopeStale) {
		t.Fatalf("expired preview = %v, want ErrScopeStale", err)
	}

	drift := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-drift")
	w.episode(t, scopeEpisodeSeed{id: 103, season: 3, number: 1, precision: AirUnknown, state: stateMissing})
	w.rollup(t)
	if _, err := w.apply(t, w.lib, drift, "scope-drift"); !errors.Is(err, ErrScopeStale) {
		t.Fatalf("drifted target = %v, want ErrScopeStale", err)
	}
	if _, err := w.lib.ApplyScope(t.Context(), ScopePrincipal{Subject: "viewer", Manage: false},
		1, int64(drift.ID), drift.Revision, "scope-forbidden"); !errors.Is(err, ErrScopeForbidden) {
		t.Fatalf("forbidden apply = %v, want ErrScopeForbidden", err)
	}
}

func TestSeriesScopeSlotSafeguards(t *testing.T) {
	w := newScopeWorld(t)
	w.rollup(t)
	change := ScopeChange{
		SlotID: int64(w.hd), Target: TargetScope{Kind: TargetSeries, MappingRevision: 1},
		Preset: PresetAll, FutureRule: FutureRule{Kind: FutureNone}, EvaluationZone: "UTC",
		RequestID: "req-safeguard",
	}
	principal := ScopePrincipal{Subject: "owner", Manage: true}
	w.exec(t, `UPDATE slot SET owner = 'unresolved' WHERE id = 10`)
	if _, err := w.lib.PreviewScope(t.Context(), principal, 1, change); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("unresolved slot preview = %v, want ErrScopeConflict", err)
	}
	w.exec(t, `UPDATE slot SET owner = 'remote-instance' WHERE id = 10`)
	if _, err := w.lib.PreviewScope(t.Context(), principal, 1, change); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("remote slot preview = %v, want ErrScopeConflict", err)
	}
	w.exec(t, `UPDATE slot SET owner = 'local' WHERE id = 10`)
	w.exec(t, `INSERT INTO review_hold (reason_code, scope_key, title_id, slot_id, params)
		VALUES ('identity_conflict', 'slot:10', 1, 10, '{}')`)
	if _, err := w.lib.PreviewScope(t.Context(), principal, 1, change); !errors.Is(err, ErrScopeConflict) {
		t.Fatalf("held slot preview = %v, want ErrScopeConflict", err)
	}
}

func TestSeriesScopeAcceptanceFreeze(t *testing.T) {
	w := newScopeWorld(t)
	w.episode(t, scopeEpisodeSeed{id: 401, season: 1, number: 1, precision: AirUnknown, state: stateMissing})
	w.rollup(t)
	preview := w.preview(t, w.hd, PresetMissing, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-freeze")
	if got := scopeItemIDs(preview); !slices.Equal(got, []int64{401}) {
		t.Fatalf("missing = %v, want [401]", got)
	}
	w.exec(t, `UPDATE slot_episode SET state = 'on_disk', size_bytes = 10 WHERE slot_id = 10 AND episode_id = 401`)
	op, err := w.apply(t, w.lib, preview, "scope-freeze")
	if err != nil {
		t.Fatalf("apply frozen missing: %v", err)
	}
	if op.State != "succeeded" || op.Applied != 1 || op.Total != 1 {
		t.Fatalf("frozen operation = %+v", op)
	}
	if !w.monitored(t, w.hd)[401] {
		t.Fatal("a file appearing after preview erased the accepted desire")
	}
}

func TestSeriesScopeEmptyMetadata(t *testing.T) {
	w := newScopeWorld(t)
	w.rollup(t)
	preview := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-empty")
	if preview.SelectedCount != 0 || len(preview.Items) != 0 {
		t.Fatalf("empty series preview = %+v", preview)
	}
	op, err := w.apply(t, w.lib, preview, "scope-empty")
	if err != nil {
		t.Fatalf("apply empty: %v", err)
	}
	if op.State != "succeeded" || op.Applied != 0 || op.Total != 0 {
		t.Fatalf("empty operation = %+v, want terminal 0/0", op)
	}
}

func TestSeriesScopePolicyOnly(t *testing.T) {
	w := newScopeWorld(t)
	for _, e := range []scopeEpisodeSeed{
		{id: 100, season: 0, number: 1, precision: AirUnknown, state: stateMissing, monitored: true},
		{id: 101, season: 1, number: 1, precision: AirUnknown, state: stateMissing, monitored: true},
	} {
		w.episode(t, e)
	}
	w.rollup(t)
	if marks := w.monitored(t, w.hd); !marks[100] || !marks[101] {
		t.Fatalf("special and regular must start monitored: %v", marks)
	}
	preview := w.preview(t, w.hd, PresetNone, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-none")
	if preview.SelectedCount != 0 || len(preview.Items) != 0 {
		t.Fatalf("none preview = %+v", preview)
	}
	op, err := w.apply(t, w.lib, preview, "scope-none")
	if err != nil {
		t.Fatalf("apply none: %v", err)
	}
	if op.State != "succeeded" || op.Applied != 0 || op.Total != 0 {
		t.Fatalf("none operation = %+v, want terminal 0/0", op)
	}
	if marks := w.monitored(t, w.hd); marks[100] || marks[101] {
		t.Fatalf("none left monitoring: %v", marks)
	}
	scope, err := w.lib.ReadSeriesScope(t.Context(), 1, int64(w.hd))
	if err != nil {
		t.Fatal(err)
	}
	if scope.Revision != 1 || scope.DesiredSetRevision != 1 || scope.Preset != PresetNone ||
		scope.FutureRule.Kind != FutureNone || scope.Follow != "enabled" {
		t.Fatalf("policy = %+v", scope)
	}
}

func TestSeriesScopePreviewReopenAndWinner(t *testing.T) {
	w := newScopeWorld(t)
	for _, e := range []scopeEpisodeSeed{
		{id: 101, season: 1, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 102, season: 2, number: 1, precision: AirUnknown, state: stateMissing},
	} {
		w.episode(t, e)
	}
	t1 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC).Unix()
	t2 := t1 + 60
	first := w.previewAt(t, w.hd, PresetNone, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, t1, "req-open-a")
	second := w.previewAt(t, w.uhd, PresetNone, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, t2, "req-open-b")
	if first.ID == second.ID || first.SelectedCount != 0 || second.SelectedCount != 0 {
		t.Fatalf("two previews = %+v / %+v", first, second)
	}
	read, err := w.lib.ReadScopePreview(t.Context(), ScopePrincipal{Subject: "owner", Manage: true},
		1, int64(first.ID), first.Revision, ScopePage{Limit: 10})
	if err != nil {
		t.Fatalf("read preview: %v", err)
	}
	if read.EvaluatedAt != t1 || read.EvaluationZone != "UTC" || read.BaseMappingRevision != 1 ||
		read.Preset != PresetNone || read.Target.Kind != TargetSeries || len(read.Items) != 0 {
		t.Fatalf("reopened preview = %+v", read)
	}
	w.episode(t, scopeEpisodeSeed{id: 103, season: 3, number: 1, precision: AirUnknown, state: stateMissing})
	w.rollup(t)
	again, err := w.lib.ReadScopePreview(t.Context(), ScopePrincipal{Subject: "owner", Manage: true},
		1, int64(first.ID), first.Revision, ScopePage{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Items) != 0 || again.SelectedCount != 0 || again.EvaluatedAt != t1 {
		t.Fatalf("reopen picked up current state: %+v", again)
	}

	a := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-win-a")
	b := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-win-b")
	if _, err := w.apply(t, w.lib, a, "scope-win-a"); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	if _, err := w.apply(t, w.lib, b, "scope-win-b"); !errors.Is(err, ErrScopeStale) {
		t.Fatalf("second same-revision apply = %v, want ErrScopeStale", err)
	}

	c := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 1, "req-map")
	w.exec(t, `UPDATE series_authority SET mapping_revision = 2 WHERE title_id = 1`)
	if _, err := w.apply(t, w.lib, c, "scope-map"); !errors.Is(err, ErrScopeStale) {
		t.Fatalf("changed mapping apply = %v, want ErrScopeStale", err)
	}
}

func TestSeriesScopeDeleteTitlePurge(t *testing.T) {
	w := newScopeWorld(t)
	ctx := t.Context()
	for _, e := range []scopeEpisodeSeed{
		{id: 100, season: 1, number: 1, precision: AirUnknown, state: stateMissing},
		{id: 101, season: 1, number: 2, precision: AirUnknown, state: stateMissing},
	} {
		w.episode(t, e)
	}
	w.rollup(t)
	w.exec(t, `INSERT INTO title (id, metadata_id, kind, name) VALUES (2, 'tmdb:202', 'series', 'Sibling Show')`)
	w.exec(t, `INSERT INTO series_authority (title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health) VALUES (2, 3, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language) VALUES (20, 2, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	w.exec(t, `INSERT INTO episode (id, title_id, ord, season, number, air_precision) VALUES (200, 2, 200, 1, 1, 'unknown')`)
	w.exec(t, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes) VALUES (20, 200, 2, 200, 0, 'missing', 0)`)
	w.exec(t, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (20, 'media', 'Sibling Show/S01E01.mkv', 10)`)
	w.exec(t, `UPDATE title_rollup SET episodes = 1, spine_full = 1 WHERE slot_id = 20`)
	previewA := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-purge-a")
	if _, err := w.apply(t, w.lib, previewA, "scope-purge-a"); err != nil {
		t.Fatalf("apply A: %v", err)
	}
	previewB, err := w.lib.PreviewScope(ctx, ScopePrincipal{Subject: "owner", Manage: true}, 2, ScopeChange{
		SlotID: 20, Target: TargetScope{Kind: TargetSeries, MappingRevision: 1}, Preset: PresetAll,
		FutureRule: FutureRule{Kind: FutureNone}, EvaluationZone: "UTC", RequestID: "req-purge-b",
	})
	if err != nil {
		t.Fatalf("preview B: %v", err)
	}
	if _, err := w.lib.ApplyScope(ctx, ScopePrincipal{Subject: "owner", Manage: true}, 2,
		int64(previewB.ID), previewB.Revision, "scope-purge-b"); err != nil {
		t.Fatalf("apply B: %v", err)
	}
	for _, tc := range []struct {
		title, slot int64
		preview     ScopePreview
		occurrence  string
		request     string
	}{
		{1, 10, previewA, strings.Repeat("a", 32), "follow-dispatch-a"},
		{1, 11, previewA, strings.Repeat("c", 32), "follow-dispatch-a-uhd"},
		{2, 20, previewB, strings.Repeat("b", 32), "follow-dispatch-b"},
	} {
		w.exec(t, `INSERT INTO series_follow_work (revision, scope_id, scope_revision, title_id, slot_id, mapping_revision, occurrence, state) VALUES (1, ?, ?, ?, ?, 1, ?, 'due')`,
			int64(tc.preview.ID), tc.preview.Revision, tc.title, tc.slot, tc.occurrence)
		w.exec(t, `INSERT INTO series_operation (revision, title_id, slot_id, action, state, applied, total, request_id, created_at, updated_at) VALUES (1, ?, ?, 'series_follow.dispatch', 'pending', 0, 1, ?, 1000, 1000)`,
			tc.title, tc.slot, tc.request)
	}
	counts := func(title int64) map[string]int64 {
		return map[string]int64{
			"scope_operation":      w.count(t, `SELECT count(*) FROM scope_operation WHERE title_id = ?`, title),
			"scope_operation_item": w.count(t, `SELECT count(*) FROM scope_operation_item WHERE title_id = ?`, title),
			"series_follow_work":   w.count(t, `SELECT count(*) FROM series_follow_work WHERE title_id = ?`, title),
			"series_operation":     w.count(t, `SELECT count(*) FROM series_operation WHERE title_id = ?`, title),
			"series_scope_policy":  w.count(t, `SELECT count(*) FROM series_scope_policy WHERE title_id = ?`, title),
		}
	}
	beforeA, beforeB := counts(1), counts(2)
	for name, n := range beforeA {
		if n == 0 {
			t.Fatalf("fixture A %s = 0, want seeded rows", name)
		}
	}
	w.exec(t, `INSERT INTO file (slot_id, root_key, relative_path, size_bytes) VALUES (10, 'media', 'Scope Show/S01E01.mkv', 10)`)
	if err := w.lib.DeleteTitle(ctx, TitleID(1)); !errors.Is(err, ErrTitleHasFiles) {
		t.Fatalf("DeleteTitle with files = %v, want ErrTitleHasFiles", err)
	}
	for name, want := range beforeA {
		if got := counts(1)[name]; got != want {
			t.Fatalf("refused delete purged %s: %d -> %d", name, want, got)
		}
	}
	w.exec(t, `DELETE FROM file WHERE slot_id = 10`)
	if err := w.lib.DeleteTitle(ctx, TitleID(1)); err != nil {
		t.Fatalf("DeleteTitle purge: %v", err)
	}
	for name, n := range counts(1) {
		if n != 0 {
			t.Errorf("orphan %s for deleted title = %d, want 0", name, n)
		}
	}
	for _, q := range []string{
		`SELECT count(*) FROM title WHERE id = 1`,
		`SELECT count(*) FROM slot WHERE title_id = 1`,
		`SELECT count(*) FROM episode WHERE title_id = 1`,
		`SELECT count(*) FROM slot_episode WHERE title_id = 1`,
	} {
		if got := w.count(t, q); got != 0 {
			t.Errorf("%s = %d after purge, want 0", q, got)
		}
	}
	for name, want := range beforeB {
		if got := counts(2)[name]; got != want {
			t.Errorf("sibling %s = %d, want unchanged %d", name, got, want)
		}
	}
	if got := w.count(t, `SELECT count(*) FROM file WHERE slot_id = 20`); got != 1 {
		t.Errorf("sibling files = %d, want 1", got)
	}
	if err := w.lib.DeleteTitle(ctx, TitleID(1)); !errors.Is(err, ErrNotFound) {
		t.Errorf("repeat DeleteTitle = %v, want ErrNotFound", err)
	}
}

// Edge predicates the eight-preset fixture cannot reach: specials-only
// series, a numbering whose first present season is not 1, and the
// zone-ahead side of the future civil-date boundary. The boundary is
// 2026-05-10 20:00 UTC — civil 2026-05-10 in UTC but 2026-05-11 in
// Pacific/Auckland — so the Auckland episode dated 05-11 falls on the
// boundary civil date in its source zone (excluded) while a
// zone-ignoring UTC read would place it the day after (included) and fail.
func TestSeriesScopePresetEdges(t *testing.T) {
	w := newScopeWorld(t)
	boundary := time.Date(2026, 5, 10, 20, 0, 0, 0, time.UTC).Unix()
	w.episode(t, scopeEpisodeSeed{id: 700, season: 0, number: 1, precision: AirUnknown, state: stateMissing})
	target := TargetScope{Kind: TargetSeries, MappingRevision: 1}
	for _, preset := range []string{PresetAll, PresetFuture, PresetMissing, PresetExisting,
		PresetFirstSeason, PresetLatestSeason, PresetPilot, PresetNone} {
		preview := w.previewAt(t, w.hd, preset, target, 0, boundary, "req-specials-"+preset)
		if got := scopeItemIDs(preview); len(got) != 0 {
			t.Fatalf("specials-only %s = %v, want []", preset, got)
		}
	}

	w.episode(t, scopeEpisodeSeed{id: 701, season: 2, number: 1, precision: AirUnknown, state: stateMissing})
	w.episode(t, scopeEpisodeSeed{id: 702, season: 2, number: 2, precision: AirDate, date: "2026-05-11", state: stateMissing})
	w.episode(t, scopeEpisodeSeed{id: 703, season: 2, number: 3, precision: AirDate, date: "2026-05-11", zone: "Pacific/Auckland", state: stateMissing})
	w.episode(t, scopeEpisodeSeed{id: 704, season: 2, number: 4, precision: AirDate, date: "2026-05-12", zone: "Pacific/Auckland", state: stateMissing})
	w.episode(t, scopeEpisodeSeed{id: 705, season: 5, number: 1, precision: AirInstant, utc: boundary - 1, state: stateMissing})
	for _, tc := range []struct {
		preset string
		want   []int64
	}{
		{PresetFirstSeason, []int64{701, 702, 703, 704}},
		{PresetLatestSeason, []int64{705}},
		{PresetPilot, []int64{701}},
		{PresetFuture, []int64{701, 702, 704}},
	} {
		preview := w.previewAt(t, w.hd, tc.preset, target, 0, boundary, "req-edge-"+tc.preset)
		if got := scopeItemIDs(preview); !slices.Equal(got, tc.want) {
			t.Fatalf("%s = %v, want %v", tc.preset, got, tc.want)
		}
	}
}

// The membership batch coalesces same-slot marks: applying a preset that
// monitors three episodes of one slot in one transaction moves that
// slot's rollup revision exactly once, leaves the sibling slot untouched,
// and replaying the same changes through the batch writer writes nothing.
func TestSeriesScopeMembershipBatchCoalescesRollup(t *testing.T) {
	w := newScopeWorld(t)
	pinWAL(t, w.db)
	for i := range 3 {
		w.episode(t, scopeEpisodeSeed{
			id: int64(801 + i), season: 1, number: i + 1,
			precision: AirUnknown, state: stateMissing, monitored: false,
		})
	}
	w.rollup(t)
	hdBefore := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`)
	uhdBefore := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 11`)
	preview := w.preview(t, w.hd, PresetAll, TargetScope{Kind: TargetSeries, MappingRevision: 1}, 0, "req-coalesce")
	frames := framesOf(t, w.db, func() {
		if _, err := w.apply(t, w.lib, preview, "scope-coalesce"); err != nil {
			t.Fatalf("apply: %v", err)
		}
	})
	t.Logf("membership batch of 3 marks on one slot: %d WAL frames", frames)
	if frames == 0 {
		t.Fatal("a real membership change wrote no WAL frame: the frame probe is blind")
	}
	if got := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`); got != hdBefore+1 {
		t.Errorf("hd rollup revision %d -> %d, want exactly +1 for the batch transaction", hdBefore, got)
	}
	if got := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 11`); got != uhdBefore {
		t.Errorf("uhd rollup revision %d -> %d, want untouched", uhdBefore, got)
	}
	if got := w.count(t, `SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND monitored = 1`); got != 3 {
		t.Errorf("hd monitored rows = %d, want 3", got)
	}
	if got := w.count(t, `SELECT monitored FROM title_rollup WHERE slot_id = 10`); got != 3 {
		t.Errorf("hd rollup monitored = %d, want 3", got)
	}

	// Replaying the same three changes through the batch writer is a no-op.
	changes := []SlotEpisodeChange{
		{SlotID: w.hd, EpisodeID: 801, Monitored: true, State: stateMissing},
		{SlotID: w.hd, EpisodeID: 802, Monitored: true, State: stateMissing},
		{SlotID: w.hd, EpisodeID: 803, Monitored: true, State: stateMissing},
	}
	if got := framesOf(t, w.db, func() {
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			return setSlotEpisodes(t.Context(), tx, changes)
		}); err != nil {
			t.Fatalf("replay batch: %v", err)
		}
	}); got != 0 {
		t.Errorf("replayed batch wrote %d WAL frames, want 0", got)
	}
	if got := w.count(t, `SELECT revision FROM title_rollup WHERE slot_id = 10`); got != hdBefore+1 {
		t.Errorf("hd rollup revision after replay = %d, want %d", got, hdBefore+1)
	}
}
