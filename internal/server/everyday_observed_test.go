package server

import (
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayObservedRefusals(t *testing.T) {
	s := &Server{}
	// An unbounded page refuses before any backend read.
	if _, err := s.EverydayObserved(t.Context(), auth.Actor{}, library.EverydayObservedQuery{Limit: 0}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("unbounded err = %v, want ErrInvalidInput", err)
	}
	// An unattached backend refuses recovering rather than inventing rows.
	_, err := s.EverydayObserved(t.Context(), auth.Actor{}, library.EverydayObservedQuery{Limit: 50})
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached observed err = %v, want 503 recovering", err)
	}
}
