package interop

import (
	"encoding/json"
	"os"
	"testing"
)

func TestManagerFieldGrammar(t *testing.T) {
	for _, ok := range []string{"cutoff", "sizeMinMiB", "upgradeAllowed", "minFormatScore", "a.b_c1"} {
		if !validFieldID(ok) {
			t.Fatalf("field %q refused, want admitted", ok)
		}
	}
	for _, bad := range []string{"", "category", "apiKey", "secretToken", "password", "Cutoff", "1cutoff", "a b", "a/b"} {
		if validFieldID(bad) {
			t.Fatalf("field %q admitted, want refused", bad)
		}
	}
}

func TestManagerBaselineDigest(t *testing.T) {
	base := []managerFieldReq{
		{entityID: 2, fieldID: "cutoff", desiredD: digestOf([]byte("HD-1080p"))},
		{entityID: 1, fieldID: "cutoff", desiredD: digestOf([]byte("HD-720p"))},
	}
	again := []managerFieldReq{base[1], base[0]} // sorted inside resolve; digest sorts by construction here
	_ = again
	d1 := managerBaselineDigest([]managerFieldReq{base[1], base[0]})
	d2 := managerBaselineDigest([]managerFieldReq{base[1], base[0]})
	if d1 != d2 || len(d1) != 64 {
		t.Fatalf("digest unstable: %q vs %q", d1, d2)
	}
	changed := []managerFieldReq{
		{entityID: 1, fieldID: "cutoff", desiredD: digestOf([]byte("HD-4k"))},
		{entityID: 2, fieldID: "cutoff", desiredD: digestOf([]byte("HD-1080p"))},
	}
	if managerBaselineDigest(changed) == d1 {
		t.Fatal("changed desired value kept the baseline: allowance would refill")
	}
}

func TestManagerParsePositive(t *testing.T) {
	for _, bad := range []string{"", "0", "-1", "007", "1.0", " 1", "99999999999999999999"} {
		if _, err := parsePositive(bad); err == nil {
			t.Fatalf("parsePositive(%q) admitted", bad)
		}
	}
	if n, err := parsePositive("42"); err != nil || n != 42 {
		t.Fatalf("parsePositive(42) = %d, %v", n, err)
	}
}

func TestManagerFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/manager.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		GroupCode       string `json:"groupCode"`
		DeclaredManager string `json:"declaredManager"`
		EditLocation    string `json:"editLocation"`
		Fields          []struct {
			FieldID      string `json:"fieldId"`
			DesiredValue string `json:"desiredValue"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if !managerGroups[doc.GroupCode] || doc.DeclaredManager == "" || doc.EditLocation == "" || len(doc.Fields) != 2 {
		t.Fatalf("fixture = %+v", doc)
	}
	for _, f := range doc.Fields {
		if !validFieldID(f.FieldID) {
			t.Fatalf("fixture field %q refused by grammar", f.FieldID)
		}
	}
}
