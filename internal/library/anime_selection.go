package library

import (
	"fmt"
	"strings"
)

// Selected anime completion (SLICE-006), pure half: three selected files
// of an eight-episode cour finish independently of the unselected five.
// A selected member is terminal only on a verified imported receipt
// (verified check plus a placement reference) or an authorized skip with
// a reason; a skip is never reported as imported. Pending, seeding,
// blocked or root-negative work, an unverified import and an unknown
// selection stay actionable and leave their slots Wanted. Durable queue
// completion stays with the common IM-011 owner; this resolver only
// classifies retained receipts, so the 00029 generation/pin lifecycle
// is not claimed here.

const (
	// AnimeSelectionUnknown: no admitted selection is known for the work.
	AnimeSelectionUnknown = "selection_unknown"
	// AnimeSelectionUnverified: an imported claim lacks verified placement.
	AnimeSelectionUnverified = "unverified_import"
	// AnimeSelectionSkipUnexplained: an ignored member carries no reason.
	AnimeSelectionSkipUnexplained = "skip_unexplained"
)

// AnimeSelectedOutcome is one retained per-file receipt for a selected
// member, mirroring the common queue outcome evidence.
type AnimeSelectedOutcome struct {
	SlotID       int64  `json:"slotId"`
	State        string `json:"state"`
	Reason       string `json:"reason,omitempty"`
	Verified     bool   `json:"verified"`
	HasPlacement bool   `json:"hasPlacement"`
}

// AnimeTerminalMember is one selected member resolved terminally.
type AnimeTerminalMember struct {
	SlotID int64  `json:"slotId"`
	Kind   string `json:"kind"` // imported | skipped
}

// AnimeSelectionResult is the cour-aware outcome: Complete only when
// every selected member is terminal. RemainingWanted keeps wanted order
// minus terminal members, so unselected episodes stay Wanted untouched.
type AnimeSelectionResult struct {
	Complete        bool                  `json:"complete"`
	Cause           string                `json:"cause,omitempty"`
	Terminal        []AnimeTerminalMember `json:"terminal,omitempty"`
	RemainingWanted []int64               `json:"remainingWanted"`
	Actionable      []int64               `json:"actionable,omitempty"`
}

// ResolveAnimeSelection classifies retained receipts against the full
// wanted scope. Malformed identity sets are errors; absent, pending or
// unverified evidence is a non-complete decision with an actionable cause.
func ResolveAnimeSelection(wanted, selected []int64, outcomes []AnimeSelectedOutcome) (AnimeSelectionResult, error) {
	if len(wanted) == 0 {
		return AnimeSelectionResult{}, fmt.Errorf("%w: wanted scope", ErrInvalidInput)
	}
	wantedSet := make(map[int64]bool, len(wanted))
	for _, id := range wanted {
		if id < 1 || wantedSet[id] {
			return AnimeSelectionResult{}, fmt.Errorf("%w: wanted slot %d", ErrInvalidInput, id)
		}
		wantedSet[id] = true
	}
	selectedSet := make(map[int64]bool, len(selected))
	for _, id := range selected {
		if id < 1 || selectedSet[id] || !wantedSet[id] {
			return AnimeSelectionResult{}, fmt.Errorf("%w: selected slot %d", ErrInvalidInput, id)
		}
		selectedSet[id] = true
	}
	bySlot := make(map[int64]AnimeSelectedOutcome, len(outcomes))
	for _, o := range outcomes {
		if o.SlotID < 1 || !selectedSet[o.SlotID] || bySlot[o.SlotID].SlotID != 0 {
			return AnimeSelectionResult{}, fmt.Errorf("%w: outcome slot %d", ErrInvalidInput, o.SlotID)
		}
		bySlot[o.SlotID] = o
	}

	res := AnimeSelectionResult{Complete: len(selected) > 0}
	if len(selected) == 0 {
		res.Cause = AnimeSelectionUnknown
		res.Actionable = append(res.Actionable, wanted...)
	}
	for _, id := range selected {
		o, ok := bySlot[id]
		switch {
		case !ok:
			res.Complete, res.Cause = false, firstCause(res.Cause, "pending")
			res.Actionable = append(res.Actionable, id)
		case o.State == "imported" && o.Verified && o.HasPlacement:
			res.Terminal = append(res.Terminal, AnimeTerminalMember{SlotID: id, Kind: "imported"})
		case o.State == "imported":
			res.Complete, res.Cause = false, firstCause(res.Cause, AnimeSelectionUnverified)
			res.Actionable = append(res.Actionable, id)
		case o.State == "ignored" && strings.TrimSpace(o.Reason) != "":
			res.Terminal = append(res.Terminal, AnimeTerminalMember{SlotID: id, Kind: "skipped"})
		case o.State == "ignored":
			res.Complete, res.Cause = false, firstCause(res.Cause, AnimeSelectionSkipUnexplained)
			res.Actionable = append(res.Actionable, id)
		default:
			cause := o.State
			if cause == "" {
				cause = "pending"
			}
			res.Complete, res.Cause = false, firstCause(res.Cause, cause)
			res.Actionable = append(res.Actionable, id)
		}
	}
	done := make(map[int64]bool, len(res.Terminal))
	for _, m := range res.Terminal {
		done[m.SlotID] = true
	}
	for _, id := range wanted {
		if !done[id] {
			res.RemainingWanted = append(res.RemainingWanted, id)
		}
	}
	return res, nil
}

func firstCause(current, next string) string {
	if current != "" {
		return current
	}
	return next
}
