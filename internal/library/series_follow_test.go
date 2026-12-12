package library_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

type followAuthority struct{ lib *library.Library }

func (a followAuthority) RecheckSlotAutomation(ctx context.Context, tx *sql.Tx, ref auth.AutomationSlotRef, binding auth.ExecutionBinding, now time.Time) error {
	return a.lib.RecheckFollowAuthority(ctx, tx, ref, binding, now)
}
func (followAuthority) CurrentBypass() (auth.BypassConfig, bool) { return auth.BypassConfig{}, false }

type followWorld struct {
	db    *store.DB
	lib   *library.Library
	dir   string
	feed  atomic.Value // string
	calls atomic.Int64
}

const followFeed = `<rss xmlns:newznab="http://www.newznab.com/DTD/2010/feeds/attributes/"><channel>
<title>Follow Indexer</title>
<item><title>Follow.Show.S01E01.1080p</title><link>https://peer/1</link><guid>g-1</guid>
<enclosure url="https://peer/1" length="1000" type="application/x-nzb"/></item>
</channel></rss>`

func newFollowWorld(t *testing.T) *followWorld {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(t.Context(), filepath.Join(dir, "follow.db"), store.Options{})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &followWorld{db: db, lib: library.New(db), dir: dir}
	w.feed.Store(followFeed)
	w.exec(t, `INSERT INTO title (id, metadata_id, kind, name) VALUES (1, 'tvdb:101', 'series', 'Follow Show')`)
	w.exec(t, `INSERT INTO series_authority
		(title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
		VALUES (1, 3, 'active', 'tvdb', 'tvdb_aired', 1, '{"state":"current"}')`)
	w.exec(t, `INSERT INTO slot (id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
		VALUES (10, 1, 'hd', 'HD', 'HD-1080p', 1, 'local', 1, 'en', 'en')`)
	for i, episode := range []struct{ id, season, number int64 }{{1, 1, 1}, {2, 1, 2}} {
		w.exec(t, `INSERT INTO episode (id, title_id, ord, season, number, air_precision)
			VALUES (?, 1, ?, ?, ?, 'date')`, episode.id, episode.id, episode.season, episode.number)
		w.exec(t, `INSERT INTO slot_episode (slot_id, episode_id, title_id, ord, monitored, state, size_bytes)
			VALUES (10, ?, 1, ?, 1, 'missing', 0)`, episode.id, i+1)
	}
	w.seedScope(t, 5, 1)
	w.seedScope(t, 6, 1)
	w.seedScope(t, 7, 1)
	return w
}

func (w *followWorld) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), query, args...)
		return err
	}); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func (w *followWorld) seedScope(t *testing.T, scopeID, expectedRevision int64) {
	t.Helper()
	digest := followScopeDigest([]int64{1, 2})
	payload := fmt.Sprintf(`{"change":{"slotId":10,"target":{"kind":"series","mappingRevision":1},`+
		`"preset":"all","futureRule":{"kind":"none"},"evaluationZone":"UTC","expectedRevision":%d},`+
		`"evaluatedAt":1000,"expiresAt":2000,"evaluationZone":"UTC","baseMappingRevision":1,`+
		`"baseCoverageRevision":1,"targetDigest":%q}`, expectedRevision, strings.Repeat("c", 64))
	w.exec(t, `INSERT INTO series_scope_policy
		(title_id, slot_id, revision, preset, desired_set_revision, future_rule, follow, stop_reason)
		VALUES (1, 10, ?, 'all', ?, '{"kind":"none"}', 'enabled', NULL)
		ON CONFLICT (title_id, slot_id) DO UPDATE SET revision = excluded.revision`,
		expectedRevision+1, expectedRevision+1)
	w.exec(t, `INSERT INTO scope_operation
		(id, revision, title_id, slot_id, payload, selected_count, selected_digest, sealed)
		VALUES (?, 1, 1, 10, ?, 2, ?, 0)`, scopeID, payload, digest)
	w.exec(t, `INSERT INTO scope_operation_item (operation_id, operation_revision, title_id, slot_id, ordinal, episode_id)
		VALUES (?, 1, 1, 10, 0, 1), (?, 1, 1, 10, 1, 2)`, scopeID, scopeID)
	w.exec(t, `UPDATE scope_operation SET sealed = 1 WHERE id = ?`, scopeID)
}

