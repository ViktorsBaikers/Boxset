package library

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Pack-first finite fallback planning (SLICE-005). The planner freezes the
// alias/order query inventory for one season before any physical send: pack
// queries run first, and only missing eligible scope (desired targets minus
// owned, in-flight and pack-covered episodes) falls back to episode singles.
// Equivalent alias spellings coalesce to one query; a satisfying pack makes
// the singles inventory empty. Physical sends, charges and grabs stay with
// the common finite-search ledger and grab owner; this file only decides
// what may be sent, and Resume drops completed work without refilling it.

const maxAnimeSingleQueries = 500

// AnimeSearchTarget is one desired episode of a pack-first plan.
type AnimeSearchTarget struct {
	EpisodeID int64 `json:"episodeId"`
	Season    int   `json:"season"`
	Number    int   `json:"number"`
	Absolute  int   `json:"absolute,omitempty"`
}

// AnimePackCoverage is one already-evaluated accepted or rejected release
// judged against the frozen targets. Covers is non-empty only for accepted.
type AnimePackCoverage struct {
	Key      string  `json:"key"`
	Accepted bool    `json:"accepted"`
	Reason   string  `json:"reason,omitempty"`
	Covers   []int64 `json:"covers,omitempty"`
}

// AnimeSearchQuery is one frozen query text of the inventory.
type AnimeSearchQuery struct {
	Text      string `json:"text"`
	Kind      string `json:"kind"` // pack | single
	Alias     string `json:"alias"`
	EpisodeID int64  `json:"episodeId,omitempty"`
	Season    int    `json:"season"`
	Number    int    `json:"number,omitempty"`
	Absolute  int    `json:"absolute,omitempty"`
}

// AnimeSearchPlan is the frozen pack-first inventory and its cursor state.
type AnimeSearchPlan struct {
	Season            int                 `json:"season"`
	Order             string              `json:"order"`
	Fingerprint       string              `json:"fingerprint"`
	PackQueries       []AnimeSearchQuery  `json:"packQueries"`
	SingleQueries     []AnimeSearchQuery  `json:"singleQueries"`
	Remaining         []AnimeSearchTarget `json:"remaining"`
	CoveredByPack     []int64             `json:"coveredByPack"`
	OwnedSkipped      []int64             `json:"ownedSkipped"`
	InFlightSkipped   []int64             `json:"inFlightSkipped"`
	SatisfyingPackKey string              `json:"satisfyingPackKey,omitempty"`
	StoppingReason    string              `json:"stoppingReason"`
	Truncated         bool                `json:"truncated,omitempty"`
}

// AnimeSearchInput is the frozen scope one plan is made from.
type AnimeSearchInput struct {
	TitleName        string
	Aliases          []string
	PreferredOrder   string // absolute | seasonal
	Season           int
	Targets          []AnimeSearchTarget
	Owned            []int64
	InFlight         []int64
	Packs            []AnimePackCoverage
	MaxSingleQueries int // 0 uses the 500 bound of the common search
}

func animeAliasKey(alias string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(alias))), " ")
}

func coalesceAliases(title string, aliases []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, alias := range append([]string{title}, aliases...) {
		alias = strings.TrimSpace(alias)
		key := animeAliasKey(alias)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, alias)
	}
	return out
}

func animeTargetKey(t AnimeSearchTarget) string {
	return fmt.Sprintf("%d|%d|%d|%d", t.EpisodeID, t.Season, t.Number, t.Absolute)
}

