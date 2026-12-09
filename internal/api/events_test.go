package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestGrabEventsStayUnpublished proves grab progress rides the existing job
// frame: the emitted document carries EventJob and no grab-specific event
// component.
func TestGrabEventsStayUnpublished(t *testing.T) {
	body, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]json.RawMessage `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if _, ok := doc.Components.Schemas["EventJob"]; !ok {
		t.Fatal("the existing job event component is missing")
	}
	for name := range doc.Components.Schemas {
		if !strings.HasPrefix(name, "Event") {
			continue
		}
		lower := strings.ToLower(name)
		if strings.Contains(lower, "grab") || strings.Contains(lower, "acquisition") {
			t.Fatalf("a grab-specific event component is exposed: %s", name)
		}
	}
}

// TestGrabRoutesPublished proves the grab, reconciliation, selected-work and
// acquisition read operations are served and emitted in the generated document,
// while the execution-less admission and custody writers stay internal.
func TestGrabRoutesPublished(t *testing.T) {
	mux := http.NewServeMux()
	_, routes := New(mux, fakeService{})
	wanted := []string{
		"/api/v1/releases/search",
		"/api/v1/grabs",
		"/api/v1/grabs/{id}",
		"/api/v1/selected-work/{id}",
		"/api/v1/selected-work/removals",
		"/api/v1/corrections",
		"/api/v1/acquisitions/read",
	}
	unpublished := []string{
		"/api/v1/acquisitions/admissions",
		"/api/v1/acquisitions/custody",
	}
	served := make(map[string]bool, len(routes))
	for _, route := range routes {
		served[route.Pattern] = true
	}
	for _, path := range wanted {
		found := false
		for pattern := range served {
			if strings.HasSuffix(pattern, " "+path) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("the published route is not served: %s", path)
		}
	}
	for _, path := range unpublished {
		for pattern := range served {
			if strings.HasSuffix(pattern, " "+path) {
				t.Errorf("the unpublished route is served: %s", path)
			}
		}
	}

	body, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	for _, path := range wanted {
		if _, ok := doc.Paths[path]; !ok {
			t.Errorf("the published path is not in the document: %s", path)
		}
	}
	for _, path := range unpublished {
		if _, ok := doc.Paths[path]; ok {
			t.Errorf("the unpublished path is still in the document: %s", path)
		}
	}
}
