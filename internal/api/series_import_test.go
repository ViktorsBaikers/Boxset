package api

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestSeriesImportSearchSchema proves the scoped series search, grab and
// fulfillment operations are registered with their class, right and error
// codes in the generated document.
func TestSeriesImportSearchSchema(t *testing.T) {
	raw, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var rawDoc struct {
		Paths map[string]map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &rawDoc); err != nil {
		t.Fatal(err)
	}

	want := map[string]struct {
		method string
		right  string
		codes  []string
	}{
		"/api/v1/series/{id}/searches":                         {"post", "library:manage", []string{"scope_not_found", "capability_unsupported", "request_conflict"}},
		"/api/v1/series/{id}/searches/{searchId}":              {"get", "library:manage", []string{"search_not_found", "cursor_stale", "cursor_invalid"}},
		"/api/v1/series/{id}/searches/{searchId}/grabs":        {"post", "library:manage", []string{"release_out_of_scope", "release_not_found"}},
		"/api/v1/series/{id}/episodes/{episodeId}/fulfillment": {"get", "library:read", []string{"series_not_found", "page_too_large", "cursor_invalid"}},
	}
	for path, w := range want {
		ops, ok := rawDoc.Paths[path]
		if !ok {
			t.Fatalf("registered document lacks %s", path)
		}
		op, ok := ops[w.method]
		if !ok {
			t.Fatalf("%s lacks a %s operation", path, strings.ToUpper(w.method))
		}
		if got, _ := op["x-boxset-class"].(string); got != "principal" {
			t.Fatalf("%s class = %q, want principal (never a public doc class)", path, got)
		}
		if got, _ := op["x-boxset-right"].(string); got != w.right {
			t.Fatalf("%s right = %q, want %s", path, got, w.right)
		}
		joined, _ := json.Marshal(op["responses"])
		for _, code := range w.codes {
			if !strings.Contains(string(joined), code) {
				t.Fatalf("%s responses lack code %q: %s", path, code, joined)
			}
		}
	}
	// The committed document carries the same operations (byte equality is
	// proven by TestOpenAPIDocumentCurrent; this binds the names here).
	committedBytes := committed(t)
	for path := range want {
		if !strings.Contains(string(committedBytes), path) {
			t.Fatalf("committed openapi.json lacks %s", path)
		}
	}
}
