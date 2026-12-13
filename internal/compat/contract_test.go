package compat_test

import (
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
)

func TestCompatWireManifest(t *testing.T) {
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	records := svc.Records()
	if len(records) == 0 {
		t.Fatal("manifest has no records")
	}
	// Every manifest record resolves to exactly one route, and every
	// route resolves back to its records (plan §5 provider test).
	joined := 0
	patterns := map[string]bool{}
	for _, route := range svc.Routes() {
		if patterns[route.Pattern()] {
			t.Fatalf("route %q registered twice", route.Pattern())
		}
		patterns[route.Pattern()] = true
		if len(route.Records) != len(route.Families) {
			t.Fatalf("route %q: %d records but %d families", route.Pattern(), len(route.Records), len(route.Families))
		}
		joined += len(route.Records)
		for _, rec := range route.Records {
			if rec.Pattern() != route.Pattern() {
				t.Fatalf("record %q joined to route %q", rec.Pattern(), route.Pattern())
			}
			if _, ok := rec.Match(rec.Method, rec.Path); !ok {
				t.Fatalf("record %q does not match its own path", rec.Pattern())
			}
		}
	}
	if joined != len(records) {
		t.Fatalf("routes join %d records, manifest has %d", joined, len(records))
	}

	// HZN-001/F23 open: no advertised build is settled, so no record
	// is dispatchable and none may claim one.
	for _, rec := range records {
		if rec.Dispatchable() {
			t.Fatalf("record %s %s dispatchable with advertised version %q before HZN-001 closes", rec.Method, rec.Path, rec.AdvertisedVersion)
		}
		if rec.SourceFact == "" {
			t.Fatalf("record %s %s has no source fact", rec.Method, rec.Path)
		}
	}

	// Exact resolution only: unknown method/path and case variants
	// resolve to nothing (unknown APIs never fall through).
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/v3/bogus"},
		{"POST", "/api/v3/system/status"},
		{"GET", "/API/v3/system/status"},
		{"GET", "/api/V3/system/status"},
		{"GET", "/signalr/messages"},
		{"DELETE", "/api/v3/command"},
		{"GET", "/api/v3/manualimport/extra"},
	} {
		if got := svc.Resolve(tc.method, tc.path); len(got) != 0 {
			t.Fatalf("%s %s resolved %d records, want none", tc.method, tc.path, len(got))
		}
		if svc.QuerySecretAllowed(tc.method, tc.path) {
			t.Fatalf("%s %s allows query secrets without an exact record", tc.method, tc.path)
		}
	}
	// Series and movie families share one path; both resolve.
	got := svc.Resolve("GET", "/api/v3/system/status")
	if len(got) != 2 {
		t.Fatalf("GET system/status resolved %d records, want series+movie", len(got))
	}
	if !svc.QuerySecretAllowed("GET", "/api/v3/system/status") {
		t.Fatal("exact compat record must classify before native query-secret refusal")
	}
	if svc.QuerySecretAllowed("POST", "/api/v1/setup") {
		t.Fatal("native route must not gain the compat query-secret allowance")
	}

	// Parameter templates match exactly one segment.
	param := compat.Record{Method: "GET", Path: "/api/v3/command/{id}", Family: "series-v3"}
	if _, ok := param.Match("GET", "/api/v3/command/7"); !ok {
		t.Fatal("parameter template did not match one segment")
	}
	if _, ok := param.Match("GET", "/api/v3/command/7/8"); ok {
		t.Fatal("parameter template matched two segments")
	}
	if _, ok := param.Match("GET", "/api/v3/command/"); ok {
		t.Fatal("parameter template matched an empty segment")
	}

	// Validation refuses guesses: no statuses, duplicate records and
	// non-numeric advertised versions are all invalid.
	bad := records[0]
	bad.Statuses = nil
	if err := compat.ValidateRecords([]compat.Record{bad}); err == nil {
		t.Fatal("record without statuses accepted")
	}
	if err := compat.ValidateRecords([]compat.Record{records[0], records[0]}); err == nil {
		t.Fatal("duplicate record accepted")
	}
	bad = records[0]
	bad.AdvertisedVersion = "v3"
	if err := compat.ValidateRecords([]compat.Record{bad}); err == nil {
		t.Fatal("non-numeric advertised version accepted")
	}
	bad = records[0]
	bad.SourceFact = ""
	if err := compat.ValidateRecords([]compat.Record{bad}); err == nil {
		t.Fatal("record without source fact accepted")
	}
}

func TestCompatReasonRegistry(t *testing.T) {
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range svc.Reasons() {
		if seen[r.Code] {
			t.Fatalf("reason code %q twice", r.Code)
		}
		seen[r.Code] = true
		if !strings.HasPrefix(r.Code, "compat_") {
			t.Fatalf("reason code %q outside the compat boundary namespace", r.Code)
		}
	}
	for _, want := range []string{"compat_wire_blocked", "compat_route_unknown"} {
		if !seen[want] {
			t.Fatalf("reason registry missing %q", want)
		}
	}
	if err := compat.ValidateReasons([]compat.Reason{{Code: "Bad Code", Boundary: "x"}}); err == nil {
		t.Fatal("malformed reason code accepted")
	}
	if err := compat.ValidateReasons([]compat.Reason{{Code: "compat_x", Boundary: "x"}, {Code: "compat_x", Boundary: "y"}}); err == nil {
		t.Fatal("duplicate reason code accepted")
	}
}
