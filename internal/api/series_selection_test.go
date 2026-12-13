// SPDX-License-Identifier: GPL-3.0

package api

import (
	"encoding/json"
	"testing"
)

// TestSeriesImportSelectionSchema proves the generated document carries the
// three native selection operations with their current-authority rights.
func TestSeriesImportSelectionSchema(t *testing.T) {
	b, err := Document()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			Right string `json:"x-boxset-right"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"/api/v1/series/{id}/selections/{workId}":                       "library:read",
		"/api/v1/series/{id}/selections/{workId}/complete":              "library:manage",
		"/api/v1/series/{id}/selections/{workId}/members/{slotId}/skip": "library:manage",
	}
	for path, right := range want {
		ops, ok := doc.Paths[path]
		if !ok || len(ops) != 1 {
			t.Fatalf("path %s missing or wrong method set", path)
		}
		for _, op := range ops {
			if op.Right != right {
				t.Fatalf("path %s right = %q, want %q", path, op.Right, right)
			}
		}
	}
}
