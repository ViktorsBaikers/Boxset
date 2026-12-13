package wire_test

import (
	"encoding/json"
	"os"
	"testing"
)

// TestCompatWireManifestFile pins the embedded manifest file itself:
// valid JSON, a source fact and a bounded status set per record, and
// no advertised version claimed while HZN-001 is open. Route-level
// resolution is proven in internal/compat contract_test.go.
func TestCompatWireManifestFile(t *testing.T) {
	raw, err := os.ReadFile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Records []struct {
			Family            string `json:"family"`
			Method            string `json:"method"`
			Path              string `json:"path"`
			Statuses          []int  `json:"statuses"`
			AdvertisedVersion string `json:"advertisedVersion"`
			SourceFact        string `json:"sourceFact"`
		} `json:"records"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if len(doc.Records) == 0 {
		t.Fatal("manifest has no records")
	}
	for _, rec := range doc.Records {
		if rec.Family != "series-v3" && rec.Family != "movie-v3" {
			t.Fatalf("%s %s: unknown family %q", rec.Method, rec.Path, rec.Family)
		}
		if len(rec.Statuses) == 0 {
			t.Fatalf("%s %s: no recorded statuses", rec.Method, rec.Path)
		}
		if rec.SourceFact == "" {
			t.Fatalf("%s %s: no source fact", rec.Method, rec.Path)
		}
		// HZN-001: advertised builds are unestablished (F23). A
		// non-empty value here must come with the settled source
		// fact and a contract_test update, never a guess.
		if rec.AdvertisedVersion != "" {
			t.Fatalf("%s %s: advertised version %q claimed before HZN-001 closes", rec.Method, rec.Path, rec.AdvertisedVersion)
		}
	}
}
