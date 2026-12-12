// SPDX-License-Identifier: GPL-3.0

package identify

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Series pack progress (AC-014): an accepted pack is planned from the
// complete accepted target set, never from a pack label, file count or file
// order. Each member is judged on its own slot, episode/part, quality and
// custody evidence, so one ambiguous or protected sibling holds only itself.

// SeriesEpisodeKey names one accepted episode/part of one slot.
type SeriesEpisodeKey struct {
	SlotID         int64
	EpisodeID      int64
	RequiredPartID int64 // 0 when the episode needs no specific part
	Season         int
	Number         int
}

func (k SeriesEpisodeKey) String() string {
	return fmt.Sprintf("%d/%d/%d/s%02de%02d", k.SlotID, k.EpisodeID, k.RequiredPartID, k.Season, k.Number)
}

// SeriesPackTarget is one row of the complete accepted membership a pack may
// publish into. A member claim outside this set never widens it.
type SeriesPackTarget struct {
	SeriesEpisodeKey
}

// SeriesEpisodeClaim is one member's evidence-backed episode claim. EpisodeID
// and RequiredPartID are filled by plan resolution from Season/Number when
// the claim carries only coordinates.
type SeriesEpisodeClaim struct {
	Season         int
	Number         int
	EpisodeID      int64
	RequiredPartID int64
}

// SeriesPackMember is one physical pack member with its accepted evidence.
type SeriesPackMember struct {
	Ordinal         int64
	SlotID          int64
	Filename        string
	RelativePath    string // rooted source path, relative to the media root
	SizeBytes       int64
	SourceSHA256    string // exact source bytes hash; "" is unverified
	Quality         string
	Protected       bool   // pending/shared/seeding custody forbids publication
	AmbiguousReason string // non-empty: contextual evidence is not unique
	Claims          []SeriesEpisodeClaim
}

// SeriesPackPolicy is the accepted policy a pack plan is frozen under.
type SeriesPackPolicy struct {
	TitleID          int64
	WorkID           int64
	Revision         int64
	SeriesFolder     string // accepted series folder token (sanitised at publish)
	AllowedQualities []string
}

// SeriesPackDispositions.
const (
	PackEligible = "eligible"
	PackHeld     = "held"
)

// Series pack hold reason codes.
const (
	PackReasonAmbiguous        = "ambiguous_evidence"
	PackReasonProtected        = "protected_payload"
	PackReasonUnassigned       = "unassigned_member"
	PackReasonConflict         = "episode_conflict"
	PackReasonOutsideScope     = "outside_accepted_scope"
	PackReasonRequiredPart     = "required_part_missing"
	PackReasonQuality          = "quality_not_allowed"
	PackReasonSourceUnverified = "source_unverified"
	PackReasonSeasonSpan       = "season_span_ambiguous"
)

// SeriesMemberPlan is one member's immutable planned disposition.
type SeriesMemberPlan struct {
	Member      SeriesPackMember
	Disposition string
	Reason      string
	Targets     []SeriesEpisodeKey // resolved accepted keys, empty when held
}

// SeriesPackPlan is the immutable per-member plan for one accepted pack.
type SeriesPackPlan struct {
	Policy        SeriesPackPolicy
	Members       []SeriesMemberPlan
	Accepted      []SeriesEpisodeKey // complete accepted membership, sorted
	EligibleKeys  []SeriesEpisodeKey
	HeldKeys      []SeriesEpisodeKey // accepted keys no eligible member covers... see RemainingKeys
	RemainingKeys []SeriesEpisodeKey // accepted keys not covered by an eligible member
	InputSHA256   string
	SourceSHA256  string
	PolicySHA256  string
	PlanSHA256    string
}

// Complete reports whether every accepted key is covered by an eligible member.
func (p SeriesPackPlan) Complete() bool { return len(p.RemainingKeys) == 0 && len(p.Accepted) > 0 }

// EligibleMembers returns the members cleared for independent publication.
func (p SeriesPackPlan) EligibleMembers() []SeriesMemberPlan {
	var out []SeriesMemberPlan
	for _, m := range p.Members {
		if m.Disposition == PackEligible {
			out = append(out, m)
		}
	}
	return out
}

