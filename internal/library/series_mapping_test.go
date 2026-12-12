package library_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

const mappingEvidenceSource = "newznab"

type mappingWorld struct {
	db    *store.DB
	lib   *library.Library
	title int64
	slot  int64
	obs   library.CatalogueObservation
}

func openMappingStore(t *testing.T) *store.DB {
	t.Helper()
	db, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "boxset.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// newMappingWorld seeds one initialized series with two canonical episodes and
// the verified provider crosswalk a reviewed mapping consumes.
func newMappingWorld(t *testing.T) mappingWorld {
	t.Helper()
	db := openMappingStore(t)
	if err := db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name)
			VALUES (1, 'tmdb:101', 'series', 'Night Court')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO series_authority
			(title_id, revision, state, selected_provider, selected_order, mapping_revision, source_health)
			VALUES (1, 3, 'active', 'tmdb', 'tmdb_default', 1, '{"state":"current"}')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO series_provider_link
			(revision, title_id, provider, provider_id, verified_at, payload, origin,
			 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision)
			VALUES (1, 1, 'tmdb', '101', 1700000000, '{}', 'source', 'fixture', 1, 7, 'current', 1)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot
			(id, title_id, slot_key, label, profile, is_primary, owner, monitored, naming_language, search_language)
			VALUES (10, 1, 'series', 'Series', 'HD-1080p', 1, 'local', 1, 'en', 'en')`); err != nil {
			return err
		}
		for _, episode := range []struct {
			id     int64
			ord    int
			season int
			number int
		}{
			{51, 1, 2, 3},
			{52, 2, 2, 4},
		} {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode
				(id, title_id, ord, season, number, air_precision) VALUES (?, 1, ?, ?, ?, 'unknown')`,
				episode.id, episode.ord, episode.season, episode.number); err != nil {
				return err
			}
		}
		for _, link := range []struct {
			episode  int64
			provider string
		}{
			{51, "201"},
			{52, "999"},
		} {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode_provider_link
				(revision, title_id, episode_id, provider, provider_id, verified_at, payload, origin,
				 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision)
				VALUES (1, 1, ?, 'tmdb', ?, 1700000000, '{}', 'source', 'fixture', 1, 7, 'current', 1)`,
				link.episode, link.provider); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	observation, err := library.DecodeTMDBSeason(t.Context(), seriesPage(seriesPageBody, seriesRead()), seriesRead())
	if err != nil {
		t.Fatal(err)
	}
	return mappingWorld{db: db, lib: library.New(db), title: 1, slot: 10, obs: observation}
}

func (w mappingWorld) principal() library.MappingPrincipal {
	return library.MappingPrincipal{Subject: "owner", Manage: true}
}

func (w mappingWorld) release() library.MappingRelease {
	return library.MappingRelease{
		Ref: "release-1", Title: "Night.Court.S02.1080p",
		Identities: []library.MappingReleaseIdentity{
			{Namespace: "tmdb", State: "known", Value: "101", Source: mappingEvidenceSource},
		},
	}
}

func (w mappingWorld) prepare(t *testing.T, requestID string, obs library.CatalogueObservation) library.MappingPreparation {
	t.Helper()
	prep, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
		TitleID: w.title, Release: w.release(), Observation: obs, RequestID: requestID,
	})
	if err != nil {
		t.Fatalf("prepare %s: %v", requestID, err)
	}
	return prep
}

func (w mappingWorld) review(t *testing.T, preview library.MappingPreview, decision string) {
	t.Helper()
	decisions := make([]library.MappingDecisionInput, 0, len(preview.Items))
	for _, item := range preview.Items {
		decisions = append(decisions, library.MappingDecisionInput{EntryID: item.ID, Decision: decision})
	}
	if _, err := w.lib.ReviewMapping(t.Context(), w.principal(), w.title, preview.ID,
		preview.Revision, decisions); err != nil {
		t.Fatalf("review: %v", err)
	}
}

func (w mappingWorld) setEpisodeCoordinates(t *testing.T, episodeID int64, season, number int) {
	t.Helper()
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE episode SET season = ?, number = ? WHERE id = ?`,
			season, number, episodeID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSeriesMapping(t *testing.T) {
	w := newMappingWorld(t)

	t.Run("matched and new stay distinct", func(t *testing.T) {
		prep := w.prepare(t, "req-matched", w.obs)
		if prep.Operation.Applied != 2 || prep.Operation.Total != 2 || prep.Operation.State != "succeeded" {
			t.Fatalf("operation = %+v", prep.Operation)
		}
		if prep.Preview.Matched != 1 || prep.Preview.New != 1 || prep.Preview.Ambiguous != 0 || prep.Preview.Removed != 0 {
			t.Fatalf("counts = %+v", prep.Preview)
		}
		for _, item := range prep.Preview.Items {
			switch item.ProviderID {
			case "201":
				if item.Disposition != library.DispositionMatched || item.Equivalence != library.MappingEquivalenceDescriptiveOnly ||
					len(item.EpisodeIDs) != 1 || item.EpisodeIDs[0] != 51 {
					t.Fatalf("matched entry = %+v", item)
				}
			case "202":
				if item.Disposition != library.DispositionNew || item.Equivalence != library.MappingEquivalenceKnownWhole {
					t.Fatalf("new entry = %+v", item)
				}
			default:
				t.Fatalf("unexpected provider %q", item.ProviderID)
			}
			if item.Decision != library.MappingDecisionPending {
				t.Fatalf("entry %d starts decided: %q", item.ID, item.Decision)
			}
		}
		if prep.Preview.ID == prep.Operation.ID {
			t.Fatal("preview id equals its preparation operation id")
		}
	})

	t.Run("moved coordinates are ambiguous", func(t *testing.T) {
		w.setEpisodeCoordinates(t, 51, 2, 5)
		prep := w.prepare(t, "req-moved", w.obs)
		if prep.Preview.Ambiguous != 1 {
			t.Fatalf("counts = %+v", prep.Preview)
		}
		for _, item := range prep.Preview.Items {
			if item.ProviderID == "201" && (item.Disposition != library.DispositionAmbiguous ||
				item.Equivalence != library.MappingEquivalenceUnknown) {
				t.Fatalf("moved entry = %+v", item)
			}
		}
		w.setEpisodeCoordinates(t, 51, 2, 3)
	})

	t.Run("complete enumeration can remove", func(t *testing.T) {
		complete := w.obs
		complete.Enumeration = library.EnumerationComplete
		prep := w.prepare(t, "req-removed", complete)
		if prep.Preview.Removed != 1 || prep.Preview.Matched != 1 || prep.Preview.New != 1 {
			t.Fatalf("counts = %+v", prep.Preview)
		}
		for _, item := range prep.Preview.Items {
			if item.Disposition == library.DispositionRemoved &&
				(item.ProviderID != "999" || len(item.EpisodeIDs) != 1 || item.EpisodeIDs[0] != 52) {
				t.Fatalf("removed entry = %+v", item)
			}
		}
	})

	t.Run("partial enumeration cannot remove", func(t *testing.T) {
		prep := w.prepare(t, "req-partial", w.obs)
		if prep.Preview.Removed != 0 {
			t.Fatalf("partial observation removed coverage: %+v", prep.Preview)
		}
	})
}

func TestSeriesMappingResultLink(t *testing.T) {
	w := newMappingWorld(t)
	first := w.prepare(t, "req-first", w.obs)
	second := w.prepare(t, "req-second", w.obs)
	if first.Preview.ID == second.Preview.ID || first.Operation.ID == second.Operation.ID {
		t.Fatalf("two preparations share identity: %+v / %+v", first.Preview, second.Preview)
	}

	read := func(titleID, operationID int64) (library.MappingPreview, error) {
		return w.lib.ReadMappingResult(t.Context(), w.principal(), titleID, operationID, library.MappingPage{})
	}

	got, err := read(w.title, first.Operation.ID)
	if err != nil {
		t.Fatalf("read first: %v", err)
	}
	if got.ID != first.Preview.ID || got.Revision != first.Preview.Revision ||
		got.BaseAuthorityRevision != 3 || got.BaseMappingRevision != 1 || got.Active {
		t.Fatalf("first result = %+v", got)
	}
	other, err := read(w.title, second.Operation.ID)
	if err != nil {
		t.Fatalf("read second: %v", err)
	}
	if other.ID != second.Preview.ID || other.ID == got.ID {
		t.Fatalf("second result = %+v, want its own preview %d", other, second.Preview.ID)
	}

	t.Run("bounded pages", func(t *testing.T) {
		firstPage, err := w.lib.ReadMappingResult(t.Context(), w.principal(), w.title,
			first.Operation.ID, library.MappingPage{Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		if len(firstPage.Items) != 1 || firstPage.Next == nil {
			t.Fatalf("first page = %+v", firstPage)
		}
		secondPage, err := w.lib.ReadMappingResult(t.Context(), w.principal(), w.title,
			first.Operation.ID, *firstPage.Next)
		if err != nil {
			t.Fatal(err)
		}
		if len(secondPage.Items) != 1 || secondPage.Next != nil ||
			secondPage.Items[0].ID == firstPage.Items[0].ID {
			t.Fatalf("second page = %+v", secondPage)
		}
	})

	t.Run("principal guards", func(t *testing.T) {
		anonymous := library.MappingPrincipal{}
		noManage := library.MappingPrincipal{Subject: "reader"}
		// A read-only principal may read mapping results and previews; only
		// anonymous is refused reads, and review/apply always need Manage.
		if got, err := w.lib.ReadMappingResult(t.Context(), noManage, w.title,
			first.Operation.ID, library.MappingPage{}); err != nil || got.ID != first.Preview.ID {
			t.Fatalf("no-manage result read = %+v, %v", got, err)
		}
		if got, err := w.lib.ReadMapping(t.Context(), noManage, w.title,
			first.Preview.ID, library.MappingPage{}); err != nil || got.ID != first.Preview.ID {
			t.Fatalf("no-manage preview read = %+v, %v", got, err)
		}
		if _, err := w.lib.ReadMappingResult(t.Context(), anonymous, w.title,
			first.Operation.ID, library.MappingPage{}); !errors.Is(err, library.ErrMappingForbidden) {
			t.Fatalf("anonymous result read error = %v", err)
		}
		if _, err := w.lib.ReadMapping(t.Context(), anonymous, w.title,
			first.Preview.ID, library.MappingPage{}); !errors.Is(err, library.ErrMappingForbidden) {
			t.Fatalf("anonymous preview read error = %v", err)
		}
		for name, principal := range map[string]library.MappingPrincipal{
			"anonymous": anonymous, "no manage": noManage,
		} {
			decisions := []library.MappingDecisionInput{{EntryID: first.Preview.Items[0].ID, Decision: library.MappingDecisionRetain}}
			if _, err := w.lib.ReviewMapping(t.Context(), principal, w.title, first.Preview.ID,
				first.Preview.Revision, decisions); !errors.Is(err, library.ErrMappingForbidden) {
				t.Fatalf("%s review error = %v", name, err)
			}
			if _, err := w.lib.ApplyMapping(t.Context(), principal, w.title, first.Preview.ID,
				first.Preview.Revision, "guard"); !errors.Is(err, library.ErrMappingForbidden) {
				t.Fatalf("%s apply error = %v", name, err)
			}
		}
	})

	t.Run("authorize failure writes nothing", func(t *testing.T) {
		guarded := library.New(w.db)
		guarded.Authorize = func(context.Context, *sql.Tx) error { return errors.New("authority denied") }
		if _, err := guarded.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: w.title, Release: w.release(), Observation: w.obs, RequestID: "guarded",
		}); err == nil || !strings.Contains(err.Error(), "authority denied") {
			t.Fatalf("authorize failure = %v", err)
		}
	})

	t.Run("reopen by preview id keeps the exact revision", func(t *testing.T) {
		reopened := library.New(w.db)
		exact, err := reopened.ReadMapping(t.Context(), w.principal(), w.title, first.Preview.ID, library.MappingPage{})
		if err != nil {
			t.Fatal(err)
		}
		if exact.ID != first.Preview.ID || exact.Revision != first.Preview.Revision ||
			exact.SourceDigest != first.Preview.SourceDigest || exact.ID == second.Preview.ID {
			t.Fatalf("reopened preview = %+v, want %d", exact, first.Preview.ID)
		}
	})

	t.Run("lost acknowledgement reopens by exact operation", func(t *testing.T) {
		reopened := library.New(w.db)
		again, err := reopened.ReadMappingResult(t.Context(), w.principal(), w.title, first.Operation.ID, library.MappingPage{})
		if err != nil {
			t.Fatal(err)
		}
		if again.ID != first.Preview.ID || again.SourceDigest != first.Preview.SourceDigest {
			t.Fatalf("reopened result = %+v", again)
		}
	})

	t.Run("same request replays the same relation", func(t *testing.T) {
		replay, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: w.title, Release: w.release(), Observation: w.obs, RequestID: "req-first",
		})
		if err != nil {
			t.Fatal(err)
		}
		if replay.Operation.ID != first.Operation.ID || replay.Preview.ID != first.Preview.ID {
			t.Fatalf("replay = %+v, want %+v", replay, first)
		}
	})

	t.Run("same request survives an authority move", func(t *testing.T) {
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE series_authority SET revision = revision + 1 WHERE title_id = ?`, w.title)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		replay, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: w.title, Release: w.release(), Observation: w.obs, RequestID: "req-first",
		})
		if err != nil {
			t.Fatalf("replay after authority move: %v", err)
		}
		if replay.Operation.ID != first.Operation.ID || replay.Preview.ID != first.Preview.ID {
			t.Fatalf("replay after move = %+v, want the original relation", replay)
		}
	})

	t.Run("concurrent same request converges", func(t *testing.T) {
		ctx := t.Context()
		var wg sync.WaitGroup
		results := make([]library.MappingPreparation, 4)
		errs := make([]error, 4)
		for i := range results {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				results[i], errs[i] = w.lib.PrepareMapping(ctx, library.PrepareMappingRequest{
					TitleID: w.title, Release: w.release(), Observation: w.obs, RequestID: "req-concurrent",
				})
			}(i)
		}
		wg.Wait()
		for i := range results {
			if errs[i] != nil {
				t.Fatalf("concurrent %d: %v", i, errs[i])
			}
			if results[i].Operation.ID != results[0].Operation.ID || results[i].Preview.ID != results[0].Preview.ID {
				t.Fatalf("concurrent result %d = %+v, want the first relation", i, results[i])
			}
		}
	})

	t.Run("changed payload is rejected", func(t *testing.T) {
		changed := w.obs
		changed.Episodes = append([]library.EpisodeObservation(nil), w.obs.Episodes...)
		changed.Episodes[0].ProviderID = "250"
		if _, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: w.title, Release: w.release(), Observation: changed, RequestID: "req-first",
		}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("changed payload error = %v", err)
		}
	})

	t.Run("wrong title and unrelated results are not exposed", func(t *testing.T) {
		if _, err := read(w.title+1, first.Operation.ID); !errors.Is(err, library.ErrMappingNotFound) {
			t.Fatalf("wrong title error = %v", err)
		}
		var applyID int64
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `INSERT INTO series_operation
				(revision, title_id, action, state, applied, total, request_id, created_at, updated_at)
				VALUES (1, ?, 'series_mapping.apply', 'succeeded', 2, 2, 'apply-read', 0, 0) RETURNING id`,
				w.title).Scan(&applyID)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := read(w.title, applyID); !errors.Is(err, library.ErrMappingNotFound) {
			t.Fatalf("apply operation error = %v", err)
		}
	})

	t.Run("preparation states stay distinct", func(t *testing.T) {
		states := []struct {
			state string
			want  error
		}{
			{"pending", library.ErrMappingNotReady},
			{"running", library.ErrMappingNotReady},
			{"reconciling", library.ErrMappingNotReady},
			{"review", library.ErrMappingConflict},
			{"failed", library.ErrMappingConflict},
		}
		for _, tc := range states {
			var operationID int64
			if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
				return tx.QueryRowContext(t.Context(), `INSERT INTO series_operation
					(revision, title_id, action, state, applied, total, request_id, created_at, updated_at)
					VALUES (1, ?, 'series_mapping.prepare', ?, 0, 0, ?, 0, 0) RETURNING id`,
					w.title, tc.state, "state-"+tc.state).Scan(&operationID)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := read(w.title, operationID); !errors.Is(err, tc.want) {
				t.Fatalf("%s error = %v, want %v", tc.state, err, tc.want)
			}
		}
	})

	t.Run("succeeded without a relation is a conflict", func(t *testing.T) {
		var operationID int64
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `INSERT INTO series_operation
				(revision, title_id, action, state, applied, total, request_id, created_at, updated_at)
				VALUES (1, ?, 'series_mapping.prepare', 'succeeded', 2, 2, 'lonely', 4102444800, 4102444800) RETURNING id`,
				w.title).Scan(&operationID)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := read(w.title, operationID); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("unlinked success error = %v", err)
		}
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `INSERT INTO mapping_generation
				(id, revision, title_id, base_authority_revision, base_mapping_revision, source_digest, active)
				VALUES (99, 1, ?, 3, 1, ?, 0)`, w.title, first.Preview.SourceDigest)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.lib.ReadMapping(t.Context(), w.principal(), w.title, 99, library.MappingPage{}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("unlinked preview read error = %v", err)
		}
	})

	t.Run("expired preview is stale", func(t *testing.T) {
		fresh := newMappingWorld(t)
		prep := fresh.prepare(t, "req-expired", fresh.obs)
		if err := fresh.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE series_operation SET created_at = 1, updated_at = 1 WHERE id = ?`,
				prep.Operation.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := fresh.lib.ReadMappingResult(t.Context(), fresh.principal(), fresh.title,
			prep.Operation.ID, library.MappingPage{}); !errors.Is(err, library.ErrMappingStale) {
			t.Fatalf("expired error = %v", err)
		}
	})

	t.Run("latest preview never replaces the exact relation", func(t *testing.T) {
		fresh := newMappingWorld(t)
		exactPrep := fresh.prepare(t, "req-exact", fresh.obs)
		latest := fresh.prepare(t, "req-latest", fresh.obs)
		exact, err := fresh.lib.ReadMappingResult(t.Context(), fresh.principal(), fresh.title,
			exactPrep.Operation.ID, library.MappingPage{})
		if err != nil {
			t.Fatal(err)
		}
		if exact.ID == latest.Preview.ID || exact.ID != exactPrep.Preview.ID {
			t.Fatalf("exact result = %+v, want %d", exact, exactPrep.Preview.ID)
		}
	})
}

