package server

import (
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

func TestEverydayHomeRefusals(t *testing.T) {
	s := &Server{}
	if _, err := s.EverydayHome(t.Context(), auth.Actor{}, library.EverydayHomeQuery{Language: "en", Zone: "UTC"}); err == nil {
		t.Fatal("unattached home accepted, want recovering refusal")
	} else {
		var problem *api.Problem
		if !errors.As(err, &problem) || problem.Code != "recovering" {
			t.Fatalf("unattached home err = %v, want 503 recovering", err)
		}
	}
	if _, err := s.EverydayHome(t.Context(), auth.Actor{}, library.EverydayHomeQuery{Language: "", Zone: "UTC"}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("invalid language err = %v, want ErrInvalidInput", err)
	}
	if _, err := s.EverydayHome(t.Context(), auth.Actor{}, library.EverydayHomeQuery{Language: "en", Zone: "Not/AZone"}); !errors.Is(err, library.ErrInvalidInput) {
		t.Fatalf("invalid zone err = %v, want ErrInvalidInput", err)
	}
}
