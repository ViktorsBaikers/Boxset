package server

import (
	"context"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// PatchMovie is the MoviePolicyService arm: the title-level patch of a
// movie's primary version through the canonical explicit-policy writer.
func (s *Server) PatchMovie(ctx context.Context, titleID int64, patch library.MoviePatch) (library.VersionSummary, string, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.VersionSummary{}, "", api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.PatchMovie(ctx, titleID, patch)
}

// PatchVersions is the VersionSelectionService arm: the bounded bulk patch
// validated whole before any slot changes.
func (s *Server) PatchVersions(ctx context.Context, items []library.VersionPatchItem) ([]library.VersionSummary, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.PatchVersions(ctx, items)
}
