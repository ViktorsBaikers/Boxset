package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/metadata"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	"github.com/ViktorsBaikers/Boxset/internal/secret"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const seriesSeasonBody = `{"id":101,"season_number":1,"episodes":[` +
	`{"id":201,"show_id":101,"season_number":1,"episode_number":1,"air_date":"2026-11-07"},` +
	`{"id":202,"show_id":101,"season_number":1,"episode_number":2,"air_date":"2026-11-14"}]}`

type seriesWorld struct {
	s         *Server
	lib       *library.Library
	libID     int64
	titleID   int64
	slotID    int64
	dir       string
	transport *outbound.Client
}

func newSeriesWorld(t *testing.T) *seriesWorld {
	t.Helper()
	ctx := t.Context()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tv/101/season/1" {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("ETag", "rev-7")
			_, _ = w.Write([]byte(seriesSeasonBody))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	dir := t.TempDir()
	db, err := store.Open(ctx, filepath.Join(dir, "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })

	transport := outbound.New(outbound.Config{
		Slot: func(context.Context) (func(), error) { return func() {}, nil },
		Now:  func() time.Time { return time.Unix(1800000000, 0) },
		After: func(time.Duration) <-chan time.Time {
			ch := make(chan time.Time, 1)
			ch <- time.Unix(1800000000, 0)
			return ch
		},
		Version: "test",
	})
	t.Cleanup(func() { _ = transport.Close(context.Background()) })
	client := metadata.NewClient(db, transport, secret.New(db, dir), metadata.Config{
		EnvKey: "testkey123", BaseURL: srv.URL,
		Now: func() time.Time { return time.Unix(1800000000, 0) },
	})

	lib := library.New(db)
	libID, err := lib.AddLibrary(ctx, library.LibrarySpec{
		Name: "Series", Defaults: library.LibraryDefaults{
			Monitored: true, NamingLanguage: "en", SearchLanguage: "en", Profile: "1080p",
		},
		Template: []library.TemplateSlot{{Key: "1080p", Primary: true}},
	})
	if err != nil {
		t.Fatalf("add library: %v", err)
	}

	s := &Server{}
	s.backend.Store(&Backend{Library: lib, DB: db, Metadata: client})
	return &seriesWorld{s: s, lib: lib, libID: int64(libID), dir: dir, transport: transport}
}

// seriesDelegateCtx attaches the guard-issued actor and principal the
// series delegates derive their domain principal from.
func seriesDelegateCtx(ctx context.Context) context.Context {
	return auth.WithActor(
		auth.WithPrincipal(ctx, auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}}),
		auth.ActorOf(auth.Session{User: auth.User{ID: 1}, Credential: "cookie"}))
}

func (w *seriesWorld) add(t *testing.T) api.SeriesOperation {
	t.Helper()
	op, err := w.s.AddSeries(t.Context(), api.AddSeriesRequest{
		LibraryID: w.libID, Title: "Night Court",
		Candidate: api.ProviderRef{Provider: "tmdb", ID: "101"},
		RequestID: "0123456789abcdef0123456789abcdef",
	})
	if err != nil {
		t.Fatalf("AddSeries: %v", err)
	}
	if op.State != "succeeded" || op.Applied != 2 || op.Total != 2 {
		t.Fatalf("operation = %+v, want succeeded 2/2", op)
	}
	w.titleID = op.TitleID
	slots, err := w.lib.TitleSlots(t.Context(), library.TitleID(w.titleID))
	if err != nil || len(slots) != 1 {
		t.Fatalf("slots = %+v, err %v", slots, err)
	}
	w.slotID = int64(slots[0].ID)
	// A valid source rights window, so stored-metadata reads admit the payload.
	if err := w.s.backend.Load().DB.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `UPDATE series_provider_link SET eligibility = 'current', expires_at = 1893456000 WHERE title_id = ?`, w.titleID); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `UPDATE series_metadata_observation SET eligibility = 'current', expires_at = 1893456000 WHERE title_id = ?`, w.titleID)
		return err
	}); err != nil {
		t.Fatalf("rights window: %v", err)
	}
	// Admit the fetched series observation as active, the state a completed
	// refresh leaves behind, so stored-metadata reads succeed.
	obs, err := fetchSeriesObservation(t.Context(), w.s.backend.Load().Metadata, "tmdb", "101", "tmdb_default")
	if err != nil {
		t.Fatalf("fetch observation: %v", err)
	}
	payload, err := json.Marshal(obs)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.backend.Load().DB.Write(t.Context(), func(tx *sql.Tx) error {
		var admissionRef sql.NullString
		if err := tx.QueryRowContext(t.Context(), `SELECT admission_ref FROM series_provider_link WHERE title_id = ? AND provider = 'tmdb' ORDER BY id LIMIT 1`, w.titleID).Scan(&admissionRef); err != nil {
			return err
		}
		res, err := tx.ExecContext(t.Context(), `
			INSERT INTO series_metadata_observation
				(revision, title_id, payload, origin, admission_ref, admission_revision,
				 configuration_revision, eligibility, eligibility_revision, acquired_at, expires_at)
			VALUES (1, ?, ?, 'source', ?, 1, ?, 'current', 1, ?, 1893456000)`,
			w.titleID, string(payload), admissionRef.String, obs.Evidence.ConfigurationRevision, obs.Evidence.FetchedAt)
		if err != nil {
			return err
		}
		obsID, err := res.LastInsertId()
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(t.Context(), `INSERT INTO series_metadata_active
			(title_id, observation_id, observation_revision) VALUES (?, ?, 1)
			ON CONFLICT (title_id) DO UPDATE SET observation_id = excluded.observation_id,
				observation_revision = excluded.observation_revision`, w.titleID, obsID)
		return err
	}); err != nil {
		t.Fatalf("admit series observation: %v", err)
	}
	return op
}

