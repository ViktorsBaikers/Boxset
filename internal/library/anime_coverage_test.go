package library

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
)

type animeCoverageOracle struct {
	Name               string                      `json:"name"`
	Accepted           []AnimeCoverageKey          `json:"accepted"`
	Existing           []AnimeCoverageExisting     `json:"existing"`
	AllowedQualities   []string                    `json:"allowedQualities"`
	Candidates         []AnimeCoverageCandidate    `json:"candidates"`
	Dispositions       []AnimeCandidateDisposition `json:"dispositions"`
	Covered            []AnimeCoverageKey          `json:"covered"`
	Preserved          []AnimeCoverageKey          `json:"preserved"`
	Remaining          []AnimeCoverageKey          `json:"remaining"`
	RetainedCandidates []int64                     `json:"retainedCandidates"`
}

func loadAnimeCoverageOracle(t *testing.T) []animeCoverageOracle {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/anime/coverage.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var rows []animeCoverageOracle
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row animeCoverageOracle
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatal(err)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatal("empty coverage oracle")
	}
	return rows
}

func TestAnimeCompoundCoverage(t *testing.T) {
	for _, row := range loadAnimeCoverageOracle(t) {
		t.Run(row.Name, func(t *testing.T) {
			got, err := ResolveAnimeCompoundCoverage(row.Accepted, row.Existing, row.AllowedQualities, row.Candidates)
			if err != nil {
				t.Fatal(err)
			}
			for i, want := range row.Dispositions {
				if got.Dispositions[i].Ordinal != want.Ordinal ||
					got.Dispositions[i].Disposition != want.Disposition ||
					got.Dispositions[i].Reason != want.Reason {
					t.Fatalf("disposition %d = %+v, want %+v", i, got.Dispositions[i], want)
				}
			}
			if !reflect.DeepEqual(got.Covered, row.Covered) {
				t.Fatalf("covered = %+v, want %+v", got.Covered, row.Covered)
			}
			if len(got.Preserved) != len(row.Preserved) || (len(row.Preserved) > 0 && !reflect.DeepEqual(got.Preserved, row.Preserved)) {
				t.Fatalf("preserved = %+v, want %+v", got.Preserved, row.Preserved)
			}
			if len(got.Remaining) != len(row.Remaining) || (len(row.Remaining) > 0 && !reflect.DeepEqual(got.Remaining, row.Remaining)) {
				t.Fatalf("remaining = %+v, want %+v", got.Remaining, row.Remaining)
			}
			if len(got.RetainedCandidates) != len(row.RetainedCandidates) || (len(row.RetainedCandidates) > 0 && !reflect.DeepEqual(got.RetainedCandidates, row.RetainedCandidates)) {
				t.Fatalf("retained = %v, want %v", got.RetainedCandidates, row.RetainedCandidates)
			}
		})
	}

	// Automatic and interactive paths decide identically, title-wait
	// included: only the Mode field differs.
	key := AnimeCoverageKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
	auto, err := ResolveAnimeCompoundCoverage([]AnimeCoverageKey{key}, nil, nil,
		[]AnimeCoverageCandidate{{Ordinal: 1, Keys: []AnimeCoverageKey{key}, TitleWait: true, Mode: "automatic"}})
	if err != nil {
		t.Fatal(err)
	}
	interactive, err := ResolveAnimeCompoundCoverage([]AnimeCoverageKey{key}, nil, nil,
		[]AnimeCoverageCandidate{{Ordinal: 1, Keys: []AnimeCoverageKey{key}, TitleWait: true, Mode: "interactive"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(auto, interactive) {
		t.Fatalf("auto %+v != interactive %+v", auto, interactive)
	}
	if auto.Dispositions[0].Reason != AnimeCoverageTitleWait || len(auto.RetainedCandidates) != 1 {
		t.Fatalf("title-wait candidate not retained: %+v", auto)
	}
}

func TestAnimeCompoundCoverageRejectsMalformed(t *testing.T) {
	key := AnimeCoverageKey{SlotID: 11, EpisodeID: 101, RequiredPartID: 901}
	cases := []struct {
		name string
		fn   func() error
	}{
		{"empty accepted", func() error {
			_, err := ResolveAnimeCompoundCoverage(nil, nil, nil, nil)
			return err
		}},
		{"duplicate accepted", func() error {
			_, err := ResolveAnimeCompoundCoverage([]AnimeCoverageKey{key, key}, nil, nil, nil)
			return err
		}},
		{"existing outside accepted", func() error {
			_, err := ResolveAnimeCompoundCoverage([]AnimeCoverageKey{key},
				[]AnimeCoverageExisting{{Key: AnimeCoverageKey{SlotID: 11, EpisodeID: 999}}}, nil, nil)
			return err
		}},
		{"duplicate ordinal", func() error {
			_, err := ResolveAnimeCompoundCoverage([]AnimeCoverageKey{key}, nil, nil,
				[]AnimeCoverageCandidate{{Ordinal: 1}, {Ordinal: 1}})
			return err
		}},
		{"unknown mode", func() error {
			_, err := ResolveAnimeCompoundCoverage([]AnimeCoverageKey{key}, nil, nil,
				[]AnimeCoverageCandidate{{Ordinal: 1, Mode: "sometimes"}})
			return err
		}},
	}
	for _, tc := range cases {
		if err := tc.fn(); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: err = %v, want ErrInvalidInput", tc.name, err)
		}
	}
}
