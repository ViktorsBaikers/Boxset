package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/grab"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// The acquisition surface: the durable acquisition a client/release pair already
// owns, the corroborated admission of one selected member, and its custody. A
// member's readiness is recorded evidence; it never promotes its sibling or the
// work as a whole.

// AcquisitionInput names one durable acquisition.
type AcquisitionInput struct {
	ClientID   string `json:"clientId" minLength:"1" maxLength:"64"`
	ReleaseKey string `json:"releaseKey" minLength:"1" maxLength:"256"`
}

// AcquisitionResult is one acquisition and the slots already attached to it.
type AcquisitionResult struct {
	ID         int64   `json:"id" minimum:"1"`
	ClientID   string  `json:"clientId"`
	ReleaseKey string  `json:"releaseKey"`
	Slots      []int64 `json:"slots"`
}

// AdmissionInput records one corroborated member admission.
type AdmissionInput struct {
	SelectedWorkID int64  `json:"selectedWorkId" minimum:"1"`
	SlotID         int64  `json:"slotId" minimum:"1"`
	ObservationID  int64  `json:"observationId" minimum:"1"`
	Decision       string `json:"decision" enum:"admitted,review,conflict"`
	Reason         string `json:"reason,omitempty" maxLength:"64"`
}

// CustodyInput records one member's placed custody state.
type CustodyInput struct {
	SelectedWorkID int64  `json:"selectedWorkId" minimum:"1"`
	SlotID         int64  `json:"slotId" minimum:"1"`
	RootKey        string `json:"rootKey,omitempty" maxLength:"128"`
	RelativePath   string `json:"relativePath,omitempty" maxLength:"1024"`
	State          string `json:"state" enum:"held,imported,removed,unknown"`
}

// AcquisitionService is the acquisition capability the composition attaches.
type AcquisitionService interface {
	Acquisition(context.Context, string, string) (library.AcquisitionScope, error)
	Admit(context.Context, int64, int64, int64, string, string) error
	Custody(context.Context, int64, int64, string, string, string) error
}

func (h *handlers) acquisitionScope(ctx context.Context, in *struct{ Body AcquisitionInput }) (*struct{ Body AcquisitionResult }, error) {
	svc, ok := h.svc.(AcquisitionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	scope, err := svc.Acquisition(ctx, in.Body.ClientID, in.Body.ReleaseKey)
	if err != nil {
		if errors.Is(err, library.ErrNotFound) {
			return nil, NewProblem(http.StatusNotFound, "acquisition_not_found")
		}
		if errors.Is(err, library.ErrInvalidInput) {
			return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
		}
		return nil, NewProblem(http.StatusInternalServerError, "internal_error")
	}
	result := AcquisitionResult{ID: scope.ID, ClientID: scope.ClientID, ReleaseKey: scope.ReleaseKey, Slots: make([]int64, 0, len(scope.Slots))}
	for _, slot := range scope.Slots {
		result.Slots = append(result.Slots, int64(slot))
	}
	return &struct{ Body AcquisitionResult }{Body: result}, nil
}

func (h *handlers) admitMember(ctx context.Context, in *struct{ Body AdmissionInput }) (*struct{}, error) {
	svc, ok := h.svc.(AcquisitionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := svc.Admit(ctx, in.Body.SelectedWorkID, in.Body.SlotID, in.Body.ObservationID, in.Body.Decision, in.Body.Reason); err != nil {
		return nil, acquisitionProblem(err)
	}
	return nil, nil
}

func (h *handlers) custodyMember(ctx context.Context, in *struct{ Body CustodyInput }) (*struct{}, error) {
	svc, ok := h.svc.(AcquisitionService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	if err := svc.Custody(ctx, in.Body.SelectedWorkID, in.Body.SlotID, in.Body.RootKey, in.Body.RelativePath, in.Body.State); err != nil {
		return nil, acquisitionProblem(err)
	}
	return nil, nil
}

func acquisitionProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	if errors.Is(err, grab.ErrInvalidRequest) {
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	if errors.Is(err, grab.ErrMemberNotFound) || errors.Is(err, grab.ErrIntentConflict) {
		return NewProblem(http.StatusNotFound, "member_not_found")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}
