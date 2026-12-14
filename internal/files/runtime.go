package files

// Protected publication consumer: the files runtime publishes and replaces
// rooted media exclusively through the sole fileplace producer. Intent,
// current selection/fence protection, stage/verify/flush, bin preservation,
// no-overwrite publish and the final receipt all live in fileplace.Place;
// this consumer adds no second publisher, step machine or receipt.

import (
	"context"
	"errors"

	"github.com/ViktorsBaikers/Boxset/internal/fileplace"
)

// ErrPlacerUnavailable: no publisher is composed, so nothing is published
// and no source or destination is touched.
var ErrPlacerUnavailable = errors.New("files: placer_unavailable")

// Publish delegates one placement to the sole producer and returns its
// actual result or refusal reason. A refusal leaves the source and the
// destination untouched; an unknown outcome is reconciled through the
// producer's accepted steps before any successor placement is attempted.
func (s *Service) Publish(ctx context.Context, placer *fileplace.Placer, req fileplace.Request) (fileplace.Result, error) {
	if placer == nil {
		return fileplace.Result{}, ErrPlacerUnavailable
	}
	return placer.Place(ctx, req)
}
