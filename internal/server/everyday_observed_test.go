package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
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

// TestEverydayA005 reads the observed page over the real HTTP surface
// on an empty store: the review page answers bounded and empty, and
// an unbounded limit refuses.
func TestEverydayA005(t *testing.T) {
	ts := everydayLibraryServer(t)
	defer ts.Close()
	resp, err := ts.Client().Get(ts.URL + "/api/v1/activity/observed?limit=50")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("observed status = %d body=%s", resp.StatusCode, body)
	}
	var page map[string]any
	if err := json.Unmarshal(body, &page); err != nil {
		t.Fatalf("observed decode: %v body=%s", err, body)
	}
	if len(page) == 0 {
		t.Fatalf("observed page empty object: %s", body)
	}
	resp, err = ts.Client().Get(ts.URL + "/api/v1/activity/observed?limit=0")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("unbounded observed page accepted, want refusal")
	}
}