func TestSeriesIntegrationAddWantedScope(t *testing.T) {
	w := newSeriesWorld(t)
	ctx := seriesDelegateCtx(t.Context())
	op := w.add(t)

	stored, err := w.s.SeriesOperationByID(ctx, w.titleID, op.ID)
	if err == nil {
		if _, ferr := w.s.SeriesOperationByID(ctx, w.titleID+999, op.ID); !errors.Is(ferr, library.ErrNotFound) {
			t.Fatalf("cross-title operation err = %v, want not found", ferr)
		}
	}
	if err != nil {
		t.Fatalf("SeriesOperationByID: %v", err)
	}
	if stored.Action != "series_initialize.associate" || stored.TitleID != w.titleID {
		t.Fatalf("stored operation = %+v", stored)
	}

	authority, err := w.s.SeriesAuthority(ctx, w.titleID)
	if err != nil {
		t.Fatalf("SeriesAuthority: %v", err)
	}
	if len(authority.Slots) != 1 || authority.Slots[0].SlotID != w.slotID {
		t.Fatalf("authority = %+v", authority)
	}

	preview, err := w.s.PreviewSeriesScope(ctx, w.titleID, library.ScopeChange{
		SlotID: w.slotID,
		Target: library.TargetScope{Kind: library.TargetSeries},
		Preset: library.PresetAll, FutureRule: library.FutureRule{Kind: library.FutureNone},
		EvaluationZone: "UTC", RequestID: "preview-req-1",
	})
	if err != nil {
		t.Fatalf("PreviewSeriesScope: %v", err)
	}
	if preview.SelectedCount != 2 {
		t.Fatalf("preview selected = %d, want 2", preview.SelectedCount)
	}
	applied, err := w.s.ApplySeriesScope(ctx, w.titleID, int64(preview.ID), preview.Revision, "apply-req-1")
	if err != nil {
		t.Fatalf("ApplySeriesScope: %v", err)
	}
	if applied.Applied != 2 || applied.Total != 2 || applied.Action != "series_scope.membership" {
		t.Fatalf("applied = %+v, want membership 2/2", applied)
	}

	page, err := w.s.WantedSeries(ctx, library.WantedQuery{TitleID: w.titleID, SlotID: w.slotID, Limit: 50})
	if err != nil {
		t.Fatalf("WantedSeries after apply: %v", err)
	}
	if page.Total != 2 {
		t.Fatalf("wanted total = %d, want 2 (page %+v)", page.Total, page)
	}
	if page.Counts.Desired != 2 || page.Counts.Remaining != 2 {
		t.Fatalf("counts after apply = %+v, want desired/remaining 2", page.Counts)
	}
	first, err := w.s.WantedSeries(ctx, library.WantedQuery{TitleID: w.titleID, SlotID: w.slotID, Limit: 1})
	if err != nil {
		t.Fatalf("WantedSeries page 1: %v", err)
	}
	if len(first.Items) != 1 || first.NextCursor == nil || first.NextCursor.Token() == "" {
		t.Fatalf("page 1 = %+v, want one row with a continuation token", first)
	}
	second, err := w.s.WantedSeries(ctx, library.WantedQuery{TitleID: w.titleID, SlotID: w.slotID, Limit: 1, Cursor: first.NextCursor})
	if err != nil {
		t.Fatalf("WantedSeries page 2: %v", err)
	}
	if len(second.Items) != 1 || second.Items[0].EpisodeID == first.Items[0].EpisodeID {
		t.Fatalf("page 2 = %+v, want the other episode", second.Items)
	}
	if _, err := library.ParseWantedCursor("not-a-cursor"); err == nil {
		t.Fatal("malformed cursor parsed")
	}

	// A policy-only none apply commits zero membership items with 0/0.
	none, err := w.s.PreviewSeriesScope(ctx, w.titleID, library.ScopeChange{
		SlotID: w.slotID,
		Target: library.TargetScope{Kind: library.TargetSeries, MappingRevision: page.MappingRevision},
		Preset: library.PresetNone, FutureRule: library.FutureRule{Kind: library.FutureNone},
		EvaluationZone: "UTC", ExpectedRevision: page.ScopeRevision, RequestID: "preview-req-2",
	})
	if err != nil {
		t.Fatalf("PreviewSeriesScope none: %v", err)
	}
	zero, err := w.s.ApplySeriesScope(ctx, w.titleID, int64(none.ID), none.Revision, "apply-req-2")
	if err != nil {
		t.Fatalf("ApplySeriesScope none: %v", err)
	}
	if zero.Applied != 0 || zero.Total != 0 {
		t.Fatalf("policy-only counters = %d/%d, want 0/0", zero.Applied, zero.Total)
	}
}

