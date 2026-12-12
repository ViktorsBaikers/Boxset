package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/client"
	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/indexer"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Scoped series search and public fulfillment composition. The acceptance
// claim, the frozen target set and the campaign rows commit in one writer
// transaction before any physical send; a replayed requestId resumes the
// same campaign and spends nothing twice. Releases are judged against the
// frozen targets by the indexer owner; the grab delegates to the existing
// selected-work owner, and fulfillment reads through the Library owner.

// seriesSearchStored is the durable receipt of one accepted scoped search:
// the campaign checkpoint beside its frozen scope and release evaluations.
type seriesSearchStored struct {
	Checkpoint  api.SearchCheckpoint              `json:"checkpoint"`
	Mode        string                            `json:"mode"`
	ScopeKind   string                            `json:"scopeKind"`
	SlotID      int64                             `json:"slotId"`
	Targets     []indexer.SeriesTarget            `json:"targets"`
	Evaluations []indexer.SeriesReleaseEvaluation `json:"evaluations"`
}

func (stored *seriesSearchStored) checkpoint() api.SeriesSearchCheckpoint {
	out := api.SeriesSearchCheckpoint{
		ID: stored.Checkpoint.ID, Revision: stored.Checkpoint.Revision,
		State: stored.Checkpoint.State, Outcome: stored.Checkpoint.Outcome,
		Mode: stored.Mode, ScopeKind: stored.ScopeKind, SlotID: stored.SlotID,
		CompletedQueries: stored.Checkpoint.CompletedQueries,
		TotalQueries:     stored.Checkpoint.TotalQueries,
		PhysicalReserved: stored.Checkpoint.PhysicalReserved,
		PhysicalFinished: stored.Checkpoint.PhysicalFinished,
		Searches:         stored.Checkpoint.Searches,
		Queries:          stored.Checkpoint.Queries,
		Targets:          make([]api.SeriesTargetView, 0, len(stored.Targets)),
	}
	for _, target := range stored.Targets {
		out.Targets = append(out.Targets, api.SeriesTargetView{
			EpisodeID: target.EpisodeID, Season: target.Season, Number: target.Number,
		})
	}
	if out.Queries == nil {
		out.Queries = []api.QueryCheckpoint{}
	}
	return out
}

func seriesSearchPayload(titleID, slotID int64, req api.SeriesSearchRequest) string {
	payload, _ := json.Marshal(struct {
		TitleID          int64               `json:"titleId"`
		SlotID           int64               `json:"slotId"`
		Mode             string              `json:"mode"`
		Scope            indexer.SeriesScope `json:"scope"`
		ExpectedRevision int64               `json:"expectedRevision"`
	}{titleID, slotID, req.Mode, req.Scope, req.ExpectedRevision})
	return string(payload)
}