func followScopeDigest(ids []int64) string {
	h := sha256.New()
	for _, id := range ids {
		_, _ = fmt.Fprintf(h, "%d\n", id)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (w *followWorld) source(t *testing.T, baseURL string) *indexer.Source {
	t.Helper()
	client := outbound.New(outbound.Config{
		Slot:      func(context.Context) (func(), error) { return func() {}, nil },
		Version:   "test",
		Transport: nil,
	})
	source := indexer.New(w.db, client, secret.New(w.db, w.dir), indexer.Config{
		Now: func() time.Time { return time.Unix(1000, 0) },
	})
	saved, err := source.Save(t.Context(), indexer.SaveInput{
		Key: "follow", Name: "Follow", Kind: "newznab", BaseURL: baseURL, APIPath: "/api",
		APIKey: "follow-key", Enabled: false, APILimit: 10, APIWindowSeconds: 60,
		GrabLimit: 5, GrabWindowSeconds: 60,
	})
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	w.exec(t, `INSERT INTO indexer_status (source_id, state, config_revision, revision) VALUES (?, 'ok', ?, 1)
		ON CONFLICT (source_id) DO UPDATE SET state = 'ok', config_revision = excluded.config_revision`,
		int64(saved.ID), saved.ConfigRevision)
	w.exec(t, `UPDATE indexer_config SET enabled = 1, capability_revision = 1 WHERE id = ?`, int64(saved.ID))
	w.exec(t, `INSERT INTO slot_indexer (slot_id, indexer_key) VALUES (10, ?)`, saved.Key)
	return source
}

func (w *followWorld) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.calls.Add(1)
		_, _ = fmt.Fprint(rw, w.feed.Load().(string))
	})
}