func TestSeriesIntegrationMappingOperationFlow(t *testing.T) {
	w := newSeriesWorld(t)
	ctx := seriesDelegateCtx(t.Context())
	w.add(t)

	b := w.s.backend.Load()
	obs, err := fetchSeriesObservation(ctx, b.Metadata, "tmdb", "101", "tmdb_default")
	if err != nil {
		t.Fatalf("fetch observation: %v", err)
	}
	prep, err := w.lib.PrepareMapping(ctx, library.PrepareMappingRequest{
		TitleID: w.titleID,
		Release: library.MappingRelease{
			Ref: "release-1", Title: "Night Court",
			Identities: []library.MappingReleaseIdentity{{
				Namespace: "tmdb", State: "known", Value: "101",
				Source: obs.Evidence.SourceRef,
			}},
		},
		Observation: obs,
		RequestID:   "prep-req-1",
	})
	if err != nil {
		t.Fatalf("PrepareMapping: %v", err)
	}

	// The result read resolves by operation id and returns the independent
	// preview identity; a foreign operation resolves nothing.
	resolved, err := w.s.SeriesMappingResult(ctx, w.titleID, prep.Operation.ID, library.MappingPage{Limit: 50})
	if err != nil {
		t.Fatalf("SeriesMappingResult: %v", err)
	}
	if resolved.ID != prep.Preview.ID {
		t.Fatalf("resolved preview = %d, want prepared %d", resolved.ID, prep.Preview.ID)
	}
	if _, err := w.s.SeriesMappingResult(ctx, w.titleID, 999999, library.MappingPage{Limit: 50}); !errors.Is(err, library.ErrMappingNotFound) {
		t.Fatalf("foreign operation err = %v, want mapping not found", err)
	}

	// Review then apply against the returned preview id, never the operation.
	var decisions []library.MappingDecisionInput
	for _, e := range resolved.Items {
		decisions = append(decisions, library.MappingDecisionInput{EntryID: e.ID, Decision: library.MappingDecisionAccept})
	}
	reviewed, err := w.s.ReviewSeriesMapping(ctx, w.titleID, resolved.ID, resolved.Revision, decisions)
	if err != nil {
		t.Fatalf("ReviewSeriesMapping: %v", err)
	}
	appliedOp, err := w.s.ApplySeriesMapping(ctx, w.titleID, reviewed.ID, reviewed.Revision, "map-apply-1")
	if err != nil {
		t.Fatalf("ApplySeriesMapping: %v", err)
	}
	if appliedOp.Action != "series_mapping.apply" {
		t.Fatalf("applied operation = %+v", appliedOp)
	}
}

func TestSeriesIntegrationFollowDependency(t *testing.T) {
	w := newSeriesWorld(t)
	w.add(t)
	scopeID := w.applyAllScope(t)
	if _, err := w.s.FollowSeries(seriesDelegateCtx(t.Context()), w.titleID, scopeID); !errors.Is(err, library.ErrFollowDependency) {
		t.Fatalf("follow err = %v, want dependency unavailable", err)
	}
}

// stubAutomationAuthority stands in for the capture-time recheck at the
// Library boundary; the concrete Server delegate's own recheck (slot policy,
// profile and source tables) is exercised by the library follow suite. What
// this test proves is the id space: DispatchFollow consumes the sealed
// scope_operation id, never the series_operation id.
type stubAutomationAuthority struct{}