func sortKeys(keys []SeriesEpisodeKey) {
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.SlotID != b.SlotID {
			return a.SlotID < b.SlotID
		}
		if a.Season != b.Season {
			return a.Season < b.Season
		}
		if a.Number != b.Number {
			return a.Number < b.Number
		}
		if a.EpisodeID != b.EpisodeID {
			return a.EpisodeID < b.EpisodeID
		}
		return a.RequiredPartID < b.RequiredPartID
	})
}

func keySet(keys []SeriesEpisodeKey) map[SeriesEpisodeKey]bool {
	out := make(map[SeriesEpisodeKey]bool, len(keys))
	for _, k := range keys {
		out[k] = true
	}
	return out
}

// BuildSeriesPackPlan freezes one member's disposition per member from the
// complete accepted target set and policy. It is a pure function of its
// inputs: identical inputs give identical hashes, and no member widens the
// accepted set, monitoring scope or acquisition scope.
func BuildSeriesPackPlan(members []SeriesPackMember, targets []SeriesPackTarget, policy SeriesPackPolicy) (SeriesPackPlan, error) {
	if len(members) == 0 {
		return SeriesPackPlan{}, fmt.Errorf("identify: series pack needs at least one member")
	}
	if len(targets) == 0 {
		return SeriesPackPlan{}, fmt.Errorf("identify: series pack needs an accepted target set")
	}
	accepted := make([]SeriesEpisodeKey, 0, len(targets))
	byCoord := map[[3]int64]SeriesPackTarget{} // slot, season, number
	byID := map[[3]int64]SeriesPackTarget{}    // slot, episode, part
	for _, t := range targets {
		k := t.SeriesEpisodeKey
		if k.SlotID <= 0 || k.EpisodeID <= 0 || k.Season < 0 || k.Number < 0 {
			return SeriesPackPlan{}, fmt.Errorf("identify: accepted series target %q is malformed", k)
		}
		accepted = append(accepted, k)
		byCoord[[3]int64{k.SlotID, int64(k.Season), int64(k.Number)}] = t
		byID[[3]int64{k.SlotID, k.EpisodeID, k.RequiredPartID}] = t
	}
	sortKeys(accepted)

	// Resolve every claim first so a duplicate claim holds all claimants.
	type resolved struct {
		keys   []SeriesEpisodeKey
		reason string
	}
	res := make([]resolved, len(members))
	claimants := map[SeriesEpisodeKey][]int{}
	allowedQuality := map[string]bool{}
	for _, q := range policy.AllowedQualities {
		allowedQuality[q] = true
	}
	for i, m := range members {
		r := resolved{}
		switch {
		case m.AmbiguousReason != "":
			r.reason = PackReasonAmbiguous
		case m.Protected:
			r.reason = PackReasonProtected
		case m.SlotID <= 0:
			r.reason = PackReasonOutsideScope
		case len(m.Claims) == 0:
			r.reason = PackReasonUnassigned
		case len(allowedQuality) > 0 && !allowedQuality[m.Quality]:
			r.reason = PackReasonQuality
		case m.SourceSHA256 == "" || m.SizeBytes <= 0:
			r.reason = PackReasonSourceUnverified
		}
		seasons := map[int]bool{}
		for _, c := range m.Claims {
			seasons[c.Season] = true
			var t SeriesPackTarget
			var ok bool
			if c.EpisodeID > 0 {
				t, ok = byID[[3]int64{m.SlotID, c.EpisodeID, c.RequiredPartID}]
				if !ok && c.RequiredPartID == 0 {
					// A part-specific target exists for this episode but the
					// claim names no part: required part is missing, not scope.
					for _, cand := range targets {
						if cand.SlotID == m.SlotID && cand.EpisodeID == c.EpisodeID && cand.RequiredPartID > 0 {
							if r.reason == "" {
								r.reason = PackReasonRequiredPart
							}
							ok = true
							t = cand
							break
						}
					}
					if ok {
						continue
					}
				}
			} else {
				t, ok = byCoord[[3]int64{m.SlotID, int64(c.Season), int64(c.Number)}]
			}
			if !ok {
				if r.reason == "" {
					r.reason = PackReasonOutsideScope
				}
				continue
			}
			if t.RequiredPartID > 0 && c.RequiredPartID != 0 && c.RequiredPartID != t.RequiredPartID {
				if r.reason == "" {
					r.reason = PackReasonRequiredPart
				}
				continue
			}
			if t.RequiredPartID > 0 && c.EpisodeID == 0 && c.RequiredPartID == 0 {
				// Coordinated claim against a part-specific target: the part
				// is named by the claim only when the evidence carries it.
				if r.reason == "" {
					r.reason = PackReasonRequiredPart
				}
				continue
			}
			r.keys = append(r.keys, t.SeriesEpisodeKey)
			claimants[t.SeriesEpisodeKey] = append(claimants[t.SeriesEpisodeKey], i)
		}
		if len(seasons) > 1 && r.reason == "" {
			r.reason = PackReasonSeasonSpan
		}
		sortKeys(r.keys)
		res[i] = r
	}
	// A key claimed by two members is ambiguous for both; neither publishes it.
	for _, idxs := range claimants {
		if len(idxs) < 2 {
			continue
		}
		for _, i := range idxs {
			if res[i].reason == "" {
				res[i].reason = PackReasonConflict
			}
		}
	}

	plan := SeriesPackPlan{Policy: policy, Accepted: accepted}
	covered := map[SeriesEpisodeKey]bool{}
	for i, m := range members {
		mp := SeriesMemberPlan{Member: m, Disposition: PackEligible}
		if res[i].reason != "" || len(res[i].keys) == 0 {
			mp.Disposition = PackHeld
			mp.Reason = res[i].reason
			if mp.Reason == "" {
				mp.Reason = PackReasonUnassigned
			}
		} else {
			mp.Targets = res[i].keys
			for _, k := range res[i].keys {
				covered[k] = true
				plan.EligibleKeys = append(plan.EligibleKeys, k)
			}
		}
		plan.Members = append(plan.Members, mp)
	}
	sortKeys(plan.EligibleKeys)
	eligible := keySet(plan.EligibleKeys)
	for _, k := range accepted {
		if !eligible[k] {
			plan.RemainingKeys = append(plan.RemainingKeys, k)
			plan.HeldKeys = append(plan.HeldKeys, k)
		}
	}
	plan.InputSHA256 = packInputDigest(members, targets)
	plan.SourceSHA256 = packSourceDigest(members)
	plan.PolicySHA256 = packPolicyDigest(policy)
	plan.PlanSHA256 = packPlanDigest(plan)
	_ = covered
	return plan, nil
}

