package api

import (
	"context"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/requests"
)

// RequestOverlayService is the shared-catalogue overlay capability: the
// requests owner returns only the details the actor may see, keyed by
// slot id. A composition without it serves the shared catalogue with
// no overlay, never a fabricated one.
type RequestOverlayService interface {
	OverlayForSlots(ctx context.Context, actor auth.Actor, slotIDs []int64) (map[int64]requests.Detail, error)
}

// applyRequestOverlay attaches each row's own request overlay after the
// page, total and cursor are fixed, so private existence never shapes
// filter, count, order or paging. Identity-absent actors keep the
// shared rows untouched.
func (h *handlers) applyRequestOverlay(ctx context.Context, rows []LibraryTitle) error {
	svc, ok := h.svc.(RequestOverlayService)
	if !ok || len(rows) == 0 {
		return nil
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return nil
	}
	slotIDs := make([]int64, 0, len(rows))
	for _, row := range rows {
		slotIDs = append(slotIDs, row.SlotID)
	}
	overlays, err := svc.OverlayForSlots(ctx, actor, slotIDs)
	if err != nil {
		return NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	for i := range rows {
		if d, present := overlays[rows[i].SlotID]; present {
			r := requestOf(d)
			rows[i].Request = &r
		}
	}
	return nil
}
