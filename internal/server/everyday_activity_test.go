package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

func everydayLibraryServer(t *testing.T) *httptest.Server {
	t.Helper()
	return libraryServer(t, func(*store.DB, *library.Library) {})
}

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

// TestEverydayA004 reads the three administrative Activity groups over
// the real HTTP surface on an empty store: each group answers its own
// bounded page and an unbounded limit refuses before any row read.
func TestEverydayA004(t *testing.T) {
	ts := everydayLibraryServer(t)
	defer ts.Close()
	for _, group := range []string{"queue", "history", "blocklist"} {
		resp, err := ts.Client().Get(ts.URL + "/api/v1/activity/" + group + "?limit=50")
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s status = %d body=%s", group, resp.StatusCode, body)
		}
		var page map[string]any
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatalf("%s decode: %v body=%s", group, err, body)
		}
		if len(page) == 0 {
			t.Fatalf("%s page empty object: %s", group, body)
		}
	}
	resp, err := ts.Client().Get(ts.URL + "/api/v1/activity/queue?limit=0")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("unbounded queue page accepted, want refusal")
	}
}
