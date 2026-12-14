package library

import (
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

type animeSelectionOracle struct {
	Name            string                 `json:"name"`
	Wanted          []int64                `json:"wanted"`
	Selected        []int64                `json:"selected"`
	Outcomes        []AnimeSelectedOutcome `json:"outcomes"`
	Complete        bool                   `json:"complete"`
	Cause           string                 `json:"cause"`
	RemainingWanted []int64                `json:"remainingWanted"`
}

func loadAnimeSelectionOracle(t *testing.T) []animeSelectionOracle {
	t.Helper()
	raw, err := os.ReadFile("../../testdata/anime/selection.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	var rows []animeSelectionOracle
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var row animeSelectionOracle
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			t.Fatalf("oracle row: %v", err)
		}
		rows = append(rows, row)
	}
	if len(rows) == 0 {
		t.Fatal("empty selection oracle")
	}
	return rows
}

func TestAnimeSelectedCompletion(t *testing.T) {
	for _, row := range loadAnimeSelectionOracle(t) {
		t.Run(row.Name, func(t *testing.T) {
			got, err := ResolveAnimeSelection(row.Wanted, row.Selected, row.Outcomes)
			if err != nil {
				t.Fatal(err)
			}
			if got.Complete != row.Complete || got.Cause != row.Cause {
				t.Fatalf("complete/cause = %v/%q, want %v/%q (result %+v)", got.Complete, got.Cause, row.Complete, row.Cause, got)
			}
			if !slices.Equal(got.RemainingWanted, row.RemainingWanted) {
				t.Fatalf("remainingWanted = %v, want %v", got.RemainingWanted, row.RemainingWanted)
			}
			if row.Complete && (len(got.Terminal) != len(row.Selected) || len(got.Actionable) != 0) {
				t.Fatalf("terminal result = %+v, want every selected terminal, none actionable", got)
			}
			if !row.Complete && len(got.Actionable) == 0 {
				t.Fatalf("incomplete result %+v has no actionable slot", got)
			}
			// Repeat poll/restart over the same receipts never reopens or
			// moves a terminal member and never drops unselected Wanted.
			again, err := ResolveAnimeSelection(row.Wanted, row.Selected, row.Outcomes)
			if err != nil || !got.Complete != !again.Complete || got.Cause != again.Cause ||
				!slices.Equal(got.RemainingWanted, again.RemainingWanted) {
				t.Fatalf("repeat resolve changed outcome: %+v vs %+v (%v)", got, again, err)
			}
		})
	}

	terminalKinds := map[int64]string{}
	got, err := ResolveAnimeSelection([]int64{1, 2, 3, 4, 5, 6, 7, 8}, []int64{1, 2, 3}, []AnimeSelectedOutcome{
		{SlotID: 1, State: "imported", Reason: "imported", Verified: true, HasPlacement: true},
		{SlotID: 2, State: "imported", Reason: "imported", Verified: true, HasPlacement: true},
		{SlotID: 3, State: "ignored", Reason: "non_media"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range got.Terminal {
		terminalKinds[m.SlotID] = m.Kind
	}
	if terminalKinds[3] != "skipped" || terminalKinds[1] != "imported" {
		t.Fatalf("terminal kinds = %v, want imported for verified import and skipped (never imported) for explicit skip", terminalKinds)
	}
}

func TestAnimeSelectedCompletionRejectsMalformed(t *testing.T) {
	cases := []struct {
		name     string
		wanted   []int64
		selected []int64
		outcomes []AnimeSelectedOutcome
	}{
		{"empty wanted", nil, []int64{1}, nil},
		{"duplicate wanted", []int64{1, 1}, []int64{1}, nil},
		{"zero wanted slot", []int64{0}, nil, nil},
		{"duplicate selected", []int64{1, 2}, []int64{1, 1}, nil},
		{"selected outside wanted", []int64{1, 2}, []int64{3}, nil},
		{"duplicate outcome", []int64{1, 2}, []int64{1}, []AnimeSelectedOutcome{{SlotID: 1, State: "pending"}, {SlotID: 1, State: "pending"}}},
		{"outcome for unselected slot", []int64{1, 2}, []int64{1}, []AnimeSelectedOutcome{{SlotID: 2, State: "imported", Verified: true, HasPlacement: true}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ResolveAnimeSelection(tc.wanted, tc.selected, tc.outcomes); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
		})
	}
}