func TestSeriesMappingProgress(t *testing.T) {
	w := newMappingWorld(t)
	prep := w.prepare(t, "req-progress", w.obs)
	if prep.Operation.Action != "series_mapping.prepare" || prep.Operation.Applied != 2 || prep.Operation.Total != 2 {
		t.Fatalf("preparation operation = %+v", prep.Operation)
	}

	if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID, prep.Preview.Revision, "apply-pending"); !errors.Is(err, library.ErrMappingConflict) {
		t.Fatalf("pending apply error = %v", err)
	}

	decisions := []library.MappingDecisionInput{
		{EntryID: prep.Preview.Items[0].ID, Decision: library.MappingDecisionAccept},
		{EntryID: prep.Preview.Items[1].ID, Decision: library.MappingDecisionReject},
	}
	if _, err := w.lib.ReviewMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision, decisions); err != nil {
		t.Fatal(err)
	}
	operation, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision, "apply-progress")
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if operation.Action != "series_mapping.apply" || operation.Applied != 1 || operation.Total != 2 ||
		operation.State != "succeeded" {
		t.Fatalf("apply operation = %+v", operation)
	}
	replay, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision, "apply-progress")
	if err != nil {
		t.Fatal(err)
	}
	if replay.ID != operation.ID || replay.Applied != 1 || replay.Total != 2 {
		t.Fatalf("apply replay = %+v, want %+v", replay, operation)
	}
	var authorityState, provider, order string
	var mappingRevision int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT state, selected_provider, selected_order, mapping_revision
			FROM series_authority WHERE title_id = ?`, w.title).
			Scan(&authorityState, &provider, &order, &mappingRevision)
	}); err != nil {
		t.Fatal(err)
	}
	if authorityState != "active" || provider != "tmdb" || order != "tmdb_default" || mappingRevision != 2 {
		t.Fatalf("authority after apply = %s/%s/%s rev %d", authorityState, provider, order, mappingRevision)
	}
	if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision+1, "apply-progress"); !errors.Is(err, library.ErrMappingStale) {
		t.Fatalf("changed apply payload error = %v", err)
	}

	t.Run("expired review and apply refuse", func(t *testing.T) {
		fresh := newMappingWorld(t)
		prep := fresh.prepare(t, "req-expired-write", fresh.obs)
		if err := fresh.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE series_operation SET created_at = 1 WHERE id = ?`, prep.Operation.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		decisions := []library.MappingDecisionInput{{EntryID: prep.Preview.Items[0].ID, Decision: library.MappingDecisionAccept}}
		if _, err := fresh.lib.ReviewMapping(t.Context(), fresh.principal(), fresh.title, prep.Preview.ID,
			prep.Preview.Revision, decisions); !errors.Is(err, library.ErrMappingStale) {
			t.Fatalf("expired review error = %v", err)
		}
		if _, err := fresh.lib.ApplyMapping(t.Context(), fresh.principal(), fresh.title, prep.Preview.ID,
			prep.Preview.Revision, "expired-apply"); !errors.Is(err, library.ErrMappingStale) {
			t.Fatalf("expired apply error = %v", err)
		}
	})

	t.Run("retain is an accepted decision", func(t *testing.T) {
		fresh := newMappingWorld(t)
		prep := fresh.prepare(t, "req-retain", fresh.obs)
		decisions := []library.MappingDecisionInput{
			{EntryID: prep.Preview.Items[0].ID, Decision: library.MappingDecisionRetain},
			{EntryID: prep.Preview.Items[1].ID, Decision: library.MappingDecisionRetain},
		}
		if _, err := fresh.lib.ReviewMapping(t.Context(), fresh.principal(), fresh.title, prep.Preview.ID,
			prep.Preview.Revision, decisions); err != nil {
			t.Fatal(err)
		}
		operation, err := fresh.lib.ApplyMapping(t.Context(), fresh.principal(), fresh.title, prep.Preview.ID,
			prep.Preview.Revision, "retain-apply")
		if err != nil || operation.Applied != 2 {
			t.Fatalf("retain apply = %+v / %v", operation, err)
		}
	})

	t.Run("stale authority refuses activation", func(t *testing.T) {
		stale := w.prepare(t, "req-stale", w.obs)
		w.review(t, stale.Preview, library.MappingDecisionAccept)
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE series_authority SET revision = revision + 1 WHERE title_id = ?`, w.title)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, stale.Preview.ID,
			stale.Preview.Revision, "apply-stale"); !errors.Is(err, library.ErrMappingStale) {
			t.Fatalf("stale apply error = %v", err)
		}
		var active int64
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT id FROM mapping_generation WHERE title_id = ? AND active = 1`,
				w.title).Scan(&active)
		}); err != nil {
			t.Fatal(err)
		}
		if active != prep.Preview.ID {
			t.Fatalf("active generation = %d, want the prior %d", active, prep.Preview.ID)
		}
	})

	t.Run("mapping apply restage bound is explicit", func(t *testing.T) {
		fresh := newMappingWorld(t)
		for _, requestID := range []string{"restage-a", "restage-b", "restage-c"} {
			fresh.prepare(t, requestID, fresh.obs)
		}
		if _, err := fresh.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: fresh.title, Release: fresh.release(), Observation: fresh.obs, RequestID: "restage-d",
		}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("fourth preparation error = %v", err)
		}
	})
}

