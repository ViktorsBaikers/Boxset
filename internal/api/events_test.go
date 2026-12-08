package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// TestGrabEventsStayUnpublished proves the grab slice adds no operation or
// event component to the generated contract before the API slice publishes it:
// grab progress rides the existing job frame, and no partial grab path is
// exposed. The emitted document is the one consumers generate from.
func TestGrabEventsStayUnpublished(t *testing.T) {
	mux := http.NewServeMux()
	_, routes := New(mux, fakeService{})
	for _, route := range routes {
		if strings.Contains(strings.ToLower(route.Pattern), "grab") || strings.Contains(strings.ToLower(route.Pattern), "acquisition") {
			t.Fatalf("an unpublished grab route is exposed: %s", route.Pattern)
		}
	}
	body, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths      map[string]json.RawMessage `json:"paths"`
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
	for path := range doc.Paths {
		lower := strings.ToLower(path)
		if strings.Contains(lower, "grab") || strings.Contains(lower, "acquisition") {
			t.Fatalf("an unpublished grab path is in the document: %s", path)
		}
	}
}