// SearchSeriesReleases accepts one scoped series search, runs its frozen
// queries and judges the retained releases against the frozen targets.
func (s *Server) SearchSeriesReleases(ctx context.Context, actor auth.Actor, titleID int64, req api.SeriesSearchRequest) (api.SeriesSearchCheckpoint, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Indexer == nil {
		return api.SeriesSearchCheckpoint{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if titleID <= 0 || (req.Mode != "automatic" && req.Mode != "interactive") || len(req.RequestID) != 32 {
		return api.SeriesSearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	slotID := req.SlotID
	if slotID <= 0 {
		var err error
		slotID, err = s.seriesPrimarySlot(ctx, b, titleID)
		if err != nil {
			return api.SeriesSearchCheckpoint{}, err
		}
	}
	payload := seriesSearchPayload(titleID, slotID, req)

	// Replay first: an accepted campaign resolves from its durable receipt
	// before any title or configuration gate can refuse it.
	if stored, err := s.probeSeriesSearch(ctx, b, actor, req.RequestID, payload); err != nil {
		return api.SeriesSearchCheckpoint{}, err
	} else if stored != nil {
		aggregate, err := s.aggregateSearch(ctx, b, seriesSearchIDs(stored.Checkpoint))
		if err != nil {
			return api.SeriesSearchCheckpoint{}, err
		}
		return s.runSeriesAcceptedQueries(ctx, b, actor, req, slotID, stored, aggregate, true)
	}

	// Snapshot the frozen query set before the writer; the writer rechecks
	// the same facts and refuses a moved snapshot instead of sending on it.
	var texts []string
	var targets []indexer.SeriesTarget
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		targets, err = indexer.ResolveSeriesScope(ctx, tx, titleID, slotID, req.Scope)
		if err != nil {
			if errors.Is(err, indexer.ErrSeriesScopeNotFound) {
				return api.NewProblem(http.StatusUnprocessableEntity, "scope_not_found")
			}
			return err
		}
		name, err := indexer.SeriesTitleName(ctx, tx, titleID)
		if err != nil {
			if errors.Is(err, indexer.ErrSeriesScopeNotFound) {
				return api.NewProblem(http.StatusNotFound, "series_not_found")
			}
			return err
		}
		texts, err = indexer.SeriesQueryTexts(name, req.Scope, targets)
		return err
	}); err != nil {
		return api.SeriesSearchCheckpoint{}, seriesImportServerProblem(err)
	}
	var steps []indexer.QueryStep
	for _, text := range texts {
		textSteps, err := b.Indexer.AutomaticQueries(ctx, text)
		if err != nil {
			return api.SeriesSearchCheckpoint{}, seriesImportServerProblem(err)
		}
		steps = append(steps, textSteps...)
	}
	if len(steps) == 0 {
		return api.SeriesSearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	if len(steps) > 500 {
		return api.SeriesSearchCheckpoint{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}

	var accepted indexer.SearchCheckpoint
	var replay *seriesSearchStored
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		// The slot must still exist, belong to the title and be monitored.
		var monitored int
		if err := tx.QueryRowContext(ctx, `SELECT monitored FROM slot WHERE id = ? AND title_id = ?`, slotID, titleID).Scan(&monitored); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return api.NewProblem(http.StatusNotFound, "series_not_found")
			}
			return err
		}
		if monitored != 1 {
			return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		var txRevision int64
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM title WHERE id = ?`, titleID).Scan(&txRevision); err != nil {
			return err
		}
		if req.ExpectedRevision > 0 && req.ExpectedRevision != txRevision {
			return api.NewProblem(http.StatusConflict, "revision_conflict")
		}
		current, err := indexer.ResolveSeriesScope(ctx, tx, titleID, slotID, req.Scope)
		if err != nil {
			if errors.Is(err, indexer.ErrSeriesScopeNotFound) {
				return api.NewProblem(http.StatusUnprocessableEntity, "scope_not_found")
			}
			return err
		}
		if !seriesTargetsEqual(current, targets) {
			return api.NewProblem(http.StatusConflict, "revision_conflict")
		}
		installation, requestKey, stored, err := s.beginSeriesSearch(ctx, tx, actor, titleID, slotID, req.RequestID, payload)
		if err != nil {
			return err
		}
		if stored != nil {
			replay = stored
			return nil
		}
		accepted, err = b.Indexer.AcceptSearch(ctx, tx, indexer.SearchPlan{
			RequestID: req.RequestID, Mode: "automatic", Queries: steps,
		})
		if err != nil {
			return err
		}
		storedReceipt := &seriesSearchStored{
			Checkpoint:  apiSearchCheckpoint(accepted),
			Mode:        req.Mode,
			ScopeKind:   string(req.Scope.Kind),
			SlotID:      slotID,
			Targets:     targets,
			Evaluations: []indexer.SeriesReleaseEvaluation{},
		}
		body, _ := json.Marshal(storedReceipt)
		_, err = tx.ExecContext(ctx, `UPDATE library_movie_action
			SET result_kind = 'series_search_checkpoint', result_body = ?, result_revision = 1, updated_at = strftime('%s','now')
			WHERE installation_id = ? AND operation_kind = 'series_search' AND request_id = ?`,
			string(body), installation, requestKey)
		return err
	}); err != nil {
		return api.SeriesSearchCheckpoint{}, seriesImportServerProblem(err)
	}
	if replay != nil {
		aggregate, err := s.aggregateSearch(ctx, b, seriesSearchIDs(replay.Checkpoint))
		if err != nil {
			return api.SeriesSearchCheckpoint{}, err
		}
		return s.runSeriesAcceptedQueries(ctx, b, actor, req, slotID, replay, aggregate, true)
	}
	stored := &seriesSearchStored{
		Checkpoint:  apiSearchCheckpoint(accepted),
		Mode:        req.Mode,
		ScopeKind:   string(req.Scope.Kind),
		SlotID:      slotID,
		Targets:     targets,
		Evaluations: []indexer.SeriesReleaseEvaluation{},
	}
	return s.runSeriesAcceptedQueries(ctx, b, actor, req, slotID, stored, accepted, false)
}

func seriesImportServerProblem(err error) error {
	switch {
	case errors.Is(err, indexer.ErrCapabilityUnsupported):
		return api.NewProblem(http.StatusUnprocessableEntity, "capability_unsupported")
	case errors.Is(err, indexer.ErrSourceUnhealthy):
		return api.NewProblem(http.StatusUnprocessableEntity, "source_unhealthy")
	case errors.Is(err, indexer.ErrInvalidInput):
		return api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return err
}

func seriesTargetsEqual(left, right []indexer.SeriesTarget) bool {
	if len(left) != len(right) {
		return false
	}
	for i := range left {
		if left[i] != right[i] {
			return false
		}
	}
	return true
}

func seriesSearchIDs(checkpoint api.SearchCheckpoint) []indexer.SearchID {
	searches := checkpoint.Searches
	if len(searches) == 0 {
		searches = []int64{checkpoint.ID}
	}
	ids := make([]indexer.SearchID, 0, len(searches))
	for _, id := range searches {
		ids = append(ids, indexer.SearchID(id))
	}
	return ids
}

func (s *Server) seriesPrimarySlot(ctx context.Context, b *Backend, titleID int64) (int64, error) {
	var slotID int64
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT id FROM slot WHERE title_id = ? AND is_primary = 1`, titleID).Scan(&slotID)
		if errors.Is(err, sql.ErrNoRows) {
			return api.NewProblem(http.StatusNotFound, "series_not_found")
		}
		return err
	})
	return slotID, err
}