func TestSeriesMappingApplyGuards(t *testing.T) {
	t.Run("ambiguous recut cannot activate", func(t *testing.T) {
		w := newMappingWorld(t)
		w.setEpisodeCoordinates(t, 51, 2, 5)
		prep := w.prepare(t, "req-ambiguous-apply", w.obs)
		w.review(t, prep.Preview, library.MappingDecisionAccept)
		if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
			prep.Preview.Revision, "apply-ambiguous"); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("ambiguous apply error = %v", err)
		}
		var active int
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM mapping_generation WHERE title_id = ? AND active = 1`,
				w.title).Scan(&active)
		}); err != nil {
			t.Fatal(err)
		}
		if active != 0 {
			t.Fatalf("ambiguous proposal activated %d generations", active)
		}
	})

	t.Run("zero-entry activation is refused", func(t *testing.T) {
		w := newMappingWorld(t)
		prep := w.prepare(t, "req-empty", w.obs)
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `DELETE FROM mapping_entry WHERE generation_id = ?`, prep.Preview.ID)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
			prep.Preview.Revision, "apply-empty"); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("empty apply error = %v", err)
		}
	})

	t.Run("active preview cannot be reviewed again", func(t *testing.T) {
		w := newMappingWorld(t)
		prep := w.prepare(t, "req-active-review", w.obs)
		w.review(t, prep.Preview, library.MappingDecisionAccept)
		if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
			prep.Preview.Revision, "apply-active"); err != nil {
			t.Fatal(err)
		}
		decisions := []library.MappingDecisionInput{{EntryID: prep.Preview.Items[0].ID, Decision: library.MappingDecisionReject}}
		if _, err := w.lib.ReviewMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
			prep.Preview.Revision, decisions); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("post-activation review error = %v", err)
		}
	})

	t.Run("identical reviewer replay is idempotent", func(t *testing.T) {
		w := newMappingWorld(t)
		prep := w.prepare(t, "req-replay-review", w.obs)
		decisions := []library.MappingDecisionInput{{EntryID: prep.Preview.Items[0].ID, Decision: library.MappingDecisionAccept}}
		first, err := w.lib.ReviewMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
			prep.Preview.Revision, decisions)
		if err != nil {
			t.Fatal(err)
		}
		second, err := w.lib.ReviewMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
			prep.Preview.Revision, decisions)
		if err != nil {
			t.Fatal(err)
		}
		if first.Revision != second.Revision || first.Items[0].Decision != second.Items[0].Decision ||
			second.Items[0].Decision != library.MappingDecisionAccept {
			t.Fatalf("replayed review = %+v vs %+v", first, second)
		}
	})
}

// TestSeriesMappingApplyPagesAllEntries proves activation reads every proposal
// entry, so a pending or ambiguous entry after the first page cannot be skipped.
func TestSeriesMappingApplyPagesAllEntries(t *testing.T) {
	w := newMappingWorld(t)
	prep := w.prepare(t, "req-page-all", w.obs)
	evidence := `{"provider":"tmdb","providerId":"bulk","season":3,"number":1,"equivalence":"known_whole","source":{}}`
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		for i := range 499 {
			id := int64(1000 + i)
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO mapping_entry
				(generation_id, generation_revision, id, ordinal, disposition, evidence)
				VALUES (?, 1, ?, ?, 'matched', ?)`, prep.Preview.ID, id, 2+i, evidence); err != nil {
				return err
			}
			if i == 498 {
				continue
			}
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO mapping_decision
				(generation_id, generation_revision, entry_id, decision, decided_at) VALUES (?, 1, ?, 'accept', 1)`,
				prep.Preview.ID, id); err != nil {
				return err
			}
		}
		for _, id := range []int64{1, 2} {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO mapping_decision
				(generation_id, generation_revision, entry_id, decision, decided_at) VALUES (?, 1, ?, 'accept', 1)`,
				prep.Preview.ID, id); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision, "apply-page-all"); !errors.Is(err, library.ErrMappingConflict) {
		t.Fatalf("pending entry past the first page error = %v", err)
	}
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `INSERT INTO mapping_decision
			(generation_id, generation_revision, entry_id, decision, decided_at) VALUES (?, 1, 1498, 'accept', 1)`,
			prep.Preview.ID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	operation, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision, "apply-page-all")
	if err != nil {
		t.Fatalf("apply after every decision: %v", err)
	}
	if operation.Total != 501 || operation.Applied != 501 {
		t.Fatalf("paged apply operation = %+v, want 501/501", operation)
	}

	t.Run("prepare rejects a proposal over the page bound", func(t *testing.T) {
		over := newMappingWorld(t)
		if err := over.db.Write(t.Context(), func(tx *sql.Tx) error {
			for i := range 500 {
				id := int64(1000 + i)
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode
					(id, title_id, ord, season, number, air_precision) VALUES (?, 1, ?, 3, ?, 'unknown')`,
					id, 3+i, i+1); err != nil {
					return err
				}
				if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode_provider_link
					(revision, title_id, episode_id, provider, provider_id, verified_at, payload, origin,
					 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision)
					VALUES (1, 1, ?, 'tmdb', ?, 1700000000, '{}', 'source', 'fixture', 1, 7, 'current', 1)`,
					id, strconv.Itoa(500000+i)); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		complete := over.obs
		complete.Enumeration = library.EnumerationComplete
		if _, err := over.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: over.title, Release: over.release(), Observation: complete, RequestID: "over-bound",
		}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("over-bound preparation error = %v", err)
		}
	})
}

