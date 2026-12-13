// SPDX-License-Identifier: GPL-3.0

package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// SeriesSelectionService is the native management capability over one series
// selected work's retained membership: status, authored skip and exact
// selected completion.
type SeriesSelectionService interface {
	SeriesSelectionStatus(context.Context, auth.Actor, int64, int64) (SeriesSelectionView, error)
	SkipSeriesSelectionMember(context.Context, auth.Actor, int64, int64, int64, SeriesSkipRequest) (SeriesSelectionView, error)
	CompleteSeriesSelection(context.Context, auth.Actor, int64, int64, SeriesCompleteRequest) (SeriesCompletionView, error)
}

// SeriesMemberView is one retained member on the wire.
type SeriesMemberView struct {
	SlotID        int64  `json:"slotId" minimum:"1"`
	TitleID       int64  `json:"titleId" minimum:"1"`
	Ordinal       int64  `json:"ordinal" minimum:"1"`
	State         string `json:"state"`
	Reason        string `json:"reason,omitempty"`
	OutcomeState  string `json:"outcomeState,omitempty"`
	OutcomeReason string `json:"outcomeReason,omitempty"`
	Targets       int64  `json:"targets" minimum:"0"`
	Attested      int64  `json:"attested" minimum:"0"`
	Skipped       bool   `json:"skipped"`
}

// SeriesSelectionView is the retained membership plus remaining Wanted.
type SeriesSelectionView struct {
	WorkID          int64              `json:"selectedWorkId" minimum:"1"`
	TitleID         int64              `json:"titleId" minimum:"1"`
	WorkState       string             `json:"workState"`
	Members         []SeriesMemberView `json:"members" nullable:"false"`
	RemainingWanted int64              `json:"remainingWanted" minimum:"0"`
}

// SeriesSkipRequest is one authored explicit skip.
type SeriesSkipRequest struct {
	Reason         string
	EvidenceSHA256 string
}

// SeriesSkipBody is the wire form of SeriesSkipRequest.
type SeriesSkipBody struct {
	Reason         string `json:"reason" minLength:"1" maxLength:"64"`
	EvidenceSHA256 string `json:"evidenceSha256" minLength:"64" maxLength:"64"`
}

// SeriesCompleteRequest is one terminal completion attempt.
type SeriesCompleteRequest struct {
	ExecutionID int64
}

// SeriesCompleteBody is the wire form of SeriesCompleteRequest.
type SeriesCompleteBody struct {
	ExecutionID int64 `json:"executionId" minimum:"1"`
}

// SeriesCompletionView is the committed terminal result with series counts.
type SeriesCompletionView struct {
	WorkID          int64  `json:"selectedWorkId" minimum:"1"`
	TitleID         int64  `json:"titleId" minimum:"1"`
	Completed       bool   `json:"completed"`
	AlreadyComplete bool   `json:"alreadyComplete,omitempty"`
	TotalMembers    int64  `json:"totalMembers" minimum:"0"`
	ImportedMembers int64  `json:"importedMembers" minimum:"0"`
	SkippedMembers  int64  `json:"skippedMembers" minimum:"0"`
	RemainingWanted int64  `json:"remainingWanted" minimum:"0"`
	CleanupVariant  string `json:"cleanupVariant"`
}

type getSeriesSelectionInput struct {
	ID     int64 `path:"id" minimum:"1"`
	WorkID int64 `path:"workId" minimum:"1"`
}

type getSeriesSelectionOutput struct {
	Body SeriesSelectionView
}

type skipSeriesMemberInput struct {
	ID     int64 `path:"id" minimum:"1"`
	WorkID int64 `path:"workId" minimum:"1"`
	SlotID int64 `path:"slotId" minimum:"1"`
	Body   SeriesSkipBody
}

type skipSeriesMemberOutput struct {
	Body SeriesSelectionView
}