func (s *Server) probeSeriesSearch(ctx context.Context, b *Backend, actor auth.Actor, requestID, payload string) (*seriesSearchStored, error) {
	var stored *seriesSearchStored
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
			return err
		}
		principal, _ := auth.PrincipalFrom(ctx)
		requestKey := actionRequestKey(actor.Credential(), principal.Key(), requestID)
		var digest, body string
		err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
			FROM library_movie_action WHERE installation_id = ? AND operation_kind = 'series_search' AND request_id = ?`,
			installation, requestKey).Scan(&digest, &body)
		if errors.Is(err, sql.ErrNoRows) || body == "" {
			return nil
		}
		if err != nil {
			return err
		}
		if digest != sha256Hex(payload) {
			return api.NewProblem(http.StatusConflict, "request_conflict")
		}
		var receipt seriesSearchStored
		if err := json.Unmarshal([]byte(body), &receipt); err != nil {
			return err
		}
		stored = &receipt
		return nil
	})
	return stored, err
}

func (s *Server) beginSeriesSearch(ctx context.Context, tx *sql.Tx, actor auth.Actor, titleID, slotID int64, requestID, payload string) (string, string, *seriesSearchStored, error) {
	var installation string
	if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
		return "", "", nil, err
	}
	principal, _ := auth.PrincipalFrom(ctx)
	requestKey := actionRequestKey(actor.Credential(), principal.Key(), requestID)
	digest := sha256Hex(payload)
	subjectKind := "credential"
	if actor.Credential() == auth.CredentialLocalBypass {
		subjectKind = "local_bypass"
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO library_movie_action
		(installation_id, subject_kind, subject_id, operation_kind, request_id, payload_digest,
		 title_id, slot_id, revision, state, created_at, updated_at)
		VALUES (?, ?, NULL, 'series_search', ?, ?, ?, ?, 1, 'pending', strftime('%s','now'), strftime('%s','now'))
		ON CONFLICT (installation_id, operation_kind, request_id) DO NOTHING`,
		installation, subjectKind, requestKey, digest, titleID, slotID)
	if err != nil {
		return "", "", nil, err
	}
	rows, err := res.RowsAffected()
	if err != nil || rows == 1 {
		return installation, requestKey, nil, err
	}
	var storedDigest, body string
	if err := tx.QueryRowContext(ctx, `SELECT payload_digest, COALESCE(result_body, '')
		FROM library_movie_action WHERE installation_id = ? AND operation_kind = 'series_search' AND request_id = ?`,
		installation, requestKey).Scan(&storedDigest, &body); err != nil {
		return "", "", nil, err
	}
	if storedDigest != digest {
		return "", "", nil, api.NewProblem(http.StatusConflict, "request_conflict")
	}
	if body == "" {
		return "", "", nil, library.ErrEffectConflict
	}
	var receipt seriesSearchStored
	if err := json.Unmarshal([]byte(body), &receipt); err != nil {
		return "", "", nil, err
	}
	return installation, requestKey, &receipt, nil
}

