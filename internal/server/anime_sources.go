package server

import (
	"context"

	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// AnimeView serves the explicit anime scope of one series title and slot.
// A non-series title is not an anime view.
func (s *Server) AnimeView(ctx context.Context, titleID, slotID int64) (library.AnimeFacts, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.AnimeFacts{}, err
	}
	facts, err := b.Library.AnimeFactsOf(ctx, library.TitleID(titleID), library.SlotID(slotID))
	if err != nil {
		return library.AnimeFacts{}, err
	}
	if facts.Kind != "series" {
		return library.AnimeFacts{}, library.ErrNotFound
	}
	return facts, nil
}

// AnimeSources serves one page of recorded source revisions.
func (s *Server) AnimeSources(ctx context.Context, after *library.SourceKey, limit int) (library.AnimeSourcePage, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.AnimeSourcePage{}, err
	}
	return b.Library.AnimeSourcesPage(ctx, after, limit)
}

// SetAnimeDefaults writes one library's explicit anime defaults through the
// canonical library owner.
func (s *Server) SetAnimeDefaults(ctx context.Context, lib library.LibraryID, d library.AnimeDefaults, expectedRevision int64) (library.AnimeDefaults, error) {
	b, err := s.seriesBackend()
	if err != nil {
		return library.AnimeDefaults{}, err
	}
	return b.Library.SetAnimeDefaults(ctx, lib, d, expectedRevision)
}
