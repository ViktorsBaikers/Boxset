package identify

// Restored-state review: a loaded backup leaves client items the queue never
// tracked. They surface as "unknown after restore" for review with no invented
// title, slot or client context, and an ambiguous item is reconciled through its
// own driver before automation resumes.

import (
	"context"
	"errors"
	"fmt"

	"github.com/ViktorsBaikers/Boxset/internal/client"
)

// CodeUnknownAfterRestore is the fixed review code for an untracked restored
// client item.
const CodeUnknownAfterRestore = "unknown_after_restore"

// RestoredObservation is one client item seen after a restore. ClientID and
// ItemID are the client's own identity; nothing here is a queue assignment.
type RestoredObservation struct {
	ClientID string
	ItemID   string
	Name     string
	State    client.ItemState
	Reason   string
}

// RestoredItem is one reviewed restored item. A known item keeps its tracked
// selected work; an unknown item carries no title and is review-only.
type RestoredItem struct {
	ClientID       string `json:"clientId"`
	ItemID         string `json:"itemId"`
	Name           string `json:"name"`
	State          string `json:"state"`
	Known          bool   `json:"known"`
	Review         bool   `json:"review"`
	Reconcile      bool   `json:"reconcile"`
	Code           string `json:"code,omitempty"`
	Reason         string `json:"reason,omitempty"`
	SelectedWorkID *int64 `json:"selectedWorkId,omitempty"`
}

// ReviewRestored classifies the observations after a restore. tracked maps the
// exact client item identity to its selected work; an item outside it is never
// assigned a title from its name or from another item.
func ReviewRestored(observations []RestoredObservation, tracked map[string]int64) []RestoredItem {
	out := make([]RestoredItem, 0, len(observations))
	for _, observation := range observations {
		key := observation.ClientID + "\x00" + observation.ItemID
		workID, known := tracked[key]
		item := RestoredItem{
			ClientID: observation.ClientID, ItemID: observation.ItemID, Name: observation.Name,
			State: string(observation.State), Known: known, Reason: observation.Reason,
		}
		if known {
			id := workID
			item.SelectedWorkID = &id
			out = append(out, item)
			continue
		}
		switch observation.State {
		case client.ItemRemoved:
			// A removed client item is ignored, not a reviewable unknown.
			item.Reason = "client_removed"
		default:
			item.Review = true
			item.Reconcile = true
			item.Code = CodeUnknownAfterRestore
			if item.Reason == "" {
				item.Reason = "no_tracked_work"
			}
		}
		out = append(out, item)
	}
	return out
}

// ReconcileRestored resolves each reviewable item through its driver. An item
// the client still holds is reconciled; a missing item stays review-only. The
// result never assigns a title or converts absence into a completion.
func ReconcileRestored(ctx context.Context, items []RestoredItem, locate LocateFunc) ([]RestoredItem, bool, error) {
	if locate == nil {
		return items, false, fmt.Errorf("identify: restore review needs the client locator")
	}
	out := make([]RestoredItem, len(items))
	copy(out, items)
	complete := true
	for i := range out {
		if !out[i].Reconcile {
			continue
		}
		member, err := locate(ctx, out[i].ClientID, out[i].ItemID)
		switch {
		case err == nil && member.ItemID != "":
			out[i].Reconcile = false
			out[i].Review = false
			out[i].Reason = "reconciled_with_client"
		case err != nil && !isNotFound(err):
			return out, false, err
		default:
			// The client no longer holds it: the unknown stays visible for review.
			complete = false
		}
	}
	return out, complete, nil
}

func isNotFound(err error) bool {
	return errors.Is(err, client.ErrItemNotFound)
}
