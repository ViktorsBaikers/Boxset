package server

import (
	"context"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/files"
)

// Catalogue is the FilesService read arm: the active media inventory.
func (s *Server) Catalogue(ctx context.Context) (files.Catalogue, error) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return files.Catalogue{}, api.NewProblem(503, "recovering")
	}
	return b.Files.Catalogue(ctx)
}

// DiagnosePath is the FilesService diagnosis arm: one live dated route
// report for a rooted path.
func (s *Server) DiagnosePath(ctx context.Context, rootPath string) (files.PathReport, error) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return files.PathReport{}, api.NewProblem(503, "recovering")
	}
	return b.Files.DiagnosePath(ctx, rootPath)
}

// PreviewTransfer is the FilesService admission arm: one truthful preview
// of mode and current capacity for a requested transfer.
func (s *Server) PreviewTransfer(ctx context.Context, in files.AdmissionInput) (files.TransferPreview, error) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return files.TransferPreview{}, api.NewProblem(503, "recovering")
	}
	return b.Files.PreviewTransfer(ctx, in)
}

// ScanCatalogue is the FilesService scan arm: one bounded rooted inventory
// that only activates on a complete pass.
func (s *Server) ScanCatalogue(ctx context.Context, rootPath string) (files.Generation, error) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return files.Generation{}, api.NewProblem(503, "recovering")
	}
	return b.Files.Scan(ctx, rootPath)
}
