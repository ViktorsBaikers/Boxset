package server

import (
	"os"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat/capture"
)

// TestCompatAC006CapturedConsumerConformance proves the captured
// side of the conformance surface. The shipped index is whole and
// every required set is blocked on HZN-005: no actual captured
// traffic with provenance and redistribution consent exists in the
// repository, so readiness fails naming all seven sets and no set
// claims an actual version. Synthetic and provisional sets are
// rejected by the same validation, and the shipped files pass the
// scrub check. The replay harness itself is proved against recorded
// exchanges in the capture package tests; until actual sets land,
// this test is the evidenced absence, not a substitute pass.
func TestCompatAC006CapturedConsumerConformance(t *testing.T) {
	const manifestPath = "../compat/testdata/captures/manifest.json"
	m, err := capture.LoadManifestFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	if m.Horizon != "HZN-005" {
		t.Fatalf("manifest horizon %q, want HZN-005", m.Horizon)
	}
	if len(m.Blocked()) != len(capture.RequiredSets) {
		t.Fatalf("blocked sets = %d, want %d (no captured set may be claimed yet)", len(m.Blocked()), len(capture.RequiredSets))
	}
	for _, s := range m.Sets {
		if s.Provenance.ActualVersion != "" || len(s.Provenance.ExchangeFiles) != 0 {
			t.Errorf("blocked set %q claims captured traffic", s.ID)
		}
	}
	err = m.Ready()
	if err == nil {
		t.Fatal("seven blocked sets report captured readiness")
	}
	for _, id := range capture.RequiredSets {
		if !strings.Contains(err.Error(), id) {
			t.Errorf("readiness refusal %q does not name %q", err, id)
		}
	}
	// A synthetic set cannot buy captured status.
	fake := m
	fake.Sets = append([]capture.Set(nil), m.Sets...)
	s := &fake.Sets[0]
	s.Status = capture.StatusCaptured
	s.BlockedReason = ""
	s.Provenance = capture.Provenance{
		Source:        "synthetic",
		ActualVersion: "1.2.3",
		CapturedAt:    "2026-11-10T00:00:00Z",
		Consent:       "owner-consent-recorded",
		SHA256:        strings.Repeat("a", 64),
		ExchangeFiles: []string{"exchanges.json"},
	}
	if err := fake.Validate(); err == nil {
		t.Fatal("synthetic set accepted as captured traffic")
	}
	// The shipped conformance files hold no credential in any form
	// the scrub check recognizes.
	for _, path := range []string{
		manifestPath,
		"../compat/testdata/wire-matrix/exchanges.json",
		"../compat/testdata/wire-matrix/provenance.json",
	} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := capture.CheckScrubbed(data); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
}
