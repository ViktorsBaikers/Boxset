package library

import (
	"fmt"
	"slices"
)

// Safe compound coverage (SLICE-007), pure half: mixed packs and
// split/merge upgrades preserve verified per-slot coverage. One unsafe
// candidate (downgrade quality, claim outside the accepted scope,
// indeterminate evidence, protected custody, or an explicit title-wait)
// holds only itself: safe siblings still progress, coverage already on
// disk for its keys is preserved (never dropped by a held candidate),
// and every held candidate stays retained for a later decision. The
// automatic and interactive paths share this one decision, so fallback
// behaviour is identical. Durable generation pins (00029) are the
// common lifecycle's job and are not claimed here.

const (
	AnimeCoverageEligible      = "eligible"
	AnimeCoverageHeld          = "held"
	AnimeCoverageDowngrade     = "downgrade_quality"
	AnimeCoverageOutside       = "outside_accepted_scope"
	AnimeCoverageIndeterminate = "indeterminate_pack"
	AnimeCoverageProtected     = "protected_payload"
	AnimeCoverageTitleWait     = "title_wait"
	AnimeCoverageConflict      = "episode_conflict"
	AnimeCoverageNoClaims      = "unassigned_member"
)

// AnimeCoverageKey names one accepted episode part of one slot.
type AnimeCoverageKey struct {
	SlotID         int64 `json:"slotId"`
	EpisodeID      int64 `json:"episodeId"`
	RequiredPartID int64 `json:"requiredPartId"`
}

func (k AnimeCoverageKey) valid() bool {
	return k.SlotID >= 1 && k.EpisodeID >= 1 && k.RequiredPartID >= 0
}

func coverageKeyLess(a, b AnimeCoverageKey) bool {
	if a.SlotID != b.SlotID {
		return a.SlotID < b.SlotID
	}
	if a.EpisodeID != b.EpisodeID {
		return a.EpisodeID < b.EpisodeID
	}
	return a.RequiredPartID < b.RequiredPartID
}

// AnimeCoverageCandidate is one physical candidate's scoped evidence.
// Mode is "automatic" or "interactive" ("" means automatic); it never
// changes the decision.
type AnimeCoverageCandidate struct {
	Ordinal       int64              `json:"ordinal"`
	Keys          []AnimeCoverageKey `json:"keys"`
	Quality       string             `json:"quality,omitempty"`
	Protected     bool               `json:"protected,omitempty"`
	Indeterminate bool               `json:"indeterminate,omitempty"`
	TitleWait     bool               `json:"titleWait,omitempty"`
	Mode          string             `json:"mode,omitempty"`
}

// AnimeCoverageExisting is one already-covered key on disk.
type AnimeCoverageExisting struct {
	Key     AnimeCoverageKey `json:"key"`
	Quality string           `json:"quality,omitempty"`
}

// AnimeCandidateDisposition is one candidate's frozen decision.
type AnimeCandidateDisposition struct {
	Ordinal     int64              `json:"ordinal"`
	Disposition string             `json:"disposition"` // eligible | held
	Reason      string             `json:"reason,omitempty"`
	Keys        []AnimeCoverageKey `json:"keys,omitempty"`
}

// AnimeCoverageResult is the compound outcome. Covered is the accepted
// keys covered after eligible candidates, plus pre-existing coverage
// preserved because its candidate was held. Remaining is accepted keys
// with no coverage either way.
type AnimeCoverageResult struct {
	Dispositions       []AnimeCandidateDisposition `json:"dispositions"`
	Covered            []AnimeCoverageKey          `json:"covered"`
	Preserved          []AnimeCoverageKey          `json:"preserved"`
	Remaining          []AnimeCoverageKey          `json:"remaining,omitempty"`
	RetainedCandidates []int64                     `json:"retainedCandidates,omitempty"`
}

