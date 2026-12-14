package api

import (
	"context"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

type homeServiceDouble struct {
	fakeService
}

func (homeServiceDouble) EverydayHome(_ context.Context, _ auth.Actor, q library.EverydayHomeQuery) (library.EverydayHomePage, error) {
	attention, health := library.EverydayLifecycleSections("ready", true)
	return library.AssembleEverydayHome(attention, library.EverydayUnavailableActive(7),
		library.EverydayNextSection{Kind: "next", State: "empty", Items: []library.EverydayEvent{}, Evidence: library.EverydayEvidence{Producer: "calendar", ResourceID: "calendar", State: "current", ObservedAt: 7}},
		library.EverydayUnavailableRecent(7), health), nil
}

func TestGetEverydayHomeThroughService(t *testing.T) {
	h := &handlers{svc: homeServiceDouble{}}
	out, err := h.getEverydayHome(everydayAttentionContext(), &EverydayHomeInput{Language: "en", Zone: "UTC"})
	if err != nil {
		t.Fatalf("home: %v", err)
	}
	if out.CacheControl != "no-store" || len(out.Body.Sections) != 5 {
		t.Fatalf("home = %+v cache=%s", out.Body, out.CacheControl)
	}
	// The shared DTO carries no administrative arm for anyone.
	for _, section := range out.Body.Sections {
		if section.Attention != nil && section.Attention.Kind != "attention" {
			t.Fatalf("attention arm = %+v", section.Attention)
		}
	}
	if out.Body.Sections[0].Attention.State != "unavailable" || out.Body.Sections[4].Health.State != "ready" {
		t.Fatalf("lifecycle arms = %+v/%+v", out.Body.Sections[0].Attention, out.Body.Sections[4].Health)
	}
}

func TestGetEverydayHomeWithoutServiceRefuses(t *testing.T) {
	h := &handlers{svc: fakeService{}}
	_, err := h.getEverydayHome(everydayAttentionContext(), &EverydayHomeInput{Language: "en", Zone: "UTC"})
	var problem *Problem
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("unattached home err = %v, want 503 recovering", err)
	}
}
