package server

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Safe compound coverage (SLICE-007), server half: the anime-scoped
// library decision gates the common producers — eligible members publish
// through the common pack plan/publisher, held members publish nothing
// and keep their prior coverage, and split/merge replacements run
// through the common fileplace replacer only when the old and new sets
// cover exactly the same keys. Automatic and interactive candidates go
// through this same path. No new publisher or naming engine is added;
// generations/pins (00029) stay with the common lifecycle.

type AnimePackMember struct {
	Member    identify.SeriesPackMember
	Candidate library.AnimeCoverageCandidate
}

type AnimePackResult struct {
	Coverage library.AnimeCoverageResult
	Progress identify.SeriesPackProgress
	// Dispositions aligns with the input member order.
	Dispositions []string
	Reasons      []string
	Destinations []string
}

func animeCoverageKey(k identify.SeriesEpisodeKey) library.AnimeCoverageKey {
	return library.AnimeCoverageKey{SlotID: k.SlotID, EpisodeID: k.EpisodeID, RequiredPartID: k.RequiredPartID}
}

// PublishAnimeCompoundPack resolves compound coverage, then publishes
// only the eligible members through the common pack publisher. A held
// member's source bytes are never touched.
func PublishAnimeCompoundPack(ctx context.Context, b *Backend, policy identify.SeriesPackPolicy,
	accepted []identify.SeriesPackTarget, existing []library.AnimeCoverageExisting,
	members []AnimePackMember) (AnimePackResult, error) {
	if b == nil || b.Placer == nil || b.Roots == nil {
		return AnimePackResult{}, fmt.Errorf("server: anime pack needs the composed placer and roots")
	}
	if len(members) == 0 {
		return AnimePackResult{}, fmt.Errorf("server: anime pack needs at least one member")
	}
	targetByKey := make(map[library.AnimeCoverageKey]identify.SeriesEpisodeKey, len(accepted))
	acceptedKeys := make([]library.AnimeCoverageKey, len(accepted))
	for i, t := range accepted {
		acceptedKeys[i] = animeCoverageKey(t.SeriesEpisodeKey)
		targetByKey[acceptedKeys[i]] = t.SeriesEpisodeKey
	}

	candidates := make([]library.AnimeCoverageCandidate, len(members))
	for i, m := range members {
		c := m.Candidate
		if c.Ordinal == 0 {
			c.Ordinal = m.Member.Ordinal
		}
		if c.Quality == "" {
			c.Quality = m.Member.Quality
		} else if m.Member.Quality != "" && c.Quality != m.Member.Quality {
			return AnimePackResult{}, fmt.Errorf("server: anime pack member %d quality disagrees with its candidate", m.Member.Ordinal)
		}
		c.Protected = c.Protected || m.Member.Protected
		c.Indeterminate = c.Indeterminate || m.Member.AmbiguousReason != ""
		// A physical member's claims must come from its scoped keys,
		// never widen the accepted set.
		for _, k := range c.Keys {
			if k.SlotID != m.Member.SlotID {
				return AnimePackResult{}, fmt.Errorf("server: anime pack member %d key slot %d differs from member slot %d", m.Member.Ordinal, k.SlotID, m.Member.SlotID)
			}
		}
		candidates[i] = c
	}
	coverage, err := library.ResolveAnimeCompoundCoverage(acceptedKeys, existing, policy.AllowedQualities, candidates)
	if err != nil {
		return AnimePackResult{}, fmt.Errorf("server: anime pack coverage: %w", err)
	}

	out := AnimePackResult{Coverage: coverage, Dispositions: make([]string, len(members)), Reasons: make([]string, len(members)), Destinations: make([]string, len(members))}
	var eligible []identify.SeriesPackMember
	eligibleIdx := make([]int, 0, len(members))
	for i, d := range coverage.Dispositions {
		if d.Disposition != library.AnimeCoverageEligible {
			out.Dispositions[i] = "held"
			out.Reasons[i] = d.Reason
			continue
		}
		m := members[i].Member
		m.Claims = m.Claims[:0]
		for _, k := range d.Keys {
			t, ok := targetByKey[k]
			if !ok {
				return AnimePackResult{}, fmt.Errorf("server: anime pack member %d key outside accepted targets", m.Ordinal)
			}
			m.Claims = append(m.Claims, identify.SeriesEpisodeClaim{
				Season: t.Season, Number: t.Number, EpisodeID: t.EpisodeID, RequiredPartID: t.RequiredPartID,
			})
		}
		eligible = append(eligible, m)
		eligibleIdx = append(eligibleIdx, i)
	}
	if len(eligible) == 0 {
		return out, nil
	}
	plan, err := identify.BuildSeriesPackPlan(eligible, accepted, policy)
	if err != nil {
		return AnimePackResult{}, fmt.Errorf("server: anime pack plan: %w", err)
	}
	progress, err := identify.PublishSeriesPack(ctx, plan, b.Placer, b.Roots)
	if err != nil {
		return AnimePackResult{}, fmt.Errorf("server: anime pack publish: %w", err)
	}
	out.Progress = progress
	byOrdinal := make(map[int64]identify.SeriesPackMemberResult, len(progress.Results))
	for _, r := range progress.Results {
		byOrdinal[r.Ordinal] = r
	}
	for _, i := range eligibleIdx {
		r := byOrdinal[members[i].Member.Ordinal]
		out.Dispositions[i] = r.Disposition
		out.Reasons[i] = r.Reason
		out.Destinations[i] = r.Destination
	}
	return out, nil
}

