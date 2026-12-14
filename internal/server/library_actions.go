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

// PreviewSelection is the LibrarySelectionService preview arm: it resolves
// and stores the reviewed membership.
func (s *Server) PreviewSelection(ctx context.Context, req library.SelectionRequest) (library.SelectionPreview, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.SelectionPreview{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.PreviewSelection(ctx, req)
}

// ExecuteSelection is the LibrarySelectionService execute arm: it activates
// the stored reviewed membership under current authority.
func (s *Server) ExecuteSelection(ctx context.Context, exec library.SelectionExecute) (library.SelectionReceipt, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.SelectionReceipt{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.ExecuteSelection(ctx, exec)
}

// SelectionPreviewPage is the LibrarySelectionService preview continuation arm.
func (s *Server) SelectionPreviewPage(ctx context.Context, req library.SelectionPreviewPageRequest) (library.SelectionPreview, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.SelectionPreview{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.SelectionPreviewPage(ctx, req)
}

// SelectionReceiptPage is the LibrarySelectionService receipt continuation arm.
func (s *Server) SelectionReceiptPage(ctx context.Context, req library.SelectionReceiptPageRequest) (library.SelectionReceipt, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.SelectionReceipt{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.SelectionReceiptPage(ctx, req)
}
