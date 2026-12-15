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

// TestEverydayA006 reads attributable health over the real HTTP
// surface on an empty ledger: observations and causes answer bounded
// empty pages (never an all-fulfilled claim) and unbounded limits refuse.
func TestEverydayA006(t *testing.T) {
	ts := everydayLibraryServer(t)
	defer ts.Close()
	get := func(path string) (int, map[string]any, []byte) {
		t.Helper()
		resp, err := ts.Client().Get(ts.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		var page map[string]any
		_ = json.Unmarshal(body, &page)
		return resp.StatusCode, page, body
	}
	t.Run("attention_health", func(t *testing.T) {
		status, page, body := get("/api/v1/health/observations?limit=50")
		if status != http.StatusOK {
			t.Fatalf("observations status = %d body=%s", status, body)
		}
		if items, ok := page["items"].([]any); !ok || len(items) != 0 {
			t.Fatalf("empty-ledger observations = %v, want empty items", page["items"])
		}
		status, page, body = get("/api/v1/health/causes?limit=50")
		if status != http.StatusOK {
			t.Fatalf("causes status = %d body=%s", status, body)
		}
		if items, ok := page["items"].([]any); !ok || len(items) != 0 {
			t.Fatalf("empty-ledger causes = %v, want empty items", page["items"])
		}
	})
	for _, path := range []string{"/api/v1/health/observations?limit=0", "/api/v1/health/causes?limit=0"} {
		if status, _, body := get(path); status == http.StatusOK {
			t.Fatalf("%s accepted, want refusal: %s", path, body)
		}
	}
}
