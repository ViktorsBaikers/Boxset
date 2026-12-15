package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProtocolFrozenFile(t *testing.T) {
	p, err := LoadProtocol("testdata/protocol.json")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "u38-sustained-v1" {
		t.Fatalf("protocol id = %q", p.ID)
	}
	if !slices.Equal(p.Phases, frozenPhases) {
		t.Fatalf("phases = %v, want the REQ-011 list %v", p.Phases, frozenPhases)
	}
	if p.ObservationIntervalMS < 1 || p.Windows < 2 || p.MinCompletionsPerWindow < 1 || p.MinDownstreamBytesPerCompletion < 1 {
		t.Fatalf("structural fields not positive: %+v", p)
	}
	if err := Judge(p, nil); err == nil || !strings.Contains(err.Error(), "insufficient_completions") {
		t.Fatalf("empty evidence verdict = %v, want insufficient_completions", err)
	}
}

func TestProtocolRejectsUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "protocol.json")
	raw := []byte(`{"id":"u38-sustained-v1","source":"s","observation_interval_ms":10,"windows":3,"min_completions_per_window":1,"min_downstream_bytes_per_completion":1,"phases":["observation","matching","probe","transfer","fsync_commit","integration"],"baseline":"b","invented_slo_ms":5}`)
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadProtocol(path); err == nil {
		t.Fatal("unknown field accepted; an invented SLO could enter the frozen protocol")
	}
}

func TestProtocolValidateRejectsPhaseDrift(t *testing.T) {
	p := scaledProtocol(10)
	p.Phases = append(slices.Clone(frozenPhases), "export")
	if err := p.Validate(); err == nil {
		t.Fatal("phase drift accepted")
	}
}
