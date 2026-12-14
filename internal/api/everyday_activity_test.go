package api

import (
	"context"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/ViktorsBaikers/Boxset/internal/queue"
)

func TestProjectActivityPagesPreserveProvenance(t *testing.T) {
	workID := int64(42)
	qp := ProjectQueuePage(queue.QueuePage{
		Items: []queue.QueueItem{{
			ID: 1, ClientID: "cinema", SelectedWorkID: &workID, ItemID: "item-1",
			Protocol: "torrent", Name: "Example Release", SizeBytes: 10, State: "downloading",
		}},
		Review:   []queue.QueueReview{{ClientID: "cinema", ItemID: "item-2", State: "unknown", Code: "unmatched", Review: true}},
		Total:    1,
		Cleanups: []queue.CleanupProjection{{SelectedWorkID: 42, Variant: "waiting", State: "waiting"}},
	})
	if qp.Group != "queue" || len(qp.Items) != 1 || qp.Items[0].Kind != "acquisition" ||
		qp.Items[0].Name != "Example Release" || qp.Items[0].Seeding != "unknown" ||
		qp.Items[0].Cleanup != "waiting" || qp.Items[0].State != "downloading" {
		t.Fatalf("queue projection = %+v", qp)
	}
	if len(qp.Review) != 1 || qp.Review[0].Kind != "client_observation" ||
		qp.Review[0].SelectedWorkID != nil || qp.Review[0].Code != "unmatched" {
		t.Fatalf("review projection = %+v", qp.Review)
	}

	hp := ProjectHistoryPage(queue.HistoryPage{Items: []queue.HistoryEntry{{
		ID: 7, Kind: queue.HistoryImportedSource, TitleID: 3, Outcome: queue.HistoryIgnored,
		Detail: queue.ImportedDetail{
			Origin:   queue.ImportedOrigin{Source: "manual", SourceID: "evt-1"},
			Release:  queue.ImportedReleaseFacts{Title: "Example"},
			Download: queue.ImportedDownloadFacts{Client: "cinema"},
			Mappings: []queue.ImportedMapping{{FilePath: "example.mkv"}},
		},
	}}})
	if hp.Group != "history" || len(hp.Items) != 1 || hp.Items[0].Origin != "imported" ||
		hp.Items[0].Outcome != "ignored" || hp.Items[0].Detail.Mappings[0].FilePath != "example.mkv" ||
		hp.Items[0].SlotID != nil {
		t.Fatalf("history projection = %+v", hp)
	}

	bp := ProjectBlocklistPage(queue.BlocklistPage{Items: []queue.BlocklistEntry{{
		ID: 5, ReleaseKey: "key-1", Title: "Example", Protocol: "torrent",
		Reason: "failed", Origin: queue.BlocklistNative, State: queue.BlocklistActive,
	}}})
	if bp.Group != "blocklist" || len(bp.Items) != 1 || bp.Items[0].ReleaseKey != "key-1" {
		t.Fatalf("blocklist projection = %+v", bp)
	}
}

type wrongArmService struct {
	fakeService
}

func (wrongArmService) EverydayWork(context.Context, auth.Actor, library.EverydayWorkQuery) (library.EverydayWorkGroupPage, error) {
	return library.EverydayWorkGroupPage{Group: "history"}, nil
}

func TestEverydayWorkGroupMismatchRefuses(t *testing.T) {
	h := &handlers{svc: wrongArmService{}}
	ctx := auth.WithActor(auth.WithPrincipal(t.Context(), auth.Principal{Rights: []string{auth.RightLibraryRead, auth.RightLibraryManage}}), auth.Actor{})
	_, err := h.listQueue(ctx, &QueueListInput{Limit: 50, ReviewLimit: 50})
	var problem *Problem
	if err == nil {
		t.Fatal("mismatched group arm answered")
	}
	if !errors.As(err, &problem) || problem.Code != "recovering" {
		t.Fatalf("mismatch err = %v, want 503 recovering", err)
	}
}
