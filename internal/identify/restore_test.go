package identify

import (
	"context"
	"errors"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/client"
)

func TestRestoreUnknownAfterRestore(t *testing.T) {
	observations := []RestoredObservation{
		{ClientID: "cinema", ItemID: "tracked", Name: "Dune.2021.1080p", State: client.ItemCompleted},
		{ClientID: "cinema", ItemID: "newer", Name: "Arrival.2016.1080p", State: client.ItemCompleted},
		{ClientID: "cinema", ItemID: "absent", Name: "Missing.2020.1080p", State: client.ItemCompleted},
		{ClientID: "cinema", ItemID: "gone", Name: "", State: client.ItemRemoved},
	}
	items := ReviewRestored(observations, map[string]int64{"cinema\x00tracked": 9})
	if len(items) != 4 {
		t.Fatalf("items = %d", len(items))
	}
	if !items[0].Known || items[0].SelectedWorkID == nil || *items[0].SelectedWorkID != 9 {
		t.Fatalf("tracked item = %+v", items[0])
	}
	unknown := items[1]
	if unknown.Known || unknown.SelectedWorkID != nil || !unknown.Review || !unknown.Reconcile || unknown.Code != CodeUnknownAfterRestore {
		t.Fatalf("unknown item = %+v", unknown)
	}
	if items[3].Review || items[3].Reconcile {
		t.Fatalf("removed client item became a review task: %+v", items[3])
	}

	// A client item the driver still holds reconciles before automation; one it
	// no longer holds stays visible as unknown after restore.
	var located []string
	reconciled, complete, err := ReconcileRestored(t.Context(), items, func(_ context.Context, clientID, itemID string) (client.SelectedMember, error) {
		located = append(located, clientID+"/"+itemID)
		if itemID == "newer" {
			return client.SelectedMember{ItemRef: client.ItemRef{ClientID: clientID, ItemID: itemID}, Name: "Arrival.2016.1080p"}, nil
		}
		return client.SelectedMember{}, client.ErrItemNotFound
	})
	if err != nil {
		t.Fatal(err)
	}
	if complete || len(located) != 2 {
		t.Fatalf("complete=%v located=%q", complete, located)
	}
	if reconciled[1].Review || reconciled[1].Reconcile || reconciled[1].Known {
		t.Fatalf("reconciled unknown = %+v", reconciled[1])
	}
	if !reconciled[2].Review || !reconciled[2].Reconcile {
		t.Fatalf("a client item no longer held lost its review: %+v", reconciled[2])
	}

	// A transport failure is not a missing item; the caller keeps the refusal.
	sentinel := errors.New("client unavailable")
	if _, _, err := ReconcileRestored(t.Context(), items, func(context.Context, string, string) (client.SelectedMember, error) {
		return client.SelectedMember{}, sentinel
	}); !errors.Is(err, sentinel) {
		t.Fatalf("transport failure = %v", err)
	}
}
