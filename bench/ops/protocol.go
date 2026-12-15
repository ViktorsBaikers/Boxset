package main

// The frozen sustained-work protocol (U38): one source-qualified,
// structural predicate over recorded completions. It carries no latency
// budget and no load engine of its own — the measurement in main.go drives
// the real jobs runtime over a real store and records one completion per
// finished handler run, with the REQ-011 phases timed separately:
// observation, matching, probe, transfer, fsync/commit and integration.
// A finite burst or an early stop fails the predicate: completions must
// repeat in every observation window across the whole span.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
)

// frozenPhases is the REQ-011 phase list, in order. A completion that does
// not report every phase is not evidence.
var frozenPhases = []string{"observation", "matching", "probe", "transfer", "fsync_commit", "integration"}

// Protocol is the frozen protocol file's shape. Its numbers are structural
// (interval, windows, repetitions, downstream bytes), never an SLO: the
// comparable latency baseline stays with the closure budgets it names.
type Protocol struct {
	ID                              string   `json:"id"`
	Source                          string   `json:"source"`
	ObservationIntervalMS           int64    `json:"observation_interval_ms"`
	Windows                         int64    `json:"windows"`
	MinCompletionsPerWindow         int64    `json:"min_completions_per_window"`
	MinDownstreamBytesPerCompletion int64    `json:"min_downstream_bytes_per_completion"`
	Phases                          []string `json:"phases"`
	Baseline                        string   `json:"baseline"`
}

// LoadProtocol strictly decodes one protocol file: unknown fields refuse.
func LoadProtocol(path string) (Protocol, error) {
	f, err := os.Open(path)
	if err != nil {
		return Protocol{}, err
	}
	defer func() { _ = f.Close() }()
	var p Protocol
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return Protocol{}, fmt.Errorf("protocol: %w", err)
	}
	if dec.More() {
		return Protocol{}, errors.New("protocol: trailing data")
	}
	if err := p.Validate(); err != nil {
		return Protocol{}, err
	}
	return p, nil
}

// Validate refuses a protocol that is not the frozen shape.
func (p Protocol) Validate() error {
	if p.ID != "u38-sustained-v1" {
		return errors.New("protocol_id_invalid")
	}
	if p.Source == "" || p.Baseline == "" {
		return errors.New("protocol_provenance_missing")
	}
	if p.ObservationIntervalMS < 1 || p.ObservationIntervalMS > 3_600_000 {
		return errors.New("protocol_interval_invalid")
	}
	if p.Windows < 2 || p.Windows > 12 {
		return errors.New("protocol_windows_invalid")
	}
	if p.MinCompletionsPerWindow < 1 || p.MinCompletionsPerWindow > 1_000 {
		return errors.New("protocol_repetitions_invalid")
	}
	if p.MinDownstreamBytesPerCompletion < 1 {
		return errors.New("protocol_downstream_invalid")
	}
	if !slices.Equal(p.Phases, frozenPhases) {
		return errors.New("protocol_phases_invalid")
	}
	return nil
}

// Completion is one finished unit of production-shaped work: when it ran,
// how long each phase took in nanoseconds, and the downstream bytes its
// transfer phase actually moved.
type Completion struct {
	StartedUnixNano  int64            `json:"started_unix_nano"`
	FinishedUnixNano int64            `json:"finished_unix_nano"`
	PhasesNS         map[string]int64 `json:"phases_ns"`
	DownstreamBytes  int64            `json:"downstream_bytes"`
}

// Judge decides whether completions sustain the protocol: every phase
// reported per completion, downstream bytes at the structural floor, and
// repeated completions starting in every observation window across the
// full span. A burst (everything inside the first window) or an early stop
// (later windows empty) is rejected by name.
func Judge(p Protocol, completions []Completion) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if len(completions) == 0 {
		return errors.New("insufficient_completions")
	}
	sorted := slices.Clone(completions)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].StartedUnixNano < sorted[j].StartedUnixNano })
	for _, c := range sorted {
		if c.FinishedUnixNano < c.StartedUnixNano {
			return errors.New("completion_inverted")
		}
		for _, phase := range frozenPhases {
			v, ok := c.PhasesNS[phase]
			if !ok || v < 0 {
				return fmt.Errorf("missing_phase:%s", phase)
			}
		}
		if c.DownstreamBytes < p.MinDownstreamBytesPerCompletion {
			return errors.New("downstream_short")
		}
	}
	intervalNS := p.ObservationIntervalMS * 1_000_000
	first := sorted[0].StartedUnixNano
	span := sorted[len(sorted)-1].StartedUnixNano - first
	if span < intervalNS*(p.Windows-1) {
		return errors.New("burst_only")
	}
	counts := make([]int64, p.Windows)
	for _, c := range sorted {
		window := (c.StartedUnixNano - first) / intervalNS
		if window >= p.Windows {
			window = p.Windows - 1
		}
		counts[window]++
	}
	for _, n := range counts {
		if n < p.MinCompletionsPerWindow {
			return errors.New("insufficient_windows")
		}
	}
	return nil
}
