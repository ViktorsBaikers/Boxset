package main

import (
	"context"
	"strings"
	"testing"
)

func scaledProtocol(intervalMS int64) Protocol {
	return Protocol{
		ID:                              "u38-sustained-v1",
		Source:                          "test-scale instance of the frozen protocol",
		ObservationIntervalMS:           intervalMS,
		Windows:                         3,
		MinCompletionsPerWindow:         2,
		MinDownstreamBytesPerCompletion: 1,
		Phases:                          frozenPhases,
		Baseline:                        "bench/store/baseline.json",
	}
}

func TestOpsProductionSoak(t *testing.T) {
	t.Run("sustained", func(t *testing.T) {
		dir := t.TempDir()
		ctx := context.Background()
		db, err := openSoakStore(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		proto := scaledProtocol(40)
		completions, foregroundErrs, err := runMeasurement(ctx, db, dir, proto, false)
		if err != nil {
			t.Fatal(err)
		}
		if foregroundErrs != 0 {
			t.Fatalf("foreground reads failed %d times during sustained work", foregroundErrs)
		}
		if err := Judge(proto, completions); err != nil {
			t.Fatalf("sustained completions rejected: %v (%d completions)", err, len(completions))
		}
	})
	t.Run("burst_rejected", func(t *testing.T) {
		dir := t.TempDir()
		ctx := context.Background()
		db, err := openSoakStore(ctx, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		proto := scaledProtocol(600)
		completions, _, err := runMeasurement(ctx, db, dir, proto, true)
		if err != nil {
			t.Fatal(err)
		}
		err = Judge(proto, completions)
		if err == nil {
			t.Fatalf("finite burst sustained the protocol (%d completions)", len(completions))
		}
		if !strings.Contains(err.Error(), "burst_only") && !strings.Contains(err.Error(), "insufficient_windows") {
			t.Fatalf("burst rejection = %v, want a window/span token", err)
		}
	})
}
