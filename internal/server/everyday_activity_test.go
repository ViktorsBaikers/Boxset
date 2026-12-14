package server

import (
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayWorkRefusals(t *testing.T) {
	s := &Server{}
	// An unknown group refuses before any backend read.
	if _, err := s.EverydayWork(t.Context(), auth.Actor{}, library.EverydayWorkQuery{Group: "everything", Limit: 50}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("unknown group err = %v, want ErrInvalidInput", err)
	}
	// An unattached backend refuses recovering rather than inventing rows.
	_, err := s.EverydayWork(t.Context(), auth.Actor{}, library.EverydayWorkQuery{Group: "queue", Limit: 50})
	var problem *api.Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached work err = %v, want 503 recovering", err)
	}
}
