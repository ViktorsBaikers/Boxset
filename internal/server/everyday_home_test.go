package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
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

// TestEverydayA007 reads the five-section Home over the real HTTP
// surface: all five sections are present in closed order, sections
// without a landed producer answer truthful unavailable (never empty
// or invented rows), and no section carries a private cause field.
func TestEverydayA007(t *testing.T) {
	ts := everydayLibraryServer(t)
	defer ts.Close()
	t.Run("home_sections", func(t *testing.T) {
		resp, err := ts.Client().Get(ts.URL + "/api/v1/home?language=en&zone=UTC")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("home status = %d body=%s", resp.StatusCode, body)
		}
		var page struct {
			Sections []map[string]any `json:"sections"`
		}
		if err := json.Unmarshal(body, &page); err != nil {
			t.Fatal(err)
		}
		want := []string{"attention", "active", "next", "recent", "health"}
		if len(page.Sections) != len(want) {
			t.Fatalf("sections = %d, want %d: %s", len(page.Sections), len(want), body)
		}
		for i, kind := range want {
			if page.Sections[i]["kind"] != kind {
				t.Fatalf("section %d kind = %v, want %s: %s", i, page.Sections[i]["kind"], kind, body)
			}
		}
		down := map[string]string{
			"active": everydaySectionJSON(page.Sections[1]["active"]),
			"recent": everydaySectionJSON(page.Sections[3]["recent"]),
		}
		for name, raw := range down {
			if !strings.Contains(raw, "unavailable") {
				t.Fatalf("%s section not truthful unavailable: %s", name, raw)
			}
		}
		for _, banned := range []string{"causeId"} {
			if strings.Contains(string(body), banned) {
				t.Fatalf("home leaks administrative field %s: %s", banned, body)
			}
		}
	})
}

func everydaySectionJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}