// AnimeSearchFingerprint binds one plan to its numbering order and frozen
// target set. A resume under a different fingerprint is changed policy:
// the obsolete queued scope stops instead of being sent.
func AnimeSearchFingerprint(order string, season int, targets []AnimeSearchTarget) string {
	sorted := append([]AnimeSearchTarget(nil), targets...)
	sort.Slice(sorted, func(i, j int) bool { return animeTargetKey(sorted[i]) < animeTargetKey(sorted[j]) })
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%d", order, season)
	for _, t := range sorted {
		_, _ = fmt.Fprintf(h, "|%s", animeTargetKey(t))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func animePackText(alias, order string, season int, targets []AnimeSearchTarget) string {
	if order == "absolute" && len(targets) > 0 {
		first, last := targets[0].Absolute, targets[len(targets)-1].Absolute
		if first == last {
			return fmt.Sprintf("%s %03d", alias, first)
		}
		return fmt.Sprintf("%s %03d-%03d", alias, first, last)
	}
	return fmt.Sprintf("%s S%02d", alias, season)
}

func animeSingleText(alias, order string, t AnimeSearchTarget) string {
	if order == "absolute" {
		return fmt.Sprintf("%s %03d", alias, t.Absolute)
	}
	return fmt.Sprintf("%s S%02dE%02d", alias, t.Season, t.Number)
}

// PlanAnimeSearch freezes the pack-first inventory for one season. A
// satisfying accepted pack (one covering every missing eligible target)
// yields zero single queries; otherwise singles cover only the missing
// eligible targets no accepted release already covers.
func PlanAnimeSearch(in AnimeSearchInput) (AnimeSearchPlan, error) {
	if in.PreferredOrder != "absolute" && in.PreferredOrder != "seasonal" {
		return AnimeSearchPlan{}, invalid("preferred_order", "must be absolute or seasonal")
	}
	if in.Season < 0 || in.Season > 9999 {
		return AnimeSearchPlan{}, invalid("season", "out of range")
	}
	aliases := coalesceAliases(in.TitleName, in.Aliases)
	if len(aliases) == 0 {
		return AnimeSearchPlan{}, invalid("title_name", "must name the title or an alias")
	}
	maxSingles := in.MaxSingleQueries
	if maxSingles == 0 {
		maxSingles = maxAnimeSingleQueries
	}
	if maxSingles < 0 || maxSingles > maxAnimeSingleQueries {
		return AnimeSearchPlan{}, invalid("max_single_queries", "out of range")
	}
	targetByID := make(map[int64]AnimeSearchTarget, len(in.Targets))
	for _, t := range in.Targets {
		if t.EpisodeID <= 0 || t.Season < 0 || t.Season > 9999 || t.Number <= 0 {
			return AnimeSearchPlan{}, invalid("targets", "episode identity out of range")
		}
		if in.PreferredOrder == "absolute" && t.Absolute <= 0 {
			return AnimeSearchPlan{}, invalid("targets", "absolute numbering required")
		}
		if _, dup := targetByID[t.EpisodeID]; dup {
			return AnimeSearchPlan{}, invalid("targets", "duplicate episode")
		}
		targetByID[t.EpisodeID] = t
	}
	sorted := append([]AnimeSearchTarget(nil), in.Targets...)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Season != sorted[j].Season {
			return sorted[i].Season < sorted[j].Season
		}
		if sorted[i].Number != sorted[j].Number {
			return sorted[i].Number < sorted[j].Number
		}
		return sorted[i].EpisodeID < sorted[j].EpisodeID
	})
	skip := func(ids []int64, field string) (map[int64]bool, []int64, error) {
		set := map[int64]bool{}
		var out []int64
		for _, id := range ids {
			if _, ok := targetByID[id]; !ok {
				return nil, nil, invalid(field, "episode outside frozen targets")
			}
			if !set[id] {
				set[id] = true
				out = append(out, id)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
		return set, out, nil
	}
	ownedSet, ownedSkipped, err := skip(in.Owned, "owned")
	if err != nil {
		return AnimeSearchPlan{}, err
	}
	inFlightSet, inFlightSkipped, err := skip(in.InFlight, "in_flight")
	if err != nil {
		return AnimeSearchPlan{}, err
	}
	var missing []AnimeSearchTarget
	for _, t := range sorted {
		if !ownedSet[t.EpisodeID] && !inFlightSet[t.EpisodeID] {
			missing = append(missing, t)
		}
	}
	covered := map[int64]bool{}
	var satisfying string
	for _, pack := range in.Packs {
		if pack.Key == "" {
			return AnimeSearchPlan{}, invalid("packs", "release key required")
		}
		for _, id := range pack.Covers {
			if _, ok := targetByID[id]; !ok {
				return AnimeSearchPlan{}, invalid("packs", "covered episode outside frozen targets")
			}
			if pack.Accepted {
				covered[id] = true
			}
		}
		if pack.Accepted && len(missing) > 0 {
			packSet := map[int64]bool{}
			for _, id := range pack.Covers {
				packSet[id] = true
			}
			all := true
			for _, t := range missing {
				if !packSet[t.EpisodeID] {
					all = false
					break
				}
			}
			if all && satisfying == "" {
				satisfying = pack.Key
			}
		}
	}
	plan := AnimeSearchPlan{
		Season: in.Season, Order: in.PreferredOrder,
		Fingerprint:     AnimeSearchFingerprint(in.PreferredOrder, in.Season, sorted),
		PackQueries:     []AnimeSearchQuery{},
		SingleQueries:   []AnimeSearchQuery{},
		Remaining:       []AnimeSearchTarget{},
		CoveredByPack:   []int64{},
		OwnedSkipped:    ownedSkipped,
		InFlightSkipped: inFlightSkipped,
	}
	if len(plan.OwnedSkipped) == 0 {
		plan.OwnedSkipped = []int64{}
	}
	if len(plan.InFlightSkipped) == 0 {
		plan.InFlightSkipped = []int64{}
	}
	if len(missing) == 0 {
		plan.StoppingReason = "nothing_missing"
		return plan, nil
	}
	for _, id := range sortedIDs(sorted) {
		if covered[id] && !ownedSet[id] && !inFlightSet[id] {
			plan.CoveredByPack = append(plan.CoveredByPack, id)
		}
	}
	for _, alias := range aliases {
		plan.PackQueries = append(plan.PackQueries, AnimeSearchQuery{
			Text: animePackText(alias, in.PreferredOrder, in.Season, missing), Kind: "pack",
			Alias: alias, Season: in.Season,
		})
	}
	if satisfying != "" {
		plan.SatisfyingPackKey = satisfying
		plan.StoppingReason = "pack_satisfied"
		return plan, nil
	}
	plan.StoppingReason = "fallback_singles"
	for _, t := range missing {
		if covered[t.EpisodeID] {
			continue
		}
		plan.Remaining = append(plan.Remaining, t)
		for _, alias := range aliases {
			if len(plan.SingleQueries) >= maxSingles {
				plan.Truncated = true
				break
			}
			plan.SingleQueries = append(plan.SingleQueries, AnimeSearchQuery{
				Text: animeSingleText(alias, in.PreferredOrder, t), Kind: "single",
				Alias: alias, EpisodeID: t.EpisodeID, Season: t.Season,
				Number: t.Number, Absolute: t.Absolute,
			})
		}
		if plan.Truncated {
			break
		}
	}
	if len(plan.CoveredByPack) == len(missing) {
		plan.StoppingReason = "pack_satisfied"
	}
	return plan, nil
}

func sortedIDs(targets []AnimeSearchTarget) []int64 {
	ids := make([]int64, 0, len(targets))
	for _, t := range targets {
		ids = append(ids, t.EpisodeID)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ResumeAnimeSearchPlan drops completed singles and packs from a frozen
// plan. Completed work is never re-emitted (progress cannot refill the
// inventory); a fingerprint mismatch is a policy change, so the obsolete
// queued scope stops with no queries at all. Already accepted grabs are
// the caller's receipts to reconcile, never replayed here.
func ResumeAnimeSearchPlan(plan AnimeSearchPlan, fingerprint string, completedSingles []int64, completedPackKeys []string) AnimeSearchPlan {
	out := plan
	if fingerprint != "" && fingerprint != plan.Fingerprint {
		out.PackQueries = []AnimeSearchQuery{}
		out.SingleQueries = []AnimeSearchQuery{}
		out.Remaining = []AnimeSearchTarget{}
		out.StoppingReason = "policy_changed"
		return out
	}
	doneEpisodes := map[int64]bool{}
	for _, id := range completedSingles {
		doneEpisodes[id] = true
	}
	donePacks := map[string]bool{}
	for _, key := range completedPackKeys {
		donePacks[key] = true
	}
	out.SingleQueries = []AnimeSearchQuery{}
	for _, q := range plan.SingleQueries {
		if !doneEpisodes[q.EpisodeID] {
			out.SingleQueries = append(out.SingleQueries, q)
		}
	}
	out.Remaining = []AnimeSearchTarget{}
	for _, t := range plan.Remaining {
		if !doneEpisodes[t.EpisodeID] {
			out.Remaining = append(out.Remaining, t)
		}
	}
	if plan.SatisfyingPackKey != "" && donePacks[plan.SatisfyingPackKey] {
		out.PackQueries = []AnimeSearchQuery{}
	} else {
		out.PackQueries = append([]AnimeSearchQuery(nil), plan.PackQueries...)
	}
	if len(out.Remaining) == 0 && plan.StoppingReason == "fallback_singles" {
		out.StoppingReason = "nothing_missing"
	}
	return out
}