func TestSeriesMappingObservationSubject(t *testing.T) {
	w := newMappingWorld(t)
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name)
			VALUES (2, 'tmdb:102', 'series', 'Another Series')`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO series_provider_link
			(revision, title_id, provider, provider_id, verified_at, payload, origin,
			 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision)
			VALUES (1, 2, 'tmdb', '102', 1700000000, '{}', 'source', 'fixture', 1, 7, 'current', 1)`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	other := w.obs
	other.Series = library.ProviderRef{Provider: "tmdb", ID: "102"}
	if _, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
		TitleID: w.title, Release: w.release(), Observation: other, RequestID: "other-series",
	}); !errors.Is(err, library.ErrMappingConflict) {
		t.Fatalf("foreign series under the same provider/order error = %v", err)
	}
}

// TestSeriesMappingLinkedCoverage proves activation never rewrites the
// canonical file or history links, and a refused activation leaves the prior
// generation and every link in place.
func TestSeriesMappingLinkedCoverage(t *testing.T) {
	w := newMappingWorld(t)
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO slot_episode
			(slot_id, episode_id, title_id, ord, monitored, state, size_bytes) VALUES (10, 51, 1, 1, 1, 'on_disk', 42)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO file
			(id, slot_id, root_key, relative_path, size_bytes) VALUES (7, 10, 'series', 'S02E03.mkv', 42)`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO episode_required_part
			(id, title_id, episode_id, revision, label, evidence) VALUES (1, 1, 51, 1, 'main', '{}')`); err != nil {
			return err
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO download_history
			(id, kind, title_id, imported_identity, event_key, event_time, observed_at, detail, created_at)
			VALUES (1, 'imported_source', 1, 'import-1', 'event-1', 1, 1, '{}', 1)`); err != nil {
			return err
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO download_history_mapping
			(history_id, ordinal, title_id, episode_id, required_part_id, file_path, evidence)
			VALUES (1, 0, 1, 51, 1, 'S02E03.mkv', 'imported')`)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	prep := w.prepare(t, "req-link", w.obs)
	w.review(t, prep.Preview, library.MappingDecisionAccept)
	if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, prep.Preview.ID,
		prep.Preview.Revision, "apply-link"); err != nil {
		t.Fatalf("apply: %v", err)
	}
	assertMappingLinks(t, w, 51, "on_disk", 7, 51)

	complete := w.obs
	complete.Enumeration = library.EnumerationComplete
	second := w.prepare(t, "req-link-2", complete)
	if second.Preview.Removed != 1 {
		t.Fatalf("removal preview = %+v", second.Preview)
	}
	w.review(t, second.Preview, library.MappingDecisionAccept)
	if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, second.Preview.ID,
		second.Preview.Revision, "apply-link-removal"); err != nil {
		t.Fatalf("removal apply: %v", err)
	}
	assertMappingLinks(t, w, 51, "on_disk", 7, 51)
	assertGenerationActivity(t, w, prep.Preview.ID, second.Preview.ID)

	third := w.prepare(t, "req-link-3", w.obs)
	w.review(t, third.Preview, library.MappingDecisionAccept)
	if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.ExecContext(t.Context(), `UPDATE series_authority SET mapping_revision = mapping_revision + 1 WHERE title_id = ?`, w.title)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.lib.ApplyMapping(t.Context(), w.principal(), w.title, third.Preview.ID,
		third.Preview.Revision, "apply-link-stale"); !errors.Is(err, library.ErrMappingStale) {
		t.Fatalf("stale apply error = %v", err)
	}
	assertMappingLinks(t, w, 51, "on_disk", 7, 51)
	assertGenerationActivity(t, w, second.Preview.ID, 0)
}