// coverageKeysOfReplace proves the whole split/merge fence in anime
// scope before any physical effect: old and new files cover exactly
// the same non-empty key set.
func coverageKeysOfReplace(req fileplace.SeriesReplaceRequest) ([]library.AnimeCoverageKey, error) {
	setOf := func(groups [][]fileplace.SeriesLinkKey) map[library.AnimeCoverageKey]bool {
		out := make(map[library.AnimeCoverageKey]bool)
		for _, g := range groups {
			for _, k := range g {
				out[library.AnimeCoverageKey{SlotID: k.SlotID, EpisodeID: k.EpisodeID, RequiredPartID: k.RequiredPartID}] = true
			}
		}
		return out
	}
	var oldGroups, newGroups [][]fileplace.SeriesLinkKey
	for _, f := range req.OldFiles {
		oldGroups = append(oldGroups, f.Links)
	}
	for _, f := range req.NewFiles {
		newGroups = append(newGroups, f.Links)
	}
	oldSet, newSet := setOf(oldGroups), setOf(newGroups)
	if len(oldSet) == 0 || len(oldSet) != len(newSet) {
		return nil, fmt.Errorf("server: anime replacement coverage differs")
	}
	var keys []library.AnimeCoverageKey
	for k := range oldSet {
		if !newSet[k] {
			return nil, fmt.Errorf("server: anime replacement coverage differs at %+v", k)
		}
		keys = append(keys, k)
	}
	return keys, nil
}

// ReplaceAnimeCompound runs one split/merge replacement through the
// common replacer after proving old/new coverage equality. Prior media
// is preserved into the bin by the common replacer, never deleted.
func ReplaceAnimeCompound(ctx context.Context, placer *fileplace.Placer, req fileplace.SeriesReplaceRequest) (library.AnimeCoverageResult, fileplace.SeriesReplaceResult, error) {
	if placer == nil {
		return library.AnimeCoverageResult{}, fileplace.SeriesReplaceResult{}, fmt.Errorf("server: anime replacement needs a placer")
	}
	keys, err := coverageKeysOfReplace(req)
	if err != nil {
		return library.AnimeCoverageResult{}, fileplace.SeriesReplaceResult{}, err
	}
	res, err := placer.ReplaceSeriesFiles(ctx, req)
	if err != nil {
		return library.AnimeCoverageResult{}, fileplace.SeriesReplaceResult{}, err
	}
	cov := library.AnimeCoverageResult{Covered: keys}
	if res.State == "replaced" {
		for _, f := range req.OldFiles {
			for _, k := range f.Links {
				cov.Preserved = append(cov.Preserved, library.AnimeCoverageKey{SlotID: k.SlotID, EpisodeID: k.EpisodeID, RequiredPartID: k.RequiredPartID})
			}
		}
	}
	return cov, res, nil
}

// ReconcileAnimeCompound finishes or holds an interrupted replacement
// through the common reconciler, from the filesystem alone.
func ReconcileAnimeCompound(ctx context.Context, placer *fileplace.Placer, req fileplace.SeriesReplaceRequest) (fileplace.SeriesReplaceResult, error) {
	if placer == nil {
		return fileplace.SeriesReplaceResult{}, fmt.Errorf("server: anime replacement needs a placer")
	}
	if _, err := coverageKeysOfReplace(req); err != nil {
		return fileplace.SeriesReplaceResult{}, err
	}
	return placer.ReconcileSeriesReplacement(ctx, req)
}