func (stubAutomationAuthority) CurrentBypass() (auth.BypassConfig, bool) {
	return auth.BypassConfig{Revision: 1, ValidatedConfigDigest: strings.Repeat("0", 64)}, true
}

func (stubAutomationAuthority) RecheckSlotAutomation(context.Context, *sql.Tx, auth.AutomationSlotRef, auth.ExecutionBinding, time.Time) error {
	return nil
}

type stubFollowSearch struct{ id int64 }

func (s stubFollowSearch) AcceptFollow(ctx context.Context, tx *sql.Tx, workID, _ int64) (int64, error) {
	if _, err := tx.ExecContext(ctx, `UPDATE series_follow_work SET search_id = ?, state = 'accepted', revision = revision + 1 WHERE id = ?`, s.id, workID); err != nil {
		return 0, err
	}
	return s.id, nil
}

func (w *seriesWorld) applyAllScope(t *testing.T) int64 {
	t.Helper()
	ctx := seriesDelegateCtx(t.Context())
	preview, err := w.s.PreviewSeriesScope(ctx, w.titleID, library.ScopeChange{
		SlotID:         w.slotID,
		Target:         library.TargetScope{Kind: library.TargetSeries},
		Preset:         library.PresetAll,
		FutureRule:     library.FutureRule{Kind: library.FutureNone},
		EvaluationZone: "UTC",
		RequestID:      "follow-preview-1",
	})
	if err != nil {
		t.Fatalf("PreviewSeriesScope: %v", err)
	}
	if _, err := w.s.ApplySeriesScope(ctx, w.titleID, int64(preview.ID), preview.Revision, "follow-apply-1"); err != nil {
		t.Fatalf("ApplySeriesScope: %v", err)
	}
	return int64(preview.ID)
}

func TestSeriesIntegrationFollowDispatchUsesScopeOperationID(t *testing.T) {
	w := newSeriesWorld(t)
	ctx := seriesDelegateCtx(t.Context())
	w.add(t)
	scopeID := w.applyAllScope(t)

	// A foreign title is refused before any dispatch work commits.
	if _, err := w.s.FollowSeries(ctx, w.titleID+999, scopeID); !errors.Is(err, library.ErrFollowNotFound) {
		t.Fatalf("cross-title follow err = %v, want not found", err)
	}

	// The sealed scope operation id (not the series_operation id) is the
	// DispatchFollow key.
	dispatch, err := w.lib.DispatchFollow(ctx, library.ScopePrincipal{Subject: "tester", Manage: true}, stubFollowSearch{id: 55}, stubAutomationAuthority{}, scopeID)
	if err != nil {
		t.Fatalf("DispatchFollow: %v", err)
	}
	if dispatch.SearchID != 55 || dispatch.Work.TitleID != w.titleID || dispatch.Work.ScopeID != scopeID {
		t.Fatalf("dispatch = %+v search %d, want stub search 55 on this scope", dispatch.Work, dispatch.SearchID)
	}
}