// runSeriesAcceptedQueries executes only the unfinished queries of one
// accepted campaign, rechecking actor authority before every send, then
// judges the retained releases against the frozen targets and persists the
// evaluations beside the checkpoint receipt.
func (s *Server) runSeriesAcceptedQueries(ctx context.Context, b *Backend, actor auth.Actor, req api.SeriesSearchRequest, slotID int64, stored *seriesSearchStored, initial indexer.SearchCheckpoint, resume bool) (api.SeriesSearchCheckpoint, error) {
	var guardErr error
	guard := func(gctx context.Context) error {
		if guardErr != nil {
			return guardErr
		}
		err := b.DB.Read(gctx, func(tx *sql.Tx) error {
			_, err := actor.Recheck(gctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s)
			return err
		})
		if err != nil {
			guardErr = err
		}
		return err
	}
	var releases []indexer.Release
	for _, query := range initial.Queries {
		if terminalMovieQuery(query.State) {
			if resume && query.State == "complete" {
				if retained, err := b.Indexer.SearchAccepted(ctx, query.SearchID, query.QueryID); err == nil {
					releases = append(releases, retained.Releases...)
				}
			}
			continue
		}
		if !s.sourceUsable(ctx, b, int64(query.SourceID)) {
			continue
		}
		for range 4 {
			result, runErr := b.Indexer.SearchAcceptedGuard(ctx, query.SearchID, query.QueryID, guard)
			releases = append(releases, result.Releases...)
			if guardErr != nil {
				break
			}
			if errors.Is(runErr, indexer.ErrSourceUnhealthy) {
				break
			}
			if result.State != "unavailable" || s.queryAttempts(ctx, b, int64(query.QueryID)) > 3 {
				break
			}
		}
		if guardErr != nil {
			break
		}
	}
	if guardErr != nil {
		return api.SeriesSearchCheckpoint{}, guardErr
	}
	evaluations, err := indexer.EvaluateSeriesReleases(ctx, releases, stored.Targets)
	if err != nil {
		return api.SeriesSearchCheckpoint{}, err
	}
	aggregate, err := s.aggregateSearch(ctx, b, initial.Searches)
	if err != nil {
		return api.SeriesSearchCheckpoint{}, err
	}
	receipt := *stored
	receipt.Checkpoint = apiSearchCheckpoint(aggregate)
	receipt.Evaluations = evaluations
	out := receipt.checkpoint()
	body, _ := json.Marshal(&receipt)
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		principal, _ := auth.PrincipalFrom(ctx)
		requestKey := actionRequestKey(actor.Credential(), principal.Key(), req.RequestID)
		var installation string
		if err := tx.QueryRowContext(ctx, `SELECT install_id FROM installation WHERE id = 1`).Scan(&installation); err != nil {
			return err
		}
		state := "pending"
		if aggregate.Outcome != "" || aggregate.State == "decision_failed" {
			state = "complete"
		}
		res, err := tx.ExecContext(ctx, `UPDATE library_movie_action
			SET state = ?, result_body = ?, updated_at = strftime('%s','now')
			WHERE installation_id = ? AND operation_kind = 'series_search' AND request_id = ?`,
			state, string(body), installation, requestKey)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n != 1 {
			return fmt.Errorf("series search receipt update matched %d rows", n)
		}
		return nil
	}); err != nil {
		return api.SeriesSearchCheckpoint{}, err
	}
	return out, nil
}

