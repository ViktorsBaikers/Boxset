package server

import (
	"context"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// Library configuration delegates: the route guard has required the right,
// and these read/write the canonical library owner. No second service.

func (s *Server) CreateLibrary(ctx context.Context, in library.LibraryCreate) (library.LibraryConfiguration, string, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.LibraryConfiguration{}, "", api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.CreateLibrary(ctx, in)
}

func (s *Server) ConfigureLibrary(ctx context.Context, id library.LibraryID, in library.LibraryUpdate) (library.LibraryConfiguration, string, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.LibraryConfiguration{}, "", api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.ConfigureLibrary(ctx, id, in)
}

func (s *Server) ReadLibraryConfiguration(ctx context.Context, id library.LibraryID) (library.LibraryConfiguration, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.LibraryConfiguration{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.ReadLibraryConfiguration(ctx, id)
}

func (s *Server) ListLibraryConfigurations(ctx context.Context) ([]library.LibraryConfiguration, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.ListLibraryConfigurations(ctx)
}

func (s *Server) CompareMembership(ctx context.Context, lib library.LibraryID, title library.TitleID) ([]library.PolicyComparison, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.CompareMembership(ctx, lib, title)
}

func (s *Server) AddMembership(ctx context.Context, req library.MembershipRequest) (library.MembershipResult, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.MembershipResult{}, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.AddMembership(ctx, req)
}

func (s *Server) RemoveMembership(ctx context.Context, lib library.LibraryID, title library.TitleID) error {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.RemoveMembership(ctx, lib, title)
}

func (s *Server) TitleSlots(ctx context.Context, id library.TitleID) ([]library.Slot, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return b.Library.TitleSlots(ctx, id)
}

// VersionDestination is the VersionsService read arm: the current rooted
// admission for one slot against the composition's root registry. A nil
// registry resolves as unavailable inside the Library owner, never empty.
func (s *Server) VersionDestination(ctx context.Context, slotID library.SlotID) (library.DestinationBinding, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.DestinationBinding{}, api.NewProblem(503, "recovering")
	}
	return b.Library.VersionDestination(ctx, b.Roots, slotID)
}

// AssignVersions is the assignment arm over the canonical Library owner
// against the composition's root registry. It records verified file
// ownership only; physical placement stays with the importer that owns it.
func (s *Server) AssignVersions(ctx context.Context, candidates []library.AssignmentCandidate) ([]library.AssignmentOutcome, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b.Library.AssignVersions(ctx, b.Roots, candidates)
}

// CreateVersion is the VersionsService create arm over the canonical
// explicit-policy writer.
func (s *Server) CreateVersion(ctx context.Context, titleID library.TitleID, in library.VersionCreate) (library.VersionSummary, string, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.VersionSummary{}, "", api.NewProblem(503, "recovering")
	}
	return b.Library.CreateVersion(ctx, titleID, in)
}

// PatchVersion is the VersionsService patch arm over the canonical
// explicit-policy writer.
func (s *Server) PatchVersion(ctx context.Context, slotID library.SlotID, patch library.VersionPatch) (library.VersionSummary, string, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.VersionSummary{}, "", api.NewProblem(503, "recovering")
	}
	return b.Library.PatchVersion(ctx, slotID, patch)
}

// ReadVersion reads one slot's current explicit policy.
func (s *Server) ReadVersion(ctx context.Context, slotID library.SlotID) (library.VersionSummary, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.VersionSummary{}, api.NewProblem(503, "recovering")
	}
	return b.Library.ReadVersion(ctx, slotID)
}

// ListTitleVersions lists one title's version policies in slot order.
func (s *Server) ListTitleVersions(ctx context.Context, titleID library.TitleID) ([]library.VersionSummary, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b.Library.ListTitleVersions(ctx, titleID)
}

// ReadVersionState reads one slot's public wanted/restriction projection.
func (s *Server) ReadVersionState(ctx context.Context, slotID library.SlotID) (library.VersionState, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return library.VersionState{}, api.NewProblem(503, "recovering")
	}
	return b.Library.ReadVersionState(ctx, slotID)
}

// ListTitleVersionStates lists one title's slot projections in slot order.
func (s *Server) ListTitleVersionStates(ctx context.Context, titleID library.TitleID) ([]library.VersionState, error) {
	b := s.backend.Load()
	if b == nil || b.Library == nil {
		return nil, api.NewProblem(503, "recovering")
	}
	return b.Library.ListTitleVersionStates(ctx, titleID)
}
