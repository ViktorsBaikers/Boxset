package api

import (
	"context"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

// EverydayWorkService is the administrative work capability the
// composition attaches: one server-derived group per read, typed
// rows over the original queue owners. A composition without it
// still answers through ActivityService projection below.
type EverydayWorkService interface {
	EverydayWork(ctx context.Context, actor auth.Actor, q library.EverydayWorkQuery) (library.EverydayWorkGroupPage, error)
}

// ProjectQueuePage copies one queue page into the everyday queue
// arm: tracked items keep every source field, restored observations
// become client_observation rows with no operation or target, and
// seeding/completion stay unknown until an original receipt proves
// them. Cleanup is the queue's own projection by selected work.
func ProjectQueuePage(page queue.QueuePage) library.EverydayWorkPage {
	cleanupByWork := make(map[int64]string, len(page.Cleanups))
	for _, c := range page.Cleanups {
		cleanupByWork[c.SelectedWorkID] = c.Variant
	}
	out := library.EverydayWorkPage{
		Group:       "queue",
		Total:       page.Total,
		More:        page.More,
		ReviewTotal: page.ReviewTotal,
		ReviewMore:  page.ReviewMore,
		ReviewNext:  page.ReviewNext,
		HandoffMore: page.HandoffMore,
	}
	for _, item := range page.Items {
		cleanup := "unknown"
		if item.SelectedWorkID != nil {
			if variant, ok := cleanupByWork[*item.SelectedWorkID]; ok {
				cleanup = variant
			}
		}
		out.Items = append(out.Items, library.EverydayWorkRow{
			Kind:            "acquisition",
			ID:              item.ID,
			ClientID:        item.ClientID,
			SelectedWorkID:  item.SelectedWorkID,
			ItemID:          item.ItemID,
			Protocol:        item.Protocol,
			Name:            item.Name,
			SizeBytes:       item.SizeBytes,
			State:           item.State,
			Reason:          item.Reason,
			CompletedAt:     item.CompletedAt,
			ImportStartedAt: item.ImportStartedAt,
			UpdatedAt:       item.UpdatedAt,
			Seeding:         "unknown",
			Cleanup:         cleanup,
		})
	}
	for _, review := range page.Review {
		out.Review = append(out.Review, library.EverydayWorkRow{
			Kind:      "client_observation",
			ClientID:  review.ClientID,
			ItemID:    review.ItemID,
			State:     review.State,
			Reason:    review.Reason,
			Code:      review.Code,
			Review:    review.Review,
			Reconcile: review.Reconcile,
			Seeding:   "unknown",
			Cleanup:   "unknown",
		})
	}
	for _, h := range page.Handoffs {
		out.Handoffs = append(out.Handoffs, library.EverydayHandoff{
			ID: h.ID, ClientID: h.ClientID, Kind: h.Kind, State: h.State,
			DownstreamState: h.DownstreamState, Reason: h.Reason,
			ObjectCount: h.ObjectCount, AgeSeconds: h.AgeSeconds, CreatedAt: h.CreatedAt,
		})
	}
	for _, c := range page.Cleanups {
		out.Cleanups = append(out.Cleanups, library.EverydayCleanup{
			SelectedWorkID: c.SelectedWorkID, Variant: c.Variant, State: c.State,
			CleanupIntentID: c.CleanupIntentID, RemovalOperationID: c.RemovalOperationID,
			ProducerDigest: c.ProducerDigest,
		})
	}
	return out
}

func projectProfile(p *queue.HistoryProfileBinding) *library.EverydayHistoryProfile {
	if p == nil {
		return nil
	}
	return &library.EverydayHistoryProfile{
		ID: p.ID, Revision: p.Revision, Family: p.Family,
		Representation: p.Representation, ContractDigest: p.ContractDigest,
		Provenance: library.EverydayProvenance{
			Owner: p.Provenance.Owner, Source: p.Provenance.Source,
			SourceID: p.Provenance.SourceID, SourceRevision: p.Provenance.SourceRevision,
			InputSHA256: p.Provenance.InputSHA256, ObservedAt: p.Provenance.ObservedAt,
		},
	}
}

func projectDetail(d queue.ImportedDetail) library.EverydayImportedDetail {
	var mappings []library.EverydayImportedMapping
	for _, m := range d.Mappings {
		mappings = append(mappings, library.EverydayImportedMapping{
			EpisodeID: m.EpisodeID, RequiredPartID: m.RequiredPartID,
			FilePath: m.FilePath, Evidence: m.Evidence,
		})
	}
	return library.EverydayImportedDetail{
		Origin: library.EverydayImportedOrigin{
			Source: d.Origin.Source, SourceID: d.Origin.SourceID,
			SourceRevision: d.Origin.SourceRevision, ProvenanceHash: d.Origin.ProvenanceHash,
		},
		Release: library.EverydayImportedRelease{
			Title: d.Release.Title, Year: d.Release.Year, Quality: d.Release.Quality,
			Source: d.Release.Source, Codec: d.Release.Codec, ReleaseGroup: d.Release.ReleaseGroup,
			IndexerName: d.Release.IndexerName, Protocol: d.Release.Protocol,
			SizeBytes: d.Release.SizeBytes, Language: d.Release.Language,
		},
		Download: library.EverydayImportedDownload{
			Client: d.Download.Client, ClientItemID: d.Download.ClientItemID,
			Category: d.Download.Category, CompletedAt: d.Download.CompletedAt,
			ContentPath: d.Download.ContentPath, SizeBytes: d.Download.SizeBytes,
			DownloadBytes: d.Download.DownloadBytes,
		},
		Mappings:       mappings,
		Profile:        projectProfile(d.Profile),
		RetentionRoute: d.RetentionRoute,
		RetainedNulls:  d.RetainedNulls,
		Outcome:        d.Outcome,
		Reason:         d.Reason,
	}
}

// ProjectHistoryPage copies one history page, deriving origin from
// the canonical kind and preserving the complete imported detail.
func ProjectHistoryPage(page queue.HistoryPage) library.EverydayHistoryPage {
	out := library.EverydayHistoryPage{Group: "history", More: page.More, Total: page.Total}
	for _, e := range page.Items {
		origin := "imported"
		if e.Kind == queue.HistoryNativeOperation {
			origin = "native"
		}
		out.Items = append(out.Items, library.EverydayHistoryRow{
			ID: e.ID, Kind: e.Kind, Origin: origin, TitleID: e.TitleID,
			SlotID: e.SlotID, EpisodeID: e.EpisodeID, RequiredPartID: e.RequiredPartID,
			NativeOperationID: e.NativeOperationID, WorkID: e.WorkID,
			ImportedIdentity: e.ImportedIdentity, ImportedMaterial: e.ImportedMaterial,
			EventKey: e.EventKey, EventTime: e.EventTime, ObservedAt: e.ObservedAt,
			SourceHeader: e.SourceHeader, IndexerName: e.IndexerName,
			Profile: projectProfile(e.Profile), RetentionRoute: e.RetentionRoute,
			RetainedNulls: e.RetainedNulls, Outcome: e.Outcome, Reason: e.Reason,
			Detail: projectDetail(e.Detail), CreatedAt: e.CreatedAt,
		})
	}
	return out
}

// ProjectBlocklistPage copies one blocklist page verbatim.
func ProjectBlocklistPage(page queue.BlocklistPage) library.EverydayBlocklistPage {
	out := library.EverydayBlocklistPage{Group: "blocklist", Total: page.Total, More: page.More}
	for _, e := range page.Items {
		out.Items = append(out.Items, library.EverydayBlocklistRow{
			ID: e.ID, TitleID: e.TitleID, ReleaseKey: e.ReleaseKey, Title: e.Title,
			Protocol: e.Protocol, Indexer: e.Indexer, Infohash: e.Infohash,
			Reason: e.Reason, Origin: e.Origin, State: e.State,
			ImportedIdentity: e.ImportedIdentity, ImportedMaterial: e.ImportedMaterial,
			ImportedResult: e.ImportedResult, ImportedRelationship: e.ImportedRelationship,
			SourceHeader: e.SourceHeader, SealedAt: e.SealedAt, CreatedAt: e.CreatedAt,
			RemovedAt: e.RemovedAt,
		})
	}
	return out
}

// everydayWorkPage validates the closed group arm a dispatch returned
// against the route group; a mismatch is recovering, never mixed rows.
func everydayWorkPage(page library.EverydayWorkGroupPage, group string) (library.EverydayWorkGroupPage, bool) {
	if page.Group != group {
		return page, false
	}
	switch group {
	case "queue":
		return page, page.Queue != nil && page.Queue.Group == "queue"
	case "history":
		return page, page.History != nil && page.History.Group == "history"
	case "blocklist":
		return page, page.Blocklist != nil && page.Blocklist.Group == "blocklist"
	}
	return page, false
}