func packInputDigest(members []SeriesPackMember, targets []SeriesPackTarget) string {
	h := sha256.New()
	for _, t := range targets {
		_, _ = fmt.Fprintf(h, "t:%s\n", t.SeriesEpisodeKey)
	}
	for _, m := range members {
		_, _ = fmt.Fprintf(h, "m:%d:%d:%s:%s:%d:%s:%t:%s:%v\n", m.Ordinal, m.SlotID, m.Filename, m.RelativePath, m.SizeBytes, m.SourceSHA256, m.Protected, m.AmbiguousReason, m.Claims)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func packSourceDigest(members []SeriesPackMember) string {
	h := sha256.New()
	sorted := append([]SeriesPackMember(nil), members...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Ordinal < sorted[j].Ordinal })
	for _, m := range sorted {
		_, _ = fmt.Fprintf(h, "%d:%s:%d:%s\n", m.Ordinal, m.RelativePath, m.SizeBytes, m.SourceSHA256)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func packPolicyDigest(p SeriesPackPolicy) string {
	h := sha256.New()
	quals := append([]string(nil), p.AllowedQualities...)
	sort.Strings(quals)
	_, _ = fmt.Fprintf(h, "%d:%d:%d:%s:%s", p.TitleID, p.WorkID, p.Revision, p.SeriesFolder, strings.Join(quals, ","))
	return hex.EncodeToString(h.Sum(nil))
}

func packPlanDigest(p SeriesPackPlan) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "in:%s\nsrc:%s\npol:%s\n", p.InputSHA256, p.SourceSHA256, p.PolicySHA256)
	for _, m := range p.Members {
		_, _ = fmt.Fprintf(h, "%d:%s:%s:%v\n", m.Member.Ordinal, m.Disposition, m.Reason, m.Targets)
	}
	for _, k := range p.Accepted {
		_, _ = fmt.Fprintf(h, "a:%s\n", k)
	}
	return hex.EncodeToString(h.Sum(nil))
}