// assertGenerationActivity proves at most one active generation and the exact
// old/new split. A zero newActive expects the old generation to stay active.
func assertGenerationActivity(t *testing.T, w mappingWorld, oldActive, newActive int64) {
	t.Helper()
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM mapping_generation WHERE title_id = ? AND active = 1`,
			w.title).Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			t.Fatalf("active generations = %d, want 1", count)
		}
		var active int64
		if err := tx.QueryRowContext(t.Context(), `SELECT id FROM mapping_generation WHERE title_id = ? AND active = 1`,
			w.title).Scan(&active); err != nil {
			return err
		}
		want := newActive
		if want == 0 {
			want = oldActive
		}
		if active != want {
			t.Fatalf("active generation = %d, want %d", active, want)
		}
		var old int
		if err := tx.QueryRowContext(t.Context(), `SELECT active FROM mapping_generation WHERE id = ?`, oldActive).Scan(&old); err != nil {
			return err
		}
		if newActive != 0 && old != 0 {
			t.Fatalf("prior generation %d is still active", oldActive)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertMappingLinks(t *testing.T, w mappingWorld, episode int64, state string, fileID, historyEpisode int64) {
	t.Helper()
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		var gotState string
		var size int64
		if err := tx.QueryRowContext(t.Context(), `SELECT state, size_bytes FROM slot_episode
			WHERE slot_id = 10 AND episode_id = ?`, episode).Scan(&gotState, &size); err != nil {
			return err
		}
		if gotState != state || size != 42 {
			t.Fatalf("slot episode = %s/%d, want %s/42", gotState, size, state)
		}
		var gotFile int64
		if err := tx.QueryRowContext(t.Context(), `SELECT id FROM file WHERE slot_id = 10 AND relative_path = 'S02E03.mkv'`).
			Scan(&gotFile); err != nil {
			return err
		}
		if gotFile != fileID {
			t.Fatalf("file = %d, want %d", gotFile, fileID)
		}
		var gotEpisode int64
		if err := tx.QueryRowContext(t.Context(), `SELECT episode_id FROM download_history_mapping
			WHERE history_id = 1 AND ordinal = 0`).Scan(&gotEpisode); err != nil {
			return err
		}
		if gotEpisode != historyEpisode {
			t.Fatalf("history episode = %d, want %d", gotEpisode, historyEpisode)
		}
		var partEpisode int64
		if err := tx.QueryRowContext(t.Context(), `SELECT episode_id FROM episode_required_part
			WHERE id = 1 AND title_id = 1`).Scan(&partEpisode); err != nil {
			return err
		}
		if partEpisode != historyEpisode {
			t.Fatalf("required part episode = %d, want %d", partEpisode, historyEpisode)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestSeriesMappingProviderIdentities(t *testing.T) {
	w := newMappingWorld(t)

	t.Run("same name keeps its provider id", func(t *testing.T) {
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			if _, err := tx.ExecContext(t.Context(), `INSERT INTO title (id, metadata_id, kind, name)
				VALUES (2, 'tmdb:102', 'series', 'Night Court')`); err != nil {
				return err
			}
			_, err := tx.ExecContext(t.Context(), `INSERT INTO series_provider_link
				(revision, title_id, provider, provider_id, verified_at, payload, origin,
				 admission_ref, admission_revision, configuration_revision, eligibility, eligibility_revision)
				VALUES (1, 2, 'tmdb', '102', 1700000000, '{}', 'source', 'fixture', 1, 7, 'current', 1)`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		release := w.release()
		release.Identities[0].Value = "102"
		if _, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: w.title, Release: release, Observation: w.obs, RequestID: "identity-other",
		}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("same-name other id error = %v", err)
		}
	})

	cases := []struct {
		name       string
		identities []library.MappingReleaseIdentity
	}{
		{"missing identity", nil},
		{"partial unknown identity", []library.MappingReleaseIdentity{{Namespace: "tmdb", State: "unknown", Value: "", Source: mappingEvidenceSource}}},
		{"namespace inversion", []library.MappingReleaseIdentity{{Namespace: "tvdb", State: "known", Value: "101", Source: mappingEvidenceSource}}},
		{"invalid identity", []library.MappingReleaseIdentity{{Namespace: "tmdb", State: "known", Value: "0", Source: mappingEvidenceSource}}},
		{"missing provenance", []library.MappingReleaseIdentity{{Namespace: "tmdb", State: "known", Value: "101"}}},
		{"bad imdb", []library.MappingReleaseIdentity{
			{Namespace: "tmdb", State: "known", Value: "101", Source: mappingEvidenceSource},
			{Namespace: "imdb", State: "known", Value: "0133093", Source: mappingEvidenceSource},
		}},
		{"conflicting identities", []library.MappingReleaseIdentity{
			{Namespace: "tmdb", State: "known", Value: "101", Source: mappingEvidenceSource},
			{Namespace: "tmdb", State: "known", Value: "102", Source: mappingEvidenceSource},
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
				TitleID:     w.title,
				Release:     library.MappingRelease{Ref: "bad", Title: "Night.Court", Identities: tc.identities},
				Observation: w.obs, RequestID: "bad-" + tc.name,
			}); !errors.Is(err, library.ErrMappingConflict) {
				t.Fatalf("error = %v, want mapping conflict", err)
			}
		})
	}

	t.Run("duplicate identical namespace prepares once", func(t *testing.T) {
		fresh := newMappingWorld(t)
		release := fresh.release()
		release.Identities = append(release.Identities, release.Identities[0])
		if _, err := fresh.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: fresh.title, Release: release, Observation: fresh.obs, RequestID: "duplicate",
		}); err != nil {
			t.Fatalf("duplicate identical identity: %v", err)
		}
	})

	t.Run("known with unknown namespace prepares", func(t *testing.T) {
		fresh := newMappingWorld(t)
		release := fresh.release()
		release.Identities = append(release.Identities,
			library.MappingReleaseIdentity{Namespace: "tvdb", State: "unknown"})
		if _, err := fresh.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: fresh.title, Release: release, Observation: fresh.obs, RequestID: "mixed",
		}); err != nil {
			t.Fatalf("known with unknown namespace: %v", err)
		}
	})

	t.Run("unverified link is refused", func(t *testing.T) {
		fresh := newMappingWorld(t)
		if err := fresh.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE series_provider_link SET verified_at = NULL WHERE title_id = ?`, fresh.title)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := fresh.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: fresh.title, Release: fresh.release(), Observation: fresh.obs, RequestID: "unverified",
		}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("unverified link error = %v", err)
		}
	})

	t.Run("current rights decide", func(t *testing.T) {
		if err := w.db.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.ExecContext(t.Context(), `UPDATE series_provider_link SET eligibility = 'expired',
				eligibility_revision = eligibility_revision + 1 WHERE title_id = ?`, w.title)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.lib.PrepareMapping(t.Context(), library.PrepareMappingRequest{
			TitleID: w.title, Release: w.release(), Observation: w.obs, RequestID: "rights",
		}); !errors.Is(err, library.ErrMappingConflict) {
			t.Fatalf("expired link error = %v", err)
		}
	})

	t.Run("mapping never activates authority", func(t *testing.T) {
		var state, provider, order string
		if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRowContext(t.Context(), `SELECT state, selected_provider, selected_order
				FROM series_authority WHERE title_id = ?`, w.title).Scan(&state, &provider, &order)
		}); err != nil {
			t.Fatal(err)
		}
		if state != "active" || provider != "tmdb" || order != "tmdb_default" {
			t.Fatalf("authority = %s/%s/%s", state, provider, order)
		}
	})
}