func (w *followWorld) count(t *testing.T, query string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), query, args...).Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestSeriesFollow proves one accepted scope occurrence survives dispatch,
// execution, reconciliation, restart, denial, lost acknowledgement and
// exhaustion without a second search or a refreshed occurrence.
func TestSeriesFollowDurableFiniteWork(t *testing.T) {
	ctx := t.Context()
	world := newFollowWorld(t)
	srv := httptest.NewServer(world.handler(t))
	defer srv.Close()
	source := world.source(t, srv.URL)
	authority := followAuthority{lib: world.lib}
	principal := library.ScopePrincipal{Subject: "owner", Manage: true}

	dispatch, err := world.lib.DispatchFollow(ctx, principal, source, authority, 5)
	if err != nil {
		t.Fatalf("DispatchFollow: %v", err)
	}
	if dispatch.Work.SearchID == nil || *dispatch.Work.SearchID <= 0 {
		t.Fatalf("dispatch work = %+v, want a linked search", dispatch.Work)
	}
	if dispatch.Operation.Action != "series_follow.dispatch" || dispatch.Operation.State != "succeeded" {
		t.Fatalf("dispatch operation = %+v", dispatch.Operation)
	}
	if got := world.count(t, `SELECT count(*) FROM auth_automation_slot WHERE state = 'active'`); got != 1 {
		t.Fatalf("active automation rows = %d, want 1", got)
	}
	if got := world.count(t, `SELECT count(*) FROM indexer_search`); got != 1 {
		t.Fatalf("searches = %d, want 1", got)
	}

	guard := func(ctx context.Context) error {
		return world.lib.RecheckFollowStep(ctx, dispatch.Work.ID, time.Unix(1000, 0), authority)
	}
	result, err := source.RunFollow(ctx, dispatch.Work.ID, guard)
	if err != nil {
		t.Fatalf("RunFollow: %v", err)
	}
	if result.State != "complete" || len(result.Releases) == 0 {
		t.Fatalf("follow result = %+v", result)
	}
	if got := world.count(t, `SELECT count(*) FROM indexer_physical_attempt WHERE state = 'succeeded'`); got != 1 {
		t.Fatalf("successful physical attempts = %d, want 1", got)
	}

	var read library.FollowWork
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		read, err = world.lib.ReadFollowWork(ctx, tx, dispatch.Work.ID)
		return err
	}); err != nil {
		t.Fatalf("ReadFollowWork: %v", err)
	}
	if read.CheckpointRevision <= 0 {
		t.Fatalf("checkpoint revision = %d, want the linked search revision", read.CheckpointRevision)
	}
	if err := world.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := world.lib.ReconcileFollow(ctx, tx, dispatch.Work.ID, read.Revision, *dispatch.Work.SearchID+1)
		return err
	}); !errors.Is(err, library.ErrFollowStale) {
		t.Fatalf("wrong search reconcile = %v, want stale", err)
	}
	var reconciled library.FollowWork
	if err := world.db.Write(ctx, func(tx *sql.Tx) error {
		var err error
		reconciled, err = world.lib.ReconcileFollow(ctx, tx, dispatch.Work.ID, read.Revision, *dispatch.Work.SearchID)
		return err
	}); err != nil {
		t.Fatalf("ReconcileFollow: %v", err)
	}
	if reconciled.State != library.FollowComplete {
		t.Fatalf("reconciled state = %q, want complete", reconciled.State)
	}
	if err := world.lib.RecheckFollowStep(ctx, dispatch.Work.ID, time.Unix(1000, 0), authority); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("terminal per-send recheck = %v, want forbidden", err)
	}

	// A terminal search is a no-op for RunFollow regardless of parts; the
	// part-level discrimination lives in TestSeriesFollowSubtitleOnlyPreview.
	world.exec(t, `UPDATE slot_episode SET state = 'on_disk' WHERE slot_id = 10 AND episode_id = 1`)
	world.exec(t, `INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence)
		VALUES (900, 1, 1, 1, 'video', '{}'), (901, 1, 1, 1, 'subtitle', '{}')`)
	world.exec(t, `INSERT INTO episode_file_part
		(episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
		VALUES (1, 1, 900, 10, 55, 'receipt-55', 'member-55', 1, 1)`)
	beforeCalls := world.calls.Load()
	replayedRun, err := source.RunFollow(ctx, dispatch.Work.ID, guard)
	if err != nil || replayedRun.State != "complete" {
		t.Fatalf("subtitle-pending RunFollow = %+v, %v", replayedRun, err)
	}
	if world.calls.Load() != beforeCalls {
		t.Fatalf("subtitle-pending consumer sent again: %d -> %d", beforeCalls, world.calls.Load())
	}
	again, err := world.lib.DispatchFollow(ctx, principal, source, authority, 5)
	if err != nil {
		t.Fatalf("replayed DispatchFollow: %v", err)
	}
	if again.Work.ID != dispatch.Work.ID || again.SearchID != dispatch.SearchID {
		t.Fatalf("replay = %+v, want the same work/search", again)
	}
	if got := world.count(t, `SELECT count(*) FROM indexer_search`); got != 1 {
		t.Fatalf("searches after subtitle part = %d, want 1", got)
	}

	// A new accepted scope revision replaces the active owner in the same slot.
	world.seedScope(t, 8, 1)
	next, err := world.lib.DispatchFollow(ctx, principal, source, authority, 8)
	if err != nil {
		t.Fatalf("new scope DispatchFollow: %v", err)
	}
	if next.Work.ID == dispatch.Work.ID || next.SearchID == dispatch.SearchID {
		t.Fatalf("new scope reused the old work/search: %+v", next)
	}
	if got := world.count(t, `SELECT count(*) FROM auth_automation_slot WHERE state = 'active'`); got != 1 {
		t.Fatalf("active automation rows after new scope = %d, want 1", got)
	}
	if err := world.lib.RecheckFollowStep(ctx, dispatch.Work.ID, time.Unix(1000, 0), authority); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("old owner recheck = %v, want forbidden", err)
	}

	// Current policy denials after the writer wait.
	world.exec(t, `UPDATE series_scope_policy SET follow = 'paused' WHERE title_id = 1 AND slot_id = 10`)
	if err := world.lib.RecheckFollowStep(ctx, next.Work.ID, time.Unix(1000, 0), authority); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("paused recheck = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE series_scope_policy SET follow = 'enabled' WHERE title_id = 1 AND slot_id = 10`)
	world.exec(t, `UPDATE slot SET monitored = 0 WHERE id = 10`)
	if err := world.lib.RecheckFollowStep(ctx, next.Work.ID, time.Unix(1000, 0), authority); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("unmonitored recheck = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE slot SET monitored = 1 WHERE id = 10`)
	world.exec(t, `INSERT INTO review_hold (id, reason_code, scope_key, title_id, slot_id, params) VALUES (1, 'identity_conflict', 'follow', 1, 10, '{}')`)
	if err := world.lib.RecheckFollowStep(ctx, next.Work.ID, time.Unix(1000, 0), authority); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("protection recheck = %v, want forbidden", err)
	}
	world.exec(t, `DELETE FROM review_hold`)
	world.exec(t, `UPDATE indexer_status SET state = 'failed'`)
	if err := world.lib.RecheckFollowStep(ctx, next.Work.ID, time.Unix(1000, 0), authority); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("source recheck = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE indexer_status SET state = 'ok'`)

	// Wrong identity, target and binding are refused by the same validator.
	var ref auth.AutomationSlotRef
	var binding auth.ExecutionBinding
	var occurrence string
	epoch := world.count(t, `SELECT restore_epoch FROM installation WHERE id = 1`)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		work, err := world.lib.ReadFollowWork(ctx, tx, next.Work.ID)
		if err != nil {
			return err
		}
		occurrence = work.Occurrence
		ref = auth.AutomationSlotRef{ScopeNamespace: auth.AutomationScopeNamespace, ScopeID: work.ScopeID,
			ScopeRevision: work.ScopeRevision, TitleID: work.TitleID, SlotID: work.SlotID, RestoreEpoch: epoch}
		binding = auth.ExecutionBinding{OperationKind: "search", OperationID: *work.SearchID,
			ResourceKind: "indexer.search_campaign", ResourceID: *work.SearchID,
			PayloadSHA256: followPayloadDigest(work.Occurrence), BindingSHA256: followBindingDigest(ref, work.Occurrence, *work.SearchID)}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); err != nil {
		t.Fatalf("current authority: %v", err)
	}
	// No browser session participates in standing Follow authority.
	world.exec(t, `DELETE FROM session`)
	if err := world.lib.RecheckFollowStep(ctx, next.Work.ID, time.Unix(1000, 0), authority); err != nil {
		t.Fatalf("session-free authority: %v", err)
	}
	world.exec(t, `UPDATE slot SET owner = 'remote' WHERE id = 10`)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("owner recheck = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE slot SET owner = 'local' WHERE id = 10`)
	world.exec(t, `UPDATE slot SET profile = 'missing' WHERE id = 10`)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("profile recheck = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE slot SET profile = 'HD-1080p' WHERE id = 10`)
	world.exec(t, `UPDATE series_scope_policy SET follow = 'stopped', stop_reason = 'retired' WHERE title_id = 1 AND slot_id = 10`)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("retirement recheck = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE series_scope_policy SET follow = 'enabled', stop_reason = NULL WHERE title_id = 1 AND slot_id = 10`)
	wrongOccurrence := binding
	otherOccurrence := strings.Repeat("0", 32)
	wrongOccurrence.PayloadSHA256 = followPayloadDigest(otherOccurrence)
	wrongOccurrence.BindingSHA256 = followBindingDigest(ref, otherOccurrence, binding.ResourceID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, wrongOccurrence, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("wrong occurrence = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE scope_operation SET selected_digest = ? WHERE id = ?`, strings.Repeat("f", 64), ref.ScopeID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("wrong targets = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE scope_operation SET selected_digest = ? WHERE id = ?`, followScopeDigest([]int64{1, 2}), ref.ScopeID)
	world.exec(t, `UPDATE scope_operation SET selected_count = 3 WHERE id = ?`, ref.ScopeID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("selected-count fence = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE scope_operation SET selected_count = 2 WHERE id = ?`, ref.ScopeID)
	world.exec(t, `UPDATE scope_operation SET sealed = 0 WHERE id = ?`, ref.ScopeID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("sealed fence = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE scope_operation SET sealed = 1 WHERE id = ?`, ref.ScopeID)
	world.exec(t, `UPDATE series_scope_policy SET revision = 3 WHERE title_id = 1 AND slot_id = 10`)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("expected-revision fence = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE series_scope_policy SET revision = 2 WHERE title_id = 1 AND slot_id = 10`)
	wrongScope := ref
	wrongScope.ScopeRevision = 2
	scopedBinding := binding
	scopedBinding.BindingSHA256 = followBindingDigest(wrongScope, occurrence, binding.ResourceID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, wrongScope, scopedBinding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("scope-revision fence = %v, want forbidden", err)
	}
	foreign := binding
	foreign.OperationID = dispatch.SearchID
	foreign.ResourceID = dispatch.SearchID
	foreign.BindingSHA256 = followBindingDigest(ref, occurrence, dispatch.SearchID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, foreign, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("foreign resource fence = %v, want forbidden", err)
	}
	wrongRef := ref
	wrongRef.ScopeNamespace = "other"
	namespacedBinding := binding
	namespacedBinding.BindingSHA256 = followBindingDigest(wrongRef, occurrence, binding.ResourceID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, wrongRef, namespacedBinding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("wrong namespace = %v, want forbidden", err)
	}
	wrongBinding := binding
	wrongBinding.ResourceID++
	wrongBinding.BindingSHA256 = followBindingDigest(ref, occurrence, wrongBinding.ResourceID)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, wrongBinding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowForbidden) {
		t.Fatalf("wrong binding = %v, want forbidden", err)
	}
	world.exec(t, `UPDATE series_authority SET mapping_revision = 2 WHERE title_id = 1`)
	if err := world.db.Read(ctx, func(tx *sql.Tx) error {
		return world.lib.RecheckFollowAuthority(ctx, tx, ref, binding, time.Unix(1000, 0))
	}); !errors.Is(err, library.ErrFollowStale) {
		t.Fatalf("mapping move = %v, want stale", err)
	}
	world.exec(t, `UPDATE series_authority SET mapping_revision = 1 WHERE title_id = 1`)
	world.exec(t, `UPDATE series_authority SET mapping_revision = 2 WHERE title_id = 1`)
	if _, err := world.lib.DispatchFollow(ctx, principal, source, authority, 8); !errors.Is(err, library.ErrFollowStale) {
		t.Fatalf("mapping-moved replay = %v, want stale", err)
	}
	if got := world.count(t, `SELECT count(*) FROM indexer_search`); got != 2 {
		t.Fatalf("searches after mapping-moved replay = %d, want 2 (no duplicate)", got)
	}
	if got := world.count(t, `SELECT count(*) FROM series_follow_work`); got != 2 {
		t.Fatalf("works after mapping-moved replay = %d, want 2 (no duplicate)", got)
	}
	world.exec(t, `UPDATE series_authority SET mapping_revision = 1 WHERE title_id = 1`)

	// Restart resolves the same work/search/occurrence; it creates no new search.
	closeDB(t, world.db)
	reopened, err := store.Open(ctx, filepath.Join(world.dir, "follow.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB(t, reopened)
	restarted := library.New(reopened)
	restartedSource := indexer.New(reopened, outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil }, Version: "test",
	}), secret.New(reopened, world.dir), indexer.Config{Now: func() time.Time { return time.Unix(1000, 0) }})
	restartedAuthority := followAuthority{lib: restarted}
	// Real restart-resume: the unfinished scope-8 work runs to completion on
	// the reopened DB with exactly one new physical send, same search ID.
	restartedGuard := func(ctx context.Context) error {
		return restarted.RecheckFollowStep(ctx, next.Work.ID, time.Unix(1000, 0), restartedAuthority)
	}
	callsBefore := world.calls.Load()
	resumed, err := restartedSource.RunFollow(ctx, next.Work.ID, restartedGuard)
	if err != nil {
		t.Fatalf("restart RunFollow: %v", err)
	}
	if resumed.State != "complete" || int64(resumed.SearchID) != next.SearchID {
		t.Fatalf("restart resumed = %+v, want complete search %d", resumed, next.SearchID)
	}
	if world.calls.Load() != callsBefore+1 {
		t.Fatalf("restart sends = %d -> %d, want exactly one new send", callsBefore, world.calls.Load())
	}
	var resumedAttempts int64
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM indexer_physical_attempt a JOIN indexer_query q ON q.id = a.query_id WHERE q.search_id = ?`, next.SearchID).Scan(&resumedAttempts)
	}); err != nil {
		t.Fatal(err)
	}
	if resumedAttempts != 1 {
		t.Fatalf("restart physical attempts = %d, want 1", resumedAttempts)
	}
	replay, err := restarted.DispatchFollow(ctx, principal, restartedSource, restartedAuthority, 8)
	if err != nil {
		t.Fatalf("restart DispatchFollow: %v", err)
	}
	if replay.Work.ID != next.Work.ID || replay.SearchID != next.SearchID {
		t.Fatalf("restart = %+v, want work %d search %d", replay, next.Work.ID, next.SearchID)
	}
	var searches int64
	if err := reopened.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM indexer_search`).Scan(&searches)
	}); err != nil {
		t.Fatal(err)
	}
	if searches != 2 {
		t.Fatalf("searches after restart = %d, want 2", searches)
	}
}

// TestSeriesFollowConsumerDenials drives every current-policy dimension
// through the real consumer (RunFollow + RecheckFollowStep guard): each
// mutation after dispatch must error with zero HTTP sends and zero physical
// attempts for that search.
func TestSeriesFollowConsumerDenials(t *testing.T) {
	ctx := t.Context()
	world := newFollowWorld(t)
	srv := httptest.NewServer(world.handler(t))
	defer srv.Close()
	source := world.source(t, srv.URL)
	authority := followAuthority{lib: world.lib}
	principal := library.ScopePrincipal{Subject: "owner", Manage: true}
	dimensions := []struct {
		name    string
		mutate  string
		restore string
		args    []any
	}{
		{"owner", `UPDATE slot SET owner = 'remote' WHERE id = 10`, `UPDATE slot SET owner = 'local' WHERE id = 10`, nil},
		{"policy", `UPDATE series_scope_policy SET follow = 'paused' WHERE title_id = 1 AND slot_id = 10`, `UPDATE series_scope_policy SET follow = 'enabled' WHERE title_id = 1 AND slot_id = 10`, nil},
		{"profile", `UPDATE slot SET profile = 'missing' WHERE id = 10`, `UPDATE slot SET profile = 'HD-1080p' WHERE id = 10`, nil},
		{"protection", `INSERT INTO review_hold (id, reason_code, scope_key, title_id, slot_id, params) VALUES (700, 'identity_conflict', 'follow', 1, 10, '{}')`, `DELETE FROM review_hold WHERE id = 700`, nil},
		{"retirement", `UPDATE series_scope_policy SET follow = 'stopped', stop_reason = 'retired' WHERE title_id = 1 AND slot_id = 10`, `UPDATE series_scope_policy SET follow = 'enabled', stop_reason = NULL WHERE title_id = 1 AND slot_id = 10`, nil},
		{"future-rule", `UPDATE series_scope_policy SET future_rule = '{"kind":"selected_seasons","seasons":[1]}' WHERE title_id = 1 AND slot_id = 10`, `UPDATE series_scope_policy SET future_rule = '{"kind":"none"}' WHERE title_id = 1 AND slot_id = 10`, nil},
		{"source-association", `DELETE FROM slot_indexer WHERE slot_id = 10`, `INSERT INTO slot_indexer (slot_id, indexer_key) VALUES (10, 'follow')`, nil},
		{"restore-epoch", `UPDATE installation SET restore_epoch = restore_epoch + 1 WHERE id = 1`, `UPDATE installation SET restore_epoch = restore_epoch - 1 WHERE id = 1`, nil},
	}
	for i, dim := range dimensions {
		world.seedScope(t, int64(20+i), 1)
		dispatch, err := world.lib.DispatchFollow(ctx, principal, source, authority, int64(20+i))
		if err != nil {
			t.Fatalf("%s DispatchFollow: %v", dim.name, err)
		}
		world.exec(t, dim.mutate, dim.args...)
		if dim.name == "retirement" {
			scope, serr := world.lib.ReadSeriesScope(ctx, 1, 10)
			if serr != nil {
				t.Fatalf("retirement ReadSeriesScope: %v", serr)
			}
			if scope.StopReason != "retired" || scope.Follow != "stopped" {
				t.Fatalf("retirement scope = %+v, want stopped with reason retired", scope)
			}
		}
		guard := func(ctx context.Context) error {
			return world.lib.RecheckFollowStep(ctx, dispatch.Work.ID, time.Unix(1000, 0), authority)
		}
		callsBefore := world.calls.Load()
		result, err := source.RunFollow(ctx, dispatch.Work.ID, guard)
		if err == nil {
			t.Fatalf("%s RunFollow = %+v, want denial error", dim.name, result)
		}
		if world.calls.Load() != callsBefore {
			t.Fatalf("%s RunFollow sent after denial: %d -> %d", dim.name, callsBefore, world.calls.Load())
		}
		attempts := world.count(t, `SELECT count(*) FROM indexer_physical_attempt a JOIN indexer_query q ON q.id = a.query_id WHERE q.search_id = ?`, dispatch.SearchID)
		if attempts != 0 {
			t.Fatalf("%s physical attempts = %d, want 0", dim.name, attempts)
		}
		world.exec(t, dim.restore, dim.args...)
	}
}

// TestSeriesFollowSubtitleOnlyPreview proves the production predicate that
// decides search creation: PreviewScope with the missing preset selects by
// covered slot-episode state, so an episode whose video part is filed (only
// its subtitle part pending) is excluded and no search reopens it, while a
// video-missing control episode is selected and its dispatch creates a
// search naming that episode. DispatchFollow itself has no part predicate;
// discrimination lives in this preview selection.
func TestSeriesFollowSubtitleOnlyPreview(t *testing.T) {
	ctx := t.Context()
	principal := library.ScopePrincipal{Subject: "owner", Manage: true}
	previewMissing := func(t *testing.T, world *followWorld, requestID string) library.ScopePreview {
		t.Helper()
		preview, err := world.lib.PreviewScope(ctx, principal, 1, library.ScopeChange{
			SlotID: 10, Target: library.TargetScope{Kind: library.TargetSeries, MappingRevision: 1},
			Preset: library.PresetMissing, FutureRule: library.FutureRule{Kind: library.FutureNone},
			EvaluationZone: "UTC", ExpectedRevision: 2, RequestID: requestID,
		})
		if err != nil {
			t.Fatalf("PreviewScope: %v", err)
		}
		return preview
	}
	queryFor := func(t *testing.T, world *followWorld, searchID int64) string {
		t.Helper()
		var query string
		if err := world.db.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT query FROM indexer_query WHERE search_id = ?`, searchID).Scan(&query)
		}); err != nil {
			t.Fatal(err)
		}
		return query
	}

	// Subtitle-only missing: episode 1 video filed, subtitle pending (state
	// on_disk); episode 2 video missing.
	world := newFollowWorld(t)
	srv := httptest.NewServer(world.handler(t))
	defer srv.Close()
	source := world.source(t, srv.URL)
	authority := followAuthority{lib: world.lib}
	world.exec(t, `UPDATE slot_episode SET state = 'on_disk' WHERE slot_id = 10 AND episode_id = 1`)
	world.exec(t, `UPDATE title_rollup SET episodes = (SELECT count(*) FROM slot_episode WHERE slot_id = 10), monitored = (SELECT COALESCE(sum(monitored), 0) FROM slot_episode WHERE slot_id = 10), on_disk = (SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND state = 'on_disk'), missing = (SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND state = 'missing') WHERE slot_id = 10`)
	world.exec(t, `INSERT INTO episode_required_part (id, title_id, episode_id, revision, label, evidence)
		VALUES (900, 1, 1, 1, 'video', '{}'), (901, 1, 1, 1, 'subtitle', '{}')`)
	world.exec(t, `INSERT INTO episode_file_part
		(episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
		VALUES (1, 1, 900, 10, 55, 'receipt-55', 'member-55', 1, 1)`)
	preview := previewMissing(t, world, "subtitle-only-preview")
	if len(preview.Items) != 1 || int64(preview.Items[0]) != 2 {
		t.Fatalf("subtitle-only preview items = %v, want [2] (episode 1 excluded)", preview.Items)
	}
	if _, err := world.lib.ApplyScope(ctx, principal, 1, int64(preview.ID), preview.Revision, "subtitle-only-apply"); err != nil {
		t.Fatalf("ApplyScope: %v", err)
	}
	dispatch, err := world.lib.DispatchFollow(ctx, principal, source, authority, int64(preview.ID))
	if err != nil {
		t.Fatalf("DispatchFollow: %v", err)
	}
	if query := queryFor(t, world, dispatch.SearchID); !strings.Contains(query, "S01E02") || strings.Contains(query, "S01E01") {
		t.Fatalf("subtitle-only search query = %q, want S01E02 without S01E01", query)
	}

	// Video-missing control: episode 1 has no filed part (state missing);
	// episode 2 covered. The same predicate selects episode 1 and dispatch
	// creates its search.
	control := newFollowWorld(t)
	controlSrv := httptest.NewServer(control.handler(t))
	defer controlSrv.Close()
	controlSource := control.source(t, controlSrv.URL)
	controlAuthority := followAuthority{lib: control.lib}
	control.exec(t, `UPDATE slot_episode SET state = 'on_disk' WHERE slot_id = 10 AND episode_id = 2`)
	control.exec(t, `UPDATE title_rollup SET episodes = (SELECT count(*) FROM slot_episode WHERE slot_id = 10), monitored = (SELECT COALESCE(sum(monitored), 0) FROM slot_episode WHERE slot_id = 10), on_disk = (SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND state = 'on_disk'), missing = (SELECT count(*) FROM slot_episode WHERE slot_id = 10 AND state = 'missing') WHERE slot_id = 10`)
	controlPreview := previewMissing(t, control, "video-missing-preview")
	if len(controlPreview.Items) != 1 || int64(controlPreview.Items[0]) != 1 {
		t.Fatalf("video-missing preview items = %v, want [1]", controlPreview.Items)
	}
	if _, err := control.lib.ApplyScope(ctx, principal, 1, int64(controlPreview.ID), controlPreview.Revision, "video-missing-apply"); err != nil {
		t.Fatalf("control ApplyScope: %v", err)
	}
	controlDispatch, err := control.lib.DispatchFollow(ctx, principal, controlSource, controlAuthority, int64(controlPreview.ID))
	if err != nil {
		t.Fatalf("control DispatchFollow: %v", err)
	}
	if query := queryFor(t, control, controlDispatch.SearchID); !strings.Contains(query, "S01E01") {
		t.Fatalf("video-missing search query = %q, want S01E01", query)
	}
}

func followPayloadDigest(occurrence string) string {
	sum := sha256.Sum256([]byte("boxset.series-follow-payload/1\n" + occurrence))
	return hex.EncodeToString(sum[:])
}

func followBindingDigest(ref auth.AutomationSlotRef, occurrence string, searchID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("boxset.series-follow-binding/1\n%s\n%d\n%d\n%d\n%d\n%d\n%d\n%s",
		ref.ScopeNamespace, ref.ScopeID, ref.ScopeRevision, ref.TitleID, ref.SlotID, ref.RestoreEpoch, searchID, occurrence)))
	return hex.EncodeToString(sum[:])
}

func closeDB(t *testing.T, db *store.DB) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}
