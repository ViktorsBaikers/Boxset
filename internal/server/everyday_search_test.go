package server

import (
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydaySearchRefusals(t *testing.T) {
	s := &Server{}
	if _, err := s.EverydaySearch(t.Context(), auth.Actor{}, library.EverydaySearchQuery{Q: "up"}); err == nil {
		t.Fatal("unattached search accepted, want recovering refusal")
	} else {
		var problem *api.Problem
		if !errors.As(err, &problem) || problem.Code != "recovering" {
			t.Fatalf("unattached search err = %v, want 503 recovering", err)
		}
	}
}