// GetSeriesSearch reads one retained scoped search page joined to its exact
// title, frozen targets and per-release evaluations.
func (s *Server) GetSeriesSearch(ctx context.Context, actor auth.Actor, titleID, searchID int64, q api.SearchPageQuery) (api.SeriesSearchPage, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Indexer == nil {
		return api.SeriesSearchPage{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if titleID <= 0 || searchID <= 0 || q.Limit <= 0 || q.Limit > 500 || q.Offset < 0 {
		return api.SeriesSearchPage{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var stored seriesSearchStored
	err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		var body string
		var rowTitle sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT title_id, COALESCE(result_body, '')
			FROM library_movie_action
			WHERE operation_kind = 'series_search' AND state IN ('pending', 'complete')
			  AND CAST(json_extract(result_body, '$.checkpoint.id') AS INTEGER) = ?`, searchID).Scan(&rowTitle, &body)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return api.NewProblem(http.StatusNotFound, "search_not_found")
			}
			return err
		}
		if !rowTitle.Valid || rowTitle.Int64 != titleID || body == "" {
			return api.NewProblem(http.StatusNotFound, "search_not_found")
		}
		return json.Unmarshal([]byte(body), &stored)
	})
	if err != nil {
		return api.SeriesSearchPage{}, err
	}
	searchIDs := seriesSearchIDs(stored.Checkpoint)
	page, err := b.Indexer.SearchResults(ctx, searchIDs, q.Offset, int64(q.Limit))
	if err != nil {
		return api.SeriesSearchPage{}, err
	}
	aggregate, err := s.aggregateSearch(ctx, b, searchIDs)
	if err != nil {
		return api.SeriesSearchPage{}, err
	}
	if q.Revision > 0 && q.Revision != aggregate.Revision {
		return api.SeriesSearchPage{}, api.NewProblem(http.StatusConflict, "cursor_stale")
	}
	stored.Checkpoint = apiSearchCheckpoint(aggregate)
	byRelease := make(map[int64]indexer.SeriesReleaseEvaluation, len(stored.Evaluations))
	for _, evaluation := range stored.Evaluations {
		byRelease[evaluation.ReleaseID] = evaluation
	}
	var missing []indexer.Release
	for _, release := range page.Items {
		if _, ok := byRelease[int64(release.Ref.ID)]; !ok {
			missing = append(missing, release)
		}
	}
	if len(missing) > 0 {
		fresh, err := indexer.EvaluateSeriesReleases(ctx, missing, stored.Targets)
		if err != nil {
			return api.SeriesSearchPage{}, err
		}
		for _, evaluation := range fresh {
			byRelease[evaluation.ReleaseID] = evaluation
		}
	}
	out := api.SeriesSearchPage{
		SearchID: searchID, Revision: aggregate.Revision, Total: page.Total,
		Checkpoint: stored.checkpoint(),
		Items:      make([]api.SeriesReleaseSummary, 0, len(page.Items)),
	}
	for _, release := range page.Items {
		summary := api.SeriesReleaseSummary{
			ID: int64(release.Ref.ID), SourceID: int64(release.Ref.SourceID),
			SearchID: int64(release.Ref.SearchID), QueryID: int64(release.Ref.QueryID),
			Key: release.Ref.Key, Revision: release.Ref.Revision, Name: release.Title,
			Protocol: release.Protocol, SizeBytes: release.SizeBytes,
			IndexerName: release.RetainedIndexerName(),
			Outcome:     "review", Reason: "release_unparsed",
			EpisodeIDs: []int64{},
		}
		if release.Artifact != nil {
			summary.ArtifactID = release.Artifact.ID
			summary.ArtifactKind = release.Artifact.Kind
		}
		if evaluation, ok := byRelease[int64(release.Ref.ID)]; ok {
			summary.Outcome = evaluation.Outcome
			summary.Reason = evaluation.Reason
			summary.EpisodeIDs = evaluation.EpisodeIDs
			if summary.EpisodeIDs == nil {
				summary.EpisodeIDs = []int64{}
			}
		}
		out.Items = append(out.Items, summary)
	}
	if page.NextCursor != nil {
		out.NextCursor = api.EncodeSearchCursor(searchID, titleID, aggregate.Revision, *page.NextCursor)
	}
	return out, nil
}

// GrabSeriesRelease grabs one accepted in-scope release of a retained scoped
// search through the existing selected-work owner. A release outside the
// frozen scope, or one this search never retained, refuses before any send.
func (s *Server) GrabSeriesRelease(ctx context.Context, actor auth.Actor, titleID, searchID int64, req api.SeriesGrabRequest) (api.GrabResult, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Indexer == nil {
		return api.GrabResult{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if titleID <= 0 || searchID <= 0 || req.ReleaseID <= 0 || req.ReleaseRevision <= 0 || req.QueryID <= 0 ||
		req.ArtifactID <= 0 || req.ExecutionID <= 0 || strings.TrimSpace(req.ClientID) == "" {
		return api.GrabResult{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	page, err := s.GetSeriesSearch(ctx, actor, titleID, searchID, api.SearchPageQuery{Limit: 500})
	if err != nil {
		return api.GrabResult{}, err
	}
	var summary *api.SeriesReleaseSummary
	for i := range page.Items {
		if page.Items[i].ID == req.ReleaseID && page.Items[i].QueryID == req.QueryID {
			summary = &page.Items[i]
			break
		}
	}
	if summary == nil {
		// The retained set can span pages; walk offsets until the release is
		// found or the retained total is exhausted.
		for offset := 500; offset < page.Total; offset += 500 {
			next, err := s.GetSeriesSearch(ctx, actor, titleID, searchID, api.SearchPageQuery{Limit: 500, Offset: int64(offset)})
			if err != nil {
				return api.GrabResult{}, err
			}
			for i := range next.Items {
				if next.Items[i].ID == req.ReleaseID && next.Items[i].QueryID == req.QueryID {
					summary = &next.Items[i]
					break
				}
			}
			if summary != nil {
				break
			}
		}
	}
	if summary == nil {
		return api.GrabResult{}, api.NewProblem(http.StatusNotFound, "release_not_found")
	}
	if summary.Outcome != "accepted" {
		return api.GrabResult{}, api.NewProblem(http.StatusUnprocessableEntity, "release_out_of_scope")
	}
	if b.Grab == nil {
		return api.GrabResult{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if summary.Revision != req.ReleaseRevision || summary.ArtifactID != req.ArtifactID {
		return api.GrabResult{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	receipt, err := s.Grab(ctx, actor, grab.Request{
		Execution: grab.Execution{ID: req.ExecutionID},
		ClientID:  req.ClientID,
		Release: grab.Release{
			ID: indexer.ReleaseID(summary.ID), Revision: summary.Revision,
			SearchID: indexer.SearchID(summary.SearchID), QueryID: indexer.QueryID(summary.QueryID),
			ArtifactID: summary.ArtifactID, ArtifactKind: summary.ArtifactKind,
			Key: summary.Key, Title: summary.Name, Protocol: client.Protocol(summary.Protocol),
		},
		Slots: []int64{page.Checkpoint.SlotID},
	})
	if err != nil {
		if errors.Is(err, grab.ErrUnknownOutcome) {
			return api.GrabResult{Receipt: receipt, Reconciling: true}, nil
		}
		return api.GrabResult{}, err
	}
	return api.GrabResult{Receipt: receipt}, nil
}

// SeriesFulfillment reads one episode's committed fulfillment after a
// current-authority recheck in its own read snapshot.
func (s *Server) SeriesFulfillment(ctx context.Context, actor auth.Actor, titleID, episodeID int64, q library.FulfillmentQuery) (library.Fulfillment, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil || b.Library == nil {
		return library.Fulfillment{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		_, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s)
		return err
	}); err != nil {
		return library.Fulfillment{}, err
	}
	return b.Library.EpisodeFulfillment(ctx, titleID, episodeID, q)
}