func TestSeriesIntegrationFailedAddWritesNothing(t *testing.T) {
	w := newSeriesWorld(t)
	ctx := seriesDelegateCtx(t.Context())
	b := w.s.backend.Load()
	countTitles := func() int64 {
		var n int64
		if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM title`).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	if _, err := w.s.AddSeries(ctx, api.AddSeriesRequest{
		LibraryID: w.libID, Title: "Unsupported",
		Candidate: api.ProviderRef{Provider: "tvdb", ID: "101"},
		RequestID: "0123456789abcdef0123456789abcde0",
	}); err == nil {
		t.Fatal("tvdb add accepted")
	}
	if _, err := w.s.AddSeries(ctx, api.AddSeriesRequest{
		LibraryID: w.libID, Title: "Missing",
		Candidate: api.ProviderRef{Provider: "tmdb", ID: "999"},
		RequestID: "0123456789abcdef0123456789abcde1",
	}); err == nil {
		t.Fatal("missing tmdb add accepted")
	}
	if n := countTitles(); n != 0 {
		t.Fatalf("titles after failed adds = %d, want 0 (no partial writes)", n)
	}
}

func TestSeriesIntegrationTVDBRevisionConflict(t *testing.T) {
	w := newSeriesWorld(t)
	ctx := seriesDelegateCtx(t.Context())
	b := w.s.backend.Load()
	dir := t.TempDir()
	_ = dir
	tvdbClient := metadata.NewClient(b.DB, nil, secret.New(b.DB, t.TempDir()), metadata.Config{
		TVDBProjectKey: "linked-project-key", TVDBChannel: metadata.TVDBChannelRelease,
		Now: func() time.Time { return time.Unix(1800000000, 0) },
	})
	orig := b.Metadata
	b.Metadata = tvdbClient
	defer func() { b.Metadata = orig }()

	// Zero is legitimate only pre-first-PIN: a stale nonzero expectation
	// conflicts inside the write, and the correct revision then succeeds.
	if _, err := w.s.SaveTVDBAccess(ctx, api.TVDBAccessRequest{Mode: "subscriber", PIN: "pin-value", ExpectedRevision: 7}); !errors.Is(err, metadata.ErrTVDBRevisionConflict) {
		t.Fatalf("stale save err = %v, want tvdb revision conflict", err)
	}
	saved, err := w.s.SaveTVDBAccess(ctx, api.TVDBAccessRequest{Mode: "subscriber", PIN: "pin-value", ExpectedRevision: 0})
	if err != nil {
		t.Fatalf("save at revision 0: %v", err)
	}
	if !saved.PINConfigured || saved.Revision != 1 {
		t.Fatalf("saved = %+v, want PIN at revision 1", saved)
	}
	if _, err := w.s.SaveTVDBAccess(ctx, api.TVDBAccessRequest{Mode: "subscriber", PIN: "pin-two", ExpectedRevision: 0}); !errors.Is(err, metadata.ErrTVDBRevisionConflict) {
		t.Fatalf("second stale save err = %v, want tvdb revision conflict", err)
	}
	if _, err := w.s.SaveTVDBAccess(ctx, api.TVDBAccessRequest{Mode: "project", ExpectedRevision: 99}); err == nil {
		t.Fatal("stale mode-only save accepted")
	} else {
		var problem *api.Problem
		if !errors.As(err, &problem) || problem.Code != "revision_conflict" || problem.Status != 409 {
			t.Fatalf("stale mode-only save err = %v, want 409 revision_conflict", err)
		}
	}
}

func TestSeriesIntegrationFollowThroughDelegate(t *testing.T) {
	w := newSeriesWorld(t)
	ctx := seriesDelegateCtx(t.Context())
	w.add(t)
	scopeID := w.applyAllScope(t)
	b := w.s.backend.Load()

	// Seed the source-policy rows the real recheck and AcceptFollow require:
	// profile, one enabled source with ok status, and the slot's indexer key.
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		stmts := []string{
			`INSERT INTO profile (name, cutoff, size_min_mib, created_at, updated_at) VALUES ('1080p', 'hd1080', 0, 1800000000, 1800000000)`,
			`INSERT INTO indexer_config (id, key, name, kind, base_url, api_path, secret_id, enabled, priority, config_revision,
				capability_revision, api_limit, api_window_s, grab_limit, grab_window_s, created_at, updated_at)
				VALUES (1, 'follow', 'Follow', 'newznab', 'http://127.0.0.1', '/api', 1, 1, 5, 1, 1, 10, 60, 5, 60, 0, 0)`,
			`INSERT INTO indexer_status (source_id, state, config_revision, revision) VALUES (1, 'ok', 1, 1)`,
		}
		for _, stmt := range stmts {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO slot_indexer (slot_id, indexer_key) VALUES (?, 'follow')`, w.slotID)
		return err
	}); err != nil {
		t.Fatalf("seed follow source: %v", err)
	}
	b.Indexer = indexer.New(b.DB, w.transport, secret.New(b.DB, w.dir), indexer.Config{
		Now: func() time.Time { return time.Unix(1800000000, 0) },
	})

	follow, err := w.s.FollowSeries(ctx, w.titleID, scopeID)
	if err != nil {
		t.Fatalf("FollowSeries delegate: %v", err)
	}
	if follow.WorkID <= 0 || follow.SearchID <= 0 {
		t.Fatalf("follow = %+v, want real work and search ids", follow)
	}
	if follow.Operation.TitleID != w.titleID || follow.Operation.Action != "series_follow.dispatch" {
		t.Fatalf("follow operation = %+v, want series_follow.dispatch on this title", follow.Operation)
	}
	if follow.State != library.FollowAccepted {
		t.Fatalf("follow state = %q, want accepted", follow.State)
	}
	// Replay returns the same work and search, never a second dispatch.
	again, err := w.s.FollowSeries(ctx, w.titleID, scopeID)
	if err != nil {
		t.Fatalf("FollowSeries replay: %v", err)
	}
	if again.WorkID != follow.WorkID || again.SearchID != follow.SearchID {
		t.Fatalf("replay = %+v, want same work/search as %+v", again, follow)
	}
}
