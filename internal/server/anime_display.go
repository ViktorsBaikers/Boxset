package server

import (
	"context"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// SetAnimeDisplay persists one title's numbering display through the
// canonical library owner.
func (s *Server) SetAnimeDisplay(ctx context.Context, titleID int64, order string, expectedRevision int64) (library.AnimeDisplay, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.AnimeDisplay{}, err
	}
	return b.Library.SetAnimeDisplay(ctx, library.TitleID(titleID), order, expectedRevision)
}