type completeSeriesSelectionInput struct {
	ID     int64 `path:"id" minimum:"1"`
	WorkID int64 `path:"workId" minimum:"1"`
	Body   SeriesCompleteBody
}

type completeSeriesSelectionOutput struct {
	Body SeriesCompletionView
}

func seriesSelectionServiceFor(h *handlers) (SeriesSelectionService, error) {
	svc, ok := h.svc.(SeriesSelectionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func seriesSelectionProblem(err error) error {
	switch {
	case errors.Is(err, queue.ErrSeriesSelectionInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	case errors.Is(err, queue.ErrCompletionConflict), errors.Is(err, queue.ErrCompletionAuthority):
		return NewProblem(http.StatusConflict, "selection_conflict")
	case errors.Is(err, queue.ErrCompletionInvalid):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	return err
}

func (h *handlers) getSeriesSelection(ctx context.Context, in *getSeriesSelectionInput) (*getSeriesSelectionOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesSelectionServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.SeriesSelectionStatus(ctx, actor, in.ID, in.WorkID)
	if err != nil {
		return nil, seriesSelectionProblem(err)
	}
	return &getSeriesSelectionOutput{Body: view}, nil
}

func (h *handlers) skipSeriesMember(ctx context.Context, in *skipSeriesMemberInput) (*skipSeriesMemberOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesSelectionServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.SkipSeriesSelectionMember(ctx, actor, in.ID, in.WorkID, in.SlotID, SeriesSkipRequest{
		Reason: in.Body.Reason, EvidenceSHA256: in.Body.EvidenceSHA256,
	})
	if err != nil {
		return nil, seriesSelectionProblem(err)
	}
	return &skipSeriesMemberOutput{Body: view}, nil
}

func (h *handlers) completeSeriesSelection(ctx context.Context, in *completeSeriesSelectionInput) (*completeSeriesSelectionOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesSelectionServiceFor(h)
	if err != nil {
		return nil, err
	}
	actor, err := seriesImportActor(ctx)
	if err != nil {
		return nil, err
	}
	view, err := svc.CompleteSeriesSelection(ctx, actor, in.ID, in.WorkID, SeriesCompleteRequest{
		ExecutionID: in.Body.ExecutionID,
	})
	if err != nil {
		return nil, seriesSelectionProblem(err)
	}
	return &completeSeriesSelectionOutput{Body: view}, nil
}

// seriesSelectionOperations registers the native selected-completion
// management surface: read, authored skip and terminal completion, each
// decided against current authority before any row is serialized or written.
func seriesSelectionOperations(h *handlers) []operation {
	readErr := map[int][]string{
		401: {"unauthenticated", "credential_invalid"}, 403: {"forbidden"},
		404: {"series_not_found"}, 409: {"selection_conflict"},
		410: {"rights_unavailable"}, 422: {"validation_failed"},
		503: {"draining", "recovering", "dependency_unavailable"},
	}
	writeErr := map[int][]string{
		400: {"body_invalid", "secret_in_url"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden", "cross_origin_denied"}, 404: {"series_not_found"},
		409: {"selection_conflict", "revision_conflict"}, 410: {"rights_unavailable"},
		422: {"validation_failed"}, 503: {"draining", "recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getSeriesSelection", Method: http.MethodGet, Path: Prefix + "/series/{id}/selections/{workId}", Summary: "Read one series selection's retained membership", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesSelection) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "skipSeriesSelectionMember", Method: http.MethodPost, Path: Prefix + "/series/{id}/selections/{workId}/members/{slotId}/skip", Summary: "Explicitly skip one retained series member", Tags: []string{"series"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.skipSeriesMember) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "completeSeriesSelection", Method: http.MethodPost, Path: Prefix + "/series/{id}/selections/{workId}/complete", Summary: "Complete one series selection over its retained scopes", Tags: []string{"series"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.completeSeriesSelection) }, class: ClassPrincipal, right: auth.RightLibraryManage, errors: writeErr,
		},
	}
}