// ResolveAnimeCompoundCoverage decides every candidate against the
// complete accepted set and existing on-disk coverage. Malformed
// identity sets are errors; unsafe evidence is a per-candidate hold.
func ResolveAnimeCompoundCoverage(accepted []AnimeCoverageKey, existing []AnimeCoverageExisting, allowedQualities []string, candidates []AnimeCoverageCandidate) (AnimeCoverageResult, error) {
	if len(accepted) == 0 {
		return AnimeCoverageResult{}, fmt.Errorf("%w: accepted coverage scope", ErrInvalidInput)
	}
	acceptedSet := make(map[AnimeCoverageKey]bool, len(accepted))
	for _, k := range accepted {
		if !k.valid() || acceptedSet[k] {
			return AnimeCoverageResult{}, fmt.Errorf("%w: accepted coverage key %+v", ErrInvalidInput, k)
		}
		acceptedSet[k] = true
	}
	existingSet := make(map[AnimeCoverageKey]bool, len(existing))
	for _, e := range existing {
		if !e.Key.valid() || existingSet[e.Key] || !acceptedSet[e.Key] {
			return AnimeCoverageResult{}, fmt.Errorf("%w: existing coverage key %+v", ErrInvalidInput, e.Key)
		}
		existingSet[e.Key] = true
	}
	allowed := make(map[string]bool, len(allowedQualities))
	for _, q := range allowedQualities {
		allowed[q] = true
	}

	claimants := make(map[AnimeCoverageKey]int)
	seenOrdinal := make(map[int64]bool, len(candidates))
	for _, c := range candidates {
		if c.Ordinal < 1 || seenOrdinal[c.Ordinal] {
			return AnimeCoverageResult{}, fmt.Errorf("%w: candidate ordinal %d", ErrInvalidInput, c.Ordinal)
		}
		seenOrdinal[c.Ordinal] = true
		switch c.Mode {
		case "", "automatic", "interactive":
		default:
			return AnimeCoverageResult{}, fmt.Errorf("%w: candidate mode %q", ErrInvalidInput, c.Mode)
		}
		seenKey := make(map[AnimeCoverageKey]bool, len(c.Keys))
		for _, k := range c.Keys {
			if !k.valid() || seenKey[k] {
				return AnimeCoverageResult{}, fmt.Errorf("%w: candidate key %+v", ErrInvalidInput, k)
			}
			seenKey[k] = true
			claimants[k]++
		}
	}

	res := AnimeCoverageResult{}
	coveredByEligible := make(map[AnimeCoverageKey]bool)
	for _, c := range candidates {
		reason := ""
		switch {
		case c.Indeterminate:
			reason = AnimeCoverageIndeterminate
		case c.TitleWait:
			reason = AnimeCoverageTitleWait
		case c.Protected:
			reason = AnimeCoverageProtected
		case len(c.Keys) == 0:
			reason = AnimeCoverageNoClaims
		case len(allowed) > 0 && !allowed[c.Quality]:
			reason = AnimeCoverageDowngrade
		}
		if reason == "" {
			for _, k := range c.Keys {
				if !acceptedSet[k] {
					reason = AnimeCoverageOutside
					break
				}
			}
		}
		if reason == "" {
			for _, k := range c.Keys {
				if claimants[k] > 1 {
					reason = AnimeCoverageConflict
					break
				}
			}
		}
		d := AnimeCandidateDisposition{Ordinal: c.Ordinal, Keys: slices.Clone(c.Keys)}
		if reason != "" {
			d.Disposition = AnimeCoverageHeld
			d.Reason = reason
			res.RetainedCandidates = append(res.RetainedCandidates, c.Ordinal)
		} else {
			d.Disposition = AnimeCoverageEligible
			for _, k := range c.Keys {
				coveredByEligible[k] = true
			}
		}
		res.Dispositions = append(res.Dispositions, d)
	}

	// Existing coverage survives unless an eligible candidate replaces
	// that key; a held candidate never drops the prior cover (shared
	// payload and pending siblings keep their linked media).
	for _, k := range accepted {
		switch {
		case coveredByEligible[k]:
			res.Covered = append(res.Covered, k)
		case existingSet[k]:
			res.Covered = append(res.Covered, k)
			res.Preserved = append(res.Preserved, k)
		default:
			res.Remaining = append(res.Remaining, k)
		}
	}
	slices.SortFunc(res.Covered, func(a, b AnimeCoverageKey) int {
		switch {
		case coverageKeyLess(a, b):
			return -1
		case coverageKeyLess(b, a):
			return 1
		}
		return 0
	})
	return res, nil
}
