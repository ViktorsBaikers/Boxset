// SPDX-License-Identifier: GPL-3.0

package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Native series selected-completion management: status, authored skip and
// terminal completion over the retained series membership, each decided
// against current authority in the same transaction as the queue effect.

func seriesSelectionView(status queue.SeriesSelectionStatus) api.SeriesSelectionView {
	out := api.SeriesSelectionView{
		WorkID: status.WorkID, TitleID: status.TitleID, WorkState: status.WorkState,
		Members: make([]api.SeriesMemberView, 0, len(status.Members)), RemainingWanted: status.RemainingWanted,
	}
	for _, m := range status.Members {
		out.Members = append(out.Members, api.SeriesMemberView{
			SlotID: m.SlotID, TitleID: m.TitleID, Ordinal: m.Ordinal, State: m.State, Reason: m.Reason,
			OutcomeState: m.OutcomeState, OutcomeReason: m.OutcomeReason, Targets: m.Targets,
			Attested: m.Attested, Skipped: m.Skipped,
		})
	}
	return out
}

// seriesSelectionStatusInTx reads the retained status and refuses a work
// that does not belong to the addressed title (or is not a series selection).
func seriesSelectionStatusInTx(ctx context.Context, tx *sql.Tx, titleID, workID int64) (queue.SeriesSelectionStatus, error) {
	status, err := queue.GetSeriesSelectionStatus(ctx, tx, workID)
	if errors.Is(err, sql.ErrNoRows) {
		return queue.SeriesSelectionStatus{}, api.NewProblem(http.StatusNotFound, "series_not_found")
	}
	if err != nil {
		return queue.SeriesSelectionStatus{}, err
	}
	if status.TitleID != titleID {
		return queue.SeriesSelectionStatus{}, api.NewProblem(http.StatusNotFound, "series_not_found")
	}
	return status, nil
}

func (s *Server) seriesSelectionBackend() (*Backend, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return nil, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b, nil
}

// SeriesSelectionStatus reads one retained series selection after a
// current-authority recheck in its own read snapshot.
func (s *Server) SeriesSelectionStatus(ctx context.Context, actor auth.Actor, titleID, workID int64) (api.SeriesSelectionView, error) {
	b, err := s.seriesSelectionBackend()
	if err != nil {
		return api.SeriesSelectionView{}, err
	}
	if titleID <= 0 || workID <= 0 {
		return api.SeriesSelectionView{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var view api.SeriesSelectionView
	if err := b.DB.Read(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryRead, time.Now().UTC(), s); err != nil {
			return err
		}
		status, err := seriesSelectionStatusInTx(ctx, tx, titleID, workID)
		if err != nil {
			return err
		}
		view = seriesSelectionView(status)
		return nil
	}); err != nil {
		return api.SeriesSelectionView{}, err
	}
	return view, nil
}

// SkipSeriesSelectionMember records one member's authorized explicit skip
// and returns the retained status after the skip.
func (s *Server) SkipSeriesSelectionMember(ctx context.Context, actor auth.Actor, titleID, workID, slotID int64, req api.SeriesSkipRequest) (api.SeriesSelectionView, error) {
	b, err := s.seriesSelectionBackend()
	if err != nil {
		return api.SeriesSelectionView{}, err
	}
	if titleID <= 0 || workID <= 0 || slotID <= 0 {
		return api.SeriesSelectionView{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var view api.SeriesSelectionView
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		if _, err := seriesSelectionStatusInTx(ctx, tx, titleID, workID); err != nil {
			return err
		}
		if _, err := queue.SkipSeriesOutcome(ctx, tx, workID, slotID, req.Reason, req.EvidenceSHA256, time.Now().UTC().Unix()); err != nil {
			return err
		}
		status, err := seriesSelectionStatusInTx(ctx, tx, titleID, workID)
		if err != nil {
			return err
		}
		view = seriesSelectionView(status)
		return nil
	}); err != nil {
		return api.SeriesSelectionView{}, err
	}
	return view, nil
}

// CompleteSeriesSelection terminally completes one series selection over
// every retained scope and returns the exact series accounting.
func (s *Server) CompleteSeriesSelection(ctx context.Context, actor auth.Actor, titleID, workID int64, req api.SeriesCompleteRequest) (api.SeriesCompletionView, error) {
	b, err := s.seriesSelectionBackend()
	if err != nil {
		return api.SeriesCompletionView{}, err
	}
	if titleID <= 0 || workID <= 0 || req.ExecutionID <= 0 {
		return api.SeriesCompletionView{}, api.NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var view api.SeriesCompletionView
	if err := b.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := actor.Recheck(ctx, storedb.New(tx), auth.RightLibraryManage, time.Now().UTC(), s); err != nil {
			return err
		}
		if _, err := seriesSelectionStatusInTx(ctx, tx, titleID, workID); err != nil {
			return err
		}
		result, err := queue.CommitSeriesSelectedCompletion(ctx, tx, queue.CompletionRequest{
			WorkID: workID, ExecutionID: req.ExecutionID, Now: time.Now().UTC().Unix(),
		})
		if err != nil {
			return err
		}
		view = api.SeriesCompletionView{
			WorkID: workID, TitleID: result.TitleID, Completed: result.Completed,
			AlreadyComplete: result.AlreadyComplete, TotalMembers: result.TotalMembers,
			ImportedMembers: result.ImportedMembers, SkippedMembers: result.SkippedMembers,
			RemainingWanted: result.RemainingWanted, CleanupVariant: result.Cleanup.Variant,
		}
		return nil
	}); err != nil {
		return api.SeriesCompletionView{}, err
	}
	return view, nil
}
