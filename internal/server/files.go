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

// ResolveBinScope is the FilesService bin-scope arm.
func (s *Server) ResolveBinScope(ctx context.Context, in files.BinScopeInput) (files.BinScope, error) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return files.BinScope{}, api.NewProblem(503, "recovering")
	}
	return b.Files.ResolveBinScope(ctx, in)
}

// Excludes is the FilesService exclusion arm over a resolved scope.
func (s *Server) Excludes(scope files.BinScope, candidate string) (bool, bool) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return false, false
	}
	return b.Files.Excludes(scope, candidate)
}

// Verify is the FilesService verification arm: one bounded complete scan.
func (s *Server) Verify(ctx context.Context, rootPath string) (files.ScanDelta, error) {
	b := s.backend.Load()
	if b == nil || b.Files == nil {
		return files.ScanDelta{}, api.NewProblem(503, "recovering")
	}
	return b.Files.Verify(ctx, rootPath)
}

// Inspect is the FilesService inspection arm: one admitted file's
// complete evidence, through the bound producer when one is wired.
func (s *Server) Inspect(ctx context.Context, rootPath, relativePath string) (files.InspectionResult, error) {
	b := s.backend.Load()
	if b == nil {
		return files.InspectionResult{}, api.NewProblem(503, "recovering")
	}
	if b.Inspector != nil {
		return b.Inspector.Inspect(ctx, rootPath, relativePath)
	}
	if b.Files == nil {
		return files.InspectionResult{}, api.NewProblem(503, "recovering")
	}
	return b.Files.Inspect(ctx, rootPath, relativePath)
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
