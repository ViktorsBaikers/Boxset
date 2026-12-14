package server

import (
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayAttentionRefusals(t *testing.T) {
	s := &Server{}
	if _, err := s.EverydayHealthObservations(t.Context(), auth.Actor{}, library.EverydayHealthObservationQuery{Limit: 0}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("unbounded observations err = %v, want ErrInvalidInput", err)
	}
	if _, err := s.EverydayCauses(t.Context(), auth.Actor{}, library.EverydayCauseQuery{Limit: 0}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("unbounded causes err = %v, want ErrInvalidInput", err)
	}
	if _, err := s.EverydayCauseWork(t.Context(), auth.Actor{}, library.EverydayCauseWorkQuery{CauseID: "root:fileplace.file_operation:7", Limit: 0}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("unbounded cause work err = %v, want ErrInvalidInput", err)
	}
	_, err := s.EverydayHealthObservations(t.Context(), auth.Actor{}, library.EverydayHealthObservationQuery{Limit: 50})
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached attention err = %v, want 503 recovering", err)
	}
}
