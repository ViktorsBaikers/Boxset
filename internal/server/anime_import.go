package server

import (
	"context"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/identify"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Verified contextual anime publication (SLICE-002). Each member is
// resolved only against its own scoped reference and the staged
// correspondence set: a unique verified correspondence publishes through
// the common rooted publisher (fileplace receipts included); absent,
// conflicting, duplicate, recut or out-of-scope evidence holds that member
// with its cause and touches no file. Members publish independently in one
// pass, so a held sibling never stops a verified one, and the common pack
// plan still refuses duplicate claims across members.

type AnimeImportMember struct {
	Member    identify.SeriesPackMember
	Reference library.EpisodeReference
}

type AnimeImportResult struct {
	Ordinal       int64
	Disposition   string // published | held
	Reason        string
	Destination   string
	ReceiptSHA256 string
	Decision      library.AnimeMappingDecision
}

// ImportAnimeMembers resolves every member, then publishes the verified
// ones in a single common pack pass over the accepted target set.
func ImportAnimeMembers(ctx context.Context, b *Backend, policy identify.SeriesPackPolicy,
	accepted []identify.SeriesPackTarget, members []AnimeImportMember,
	corrs []library.Correspondence, expected, current []library.AnimeKeyedRevision) ([]AnimeImportResult, error) {
	if b == nil || b.Placer == nil || b.Roots == nil {
		return nil, fmt.Errorf("server: anime import needs the composed placer and roots")
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("server: anime import needs at least one member")
	}
	decisions := make([]library.AnimeMappingDecision, len(members))
	planned := make([]identify.SeriesPackMember, len(members))
	for i, m := range members {
		dec, err := library.ResolveAnimeCorrespondence(corrs, m.Reference, expected, current)
		if err != nil {
			return nil, fmt.Errorf("server: anime import member %d: %w", m.Member.Ordinal, err)
		}
		decisions[i] = dec
		pm := m.Member
		if dec.Verified {
			pm.AmbiguousReason = ""
			pm.Claims = make([]identify.SeriesEpisodeClaim, len(dec.Targets))
			for j, tg := range dec.Targets {
				pm.Claims[j] = identify.SeriesEpisodeClaim{
					EpisodeID: int64(tg.EpisodeID), RequiredPartID: int64(tg.PartID),
				}
			}
		} else {
			pm.Claims = nil
			pm.AmbiguousReason = dec.Cause
		}
		planned[i] = pm
	}

	plan, err := identify.BuildSeriesPackPlan(planned, accepted, policy)
	if err != nil {
		return nil, fmt.Errorf("server: anime import plan: %w", err)
	}
	progress, err := identify.PublishSeriesPack(ctx, plan, b.Placer, b.Roots)
	if err != nil {
		return nil, fmt.Errorf("server: anime import publish: %w", err)
	}
	byOrdinal := make(map[int64]identify.SeriesPackMemberResult, len(progress.Results))
	for _, r := range progress.Results {
		byOrdinal[r.Ordinal] = r
	}

	results := make([]AnimeImportResult, len(members))
	for i, m := range members {
		r := byOrdinal[m.Member.Ordinal]
		out := AnimeImportResult{
			Ordinal: m.Member.Ordinal, Disposition: r.Disposition, Reason: r.Reason,
			Destination: r.Destination, ReceiptSHA256: r.ReceiptSHA256, Decision: decisions[i],
		}
		if !decisions[i].Verified {
			out.Reason = decisions[i].Cause
			out.Disposition = "held"
			out.Destination = ""
			out.ReceiptSHA256 = ""
		}
		results[i] = out
	}
	return results, nil
}
